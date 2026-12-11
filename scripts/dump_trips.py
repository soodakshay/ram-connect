"""
Read-only check: how do we get Ram's trip history?

The official app shows past trips with their date and time. The first run
(Dec 8) showed that `tripreport/trips/last/` works, but the trip list and the
weekly summary answer HTTP 400 without query parameters, and nobody has
written down which ones they want. This run:
  - tries a few likely time ranges on the trip list and the weekly summary,
  - asks for the two trips before the last one by ID (the last one was
    "200", so they may be numbered),
  - reads the eco-coaching trip list, which takes a time range in its body.
Ram's error messages are kept, since they often name the missing parameter.
Everything here only reads. The eco-coaching list is a POST, but it's a
search, not a command. It sends NO commands and needs no PIN.

Setup (same venv as the other scripts):
    python3 -m venv .venv && source .venv/bin/activate
    pip install py-uconnect==1.0.5
Run:
    python scripts/dump_trips.py

What it prints has every place hidden: coordinates, addresses, place names
and route lines become "<hidden number>" or "<hidden text>", keeping only
their type. Any text longer than 64 characters is hidden too, whatever its
field is called, because the first run let an encoded route through (error
messages may be up to 400). The VIN and account ID are replaced. Times,
distances, durations and fuel figures are kept. Long lists are cut to their
first 3 items. The same output is saved to ~/.config/ram-connect/trips-shape.json
(readable only by you). Send Claude what it prints.
"""
import asyncio
import getpass
import json
import os
import re
import time
from pathlib import Path

DUMP_FILE = Path.home() / ".config" / "ram-connect" / "trips-shape.json"

# A key with any of these words in it hides everything under it. Keys are
# split into words ("startLatitude" is "start" and "latitude"), so that
# "accumulatedDistance" or "velocity" aren't hidden by mistake.
HIDDEN_WORDS = {
    "lat", "latitude", "lon", "lng", "longitude", "coordinate", "coordinates",
    "coords", "geo", "gps", "address", "street", "city", "province", "postal",
    "zip", "zipcode", "postcode", "country", "polyline", "geometry", "waypoint",
    "waypoints", "route", "path", "track", "poi", "place", "places",
    "destination", "location", "locations", "position", "vin", "uid", "email",
    "phone", "name", "nickname", "description", "title", "licence", "license",
    "plate", "map", "encoded", "timezone", "municipality", "url",
}

# Any text longer than this is hidden whatever its key: encoded routes
# ("encodedMapData" got through on the first run, Dec 8) and tokens are
# long, while the dates and words worth keeping are short. Error answers
# keep more, because Ram's error messages say what's wrong.
LONGEST_TEXT_KEPT = 64
LONGEST_ERROR_TEXT_KEPT = 400

# A text value that looks like "45.4215, -75.6972" is hidden wherever it is.
COORDINATE_PAIR = re.compile(r"-?\d{1,3}\.\d{3,}\s*[,;]\s*-?\d{1,3}\.\d{3,}")

LIST_ITEMS_SHOWN = 3
THIRTY_DAYS_IN_MS = 30 * 24 * 60 * 60 * 1000


def key_words(key):
    return [word.lower() for word in re.findall(r"[A-Z]?[a-z]+|[A-Z]+(?![a-z])|\d+", key)]


def is_hidden_key(key):
    return any(word in HIDDEN_WORDS for word in key_words(key))


def hidden_placeholder(value):
    if isinstance(value, bool):
        return "<hidden true/false>"
    if isinstance(value, (int, float)):
        return "<hidden number>"
    if isinstance(value, str):
        return "<hidden text>"
    return "<hidden>"


def without_ids(text, ids):
    for secret, placeholder in ids.items():
        if secret:
            text = text.replace(secret, placeholder)
    return text


def shape(value, ids, longest, hide=False):
    """Returns value with places hidden and long lists cut, keeping its structure."""
    if isinstance(value, dict):
        return {key: shape(item, ids, longest, hide or is_hidden_key(key)) for key, item in value.items()}
    if isinstance(value, list):
        kept = [shape(item, ids, longest, hide) for item in value[:LIST_ITEMS_SHOWN]]
        if len(value) > LIST_ITEMS_SHOWN:
            kept.append(f"... {len(value) - LIST_ITEMS_SHOWN} more")
        return kept
    if value is None:
        return None
    if isinstance(value, str) and len(value) > longest:
        return f"<hidden long text, {len(value)} characters>"
    if hide or (isinstance(value, str) and COORDINATE_PAIR.search(value)):
        return hidden_placeholder(value)
    if isinstance(value, str):
        return without_ids(value, ids)
    return value


def is_error_answer(answer):
    return isinstance(answer, dict) and "error" in answer


def shape_answers(answers, ids):
    return {
        name: shape(answer, ids, LONGEST_ERROR_TEXT_KEPT if is_error_answer(answer) else LONGEST_TEXT_KEPT)
        for name, answer in answers.items()
    }


async def read_endpoint(name, fetch):
    from py_uconnect.exceptions import APIError

    try:
        return name, await fetch()
    except APIError as err:
        return name, {"error": f"HTTP {err.status}", "body": err.body}


def trip_services(vehicle):
    """The vehicle list's entries for trip-related services, as they are."""
    return [
        service for service in vehicle.get("services") or []
        if "TRIP" in str(service.get("service", "")).upper()
    ]


def last_trip_number(answer):
    """The last trip's ID as a number, or None. The first run showed "200"."""
    data = answer.get("Data") if isinstance(answer, dict) else None
    trip_id = str((data or {}).get("tripId", ""))
    return int(trip_id) if trip_id.isdigit() else None


def time_range_queries(now_in_ms):
    """Query strings to try on the trip list and summary. The eco-coaching
    calls take since/till in milliseconds, so those come first."""
    since = str(now_in_ms - THIRTY_DAYS_IN_MS)
    till = str(now_in_ms)
    return {
        "since_till": {"since": since, "till": till},
        "since_till_offset_size": {"since": since, "till": till, "offset": "0", "size": "20"},
        "since_till_offset_limit": {"since": since, "till": till, "offset": "0", "limit": "20"},
        "startDate_endDate": {"startDate": since, "endDate": till},
        "from_to": {"from": since, "to": till},
    }


def readers_for(api, vin):
    queries = time_range_queries(int(time.time() * 1000))
    readers = {"last_trip": lambda: api.get_last_trip(vin)}
    for name, query in queries.items():
        readers[f"trips_{name}"] = lambda query=query: api.get_trips(vin, query)
    readers["summary_weekly_since_till"] = lambda: api.get_trip_summary(vin, "weekly", queries["since_till"])
    readers["eco_coaching_trips"] = lambda: api.get_eco_coaching_trips(vin)
    return readers


async def read_trips(api):
    vehicles = [vehicle for vehicle in await api.list_vehicles() if vehicle.get("vin")]
    if not vehicles:
        raise SystemExit("Logged in, but there are no vehicles on this account.")
    vin = vehicles[0]["vin"]
    readers = readers_for(api, vin)
    answers = dict(await asyncio.gather(*(read_endpoint(name, fetch) for name, fetch in readers.items())))

    number = last_trip_number(answers["last_trip"])
    for earlier in (1, 2):
        if number and number > earlier:
            trip_id = str(number - earlier)
            name, answer = await read_endpoint(f"trip_{trip_id}", lambda trip_id=trip_id: api.get_trip(vin, trip_id))
            answers[name] = answer
    answers["trip_services"] = trip_services(vehicles[0])
    return {vin: "<VIN>", api.uid: "<UID>"}, answers


def save(output):
    DUMP_FILE.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    file_descriptor = os.open(DUMP_FILE, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(file_descriptor, "w") as dump_file:
        dump_file.write(output)


async def main():
    from py_uconnect import API, BRANDS

    email = input("Ram app email: ").strip()
    password = getpass.getpass("Ram app password: ")
    async with API(email, password, None, BRANDS["RAM_US"]) as api:
        ids, answers = await read_trips(api)

    output = json.dumps(shape_answers(answers, ids), indent=2)
    print(output)
    save(output)
    print(f"\nSaved (places hidden) to {DUMP_FILE}")


if __name__ == "__main__":
    asyncio.run(main())
