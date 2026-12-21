"""Programmatic entry points must enforce the same mode as the commands."""

from __future__ import annotations

from dataclasses import replace
from typing import TYPE_CHECKING

import pytest
from food_ordering.config import Config, ConfigError, permit_sdk
from food_ordering.db import Database, User
from food_ordering.seed import seed
from food_ordering.session import build_server
from food_ordering.tools import FoodTools
from rich.console import Console

from permit_mcp import bound_user

if TYPE_CHECKING:
    from pathlib import Path

    from permit import Permit

    from tests.conftest import FakePermit


def test_direct_config_requires_standard_mode(permit: FakePermit, tmp_path: Path) -> None:
    settings = replace(permit.settings, mode="discovery")
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        Config(
            permit=settings,
            jwt_secret="s" * 32,
            db_path=tmp_path / "family.db",
            gemini_api_key="unused",
            gemini_model="unused",
        )


def test_sdk_requires_standard_mode(permit: FakePermit) -> None:
    settings = replace(permit.settings, mode="discovery")
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        permit_sdk(settings)


@pytest.mark.parametrize("user", [User("joe", "parent"), User("henry", "child")])
async def test_session_rejects_discovery_before_registration(
    permit: FakePermit, permit_client: Permit, db: Database, user: User
) -> None:
    settings = replace(permit.settings, mode="discovery")
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        build_server(settings, db, permit_client, user)
    assert permit.requests() == []


async def test_food_tools_require_standard_mode(
    permit: FakePermit, permit_client: Permit, db: Database
) -> None:
    settings = replace(permit.settings, mode="discovery")
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        FoodTools(db, permit_client, settings, bound_user("joe"), role="parent")


async def test_seed_rejects_discovery_before_writing(
    permit: FakePermit, permit_client: Permit, tmp_path: Path
) -> None:
    settings = replace(permit.settings, mode="discovery")
    path = tmp_path / "family.db"
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        await seed(Database(path), permit_client, settings, Console())
    assert not path.exists()
    assert permit.requests() == []
