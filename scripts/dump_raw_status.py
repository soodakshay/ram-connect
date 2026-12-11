"""
Read-only check: does the cloud know about climate settings for remote start?

py-uconnect only keeps the fields it understands, so `check_uconnect_login.py`
can't show a climate command it doesn't know about. This prints the raw
answers of a few read-only endpoints, looking for anything about climate,
seats, the steering wheel or defrost. It sends NO commands and needs no PIN.

Setup (same venv as the other scripts):
    python3 -m venv .venv && source .venv/bin/activate
    pip install py-uconnect==1.0.5
Run:
    python scripts/dump_raw_status.py

It prints the truck's services and the climate-related fields only. The full
answers are saved to ~/.config/ram-connect/raw-status.json (readable only by
you), with the VIN, location and personal details removed, in case Claude
needs to see more. Send Claude what it prints.
"""
import asyncio
import getpass
import json
import os
import re
from pathlib import Path

from py_uconnect import API, BRANDS
from py_uconnect.exceptions import APIError

DUMP_FILE = Path.home() / ".config" / "ram-connect" / "raw-status.json"

# Keys whose values are personal and never leave this machine. Compared lowercase.
PERSONAL_KEYS = {
    "vin", "uid", "nickname", "email", "firstname", "lastname", "phone",
    "phonenumber", "address", "address1", "address2", "street", "city",
    "postalcode", "zipcode", "zip", "latitude", "longitude", "lat", "lon",
    "lng", "token", "licenceplatenumber", "licenseplatenumber",
    "emergencycontacts",
}

# "wheel" alone would match every tire pressure, so look for "steer" instead.
CLIMATE_WORDS = re.compile(
    r"hvac|climat|temp|seat|steer|defrost|defog|ventil|comfort|precond|"
    r"remote.?start|fan|heat|cool",
    re.IGNORECASE,
)


def redact(value, vin):
    if isinstance(value, dict):
        return {
            key: "<redacted>" if key.lower() in PERSONAL_KEYS else redact(item, vin)
            for key, item in value.items()
        }
    if isinstance(value, list):
        return [redact(item, vin) for item in value]
    if isinstance(value, str):
        return value.replace(vin, "<VIN>")
    return value


def climate_fields(value, path=""):
    """Yields (path, value) for every leaf whose path or text mentions climate."""
    if isinstance(value, dict):
        for key, item in value.items():
            yield from climate_fields(item, f"{path}.{key}" if path else key)
    elif isinstance(value, list):
        for index, item in enumerate(value):
            yield from climate_fields(item, f"{path}[{index}]")
    elif CLIMATE_WORDS.search(path) or (isinstance(value, str) and CLIMATE_WORDS.search(value)):
        yield path, value


async def read_endpoint(name, fetch):
    try:
        return name, await fetch()
    except APIError as err:
        return name, {"error": f"HTTP {err.status}"}


async def read_everything(api):
    vehicles = [vehicle for vehicle in await api.list_vehicles() if vehicle.get("vin")]
    if not vehicles:
        raise SystemExit("Logged in, but there are no vehicles on this account.")
    truck = vehicles[0]
    vin = truck["vin"]
    readers = {
        "status": lambda: api.get_vehicle_info(vin),
        "remote_status": lambda: api.get_remote_status(vin),
        "remote_climate_configuration": lambda: api.get_remote_climate_configuration(vin),
        "preferences": lambda: api.get_vehicle_preferences(vin),
        "equipment": lambda: api.get_vehicle_equipment(vin),
    }
    results = await asyncio.gather(*(read_endpoint(name, fetch) for name, fetch in readers.items()))
    answers = {"vehicle_list_item": truck, **dict(results)}
    return vin, len(vehicles), answers


def save_dump(answers):
    DUMP_FILE.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    file_descriptor = os.open(DUMP_FILE, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(file_descriptor, "w") as dump_file:
        json.dump(answers, dump_file, indent=2)


def print_services(truck):
    print("\n=== Services (raw, from the vehicle list)")
    for service in truck.get("services") or []:
        print("  " + json.dumps(service, sort_keys=True))


def print_climate_fields(answers):
    for name, answer in answers.items():
        if name == "vehicle_list_item":
            continue
        print(f"\n=== {name}")
        if "error" in answer:
            print(f"  not available: {answer['error']}")
            continue
        fields = list(climate_fields(answer))
        if not fields:
            print(f"  no climate fields (top-level keys: {', '.join(answer) or 'none'})")
        for path, value in fields:
            print(f"  {path} = {json.dumps(value)}")


async def main():
    email = input("Ram app email: ").strip()
    password = getpass.getpass("Ram app password: ")
    async with API(email, password, None, BRANDS["RAM_US"]) as api:
        vin, vehicle_count, answers = await read_everything(api)
    answers = redact(answers, vin)
    if vehicle_count > 1:
        print(f"Note: {vehicle_count} vehicles on the account, showing the first.")
    print_services(answers["vehicle_list_item"])
    print_climate_fields(answers)
    save_dump(answers)
    print(f"\nFull answers (VIN, location and personal details removed): {DUMP_FILE}")


asyncio.run(main())
