"""Interactive terminal client for the local food ordering demo."""

import asyncio
import json
import os
from getpass import getpass

import httpx
import websockets
from dotenv import load_dotenv
from websockets.exceptions import WebSocketException

load_dotenv()
API_URL = os.getenv("DEMO_URL", "http://localhost:8000").rstrip("/")
WS_URL = API_URL.replace("http", "ws", 1)


async def login(username: str, password: str) -> str:
    """Exchange local credentials for a short-lived token."""
    async with httpx.AsyncClient() as client:
        response = await client.post(
            f"{API_URL}/token",
            data={"username": username, "password": password},
        )
        response.raise_for_status()
        token = response.json().get("access_token")
        if not isinstance(token, str) or not token:
            raise ValueError("Login did not return an access token.")
        return token


async def chat(token: str) -> None:
    """Send each prompt and wait for the server to finish the turn."""
    async with websockets.connect(
        f"{WS_URL}/ws/chat",
        additional_headers={"Authorization": f"Bearer {token}"},
    ) as websocket:
        print("Type 'exit' to quit.")
        while True:
            prompt = await asyncio.to_thread(input, "You: ")
            if prompt.lower() == "exit":
                return
            await websocket.send(json.dumps({"message": prompt}))
            while True:
                message = json.loads(await websocket.recv())
                if message["type"] == "history_update":
                    break
                print(message["content"])


async def main() -> None:
    """Prompt for credentials without echoing the password."""
    username = await asyncio.to_thread(input, "Username: ")
    password = await asyncio.to_thread(getpass, "Password: ")
    token = await login(username.strip(), password)
    await chat(token)


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except (KeyboardInterrupt, EOFError):
        print("Goodbye.")
    except (httpx.HTTPError, WebSocketException, OSError, ValueError):
        raise SystemExit("Login or chat failed. Check the server and your credentials.") from None
