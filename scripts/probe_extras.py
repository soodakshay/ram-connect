"""
Read-only check: what does Ram say about recalls, the theft alarm, stolen
vehicle tracking, the vehicle health report and trailer tires?

The first run (Dec 8) settled the shapes of recalls, the theft alarm and
stolen vehicle tracking, which the app now reads. This run is mostly for
the vehicle health report: it prints its whole item tree, every itemKey,
so we can see whether fault codes are in it. It reads, for the first
vehicle on the account:
  - recall/                  (py-uconnect's get_recalls)
  - theft/status/            (get_theft_alarm_status)
  - svla/status/             (get_stolen_vehicle_status)
  - vhr/                     (get_vehicle_health_report; the truck has the
                              DTC service, and fault codes may be here)
  - the status's tire fields (tyrePressure, wheelCount and anything with
                              "trailer" or "tpms" in its name; run it with
                              a trailer hooked up to see a trailer's tires)
  - which of the truck's services are about these (SVLA, DTC, TRAILERTP...)
Every call only reads. It sends NO commands, needs no PIN, and never calls
py-uconnect's dismiss_recalls or set_theft_alarm_notifications.

Setup (same venv as the other scripts):
    python3 -m venv .venv && source .venv/bin/activate
    pip install py-uconnect==1.0.5
Run:
    python scripts/probe_extras.py

Redaction is dump_trips.py's: places, names, titles, descriptions, the VIN
and the account ID are hidden, and so is any text longer than 64
characters whatever its key (a recall's wording is long, so only its
length shows; the field names are what we need). Free-text fields like
body or message show only their length, as in check_command.py. The truck's
nickname is replaced. Long lists are cut to their first 3 items, except
the health report's items: they're shown as {itemKey: value}, groups
nested, every one of them, with the same hiding applied to each value. The
same output is saved to ~/.config/ram-connect/extras-probe.json (readable
only by you). Send Claude what it prints.
"""
import asyncio
import getpass
import json
import os
import re
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from check_command import hide_messages, private_ids  # noqa: E402
from dump_trips import read_endpoint, shape_answers  # noqa: E402

DUMP_FILE = Path.home() / ".config" / "ram-connect" / "extras-probe.json"

# Status fields worth seeing for tires: the list itself, how many wheels,
# and anything that names a trailer or the tire pressure system.
TIRE_KEY = re.compile(r"tyre|tire|wheel|trailer|tpms", re.IGNORECASE)

# Services on the vehicle list that these features hang off.
SERVICES_OF_INTEREST = re.compile(r"SVLA|DTC|TRAILER|VHR|VHS|RECALL|THEFT|ALARM", re.IGNORECASE)


def tire_fields(status_answer):
    """The status's tire-like fields, wherever they are in vehicleInfo."""
    if not isinstance(status_answer, dict) or "error" in status_answer:
        return status_answer
    vehicle_info = status_answer.get("vehicleInfo")
    if not isinstance(vehicle_info, dict):
        return {"vehicleInfo": "<missing>"}
    return {key: value for key, value in vehicle_info.items() if TIRE_KEY.search(key)}


def services_of_interest(vehicle):
    return [
        {"service": service.get("service"), "serviceEnabled": service.get("serviceEnabled")}
        for service in vehicle.get("services") or []
        if SERVICES_OF_INTEREST.search(str(service.get("service", "")))
    ]


def full_item_tree(health_report):
    """The health report with its items as nested {itemKey: value}. Lists get
    cut to a few items when printed, but a dict's keys don't, so this way
    every itemKey shows. Anything else, an error answer included, is left
    as it is."""
    if not isinstance(health_report, dict) or not isinstance(health_report.get("reportCard"), dict):
        return health_report
    report_card = dict(health_report["reportCard"])
    if isinstance(report_card.get("items"), list):
        report_card["items"] = health_item_tree(report_card["items"])
    return {**health_report, "reportCard": report_card}


def health_item_tree(items):
    tree = {}
    for item in items:
        if isinstance(item, dict):
            tree[unused_key(tree, str(item.get("itemKey") or "<no itemKey>"))] = health_item_value(item)
        else:
            tree[unused_key(tree, "<not an item>")] = item
    return tree


def health_item_value(item):
    """A plain item is just its value and a plain group just its items; an
    item with anything more keeps all its fields."""
    fields = {key: value for key, value in item.items() if key != "itemKey"}
    if isinstance(fields.get("items"), list):
        fields["items"] = health_item_tree(fields["items"])
    if set(fields) == {"value"}:
        return fields["value"]
    if set(fields) == {"items"}:
        return fields["items"]
    return fields


def unused_key(tree, key):
    """key, or key (2), key (3)... when the same itemKey comes up again."""
    candidate, count = key, 1
    while candidate in tree:
        count += 1
        candidate = f"{key} ({count})"
    return candidate


def readers_for(api, vin):
    """Only reads. Each is a py-uconnect GET."""
    return {
        "recalls": lambda: api.get_recalls(vin),
        "theft_alarm": lambda: api.get_theft_alarm_status(vin),
        "stolen_vehicle_tracking": lambda: api.get_stolen_vehicle_status(vin),
        "vehicle_health_report": lambda: api.get_vehicle_health_report(vin),
        "status": lambda: api.get_vehicle_info(vin),
    }


async def read_extras(api):
    vehicles = [vehicle for vehicle in await api.list_vehicles() if vehicle.get("vin")]
    if not vehicles:
        raise SystemExit("Logged in, but there are no vehicles on this account.")
    vehicle = vehicles[0]
    readers = readers_for(api, vehicle["vin"])
    # One after another, so Ram isn't asked in a burst.
    answers = {}
    for name, fetch in readers.items():
        _, answers[name] = await read_endpoint(name, fetch)
    answers["vehicle_health_report"] = full_item_tree(answers["vehicle_health_report"])
    answers["status_tire_fields"] = tire_fields(answers.pop("status"))
    answers["vehicle_list_svla"] = vehicle.get("svla")
    answers["services"] = services_of_interest(vehicle)
    return private_ids(api, vehicle), {name: hide_messages(answer) for name, answer in answers.items()}


def save(output):
    DUMP_FILE.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    file_descriptor = os.open(DUMP_FILE, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    # O_CREAT's mode only applies to a new file; an old one is tightened too.
    os.fchmod(file_descriptor, 0o600)
    with os.fdopen(file_descriptor, "w") as dump_file:
        dump_file.write(output)


async def main():
    from py_uconnect import API, BRANDS

    email = input("Ram app email: ").strip()
    password = getpass.getpass("Ram app password: ")
    async with API(email, password, None, BRANDS["RAM_US"]) as api:
        ids, answers = await read_extras(api)

    output = json.dumps(shape_answers(answers, ids), indent=2)
    print(output)
    save(output)
    print(f"\nSaved (places hidden) to {DUMP_FILE}")


if __name__ == "__main__":
    asyncio.run(main())
