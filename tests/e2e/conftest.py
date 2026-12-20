"""The scratch world of the end-to-end suite, built once per session from the environment.

The suite runs only when selected (`-m e2e`; pyproject.toml's addopts deselects it
otherwise) and needs PERMIT_E2E_PROJECT_API_KEY and PERMIT_E2E_PROJECT_ID. A custom
PERMIT_E2E_API_URL needs its own PERMIT_E2E_PDP_URL. PERMIT_E2E_PDP_IMAGE selects a
container image other than the pinned one.
The container PDP's tests also need docker on PATH. When a selected run
lacks one of these, pytest exits 2 before any test starts, and so before any request or
container, saying the suite did not run: never a pass, and never a skip.

When a test that used the container PDP fails, its report gets a section with the PDP's log.

When PERMIT_MCP_API_RECORD is set, tests/api_record.py records the requests the server sends,
and the fixtures declare the origins they talk to: the Permit API and the cloud PDP once the
world is built, the container PDP once it is healthy.
"""

from __future__ import annotations

import os
import shutil
from ipaddress import ip_address
from typing import TYPE_CHECKING
from urllib.parse import urlsplit

import pytest

from permit_mcp import ConfigError, Settings
from permit_mcp.config import DEFAULT_API_URL, DEFAULT_PDP_URL
from tests.api_record import CONTROL_PLANE, PDP, note_origin
from tests.e2e.pdp import ContainerPdp, pdp_image, run_container_pdp
from tests.e2e.scratch import (
    REBAC_ELEMENT,
    RESOURCE,
    AdminClient,
    mask_in_actions,
    new_run_id,
    scratch_world,
)

if TYPE_CHECKING:
    from collections.abc import Generator, Iterator, Mapping

    from tests.e2e.scratch import ScratchWorld

REQUIRED_VARIABLES = ("PERMIT_E2E_PROJECT_API_KEY", "PERMIT_E2E_PROJECT_ID")
DID_NOT_RUN_EXIT_CODE = 2
CONTAINER_PDP_FIXTURE = "container_pdp"
PDP_LOG_SECTION = "container PDP log, without health checks"
E2E_URLS = pytest.StashKey[tuple[str, str]]()


def _is_loopback(host: str) -> bool:
    if host == "localhost":
        return True
    try:
        return ip_address(host).is_loopback
    except ValueError:
        return False


def e2e_urls(environ: Mapping[str, str]) -> tuple[str, str]:
    """Validate the API and PDP together before sending the project key or sweeping."""
    settings = Settings(
        api_key=environ["PERMIT_E2E_PROJECT_API_KEY"].strip(),
        api_url=environ.get("PERMIT_E2E_API_URL", "").strip() or DEFAULT_API_URL,
        pdp_url=environ.get("PERMIT_E2E_PDP_URL", "").strip() or DEFAULT_PDP_URL,
        resource=RESOURCE,
        access_request_element=REBAC_ELEMENT,
    )
    urls = settings.api_url, settings.pdp_url
    if urls == (DEFAULT_API_URL, DEFAULT_PDP_URL):
        return urls
    endpoints = [urlsplit(url) for url in urls]
    hosts = [(endpoint.hostname or "").rstrip(".") for endpoint in endpoints]
    loopback = [_is_loopback(host) for host in hosts]
    if all(loopback):
        return urls
    cloud_hosts = {urlsplit(DEFAULT_API_URL).hostname, urlsplit(DEFAULT_PDP_URL).hostname}
    if (
        any(loopback)
        or cloud_hosts.intersection(hosts)
        or any(endpoint.scheme != "https" for endpoint in endpoints)
    ):
        msg = (
            "Set PERMIT_E2E_API_URL and PERMIT_E2E_PDP_URL together to two loopback URLs "
            "or two custom HTTPS URLs, or leave both unset for Permit Cloud."
        )
        raise ConfigError(msg)
    return urls


def missing_variables() -> list[str]:
    """Return the required variables that are unset or blank."""
    return [name for name in REQUIRED_VARIABLES if not os.environ.get(name, "").strip()]


def pytest_collection_finish(session: pytest.Session) -> None:
    """Stop with exit status 2 when e2e tests are selected to run without what they need.

    Listing them (--collect-only) needs nothing.
    """
    if session.config.option.collectonly:
        return
    selected = [item for item in session.items if item.get_closest_marker("e2e")]
    missing = missing_variables()
    if selected and missing:
        pytest.exit(
            f"The end-to-end suite did not run: set {' and '.join(missing)} (a project-level "
            "API key of a Permit project kept for these tests, and that project's ID or key). "
            "See CONTRIBUTING.md.",
            returncode=DID_NOT_RUN_EXIT_CODE,
        )
    uses_docker = any(
        CONTAINER_PDP_FIXTURE in getattr(item, "fixturenames", ()) for item in selected
    )
    if uses_docker and shutil.which("docker") is None:
        pytest.exit(
            "The end-to-end suite did not run: docker is not on PATH, and the container PDP's "
            "tests run a PDP with it. See CONTRIBUTING.md.",
            returncode=DID_NOT_RUN_EXIT_CODE,
        )
    if selected:
        try:
            session.config.stash[E2E_URLS] = e2e_urls(os.environ)
        except ConfigError as error:
            pytest.exit(
                f"The end-to-end suite did not run: check PERMIT_E2E settings. {error}",
                returncode=DID_NOT_RUN_EXIT_CODE,
            )


@pytest.hookimpl(wrapper=True)
def pytest_runtest_makereport(
    item: pytest.Item,
) -> Generator[None, pytest.TestReport, pytest.TestReport]:
    """Add the container PDP's log to the report of a failed test that used it."""
    report = yield
    started = getattr(item, "funcargs", {}).get(CONTAINER_PDP_FIXTURE)
    if report.when == "call" and report.failed and isinstance(started, ContainerPdp):
        report.sections.append((PDP_LOG_SECTION, started.log()))
    return report


@pytest.fixture(scope="session")
def world(pytestconfig: pytest.Config) -> Iterator[ScratchWorld]:
    """Build the scratch world for the session, and delete its environment at the end."""
    api_url, pdp_url = pytestconfig.stash[E2E_URLS]
    project = AdminClient(api_url, os.environ["PERMIT_E2E_PROJECT_API_KEY"].strip())
    capture = pytestconfig.pluginmanager.getplugin("capturemanager")

    def mask(env_key: str) -> None:
        mask_in_actions(env_key, os.environ, capture)

    run_id = new_run_id(os.environ)
    project_id = os.environ["PERMIT_E2E_PROJECT_ID"].strip()
    with scratch_world(project, project_id, run_id, on_env_key=mask, pdp_url=pdp_url) as built:
        note_origin(built.api_url, CONTROL_PLANE)
        note_origin(built.pdp_url, PDP)
        yield built


@pytest.fixture(scope="session")
def container_pdp(world: ScratchWorld) -> Iterator[ContainerPdp]:
    """Run a PDP container for the scratch environment, removed before the environment is.

    The image is the pinned one unless PERMIT_E2E_PDP_IMAGE names another.
    """
    name = f"{world.environment_key}-pdp"
    image = pdp_image(os.environ)
    with run_container_pdp(name, world.api_key, world.api_url, image=image) as started:
        note_origin(started.url, PDP)
        yield started
