"""Concurrent first startup against one SQLite file."""

from __future__ import annotations

import asyncio
from typing import TYPE_CHECKING

from food_ordering.db import DEMO_RESTAURANTS, DEMO_USERS, Database

if TYPE_CHECKING:
    from pathlib import Path


async def test_concurrent_startup_seeds_one_complete_database(tmp_path: Path) -> None:
    path = tmp_path / "family.db"
    server = Database(path)
    seed = Database(path)

    await asyncio.gather(server.init(), seed.init())

    assert {user.username for user in await server.users()} == {name for name, _, _ in DEMO_USERS}
    assert {r.key for r in await seed.restaurants()} == {r[0] for r in DEMO_RESTAURANTS}
    for key, _, _, menu in DEMO_RESTAURANTS:
        assert {(dish.name, dish.price) for dish in await server.dishes(key)} == set(menu)
