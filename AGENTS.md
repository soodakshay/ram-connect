# Working on ram-connect

Read `docs/HANDOFF.md` first. It has the decisions made so far, the agreed
design (`docs/design/cute-mockup.html`) and the next steps.

## Git workflow

- One branch per feature: `git switch -c <feature>`, then open a pull
  request. Never push a feature straight to `main`; direct pushes to `main`
  are blocked.
- CI (`.github/workflows/ci.yml`) runs on every pull request: gofmt, `go vet`,
  the unit tests with `make cover`, the JavaScript syntax check on the latest
  Node LTS and the Terraform checks. A pull request can't merge until they
  pass.
- Keep `main` green. Fix a failing PR on its own branch; don't merge around
  a red check.

## Code style

- Backend is Go, nothing else.
- Write it the way a careful person would. Small functions that each do one
  thing, named for what they do (`refreshSession`, `sendRemoteStart`).
- Variable names say what they hold: `accessToken`, `vehicleStatus`,
  `commandTimeout`. No `rt`, `vs`, `tmp2`. Short names are fine only for tiny
  scopes like loop indexes and receivers.
- No clever one-liners. If a block needs a comment to explain *what* it does,
  pull it into a well-named function instead. Comments explain *why*.
- Keep comments short and plain. No banner comments, no restating the code.
- Errors are wrapped with context: `fmt.Errorf("refreshing session: %w", err)`.

## Tests

- Ginkgo v2 and Gomega for every package. `Describe` / `Context` / `It`
  should read like sentences.
- Coverage target is 99.99% across `internal/` and `make cover` enforces it.
  `cmd/` only wires things together and isn't counted.
- The web app's own specs (`web/themes_test.go`) check the shipped CSS and
  JS: every palette has the same variables as Sunrise, all colours meet
  WCAG AA, Settings lists each theme, and no stylesheet loads anything
  from outside. They run as part of `make cover`; the web package has no
  counted statements. There is no passkey-specific web spec yet.
- Passkeys are tested at every layer: `internal/auth` runs the service
  against a fake ceremony, plus one spec that builds the real library's
  relying party and registration options; store specs cover Memory and
  Postgres; server specs cover the handlers and the command token. The
  real library's finish paths (signature, user-presence and
  user-verification checks) are not unit-tested, so enrolling with a
  browser virtual authenticator or a real phone is required before
  trusting a release.
- Anything that touches the outside world (Stellantis API, Tailscale,
  OpenBao, the clock) goes behind a small interface so tests can use fakes.
  HTTP calls are tested against `httptest` servers, never the real API.

## State

- `internal/store` keeps devices, the Ram session and trips, the command
  log, battery and fuel readings, fill-ups, the warm-up plan, trip tags,
  service reminders, passkeys and receipt scans: `Postgres` when `RAM_CONNECT_DATABASE_URL`
  is set, else `Memory`. Consumers define small interfaces
  (`server.DeviceStore`, `uconnect.SessionStore`, `truck.TripStore`,
  `truck.BatteryStore`, `truck.FuelStore`, `truck.CommandLog`,
  `truck.TripTagStore`, `truck.ServiceStore`, `warmup.Store`,
  `auth.PasskeyStore`, `receipt.Store`). Schema changes are new numbered
  files in `internal/store/migrations/`, never edits to old ones. Store
  specs run against a real Postgres started by the suite.
- The Ram session is only ever stored sealed (AES-256-GCM, key from
  `RAM_CONNECT_SEALING_KEY`, never in the database or repo).
- Trips are sealed too, with the same key: since Dec 8 they hold places
  (start and end addresses and coordinates) and the route, which together
  are a location history. Each kind of sealed value has its own purpose
  ("ram-connect session v1", "ram-connect trip v1", "ram-connect trip tag
  v1" for mileage notes) bound in, so one can't be opened as the other. A trip that won't open (another key, a changed
  value) counts as not saved and is read from Ram again; the session, a
  credential, fails loudly instead.
- Settings come from the environment through `internal/config` (listen
  address, database URL and sealing key, map tile server and User-Agent,
  the public HTTPS origin that enables passkeys, whether the scheduled
  warm-up may send, the receipt reader's address and model, and the
  Alexa skill ID and voice PIN). `Config`
  prints redacted.
  New settings go there, with a spec.
- For local runs, `make db` starts a Postgres on `127.0.0.1:5433`
  (`cmd/devdb`, the same embedded binaries the store specs use) with its
  data in `~/.config/ram-connect/postgres-data`. Its first run writes
  `~/.config/ram-connect/dev.env` (mode `0600`: database URL and a fresh
  sealing key), which `make run` loads. Losing that file means signing in
  again, nothing worse.
- `make up` runs ram-connect and Postgres 17 in Docker (`deploy/Dockerfile`,
  `deploy/compose.yaml`). The image is a static binary on distroless,
  running as a user that isn't root. Its secrets (database password,
  sealing key) live in `~/.config/ram-connect/compose.env` (mode `0600`,
  written by `make up`), never in the compose file or the repo, and the
  password is hex so it can sit in the database URL. Postgres isn't
  published outside the compose network. `make reload` rebuilds and swaps
  in only the app container. It builds from the working tree, so run it
  only when `make cover` passes, and never while agents are mid-edit: a
  half-written migration gets applied for good. `.dockerignore` keeps the build
  context to `go.mod`, `go.sum`, `cmd/`, `internal/` and `web/`.
- The app also runs on a home server in a fresh Ubuntu 24.04 VM made by
  `terraform/` in VirtualBox, without host sudo (`terraform/README.md`).
  The `autostart` resource adds a host crontab `@reboot` entry that retries
  `startvm` until the VM runs (cron can beat the `vboxdrv` module at boot).
  It installs Docker, Compose and Tailscale, copies the working tree and
  runs the same compose file with `restart: always`; the database starts
  empty. Tailscale stays signed out until an auth key is in
  `~/.config/ram-connect/tailscale-auth-key` (mode `0600`) on a home server;
  `scripts/tailscale-up.sh` uses it without logging it, then turns on
  Tailscale Serve. The VM is on a home server at `127.0.0.1:8081`, and on the
  tailnet over HTTPS at `https://ram-connect.example.ts.net/` (tailnet
  only, no Funnel); the VM itself still speaks plain HTTP on 8080.
  `terraform apply -var app_revision=...` redeploys;
  `terraform destroy` deletes the VM and its data.

## The rename from ram-remote

- The project was called ram-remote until Dec 11. Everything now says
  ram-connect, with a bridge for setups from before:
  - `RAM_REMOTE_*` settings are still read when the `RAM_CONNECT_*` one
    is empty (`internal/config`).
  - A `ram_remote_device` cookie still lets its browser in, once: the
    server hands back the same token as `ram_connect_device` (same hash,
    so its passkeys still match) and clears the old one.
  - Opening Postgres reseals any value still sealed under a
    "ram-remote … v1" purpose with its "ram-connect … v1" purpose
    (`store/reseal.go`). New sealed columns don't need adding there.
  - `deploy/move-from-ram-remote.sh` (run by `make up`, `make db`,
    `make run`, provisioning and the VM's auto-deploy before anything
    else) moves `~/.config/ram-remote` to `~/.config/ram-connect`, renames
    the variables in its `.env` files, and stops the old `ram-remote`
    compose project without `-v`.
  - What stays named the old way, on purpose: the database volume
    (`ram-remote_postgres-data`, pinned in the compose file) and the
    Postgres role and database (`ram_remote`), since renaming either
    would start an empty database; the old cache prefix in `sw.js`,
    only to delete those caches.
- The VM deploys itself: `~/ram-connect` there is a git checkout, and a
  systemd timer (`ram-connect-autodeploy`, running `~/auto-deploy.sh`,
  neither in this repo) pulls main every minute and runs compose. So a
  merge to main is a deploy, and anything that changes how compose
  starts must work when run by that script alone.

## Activity and battery

- Every command the server sends is kept in the command log with its
  action, sender (`app` or `schedule`), Ram's status and how it ended.
  The sender comes from `truck.WithSender`; without one it's the app. The
  log holds no PIN or token, so it isn't sealed; it's kept 90 days, newest
  500. A command that already left is logged even if the browser gives up
  (`context.WithoutCancel`).
- The activity screen merges the log with Ram's notifications, newest
  first, and drops a notification whose command is already logged. If
  Ram's notifications can't be read it still shows the saved commands and
  says what's `missing`; only a `401` or a request the browser cancelled
  is an error. Every command result, including ones from Ram's own app,
  is here, with reason codes like `ERR_ACV_SOC`.
- Battery readings are saved as a side effect of reading status, once per
  report (same VIN and reported-at), kept 180 days. Charge and volts are
  pointers, so a missing value isn't a zero. The battery screen reads only
  saved readings and never asks Ram. The trend needs at least three
  readings spanning 12 hours; within 1%/day is steady. A 30-day voltage
  slope (five volt readings over two weeks) warns when the battery looks
  like it's weakening.
- Battery has its own home card and screen (`web/battery.*`), not a part
  of "Under the hood". `GET /api/truck/battery?days=&zone=` shows 7, 30,
  90 or 180 days (30 when left out, else `400 bad_battery_range`); the
  trend, level and health always come from the last 30 days, whatever
  the stretch. Insights (`truck/battery_insights.go`) cover the stretch:
  lowest, highest, average, days with a reading under 65% (cut in the
  app's zone), drain while parked (median drop a day between readings 6
  to 72 hours apart that didn't rise, from two such pairs), top-ups (a
  rise of 5 points or more), days until 65% at a falling trend's pace,
  and the newest voltage's band (charging from 13.2 V, full from 12.6,
  good from 12.4, fair from 12.2, else low). The graphs lift the pen over
  gaps of more than three days, since nobody knows what happened there.
- Fuel readings work like battery readings (`truck.FuelStore`,
  `WatchFuel`): saved while reading status, once per report, kept 365
  days, percent, litres and odometer as pointers. The time is the fuel
  report's own (`Fuel.ReportedAt`, from `vehicleInfo`'s timestamp). Values
  are never logged with the VIN.
- A fill-up is a rise of 15% of the tank (when both readings have a
  percent) or else 10 litres between neighbouring readings. A rise that
  the next reading undoes while the truck barely moved (under 30 km, or
  within 6 hours without odometers) is gauge noise, not a fill-up. Litres
  come from the tank size setting when only percent is known, and say
  "about". Spotted fill-ups are worked out each time and get a
  `fill_ups` row (by VIN and time) only once priced or dismissed; ones
  the owner adds are always stored. A fill-up's ID is its time in Unix
  seconds. Each fill-up shows the kilometres driven since the one before
  it, summed from saved trips that started between the two times. A
  dismissed fill-up doesn't break the chain, and the first has none. The
  report loads trips for the same year as the fill-ups.
- Fuel cost: a fill-up costs its total paid, else price × litres. Each
  trip's fuel is costed at the price of the last priced fill-up at or
  before it set off (the first priced one if none is before). Cost per
  100 km is those costs over the distance of the costed trips, shown once
  that's 10 km. Work cost uses the mileage marks. Months are cut in the
  app's zone: the last 12, this one always shown. The home card asks for
  a price for the newest unpriced spotted fill-up within 14 days.
  `fuel.js` uses `ram:journey` for the trip's cost.
- Fuel insights come from the same saved readings and trips: the next
  fill-up (litres left, range, days and cost at the last price, or
  "full"), and a check that flags a 30-day stretch more than 15%
  thirstier than the 30 before, naming short trips, lower smoothness or
  winter. The wording stays "worth checking", never a diagnosis.
- Service reminders (`truck.ServiceStore`, `KeepService`): the five
  usual items are added per VIN on the first read (one of each built-in
  kind, a partial unique index); custom ones are as many as he likes.
  The defaults are common intervals, never presented as Ram's. Notes on
  services are sealed with their own purpose ("ram-connect service note
  v1"); items and the rest of a record aren't. Due is whichever of km or
  months comes first: due soon within 10% of the interval (at least 500
  km or 21 days), due up to the same window past, overdue beyond. The
  odometer is the newest fuel reading's, the pace the last 90 days'
  (spanning a week). It never asks Ram; Ram's own `serviceIn` /
  `serviceInDays` is shown on the oil item from the overview, in the PWA.
  "Later" on the home card is device-only (`serviceSnoozed`). The report
  also names the most pressing item for a next-up card: overdue, then
  due, then soon, else the nearest upcoming.

## Stats and extras

- Driving stats are worked out only from saved trips, never from Ram. The
  app sends its time zone (`?zone=`); a bad one is `400 bad_zone`. Weeks
  start Monday. Drives under 2 km are counted in period totals but left
  out of their own L/100km, which would be noise. A recap compares this
  month with the average of the previous three: km, L/100km, fuel spend
  in the fuel currency, and work km and share.
- Driving insights (`truck/insights.go`, `web/insights.*`) come only from
  the trip report's own scoring kept on saved trips (`Trip.Driving`), never
  a fresh read. Trips saved before Dec 8 have none and show "Not
  recorded"; nothing refetches them. Smoothness skips drives under 2 km
  and needs 10 km in the week. `renderJourney` fires `ram:journey` with
  the trip for feature scripts.
- The mileage log (`truck/mileage.go`, `server/mileage_api.go`,
  `web/mileage.*`) reads only saved trips and the owner's marks in
  `trip_tags`, never Ram. A mark's note is sealed ("ram-connect trip tag
  v1"); the work/personal word isn't. His mark beats Ram's
  `isBusinessTrip`; Ram's "not work" never means personal. Trip tiles
  carry `data-trip-id` (and `data-ram-work` when Ram says work) for
  `mileage.js`. The JSON endpoint (`GET /api/truck/mileage`, no-store)
  also sums work use for the chosen period (work km, share, fuel cost and
  work-share cost, "about" when derived) and suggests a purpose for an
  untagged trip whose destination has a strong tagged history; the
  suggestion is only a chip and never overrides a mark or Ram's work flag.
- The mileage CSV is a location history: made only on request,
  `Cache-Control: no-store`, a file name with only dates (no VIN or
  plate), never logged, and any cell starting with `=`, `+`, `-`, `@`, a
  tab or a carriage return gets an apostrophe so a spreadsheet can't run
  it. A range is at most 366 days.
- Recalls, theft-alarm and stolen-vehicle status are read one after
  another, not in a burst, and cached: 6 hours when Ram answers or says
  the truck doesn't have it, 15 minutes on trouble. A `404` from Ram is
  `ErrNotOffered`, not a failure. Only open recalls get the home card
  (open: `campaignStatus` isn't "COMPLETE"; dismissed-but-open ones still
  show); fixed ones only count in "Under the hood". The health report
  (`vhr/`) is read fourth and kept 30 minutes; `milLampStat` of "1",
  "1.0", "ON" or "true" is the check engine light. Owner-letter URLs never
  reach the PWA. The screen
  only fails if every part failed with real trouble; otherwise it shows
  what came back and logs the rest once.
- Trailer tires are any `tyrePressure` entry whose type isn't one of the
  truck's FL/FR/RL/RR codes; they show under Ram's own position code.

## Fuel receipts

- A photo of a receipt or a pump's screen becomes a fill-up's numbers
  (`internal/receipt`, `server/receipt_api.go`, `web/receipts.*`). The
  reader is a vision model behind an OpenAI-compatible chat API: LM
  Studio on the NUC, `google/gemma-4-12b` unless
  `RAM_CONNECT_RECEIPT_READER_MODEL` says otherwise. From the VM (and its
  containers) the NUC is `http://10.0.2.2:1234/v1`, VirtualBox NAT's
  address for the host. `RAM_CONNECT_RECEIPT_READER_URL` empty turns
  scanning off: the list answers `available: false`, the app hides the
  buttons, and posting a photo is `503 receipts_unavailable`. The URL may
  be plain http (the reader is on the home server), but never holds a
  password, query or fragment.
- Photos never leave the home network, and are only ever stored sealed
  ("ram-connect receipt photo v1"), until read: reading drops the photo
  and keeps only the numbers and the printed date and time, unsealed (no
  place, no station). The phone sends a JPEG it drew again on a canvas
  (no EXIF, so no GPS); the server takes only `image/jpeg` (`415
  photo_required`, which also keeps other sites out), at most 8 MB (`413
  photo_too_big`) and 6000 px a side (`400 bad_photo`). Never log a
  photo, the model's words or the numbers read.
- Reading takes seconds, so it's a queue in `receipt_scans`: `POST
  /api/truck/fuel/receipts?fillUp=` answers `202` with the waiting scan,
  `GET ...?zone=` lists them newest first, `DELETE .../{id}` (`404
  no_receipt`) drops one. One reader goroutine claims the
  longest-waiting due scan (`FOR UPDATE SKIP LOCKED`), reads it with a
  4-minute limit, and is woken by a new photo or every 30 s. A reader
  that can't be reached or answers an error is tried again after 1, 2,
  4 … minutes up to 30, and given up on after 8 tries
  (`reader_unreachable`); an answer that isn't the JSON asked for is
  final (`unreadable`), as is one with no total, litres or price
  (`not_a_receipt`) and a photo that won't open (`photo_lost`). A scan
  left half-read by a restart is put back in the queue. Scans go after
  14 days.
- The model is asked only for what's printed (`temperature` 0, a strict
  `json_schema` with zero or "" for anything missing): total, volume and
  its unit, price per unit and whether it's in cents, date, time. The
  server does the sums: gallons to litres, cents to whole money, the
  price per litre from total ÷ litres when none is shown (a pump's
  screen), and a
  number no fill-up could have (`truck/fuel.go`'s limits) is dropped. A
  date with no time is noon. When listing, a price over 20 a litre is
  read as cents (except in rupees), a printed time more than a year back
  or a day ahead is left out, `addsUp` says litres × price is within half
  a percent (or 2 cents) of the total, and the scan is matched with the
  fill-up it was taken for while that still counts, else the nearest
  unpriced spotted fill-up from 2 hours before to 36 hours after the
  receipt's time (the photo's when it has none).
- The phone checks back every 3 s while a scan is waiting and the page
  is visible, for 5 minutes at a time. `receipts.js` and `fuel.js` talk
  through events: `ram:fuel` (fuel.js's report after each render),
  `ram:receipt-use` (`{scan, onHome}`: fill in the home card's amount, or
  open the fill-up's row editor or the Add form, with the numbers) and
  `ram:receipt-used` (`{id}`, after that form saved, so the scan is
  deleted). Nothing is saved from a receipt without the owner's Save.
  `api()` in `app.js` sends a `Blob` body as it is, with its own type.

## Alexa

- The owner's own Alexa skill (`internal/alexa`, `deploy/alexa/`) locks the
  truck, stops the engine, and starts it with a spoken voice PIN. There is
  no unlock (the owner's call, Dec 15); never add one. It's a skill in
  development mode, so only the owner's Amazon account can use it.
- `POST /alexa` is the one path that takes requests without the device
  cookie, added in `cmd/ram-connect` only when `RAM_CONNECT_ALEXA_SKILL_ID`
  is set. It's on the internet through Tailscale Funnel, port 8443, that
  path only (`terraform/scripts/alexa-funnel.sh`); the rest of the app
  stays on the tailnet. Every request must pass, before anything else:
  Amazon's `Signature-256` over the raw body, checked with the
  certificate at `SignatureCertChainUrl` (https, `s3.amazonaws.com`, port
  443, path under `/echo.api/` once cleaned; chain to the system roots,
  valid now, for `echo-api.amazon.com`; fetched without redirects and
  kept per URL), the skill ID, and a timestamp within 150 s. Anything
  else is `400`.
- Lock and Stop engine need no PIN, like in the app. Start needs
  `RAM_CONNECT_ALEXA_START_PIN` (four digits, not the Ram PIN; empty
  means Alexa can't start), compared in constant time; three wrong in 15
  minutes stop voice starts for a while. Commands go out with the saved
  Ram PIN, sender `alexa`, and aren't tied to Alexa's request: Alexa
  answers within 6 s, and the command carries on. Never log a voice PIN.

## Warm-up

- The scheduled warm-up runs once a minute, works out "today" in the
  plan's time zone, and claims the day in the store before acting, so a
  restart can't start the truck twice the same day. It reads status and
  decides, then sends a start through the normal truck path labelled
  `schedule`.
- It has no outside temperature yet: Ram's status doesn't carry one, so
  the reason is always `no_outside_temperature` and it never sends.
  `RAM_CONNECT_WARMUP_SENDS` is off by default; off means the scheduler
  doesn't run at all, so it never reads Ram in the background (Dec 15,
  the parked battery); the plan can still be saved. Turning it on needs the owner's explicit
  go-ahead, and until a thermometer is wired in it still won't send.
- It skips on battery under 60%, engine already running, doors unlocked,
  or unknown status. `GET/PUT /api/truck/warmup` carries the plan; `PUT`
  needs JSON (`415 json_required`) and answers `bad_warmup_*` for a plan
  the app can't use. The plan holds no place or secret, so it's stored
  unsealed.

## Secrets

- Never commit credentials, tokens, VINs or PINs. Tests use obviously fake
  ones.
- The Ram password is typed into the app at sign-in, used once, and dropped.
  Never store or log it. Session tokens and the PIN are never logged either.
- The Ram PIN isn't on the login page. Signing in keeps no PIN
  (`GET /api/session` says `pinSet`); the app then opens `#pin-screen`
  (`web/pin.js`), where it's typed twice and must match before it's sent.
  `PUT /api/session/pin` (JSON only, `400 invalid_pin`) checks it with
  Ram's PIN service (`VehicleAPI.CheckPIN`, nothing goes to the truck)
  and only then keeps it in the sealed session; Settings → Security
  changes it the same way. Commands without a PIN answer
  `409 pin_required` before anything reaches Ram. A wrong PIN is
  `422 pin_rejected` with no `ramStatus`, never a 401, since a 401 signs
  the app out; a saved PIN Ram refuses on a command is forgotten, not the
  session. Three wrong PINs in 15 minutes (`truck.ErrPINAttempts`,
  counted on `pinGuard` behind a clock) make the next try
  `429 pin_attempts` without asking Ram. Open the PIN screen with
  `askForPIN(mode)` in `app.js`, which fires `ram:pin-needed`; command
  mode resolves with the typed PIN or `null`.
- Settings → Security can ask for the PIN before commands ("Ask for
  the PIN"). Lock and Stop engine never ask, for the PIN or a passkey
  (`actionsWithoutApproval` in `app.js`, the owner's call, Dec 11): they
  only make the truck safer, so they go out with the saved PIN. The switch is device-only (`askPin` in localStorage); the
  typed PIN rides in the command request body, is used for that one
  command and never saved. A wrong typed PIN counts toward the 15-minute
  guard but leaves the saved PIN alone; a right one clears the count, and
  cancel sends nothing. The server takes an optional `pin` on `POST
  /api/truck/commands` (four digits, else `400 invalid_pin`); scheduled
  warm-up still uses the saved PIN.
- Types that hold secrets (`uconnect.Session`, `uconnect.Credentials`) have
  `String` and `GoString` methods that redact them, with a test that prints
  them every way (`%v`, `%+v`, `%#v`, `%s`). New secret-holding types do the
  same.
- Secrets go in request bodies, never URLs. Clients that send them refuse
  redirects.
- Errors and logs never hold the account ID (UID) or the VIN. Vehicle API
  paths contain both, so `uconnect` errors name only the host, never the
  URL. The VIN is shown in the app (the owner's call, Dec 8), so `GET
  /api/truck` sends it, behind the device cookie like everything else.
  The UID never goes to the PWA.
- Anything Ram-related that the scripts in `scripts/` save goes under
  `~/.config/ram-connect/` with mode `0600`, never inside the repo.
- Scripts redact before they print or save. That covers the VIN, location,
  UID, name, email, phone, address, licence plate and emergency contacts.
  Locations hide in odd places, like encoded route lines
  (`encodedMapData`), so scripts that dump unknown answers also hide any
  long text whatever its key. Test the redaction with fake data shaped
  like the real answer before handing a script over.

## Passkeys

- Touch ID / Face ID approval is built (`internal/auth`,
  `server/passkey_api.go`, `web/passkey.js`). A device enrols a passkey in
  Settings → Security → Touch ID / Face ID; "Ask before commands"
  then asks for it (except for Lock and Stop engine) instead of the typed PIN. The server checks the
  assertion and sends the action with the sealed saved PIN. The PIN is
  never typed or sent for an approval; if it's missing or refused, the app
  opens the PIN screen and asks for a fresh approval.
- `RAM_CONNECT_PUBLIC_URL` enables passkeys. It must be an HTTPS origin with
  a hostname, such as `https://ram-connect.example.ts.net`; an IP address
  is refused. The RP ID is the host and the origin is scheme://host (config
  keeps only the lower-case origin, with a port if one was given). Empty
  turns passkeys off, and every passkey endpoint answers
  `passkey_unavailable`.
- A credential belongs to one device cookie: the SHA-256 hash of
  `ram_connect_device` is the WebAuthn user handle, and every read and write
  is scoped to it. Signing out deletes that device's passkeys; signing out
  on another device doesn't. Credentials live in `passkeys` (migration 012),
  unsealed, with the library's JSON kept opaque.
- An approval token is 32 random bytes, lasts 60 s, is single-use, and is
  bound to the device hash and the action. Ceremony sessions last 5 minutes
  and are single-use. The sign count is saved, and a clone warning rejects
  the approval. User verification is required, and only platform
  authenticators are offered.
- The switch is a prompt on the device, not a server-enforced policy. The
  device cookie is still the API credential, exactly as with "Ask for the
  PIN": someone who steals the cookie can call the API without a biometric.
  Passkeys stop a person holding an unlocked phone from tapping a command,
  not a stolen cookie.
- Never log a passkey token, assertion, credential or PIN. Failures use
  `passkey_unavailable`, `passkey_not_set_up`, `passkey_not_found` or
  `passkey_rejected` (all non-401), so a refused passkey never signs the app
  out. The token rides in the command body as `passkeyToken` and is never
  saved.
- Start and stop still need the one-second hold, and unlock still needs its
  second tap, with or without a passkey. Warm-up keeps using the saved PIN
  and never asks for a passkey.

## Web and API

- The PWA lives in `web/` and is embedded with `go:embed`. No inline scripts
  or `style` attributes: the server's Content-Security-Policy is
  `default-src 'self'`. Nothing loads from other sites (fonts, icons, CDNs).
  Anything from elsewhere, like Ram's picture of the truck, is downloaded
  by the server and served from `/api/`. Icons are SVG symbols in
  `index.html`.
- Colours live in `:root` in `web/app.css` as `light-dark()` pairs, so dark
  mode keeps working. New colours get a dark value too; no hard-coded
  colours in rules, and SVG drawings that should follow the theme take
  their fill from CSS.
- `:root` is the Sunrise theme; the other colour themes are
  `[data-palette="…"]` blocks in `web/themes.css`, and each sets every
  variable `:root` sets (all but `--plate-*`: a real plate doesn't change
  colour). A theme also carries its own page texture, sky light and
  corner shape in `--theme-page-pattern`, `--theme-hero-glow` and
  `--theme-radius`; the first two are CSS gradients only, never `url()`
  or `@import`, and the radius is for the large surfaces (cards, the
  hero, trip tiles). So a new colour or identity variable in `app.css`
  needs a value in every theme block too, light and dark, and text on it
  must still pass WCAG AA (4.5:1, or 3:1 for icons and bars), which
  `web/themes_test.go` checks. Theme cards in Settings carry
  `data-palette` themselves, so their little homes show the same
  texture, glow and corners; that is also why the Sunrise selector is
  `:root, [data-palette="sunrise"]`. The drawn trucks take their paint
  from `--art-*` through `.art-*` classes; their `fill` attributes are
  only a fallback.
- Settings (`#settings`, `#themes`, `web/settings.js`/`.css`) is
  device-only: the theme is `palette`, light or dark is `theme`, and
  whether commands ask for the PIN or a passkey is `askPin`/`askPasskey` in
  localStorage, nothing on the server. `web/early.js` is the one script that
  isn't deferred: it applies the first two before the first paint, and must
  stay tiny.
  Choosing a theme fires `ram:palette` (`detail.palette`); the browser
  bar colour is read from the page's background, so it follows any
  theme.
- Every endpoint that needs Ram reports trouble through `writeRamError`, so
  "sign in again" is always `401` with a reason code. The PWA's `api()`
  sends the user to the login page on any 401. Keep it that way.
- The first check when the app opens (`checkSession`) goes to the login page
  on any error, not only a 401, and says why there (the owner, Dec 26). Only
  two cases don't: the server can't be reached but this device has a copy of
  home (`offline.js` shows it), and a check the phone dropped in the
  background, which is asked again. The saved Ram session isn't touched, so
  reopening the app once the trouble clears needs no sign-in. Specs:
  `scripts/startup.test.mjs` (`make test-web`).
- Error bodies are `{"error": code, "ramStatus": n}`, with `ramStatus` only
  when Ram answered with an HTTP status; nothing else from an error goes
  to the browser. How Ram failed is sorted in `server/ram_trouble.go`:
  `ram_busy` (429), `ram_trouble` (5xx), `ram_refused` (other 4xx),
  `ram_slow` (timed out), `ram_unreachable` (couldn't connect),
  `ram_unavailable` (anything else). The log line is `A request from the
  app failed answer=<code> error=...`.
- A request the browser gave up on (`context.Canceled`) is never reported:
  one Debug line, no answer, no popup. The store doesn't call it a
  database failure either.
- Anything the user did or waited on reports back with `showToast` (a
  popup that fades away: `toast-good`, `toast-problem`, `toast-info`, at
  most three, and it fires `ram:toast`). Inline notices are only for the
  login page. Every error code the server can send
  has a friendly entry in `messages` in `web/app.js`.
- Anything from the PWA that ends up in a Ram URL is checked first: command
  IDs against `commandIDPattern`, trip numbers parsed as whole numbers
  (and `uconnect` takes them as `int`, so only digits reach the path).
- Ram is never asked in a burst. Trips come only from the server's trip
  sync (`truck/trip_sync.go`): one call at a time, 5 s apart, the pause
  doubling after each refusal (at most 2 minutes), the round ended after
  three refusals in a row, at most 60 calls a round, a round only
  when home or All trips is opened (not within 2 minutes of the last),
  never on a timer, and the app's 5-minute home refresh runs only while
  the page is visible. Nothing asks Ram while nobody looks: the parked
  truck's battery fell from 100% to 65% in five hours while trips were
  synced every 15 minutes (Dec 15). A round reads the last trip, walks down to the
  saved ones (not across a jump of more than 200 numbers, like
  4490001229 after 234), retries trips Ram refused before, then carries on
  back from the top of the saved trips (filling the holes between them)
  until 25 numbers in a row have no trip. A trip is asked at most once a
  round, and none once the sync is told to stop. A trip refused in four
  rounds is given up on until a restart. The PWA and
  `GET /api/truck/trips/saved?before=` read only saved trips, sorted by
  start time on the phone; the trip map reads Ram only for a trip the
  sync hasn't saved yet.
- Street maps come from OpenStreetMap's tile server through
  `internal/streetmap`, following its tile policy: an app User-Agent with
  no personal details, at most two downloads at a time, every tile kept a
  week, and "© OpenStreetMap contributors" shown wherever a map is. Map
  endpoints never take a place from the browser (the truck's map uses the
  last place the server saw), so they can't fetch tiles for anywhere else.
  Errors name the tile host, never tile numbers, since those give away
  where the truck is.
- Motion lives only in `web/motion.css` and `web/motion.js`; `app.css` and
  `app.js` stay still. Moving CSS sits inside
  `@media (prefers-reduced-motion: no-preference)`, and every JS effect
  checks `motionAllowed()` (reduced motion off and the page visible; a
  hidden page gets `motion-paused`). `motion.js` only watches the page and
  never changes what `app.js` shows: it reacts to classes (`running`,
  `flashing`, `holding`, `on`), screens' `hidden`, the `ram:toast` event,
  `.new-trip` tiles in `#trip-list`, and the text of the counted numbers.
  An element opts into counting up with `data-count-up`. Particles go in
  one fixed `.motion-layer`, at most 140, coloured from `var(--…)`. The
  trips placeholders show while `#trips-status` starts with "Getting", so
  keep that wording or change both together.
- Further motion hooks: each command's big moment comes from the
  `ram:toast` event's `action` (lock, unlock, vent, locate); the radar
  follows `working` on `.tile-locate`; the stop sigh is `running` going
  away; `spinning` on `#refresh` makes a wheelie. The trip handoff
  remembers the tapped `.trip-tile` and grows `#journey-map-view`'s card
  from it. Decorations `motion.js` adds to app elements (the hero's
  `.motion-sky`, `.motion-headlamp`, `.motion-heat`, the map's
  `.motion-radar`, the odometer's wheels, which put the plain text back
  when they stop) are `aria-hidden` and hidden without motion. The sky's
  hour comes from the phone's clock; its colours are `--night-sky` and
  `--dusk-sky`. Pull to refresh is the one place `motion.js` acts: past
  80 px it clicks `#refresh`, the same as a tap, and it does nothing
  without motion.
- Truck health values (the "Under the hood" card) always show with the
  time of the truck's last report: they can be hours old, and a command
  doesn't bring a new report. Anything Ram leaves out isn't shown.
- Whether the truck is locked comes from the overview's `doorState`
  (`internal/truck/door_state.go`), never straight from
  `status.doors`: it's the newer of the truck's report and the last lock
  or unlock Ram confirmed, since the report goes stale after a command.
  The chip says when (`Locked · 6:41 PM`). Only succeeded commands count.
- Whether the engine is running comes from the overview's `engineState`
  (`internal/truck/engine_state.go`), never straight from
  `status.engineOn`: the newer of the report (`engineReportedAt`) and the
  last start or stop Ram confirmed, and a "running" older than a remote
  start's 15 minutes counts as stopped (`timed_out`), since the truck
  sends no report when a remote start runs out. The PWA times it out the
  same way while open (`runningUnlessRunOut`). Doors and engine share one
  read of the command log per overview.
- Each feature has its own `web/<feature>.js` and `.css` (activity,
  battery, stats, extras, warmup, receipts), loaded after `app.js`/`app.css` and
  before `motion.*`; `web.go` embeds by pattern, so new files need no edit
  there. All scripts share one global scope, so a feature script wraps
  itself in a function or prefixes its top-level names (stats.js's first
  version replaced app.js's `economyText`). Scripts that need the truck
  listen for `ram:truck`, which `announceTruck()` in `app.js` fires after
  each truck read (with `null` on sign-out). Go encodes an empty slice as
  `null`, so send `[]` for lists the app reads, and guard in JS anyway.
- Command results also give a short buzz and chime (`web/feedback.js`,
  listening to `ram:toast` when it names an `action`): a rising pair and
  double buzz for success, a falling pair and one longer buzz for trouble,
  one note when the truck hasn't answered. Vibration is Android only; iOS
  Safari has none. Browsers won't start audio without a tap, so it is
  unlocked on the command press, and the iPhone's silent switch still
  mutes it.
- `internal/store` is a leaf: it imports `uconnect` and
  `internal/warmup/schedule` only, never a feature package (`truck`,
  `warmup`), or the build cycles.
- `on` on `.tile` and `.pill-button` is a state hook for `motion.js`,
  not a look: it never draws a pressed or selected style. State shows as
  a chip or dot (`.tile-state`). `arming` marks Unlock waiting for its
  second tap.
- Anything tied to the truck's front or back in `motion.js` (drive-in,
  dust, smoke, honk's glow and bubble) goes through `truckHeading()` /
  `tailpipeSpot()`. The photo's facing is the one constant
  `photoFacesLeft`; flip it if a picture faces right. The glow's spot is
  set in `motion.css` (`.motion-beam`, `.facing-left`).
- The Tires card's motion: `motion.js` waits for `#tires-card` to be on
  screen, adds `motion-tires-arrive` once (it doesn't replay while the card
  stays shown), breathes `.tire-spot.worried .tire-ring`, puffs from a low
  tire every few seconds, and glints `motion-tires-sheen` when `all-good`
  is gained. `tires.js` only changes text and classes in place.
- The licence plate is personal but not a place: one row per VIN in
  `plates`, unsealed, never logged, and specs use only fake plates.
  Validation lives in `truck.SetPlate`; an empty plate clears it. "Not
  now" on the ask is device-only (`plateAskDismissed` in localStorage).
  The hero's tap target is `#plate-hero`; `motion.js` only ripples on it.
  The plate is mounted inside `#truck-stage`, the element motion moves, so
  anything that should ride on the truck goes inside the stage. Its photo
  spot (`plates.mount_*`, all five or none, fractions of the picture) is
  a spot on a picture, not a place, so it isn't sealed.
  Any SVG inside the hero needs a rule more specific than `.hero svg`, or
  it stretches to full width. The plate is one SVG drawn by `plate.js`
  in a fixed 240 by 120 box, and every line of text has a `textLength`
  (`lengthAdjust="spacingAndGlyphs"`), so it fits whatever font the phone
  uses: the iPhone's rounded font is wider than desktop Chrome's, and
  HTML text sized for one overflowed on the other. Each character gets an
  equal slot between side margins a tenth of the plate wide. The outer
  span sets the size (`--plate-width`), and an `@container (max-width:
  100px)` rule drops the motto on small plates. The bracket and bolts
  (`--plate-bracket`, `--plate-bolt`) show on `.plate-mount` only.
- Offline (`web/offline.js`, `offline.css`): a live truck read keeps a
  copy of home on the device (`offlineCopy` in localStorage, like
  `theme` and `palette`): the overview's name, year, VIN, status and
  door state, and the last drive's times, numbers and short place names.
  Never a route, PIN or token; sign-out and every 401 delete it. When the
  server can't be reached, `app.js` fires a cancelable `ram:unreachable`
  (from the session check and `loadTruck`), and `offline.js` shows home
  from the copy with `showHomeFrom()` (which doesn't announce the truck),
  adds `offline` to `#home` and holds commands back. Commands are never
  queued. The first session check runs on `DOMContentLoaded` so every
  feature script is listening first.
- The service worker (`web/sw.js`) only registers in a secure context,
  which the home server's tailnet HTTPS now provides; the home server's `127.0.0.1:8081`
  test URL is still plain HTTP. It keeps exactly the files
  `GET /app-shell.json` lists (open to any browser, top-level web files
  only, versioned by a hash of their contents), one cache per version,
  and answers the page and its files from that one cache so they always
  match. It never caches or answers anything under `/api/`, the list
  itself, or `sw.js`, which is served `no-cache`.
- `hidden` only works as a property on HTML elements. For an `<svg>`,
  use `toggleAttribute('hidden', ...)`.
- A filter isn't a colour, so it can't be a `light-dark()` pair. Theme
  dependent filters (like `--map-filter`, which darkens map pictures) are
  set per theme next to the `data-theme` rules in `web/app.css`.
- The app icon (`web/icon.svg`, and PNGs drawn from it with
  `rsvg-convert`) is our own charging ram. Ram's badge is Stellantis's
  trademark and isn't copied, unless the owner supplies the official image.
- Every API endpoint except `POST /api/session` sits behind
  `devices.require`, so it needs the device cookie that signing in hands
  out. New endpoints do the same. The one other way in is `POST /alexa`,
  guarded by Amazon's signature instead (see Alexa).
- The server listens on `0.0.0.0:8080` (the owner's call, Dec 8) so other
  devices can reach it. Until `tsnet` exists it speaks plain HTTP and has no
  WhoIs checks; the device cookie is the only guard. From other devices, use
  the Tailscale IP, not Wi-Fi, so the password and cookie travel encrypted.
- The commands the app can send are fixed: `uconnect.Command` has
  unexported fields, so only the values in `internal/uconnect/commands.go`
  exist, and `internal/truck/actions.go` maps the app's actions to them.
  Wiping personal data (`ROCLRPERSDATA`) and the crank inhibitor
  (`ROCRANKINHIBITON`/`OFF`) are never added.
- Start and stop need a one-second hold and unlock a second tap, with or
  without a passkey. Only one command runs at a time.
- A command never leaves a button stuck. The PWA gives it 90 s from the
  tap, a hard limit that cancels anything still waiting; each progress
  check is cut off at 15 s; the button resets in `finally`. Locate also
  finishes once the truck reports a newer location (a report up to 15 s
  older than the tap still counts); the other commands go by Ram's
  notifications only, since the truck sends no status report after them.
  Ram saying "failed" always wins. The server asks Ram's three progress
  places at once within 12 s (`uconnect/command_progress.go`) and logs
  Ram's word once per change (`server/command_words.go`, at most 64
  commands, 15 minutes each). A refused command's notification has no
  `status`, only a reason code in `response` (like `ERR_ACV_SOC`); any
  `ERR_` reason counts as failed, and reasons ending `_SOC` get a
  hedged battery-charge message (the codes aren't published, so the app
  says "it seems").
- Nobody sends a command to the real truck (from the app, a script or a
  test) without the owner's go-ahead. Tests use fakes and `httptest`.

## Scripts

`scripts/` holds one-off Python probes against the real Stellantis API. They
aren't part of the app (the backend is Go only). the owner runs them by hand,
since they need his Ram login. They are read-only: they never send commands
to the truck. `check_command.py COMMAND_ID` prints Ram's raw progress
answers for one command (the ID is in the server's `Sent the truck a
command` line); it shows only the length of free-text fields like
`statusMessage`, since a short sentence can name a place.

## Docs stay current

Every change to the project updates the docs in the same piece of work, not
later.

- `docs/HANDOFF.md`: what was built or changed, new decisions, and the
  current next steps. Tick off or rewrite steps as they're done.
- `AGENTS.md`: any new or changed convention, rule, tool or workflow.
- Other notes (API findings, design changes) go in `docs/` too.
