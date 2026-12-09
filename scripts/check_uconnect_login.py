"""
Read-only check: can py-uconnect log in to your Ram account and see your truck?
Sends NO commands (no start/unlock). The PIN is not needed.

Setup:
    python3 -m venv .venv && source .venv/bin/activate
    pip install py-uconnect==1.0.5
Run:
    python scripts/check_uconnect_login.py
"""
import asyncio
import getpass

from py_uconnect import Client
from py_uconnect.brands import RAM_US

# py-uconnect has no separate regional config, so use the US endpoint.
REGIONS = [("RAM_US", RAM_US)]


async def try_region(name, brand, email, password):
    print(f"\n--- Trying {name} ---")
    try:
        # No PIN: it is only needed for commands, and this sends none.
        async with Client(email, password, None, brand) as client:
            vehicles = await client.refresh()
            if not vehicles:
                print("Logged in, but no vehicles on this account/region.")
                return False
            for v in vehicles.values():
                print(v.to_json(indent=2))
            return True
    except Exception as e:
        print(f"Failed: {type(e).__name__}: {e}")
        return False


async def main():
    email = input("Ram app email: ").strip()
    password = getpass.getpass("Ram app password: ")
    for name, brand in REGIONS:
        if await try_region(name, brand, email, password):
            print(f"\nSUCCESS with {name}. Send Claude the output (remove the VIN if you like).")
            return
    print("\nNo region worked. Send Claude the errors above.")


asyncio.run(main())
