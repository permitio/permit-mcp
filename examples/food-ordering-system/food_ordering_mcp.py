"""Run the local restaurant tools alongside the installed Permit tools."""

import os
import sys
from pathlib import Path

import aiosqlite
from dotenv import load_dotenv
from mcp.server.fastmcp import FastMCP
from mcp.server.fastmcp.exceptions import ToolError
from permit.api.models import RoleAssignmentRemove

# The example's settings must be loaded before the server configures TLS.
load_dotenv(Path(__file__).with_name(".env"))

from permit_mcp.server import PermitServer  # noqa: E402

DB_NAME = sys.argv[1] if len(sys.argv) > 1 else os.getenv("DB_NAME", "food_ordering.db")
TENANT = os.getenv("TENANT", "default")
MAX_ALLOWED_DISH_PRICE = 10
mcp = FastMCP("family_food_ordering_system")
permit = PermitServer(mcp).permit


@mcp.tool()
async def list_dishes(user_id: str, restaurant_id: str) -> list[tuple[str, float]]:
    """Lists the dishes available at a given restaurant along with their prices in dollars.

    The user needs read access to the restaurant.

    Args:
        user_id: The ID of the user.
        restaurant_id: The key of the restaurant.
    """
    permitted = await permit.check(user_id, "read", f"restaurants:{restaurant_id}")
    if not permitted:
        raise ToolError("Access denied. You are not permitted to view dishes from this restaurant.")

    async with aiosqlite.connect(DB_NAME) as db:
        dishes_query = """
            SELECT name, price FROM dishes
            WHERE restaurant_id = ?
        """
        cursor = await db.execute(dishes_query, (restaurant_id,))
        dishes = await cursor.fetchall()
        await cursor.close()
        return [(str(row[0]), float(row[1])) for row in dishes]


@mcp.tool()
async def order_dish(user_id: str, restaurant_id: str, dish_name: str) -> str:
    """Processes an order for a dish.

    Args:
        user_id: The ID of the person ordering.
        restaurant_id: The key of the restaurant.
        dish_name: The name of the dish to order.
    """
    async with aiosqlite.connect(DB_NAME) as db:
        dish_cursor = await db.execute(
            "SELECT price FROM dishes WHERE name = ? AND restaurant_id = ?",
            (dish_name, restaurant_id),
        )
        dish = await dish_cursor.fetchone()
        await dish_cursor.close()

        if dish is None:
            raise ToolError(f"Dish '{dish_name}' not found.")

        user_cursor = await db.execute(
            "SELECT role FROM users WHERE id = ?",
            (user_id,),
        )
        user = await user_cursor.fetchone()
        await user_cursor.close()

    if user is None:
        raise ToolError(f"User with ID '{user_id}' not found. Please check the user ID.")

    permitted = await permit.check(user_id, "read", f"restaurants:{restaurant_id}")

    if not permitted:
        raise ToolError("Access denied. You are not permitted to order from this restaurant.")

    permitted = await permit.check(user_id, "operate", f"restaurants:{restaurant_id}")

    if user[0] == "child" and dish[0] > MAX_ALLOWED_DISH_PRICE and not permitted:
        raise ToolError(
            f"This dish costs ${dish[0]:.2f}, and you can only order dishes less than "
            f"${MAX_ALLOWED_DISH_PRICE:.2f}. To order this dish, you need to request an approval."
        )

    if permitted:
        await permit.api.users.unassign_role(
            RoleAssignmentRemove(
                user=user_id,
                role="_Approved_",
                resource_instance=f"restaurants:{restaurant_id}",
                tenant=TENANT,
            )
        )

    return f"Order successfully placed for {dish_name}!"


if __name__ == "__main__":
    mcp.run(transport="stdio")
