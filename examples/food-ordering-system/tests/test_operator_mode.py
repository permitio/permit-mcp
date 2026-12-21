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

    from permit_mcp import Settings
    from tests.conftest import FakePermit


@pytest.fixture(params=["discovery", "mixed"])
def operator_settings(permit: FakePermit, request: pytest.FixtureRequest) -> Settings:
    return replace(permit.settings, mode=request.param)


def test_direct_config_requires_standard_mode(operator_settings: Settings, tmp_path: Path) -> None:
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        Config(
            permit=operator_settings,
            jwt_secret="s" * 32,
            db_path=tmp_path / "family.db",
            gemini_api_key="unused",
            gemini_model="unused",
        )


def test_sdk_requires_standard_mode(operator_settings: Settings) -> None:
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        permit_sdk(operator_settings)


@pytest.mark.parametrize("user", [User("joe", "parent"), User("henry", "child")])
async def test_session_rejects_operator_modes_before_registration(
    operator_settings: Settings, permit: FakePermit, permit_client: Permit, db: Database, user: User
) -> None:
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        build_server(operator_settings, db, permit_client, user)
    assert permit.requests() == []


async def test_food_tools_require_standard_mode(
    operator_settings: Settings, permit_client: Permit, db: Database
) -> None:
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        FoodTools(db, permit_client, operator_settings, bound_user("joe"), role="parent")


async def test_seed_rejects_operator_modes_before_writing(
    operator_settings: Settings, permit: FakePermit, permit_client: Permit, tmp_path: Path
) -> None:
    path = tmp_path / "family.db"
    with pytest.raises(ConfigError, match="PERMIT_MCP_MODE=standard"):
        await seed(Database(path), permit_client, operator_settings, Console())
    assert not path.exists()
    assert permit.requests() == []
