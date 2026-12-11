# What the Uconnect API gives us for this truck

Recorded from `scripts/check_uconnect_login.py` (py-uconnect 1.0.5).
The VIN and location are left out on purpose.

## Account and endpoints

- **Brand config: `RAM_US`.** It works for this truck, so the other
  regional config isn't needed.
  - Gigya login site: `https://login-us.ramtrucks.com`
  - Token exchange: `https://authz.sdpr-02.fcagcv.com/v2/cognito/identity/token`
  - Vehicle API: `https://channels.sdpr-02.fcagcv.com`
  - PIN (MFA) API: `https://mfa.fcl-02.fcagcv.com`
  - AWS region: `us-east-1`
  - Locale: `en_us`
  - The public web-portal API keys live in py-uconnect's `brands.py`. They
    are the official web app's keys, not secrets of ours.
- Vehicle `region` is `NAFTA` and `sdp` is `IGNITE`. The SDP goes into the
  PIN path: `POST {mfa}/v1/accounts/{uid}/ignite/pin/authenticate/` with
  `{"pin": base64(pin)}`. The answer is `{"token", "expiry"}`, where `expiry`
  is a lifetime in milliseconds. Commands send that token as `pinAuth`.
- `image_url` is `null` in the vehicle list, but there's a separate picture
  call: `POST v4 .../vehicles/{vin}/image/` with
  `{"imageURLs": [{"id": VIN, "width": W, "height": H, "resp": "png"}]}`
  answers `{"items": [{"preciseImageURL": "https://..."}]}`, a render of the
  truck as built. Not yet tried on the truck; the official app shows one,
  so it's expected to work.

## Sessions are tied to a device

Gigya's `accounts.webSdkBootstrap` gives each new caller a device ID cookie
(`gmid`). `accounts.login` sets more cookies (`glt_<apiKey>` holds the login
token). Ask for `accounts.getJWT` with the same cookies the login used, as
py-uconnect and browsers do. Calling it from a fresh bootstrap (new `gmid`,
no login cookies) right after a successful login got refused in testing.
That's the likely cause, not yet confirmed.

## Commands the truck supports

| Command         | What it does                          | Endpoint            | In the app?          |
| --------------- | ------------------------------------- | ------------------- | -------------------- |
| `RDL`           | Lock doors                            | v1 `remote/`        | Yes                  |
| `RDU`           | Unlock doors                          | v1 `remote/`        | Yes (second tap; passkey later) |
| `REON`          | Remote engine start                   | v1 `remote/`        | Yes (1 s hold; passkey later) |
| `REOFF`         | Remote engine stop                    | v1 `remote/`        | Yes (1 s hold)       |
| `HBLF`          | Horn **and** lights together          | v1 `remote/`        | "Honk & flash" tile  |
| `ACV`           | Cabin ventilation                     | v2 `remote/`        | "Vent" button        |
| `VF`            | Ask the truck for a fresh location    | v1 `location/`      | "Locate" tile        |
| `ROCLRPERSDATA` | Wipes personal data from the head unit | v2 `remote/`        | **Never**            |

The commands are POSTed to `/{version}/accounts/{uid}/vehicles/{vin}/{url}`
as `{"command": NAME, "pinAuth": TOKEN}`. The answer carries a correlation
ID to poll for the result. An answer without one, or with
`responseStatus`/`requestStatus` failed, means Ram didn't take the command.

How a command is going: `GET v1 .../remote/{correlationId}/last-status/`
(`status`, used for remote commands) and `.../remote/{correlationId}/status/`
(`responseStatus`, used for Locate), and `GET v1 .../notifications/`, whose
`notifications.items[]` carry `correlationId` and
`notification.data.status`. Not every vehicle reports in all three. Done is
`success`, `succeeded`, `completed` or `complete`. Failed is `failure`,
`failed`, `error`, `rejected` or `timeout`. Anything else means it's still
going. These are py-uconnect 1.0.5's words exactly. The server asks all
three at once and settles on the first that says done or failed, within
12 s for the whole check: while Ram was answering trip reads with 502s,
these could hang for the full 30 s request timeout each.

The real status words for this truck aren't known yet. In testing, a
Locate, a Lock and an Unlock all went through ("Sent the truck a command")
but no check ever came back with a word we know, so the app waited out its
patience. The server now logs Ram's word each time it changes (`The
truck's command is still going ... ram_status=... source=...`), and
`scripts/check_command.py COMMAND_ID` prints the raw answers of all three.

What a finished command looks like: notifications come newest first and
are matched to the command by `correlationId` (the same value as
`roRequestId`). Success has `data.status: "SUCCESS"`, `data.response:
"SUCCESS"` and a `notificationId` like `S12_RO_DOOR_LOCK_SUCCESS`. A
refusal has no `status` at all, only `data.response` with a reason code
(`ERR_ACV_SOC`, `notificationId` `S12_RO_ACV_FAILED_SOC`: vent refused,
probably over the battery's state of charge; Stellantis doesn't publish
these codes). The server reads `response` when `status` is missing and
treats any `ERR_` reason as failed. For this truck `status/` holds a lock
at `pending` (never final), `last-status/` answers empty, and `status/`
answers 404 for a Locate. In testing, a lock and an unlock finished in
seconds; later commands were taken by Ram and never finished. Why isn't
known: a low battery, a sleeping modem, weak signal and Ram's servers
(502s on trip reads at the time) all fit.

The truck sends Ram no status report after a command, so the last report
can be hours old. Only Locate can be confirmed from the truck's own status
(a newer location); lock and unlock results come only from notifications.
In the status, `ibs3_soc` and `ibs3_vbatt` are the battery sensor's charge
(%) and voltage.

Truck health in the status, read into the overview's optional `health`:
battery `ibs3_soc`/`ibs3_vbatt` (falling back to `batteryInfo`), oil
`oilLevel.oilLevel` (%) and `oilPressure`, temperatures
`engineoiltemperature`, `enginewatertemp`, `transmissiontemperature`,
fuel litres `fuel.fuelAmount`, each tire's `tyrePressure[].status`,
warning flags `absfailsts`, `brakefluidlevelsts`, `eps_stat`,
`transmissionfailsts` (0 = fine), and `daysToService`/`distanceToService`
(empty for this truck; the service reminders show them on the oil item
when present). There's no oil life field: `oilLevel` is the level. The
fuel's time (`Fuel.ReportedAt`, used to save fuel readings once per
report) is `vehicleInfo`'s `timestamp`, the
same report time as the rest of the status. Ram gives no units for the temperatures or oil
pressure; they read as °C and kPa.

First real answers (a Lock, `RDL`, checked about a minute after it was
sent): `last-status/` answered empty; `status/` said `"command": "RDL"`,
`"responseStatus": "pending"`; the notifications had none with this
command's correlation ID. The server's first check, seconds after
sending, already read `pending` from `status/`. A Locate's first check
had no word from any of the three. So Ram may never move off `pending`,
or take far longer than 90 s. That's why the app also watches the truck's
own report. Still to find out: whether `status/` ever reaches a final
word later, and whether lock results show up in notifications under
another ID or field (the script now also prints the first three
notifications of any kind, redacted, as `first_in_answer`).

## Trip history

The official app shows past trips with dates and times. py-uconnect knows
these read-only endpoints, but not the list's query parameters:
- `GET v2 .../tripreport/trips/` (list), `.../trips/last/`,
  `.../trips/{tripId}/`
- `GET v2 .../tripreport/summary/{daily|weekly|monthly}/`
- `GET v2 .../tripreport/settings/` (costs, currency)

What the truck answered (a probe, `scripts/dump_trips.py`, first run):
- Trip services in the vehicle list: `MOTA_TRIP` and `TRIPREPORTADA` are
  capable and enabled; `TRIPREPORT` itself is neither.
- `trips/last/` works. Its answer is an event wrapper, `{userVin, EventID:
  "TripReport", Version, Timestamp, Data: {...}}`. `Data` has:
  - `tripId` (a string, "42"), and `travelDate`, `startTime`, `endTime` in
    epoch ms. `localStartTime`/`localEndTime` are text like
    `2026-01-15T14:05:06.298-05:00[America/New_York]`.
  - `distance` in km, `duration` in ms (exactly end minus start),
    `averageSpeed` and `topSpeed` in km/h.
  - `totalFuelConsumption` in litres and `fuelEfficiency` in km per litre.
    `idleTime` in ms. `cost`,
    `dayDrive`/`nightDrive` (percent), `driveStyles[]` (style, duration),
    `numHardBraking`/`numHardAcceleration`/`numHardCornering`,
    `isBusinessTrip`, `isFavouriteTrip`. In testing, `idleTime` was in ms,
    `dayDrive` and `nightDrive` added to 100, each `driveStyles` entry was
    `{style: "Normal", duration}` with the duration in ms matching the
    drive's, and the hard counts were 0. The app keeps these as
    `Trip.Driving` since the trip work, and `isBusinessTrip` as
    `Trip.BusinessByRam` (a pointer: missing isn't false). `cost` (always
    0) isn't kept.
  - `-1` means "not known" (`evModePercentage`, `energyEfficiency`).
  - Places: `startLocation`/`endLocation` each have `address` (`country`,
    `countryCode`, `freeformAddress`, `municipality`, `postalCode`,
    `streetName`, `streetNumber`), `latitude`, `longitude`, `locationName`,
    `timestamp`, `timezone`. `fullLocation[]` is the whole route as
    latitude/longitude/timestamp points (a few hundred for a long drive),
    and `encodedMapData` is the route as an encoded polyline. Since then
    (a deliberate call) the app uses them: `uconnect.Trip` gets `Start` and
    `End` (`TripPlace`: coordinates, `locationName`, and the address
    shortened to "{streetNumber} {streetName}, {municipality}", falling
    back to `freeformAddress`) and `Route` from `fullLocation[]`, thinned
    evenly to at most 400 points with the first and last kept. A place or
    route that doesn't parse reads as missing; the trip still shows.
- `trips/` with no query: HTTP 400. `summary/weekly/` with no query: HTTP
  400. `settings/`: HTTP 502.

Second run (Dec 8):
- `trips/{id}/` works. It answers `{"detailType": "fulltripdata",
  "trips": [ {...} ]}`, with the same fields as the last trip's `Data`
   (in a different key order). Trip IDs count up one per drive. The app
  lists trips by walking these numbers back.
- `trips/` still answers HTTP 400, body `{"name": ..., "message":
  "Request parameter is missing or invalid"}`, with each of: `since`+`till`;
  `since`+`till`+`offset`+`size`; `since`+`till`+`offset`+`limit`;
  `startDate`+`endDate`; `from`+`to` (all epoch ms, 30 days).
- `summary/weekly/` with `since`+`till`: HTTP 400, `instance.queryStringParams
  requires property "offset"` and `... "size"`. So the summary checks its
  query against a schema and wants `offset` and `size` at least.
- `ecocoaching/get-trips/` (POST, py-uconnect's default 7-day body): HTTP
  400, "Missing/Invalid Parameter in Request".

Reading trips in the app: asking for ten trips by number at once
made the All trips screen fail with "Can't reach Ram" again and again,
while the trips that did come back were saved. So bursts get turned away
somewhere (the status isn't known yet). The server now reads two at a
time, asks again once for any it didn't get, and logs `Ram held back some
trips ... error=...` with Ram's answer when some are still missing. That
log line will say which status Ram sends.

It did (under `make up`): `reading a trip: HTTP 502`, now and then,
for single trips. On Dec 11 it was worse: two at a time with a quick
retry left 7 of 10 trips on a page with HTTP 502, and the same numbers
(233, 231, 230) kept failing across sessions. That's either a rate limit
behind a gateway that answers 502, or Ram's way of saying a number has
no trip. So trips now come only from a slow server-side sync (one call
every 5 s or slower; see AGENTS.md), and its log says per trip number
how many rounds Ram refused it, which tells the two apart. Ram also
answered a last trip numbered 4490001229 on Dec 10, far past the 234
before it, so the numbers aren't strictly one per drive.

How `internal/uconnect` calls the API (port of py-uconnect 1.0.5):
- Every request carries the web-portal headers (`x-api-key`,
  `x-clientapp-name: CWP`, `x-originator-type: web`, a `clientrequestid`,
  `locale`) and an AWS SigV4 signature for service `execute-api` in
  `us-east-1`. Only `host` and the `x-amz-*` headers are signed, like
  py-uconnect. `sigv4_internal_test.go` pins the signatures to the ones
  py-uconnect's own signer makes.
- The vehicle list is `GET /v4/accounts/{uid}/vehicles/?stage=ALL&sdp=ALL&brand=ALL`.
- The PIN check is signed the same way, with the PIN service's own API key.
  The platform goes in lowercase (`ignite`). It's done before every command,
  and any 4xx is taken as "wrong PIN". Since then it's also done on its
  own when the PIN is set or changed (`CheckPIN`), throwing the token away:
  it reaches only the PIN service, never the truck. An empty PIN is never
  sent; it would only count as a wrong one.

**Not in the supported list:**
- `ROLIGHTS` (lights only), so horn and lights can't be separated.
- `ROHVACON`/`ROHVACOFF` (climate with a target temperature) and
  `ROPRECOND`.
- Trunk and liftgate commands.

The supported list is py-uconnect's known commands matched against the
truck's `enabled_services`. A command the official app knows but py-uconnect
doesn't would be missing from it. We don't send unlisted commands to find
out.

**No remote climate control on this truck (settled in testing).** A dealer
guide for a Ram 1500 says the Ram app controls heated seats, the
steering wheel and defrost during remote start. The official Ram app
only offers ventilation on, start engine, cancel engine, lock, unlock and
honk. That's exactly the API's supported list, so nothing is hidden from
py-uconnect. Remote start runs the truck's own automatic climate. Heated
seats and wheel follow the truck's Auto-On Comfort setting.

What `scripts/dump_raw_status.py` (read-only) showed in testing:
- `remote/status/` only has `doors`, `engine`, `evRunning` and `timestamp`.
  No climate state.
- `remote/custom/configurations/` (climate target temperature) gives
  **HTTP 403**.
- `status/` has engine oil, coolant and transmission temperatures and
  `hvacPwrUsageDisp: "null"`. Nothing for cabin climate.
- `preferences/` only has emergency contacts and the licence plate.
  Equipment gives HTTP 400.
- Climate-looking services that are **off** (`serviceEnabled` and
  `vehicleCapable` both false): `ROC`, `ROPRECOND`, `ROPRECOND_OFF`,
  `FRONTSEAT`.
- Enabled services no one has mapped: `ROC2`, `VRC`, `RVS`, `CPA`, `RDA_HU`,
  `RDA_TBM`, `T_SPAAK`. `RO` means "remote operation" (as in
  `ROCLRPERSDATA` and `ROCRANKINHIBITON`), so `ROC2` looked like it could be
  climate. The official app shows no climate controls, so it's probably
  something else.

`ACV` is a real, used command: it's the official app's "ventilation on"
button. How long it runs and whether there's an "off" are unknown until we
send it for the first time, with the owner's go-ahead.

**Also never exposed:** `ROCRANKINHIBITON` and `ROCRANKINHIBITOFF` are
enabled. They stop the engine from cranking (anti-theft). Getting one wrong
could leave the truck unable to start, so they stay out of the app unless
the owner decides otherwise.

## Status we get

- **Locks:** each of the four doors, locked or not, as of
  `remote/status/`'s `timestamp` (the truck's report time, hours before
  Ram is asked). A lock or unlock doesn't bring a new report, so
  the app also goes by commands Ram confirmed since (see `doorState`).
- **Tires:** pressure per wheel (kPa) and a warning flag per wheel.
- **Fuel:** `fuel_amount` (from `fuelAmountLevel`, likely a percent; the
  app shows it as one, so check it against the truck's gauge),
  `distance_to_empty` (km), `fuel_low`.
- **Engine:** `ignition_on`, as of `remote/status/`'s `timestamp`. The
  truck sends no report when a remote start runs out (Dec 10), so an old
  "ON" isn't trusted past 15 minutes (see `engineState`).
- **Other:** odometer (km), battery voltage, oil level (%).
- **Location:** latitude and longitude with a timestamp.
- **Timestamps:** `timestamp_info` and `timestamp_status`, for "2 min ago".

Null for this truck: windows, sunroof, `hvac_on`, `hvac_temperature`,
service intervals. There's no outside temperature anywhere in the status
(checked against the saved raw status and py-uconnect 1.0.5), which is why
the scheduled warm-up can't decide "cold enough" yet.

## Notifications, recalls and alarm

- `GET v1 .../notifications/`: one page is read, without `offset`. Each
  item has `timestamp` (milliseconds), `correlationId` (the same as
  `data.roRequestId`), and `data.notificationId`, `data.status` and
  `data.response`. The item's `id` contains the UID, and the `in-app`
  title and body and `context` hold the account's first name and the
  truck's nickname, so none of those leave the server; the app writes its
  own wording from the kind and outcome.
- py-uconnect 1.0.5 knows these read calls but parses none of them:
  `recall/` (it names only `recallDetails` and `fcaCampaignId`),
  `theft/status/` (`suppressionStatus`, `suppressionDuration`: whether
  alarm alerts are paused), `svla/status/` (stolen-vehicle tracking, no
  shape given) and `vhr/` (the vehicle health report, likely where fault
  codes live, no shape given). Its recall dismiss call is never used.
  `scripts/probe_extras.py` reads all four; until it has run, the app
  reads recall titles and dates from likely field names.
- Real answers (a probe):
  - `recall/`: `{lastSystemUpdateTime, recallDetails: [...]}`. Each recall
    has `fcaCampaignId` (Stellantis's code, like "ABC"),
    `agencyCampaignId` (a regulator's number, "2026-000"),
    `campaignStartTime`/`campaignEndTime` (ms), `campaignStatus`
    ("COMPLETE" when the truck has had the fix), `campaignType` ("Safety
    Recall"), `campaignDesc` (the title), `conditionAndRisk` and
    `repairDescription` (long text), `ownerLetterUrl`/`ownerLetterUrlFr`,
    and `dismissStatus` (dismissed in Ram's app, which doesn't fix it).
    Recalls can be COMPLETE.
  - `theft/status/`: `{suppressionStatus: "NOTSUPPRESSED",
    suppressionDuration: "", suppressionTimestamp: 0}`.
  - `svla/status/`: `{svlaStatus: false, activationTimestamp: 0}`.
  - `vhr/`: `{reportCard: {vin, items, eventId, timestamp,
    latestVehicleUpdateTs, isTPMSVehicle, wheelCount}}`. `items` is a tree
    of `{itemKey, value}` or `{itemKey, items}` with string values:
    `wheelsAndSteering` (tire pressures in psi, like `tirePressureLF`),
    `odometer`, `vehicleStatus` (about 48 items: `ABSIndLampStatus`
    "0.0", `milLampStat` "null" (the check engine light), `brakeFluid`
    "0.0", …) and three more groups. `eventId` looked like
    `TBM2_N_DTC_<code>_<timestamp>`. The probe cut lists at three items, so
    the full key list (and whether fault codes are in it) needs a second
    run.
- The vehicle list's `svla` was `{"status": "INACTIVE", "timestamp": 0}`.
  Ram listed only the four tires (FL/FR/RL/RR, `wheelCount` 4), so any
  other `tyrePressure` code is treated as a trailer tire, a guess until a
  trailer is hooked up.
