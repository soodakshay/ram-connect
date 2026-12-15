# ram-connect

A self-hosted web app for a Ram 1500 with Ram Connect. It talks to the same
Stellantis cloud API as the official Ram app, so you can start the truck,
lock it, check its tires, review trips and fuel use, and keep a mileage log
from a browser on your own network.

> **Unofficial.** This project is not affiliated with or endorsed by
> Stellantis or Ram. The API is not public and can change without notice.
> Use it at your own risk.

## What it does

- Remote start and stop, lock and unlock, vent, horn and lights, and locate.
- Live status: doors, fuel, tires, battery, oil, temperatures and warning lights.
- Trips with places and routes, driving stats, a monthly recap and a mileage log
  with CSV export.
- Fuel fill-ups, costs, economy, a next-fill-up estimate and a fuel check.
- Battery trend, service reminders and forecasts, recalls, and theft/stolen
  vehicle status.
- A scheduled warm-up plan (practice mode until it is enabled and an outside
  temperature is available).
- Work/personal trip tags with suggestions, plus a work-use and tax-style
  summary.
- A PWA with light/dark mode, colour themes, motion and optional command sounds.
- Touch ID / Face ID approval for commands on a device, with an optional "ask
  before commands" switch.
- Your own Alexa skill: lock, stop the engine, and start with a spoken voice
  PIN (no unlock). See `deploy/alexa/README.md`.
- An optional "ask for the Ram PIN" switch. Lock and Stop engine never ask:
  they only make the truck safer.
- Single-user, device-cookie authentication. The Ram session and PIN are kept
  sealed at rest.

## How it works

```
phone (PWA) --HTTPS--> Tailscale Serve --> ram-connect (Go) --HTTPS--> Stellantis cloud --> truck
                                             |
                                         Postgres (or in-memory)
```

The Go server serves the PWA and a small JSON API. Your Ram password is used
once to sign in; only the session token is kept, sealed with AES-256-GCM. A
device cookie authorises the browser that signed in. Postgres keeps devices,
the sealed session, trips, fuel and battery readings, service reminders,
passkeys and settings. Without `RAM_CONNECT_DATABASE_URL`, everything is kept in
memory and lost on restart.

Passkeys (Touch ID / Face ID) are off until `RAM_CONNECT_PUBLIC_URL` names the
HTTPS origin the browser uses, such as a Tailscale Serve address. The device
cookie stays the API credential either way.

## Requirements

- A Ram 1500 with an active Ram Connect or Connect Plus subscription.
- Go 1.25+ for local development, or Docker with Docker Compose v2 for the
  quick start.
- Postgres 17 for persistent data (the Docker setup starts one).
- Tailscale (recommended) if you want to reach it from outside your home.
- An HTTPS origin with a hostname (for example a Tailscale Serve URL) if you
  want Touch ID / Face ID approval.
- A 4-digit Ram PIN, entered in the app after signing in.

## Quick start with Docker

```sh
git clone https://github.com/soodakshay/ram-connect.git ram-connect
cd ram-connect
make up
```

`make up` builds the app, starts Postgres and ram-connect, and writes
`~/.config/ram-connect/compose.env` (mode 0600) with a random database password
and sealing key. Open <http://localhost:8080>, sign in with your Ram account,
and set your PIN. To use another host port:

```sh
RAM_CONNECT_PORT=8081 make up
```

To use Touch ID / Face ID, put the HTTPS origin the browser will open in
`~/.config/ram-connect/compose.env` as `RAM_CONNECT_PUBLIC_URL` (for example
`https://ram-connect.example.ts.net`), then run `make reload`. An IP address
or plain HTTP won't work, and the origin must match the address in the
browser.

Other Docker commands:

```sh
make reload                     # rebuild and replace only the app container
make down                       # stop the containers; the database volume stays
make down DOWN_FLAGS=--volumes  # stop and wipe the saved session and trips
```

Do not publish port 8080 to the internet. For remote access, put the app behind
Tailscale and use Tailscale Serve for HTTPS; see `terraform/README.md`.

## Local development

```sh
make deps    # install the test tooling and tidy modules
make db      # terminal 1: Postgres on 127.0.0.1:5433
make run     # terminal 2: the app on 0.0.0.0:8080
```

`make db` writes `~/.config/ram-connect/dev.env` (mode 0600) with the database
URL and a fresh sealing key. `make run` loads it. Without a database the app
runs in memory.

```sh
make test    # every suite, with coverage
make cover   # the same, but fails below 99.99% coverage
make vet     # go vet
```

## Configuration

Settings come from the environment:

| Variable | Default | What it does |
| --- | --- | --- |
| `RAM_CONNECT_LISTEN` | `0.0.0.0:8080` | Address the server listens on. |
| `RAM_CONNECT_DATABASE_URL` | empty | Postgres to keep state in. Empty means in-memory. |
| `RAM_CONNECT_SEALING_KEY` | empty | 32 random bytes in base64; required with a database. |
| `RAM_CONNECT_MAP_TILE_URL` | OpenStreetMap | Tile server for street maps. |
| `RAM_CONNECT_MAP_USER_AGENT` | app default | User-Agent sent to the tile server. |
| `RAM_CONNECT_PUBLIC_URL` | empty | HTTPS origin for passkeys, e.g. `https://ram-connect.example.ts.net`. Empty turns passkeys off. |
| `RAM_CONNECT_WARMUP_SENDS` | off | `on`/`true` lets the scheduled warm-up send, not just practise. |
| `RAM_CONNECT_RECEIPT_READER_URL` | empty | OpenAI-compatible API of the vision model that reads fuel receipts, e.g. LM Studio at `http://10.0.2.2:1234/v1` from the VM. Empty turns receipt scanning off. |
| `RAM_CONNECT_RECEIPT_READER_MODEL` | `google/gemma-4-12b` | The model that reads them. |
| `RAM_CONNECT_ALEXA_SKILL_ID` | empty (Alexa off) | Your own Alexa skill's ID; see `deploy/alexa/README.md`. |
| `RAM_CONNECT_ALEXA_START_PIN` | empty (no voice start) | Four digits spoken to start the truck by voice. Not the Ram PIN. |
| `RAM_CONNECT_PORT` | `8080` | Host port used by the Docker Compose setup. |

`RAM_CONNECT_PUBLIC_URL` must be an HTTPS origin with a hostname; an IP
address (including `127.0.0.1`) is refused. Only the lower-case origin is
kept, with a port if one was given. The WebAuthn relying party ID is the
host and the origin is `scheme://host`, so the browser must open the app at
that exact HTTPS address for passkeys to work.

Never commit the sealing key, database URL, Ram password or PIN. Losing the
sealing key means signing in again; it cannot be recovered.

## Hosting on a home server

`terraform/` builds an Ubuntu 24.04 VM with VirtualBox, installs Docker,
Compose and Tailscale, copies the working tree, and runs the app with
`restart: always`. Tailscale Serve provides HTTPS for the tailnet only; the app
still speaks plain HTTP on port 8080 inside the VM. See
[`terraform/README.md`](terraform/README.md) for the full walkthrough,
redeploy and destroy instructions, and how to set the HTTPS origin that
enables passkeys.

## Security and privacy

- The Ram password is used once and never stored or logged.
- The Ram session and PIN are sealed with AES-256-GCM using
  `RAM_CONNECT_SEALING_KEY`.
- A browser is authorised by an HttpOnly device cookie handed out at sign-in.
- Passkeys are bound to that device cookie's SHA-256 hash, and signing out
  deletes the device's passkeys. An approval token is 32 random bytes, lasts
  60 s, is single-use, and is bound to the device and the action. Ceremony
  sessions last 5 minutes and are single-use; the sign count and clone warning
  are checked, user verification is required, and only platform authenticators
  are offered. Tokens, assertions, credentials and the PIN are never logged.
- The "Ask before every command" passkey switch is a prompt on the device, not
  a server-enforced policy. The device cookie remains the API credential,
  exactly as with "Ask for the PIN": someone who steals the cookie can call the
  API without a biometric. Passkeys stop a person holding an unlocked phone
  from tapping a command, not a stolen cookie.
- The VIN, account ID, tokens and PIN are kept out of logs and error messages.
- The app is single-user and has no public endpoints beyond the PWA and its
  JSON API.
- Use Tailscale or another private network. Do not expose the app directly to
  the internet; it speaks plain HTTP behind the proxy.
- The Ram API is unofficial. Treat availability and correctness as best effort.

Please do not put a VIN, PIN, token, location or other private data in a public
issue. Report security problems privately through the repository's security
advisory feature.

## Project layout

| Path | What lives there |
| --- | --- |
| `cmd/ram-connect` | Entrypoint and wiring. |
| `cmd/devdb` | A local Postgres for development (`make db`). |
| `internal/config` | Startup settings from the environment. |
| `internal/uconnect` | Client for the Stellantis API: login, status, commands. |
| `internal/truck` | Truck actions, trips, activity, battery, fuel, service, stats. |
| `internal/store` | Devices, sealed session and trips, readings, tags, settings. |
| `internal/streetmap` | Street maps stitched from OpenStreetMap tiles. |
| `internal/warmup` | The scheduled warm-up planner and its runner. |
| `internal/server` | JSON API under `/api/`, and the embedded PWA. |
| `internal/auth` | WebAuthn passkeys: enrolment, assertions and approval tokens. |
| `web` | The PWA, embedded in the binary. |
| `deploy` | Dockerfile and Compose file. |
| `terraform` | Ubuntu VM, Docker, Tailscale and HTTPS hosting. |
| `scripts` | One-off Python probes against the real API, run by hand. |
| `docs` | Design notes, the API probe record, and the decision log. |

## Documentation

- [`docs/DEVELOPING.md`](docs/DEVELOPING.md) — architecture, conventions,
  the WebAuthn/passkey flow, testing and a feature checklist for newcomers.
- [`AGENTS.md`](AGENTS.md) — the house style and project rules.
- [`docs/HANDOFF.md`](docs/HANDOFF.md) — what was built, why, and what is next.
- [`docs/uconnect-api.md`](docs/uconnect-api.md) — what the Ram API returns.
- [`terraform/README.md`](terraform/README.md) — hosting on a home server.

## Known limitations

- The Stellantis API is unofficial and may break.
- Remote climate control is not supported by this truck's API.
- The scheduled warm-up does not send until it is explicitly enabled and an
  outside temperature is available.
- Service-worker installation needs a secure context; use the HTTPS tailnet
  address, not a plain-HTTP LAN address.
- Vibration is Android-only. iPhones have no vibration API, and the silent
  switch mutes the command sounds.
- Passkeys need the HTTPS tailnet address (a hostname, not an IP) and a device
  with a screen lock. The real WebAuthn library's finish paths (signature,
  user-presence and user-verification checks) are not unit-tested, so enrol
  with a browser virtual authenticator or a real phone before relying on it.
- The "Ask before every command" passkey switch is a device-side prompt, not a
  server-enforced policy; the device cookie is still the API credential.
- The app is single-user and does not have a multi-vehicle UI.

## License

No license has been chosen yet. Until one is added, the code is all rights
reserved.
