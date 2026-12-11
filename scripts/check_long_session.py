"""
Read-only check: will Ram's login service give us a long-lived session?

ram-connect wants to sign in once with your password, forget the password, and
keep only a session token. This checks whether your account allows that. It
sends NO commands, needs no PIN, and never writes your password anywhere.

Run scripts/check_uconnect_login.py first to find your region (RAM_US).

Setup (same venv as the other script):
    python3 -m venv .venv && source .venv/bin/activate
    pip install py-uconnect==1.0.5

1. Sign in once. This saves only the session token, to
   ~/.config/ram-connect/long-session-test.json (readable only by you):
       python scripts/check_long_session.py login RAM_US
2. Later, refresh using only the saved token. Try after 15 minutes, again
   after a couple of hours, and again tomorrow:
       python scripts/check_long_session.py refresh
3. When done, delete the token file:
       python scripts/check_long_session.py forget

Send Claude the output. Tokens are never printed.
"""
import argparse
import asyncio
import base64
import getpass
import json
import os
import sys
from datetime import UTC, datetime
from pathlib import Path

import aiohttp

from py_uconnect import BRANDS
from py_uconnect.exceptions import UconnectError

# Private helpers, so py-uconnect is pinned to 1.0.5 in the setup above.
from py_uconnect import auth

TOKEN_FILE = Path.home() / ".config" / "ram-connect" / "long-session-test.json"
TIMEOUT = aiohttp.ClientTimeout(total=30)

# 90 days. py-uconnect asks for 300 seconds and logs in again every hour.
DEFAULT_SESSION_SECONDS = 90 * 24 * 3600


async def bootstrap(session, brand, cookies):
    """Gigya sets its cookies here, including the device ID (gmid) a session
    is tied to. The web login calls it first, keeping the cookies it has."""
    await auth._gigya(
        session, brand, "GET", "accounts.webSdkBootstrap",
        {"apiKey": brand.login_api_key}, TIMEOUT, cookies,
    )


async def sign_in(session, brand, email, password, session_seconds):
    cookies = {}
    await bootstrap(session, brand, cookies)
    response = await auth._gigya(
        session, brand, "POST", "accounts.login",
        auth.GIGYA_PARAMS | {
            "APIKey": brand.login_api_key,
            "loginID": email,
            "password": password,
            "sessionExpiration": session_seconds,
            "include": "profile,data,emails,subscriptions,preferences",
        },
        TIMEOUT, cookies,
    )
    return response["sessionInfo"], cookies


async def mint_aws_credentials(session, brand, login_token, cookies):
    """The same chain ram-connect runs every hour: from the sign-in's cookies
    (so the same device) and the token, without the password."""
    await bootstrap(session, brand, cookies)
    response = await auth._gigya(
        session, brand, "POST", "accounts.getJWT",
        auth.GIGYA_PARAMS | {
            "APIKey": brand.login_api_key,
            "login_token": login_token,
            "fields": auth.JWT_FIELDS,
        },
        TIMEOUT, cookies,
    )
    id_token = response["id_token"]
    identity_id, cognito_token = await auth._exchange_token(session, brand, id_token, TIMEOUT)
    _, aws_expires_at = await auth._cognito_credentials(
        session, brand.region, identity_id, cognito_token, TIMEOUT,
    )
    return jwt_lifetime_seconds(id_token), aws_expires_at


def jwt_lifetime_seconds(jwt):
    payload = jwt.split(".")[1]
    claims = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))
    return claims.get("exp", 0) - claims.get("iat", 0)


def describe_session_info(session_info):
    """Prints what Gigya says about the session, with token values hidden."""
    for key, value in session_info.items():
        shown = "<hidden>" if "token" in key.lower() or "secret" in key.lower() else value
        print(f"  sessionInfo.{key} = {shown}")


def save_token(brand_name, login_token, cookies, session_seconds):
    TOKEN_FILE.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    record = {
        "brand": brand_name,
        "login_token": login_token,
        "cookies": cookies,
        "session_seconds": session_seconds,
        "signed_in_at": datetime.now(UTC).isoformat(),
    }
    file_descriptor = os.open(TOKEN_FILE, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(file_descriptor, "w") as token_file:
        json.dump(record, token_file)


def report_minted(jwt_seconds, aws_expires_at):
    print(f"  OK: Gigya JWT lasts {jwt_seconds} s")
    print(f"  OK: AWS credentials expire at {aws_expires_at:%Y-%m-%d %H:%M} UTC")


async def run_login(brand_name, session_seconds):
    brand = BRANDS[brand_name]
    email = input("Ram app email: ").strip()
    password = getpass.getpass("Ram app password: ")
    async with aiohttp.ClientSession() as session:
        print(f"\nSigning in to {brand_name}, asking for a {session_seconds} s session...")
        session_info, cookies = await sign_in(session, brand, email, password, session_seconds)
        describe_session_info(session_info)
        save_token(brand_name, session_info["login_token"], cookies, session_seconds)
        print(f"  Saved the session token and cookies to {TOKEN_FILE}")
        print("\nRefreshing right away with only the token and cookies...")
        report_minted(*await mint_aws_credentials(session, brand, session_info["login_token"], cookies))
    print("\nNow run `refresh` again in 15 minutes, in a couple of hours, and tomorrow.")


async def run_refresh():
    record = json.loads(TOKEN_FILE.read_text())
    signed_in_at = datetime.fromisoformat(record["signed_in_at"])
    age = datetime.now(UTC) - signed_in_at
    print(f"Token from {signed_in_at:%Y-%m-%d %H:%M} UTC, {age} old, "
          f"asked for {record['session_seconds']} s, brand {record['brand']}")
    async with aiohttp.ClientSession() as session:
        report_minted(*await mint_aws_credentials(
            session, BRANDS[record["brand"]], record["login_token"], record.get("cookies", {}),
        ))
    print("\nThe token still works without the password.")


def run_forget():
    TOKEN_FILE.unlink(missing_ok=True)
    print(f"Deleted {TOKEN_FILE}")


def parse_args():
    parser = argparse.ArgumentParser(description="Check for a long-lived Ram login session.")
    steps = parser.add_subparsers(dest="step", required=True)
    login = steps.add_parser("login", help="sign in once and save the session token")
    login.add_argument("brand", choices=["RAM_US"])
    login.add_argument("--session-seconds", type=int, default=DEFAULT_SESSION_SECONDS,
                       help="session length to ask for; -2 asks for one that never expires")
    steps.add_parser("refresh", help="refresh using only the saved token")
    steps.add_parser("forget", help="delete the saved token")
    return parser.parse_args()


def main():
    args = parse_args()
    try:
        if args.step == "login":
            asyncio.run(run_login(args.brand, args.session_seconds))
        elif args.step == "refresh":
            asyncio.run(run_refresh())
        else:
            run_forget()
    except FileNotFoundError:
        sys.exit(f"No saved token at {TOKEN_FILE}. Run `login` first.")
    except (UconnectError, KeyError) as err:
        sys.exit(f"\nFAILED: {type(err).__name__}: {err}\nSend Claude this output.")


main()
