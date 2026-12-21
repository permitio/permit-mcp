"""Configuration of the Permit MCP server: `Settings`, read from code or the environment."""

import dataclasses
import os
import re
import urllib.parse
from collections.abc import Mapping
from ipaddress import ip_address
from typing import Self

from permit_mcp._log import get_logger, redact

logger = get_logger(__name__)

DEFAULT_API_URL = "https://api.permit.io"
DEFAULT_PDP_URL = "https://cloudpdp.api.permit.io"
BEARER_TOKEN = re.compile(r"[A-Za-z0-9._~+/-]+=*")

ENV_VARS: Mapping[str, str] = {
    "api_key": "PERMIT_API_KEY",
    "discovery_api_key": "PERMIT_DISCOVERY_API_KEY",
    "resource": "PERMIT_RESOURCE",
    "tenant": "PERMIT_TENANT",
    "api_url": "PERMIT_API_URL",
    "pdp_url": "PERMIT_PDP_URL",
    "access_request_element": "PERMIT_ACCESS_REQUEST_ELEMENT",
    "operation_approval_element": "PERMIT_OPERATION_APPROVAL_ELEMENT",
    "user": "PERMIT_MCP_USER",
    "mode": "PERMIT_MCP_MODE",
}

# The 0.1 variables, which are no longer read, and the setting that replaced each.
# None: no replacement, the value now comes from the API key.
_LEGACY_VARS: Mapping[str, str | None] = {
    "TENANT": "tenant",
    "RESOURCE_KEY": "resource",
    "PROJECT_ID": None,
    "ENV_ID": None,
    "ACCESS_ELEMENTS_CONFIG_ID": "access_request_element",
    "OPERATION_ELEMENTS_CONFIG_ID": "operation_approval_element",
}


class ConfigError(Exception):
    """The configuration is missing a value or has an invalid one.

    The message names the setting, its environment variable, and how to fix it.
    """


@dataclasses.dataclass(frozen=True, kw_only=True)
class Settings:
    """What the server needs to reach Permit and which objects its tools manage.

    The server asks the Permit API for the key's scope. Discovery calls can select
    projects and environments within that scope. Construction validates and registers the API
    key for redaction, so the key never appears in a log record or an error message. The
    key is left out of `repr()` too.

    Attributes:
        api_key: Permit API key (`PERMIT_API_KEY`). Use an environment key for
            standard or mixed mode.
        resource: Key of the resource type managed by access workflows, such as "documents"
            (`PERMIT_RESOURCE`).
        tenant: Key of the tenant the tools work in (`PERMIT_TENANT`).
        api_url: Base URL of the Permit API (`PERMIT_API_URL`), `https://api.permit.io` by
            default. HTTPS is required except for localhost and loopback IPs.
        pdp_url: Base URL of the Permit PDP that answers permission checks
            (`PERMIT_PDP_URL`): the cloud PDP, `https://cloudpdp.api.permit.io`, by default,
            or a container PDP.
        access_request_element: ID or key of the User Management element whose access
            requests the access-request tools manage (`PERMIT_ACCESS_REQUEST_ELEMENT`).
            When unset, those tools are not registered.
        operation_approval_element: ID or key of the Approval Management element whose
            operation approvals the operation-approval tools manage
            (`PERMIT_OPERATION_APPROVAL_ELEMENT`). When unset, those tools are not registered.
        user: Key of the caller identified by the `permit-mcp` command (`PERMIT_MCP_USER`).
        mode: `standard` for access workflows, `discovery` for read-only catalog tools or
            `mixed` for both (`PERMIT_MCP_MODE`). Restrict the latter two to trusted operators.
        discovery_api_key: Optional key used only for discovery GETs in mixed mode
            (`PERMIT_DISCOVERY_API_KEY`). When unset, discovery uses `api_key`.

    """

    api_key: str = dataclasses.field(repr=False)
    resource: str = ""
    tenant: str = "default"
    api_url: str = DEFAULT_API_URL
    pdp_url: str = DEFAULT_PDP_URL
    access_request_element: str | None = None
    operation_approval_element: str | None = None
    user: str | None = None
    mode: str = "standard"
    discovery_api_key: str | None = dataclasses.field(default=None, repr=False)

    def __post_init__(self) -> None:
        """Validate every value and normalize the URLs.

        Raises:
            ConfigError: A required value is empty, a value is invalid, or neither element
                is set in standard or mixed mode. The message never contains a URL value.

        """
        self._validate_credentials()
        if not self.tenant.strip():
            msg = f"{_describe('tenant')} is empty. Set it to a non-empty value."
            raise ConfigError(msg)
        for name in ("access_request_element", "operation_approval_element", "user"):
            value = getattr(self, name)
            if value is not None and not value.strip():
                msg = (
                    f"{_describe(name)} is empty. Set it to a non-empty value, or leave it "
                    "unset (None)."
                )
                raise ConfigError(msg)
        object.__setattr__(self, "api_url", _validate_url("api_url", self.api_url, DEFAULT_API_URL))
        object.__setattr__(self, "pdp_url", _validate_url("pdp_url", self.pdp_url, DEFAULT_PDP_URL))
        if self.mode == "discovery":
            return
        if not self.resource.strip():
            msg = f"{_describe('resource')} is empty. Set it to a non-empty value."
            raise ConfigError(msg)
        if self.access_request_element is None and self.operation_approval_element is None:
            msg = (
                f"Neither {ENV_VARS['access_request_element']} nor "
                f"{ENV_VARS['operation_approval_element']} is set, so no access-request or "
                "operation-approval tool would be available. Set one or both to the ID or key "
                "of the Permit Elements configuration (User Management element for access "
                "requests, Approval Management element for operation approvals)."
            )
            raise ConfigError(msg)

    def _validate_credentials(self) -> None:
        redact(self.api_key)
        if self.discovery_api_key is not None:
            redact(self.discovery_api_key)
        if self.mode not in ("standard", "discovery", "mixed"):
            msg = f"Set {_describe('mode')} to 'standard', 'discovery' or 'mixed'."
            raise ConfigError(msg)
        if self.discovery_api_key is not None and self.mode != "mixed":
            msg = "Set PERMIT_DISCOVERY_API_KEY only with PERMIT_MCP_MODE=mixed."
            raise ConfigError(msg)
        for name, key in (("api_key", self.api_key), ("discovery_api_key", self.discovery_api_key)):
            if key is not None and not BEARER_TOKEN.fullmatch(key):
                msg = f"{_describe(name)} must be a single valid Bearer token."
                raise ConfigError(msg)

    @classmethod
    def from_env(cls, environ: Mapping[str, str] | None = None, **overrides: str | None) -> Self:
        """Build settings from the environment, with values passed in code taking precedence.

        A value passed in `overrides` that is not None wins over the environment. An
        environment variable that is empty or only whitespace counts as unset, and the
        others are used without surrounding whitespace. The 0.1 variables (TENANT,
        RESOURCE_KEY, PROJECT_ID, ENV_ID, ACCESS_ELEMENTS_CONFIG_ID,
        OPERATION_ELEMENTS_CONFIG_ID) are not read: when one is set and its replacement is
        not, one warning names the replacement.

        Args:
            environ: The environment to read; `os.environ` when None.
            **overrides: Settings by attribute name, such as `resource="documents"`.

        Returns:
            The validated settings.

        Raises:
            ConfigError: A required setting is missing or a value is invalid.
            TypeError: An override names no setting.

        """
        env = os.environ if environ is None else environ
        unknown = sorted(set(overrides) - set(ENV_VARS))
        if unknown:
            msg = f"Unknown setting(s) {', '.join(unknown)}; valid names: {', '.join(ENV_VARS)}"
            raise TypeError(msg)
        values: dict[str, str] = {}
        for name, variable in ENV_VARS.items():
            override = overrides.get(name)
            if override is not None:
                values[name] = override
            elif (from_env := env.get(variable, "").strip()) != "":
                values[name] = from_env
        _warn_about_legacy_vars(env, values)
        if "api_key" not in values:
            msg = (
                "PERMIT_API_KEY is not set. Set the environment variable, or pass api_key= in code."
            )
            raise ConfigError(msg)
        return cls(**values)


def _describe(name: str) -> str:
    return f"{name} ({ENV_VARS[name]})"


def _validate_url(name: str, value: str, example: str) -> str:
    """Return `value` without surrounding whitespace and trailing slashes.

    Raises:
        ConfigError: `value` is not an absolute http(s) URL with a host and a valid port, or
            it has credentials, a query or a fragment, or the API uses HTTP off loopback.
            The message omits the value, which could hold a secret.

    """
    value = value.strip()
    invalid = f"is not an absolute http or https URL such as {example}"
    try:
        parsed = urllib.parse.urlsplit(value)
    except ValueError:
        # An invalid IPv6 address can put the original input into the exception.
        msg = f"{_describe(name)} {invalid}."
        raise ConfigError(msg) from None
    if (
        parsed.scheme not in {"http", "https"}
        or not parsed.hostname
        or not value.isprintable()
        or " " in parsed.netloc
        or "\\" in parsed.netloc
    ):
        problem = invalid
    elif "@" in parsed.netloc:
        problem = "contains credentials (user:password@); remove them"
    elif "?" in value or "#" in value:
        problem = "has a query or fragment; remove it, the server appends API paths to this URL"
    elif not _has_valid_port(parsed):
        problem = "has an invalid port; use a number from 0 to 65535, or none"
    elif name == "api_url" and parsed.scheme == "http" and not is_loopback(parsed):
        problem = "must use HTTPS except for localhost or a loopback IP address"
    else:
        return value.rstrip("/")
    msg = f"{_describe(name)} {problem}."
    raise ConfigError(msg)


def is_loopback(parsed: urllib.parse.SplitResult) -> bool:
    """Check the full authority of a validated URL for a local target without DNS."""
    # Some Python versions ignore text outside IPv6 brackets when reading .hostname.
    host = parsed.netloc
    if parsed.port is not None:
        host = host.rsplit(":", 1)[0]
    if host.lower() == "localhost":
        return True
    if host.startswith("[") and host.endswith("]"):
        host = host[1:-1]
    try:
        return "%" not in host and ip_address(host).is_loopback
    except ValueError:
        return False


def _has_valid_port(parsed: urllib.parse.SplitResult) -> bool:
    try:
        _ = parsed.port
    except ValueError:
        return False
    return True


def _warn_about_legacy_vars(env: Mapping[str, str], values: Mapping[str, str]) -> None:
    """Log one warning listing every 0.1 variable that is set and not replaced."""
    notes: list[str] = []
    for legacy, replacement in _LEGACY_VARS.items():
        if not env.get(legacy, "").strip():
            continue
        if replacement is None:
            notes.append(
                f"{legacy} is no longer needed: the project and environment come from the API key"
            )
        elif replacement not in values:
            notes.append(f"{legacy} is no longer read: set {ENV_VARS[replacement]} instead")
    if notes:
        logger.warning("Ignoring permit-mcp 0.1 configuration: %s.", "; ".join(notes))
