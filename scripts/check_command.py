"""
Read-only check: what does Ram say about a command the app sent?

Commands from the app (Locate on Dec 8) sat on "Looking..." because Ram
never gave a word the server knows as done or failed. This reads, for one
command, the three places Ram reports progress, exactly as the server does:
  - remote/{id}/last-status/   (remote commands, per py-uconnect)
  - remote/{id}/status/        (location and deep refresh)
  - notifications/             (those whose correlationId is the command,
                                 and the first three of any kind)
and prints Ram's raw answers, so we can see its real status words. It sends
NO commands and needs no PIN.

Setup (same venv as the other scripts):
    python3 -m venv .venv && source .venv/bin/activate
    pip install py-uconnect==1.0.5
Run, with the ID from the server's "Sent the truck a command" log line
(command=...), soon after the command was sent:
    python scripts/check_command.py COMMAND_ID

Redaction is dump_trips.py's: places, names, the VIN and the account ID are
hidden, and so is any text longer than 64 characters whatever its key. The
truck's nickname is replaced too, since notification text may use it. The
same output is saved to ~/.config/ram-connect/command-check.json (readable
only by you). Send Claude what it prints.
"""
import asyncio
import getpass
import json
import os
import re
import sys
from pathlib import Path

from dump_trips import key_words, read_endpoint, shape_answers

DUMP_FILE = Path.home() / ".config" / "ram-connect" / "command-check.json"

# The server's commandIDPattern: only plain ID characters go into a URL.
COMMAND_ID_PATTERN = re.compile(r"^[A-Za-z0-9_-]{1,100}$")

# Notification and status text is written for people and may say where
# the truck is, in a sentence too short to be caught as long text, so only
# its length is kept. Ram's status words have their own fields and stay.
MESSAGE_WORDS = {"body", "message", "messages", "text", "subject", "alert", "content", "summary"}

# Enough to see how Ram words a command's result, few enough to read.
NOTIFICATIONS_SHOWN = 3

USAGE = "Usage: python scripts/check_command.py COMMAND_ID (from the server's \"Sent the truck a command\" line)"


def command_id_from(arguments):
    if len(arguments) != 2 or not COMMAND_ID_PATTERN.match(arguments[1]):
        raise SystemExit(USAGE)
    return arguments[1]


def notification_items(answer):
    """The notification list, wherever py-uconnect expects it, or []."""
    if not isinstance(answer, dict):
        return []
    notifications = answer.get("notifications")
    items = notifications.get("items") if isinstance(notifications, dict) else None
    return items if isinstance(items, list) else []


def is_message_key(key):
    return any(word in MESSAGE_WORDS for word in key_words(key))


def without_messages(value):
    """value with the text of any message-like field replaced by its length."""
    if isinstance(value, dict):
        return {
            key: f"<hidden message, {len(str(item))} characters>" if is_message_key(key) and item else without_messages(item)
            for key, item in value.items()
        }
    if isinstance(value, list):
        return [without_messages(item) for item in value]
    return value


def hide_messages(answer):
    """Ram's error answers keep their message, since it says what's wrong."""
    if isinstance(answer, dict) and "error" in answer:
        return answer
    return without_messages(answer)


def notifications_about(answer, command_id):
    """The notifications for this command, and the first few of any kind in
    Ram's order, since the first run (Dec 8) found none under the command's
    ID. An error answer stays as it is."""
    if isinstance(answer, dict) and "error" in answer:
        return answer
    items = notification_items(answer)
    return {
        "notifications_in_answer": len(items),
        "for_this_command": [
            item for item in items if isinstance(item, dict) and item.get("correlationId") == command_id
        ],
        "first_in_answer": items[:NOTIFICATIONS_SHOWN],
    }


def private_ids(api, vehicle):
    ids = {vehicle["vin"]: "<VIN>", api.uid: "<UID>"}
    nickname = str(vehicle.get("nickname") or "").strip()
    if nickname:
        ids[nickname] = "<NICKNAME>"
    return ids


async def read_command(api, command_id):
    vehicles = [vehicle for vehicle in await api.list_vehicles() if vehicle.get("vin")]
    if not vehicles:
        raise SystemExit("Logged in, but there are no vehicles on this account.")
    vehicle = vehicles[0]
    vin = vehicle["vin"]
    readers = {
        "last_status": lambda: api.get_remote_operation_last_status(vin, command_id),
        "status": lambda: api.get_remote_operation_status(vin, command_id),
        "notifications": lambda: api.get_vehicle_notifications(vin),
    }
    answers = dict(await asyncio.gather(*(read_endpoint(name, fetch) for name, fetch in readers.items())))
    answers["notifications"] = notifications_about(answers["notifications"], command_id)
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

    command_id = command_id_from(sys.argv)
    email = input("Ram app email: ").strip()
    password = getpass.getpass("Ram app password: ")
    async with API(email, password, None, BRANDS["RAM_US"]) as api:
        ids, answers = await read_command(api, command_id)

    output = json.dumps(shape_answers(answers, ids), indent=2)
    print(output)
    save(output)
    print(f"\nSaved (places hidden) to {DUMP_FILE}")


if __name__ == "__main__":
    asyncio.run(main())
