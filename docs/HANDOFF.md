# Handoff: where ram-connect stands

Notes from the first planning session (Dec 7–8, 2026) so a new session can
pick up without re-asking everything. Code rules live in `AGENTS.md`.

## The truck and the account

- A Ram 1500 Limited.
- Connected services: **Ram Connect** and **Ram Connect Plus** (not SiriusXM
  Guardian). That matters: the community Uconnect clients only work with the
  brand's own connected services.

## What the app does

Remote start/stop, cabin ventilation, lock/unlock, honk and flash, locate,
plus fuel, tires, odometer and the last known location. (The first plan had
climate controls; this truck has none, see below.) It's for personal use
only and won't be published to the App Store.

## Decisions so far

**Backend is Go only.** We're not using a Python sidecar. The Stellantis API
client gets ported to Go in `internal/uconnect`.

**Why the Stellantis cloud directly (checked Dec 8).** "Uconnect" is
Stellantis's own connected-vehicle cloud for the FCA brands. The official
Ram app and web portal use it, but it has no public developer program. The
alternatives fall short:
- Stellantis's official developer portal only covers the former PSA brands
  (Peugeot, Citroën, Opel…).
- Mobilisights Connect is for fleets (B2B).
- Smartcar supports Ram (lock/unlock, location, fuel, tires,
  odometer). But it has no remote engine start, no horn or ventilation, and
  no commands on the free plan. It would also put the Ram login in a third
  party's hands.

The cost of going direct: the API is undocumented and can change without
notice. Keep everything Stellantis-specific inside `internal/uconnect` so
another backend could slot in.

**Reference implementation for the API:** `py-uconnect`
(github.com/hass-uconnect/py-uconnect, Apache-2.0), used by the
`hass-uconnect` Home Assistant integration. Read it for the login flow, token
refresh, status payloads and command names. Don't copy it line for line;
write idiomatic Go.

**Region: `RAM_US`.** Confirmed Dec 8 with `scripts/check_uconnect_login.py`:
the truck logs in through the US endpoint (SDP `IGNITE`). The
endpoints, the supported commands and the status fields are in
`docs/uconnect-api.md`. Both scripts pin `py-uconnect==1.0.5`. The
long-session probe uses its private helpers, and 1.0.5 changed `Client` to
require a `pin` argument.

**What the truck supports differs from the mockup.** The confirmed commands
are lock, unlock, start, stop, horn+lights (one command, `HBLF`), cabin
ventilation (`ACV`) and a location refresh (`VF`). `ROCLRPERSDATA` wipes the
head unit's personal data, and `ROCRANKINHIBITON`/`OFF` stop the engine
from cranking. None of them are ever exposed.

- **Tiles (decided Dec 8):** Lock, Unlock, "Honk & flash" (`HBLF`) and
  "Locate" (`VF`, refreshes the location on the map). There's no lights-only
  or horn-only command. The mockup is updated.
- **Climate card (decided Dec 8):** there's no remote climate control for
  this truck. The official Ram app offers only ventilation on, start engine,
  cancel engine, lock, unlock and honk. That matches the API exactly (raw
  dump: no climate state, a 403 on the climate settings endpoint, `ROC`,
  `ROPRECOND` and `FRONTSEAT` off). The "Warm it up to 22°" card is replaced
  by an "Air it out" card with a **Vent** button (`ACV`). Its note says seats
  and wheel warm up by themselves. That copy is only true if Auto-On Comfort
  is set to "Remote Start" in the truck's own Uconnect settings, so the owner
  should check that. The mockup is updated. Details are in
  `docs/uconnect-api.md`.

**Network and identity: Tailscale.**
- The server joins the tailnet itself with `tsnet` and is served only on the
  tailnet. No Funnel and no public address.
- Every request is checked with `WhoIs(remoteAddr)`; only allowed users get
  through.
- Tailscale ACLs restrict the port to the owner's own devices.
- **Until then (decided Dec 8):** the server listens on `0.0.0.0:8080` so
  the phone can reach it. It's plain HTTP, so it logs a warning at startup.
  Reach it over the development machine's Tailscale IP, which is encrypted, not the Wi-Fi
  IP.
- **Device cookie (decided Dec 8, when the truck controls went in).**
  Signing in hands the browser a random `ram_connect_device` cookie
  (HttpOnly, SameSite=Strict, path `/api/`, 90 days). Every other API call
  needs it, so someone on the same network who hasn't typed the Ram
  password can't read the truck or send it commands. The server keeps only
  hashes of the cookies, in memory. Signing out on any device signs out
  every device, because they share the one Ram session. This replaces the
  earlier "no command endpoints until WhoIs" rule. WhoIs and HTTPS still
  come with tsnet; then the cookie gets `Secure` too.

**Ram sign-in happens in the app, not from a stored secret.** Decided Dec 8,
replacing the earlier plan of keeping the email, password and PIN in OpenBao.
The PWA has a sign-in screen. The server uses the password once to log in,
then forgets it and keeps only a long-lived session token.

How the login works (from py-uconnect 1.0.5, `auth.py`):
1. Gigya (SAP Customer Data Cloud) `accounts.webSdkBootstrap`, then
   `accounts.login` with email, password and `sessionExpiration`. This
   returns a `login_token`.
2. `accounts.getJWT` with the `login_token` returns an `id_token` (JWT).
3. The brand's `token_url` swaps the JWT for a Cognito identity and token.
4. Cognito `GetCredentialsForIdentity` returns AWS credentials (about 1 hour).
   API calls are signed with SigV4.

py-uconnect asks for a 300-second Gigya session and logs in again with the
password every hour. Our plan is to ask for a long session (90 days; `-2`
means "never expires" per SAP docs, but a site's policy can override it). We
then run steps 2–4 every hour using only the `login_token`.

**This is not verified yet.** `scripts/check_long_session.py` tests it on the
real account. If Ram's login site won't give out long sessions, the fallback
is: sign in from the app, keep the password in server memory only, and sign
in again after every restart.

**Login page (decided Dec 8).** The PWA has a login page asking for email
and password; the 4-digit Ram PIN comes next, on its own screen (see "PIN
after sign-in" below). Defaults chosen; easy to change later:
- **Memory only.** `uconnect.SessionKeeper` holds the session, credentials
  and PIN in memory. Nothing is written anywhere, so a restart or redeploy
  sends you to the login page. If that gets annoying, persist the session
  token (OpenBao or an encrypted file on the pod's volume).
- **PIN after sign-in (changed Dec 8, the owner).** It's off the login page.
  Straight after signing in the app asks for it, twice; the two must match
  before anything is sent, and the server checks it with Ram's PIN service
  before keeping it with the sealed session. Settings → Security → Ram PIN
  changes it the same way. Not typed per command.
- **Back to the login page.** Every API answer that needs a new sign-in is
  `401` with `{"error": "signed_out" | "session_expired" |
  "sign_in_rejected" | "sign_in_incomplete"}`. A wrong PIN isn't one of
  them (`422 pin_rejected`): the session is fine. The PWA
  sends the user to the login page on any 401, with a message for the
  reason. The home screen re-reads `GET /api/truck` every 5 minutes and
  whenever the app comes back to the foreground. That mints fresh
  credentials when needed, so an expired session is caught there and not
  mid-command. Ram being unreachable is `502 ram_unavailable` and
  keeps you signed in, though when the app is just opening it shows the login
  page with the reason (Dec 26). If Ram takes the password but refuses access for the
  brand-new session, that's `401 sign_in_incomplete`, never "expired". The
  server logs every Ram refusal (except plain signed-out) with Gigya's reason.
- **A session is its token plus Gigya's cookies.** The sign-in's cookie jar,
  including the `gmid` device ID, stays with the `Session`, and every
  `getJWT` uses it. If we ever save the session to survive restarts, save
  the cookies too.

**Risky commands can need a passkey (built Dec 9).** A device can enrol a
WebAuthn passkey and Settings can ask for it before every command. It's a
device-side prompt, not a server policy: the device cookie is still the API
credential, like "Ask for the PIN", and the server still uses the sealed PIN.
The phone has no Face ID, so the prompt uses Touch ID where that's the
platform authenticator. WebAuthn only works over HTTPS, so passkeys need the
tailnet's Serve origin. Start and stop keep their one-second hold and unlock
keeps its second tap. Also planned:
- rate limiting on commands
- an audit log of every command
- a push notification for each command ("Truck unlocked at 21:30")

**Truck controls (decided Dec 8).**
- The app uses the account's first vehicle. The vehicle list is read once
  per account and kept in memory.
- Status is three reads: `status/` (v3, then v4 if v3 isn't there),
  `remote/status/` and `location/lastknown/`. If the location can't be read,
  the rest still shows.
- Commands: `POST /api/truck/commands {"action": "lock"}` answers `202`
  with a `commandId` as soon as Ram takes it. The PWA then asks
  `GET /api/truck/commands/{id}` every 3 seconds for up to 90 seconds. The
  server asks Ram's `last-status`, then `status`. No request waits the
  minute a truck can take.
- One command at a time: the other buttons are disabled while one runs.
- The PIN is swapped for a `pinAuth` token before every command and never
  cached. If Ram refuses the PIN, the server forgets the PIN (not the
  session) and answers `422 pin_rejected`, so the same wrong PIN isn't
  tried again; the app asks for the PIN.
- After a command works, the app shows its effect (locked, running...)
  until the truck reports something newer, at most 10 minutes. Ram's status
  can lag behind the command.
- Errors from the vehicle API never include URLs, because the paths hold
  the account ID and VIN.
- The PIN path uses the platform in lowercase (`ignite`). The vehicle list
  says `IGNITE`; older py-uconnect always sent `ignite`.

**Frontend: a PWA.** Added to the iPhone home screen, so it needs no App
Store, no Xcode and no developer account. A native SwiftUI app is only worth
doing later if widgets or lock-screen buttons become important. Siri can
already hit the API through an Apple Shortcut.

**Deploy: the homelab cluster.** Docker image, Kubernetes manifests, FluxCD.

## Design (agreed: the "cute" version)

There's a working mockup in `docs/design/cute-mockup.html`; open it in a
browser. It's the spec, so the PWA should match it.

- **Look:** soft pastel and rounded, on a cream background (`#FFF7EE`) with
  white cards. Accents: coral for engine and start, teal for "locked/OK",
  amber for climate, lavender for the map. Nunito font. That's the Sunrise
  theme; Settings › Themes offers ten more (`web/themes.css`) that keep
  the same roles: `--coral-*` is each theme's main colour, `--lavender-*`
  its second colour, and amber (heads-up) and mint (good) stay amber and
  green in every theme so their meaning doesn't change. Each theme also
  brings its own texture, light and corner shape, not just new colours.
- **Folded (outer display, 5.4"):** one column, one-thumb use:
  1. truck hero
  2. status line ("Locked and cozy")
  3. hold-to-start pill (1 second hold, Touch ID)
  4. "Air it out" card with a Vent button (ventilation; no temperature
     control exists for this truck)
  5. 2×2 tiles: Lock, Unlock, Honk & flash, Locate
  6. bottom tab bar (not built: there's only one screen so far)
- **Unfolded (inner display, 7.6", nearly square):** two panes. Truck, start
  and tiles on the left; map, the "Air it out" card and fuel/tires on the right. The layout
  is picked from the viewport's shape, so folding and unfolding switch it
  instantly. Both layouts share one state. Sign-in and loading stay a
  420 px column. All trips and the journey use the whole display (the owner,
  Dec 8: the tiles sat in a narrow column in the middle): `main` grows to
  1200 px for them, and each day's tiles sit in as many ~300 px columns as
  fit (2 unfolded, 3 in landscape), the same height in a row with their
  chips along the bottom. The journey keeps the map full width on top up
  to 959 px, with Set off and Arrived side by side; from 960 px it's two
  panes, a sticky map on the left and the details on the right.
- **Truck image (built Dec 8):** the app shows Ram's own picture of the
  truck, the one the official app shows. The vehicle list's `image_url` is
  null, but `POST v4 .../image/` answers with a link to it. The server
  downloads it once per vehicle (https only, no redirects, at most 5 MB, and
  the bytes must really be an image), keeps it in memory, and serves it at
  `GET /api/truck/image`, so the page still loads nothing from other sites.
  If Ram has no picture, the cartoon stays. Photo upload is only needed if
  that ever fails.
- **Tires in psi (the owner's call, Dec 8).** Ram reports kPa; the PWA
  converts (`pressureText` in `web/app.js`).
- **Dark mode (the owner asked, Dec 8).** A "Dark mode" switch at the bottom
  of the home screen. It follows the phone's setting until used, then the
  choice is saved on that device (`localStorage`). Every colour in
  `web/app.css` is a `light-dark()` pair on `:root`, and the switch only
  sets `data-theme` on `<html>`. The map drawing and the ground under the
  truck are coloured from CSS so they follow too.
- **VIN shown (the owner's call, Dec 8).** The gauges card ends with the VIN,
  in a monospaced font (so 0/O and 1/I are easy to tell apart), and one tap
  selects it for copying. `GET /api/truck` sends it, behind the device
  cookie. It still never goes in logs or errors, and the UID never goes to
  the PWA.
- **Last drive card (Dec 8).** Under the map: the day and start–end times
  of the last finished trip, then distance, time on the road and fuel, and
  a line with average and top speed. It leaves out where the trip went: the
  server doesn't pass places on. The card stays hidden if Ram has no trip
  or the trip report fails, since the rest of the screen doesn't need it.
- **All trips (Dec 8).** The Last drive card's "All trips" button opens a
  screen like the official app's: trips grouped by day (Today, Yesterday,
  Sun, Dec 6), each with start–end time, distance, time on the road and
  fuel, and "Show older trips" at the bottom. No places, as above.
  - Ram's list call wants query parameters nobody has worked out yet (see
    `docs/uconnect-api.md`). But trips can be read one by one, and their
    IDs count up one per drive (198, 199, 200). So `truck.Truck.Trips`
    walks back from the last trip, ten numbers a page. A number Ram has no
    trip for is skipped; a page with none at all ends the list.
  - Ram is asked two trips at a time. Asking all ten at once made pages
    fail on the truck in testing. A trip Ram turns down is asked for once
    more at the end of the page. A page shows the trips that came back and
    says how many Ram held back (`missing`); only a page with nothing at
    all fails. The server logs why (`Ram held back some trips`), so the
    status Ram sends (429 or otherwise) shows up in the log.
  - A finished trip never changes, so the server saves each one (in the
    store) and asks Ram only once.
  - The screen fills itself in (the owner, Dec 8: "it should keep loading all
    the trips itself"). It shows the saved trips straight away, then walks
    back through every page on its own until trip 1, with no "Show older"
    button. After a page that had to ask Ram (`askedRam`) it waits 2.5
    seconds, so Ram isn't rushed; saved pages follow at once. A page Ram
    held trips back from is asked for again after 5, 10, 20 and 40
    seconds ("Ram held back 2 trips. Asking again in a few seconds…"). If
    Ram doesn't answer at all, the trips on screen stay and the page is
    retried the same way. Trips merge by number, so nothing on screen
    disappears while the walk catches up, and only trips new to the list
    animate in. The list ends with "That's every trip Ram has." Leaving
    the screen stops the walk.
- **Trip tiles and the journey screen (the owner asked, Dec 8: "each of the
  trip has to be a tile with ... the travel address, when click on tile,
  it should show the journey in maps", with a map thumbnail on each).**
  This reverses the earlier "no places" rule for trips; it's the owner's
  call, since they're his drives on his own server.
  - Each trip is a tile under its day, and grows taller rather than cut
    text off (the owner, Dec 8: the first version truncated addresses): a map
    banner of the route across the top (2.2:1, lazy-loaded, reused when
    the list redraws), then times and distance, then From and To on their
    own lines with a mint and a coral dot, each giving the place's name
    and address in full ("Fake Home · 22 Pretend Ave, Faketown"; only a
    very long one is clamped at two lines). A round trip is one line with
    a half-mint, half-coral dot; a drive without places says "Ram didn't
    note where this drive went". Then chips for duration, fuel, average
    speed and L/100 km.
  - Tapping a tile, or the Last drive card on home (it gained the From →
    To line and a forward button), opens the journey screen: the route map
    with the OpenStreetMap credit, "Set off" and "Arrived" cards with
    times and full addresses, six stats (distance, time on the road, fuel,
    average and top speed, and L/100 km worked out from fuel and
    distance), and "Open the route in Apple Maps" (driving directions
    between the two places, hidden without both). Back returns to where
    it came from, at the same scroll position, and the list keeps loading
    meanwhile.
  - Until a map picture loads, or if there's none (`no_route`), a drawn
    route in theme colours stands in, so there are never broken images.
  - The server side: `uconnect.Trip` gains `Start`/`End` (`TripPlace`) and
    `Route` (see `docs/uconnect-api.md`). Trips are sealed in the database
    (migration 002 dropped the trips saved before, which had no places, so
    they're read from Ram again). `GET /api/truck/trips/{n}/map` draws the
    route (720×420, or `?size=thumb` 660×300 for the tile's banner) with
    `streetmap.RoutePicture`: the closest zoom from 17 down to 3 where the
    route fits with a 12% margin, a coral line on a white casing, a mint
    start dot and a coral end dot, JPEG. The browser may keep each one a
    week (a finished trip doesn't change). 400 `bad_trip_number` /
    `bad_map_size`, 404 `no_route`. The route itself never goes to the
    PWA; the server strips it from every trip it sends. Thumbnails load
    lazily so scrolling the list doesn't pull tiles in bulk.
- **Login page:** built straight into `web/` (not in the mockup). It has a
  sleeping truck with "z"s, "Hi there", a white card with email and
  password, a coral "Sign in" pill, and an amber notice for problems ("Your
  Ram session ran out. Sign in again to keep going."). The font stack is
  `Nunito, ui-rounded`, so the iPhone shows SF Pro Rounded and nothing loads
  from Google.
- **Built differently from the mockup, for now:** no "−8° outside" chip
  (the API gives no outside temperature), no camera button (photo upload
  isn't built), and the start pill still says "Hold for a second": the hold
  stays even when a passkey approves the command.
- **Street map (Dec 8, the owner OK'd OpenStreetMap).** The map card shows a
  real street map around the truck, with a pin dropped in the middle and
  "© OpenStreetMap contributors" in the corner. The server draws it
  (`internal/streetmap`): it downloads OSM tiles at zoom 17, at most two at
  a time with an app User-Agent, keeps each tile a week, and stitches a
  480×282 PNG centred on the truck. `GET /api/truck/map` serves it. The
  endpoint takes no place from the browser: it uses wherever the last
  overview saw the truck, so it can't fetch tiles for anywhere else. OSM's
  tile servers do see which area is asked for. In dark mode the picture
  is inverted and softened by a CSS filter. Without a place, or if the
  tiles fail, the mockup's drawing stays. The navigate button still opens
  Apple Maps.
- **Motion (Dec 8: the owner asked for cool animations, then "crazy
  looking").** Everything that moves lives in `web/motion.css` and
  `web/motion.js`; `app.css` and `app.js` stay still. What to look for:
  - A slow aurora of coral, lavender, mint and amber behind the app.
    Screens zoom in and their cards flip up one after another; buttons
    ripple from the touch point and squish back with a spring; dark mode
    spreads out in a circle from its switch.
  - The truck (drawing or Ram's photo) drives in with speed streaks,
    skids to a bounce and kicks up dust; clouds drift. Starting revs it
    (shake, smoke, sparks); while running it rumbles and puffs exhaust.
    Honk & flash shakes the screen, flashes the headlights three times and
    pops a "BEEP BEEP!" bubble.
  - The truck's name shimmers; a gloss sweeps across the control tiles;
    lock, unlock and vent pop, ring and throw sparks when they change;
    holding start makes the knob throb with a pulsing ring while the fill
    streams stripes and sparks.
  - Numbers count up (fuel range, odometer, the Last drive's stats); the
    fuel bar springs to its level with a shine; the street map drifts
    closer and the pin drops with a ripple.
  - Confetti on success popups, coloured for the action (mint for lock,
    coral for unlock and start).
  - Trips: shimmering placeholders while the first trips load; tiles slide
    in one after another and lift when touched.
  - The loading screen's ram paws the ground and charges.
  - Effects that react to changes wait 1.5 s after the home screen
    appears, so the first load doesn't set them all off.
  - Bolder pass (Dec 8: "I need more aggressive animation. make this the
    best app"):
    - The hero has a living sky that follows the phone's clock: a turning
      sun by day, a low sun and warm tint at dawn (5–8) and dusk (18–21),
      and at night a moon, twinkling stars and headlights that glint every
      few seconds. The sky moves against the page as it scrolls and leans
      with the mouse. The truck breathes on its springs while idle (not
      while its plate is being placed).
    - Each command that goes through gets its own moment. Lock: a mint
      padlock slams down, the shackle snaps shut, a ring rushes out, the
      truck jolts and the screen's edges glow. Unlock: a coral padlock
      pops up, the shackle springs open and confetti shoots up. Start: a
      rev counter pops over the truck and its needle swings to the red
      line before settling, with a shockwave; heat shimmers over the
      tailpipe while it runs. Stopping makes the truck sink and sigh.
      Honk: sound-wave rings, loudest out of the front, cross the screen.
      Locate: a radar sweeps the map while it asks, then pings when found.
      Vent: streams of air swirl round the cabin.
    - A trip opens out of its tile (the tile grows into the map), and the
      list steps forward again on the way back. Buttons tip toward the
      finger and spring back. Cards deal in faster.
    - The odometer rolls like a real one the first time it's on screen.
      The fuel bar ripples like liquid. The battery line draws itself.
      Stats columns spring up one after another.
    - Popups: a good one spins its tick in and trails sparkles, a problem
      shakes its head.
    - Pull home down from the top and the truck rears up; let go far
      enough and it pops a wheelie and checks on the truck (the same as
      tapping refresh). Refreshing any other way does a small wheelie.
    - Measured in desktop Chrome at 4× CPU throttling: 60 fps with start,
      exhaust and confetti at once, worst frame 33 ms during a lock slam.
      Check it on the iPhone itself.
  - With Reduce Motion on (iPhone Settings → Accessibility → Motion)
    all of it is off and numbers are set directly. The sky isn't shown
    and pull to refresh does nothing (refresh button only). A hidden
    page pauses everything.
- **App icon (Dec 8).** the owner asked for an aggressive Ram logo. The icon is
  our own drawing instead: a ram in side view, head down and charging, with
  a big ridged coral horn, an angry brow and a snort, on a dark background
  with a coral glow (`web/icon.svg`, with 180, 192 and 512 px PNGs drawn
  from it with `rsvg-convert`). Ram's badge is Stellantis's trademark, so
  it isn't copied; if the owner supplies the official image, it can be swapped
  in.
- **Tone of copy:** friendly. "Hold to start", "Purring · 14:58", "Locked and
  cozy", "Getting comfy" while running, "Air it out" / "Airing out", "All
  happy" for tires.

## Dev environment gotcha

Claude's cloud workspace can't reach proxy.golang.org or sum.golang.org, so
it can't download modules. Vendoring the dependencies once lets it build and
test offline:

```sh
make deps && go mod vendor
```

Claude Code running on the development machine doesn't have this problem.

**Go version.** The development machine runs Go 1.25.1, pinned by `GOTOOLCHAIN=go1.25.1`
in the user's global Go env. Ginkgo v2.36+ and Gomega v1.45+ need Go 1.26+,
so the Makefile pins Ginkgo v2.35.0 and Gomega v1.44.0, and `go.mod` says
`go 1.25.0`. `deploy/Dockerfile` builds with `golang:1.25` to match. Bump
the pins and the image together if the development machine moves to a newer Go.

## Done

- Dec 8, 2026, "Under the hood" card on home (the owner asked, through the
  commands agent): battery charge and voltage, oil level and pressure
  (psi), oil, coolant and transmission temperatures, next service when
  Ram fills it in, and one line for the ABS, brake fluid, power steering
  and transmission warnings; "Reported 4 h ago" in its corner, since it's
  only as new as the truck's last report. The fuel line adds litres
  ("480 km to go · 86 L"), and a tire shows its sensor's word when it
  isn't NORMAL ("Rear left 32 psi · low"). Assumption: Ram sends no units
  for temperatures and oil pressure; they're shown as °C and kPa (as psi)
  because the real values only make sense that way. Also in this
  stretch: refusals that come back as only a reason code (`ERR_ACV_SOC`)
  count as failed, and only Locate watches the truck's own report.

- Dec 8, 2026, commands stuck on "Looking…"/"Unlocking…" (the owner): Ram
  took Locate, Lock and Unlock, but no progress check said done in a word
  we know, and one check could take ~90 s while Ram was slow (three places
  asked one after another, 30 s each). Now the server asks the three at
  once within 12 s and logs Ram's word when it changes; the app has a
  hard 90 s limit from the tap, cuts each check off at 15 s, always
  resets the button, and finishes Locate as soon as the truck reports a
  newer location (other commands go by Ram's notifications, since the
  truck sends no status report after a lock or unlock). After 20 s the button
  says "Still looking…"/"Still waiting…" with "The truck can take a
  minute"; the "not answered" popup quotes Ram's last word. New read-only
  `scripts/check_command.py`.

- Dec 8, 2026: `make deps` (pinned versions above), `.venv/` ignored,
  `git init` on `main` and first commit. All five suites run. `make cover`
  shows 0% until there's code, which is expected.
- Dec 8, 2026: fixed `check_uconnect_login.py`. With py-uconnect 1.0.5 it
  failed with a `TypeError` (missing `pin`) for both regions, and that would
  have looked like "no region worked". Added `check_long_session.py`, checked
  against faked network calls (password sent only at `login`, token file
  `0600`, tokens never printed).
- Dec 8, 2026: ran `check_uconnect_login.py`. `RAM_US` works. Findings are in
  `docs/uconnect-api.md`.
- Dec 8, 2026: tiles decided (Honk & flash, Locate) and the mockup updated.
  Added `scripts/dump_raw_status.py` to look for climate support, checked
  against a faked API (nothing personal in its output or saved file).
- Dec 8, 2026: ran `dump_raw_status.py`, results in `docs/uconnect-api.md`.
  Its redaction missed the licence plate and emergency contacts in
  `preferences/`. They never left the development machine but were in the local dump file.
  Fixed and retested.
- Dec 8, 2026: climate settled. The official app has no climate controls
  either, so the mockup's climate card became "Air it out" with a Vent
  button.
- Dec 8, 2026: first Go code, `internal/uconnect` sign-in (31 specs, 100%
  coverage):
  - `Authenticator.SignIn(email, password)` runs the Gigya bootstrap and
    login, asks for a 90-day session, and returns a `Session` (UID and
    login token). It doesn't keep the password.
  - `Authenticator.MintCredentials(session)` runs Gigya getJWT, the token
    exchange and Cognito, and returns AWS `Credentials` without needing the
    password.
  - Errors: `ErrSignInRejected` for a wrong password, so we never retry and
    risk a lockout. `ErrSessionExpired` means the user has to sign in again.
  - Redirects are refused, so secrets stay on the host they were sent to.
    Each login flow has its own cookie jar.
  - `Session` and `Credentials` redact themselves when printed. `RamUS`
    holds the brand config.

- Dec 8, 2026: login page, end to end (62 specs, 100% coverage):
  - `uconnect.SessionKeeper` holds the session in memory, re-mints
    credentials 5 minutes before they expire, and remembers why you're
    signed out.
  - `internal/server` has `GET/POST/DELETE /api/session` and serves the PWA
    with a strict Content-Security-Policy.
  - `web/` has the login page and a placeholder home screen.
  - `cmd/ram-connect` wires it up on `127.0.0.1:8080` (loopback until tsnet).
  - Checked in headless Chrome: signed out goes to the login page, and
    `session_expired` shows the notice.
- Dec 8, 2026: server moved from `127.0.0.1` to `0.0.0.0:8080` at the owner's
  request, with a startup warning. Checked: listening on `*:8080`, and it
  answers on the Wi-Fi IP.

- Dec 8, 2026: the owner's first real sign-in kept showing "Your Ram session
  ran out". Login worked, but the first `accounts.getJWT` was refused:
  `MintCredentials` started from a fresh cookie jar, so a new device ID and
  none of the login's cookies. py-uconnect does getJWT in the same cookie
  flow. Fixes:
  - `Session` keeps the sign-in's cookie jar, and minting uses it.
  - A refusal right after sign-in is `ErrSignInIncomplete` /
    `sign_in_incomplete`.
  - Ram refusals are now logged.
  - `check_long_session.py` saves and reuses the cookies too.

  The cookie fix is a strong guess, not confirmed. If sign-in still fails,
  the server log line `Ram said no` has the Gigya error code.

- Dec 8, 2026: the owner confirmed the real sign-in works. Then the full app
  (155 specs, 100% coverage):
  - `uconnect`: SigV4 signing (checked against py-uconnect's own signer on
    the same inputs), `VehicleAPI` with the vehicle list, status, PIN check,
    commands and command state. `Command` values can only be the seven the
    app uses.
  - `truck`: picks the first vehicle, maps the app's actions to commands,
    and signs out on a refused PIN.
  - `server`: the device cookie, `GET /api/truck`,
    `POST /api/truck/commands`, `GET /api/truck/commands/{id}`. New answers:
    `401 pin_rejected`, `502 command_refused`, `502 no_vehicle`.
  - `web/`: the home screen from the mockup (folded and unfolded layouts,
    hold-to-start, Air it out, the four tiles, map card, fuel and tires),
    the manifest and the home-screen icon.
  - Checked in headless Chrome against a fake Ram (a scratch program, not
    in the repo): both layouts, honk, unlock with its second tap, vent and
    hold-to-start, with no CSP errors. **No command has been sent to the
    real truck yet.**
- Dec 8, 2026: after the owner's first real use (sign-in, status and a Vent
  that didn't work), the second round (177 specs, 100% coverage):
  - Command follow-up asks three places, like py-uconnect: last-status,
    the operation status, and the vehicle's notifications (matched by
    correlation ID). It keeps Ram's own status word
    (`uconnect.CommandProgress`).
  - The server logs `Sent the truck a command action=... command=<id>` and,
    once Ram has an answer, `The truck answered a command command=<id>
    result=... ram_status=...`. The app's failure notices quote Ram's word.
  - Ram's picture of the truck replaces the cartoon (see Design).
  - Tires in psi, and a dark mode switch (see Design).
  - `scripts/dump_trips.py`, checked against fake trip data: places hidden
    by whole-word key matching (so `accumulatedDistance` and `velocity`
    stay), coordinate-looking text hidden, times and distances kept.
- Dec 8, 2026: third round, after the owner ran the trip probe (194 specs,
  100% coverage):
  - What the probe found is in `docs/uconnect-api.md` ("Trip history"). In
    short: the last trip works, but the trip list and summary answer HTTP
    400 without query parameters.
  - The first run printed the trip's `encodedMapData`, an encoded route
    line, because no hidden word matched its key. The probe now hides any
    text longer than 64 characters whatever its key, plus `map`, `encoded`,
    `timezone` and `municipality` keys. That run's output is in this
    conversation and in the owner's `~/.config/ram-connect/trips-shape.json`
    (0600), which the next run overwrites. Nothing of it went into the
    repo.
  - The probe's second version tries `since`/`till` (the eco-coaching
    calls' names) and a few other time ranges on the list and the weekly
    summary, keeps Ram's error messages (with the VIN and UID replaced),
    asks for trips 199 and 198 by ID, and reads the eco-coaching trip list.
  - `uconnect.VehicleAPI.LastTrip`, `truck.Truck.LastTrip` and
    `GET /api/truck/trips/last` (404 `no_trip` when Ram has none), and the
    Last drive card.
  - The VIN on the home screen.
- Dec 8, 2026: fourth round, after the probe's second run (221 specs, 100%
  coverage). Trips by number work (`trips/199/`, `trips/198/`), so:
  - `uconnect.VehicleAPI.Trip` (takes a number, so only digits reach the
    path), `truck.Truck.Trips` (pages of ten, read together, finished trips
    kept in memory), `GET /api/truck/trips?from=N` (`{"trips": [...],
    "next": N}`, 400 `bad_trip_number` for anything but 1 to 2^53-1, the
    most a JavaScript number holds exactly).
  - The All trips screen (see Design).
- Dec 8, 2026: fifth round (Postgres, map, motion, icon; 300+ specs, 100%
  coverage):
  - `internal/store` (Postgres and Memory), the sealed Ram session saved
    and restored across restarts, devices and trips kept (see State in
    `AGENTS.md`). 503 `storage_unavailable` when the database fails, with
    its own message in the app.
  - `internal/config` reads every setting (`RAM_CONNECT_LISTEN`,
    `RAM_CONNECT_DATABASE_URL`, `RAM_CONNECT_SEALING_KEY`,
    `RAM_CONNECT_MAP_TILE_URL`, `RAM_CONNECT_MAP_USER_AGENT`) and prints
    redacted. `make db` (`cmd/devdb`) runs a local Postgres and writes
    `~/.config/ram-connect/dev.env`, which `make run` loads.
  - `internal/streetmap` and `GET /api/truck/map`: the real street map on
    the home screen (see Design).
  - All trips fixed after the owner saw "Can't reach Ram" over and over: two
    trips at a time, one more try for any Ram turned down, pages that show
    what came back (`missing`, `from`, `askedRam` in the answer), and a
    screen that walks every page by itself (see Design).
  - Motion, first pass, and the charging-ram icon (see Design).
  - A request the browser gave up on (a thumbnail scrolled away, a screen
    closed) was logged as `storage_unavailable` ("the database is
    unavailable: context canceled") when the owner ran `make up`. The
    database was fine. The store now keeps only `context.Canceled` for
    those, without `store.ErrUnavailable`.
  - Popups instead of notices (the owner, Dec 8: "Ram said no" in the log
    should show in the app "in a popup that fades away"). The server tells
    apart `ram_busy`, `ram_trouble`, `ram_refused`, `ram_slow`,
    `ram_unreachable` and `ram_unavailable` and passes Ram's HTTP status
    (`ramStatus`). The app shows a popup at the top named for what was
    being done ("Couldn't lock the truck"), why in plain words, and "Ram
    answered 429" in small print; it fades after 4.5–9 s, pauses while
    held, and goes on a tap or an upward swipe. Successes are green
    popups ("Locked up"), with confetti. Trips failures say so once per
    visit while the list keeps retrying.
  - Docker for local testing (the owner asked): `deploy/Dockerfile` (Go 1.25
    build, distroless non-root image), `deploy/compose.yaml` (ram-connect
    plus Postgres 17 on a volume, not published), `make up` / `make down`,
  secrets in `~/.config/ram-connect/compose.env`. Checked with
  `docker compose config`; the image itself wasn't built yet because
  Docker Desktop wasn't running.
- Dec 8, 2026: sixth round (activity, battery history, stats, extras,
  warm-up and trailer tires; 706 specs, 100% coverage):
  - Every command the server sends is kept in a command log (action,
    sender, Ram's status, how it ended; 90 days, newest 500). The new
    Activity screen merges it with Ram's notifications, newest first, so
    commands from the official app and reasons like `ERR_ACV_SOC` show
    too. If notifications can't be read it still shows the saved commands
    and says what's missing. Commands the warm-up sends are labelled
    `schedule`.
  - Battery readings are saved whenever status is read (one per report,
    180 days). The Battery card shows the latest charge and volts, a
    sparkline and a trend (needs three readings over 12 hours; within
    1%/day is steady) and never asks Ram.
  - Driving stats on All trips: periods (weeks start Monday, cut in the
    phone's time zone), best and worst fuel economy, and the 12 newest
    drives. Worked out only from saved trips; drives under 2 km count in
    totals but are left out of their own L/100km.
  - Extras card: open recalls, theft-alarm and stolen-vehicle status, read
    one after another and cached (6 hours when Ram answers or says the
    truck doesn't have it, 15 minutes on trouble). Only open recalls are
    shown; a 404 means the truck doesn't have that feature, not a
    failure.
  - Trailer tires: any tire whose code isn't FL/FR/RL/RR shows under
    Ram's own position code.
  - Scheduled warm-up: a plan (days, time, time zone, below-°C) saved in
    the store, and a runner that claims the day before acting so a restart
    can't start the truck twice. It skips on low battery, engine running,
    unlocked doors or unknown status. It has no outside temperature yet
    (Ram's status doesn't carry one), so it always stops with
    `no_outside_temperature`; `RAM_CONNECT_WARMUP_SENDS` is off by default
    and off means practice mode (decide and log, send nothing).
  - `internal/config` learned `RAM_CONNECT_WARMUP_SENDS`. README and
    AGENTS.md brought up to date.
  - Built by five agents side by side, then checked together: all suites
    at 100%, no two scripts sharing a top-level name, no console errors
    and no overflow at 390 and 820 px in light and dark. Unfolded, the
    warm-up card closes the main column under the controls, which ended
    long before the side column. `make reload` swaps in only the app
    container. the owner's database had picked up migrations 003–005 from a
    rebuild while the agents were mid-way; the tables, keys and indexes
    matched the finished files exactly, so nothing was reset and its first
    12 battery readings stayed.
  - `scripts/probe_extras.py` (read-only) reads recalls, theft and
    stolen-vehicle status and the `vhr/` health report, and dumps any
    trailer-looking tire fields, redacted, to
    `~/.config/ram-connect/extras-probe.json`. Recall titles and dates are
    read from likely field names until it has run; the theft line means
    "are alarm alerts paused", since nothing says whether it went off.
- Dec 8, 2026, seventh round (the owner's asks after trying the build):
  - Recalls, alarm and tracking read Ram's real fields (from his probe).
    Open means `campaignStatus` isn't "COMPLETE"; a recall dismissed in
    Ram's app but not fixed still shows, marked so. Owner-letter links are
    never sent or linked. "Under the hood" says "Recalls: none open · 2
    fixed"; the tracking line shows only while tracking is on. The health
    report (`vhr/`) is read fourth and kept 30 minutes; its `milLampStat`
    adds "Check the engine" to the warning lights. The probe now prints
    the health report's items in full.
  - Tires have their own card after the fuel card: the truck from above
    with each tire's psi by its wheel, a coral wheel and a chip ("LOW",
    or "CHECK" when only the warning is on) for one needing a look, "All
    four tires look good" / "Check the rear left", a spread line when one
    tire is 3 psi or more off the others, and the report's time. Trailer
    tires sit under a thin line while Ram reports them. Motion: the
    outline draws in and the tires drop into place once, numbers count
    up, a low tire breathes a coral ring and puffs "psst" now and then, and
    all-fine gets one mint sheen.
  - Lock and Unlock always look like plain buttons (the owner: Unlock looked
    selected on every open; it was outlined because the truck reported
    unlocked doors). The doors' state is a chip on the Lock tile, mint
    "Locked" or an amber "Unlocked" nudge, each with its time (see the
    door state entry below); Unlock waiting for its
    second tap turns a stronger coral with a dashed edge, "Tap again".
  - Exhaust comes from the truck's back (the owner: it came from the front).
    Ram's picture of his truck faces left, so photo mode mirrors the
    drive-in, dust, streaks, smoke and honk's headlight glow and bubble
    (`photoFacesLeft` in `motion.js`). Smoke is bigger and darker: a belch
    of dark puffs on start, then rolling clouds, and steadier exhaust while
    running (`--smoke` / `--smoke-dark`).
  - Licence plate (tied to the VIN): stored per VIN in `plates` (migration
    006), never logged, never in code or specs. A one-time "Add your licence
    plate?" ask on home ("Not now" is remembered on the device), tap the
    truck to edit, and a Plate row under the VIN. Drawn as a licence plate
    (a province label, a motto, our own crown). `GET/PUT /api/truck/plate`,
    `415 json_required`, `400 bad_plate` (2–8 letters or digits, one space).
    The owner types the plate. Then, after a request to mount it on the
    truck, it moved from the hero's corner onto the truck: on the drawing it
    hangs on a rear bumper; on Ram's photo it starts at a guess on the front
    bumper, and "Move it on the truck" lets the owner drag, size, turn and
    tilt it, saved per VIN in `plates.mount_*` (migration 007, all five or
    none). It rides inside `#truck-stage`, so it moves with the drive-in and
    the engine shake. Next: once the plate is dragged onto the real bumper,
    if the guess was far off, adjust the `--placed-*` fallbacks in
    `plate.css`.
    Polished: the plate's rows (province label, characters, motto) sit in a
    grid with real padding inside the border, and the type is a size smaller.
    Under 100 px wide (on the truck, beside the VIN) the motto is dropped
    rather than shrunk to a smudge. On the truck it has a dark bracket
    round it, a tight shadow and two bolts in the top corners, in photo
    mode too. On the drawing it sits flat on the bed's back end, inside
    the outline between the tail and the rear wheel, above a bumper drawn
    under the bed.
    Fitted: the plate was HTML text sized for desktop Chrome's font, and a
    wider rounded font pushed the second group past the edge. It's now one
    SVG in a fixed 240 by 120 box, each line of text given its exact width
    (`textLength`), each character an equal slot, with at least a tenth of
    the plate clear on each side. Checked with fake plates from 2 to 8
    characters in six fonts (Verdana, Menlo, Arial Black, SF Pro Rounded,
    Courier New, the app's own) on the truck, beside the VIN and in the
    form: nothing closer than 10% to an edge.
  - Warm-up's seven day buttons shrink to fit a 340 px phone.
  - Dark mode moved from the bottom of home to the top, beside refresh
    (the owner): the same switch with no words, a sun or moon on its knob,
    named "Dark mode" for screen readers. Still `#dark-mode`, so the
    circle reveal in `motion.js` now spreads from the top.
  - The page keeps clear of the camera on every side, not just the top
    (the owner: unfolded, the camera hid the settings gear in the top-right
    corner). `main` pads by each safe-area inset plus 12 px.
  - Settings (the owner: "Apps > Themes > best colour combinations"): a gear
    beside refresh opens `#settings`, grouped rows like the phone's own
    settings. App: Themes (current name and three dots in its colours) and
    Appearance (Light / Dark / Match phone, the same `theme` the header
    switch uses). Account: Sign out, moved here from the bottom of home,
    which left the home footer empty, so it's gone. Themes is its own
    screen (`#themes`) of cards, each a tiny home in that theme's colours;
    a tap applies it at once. Seven themes to begin with: Sunrise (the
    original, still the default), Glacier, Forest, Midnight Ram, Desert
    Sand, Ocean and Grape, each with a light and a dark look, and each with
    its own truck colour in the hero. The choice is device-only (`palette`
    in localStorage), and `early.js` applies it and `theme` before the
    first paint. Every new theme passes WCAG AA for its text and controls,
    light and dark. Sunrise was left as it was, though three of its pairs
    fall short: `--muted` on the page and cards (3.1–3.3:1), white on
    `--coral` (3.9:1 light, 3.0:1 dark) and `--mint-bar` on white
    (2.0:1). Worth a look with the owner before changing the original.
  - Commands work again: a few locks finished with Ram's SUCCESS. The
    silence earlier was on the truck's or Ram's side.
  - The app said "Unlocked" after those locks (the owner: "it is locked").
    The truck sends no status report after a command, and its last report
    had the driver's door unlocked. Now `GET /api/truck` sends
    `doorState {locked, at, source}`: the newer of the report's doors
    (`status.doorsReportedAt`, the remote status's own time) and the
    newest lock or unlock Ram confirmed in the command log
    (`internal/truck/door_state.go`). Failed and unfinished commands don't
    count; if the log can't be read the report is used and a warning
    logged. The Lock tile's chip shows the time: "Locked · 6:41 PM", or
    the day if it isn't today. Hovering it says whether it's the truck's
    report or a confirmed command.
  - The Ram PIN moved off the login page (the owner: ask for it after
    signing in, typed twice and matched, changeable under Settings →
    Security). Signing in keeps no PIN; `GET /api/session` says
    `pinSet`, and the app opens "Set your Ram PIN" (`#pin-screen`,
    `web/pin.js`/`.css`: four boxes over one number field, so the number
    pad, pasting and backspace just work; an eye shows the digits). The
    two entries must match before anything is sent. `PUT
    /api/session/pin` (JSON only) checks it with Ram's PIN service, which
    sends the truck nothing, and only then keeps it in the sealed session;
    a wrong one leaves the old PIN. Until a PIN is set, commands answer
    `409 pin_required` before anything reaches Ram, and the app opens the
    PIN screen. A wrong PIN is `422 pin_rejected` (not 401, which would
    sign out); one Ram refuses when a command goes out is forgotten and
    the app asks again. Three wrong PINs within 15 minutes, counting ones
    refused on a command, and the next try is `429 pin_attempts` without
    asking Ram, since Ram may lock remote commands after a few. A session
    saved before this change keeps its PIN. Settings has the Security
    group; the setup screen has no skip, only "Not your account? Sign
    out".
- Dec 8, 2026, driving insights (first of the owner's one-at-a-time queue):
  - Ram's trip report already scored each drive and the app dropped it.
    `uconnect.Trip` now keeps `Driving` (`TripDriving`): idle seconds,
    hard brake / launch / corner counts, day and night percent, and drive
    styles. Each figure is a pointer, so a missing one isn't a clean zero,
    and `-1`, a count that isn't whole, or a share over 100 reads as
    missing. Trips are sealed JSON, so it rides along for trips saved from
    now on; trips saved earlier show "Not recorded" and aren't fetched
    again (Ram is never asked in a burst).
  - Journey screen: a "How it went" card with chips (idling, each kind of
    hard event, or a mint "No hard brakes, launches or corners") and a
    daylight / after-dark bar.
  - All trips: a "Smoothness this week" card above the stats, from
    `GET /api/truck/insights?zone=` (`400 bad_zone`, behind the device
    cookie), this week and last, weeks from Monday in the phone's zone.
    Smoothness is 100 less 10 points per hard brake, launch or corner per
    100 km (so 2 hard brakes in 184 km is 89), never below 0, over drives
    of 2 km or more, and only once the week has 10 km of those; until then
    the card says how far it has to go. Bands: 90+ smooth (mint ring),
    70–89 mostly smooth (amber), under 70 a bit rough (coral). It also
    shows the change from last week, idling and after-dark shares of
    driving time, and how many drives weren't scored.
- Dec 8, 2026, mileage log (second in the queue):
  - Each trip can be marked Work or Personal on the journey screen, with
    an optional "What it was for" note (up to 80 characters, put on one
    line). Tapping the chosen one again unmarks it. Trips marked Work get
    a small "Work" chip on their tiles.
  - Ram's trip report has its own `isBusinessTrip`; `Trip.BusinessByRam`
    keeps it (nil when missing). the owner's own mark wins. Without one, Ram's
    "work" counts (the journey says so), but Ram's "not work" doesn't make
    a trip personal: the report says it for every trip nobody marked.
  - Marks live in `trip_tags` (migration 008), by VIN and trip number.
    Decision: the note is sealed with the same key as trips, under its own
    purpose ("ram-connect trip tag v1"), since a note can name a client or
    a place; the work/personal word isn't, since it says nothing about
    where the truck went. A note that won't open (another key) is dropped
    and the mark kept.
  - Settings › Mileage log › Export a spreadsheet: a period (this month so
    far, the eleven before, this year so far, last year), Work trips or All
    trips, and "Get the spreadsheet". The CSV has date, set off, arrived,
    from, to, purpose, marked by (You or Ram's trip report), note and km,
    then work, personal, not-marked and all-driving totals (the totals
    always cover every trip in the period, so the share driven for work
    can be worked out). No odometer column: trips don't carry one.
  - On the phone: the app fetches the CSV, then the button turns into
    "Save or share", since iPhones only open the share sheet straight from
    a tap (not after waiting on the server). Where sharing a file isn't
    offered, it downloads instead.
  - Endpoints, all behind the device cookie: `GET /api/truck/trips/tags`
    (`{"tags": {"200": {"purpose", "note"}}}`), `PUT
    /api/truck/trips/{number}/tag` (JSON only, `415 json_required`, `400
    bad_trip_number` / `bad_tag`, `503 storage_unavailable`), and `GET
    /api/truck/mileage.csv?from=YYYY-MM-DD&to=YYYY-MM-DD&zone=…&only=work|all`
    (`400 bad_zone` / `bad_range`: missing or unreadable days, the last
    before the first, more than 366 days, or another filter).
- Dec 8, 2026, fuel cost (third in the queue):
  - Each status read saves a fuel reading (percent, litres, odometer,
    the fuel report's own time), once per report, kept 365 days
    (`fuel_readings`, migration 009). Nothing new is asked of Ram.
  - Fill-ups are spotted from the readings: a rise of 15% of the tank, or
    10 litres when there's no percent, between neighbouring readings. A
    rise the next reading takes back while the truck barely moved (under
    30 km, or within 6 hours without odometers) is the gauge sloshing and
    doesn't count. Litres come from the tank size when only percent is
    known ("about 64.7 L").
  - the owner prices a fill-up by the litre or by the total paid, can say
    "Not a fill-up" (dismissed, kept as a row so it stays hidden), or adds
    one the reports missed. `fill_ups` holds priced, dismissed and added
    ones; `fuel_settings` holds the tank size (20–200 L, optional) and
    currency (CAD default; CAD, USD, EUR, GBP, AUD, INR). Unsealed: no
    place, no secret.
  - Costs: each fill-up; each month (spend, litres, cost per 100 km, the
    month's work drives and how many fill-ups still need a price); each
    trip on the journey screen. A trip's cost is its fuel at the price of
    the last priced fill-up before it set off; cost per 100 km is the
    costed trips' cost over their distance (shown from 10 km).
  - On the phone: a "Fuel this month" home card that asks "What did it
    cost?" for a fill-up in the last 14 days with no price, a Fuel screen
    (months, fill-ups, Change/Add price, Add a fill-up), a "Fuel for this
    drive" line on the journey, and Settings › Tank and money.
  - Endpoints, behind the device cookie: `GET /api/truck/fuel?zone=`,
    `PUT /api/truck/fuel/fill-ups/{id}` (ID is the time in Unix seconds;
    `{pricePerLitre}`, `{totalPaid}` or `{dismissed}`), `POST
    /api/truck/fuel/fill-ups` (`{at, litres, pricePerLitre|totalPaid}`),
    `PUT /api/truck/fuel/settings`. JSON only (`415 json_required`); `400
    bad_zone` / `bad_fill_up` / `bad_fuel_settings`, `404 no_fill_up`,
    `503 storage_unavailable`.
- Dec 8, 2026, service reminders (fourth in the queue):
  - Five usual items are added for the truck the first time the Service
    screen is read: oil and filter (8,000 km or 6 months), tire rotation
    (10,000 km), engine air filter (30,000 km or 24 months), cabin air
    filter (20,000 km or 12 months), brake check (20,000 km or 12 months).
    These are common intervals, not Ram's, and the screen says so: the owner
    changes them to match his owner's manual (500–100,000 km, 1–60 months,
    either can be empty but an item that's on needs one), turns any off,
    and adds his own ("custom").
  - He records each service: the date (not ahead of today), the odometer
    (filled in from the truck's newest reading) and an optional note (80
    characters). Notes are sealed ("ram-connect service note v1"), since
    one can name a shop; the rest is unsealed (`service_items`,
    `service_records`, migration 010). A record kept by mistake can be
    removed (tap Remove twice).
  - Due rule: whichever of km or months comes first. "Due soon" is within
    10% of the interval but never closer than 500 km or 21 days; "due"
    from the mark to the same window past it; "overdue" beyond. The km
    count needs the last service's odometer and a current one (the newest
    fuel reading's); a service typed in with a higher odometer than the
    last reading counts from the service. The km-a-day pace comes from
    the last 90 days of readings once they span a week, and turns the km
    left into an "around Jan 20" date.
  - On the phone: a home card only while something is due soon, due or
    overdue ("Tire rotation is overdue · 1,340 km past due") with "Done
    it" (opens the record form, prefilled) and "Later" (hides that item's
    card for 7 days, this phone only: `serviceSnoozed` in localStorage);
    a Service screen (from the card and Settings › Service reminders) with
    each item's state, a bar to due, when it's next due, last done, how
    often, Change and History.
  - Ram's own `daysToService`/`distanceToService` (empty for this truck so
    far) shows on the oil item as "Ram's own reminder" when the truck sends
    it, read from the overview the app already has. There's no oil life
    field: `oilLevel` is the oil level, so nothing is said about oil life.
  - Endpoints, behind the device cookie: `GET /api/truck/service?zone=`,
    `PUT /api/truck/service/items/{id}`, `POST /api/truck/service/items`,
    `POST /api/truck/service/items/{id}/done`, `DELETE
    /api/truck/service/records/{id}`. JSON only (`415 json_required`);
    `400 bad_zone` / `bad_service_item` / `bad_service_record`, `404
    no_service_item` / `no_service_record`, `503 storage_unavailable`.
- Dec 9, 2026: fixed a production `storage_unavailable` when saving a trip.
  Ram handed out trip number 4490001229, past what a 32-bit `integer`
  column holds (max 2147483647), and both `trips.number` and
  `trip_tags.number` were `integer`. Migration 011 changes both to
  `bigint`. The app's own cap, `maxTripNumber` in `server/truck_api.go`,
  was raised from a billion to 2^53-1 (the most a JavaScript number holds
  exactly) since trip numbers ride to the app as JSON numbers. Specs now
  save and read back a trip (and a tag) at 4490001229, and the server
  rejects 2^53. Also fixed `openEmptyPostgres` so it truncates every table
  from migrations 001–010, not just three, which had let leftover
  `trip_tags` rows leak between specs.
- Dec 9, 2026: themes change more than colour, and there are eleven.
  Each palette also sets `--theme-page-pattern`, `--theme-hero-glow` and
  `--theme-radius`: a texture drawn with CSS gradients, a soft light
  behind the hero's sky, and the corner shape of the large surfaces
  (cards, hero, trip tiles, settings groups, stats panels). Adding a
  theme means copying one block in `web/themes.css` and adding it to the
  `palettes` list in `web/settings.js`; the Settings card carries its own
  `data-palette`, so its little home shows the texture, glow and corners
  with no extra JavaScript. Four new themes: Ember (burnt orange and
  smoke), Neon (electric pink scanlines and sharp corners), Aurora
  (green and violet ribbons over polar night) and Sakura (blossom pink
  and soft corners). Midnight's light `--mint-bar` (and its toast edge)
  was darkened to clear 3:1. `web/themes_test.go` checks every palette
  defines the same variables as Sunrise, no stylesheet loads anything
  from outside, Settings lists each theme once, and every theme but
  Sunrise passes WCAG AA in light and dark; `make cover` runs the web
  suite. Sunrise keeps its known shortfalls, written above.
- Dec 9, 2026: commands can ask for the PIN every time.
  Settings → Security has "Ask for the PIN", kept on the device
  (`askPin` in localStorage). When it's on, every command — lock,
  unlock, start, stop, honk, vent, locate — opens the PIN screen first
  (`#pin-screen` in `web/pin.js`, now also a one-entry "Confirm your Ram
  PIN" mode), and the typed PIN rides in `POST /api/truck/commands` as
  `pin`. Ram checks it on that command and it is never saved; the sealed
  PIN stays as it was. A wrong typed PIN counts toward the same
  three-in-15-minutes guard but doesn't forget the saved one, and a
  right one clears the count. Cancel sends nothing. Four digits or
  `400 invalid_pin`. Warm-up still uses the saved PIN. Specs cover the
  typed path, the guard and the log holding no PIN.
- Dec 9, 2026: commands buzz and chime when their result arrives.
  `web/feedback.js` listens to `ram:toast` when it names an `action` and
  plays a short Web Audio chime with a matching vibration: a rising pair
  and double buzz for success, a falling pair and one longer buzz for
  trouble, a single note when the truck hasn't answered yet. Nothing
  sounds for other popups. Audio is unlocked on the command press because
  browsers won't start it later; vibration is Android only, since iOS
  Safari has no Vibration API, and the iPhone's silent switch mutes the
  chime. Checked in headless Chrome with stubbed audio and vibration.
- Dec 9, 2026: each fill-up shows the kilometres since the one before it.
  The distance is the sum of saved trips that started between the two
  fill-up times, so it follows the trip log rather than the odometer. A
  dismissed fill-up is skipped and the next one counts across it; the
  first fill-up has nothing before it. Zero means no saved trips in the
  gap. The fuel report now loads trips for the same year as the fill-ups
  (it used to load eleven months). Three truck specs cover the boundaries,
  a gap with no trips, and a dismissed fill-up; `web/fuel.js` shows the
  distance under each fill-up. No migration.
- Dec 9, 2026: six smart extras, all from the saved data.
  The mileage log's JSON endpoint (`GET /api/truck/mileage`, no-store)
  sums work use for a period (work km, share, fuel cost and its work
  share, "about" when derived) and suggests Work/Personal for an untagged
  trip whose destination has a strong tagged history; a suggestion is a
  chip only, and a mark or Ram's work flag wins. Settings › Mileage log
  shows the work-use card for the chosen period. All trips opens with a
  monthly recap: this month's km, L/100km, fuel spend in the fuel
  currency, work km and share, against the average of the previous three
  months. The fuel report adds the next fill-up (litres left, range,
  days and cost at the last price, or "full") and a fuel check when the
  last 30 days were more than 15% thirstier than the 30 before, naming
  short trips, lower smoothness or winter. Service names its most
  pressing item for a next-up card; battery health watches a 30-day
  voltage slope. Specs cover the calculations, the JSON endpoint, the
  empty cases and the cards; no migration.
- Dec 9, 2026: offline start (queue item 5), in two layers.
  - Works now, over plain HTTP: every live truck read keeps a copy of
    home on the device (`offlineCopy` in localStorage: the overview's
    name, year, VIN, status and door state, plus the last drive's card
    with only its times, numbers and the two places' short names; no
    route, no PIN, no token). When the server can't be reached (a network
    error, or no answer to the first check within 6 s), home shows that
    copy with an amber "Offline · as of 6:41 PM" banner. Commands and the
    trip card are held back with a popup saying why; nothing is ever
    queued. It asks `/api/session` again by itself, waiting 5 s, then 10,
    20, 40 and 60 s at most, and at once when the phone comes back
    online or the app is reopened; any answer (even a 401) means it's
    back, and the app's own reads take over. Sign-out and every 401
    delete the copy.
  - With HTTPS only (iPhones allow service workers only on secure
    pages, so this does nothing on the tailnet's plain HTTP yet):
    `web/sw.js` keeps the app's own files so it opens with the server
    down. The server lists them at `GET /app-shell.json` (no cookie, the
    names are the same for everyone, `no-cache`), with a version that's
    a hash of the files, and serves `/sw.js` with `no-cache`. Each
    version gets its own cache and answers everything from it, the page
    included, so the page and its scripts always come from one build; a
    new build installs in the background, says "Updated: close and
    reopen the app to use it", and takes over on the next open. It never
    touches `/api/`. Checked in Chrome on 127.0.0.1 (a secure context):
    41 files kept, server killed, reload, and the app opened offline.
  - `app.js` now starts its first session check on `DOMContentLoaded`, so
    every feature script's listeners are in place when it answers (a
    blocked request failed before `offline.js` had loaded).
- Dec 9, 2026: the truck moved to the home server.
  A Terraform setup in `terraform/` makes a fresh Ubuntu 24.04 VM in
  VirtualBox on the home server, without host sudo: 4 vCPU, 4 GB
  RAM, 40 GB disk, SSH on `127.0.0.1:2222` and the app for testing on
  `127.0.0.1:8081`. Cloud-init adds `ubuntu` with a generated key and
  NOPASSWD sudo, Docker with Compose, and Tailscale. Provision copies
  the working tree, writes `compose.env` on the VM (mode `0600`) and runs
  the compose file with `restart: always`. The database is fresh, so
  the owner signs in again; the local app was left alone. Tailscale is signed
  in with the key from `~/.config/ram-connect/tailscale-auth-key` (mode
  `0600`), never logged or put in state; the app is on the VM's tailnet
  address at port 8080. `terraform apply -var app_revision=$(date +%s)`
  redeploys; `terraform destroy` deletes the VM and its data. The README
  has the steps.
- Dec 9, 2026: HTTPS on a home server.
  Tailscale Serve fronts the VM at
  `https://ram-connect.example.ts.net/` (tailnet only, no Funnel),
  proxying `http://127.0.0.1:8080`; the app itself still speaks plain
  HTTP inside the VM. Tailscale issues and renews the certificate
  automatically, so nothing rotates by hand. `scripts/tailscale-up.sh`
  turns Serve on after sign-in and prints the HTTPS URL. The development machine app was
  stopped; the home server is the live one. The service worker can register on
  this secure origin; the home server's `127.0.0.1:8081` test URL is still plain
  HTTP.
- Dec 9, 2026: public-repo cleanup and newcomer docs.
  Removed personal names, hostnames, IPs, local paths, vehicle/region
  details and real probe values from the tree; tests use fake values and the
  plate drawing is generic. Added a full README with install and hosting
  instructions, and `docs/DEVELOPING.md` for architecture, conventions,
  testing and adding a feature. The Git history was replaced with a single
  neutral initial commit, so the old author and pre-cleanup blobs are not in
  the repository that will be published.
- Dec 9, 2026: Touch ID / Face ID approval (queue item 7, first half).
  - A device enrols a passkey in Settings → Security → Touch ID / Face ID
    (`internal/auth`, `server/passkey_api.go`, `web/passkey.js`/`.css`,
    migration 012). "Ask before every command" is device-only (`askPasskey`
    in localStorage): a command then asks for the platform authenticator, the
    server checks the assertion, and the action goes out with the sealed saved
    PIN. The PIN is never typed or sent for an approval; if it's missing or
    refused, the app opens the PIN screen and asks for a fresh approval.
  - `RAM_CONNECT_PUBLIC_URL` enables passkeys. It must be an HTTPS origin with
    a hostname (no IP, no `127.0.0.1`); the RP ID is the host and the origin
    is `scheme://host`. Empty turns them off and every endpoint answers
    `passkey_unavailable`. README, DEVELOPING, `terraform/README.md` and the
    compose file now document it; the compose app service forwards
    `${RAM_CONNECT_PUBLIC_URL:-}`.
  - Security: credentials are bound to the SHA-256 hash of the
    `ram_connect_device` cookie and every read and write is scoped to it;
    signing out deletes that device's passkeys. An approval token is 32 random
    bytes, lasts 60 s, is single-use and is bound to device + action; ceremony
    sessions last 5 minutes and are single-use. The sign count is saved, a
    clone warning rejects the approval, user verification is required and only
    platform authenticators are offered. No token, assertion, credential or
    PIN is logged; failures are non-401.
  - The switch is a device-side prompt, not a server-enforced policy: the
    device cookie is still the API credential, exactly as with "Ask for the
    PIN". A stolen cookie is not stopped by the biometric. Start/stop still
    need the one-second hold, unlock still needs its second tap, and warm-up
    keeps using the saved PIN.
  - Tests: `internal/auth` runs the service against a fake ceremony, plus one
    spec building the real library's relying party and registration options;
    store specs cover Memory and Postgres, and server specs cover the handlers
    and the command token. The real library's finish paths (signature, user
    presence and user verification) are not unit-tested, so enrol with a
    browser virtual authenticator or a real iPhone before trusting a release.
    There is no passkey-specific web spec yet.

- Dec 10, 2026: the engine no longer shows running after it stopped.
  The truck reported its engine ON and sent no report when the remote
  start ran out, so home kept saying "Getting comfy" and offered "Hold to
  stop" with the truck off. The overview now carries `engineState`
  (`internal/truck/engine_state.go`), like `doorState`: the newer of the
  report (`engineReportedAt`, the remote status's own time) and the last
  start or stop Ram confirmed, and a "running" older than 15 minutes (a
  remote start's length) is taken as stopped (`source: "timed_out"`). The
  PWA goes by it, times out a running engine itself while it stays open,
  and keeps it in the offline copy. Known limit: on a drive longer than
  15 minutes with no new report, home says stopped. The scheduled warm-up
  still reads the raw report, which only makes it skip more often.
- Dec 10, 2026: the battery got its own card and screen.
  The battery watch moved out of "Under the hood" (and its Battery row
  with it) into a home card: charge, volts, trend, the month's sparkline
  and the low or weakening note, shown straight from the truck's health
  until the saved readings arrive. Tapping it opens the Battery screen: a
  charge graph over a week, month, 3 or 6 months (the low zone shaded,
  low readings in coral, tap or drag for a reading), a voltage graph with
  the healthy resting band, and insight tiles (lowest, highest, average,
  days under 65%, drain while parked, top-ups, days until low).
  `/api/truck/battery` takes `?days=` and `?zone=`; see AGENTS.md for
  how each insight is worked out. Still nothing asks Ram for more.

- Dec 11, 2026: trips are pulled slowly by the server.
  All trips walked Ram's trip numbers itself (two at a time, quick
  retries, pages 2.5 s apart), and Ram answered HTTP 502 for most of
  them: only 4 trips were ever saved, and nothing older than 229. Now
  the server's trip sync (`internal/truck/trip_sync.go`) asks one trip
  at a time, 5 s apart, slowing down after refusals, a round every 15
  minutes or when All trips opens, at most 60 calls a round. The screen
  reads only saved trips (`/api/truck/trips/saved?before=`), sorts them
  by start time (the odd 4490001229 no longer sits on top), and says how
  the sync is getting on. The old `GET /api/truck/trips?from=` is gone.
  Next: read the sync's log after a few rounds (`trip=N rounds=K`) to
  see whether the 502s are a rate limit (they clear when asked slowly) or
  numbers with no trip (they're refused every round).

- Dec 11, 2026: the first sync round on the VM showed three faults, now
  fixed. It never asked for the holes between saved trips (231, 230), since
  the older walk started below the oldest saved trip; it now starts at the
  top of the saved run. It asked 233 twice in one round. And when told to
  stop, it could still ask Ram once, depending on which ready channel Go
  picked (a flaky spec). Still to learn from the log: whether 233 and 228
  keep answering 502 when asked slowly.
- Dec 11, 2026: renamed ram-remote to ram-connect everywhere (module,
  binary, env vars, cookie, config folder, compose project, sealing
  purposes, app name), with a bridge so nothing is lost: old env names
  still read, the old cookie is swapped for the new one on its first
  request, values sealed under the old purposes are resealed when the
  database opens, and `deploy/move-from-ram-remote.sh` moves the config
  folder and stops the old containers. The database volume and the
  `ram_remote` Postgres role keep their names. See AGENTS.md, "The
  rename from ram-remote". Once every device has opened the app once,
  the cookie bridge and the reseal could go (not before Jan 2027).

- Dec 11, 2026: after the rename landed, the VM's systemd timer is
  `ram-connect-autodeploy` (it was `ram-remote-autodeploy`), and the
  config folders on the Mac and the NUC moved to `~/.config/ram-connect`.
  The VM's `~/auto-deploy.sh` runs `deploy/move-from-ram-remote.sh` and
  reads `~/.config/ram-connect/compose.env`; the old script is
  `~/auto-deploy.sh.bak`.

- Dec 11, 2026: fuel receipts are read from a photo. "Scan a receipt" on
  the Fuel screen, or "Scan the receipt" on the home card's "What did it
  cost?", takes or picks a photo of a receipt or a pump's screen. The
  phone shrinks it to 1600 px as a JPEG (which leaves its EXIF and
  location behind) and posts it; the server queues it in `receipt_scans`
  (migration 013, the photo sealed as "ram-connect receipt photo v1"),
  and a background reader (`internal/receipt`) sends it to
  `google/gemma-4-e2b` in LM Studio on the NUC through its OpenAI API,
  with a strict JSON schema: total, volume and unit, price per unit and
  whether it's in cents, date and time. Never the station. The numbers
  are kept, the photo dropped. The app checks back every 3 s while one
  is waiting, then offers the numbers: the home card's amount is filled
  in for the fill-up it was scanned for, and "Use it" fills in that
  fill-up's price or the Add a fill-up form. Nothing is saved until the
  owner taps Save; then the scan is deleted. Gallons, cents and a pump's
  145.9 are turned into litres and whole money; a scan is matched with
  an unpriced spotted fill-up from 2 hours before to 36 hours after the
  receipt's time; a warning shows when litres × price misses the total.
  First on the phone (Tesseract) was tried and dropped for this, the
  owner's call. Off unless `RAM_CONNECT_RECEIPT_READER_URL` is set; see
  `terraform/README.md` for the VM (`http://10.0.2.2:1234/v1`).
- Dec 11, 2026: Lock and Stop engine never ask for the PIN or a passkey,
  whatever Settings says (the owner's call): they only make the truck
  safer. They go out with the saved PIN like any command without a
  prompt; with no saved PIN the app still asks to set one first. Stop
  keeps its one-second hold. The passkey switch is now "Ask before
  commands".
- Dec 15, 2026: nothing asks Ram in the background any more. The parked
  truck's battery fell from 100% (charged overnight) to 65% in five
  hours, and the trip sync was reading Ram every 15 minutes, up to 60
  calls a round. Trips now sync only when home or All trips is opened,
  and the app's 5-minute refresh skips a hidden page. The warm-up still
  doesn't run at all while `RAM_CONNECT_WARMUP_SENDS` is off (it could
  never start the truck anyway, with no outside temperature), so it no
  longer reads the truck at its planned minute. Not yet proven that the
  reads were what kept the truck awake: watch the battery over the
  next parked days.
- Dec 15, 2026: Alexa. The owner's own skill (development mode) locks the
  truck, stops the engine, and starts it with a spoken voice PIN; no
  unlock, by the owner's choice. `POST /alexa` is opened to the internet
  through Tailscale Funnel (port 8443, that path only) and checks
  Amazon's signature, the skill ID and the timestamp before anything
  else. Setup is in `deploy/alexa/README.md`; it needs the owner's
  Amazon developer account, so it isn't switched on yet.

## Next steps

0. **Switch Alexa on.** Follow `deploy/alexa/README.md`: create the skill
   in the owner's Amazon developer account, run
   `terraform/scripts/alexa-funnel.sh`, and set the skill ID and voice
   PIN in the VM's `compose.env`. Then try lock, stop and start from an
   Echo; check each shows in Activity as sent by `alexa`.

Feature queue (the owner, Dec 8): one at a time, each its own agent, starting
after the settings/themes and PIN work lands, in this order:
1. ~~Driving insights~~ Done Dec 8 (see Done).
2. ~~Mileage log with work/personal tags and CSV export~~ Done Dec 8 (see
   Done).
3. ~~Fuel cost: fill-ups detected from fuel jumps, price per fill-up~~
   Done Dec 8 (see Done).
4. ~~Service reminders from the odometer and last service~~ Done Dec 8
   (see Done). the owner: check the intervals against the owner's manual.
5. ~~Offline start: a service worker caching the app and last status~~
   Done Dec 9 (see Done). The service worker half can now switch on at
   the home server's HTTPS origin (see Done); the home server's `127.0.0.1:8081` test URL
   is still plain HTTP.
6. Push notifications (the tailnet HTTPS is in place; still needs a push
   service).
7. ~~Face ID with passkeys~~ Done Dec 9 (see Done). Next: Siri/Shortcuts
   (the tailnet HTTPS is in place).
Migrations are numbered by the parent as each one starts (next free: 014).

00. **Try receipt scanning with real receipts.** First tries (Dec 11):
   `google/gemma-4-12b` on LM Studio's Vulkan runtime (the NUC's Intel
   graphics) gave no answer in five minutes and then froze the NUC, which
   needed a power cycle. On the CPU runtime, `google/gemma-4-e2b` read two
   drawn test receipts right, but failed the first real photo of a pump's
   LCD (88.03 read as 8803.12, and "not a fuel receipt"), even with a
   pump-aware prompt. `google/gemma-4-12b` on the CPU (now the default)
   read it exactly in 45 s; with the old prompt it made up a price the
   pump didn't show, so the prompt now describes pump displays and says
   price is 0 when not shown. Still to do: a printed receipt from the
   phone. LM Studio
   doesn't start at boot; `terraform/README.md` says how to start it on
   the CPU. Worth making it start by itself (a user systemd unit) once
   the feature has proved itself. The server logs `Read a receipt
   scan=N` or `Couldn't read a receipt ... failure=...`, never the
   numbers.

0. **Find Ram's real command words.** Rerun `make up`, send a Locate,
   then run `source .venv/bin/activate && python
   scripts/check_command.py <ID>` with the ID from the server's `Sent the
   truck a command ... command=<ID>` line, and paste what it prints plus
   the server's `The truck's command is still going` lines for that ID.
   If Ram's words for done or failed differ from py-uconnect's, add them
   to `commandStateFrom`. First result (Dec 8): a Lock still read
   `pending` in `status/` after 1½ minutes, nothing in `last-status/` or
   notifications (see `docs/uconnect-api.md`). Next: run the script again
   for that same command a few minutes later, and look at
   `first_in_answer` for where lock results land.
0b. **The Dec 8 features are built** (see Done). What's left for them:
   - the owner ran the probe once (recalls, alarm and tracking now match).
     Next: run it again, since it now prints the health report's items in
     full, to find whether fault codes are in `vhr/`; and once with the
     trailer hooked up, for Ram's trailer tire codes.
   - the owner decides where warm-up gets the outside temperature: an "any
     temperature" option (no outside service), or a weather service
     (which would send the truck's place to a third party, so it needs
     his consent). Until then every warm-up skips with
     `no_outside_temperature`, and `RAM_CONNECT_WARMUP_SENDS` stays off
     until he says go.
   - The activity screen names only lock, unlock and vent results
     (`S12_RO_DOOR_LOCK_*`, `S12_RO_DOOR_UNLOCK_*`, `S12_RO_ACV_*`). Once
     it shows Ram's codes for start, stop, honk and locate, add them to
     `actionsByKind` in `internal/truck/activity.go`.
   - A server-side "one command at a time" guard wasn't built (the PWA
     still allows only one); worth adding so a scheduled start can't
     overlap a tap.
   - Siri/Shortcuts is next; HTTPS and passkeys are in place.
1. the owner tries the home screen on the real truck: `make run`, sign in, and
   check that the status matches the truck (doors, fuel, tires, location).
   Reading status sends nothing to the truck.
2. **Find out why the truck stopped answering commands.** A vent was
   refused with `ERR_ACV_SOC` (`S12_RO_ACV_FAILED_SOC`; "SOC" usually
   means a battery's state of charge, but Stellantis doesn't publish these
   codes). A lock and an unlock finished in seconds, so our commands work.
   Later commands were taken by Ram and never finished. A low battery is
   one guess; a modem asleep after sitting parked, weak signal, or Ram's
   servers (502s on trip reads at the same time) fit too. The only battery
   reading was taken while the engine was charging, so it says little; but
   the battery sensor's charge in that report was low (a healthy charged
   battery reads 80–100%), and it can only have dropped since parking. That
   fits the `_SOC` refusal, not necessarily the later silence. To
   settle it: `scripts/dump_raw_status.py` for the latest
   `batteryVoltage` and its time (12.4–12.7 V engine off is healthy,
   under ~12.2 V low), and try Lock in the official Ram app. Go easy on
   commands meanwhile; each one wakes the modem. Then one Honk & flash or
   Lock to check. Then fix
   `ventShowLength` in `web/app.js` (a 10-minute guess). The app now
   reads a refusal's reason code, so an `_SOC` refusal shows "The truck
   turned that down over its battery charge, it seems" instead of
   waiting. The "Truck health" section this suggested is now built (see
   Done): it shows battery charge and voltage (`ibs3_soc`, `ibs3_vbatt`),
   oil level and pressure, engine oil, coolant and transmission
   temperatures, fuel amount, tire status words, warning flags (ABS,
   brake fluid, power steering, transmission) and service due, each "as
   of" the truck's last report. Now that readings are kept for 180 days,
   the battery trend may help settle whether charge explains the silence.
3. **the owner restarts `make run`** (the web files are built into the
   binary, so changes only show after a restart) and tries All trips
   again. If trips are still held back, the log line `Ram held back some
   trips ... error=...` says what Ram answered; paste it here. For
   sign-ins and trips to survive restarts, run `make db` in another
   terminal first.
   - Optional: the trip list call (`tripreport/trips/`) would give a page
     of trips in one request. The weekly summary's error says it wants
     `offset` and `size`; the list's error doesn't say. Walking trip
     numbers works meanwhile.
   - Self-hosted tiles (a Protomaps extract of the area) would stop OSM's
     tile servers seeing which areas the server asks about, at the cost of
     hosting a large file.
4. the owner runs `scripts/check_long_session.py login RAM_US`, then `refresh`
   after 15 minutes, a couple of hours, and a day. Record whether the token
   keeps working and what `sessionInfo` reports. Then run `forget`. Change
   `requestedSessionLength` if it says so.
5. the owner checks that Auto-On Comfort (heated seat and wheel) is set to
   "Remote Start" in the truck's Uconnect settings.
6. `internal/config` has the listen address, database and map settings.
   Still to add: region, allowed tailnet users, tsnet hostname and state
   dir.
7. tsnet with WhoIs checks and HTTPS, then `Secure` on the device cookie in
   every case. Add a cooldown on sign-in attempts so a run of wrong passwords
   can't lock the Ram account. (Passkeys are built and turn the cookie
   `Secure` when enabled; see Done.)
8. The command log now keeps commands for 90 days (see Done), which also
   covers the audit-log idea. Still to do: push notifications and photo
   upload if Ram's picture fails.
9. `deploy/`: the Dockerfile and a compose file for local testing exist
   (`make up`). Still to do: build the image once with Docker running,
   then Kubernetes manifests, a Flux kustomization and a sample Tailscale
   ACL. In the cluster the sealing key should come from OpenBao, not a
   file.
