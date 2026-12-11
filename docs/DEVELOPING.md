# Developing ram-connect

This guide is for someone new to the repository. Read the
[README](../README.md) first, then this. `AGENTS.md` has the house style and
`docs/HANDOFF.md` is the decision log: what was built, why, and what is next.

The app is a single-user controller for one Ram 1500. It is not multi-tenant
and it does not try to be a general Stellantis client.

## The shape of the app

```
phone (PWA) --HTTPS--> Tailscale Serve --> ram-connect (Go) --HTTPS--> Stellantis cloud --> truck
                                             |
                                         Postgres (or in-memory)
```

- `internal/server` serves the PWA and the JSON API.
- `internal/truck` holds the product logic: commands, trips, battery, fuel,
  service, stats, mileage, warm-up and activity.
- `internal/uconnect` is the only package that talks to Stellantis. It knows
  the login, status, trip and command shapes.
- `internal/auth` registers and checks WebAuthn passkeys for a device, using
  `go-webauthn/webauthn`.
- `internal/store` keeps devices, the sealed Ram session, trips and the
  feature data. It has a Postgres implementation and an in-memory one for
  tests and quick runs.
- `web` is the PWA. It is embedded into the binary with `go:embed`.

## Request and command flow

1. `POST /api/session` takes the Ram email and password, signs in through
   `uconnect`, seals the session and hands the browser a device cookie.
2. Every other `/api/` route is wrapped in `devices.require`. It hashes the
   cookie and checks it against the `devices` table. No cookie means `401`.
3. A command request names one of the fixed actions in
   `internal/truck/actions.go`. `truck.Send` loads the sealed session, checks
   the saved PIN, sends through `uconnect`, and records the command in the
   command log.
4. `POST /api/truck/commands` also accepts an optional 4-digit `pin` for the
   "ask for the PIN" setting. That PIN is used for that one command and is
   never saved. A refused typed PIN counts toward the 3-wrong-in-15-minutes
   guard but leaves the saved PIN alone.
5. With "ask before every command" set to a passkey, the PWA first calls
   `/api/passkeys/assert/options` and `/api/passkeys/assert`, then sends the
   returned single-use `passkeyToken` in the command body instead of a PIN.
   The server spends the token, then sends the action with the sealed saved
   PIN.
6. The PWA polls the command's progress, and the activity screen merges the
   command log with Ram's notifications.

## Packages

| Package | Responsibility |
| --- | --- |
| `cmd/ram-connect` | Reads config, opens the store, wires the server. No logic. |
| `cmd/devdb` | Starts the embedded Postgres used by `make db` and the store tests. |
| `internal/config` | `RAM_CONNECT_*` settings, defaults and redacted printing. |
| `internal/uconnect` | Stellantis login, status, trips, commands and notifications. |
| `internal/truck` | Product logic and the small store interfaces it needs. |
| `internal/store` | Postgres and in-memory state, migrations and sealing. |
| `internal/server` | HTTP handlers, device auth, JSON errors and static files. |
| `internal/streetmap` | OpenStreetMap tile fetching and stitching. |
| `internal/warmup` | Warm-up plan and the once-a-minute scheduler. |
| `internal/auth` | WebAuthn passkeys: enrolment, assertions and approval tokens. |
| `internal/receipt` | Fuel receipt photos: the queue, its background reader and the vision model client. |
| `web` | The PWA: HTML, CSS, JS and icons. |
| `terraform` | A hosted Ubuntu VM with Docker, Tailscale and HTTPS. |

Consumers define the store interfaces (`server.DeviceStore`,
`truck.TripStore`, `truck.FuelStore`, `warmup.Store`, and so on). `store`
implements them; `truck` and `server` do not import `store` for behaviour.

## Data and secrets

- Postgres is used when `RAM_CONNECT_DATABASE_URL` is set; otherwise the app
  uses `store.Memory`. The memory store loses everything on restart.
- Schema changes are new numbered files in `internal/store/migrations/`.
  Never edit an old migration. The runner applies each file once, in order.
- The Ram session is stored only sealed (AES-256-GCM, key from
  `RAM_CONNECT_SEALING_KEY`). Trips, trip tags and service notes are sealed
  too, each with its own purpose string so one cannot be opened as another.
- Passkey credentials are not sealed: they are public keys, scoped to the
  device cookie's hash. The device cookie itself is never stored, only its
  hash.
- The sealing key and database URL never go in the repository. For Docker,
  `make up` writes `~/.config/ram-connect/compose.env` (mode 0600).
- The device cookie is the only browser credential. It is HttpOnly,
  SameSite=Strict, and lasts 90 days.
- Do not log the VIN, account ID, PIN, tokens, passkey assertions or
  credentials, or locations. Errors from `uconnect` name the host, not the
  full URL.
- Tests use obviously fake VINs, PINs, tokens and places. Never call the real
  API from a test.

## The Ram API

`internal/uconnect` is a port of py-uconnect 1.0.5. The useful entry points:

- `SignIn` / `Access` for the session.
- `Overview` for status, doors, fuel, tires, battery and health.
- `Trips`, `LastTrip` and `Trip` for history.
- `SendCommand` and `CommandProgress` for actions.
- `Notifications`, `Recalls`, `Theft`, `StolenVehicle` and `HealthReport` for
  the extras.

The set of commands is fixed: `internal/uconnect.Command` has unexported
fields, so only the values in `commands.go` exist. `internal/truck/actions.go`
maps the app's actions to them. Wiping personal data and the crank inhibitor
are deliberately not exposed. If you add a command, add it in both places and
explain why in the docs.

Ram is rate-sensitive. Trip pages read two at a time, and the server asks
Ram's three progress places once per check. Do not add bursts.

## Passkeys (WebAuthn)

Touch ID / Face ID approval lives in `internal/auth`, `server/passkey_api.go`
and `web/passkey.js`. It is off unless `RAM_CONNECT_PUBLIC_URL` is an HTTPS
origin with a hostname (for example `https://ram-connect.example.ts.net`); an
IP address is refused, and an empty value makes every passkey endpoint answer
`passkey_unavailable`. Config keeps only the lower-case origin. The RP ID is
the host and the origin is `scheme://host`.

- A device enrols in Settings → Security → Touch ID / Face ID
  (`POST /api/passkeys/options` then `POST /api/passkeys`), lists its
  credentials (`GET /api/passkeys`) and removes one
  (`DELETE /api/passkeys/{id}`).
- "Ask before commands" is device-only (`askPasskey` in localStorage). Lock
  and Stop engine skip it, and the PIN switch, and go out with the saved PIN.
  It is a prompt, not a server policy: the device cookie is still the API
  credential, just like "Ask for the PIN". A stolen cookie is not stopped by
  the biometric.
- An approval is two calls: `POST /api/passkeys/assert/options?action=` starts
  the ceremony, and `POST /api/passkeys/assert?action=` checks the assertion
  and returns `{token, expiresAt}`. The token is 32 random bytes, lasts 60 s,
  is single-use, and is bound to the device hash and the action. Ceremony
  sessions last 5 minutes and are single-use.
- `POST /api/truck/commands` takes `passkeyToken` instead of `pin`. The server
  spends the token before sending, then uses the sealed saved PIN. The PIN is
  never typed or sent for an approval. If the saved PIN is missing or refused,
  the app opens the PIN screen and asks for a fresh approval.
- The device hash is the SHA-256 of the `ram_connect_device` cookie; it is the
  WebAuthn user handle and scopes every read and write. Signing out deletes
  that device's passkeys; signing out elsewhere does not. Credentials live in
  `passkeys` (migration 012) as the library's opaque JSON.
- The sign count is saved and a clone warning rejects the approval. User
  verification is required, only platform authenticators are offered, and no
  token, assertion, credential or PIN is logged. Failures are
  `passkey_unavailable`, `passkey_not_set_up`, `passkey_not_found` or
  `passkey_rejected`, all non-401 so they never sign the app out.
- Start and stop still need the one-second hold, and unlock its second tap.
  Warm-up keeps using the saved PIN and never asks for a passkey.
- Unit tests use a fake ceremony; one spec builds the real library's relying
  party and registration options. The real finish paths (signature, user
  presence and user verification) are not unit-tested, so enrol with a browser
  virtual authenticator (Chrome DevTools → WebAuthn) or a real iPhone before
  trusting a release. There is no passkey-specific web spec yet.

## Fuel receipts

A receipt's photo is queued in `receipt_scans` and read in the background by
a vision model behind an OpenAI-compatible API (`internal/receipt`); the app
checks back and fills in the fill-up's form, which the owner saves. It's off
unless `RAM_CONNECT_RECEIPT_READER_URL` is set. To try it with `make run`,
point that at an LM Studio the Mac can reach, such as
`http://127.0.0.1:1234/v1` for one on the Mac, with a vision model loaded
(`RAM_CONNECT_RECEIPT_READER_MODEL` names it). The specs use an `httptest`
LM Studio and a fake model; see AGENTS.md, "Fuel receipts", for the rules.

## The web app

- `web/index.html` declares the screens and loads the scripts. `web/app.js`
  has the screen list in `screens`; a new screen id must be added there or
  `show()` will not hide it.
- Each feature has its own `web/<feature>.js` and `web/<feature>.css`, loaded
  after `app.js` and before `motion.*`. All scripts share one global scope, so
  wrap a feature in a function or prefix its top-level names.
- The CSP is `default-src 'self'`; there are no inline scripts or styles.
  Icons are SVG symbols in `index.html`. Do not load fonts, icons or scripts
  from another site.
- Colours are CSS variables in `web/app.css`, with a dark value in every
  `light-dark()` pair. Themes live in `web/themes.css`; every theme sets the
  same variables as Sunrise (except `--plate-*`). `web/themes_test.go` checks
  this and the WCAG contrast.
- Motion belongs only in `web/motion.css` and `web/motion.js`. `app.css` and
  `app.js` stay still.
- `web/web.go` embeds top-level `.html`, `.css`, `.js`, `.json`, `.svg` and
  `.png` files, so a new file needs no embed edit. The service worker gets its
  file list from `/app-shell.json`, which is generated from the same embed.
- Feature scripts listen for `ram:truck` (after a truck read) and use
  `showToast` for anything the user waited on. Use the existing `messages`
  map for error codes.

## Tests

The project uses Ginkgo v2 and Gomega.

```sh
make test    # all suites with coverage
make cover   # fails below 99.99% coverage
make vet
```

- Unit and handler tests use fakes and `httptest`; the store suite starts a
  real embedded Postgres 17 and also runs the memory store.
- `internal/uconnect` tests use a fake Ram cloud (`fakeRamCloud`), never the
  real API.
- `internal/auth` tests the service with a fake WebAuthn ceremony; one spec
  builds the real library's relying party and registration options. Store
  specs run against both Memory and Postgres, and server specs cover the
  passkey handlers and the command token. The real library's finish paths are
  not unit-tested, so manual enrolment with a browser virtual authenticator or
  a real phone is part of release checking.
- `web/themes_test.go` checks the shipped CSS and JS: every theme has the same
  variables, no stylesheet loads anything from outside, Settings lists every
  theme, and the text colours meet WCAG AA. There is no passkey-specific web
  spec yet.
- New code needs specs. If a branch is hard to reach, prefer simplifying the
  code over adding a test-only hook.

## Adding a feature

1. Decide which existing consumer interface the feature needs. Add methods to
   the smallest interface that uses them, not to a god interface.
2. Add store methods in a feature file (Postgres and Memory), plus a numbered
   migration if a table or column is needed. Add the table to the truncate
   list in `openEmptyPostgres`.
3. Put the product logic in `internal/truck`, with a small interface for
   anything outside it (Ram, clock, store).
4. Add the JSON handler in `internal/server`, wrap it in `devices.require`,
   and use `writeJSON` / `writeRamError` / `writeError`. Add the route in
   `server.New`.
5. Add the web card or screen. Put the script and styles in the existing
   feature files, or a new `<feature>.js`/`.css` pair if it is a new area.
   Add the screen id to `screens` in `app.js` if needed.
6. Add specs at every layer: truck logic, handler, store, and the web asset
   checks if the change affects CSS or the theme list.
7. Update `AGENTS.md` if you changed a convention, `docs/HANDOFF.md` with what
   was built and why, and this guide if a newcomer would trip over it.
8. Run `gofmt`, `node --check` on changed JS, `make cover`, `go vet ./...`
   and `git diff --check`. Reload the app only when the tree is green.

## Conventions

- Go only for the backend. Small functions, names that say what they hold,
  errors wrapped with context (`fmt.Errorf("refreshing session: %w", err)`).
- Comments explain why, not what. No banner comments.
- Ginkgo `Describe` / `Context` / `It` should read like sentences.
- No secrets in code, tests, logs or URLs. Secret-holding types get `String`
  and `GoString` methods that redact.
- No inline scripts or `style` attributes in the PWA.
- A new colour needs a value in every theme, light and dark, and must pass
  contrast.
- Every change updates the docs in the same piece of work.

## Running and hosting

For local development, see the README. For a home server, use the Terraform
setup in [`terraform/README.md`](../terraform/README.md): an Ubuntu VM,
Docker and Compose, Tailscale, and Tailscale Serve for HTTPS. The app and
Postgres use `restart: always`, and the VM is built from the working tree.

## Troubleshooting

- **Port 8080 is taken:** use `RAM_CONNECT_PORT=8081 make up`, or stop the
  other process.
- **Sign-in is lost after a restart:** you are on the memory store. Set
  `RAM_CONNECT_DATABASE_URL` and `RAM_CONNECT_SEALING_KEY`, or use `make db`.
- **The app says "sign in again":** the Ram session expired or the sealing key
  changed. Sign in again; the saved PIN may need to be set again.
- **Ram says 502 or times out:** the unofficial API is having a moment. Retry
  later; the app already backs off and retries trips.
- **`make cover` fails:** run it locally to see the uncovered lines; the
  minimum is 99.99%, and the web package has no counted statements.
- **The PWA will not install or the service worker will not register:** use
  the HTTPS tailnet address. A plain-HTTP LAN address is not a secure context.
- **A Docker reload shows old files:** `make reload` builds the working tree;
  make sure the files are saved and the tests pass first.

## Where to look

- `AGENTS.md` — style, security and documentation rules.
- `docs/HANDOFF.md` — the decision log and next steps.
- `docs/uconnect-api.md` — what the Stellantis API returns, with redacted
  examples.
- `terraform/README.md` — hosting, redeploy and destroy.
- `internal/server/server.go` — routes and middleware.
- `internal/truck/truck.go` — the command path.
- `internal/auth/service.go` — WebAuthn ceremonies and approval tokens.
- `internal/server/passkey_api.go` — passkey endpoints.
- `internal/store/postgres.go` — migrations and the store wiring.
- `web/app.js` — screens, API calls, command flow and toasts.
