'use strict';

// How often the home screen checks on the truck while open. A 401 on the
// way sends the user to the login page.
const refreshInterval = 5 * 60 * 1000;
// How soon to try again when the first check couldn't get an answer.
const firstCheckRetry = 15 * 1000;
// How often to ask how a command is going, and when to stop asking. The
// patience runs from the tap and is a hard limit, however slow Ram is.
const commandPollInterval = 3 * 1000;
const commandPatience = 90 * 1000;
// One check on a command is dropped after this long and counts as no
// answer. The server gives Ram about 12 seconds of it.
const commandPollTimeout = 15 * 1000;
// While following a Locate, how often to look for a newer location.
const truckLookInterval = 9 * 1000;
// When the button admits the truck is taking its time.
const commandSlowAfter = 20 * 1000;
// The phone's clock and the truck's don't quite agree, so a truck report
// this much older than the tap still counts as new. Any more, and a report
// from before the tap could pass for the truck doing the command.
const clockSlack = 15 * 1000;
// How long the start button has to be held.
const holdDuration = 1000;
// Remote start runs 15 minutes unless the truck is set to less.
const remoteStartLength = 15 * 60 * 1000;
// Nobody knows yet how long ventilation runs (docs/uconnect-api.md), so the
// card says "Airing out" for this long.
const ventShowLength = 10 * 60 * 1000;
// A command's result is shown until the truck reports something newer, or
// this long, whichever comes first.
const expectationLifetime = 10 * 60 * 1000;
// Unlock asks for a second tap within this long.
const confirmWindow = 3 * 1000;
// Tires show in psi (the owner's call, Dec 8); Ram reports kPa.
const kilopascalsPerPSI = 6.894757;

const screens = ['loading', 'login', 'home', 'trips', 'trip-detail', 'activity', 'settings', 'themes', 'passkeys', 'pin-screen', 'fuel', 'service'];
let currentScreen = 'loading';

let truck = null;
let loadingTruck = false;
// Whether a popup already said the truck couldn't be read; cleared once it
// can be again.
let toldAboutTruckTrouble = false;
// The truck does one command at a time, so the app does too.
let commandRunning = false;
let expectation = null;
let ventingUntil = 0;
let unlockArmedUntil = 0;
// Whether the Ram session has a PIN kept sealed on the server. The passkey
// screen reads it before offering to enrol, since a passkey only approves a
// command; the server still uses the PIN.
let pinSet = false;

// What to tell the user for each error code the server sends.
const messages = {
  session_expired: 'Your Ram session ran out. Sign in again to keep going.',
  sign_in_rejected: "That email or password didn't work. Check them and try again.",
  sign_in_incomplete: "Ram took your password but wouldn't let us in. The server log says why.",
  pin_rejected: "Ram didn't accept that PIN. Use the 4 digits you set in Ram's own app.",
  pin_required: 'Set your Ram PIN first, so the truck knows the command is from you.',
  pin_attempts: "Ram turned down a few PINs in a row, so the app is waiting before trying another. Try again in 15 minutes.",
  passkey_unavailable: "Passkeys need the app's HTTPS tailnet address and a device with a screen lock. Check the server's passkey setup, then open that address.",
  passkey_rejected: "That passkey approval was refused or has expired. Try again with Touch ID or Face ID.",
  passkey_required: 'Approve that command with your passkey first.',
  passkey_not_found: "That passkey isn't on this device any more. The list has been refreshed.",
  passkey_not_set_up: 'No passkey is set up on this device yet. Add this device in Settings → Security, or use your Ram PIN.',
  passkey_pin_required: "Your Ram PIN is missing or wasn't accepted, and the passkey approval has already been used. Set your PIN, then try the command again.",
  pins_differ: "Those two didn't match. Let's start again.",
  missing_email_or_password: 'Fill in your email and password.',
  invalid_pin: 'The PIN is the 4 digits you use in the Ram app.',
  ram_unavailable: "Can't reach Ram right now. Try again in a bit.",
  ram_busy: 'Ram is getting too many requests right now. Give it a minute and try again.',
  ram_trouble: "Ram's servers are having a bad moment. Try again shortly.",
  ram_slow: 'Ram took too long to answer. The truck may be somewhere with weak signal.',
  ram_unreachable: "The server can't reach Ram. Check its internet connection.",
  ram_refused: 'Ram turned that request down. If it keeps happening, sign out and back in.',
  command_refused: "Ram didn't take that. Try again in a minute.",
  no_vehicle: "Ram doesn't list a truck on this account.",
  no_trip: "Ram doesn't have that trip any more.",
  no_location: "The truck hasn't said where it is yet. Tap Locate to ask.",
  no_route: "Ram didn't keep the route for this drive.",
  no_image: "Ram doesn't have a picture of this truck.",
  map_unavailable: "The map couldn't be drawn: the street tiles didn't come through. Try again in a bit.",
  network: "Can't reach ram-remote. Are you on the tailnet?",
  storage_unavailable: "The server's database isn't answering. Try again in a bit.",
  bad_request: "The app asked for something the server didn't understand. Reload the app and try again.",
  bad_zone: "The server didn't recognise this phone's time zone, so it couldn't add up the stats.",
  bad_warmup_plan: "The server couldn't read that warm-up plan. Reload the app and try again.",
  bad_warmup_time: 'Pick a start time for the warm-up.',
  bad_warmup_days: 'Pick at least one day for the warm-up.',
  bad_warmup_zone: "The server didn't recognise this phone's time zone, so it couldn't keep the warm-up.",
  bad_warmup_temperature: 'The warm-up temperature has to be between −40 and 15 °C.',
  bad_plate: 'A licence plate is 2 to 8 letters and numbers, with at most one space.',
  bad_plate_mount: "That spot is off the truck's picture. Try dragging the plate back onto it.",
  bad_tag: "That note is too long for the mileage log. Keep it under 80 characters.",
  bad_range: "The app asked for days the mileage log can't cover. Pick a month or a year.",
  bad_fill_up: "That fill-up doesn't add up. Check the price, litres and time: no more than a year back, and not in the future.",
  no_fill_up: "That fill-up isn't there any more. Go back and open Fuel again.",
  bad_fuel_settings: 'A tank is 20 to 200 litres. Leave it empty if you’re not sure.',
  bad_service_item: 'Give it a name (up to 40 letters) and how often: 500 to 100,000 km, or 1 to 60 months.',
  bad_service_record: "That service doesn't add up. Check the date (not in the future) and the odometer, and keep the note under 80 letters.",
  no_service_item: "That reminder isn't there any more. Go back and open Service again.",
  no_service_record: 'That service was already taken off.',
};

// The codes that mean Ram itself let us down, so trying again later can
// work; and how to say so in a few words.
const ramTroubleWhy = {
  ram_unavailable: "Ram isn't answering",
  ram_busy: 'Ram is getting too many requests',
  ram_trouble: "Ram's servers are having a bad moment",
  ram_slow: 'Ram took too long to answer',
  ram_unreachable: "The server can't reach Ram",
  ram_refused: 'Ram turned the request down',
};

// A request the app or the phone dropped itself (leaving a screen, going
// to the background) isn't something to tell anyone about.
const quietErrors = new Set(['aborted']);

function messageFor(errorCode) {
  if (messages[errorCode]) return messages[errorCode];
  if (/^(bad_|json_|unknown_)/.test(errorCode)) return messages.bad_request;
  return messages.ram_unavailable;
}

// ramAnswerText is the small print under a popup: the HTTP status Ram
// answered with, when there was one.
function ramAnswerText(ramStatus) {
  return ramStatus ? 'Ram answered ' + ramStatus : '';
}

// What each action says while it's going (and once it's slow), the
// popup's title and words once it worked or didn't, and what to say when
// the truck never answered.
const actionWords = {
  lock: {
    working: 'Locking…', title: 'Locked up', done: 'Every door is locked.', failed: "Couldn't lock the truck",
    unconfirmed: 'Ram passed it on, but the truck hasn’t said whether it locked.',
  },
  unlock: {
    working: 'Unlocking…', title: 'Unlocked', done: 'The doors are open for you.', failed: "Couldn't unlock the truck",
    unconfirmed: 'Ram passed it on, but the truck hasn’t said whether it unlocked.',
  },
  start: {
    working: 'Starting…', title: 'Engine on', done: 'It runs for about 15 minutes.', failed: "Couldn't start the truck",
    unconfirmed: 'Ram passed it on, but the truck hasn’t said whether the engine started.',
  },
  stop: {
    working: 'Stopping…', title: 'Engine off', done: 'The truck is resting.', failed: "Couldn't stop the engine",
    unconfirmed: 'Ram passed it on, but the truck hasn’t said whether the engine stopped.',
  },
  honk: {
    working: 'Honking…', title: 'Honk honk!', done: 'The horn sounded and the lights flashed.', failed: "Couldn't honk",
    unconfirmed: 'Ram passed it on, but the truck hasn’t said whether it honked.',
  },
  vent: {
    working: 'Asking…', title: 'Airing out', done: 'Fresh air is on its way into the cabin.', failed: "Couldn't air it out",
    unconfirmed: 'Ram passed it on, but the truck hasn’t said whether the air came on.',
  },
  locate: {
    working: 'Looking…', slow: 'Still looking…', title: 'Found it', done: 'The map is up to date.',
    failed: "Couldn't find the truck", unconfirmed: 'Ram passed it on, but the truck hasn’t sent where it is yet.',
  },
};

// What a command changes, shown until the truck's own report catches up.
const expectedChanges = {
  lock: { locked: true },
  unlock: { locked: false },
  start: { engineOn: true },
  stop: { engineOn: false },
};

const byId = (id) => document.getElementById(id);

function show(screenName) {
  for (const name of screens) {
    byId(name).hidden = name !== screenName;
  }
  currentScreen = screenName;
}

function setNotice(elementId, text, tone) {
  const notice = byId(elementId);
  notice.textContent = text || '';
  notice.classList.toggle('good', tone === 'good');
  notice.hidden = !text;
}

function showLogin(reason) {
  setNotice('login-notice', messages[reason]);
  show('login');
}

function showHome() {
  byId('greeting').textContent = greetingFor(new Date());
  show('home');
  loadTruck();
}

// showProblem tells the user about trouble that doesn't need a new sign-in.
// The loading screen says it in place and tries again, the login page in
// its notice; everywhere else it's a popup titled with what was being done.
function showProblem(errorCode, { title = 'Something went wrong', ramStatus = 0 } = {}) {
  const quiet = quietErrors.has(errorCode);
  const text = messageFor(errorCode);
  if (currentScreen === 'loading') {
    if (!quiet) byId('loading-text').textContent = text;
    setTimeout(checkSession, firstCheckRetry);
  } else if (quiet) {
    return;
  } else if (currentScreen === 'login') {
    setNotice('login-notice', text);
  } else {
    showToast(text, { tone: 'problem', title, detail: ramAnswerText(ramStatus) });
  }
}

// Popups. They stay long enough to read (longer for more words), wait while
// a finger or pointer is on them, and go when tapped or swiped up.
const toastShortest = 4500;
const toastLongest = 9000;
const toastPerCharacter = 60;
const toastFade = 320;
const toastSwipeToDismiss = 30;
const toastTapWobble = 8;
const toastLeastAfterPause = 1500;
const mostToasts = 3;
const toastIcons = { good: 'i-check', problem: 'i-alert', info: 'i-info' };

function showToast(text, { tone = 'info', title = '', detail = '', action = '' } = {}) {
  makeRoomForToast();
  const toast = toastElement(text, tone, title, detail);
  byId('toasts').append(toast);
  const words = title.length + text.length + detail.length;
  keepToastFor(toast, Math.min(toastLongest, Math.max(toastShortest, words * toastPerCharacter)));
  document.dispatchEvent(new CustomEvent('ram:toast', { detail: { tone, action } }));
  return toast;
}

function makeRoomForToast() {
  const showing = byId('toasts').querySelectorAll('.toast:not(.leaving)');
  for (let index = 0; index <= showing.length - mostToasts; index++) {
    dismissToast(showing[index]);
  }
}

function toastElement(text, tone, title, detail) {
  const toast = element('div', 'toast toast-' + tone);
  toast.setAttribute('role', 'status');
  const lines = element('div', 'toast-text');
  if (title) lines.append(element('p', 'toast-title', title));
  lines.append(element('p', 'toast-message', text));
  if (detail) lines.append(element('p', 'toast-detail', detail));
  toast.append(iconElement(toastIcons[tone] || toastIcons.info, 'toast-icon'), lines);
  return toast;
}

function iconElement(symbolId, className) {
  const svgNamespace = 'http://www.w3.org/2000/svg';
  const icon = document.createElementNS(svgNamespace, 'svg');
  icon.setAttribute('class', 'icon ' + className);
  icon.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS(svgNamespace, 'use');
  use.setAttribute('href', '#' + symbolId);
  icon.append(use);
  return icon;
}

// keepToastFor counts down the toast's time, pausing while it's pressed or
// hovered, and lets a tap or an upward swipe send it away early.
function keepToastFor(toast, wait) {
  let remaining = wait;
  let startedAt = Date.now();
  let timer = setTimeout(() => dismissToast(toast), remaining);
  let paused = false;
  let swipeStart = null;

  const pause = () => {
    if (paused) return;
    paused = true;
    clearTimeout(timer);
    remaining -= Date.now() - startedAt;
  };
  const resume = () => {
    paused = false;
    startedAt = Date.now();
    clearTimeout(timer);
    timer = setTimeout(() => dismissToast(toast), Math.max(remaining, toastLeastAfterPause));
  };

  toast.addEventListener('pointerenter', pause);
  toast.addEventListener('pointerleave', () => {
    if (swipeStart === null) resume();
  });
  toast.addEventListener('pointerdown', (event) => {
    swipeStart = event.clientY;
    toast.setPointerCapture(event.pointerId);
    toast.classList.add('swiping');
  });
  toast.addEventListener('pointermove', (event) => {
    if (swipeStart === null) return;
    const moved = Math.min(0, event.clientY - swipeStart);
    toast.style.transform = moved ? 'translateY(' + moved + 'px)' : '';
  });
  toast.addEventListener('pointerup', (event) => {
    if (swipeStart === null) return;
    const moved = event.clientY - swipeStart;
    swipeStart = null;
    toast.classList.remove('swiping');
    toast.style.transform = '';
    if (moved < -toastSwipeToDismiss || Math.abs(moved) < toastTapWobble) dismissToast(toast);
  });
  // The countdown picks up again on pointerleave, which follows both.
  toast.addEventListener('pointercancel', () => {
    swipeStart = null;
    toast.classList.remove('swiping');
    toast.style.transform = '';
  });
}

function dismissToast(toast) {
  if (toast.classList.contains('leaving')) return;
  toast.classList.add('leaving');
  setTimeout(() => toast.remove(), toastFade);
}

function greetingFor(now) {
  const hour = now.getHours();
  if (hour < 12) return 'Good morning';
  if (hour < 18) return 'Good afternoon';
  return 'Good evening';
}

// api talks to the server. A 401 from any endpoint means Ram needs a new
// sign-in, so it always lands on the login page, with the reason.
async function api(method, path, body, { signal } = {}) {
  // A command body can hold the PIN or a passkey token, so a redirect must
  // never carry it somewhere else.
  const options = { method, headers: {}, signal, redirect: 'error' };
  if (body !== undefined) {
    options.headers['Content-Type'] = 'application/json';
    options.body = JSON.stringify(body);
  }

  let response;
  try {
    response = await fetch(path, options);
  } catch (error) {
    // A fetch called off, or dropped while the app was in the background,
    // isn't the network's fault and isn't worth a popup.
    const dropped = error.name === 'AbortError' || document.hidden;
    return { ok: false, error: dropped ? 'aborted' : 'network' };
  }
  const answer = await readAnswer(response);
  if (answer === null) return { ok: false, error: 'aborted' };
  if (response.ok) {
    return { ok: true, data: answer };
  }

  const error = answer.error || 'ram_unavailable';
  if (response.status === 401) {
    forgetTruck();
    showLogin(error);
  }
  return { ok: false, status: response.status, error, ramStatus: answer.ramStatus || 0 };
}

// readAnswer reads the JSON body. It's null when the request was called
// off while the body was on its way.
async function readAnswer(response) {
  if (response.status === 204) return {};
  try {
    return await response.json();
  } catch (error) {
    return error.name === 'AbortError' ? null : {};
  }
}

async function checkSession() {
  const result = await api('GET', '/api/session');
  if (result.ok) {
    pinSet = result.data.pinSet !== false;
    if (!pinSet) askForPIN('setup');
    else showHome();
  } else if (unreachableHandled(result.error, false)) {
    return;
  } else if (result.status !== 401) {
    showProblem(result.error);
  }
}

// refreshRamPINSet asks the session again, for when a PIN was just set and
// app.js hasn't seen the answer yet.
async function refreshRamPINSet() {
  const result = await api('GET', '/api/session');
  if (result.ok) pinSet = result.data.pinSet !== false;
  return pinSet;
}

function ramPINSet() {
  return pinSet;
}

// unreachableHandled tells offline.js the server couldn't be reached. It
// answers true when it has that in hand: home shown from the copy kept on
// this device, with a banner, trying again by itself.
function unreachableHandled(error, fromUser) {
  if (error !== 'network') return false;
  const unreachable = new CustomEvent('ram:unreachable', { cancelable: true, detail: { fromUser } });
  return !document.dispatchEvent(unreachable);
}

// showHomeFrom shows home from a copy kept on this device (offline.js)
// while the server can't be reached. It asks the server for nothing, and
// doesn't announce the truck, so feature cards wait for the real thing.
function showHomeFrom(savedTruck, savedTrip) {
  truck = savedTruck;
  byId('greeting').textContent = greetingFor(new Date());
  show('home');
  renderTruck();
  if (savedTrip) renderLastTrip(savedTrip);
}

// askForPIN opens the PIN screen (pin.js): 'setup' straight after signing
// in or when Ram turned the PIN down, 'change' from Settings, 'command'
// when Settings asks for one before every command. Command mode gives back
// the typed PIN, or null when it's cancelled.
function askForPIN(mode) {
  if (mode !== 'command') {
    document.dispatchEvent(new CustomEvent('ram:pin-needed', { detail: { mode } }));
    return Promise.resolve(null);
  }
  return new Promise((resolve) => {
    document.dispatchEvent(new CustomEvent('ram:pin-needed', { detail: { mode, answer: resolve } }));
  });
}

// asksForPIN says whether Settings asks for the PIN before every command.
// It's a choice for this device only, like the theme.
function asksForPIN() {
  return localStorage.getItem('askPin') === 'yes';
}

// asksForPasskey says whether Settings asks for a passkey before every
// command. It's device-only too (`askPasskey`).
function asksForPasskey() {
  return localStorage.getItem('askPasskey') === 'yes';
}

// askForPasskey opens the device's own Touch ID / Face ID prompt through
// passkey.js. The answer is { token } when approved, { cancelled: true }
// when the prompt was dismissed, or { error } when it couldn't be used.
function askForPasskey(action) {
  return new Promise((resolve) => {
    document.dispatchEvent(new CustomEvent('ram:passkey-needed', { detail: { action, answer: resolve } }));
  });
}

// passkeyProblem says why WebAuthn can't be used here, or '' when it can.
// A plain-HTTP IP address is refused even when the browser calls it a
// secure context (127.0.0.1 is), since it isn't the tailnet's HTTPS name.
function passkeyProblem() {
  const credentials = navigator.credentials;
  if (!window.PublicKeyCredential || !credentials ||
      typeof credentials.create !== 'function' || typeof credentials.get !== 'function') {
    return 'This browser can’t use passkeys. Open the HTTPS tailnet address on a device with a screen lock.';
  }
  if (!window.isSecureContext) {
    return 'Passkeys need a secure connection. Open the HTTPS tailnet address on a device with a screen lock.';
  }
  const host = location.hostname.replace(/^\[|\]$/g, '');
  const isIPAddress = /^\d{1,3}(\.\d{1,3}){3}$/.test(host) || host.includes(':');
  if (isIPAddress) {
    return 'Passkeys can’t be used from an IP address, even the 127.0.0.1 test URL. Open the HTTPS tailnet address on a device with a screen lock.';
  }
  return '';
}

function passkeysAvailable() {
  // passkey.js sets this when it's ready to answer a prompt; without it
  // the app falls back to the PIN rather than waiting on nothing.
  return passkeyProblem() === '' && typeof window.openPasskeys === 'function';
}

async function signIn(event) {
  event.preventDefault();
  const form = event.target;
  const button = form.querySelector('button');

  // One sign-in at a time: repeated tries can lock the Ram account.
  button.disabled = true;
  button.textContent = 'Signing in…';
  const result = await api('POST', '/api/session', {
    email: form.email.value.trim(),
    password: form.password.value,
  });
  button.disabled = false;
  button.textContent = 'Sign in';

  // A new sign-in has no PIN yet, so the PIN screen comes next.
  if (result.ok) {
    form.password.value = '';
    pinSet = false;
    askForPIN('setup');
  } else if (result.status !== 401) {
    showProblem(result.error);
  }
}

// signOut always leaves for the login page; if the server couldn't forget
// the session, a popup says so, since it may still be signed in.
async function signOut() {
  const result = await api('DELETE', '/api/session');
  forgetTruck();
  showLogin('signed_out');
  if (!result.ok && result.status !== 401 && !quietErrors.has(result.error)) {
    showToast(messageFor(result.error), {
      tone: 'problem',
      title: "Couldn't sign out everywhere",
      detail: ramAnswerText(result.ramStatus),
    });
  }
}

function forgetTruck() {
  truck = null;
  expectation = null;
  ventingUntil = 0;
  pinSet = false;
  // The device's passkeys belonged to the session that just went away, so
  // the next sign-in starts without asking for one. A network hiccup never
  // comes through here.
  localStorage.removeItem('askPasskey');
  localStorage.removeItem('startedAt');
  forgetTruckPhoto();
  forgetStreetMap();
  byId('trip-card').hidden = true;
  byId('health-card').hidden = true;
  lastTrip = null;
  forgetTrips();
  announceTruck(null);
}

// announceTruck tells the feature scripts (extras.js and others) that the
// truck was read, or forgotten on sign-out (null), so they can fill in or
// clear their parts of the home screen without app.js knowing them.
function announceTruck(loadedTruck) {
  document.dispatchEvent(new CustomEvent('ram:truck', { detail: loadedTruck }));
}

// The truck

// loadTruck reads the truck. The home screen also calls it on a timer, so
// trouble pops up once until it clears, unless the user tapped refresh.
async function loadTruck({ fromUser = false } = {}) {
  if (loadingTruck) return;
  loadingTruck = true;
  byId('refresh').classList.add('spinning');

  const result = await api('GET', '/api/truck');

  loadingTruck = false;
  byId('refresh').classList.remove('spinning');
  if (result.ok) {
    truck = result.data;
    toldAboutTruckTrouble = false;
    renderTruck();
    loadTruckPhoto();
    loadLastTrip();
    announceTruck(truck);
  } else if (unreachableHandled(result.error, fromUser)) {
    return;
  } else if (result.status !== 401 && (fromUser || !toldAboutTruckTrouble)) {
    toldAboutTruckTrouble = !quietErrors.has(result.error);
    showProblem(result.error, { title: "Couldn't check on the truck", ramStatus: result.ramStatus });
  }
}

// loadTruckPhoto swaps the drawing for Ram's picture of the truck, once per
// sign-in. If Ram has none, the drawing stays.
function loadTruckPhoto() {
  const photo = byId('truck-photo');
  if (photo.hasAttribute('src')) return;
  photo.src = '/api/truck/image';
}

function showTruckPhoto() {
  byId('truck-photo').hidden = false;
  byId('home-hero').classList.add('has-photo');
}

function forgetTruckPhoto() {
  const photo = byId('truck-photo');
  photo.removeAttribute('src');
  photo.hidden = true;
  byId('home-hero').classList.remove('has-photo');
}

// The last drive. The card only shows when Ram has one; anything else
// (no trip yet, the trip report down) just leaves it hidden.
async function loadLastTrip() {
  const result = await api('GET', '/api/truck/trips/last');
  if (result.ok) {
    renderLastTrip(result.data);
    document.dispatchEvent(new CustomEvent('ram:last-trip', { detail: result.data }));
  } else {
    byId('trip-card').hidden = true;
  }
}

function renderLastTrip(trip) {
  lastTrip = trip;
  const startedAt = new Date(trip.startedAt);
  const endedAt = new Date(trip.endedAt);
  byId('trip-when').textContent =
    dayText(startedAt) + ' · ' + clockText(startedAt) + ' – ' + clockText(endedAt);
  const places = placesText(trip);
  byId('trip-places').textContent = places;
  byId('trip-places').hidden = !places;
  byId('trip-distance').textContent = trip.distance ? distanceText(trip.distance) : '–';
  byId('trip-duration').textContent = durationText(endedAt - startedAt);
  byId('trip-fuel').textContent = trip.fuelUsed ? fuelText(trip.fuelUsed) : '–';
  const speeds = speedsText(trip.averageSpeed, trip.topSpeed);
  byId('trip-speeds').textContent = speeds;
  byId('trip-speeds').hidden = !speeds;
  byId('trip-card').hidden = false;
}

// Where the street map was last drawn, and how many times it has been.
let mapPlace = '';
let mapVersion = 0;

// All trips. The screen fills itself in: it shows the trips saved on the
// server, then walks back through Ram's trips a page (ten trip numbers) at
// a time until it reaches the first one. Pages that had to ask Ram are
// followed by a pause, so Ram isn't rushed; pages Ram held trips back from
// are asked for again, waiting longer each time.
const tripPagePause = 2500;
const tripRetryPauses = [5000, 10000, 20000, 40000];

let tripsByID = new Map();
// Page start → how many trips Ram held back from it, and how many times
// it has been asked for again.
let heldBackByPage = new Map();
let tripRetries = new Map();
// Pages asked for already, and the ones waiting their turn: { from, at }.
let askedTripPages = new Set();
let tripQueue = [];
let tripTimer = 0;
let askingForTrips = false;
// Whether the last page failed, and whether a popup already said Ram is
// letting the list down on this visit.
let tripsTrouble = false;
let toldAboutTripTrouble = false;
let checkedRamForNewTrips = false;
let reachedFirstTrip = false;
// Bumped whenever the screen closes, so answers to an earlier walk are
// dropped.
let tripWalk = 0;
// The tile made for each trip. The list is redrawn as pages arrive; the
// same tiles are put back, so their map thumbnails load once and only new
// tiles animate in.
let tripTilesByID = new Map();
// The trip the Last drive card shows, and where the journey screen goes
// back to (and how far down that screen was).
let lastTrip = null;
let journeyReturn = 'home';
let journeyReturnScroll = 0;

function showTrips() {
  show('trips');
  scrollTo(0, 0);
  forgetTrips();
  loadSavedTrips();
  queueTripPage(0, 0);
}

function backToHome() {
  forgetTrips();
  show('home');
  scrollTo(0, 0);
}

function forgetTrips() {
  tripWalk += 1;
  clearTimeout(tripTimer);
  tripTimer = 0;
  tripQueue = [];
  askingForTrips = false;
  checkedRamForNewTrips = false;
  reachedFirstTrip = false;
  tripsByID = new Map();
  heldBackByPage = new Map();
  tripRetries = new Map();
  askedTripPages = new Set();
  tripTilesByID = new Map();
  tripsTrouble = false;
  toldAboutTripTrouble = false;
  byId('trip-list').replaceChildren();
  renderTripsStatus();
}

async function loadSavedTrips() {
  const walk = tripWalk;
  const result = await api('GET', '/api/truck/trips/saved');
  if (walk !== tripWalk || !result.ok) return;
  keepTrips(result.data.trips);
  renderTrips();
}

function keepTrips(trips) {
  for (const trip of trips) tripsByID.set(trip.id, trip);
}

// queueTripPage lines a page up to be asked for after the delay. Page 0 is
// the one starting at the last trip.
function queueTripPage(from, delay) {
  if (tripQueue.some((job) => job.from === from)) return;
  tripQueue.push({ from, at: Date.now() + delay });
  runTripQueue();
}

// Older pages are asked for once each; asking again is retryTripPage's job.
function queueOlderTripPage(from, delay) {
  if (askedTripPages.has(from)) return;
  queueTripPage(from, delay);
}

function retryTripPage(from) {
  const tries = tripRetries.get(from) || 0;
  if (tries >= tripRetryPauses.length) return false;
  tripRetries.set(from, tries + 1);
  queueTripPage(from, tripRetryPauses[tries]);
  return true;
}

// runTripQueue asks for the page whose turn has come, one at a time, or
// waits for the next one's turn.
function runTripQueue() {
  clearTimeout(tripTimer);
  tripTimer = 0;
  if (askingForTrips || tripQueue.length === 0) return;
  tripQueue.sort((first, second) => first.at - second.at);
  const wait = tripQueue[0].at - Date.now();
  if (wait > 0) {
    tripTimer = setTimeout(runTripQueue, wait);
    return;
  }
  loadTripPage(tripQueue.shift().from);
}

async function loadTripPage(from) {
  const walk = tripWalk;
  askingForTrips = true;
  renderTripsStatus();

  const result = await api('GET', from ? '/api/truck/trips?from=' + from : '/api/truck/trips');

  if (walk !== tripWalk) return;
  askingForTrips = false;
  if (result.ok) {
    takeTripPage(from, result.data);
  } else if (result.status !== 401) {
    tripPageFailed(from, result.error, result.ramStatus);
  }
  renderTrips();
  runTripQueue();
}

function takeTripPage(asked, page) {
  const from = page.from || asked;
  askedTripPages.add(asked);
  askedTripPages.add(from);
  checkedRamForNewTrips = true;
  keepTrips(page.trips);
  tripsTrouble = false;

  if (page.missing) {
    heldBackByPage.set(from, page.missing);
    retryTripPage(from);
  } else {
    heldBackByPage.delete(from);
  }
  if (page.next) {
    queueOlderTripPage(page.next, page.askedRam ? tripPagePause : 0);
  } else {
    reachedFirstTrip = true;
  }
}

// When Ram lets a page down, the page is asked for again later and the
// trips on screen stay. A popup says so once per visit, and again if Ram
// stops answering for good. Other trouble, like the database, gets its own
// popup. A page the phone dropped is simply asked for again.
function tripPageFailed(from, errorCode, ramStatus) {
  if (quietErrors.has(errorCode)) {
    retryTripPage(from);
    return;
  }
  tripsTrouble = true;
  if (!ramTroubleWhy[errorCode]) {
    showProblem(errorCode, { title: "Couldn't get your trips", ramStatus });
    return;
  }
  const detail = ramAnswerText(ramStatus);
  if (!retryTripPage(from)) {
    const missing = tripsByID.size === 0 ? 'no trips came through' : 'some trips may be missing';
    showToast('Ram stopped answering, so ' + missing + '. Open All trips again later.',
      { tone: 'problem', title: "Couldn't get every trip", detail });
  } else if (!toldAboutTripTrouble) {
    toldAboutTripTrouble = true;
    showToast(ramTroubleWhy[errorCode] + '. Trying again in a few seconds.',
      { tone: 'problem', title: "Ram didn't send your trips", detail });
  }
}

function heldBackCount() {
  let count = 0;
  for (const missing of heldBackByPage.values()) count += missing;
  return count;
}

function renderTripsStatus() {
  const nothingYet = tripsByID.size === 0;
  const walking = askingForTrips || tripQueue.length > 0;
  const heldBack = heldBackCount();
  const retrying = tripQueue.some((job) => heldBackByPage.has(job.from));

  const status = byId('trips-status');
  if (nothingYet && walking) {
    status.textContent = 'Getting your trips…';
  } else if (!checkedRamForNewTrips && walking) {
    status.textContent = 'Checking Ram for new trips…';
  } else if (heldBack > 0 && retrying) {
    status.textContent = 'Ram held back ' + tripsText(heldBack) + '. Asking again in a few seconds…';
  } else if (heldBack > 0) {
    status.textContent = 'Ram is still holding back ' + tripsText(heldBack) + '. Open All trips again later.';
  } else if (nothingYet && !walking && !tripsTrouble) {
    status.textContent = 'No trips yet. They show up here after a drive.';
  } else {
    status.textContent = '';
  }
  status.hidden = !status.textContent;

  const more = byId('trips-more');
  if (!nothingYet && walking && !reachedFirstTrip) {
    more.textContent = 'Getting older trips…';
  } else if (!nothingYet && reachedFirstTrip && !walking) {
    more.textContent = "That's every trip Ram has.";
  } else {
    more.textContent = '';
  }
  more.hidden = !more.textContent;
}

function tripsText(count) {
  return count === 1 ? '1 trip' : count + ' trips';
}

// renderTrips groups the trips by the day they started on.
function renderTrips() {
  const days = [];
  const trips = [...tripsByID.values()].sort((first, second) => Number(second.id) - Number(first.id));
  for (const trip of trips) {
    const startedAt = new Date(trip.startedAt);
    const day = dayText(startedAt);
    if (days.length === 0 || days[days.length - 1].day !== day) {
      days.push({ day, trips: [] });
    }
    days[days.length - 1].trips.push(trip);
  }
  byId('trip-list').replaceChildren(...days.map(tripDay));
  renderTripsStatus();
}

function tripDay({ day, trips }) {
  const title = element('h2', 'trip-day-title', day);
  const tiles = element('div', 'trip-day-tiles');
  tiles.append(...trips.map(tileFor));
  const section = element('section', 'trip-day');
  section.append(title, tiles);
  return section;
}

// tileFor reuses the trip's tile, unless the trip has changed since (a
// saved trip refreshed with its places, say).
function tileFor(trip) {
  const version = JSON.stringify(trip);
  const made = tripTilesByID.get(trip.id);
  if (made && made.version === version) return made.tile;
  const tile = tripTile(trip, !made);
  tripTilesByID.set(trip.id, { version, tile });
  return tile;
}

// tripTile is one trip in the list: the map of the drive across the top,
// then when, how far, where it set off and ended, and a few facts. Nothing
// is cut short; the tile grows instead. Tapping it opens the journey.
function tripTile(trip, isNew) {
  const startedAt = new Date(trip.startedAt);
  const endedAt = new Date(trip.endedAt);

  const top = element('span', 'trip-tile-top');
  top.append(
    element('span', 'trip-tile-time', clockText(startedAt) + ' – ' + clockText(endedAt)),
    element('span', 'trip-tile-distance', trip.distance ? distanceText(trip.distance) : '–'),
  );
  const body = element('span', 'trip-tile-body');
  body.append(top, tripStops(trip), tripFacts(trip, endedAt - startedAt));

  const tile = element('button', isNew ? 'trip-tile new-trip' : 'trip-tile');
  tile.type = 'button';
  // For mileage.js, which marks work trips on their tiles.
  tile.dataset.tripId = trip.id;
  if (trip.businessByRam === true) tile.dataset.ramWork = 'yes';
  tile.setAttribute('aria-label', tripLabel(trip, placesText(trip)));
  tile.append(tripThumbnail(trip), body);
  tile.addEventListener('click', () => openJourney(trip));
  // Once it has risen in, moving the tile to a redrawn day mustn't replay it.
  tile.addEventListener('animationend', () => tile.classList.remove('new-trip'), { once: true });
  return tile;
}

// tripStops puts where the drive set off and where it ended on lines of
// their own, each after a dot like the journey screen's.
function tripStops(trip) {
  const stops = element('span', 'trip-stops');
  const from = placeLine(trip.start);
  const to = placeLine(trip.end);
  if (from && from === to) {
    stops.append(tripStop('round', 'Round trip · ' + from));
  } else if (from || to) {
    if (from) stops.append(tripStop('start', from));
    if (to) stops.append(tripStop('end', to));
  } else {
    stops.append(element('span', 'muted trip-stop-none', "Ram didn't note where this drive went"));
  }
  return stops;
}

function tripStop(kind, text) {
  const stop = element('span', 'trip-stop');
  stop.append(element('span', 'trip-stop-dot trip-stop-' + kind), element('span', 'trip-stop-text', text));
  return stop;
}

// placeLine is a place's name and street address together, like
// "Fake Home · 22 Pretend Ave, Faketown", or whichever of them Ram has.
function placeLine(place) {
  if (!place) return '';
  if (place.name && place.address && place.name !== place.address) return place.name + ' · ' + place.address;
  return place.name || place.address || '';
}

function tripFacts(trip, duration) {
  const facts = [durationText(duration)];
  if (trip.fuelUsed) facts.push(fuelText(trip.fuelUsed));
  if (trip.averageSpeed) facts.push(speedText(trip.averageSpeed) + ' avg');
  const economy = economyText(trip.fuelUsed, trip.distance);
  if (economy !== '–') facts.push(economy);
  const row = element('span', 'trip-tile-facts');
  row.append(...facts.map((fact) => element('span', 'trip-chip', fact)));
  return row;
}

function tripLabel(trip, places) {
  const startedAt = new Date(trip.startedAt);
  const parts = [dayText(startedAt) + ' at ' + clockText(startedAt)];
  if (places) parts.push(places);
  if (trip.distance) parts.push(distanceText(trip.distance));
  return parts.join(', ') + '. Show the journey.';
}

// tripThumbnail shows the drawn route until the real map arrives, and
// keeps it if there's no map.
function tripThumbnail(trip) {
  const thumbnail = element('span', 'trip-thumb');
  const picture = element('img', 'trip-thumb-map');
  picture.alt = '';
  picture.loading = 'lazy';
  picture.decoding = 'async';
  picture.addEventListener('load', () => thumbnail.classList.add('loaded'));
  picture.addEventListener('error', () => picture.remove());
  picture.src = tripMapAddress(trip, 'thumb');
  thumbnail.append(routeDrawing('trip-thumb-art'), picture);
  return thumbnail;
}

function tripMapAddress(trip, size) {
  const address = '/api/truck/trips/' + encodeURIComponent(trip.id) + '/map';
  return size ? address + '?size=' + size : address;
}

// routeDrawing is a made-up route (two streets, a dashed drive between two
// dots) for when there's no real map. Its colours come from app.css.
function routeDrawing(className) {
  const svgNS = 'http://www.w3.org/2000/svg';
  const drawing = document.createElementNS(svgNS, 'svg');
  drawing.setAttribute('class', 'route-art ' + className);
  drawing.setAttribute('viewBox', '0 0 220 100');
  drawing.setAttribute('preserveAspectRatio', 'xMidYMid slice');
  drawing.setAttribute('aria-hidden', 'true');
  const shapes = [
    ['path', 'route-art-road', { d: 'M0 28 H220 M0 74 H220 M62 0 V100 M158 0 V100' }],
    ['path', 'route-art-line', { d: 'M44 76 C70 76 70 50 104 50 S150 28 178 26' }],
    ['circle', 'route-art-start', { cx: 44, cy: 76, r: 5 }],
    ['circle', 'route-art-end', { cx: 178, cy: 26, r: 5 }],
  ];
  for (const [tag, shapeClass, attributes] of shapes) {
    const shape = document.createElementNS(svgNS, tag);
    shape.setAttribute('class', shapeClass);
    for (const [name, value] of Object.entries(attributes)) shape.setAttribute(name, value);
    drawing.append(shape);
  }
  return drawing;
}

// A place reads as its name, or the first part of its address (the street).
function placeShort(place) {
  if (!place) return '';
  return place.name || (place.address || '').split(',')[0].trim();
}

function placeFull(place) {
  if (!place) return '';
  return [place.name, place.address].filter(Boolean).join(', ');
}

function placesText(trip) {
  const from = placeShort(trip.start);
  const to = placeShort(trip.end);
  if (from && to && from === to) return 'Round trip from ' + from;
  if (from && to) return from + ' → ' + to;
  if (from) return 'From ' + from;
  if (to) return 'To ' + to;
  return '';
}

// The journey: one trip on its own screen, with the map of the drive.

function openJourney(trip) {
  journeyReturn = currentScreen;
  journeyReturnScroll = scrollY;
  renderJourney(trip);
  show('trip-detail');
  scrollTo(0, 0);
}

// Back goes where the journey was opened from, as far down as it was; the
// trips list carries on filling itself in meanwhile.
function closeJourney() {
  show(journeyReturn);
  scrollTo(0, journeyReturnScroll);
}

function renderJourney(trip) {
  const startedAt = new Date(trip.startedAt);
  const endedAt = new Date(trip.endedAt);
  byId('journey-day').textContent = dayText(startedAt);
  byId('journey-title').textContent = clockText(startedAt) + ' – ' + clockText(endedAt);
  byId('journey-from-when').textContent = 'Set off · ' + clockText(startedAt);
  byId('journey-from').textContent = placeFull(trip.start) || 'Somewhere Ram didn’t note';
  byId('journey-to-when').textContent = 'Arrived · ' + clockText(endedAt);
  byId('journey-to').textContent = placeFull(trip.end) || 'Somewhere Ram didn’t note';

  byId('journey-distance').textContent = trip.distance ? distanceText(trip.distance) : '–';
  byId('journey-duration').textContent = durationText(endedAt - startedAt);
  byId('journey-fuel').textContent = trip.fuelUsed ? fuelText(trip.fuelUsed) : '–';
  byId('journey-average').textContent = trip.averageSpeed ? speedText(trip.averageSpeed) : '–';
  byId('journey-top').textContent = trip.topSpeed ? speedText(trip.topSpeed) : '–';
  byId('journey-economy').textContent = economyText(trip.fuelUsed, trip.distance);

  renderJourneyMap(trip);
  renderJourneyDirections(trip);
  document.dispatchEvent(new CustomEvent('ram:journey', { detail: { trip } }));
}

function renderJourneyMap(trip) {
  const view = byId('journey-map-view');
  const picture = byId('journey-map');
  view.classList.remove('loaded');
  picture.hidden = true;
  byId('journey-credit').hidden = true;
  if (!view.querySelector('.route-art')) view.prepend(routeDrawing('journey-map-art'));
  picture.removeAttribute('src');
  picture.src = tripMapAddress(trip);
}

function showJourneyMap() {
  byId('journey-map').hidden = false;
  byId('journey-credit').hidden = false;
  byId('journey-map-view').classList.add('loaded');
}

// No map for this drive: the drawn route stays.
function hideJourneyMap() {
  byId('journey-map').hidden = true;
  byId('journey-credit').hidden = true;
  byId('journey-map-view').classList.remove('loaded');
}

function renderJourneyDirections(trip) {
  const link = byId('journey-directions');
  if (!trip.start || !trip.end) {
    link.hidden = true;
    return;
  }
  link.href = 'https://maps.apple.com/?saddr=' + trip.start.latitude + ',' + trip.start.longitude +
    '&daddr=' + trip.end.latitude + ',' + trip.end.longitude + '&dirflg=d';
  link.hidden = false;
}

function speedText(speed) {
  return Math.round(speed.value) + ' ' + speed.unit;
}

// Fuel economy the Canadian way, litres per 100 km.
function economyText(fuel, distance) {
  if (!fuel || !distance || distance.value <= 0 || fuel.unit !== 'L' || distance.unit !== 'km') return '–';
  return (fuel.value / distance.value * 100).toFixed(1) + ' L/100 km';
}

function openLastJourney(event) {
  if (!lastTrip || event.target.closest('#all-trips')) return;
  openJourney(lastTrip);
}

function element(tag, className, text) {
  const made = document.createElement(tag);
  if (className) made.className = className;
  if (text !== undefined) made.textContent = text;
  return made;
}

function dayText(moment) {
  const today = new Date();
  const yesterday = new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1);
  if (moment.toDateString() === today.toDateString()) return 'Today';
  if (moment.toDateString() === yesterday.toDateString()) return 'Yesterday';
  const format = { weekday: 'short', month: 'short', day: 'numeric' };
  if (moment.getFullYear() !== today.getFullYear()) format.year = 'numeric';
  return moment.toLocaleDateString(undefined, format);
}

function clockText(moment) {
  return moment.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' });
}

function distanceText(distance) {
  return distance.value.toFixed(1) + ' ' + distance.unit;
}

function durationText(milliseconds) {
  const minutes = Math.round(milliseconds / 60000);
  if (minutes < 1) return '< 1 min';
  if (minutes < 60) return minutes + ' min';
  return Math.floor(minutes / 60) + ' h ' + (minutes % 60) + ' min';
}

// Small amounts keep two decimals, so a short hop doesn't read "0.8 L".
function fuelText(fuel) {
  return fuel.value.toFixed(fuel.value < 10 ? 2 : 1) + ' ' + fuel.unit;
}

function speedsText(averageSpeed, topSpeed) {
  const parts = [];
  if (averageSpeed) parts.push('Averaged ' + Math.round(averageSpeed.value) + ' ' + averageSpeed.unit);
  if (topSpeed) parts.push('top ' + Math.round(topSpeed.value) + ' ' + topSpeed.unit);
  return parts.join(' · ');
}

function renderTruck() {
  if (!truck) return;
  const status = truck.status;
  const engineOn = currentEngineOn();
  const doors = doorStateNow();
  const locked = doors ? doors.locked : null;
  if (engineOn === false) localStorage.removeItem('startedAt');

  byId('truck-name').textContent = truck.name || 'Your truck';
  byId('mood').textContent = moodFor(engineOn, locked);
  byId('last-report').textContent = status.updatedAt ? 'Last heard from ' + timeAgo(status.updatedAt) : '';
  byId('home-hero').classList.toggle('running', engineOn === true);
  document.querySelector('.tile-lock').classList.toggle('on', locked === true);
  document.querySelector('.tile-unlock').classList.toggle('on', locked === false);
  renderDoorState(doors);

  renderStartButton(engineOn === true);
  renderVent();
  renderLocation(status.location);
  renderStreetMap(status.location);
  renderFuel(status.fuel);
  renderOdometer(status.odometer);
  renderVIN(truck.vin);
  renderHealth(status.health);
}

// currentEngineOn is whether the engine is running. The server sends the
// newest word it has (the truck's report, or a start or stop Ram confirmed
// since, with a running engine taken as stopped once a remote start would
// have run out); a command this device just saw work can be newer still.
// Null when nobody said.
function currentEngineOn() {
  if (!truck) return null;
  const known = truck.engineState || null;
  const knownAt = known && known.at ? Date.parse(known.at) : 0;
  if (expectationHolds('engineOn', knownAt)) return expectation.engineOn;
  if (!known) return null;
  return runningUnlessRunOut(known.running, knownAt);
}

// A remote start stops on its own after remoteStartLength and the truck
// sends no report when it does, so an old "running" is taken as stopped.
function runningUnlessRunOut(running, since) {
  if (running && since && Date.now() - since >= remoteStartLength) return false;
  return running;
}

// doorStateNow is whether the truck is locked, and since when. The server
// sends the newest word it has (the truck's report, or a lock or unlock Ram
// confirmed since, as the truck sends no report after one); a command this
// device just saw work can be newer still. Null when nobody said.
function doorStateNow() {
  const known = truck.doorState || null;
  const knownAt = known && known.at ? Date.parse(known.at) : 0;
  if (expectationHolds('locked', knownAt)) {
    return { locked: expectation.locked, at: expectation.since, source: 'command' };
  }
  if (!known) return null;
  return { locked: known.locked, at: knownAt || null, source: known.source };
}

// renderDoorState shows the doors' state and when it was so as a chip on
// the Lock tile, so neither tile looks pressed. Unlocked doors get an amber
// chip there as a nudge; unknown doors get none.
function renderDoorState(doors) {
  const chip = byId('door-state');
  chip.hidden = !doors;
  if (!doors) return;
  const word = doors.locked ? 'Locked' : 'Unlocked';
  chip.textContent = doors.at ? word + ' · ' + doorTimeText(new Date(doors.at)) : word;
  chip.title = doors.source === 'command' ? 'Ram confirmed it worked' : 'As the truck last reported';
  chip.classList.toggle('tile-state-locked', doors.locked);
  chip.classList.toggle('tile-state-unlocked', !doors.locked);
}

// doorTimeText is the clock time today, and the day before that, so the
// chip stays short.
function doorTimeText(moment) {
  const day = dayText(moment);
  return day === 'Today' ? clockText(moment) : day;
}

function moodFor(engineOn, locked) {
  if (engineOn === true) return 'Getting comfy';
  if (locked === true) return 'Locked and cozy';
  if (locked === false) return 'Unlocked, heads up';
  return 'Parked';
}

// expectationHolds says a command this device saw work is newer than what
// the server knows (as of knownAt), and recent enough to still go by.
function expectationHolds(field, knownAt) {
  if (!expectation || !(field in expectation)) return false;
  return knownAt < expectation.since && Date.now() - expectation.since <= expectationLifetime;
}

function renderStartButton(running) {
  const button = byId('start');
  button.dataset.action = running ? 'stop' : 'start';
  button.classList.toggle('running', running);
  if (button.classList.contains('working')) return;

  byId('start-label').textContent = running ? runningLabel() : 'Hold to start';
  byId('start-hint').textContent = running ? 'Hold to stop' : 'Hold for a second';
}

// runningLabel counts down only when this device started the engine, since
// that's the only time the start time is known.
function runningLabel() {
  const startedAt = Number(localStorage.getItem('startedAt'));
  const left = startedAt + remoteStartLength - Date.now();
  if (!startedAt || left <= 0) return 'Purring';
  const minutes = Math.floor(left / 60000);
  const seconds = Math.floor((left % 60000) / 1000);
  return 'Purring · ' + minutes + ':' + String(seconds).padStart(2, '0');
}

function renderVent() {
  const venting = Date.now() < ventingUntil;
  byId('air-title').textContent = venting ? 'Airing out' : 'Air it out';
  byId('vent').classList.toggle('on', venting);
}

function renderLocation(location) {
  const link = byId('open-map');
  if (!location) {
    byId('where').textContent = "Where it's parked";
    byId('where-when').textContent = 'Tap Locate to find it';
    link.hidden = true;
    return;
  }
  byId('where').textContent = location.approximate ? 'Roughly here' : 'Parked here';
  byId('where-when').textContent = location.updatedAt ? 'Seen ' + timeAgo(location.updatedAt) : '';
  link.href = 'https://maps.apple.com/?ll=' + location.latitude + ',' + location.longitude +
    '&q=' + encodeURIComponent(truck.name || 'Truck');
  link.hidden = false;
}

// The street map. The server draws it around wherever it last saw the
// truck, so the picture's address never holds the place; the version only
// makes the browser ask again once the truck has moved.
function renderStreetMap(location) {
  const place = location ? location.latitude + ',' + location.longitude : '';
  if (place === mapPlace) return;
  mapPlace = place;
  if (!place) {
    forgetStreetMap();
    return;
  }
  mapVersion += 1;
  byId('map-photo').src = '/api/truck/map?v=' + mapVersion;
}

// The drawing is an <svg>, which has no hidden property, so its attribute
// is set directly.
function showStreetMap() {
  byId('map-art').toggleAttribute('hidden', true);
  byId('map-photo').hidden = false;
  byId('map-marker').hidden = false;
  byId('map-credit').hidden = false;
}

// No map (no place yet, or the tiles are down): the drawing stays, and the
// next refresh tries again.
function showMapDrawing() {
  mapPlace = '';
  byId('map-art').toggleAttribute('hidden', false);
  byId('map-photo').hidden = true;
  byId('map-marker').hidden = true;
  byId('map-credit').hidden = true;
}

function forgetStreetMap() {
  byId('map-photo').removeAttribute('src');
  showMapDrawing();
}

function renderFuel(fuel) {
  const fill = byId('fuel-fill');
  const percent = fuel.percent === undefined ? null : Math.max(0, Math.min(100, fuel.percent));
  fill.style.width = (percent === null ? 0 : percent) + '%';
  fill.classList.toggle('low', fuel.low);

  let text = '–';
  if (fuel.range) text = Math.round(fuel.range.value) + ' ' + fuel.range.unit + ' to go';
  else if (percent !== null) text = Math.round(percent) + '%';
  if (fuel.amount) text += ' · ' + Math.round(fuel.amount.value) + ' ' + litresUnit(fuel.amount.unit);
  if (fuel.low) text += ' · low';
  byId('fuel-text').textContent = text;
}

function pressureText(pressure) {
  if (!pressure) return '–';
  if (pressure.unit.toLowerCase() === 'kpa') {
    return Math.round(pressure.value / kilopascalsPerPSI) + ' psi';
  }
  return Math.round(pressure.value) + ' ' + pressure.unit;
}

function litresUnit(unit) {
  return unit.toLowerCase() === 'l' ? 'L' : unit;
}

// The sensor's word is only worth showing when it isn't the usual one.
function tireStatusText(status) {
  return status && status.toUpperCase() !== 'NORMAL' ? ' · ' + status.toLowerCase() : '';
}

// renderHealth fills "Under the hood" with whatever the truck reported.
// It's from the truck's last full report, which can be hours older than
// the rest (the truck doesn't send one after a command), so it says when.
function renderHealth(health) {
  byId('health-card').hidden = !health;
  if (!health) return;
  byId('health-when').textContent = health.reportedAt ? 'Reported ' + timeAgo(health.reportedAt) : '';
  byId('health-list').replaceChildren(...healthRows(health).flatMap(healthRow));
  renderWarningLights(health.checks);
}

function healthRows(health) {
  return [
    ['Battery', batteryText(health)],
    ['Oil level', percentText(health.oilLevel)],
    ['Oil pressure', health.oilPressure ? pressureText(health.oilPressure) : ''],
    ['Oil temperature', temperatureText(health.oilTemperature)],
    ['Coolant', temperatureText(health.coolantTemperature)],
    ['Transmission', temperatureText(health.transmissionTemperature)],
    ['Next service', serviceText(health)],
  ].filter(([, value]) => value);
}

function healthRow([label, value]) {
  const term = document.createElement('dt');
  term.textContent = label;
  const detail = document.createElement('dd');
  detail.textContent = value;
  return [term, detail];
}

function batteryText(health) {
  const parts = [percentText(health.batteryCharge)];
  if (health.batteryVolts !== undefined) parts.push(health.batteryVolts.toFixed(1) + ' V');
  return parts.filter(Boolean).join(' · ');
}

function percentText(percent) {
  return percent === undefined ? '' : Math.round(percent) + '%';
}

function temperatureText(temperature) {
  return temperature ? Math.round(temperature.value) + ' ' + temperature.unit : '';
}

function serviceText(health) {
  const parts = [];
  if (health.serviceInDays !== undefined) parts.push('in ' + Math.round(health.serviceInDays) + ' days');
  if (health.serviceIn) parts.push(Math.round(health.serviceIn.value).toLocaleString() + ' ' + health.serviceIn.unit);
  return parts.join(' · ');
}

const warningLightNames = {
  // extras.js adds this one from Ram's health report: "Check the engine".
  checkEngine: 'engine',
  abs: 'ABS',
  brakeFluid: 'brake fluid',
  powerSteering: 'power steering',
  transmission: 'transmission',
};

function renderWarningLights(checks) {
  const line = byId('health-checks');
  line.hidden = !checks || checks.length === 0;
  if (line.hidden) return;
  const lit = checks.filter((check) => check.warning).map((check) => warningLightNames[check.name] || check.name);
  line.textContent = lit.length === 0 ? 'No warning lights' : 'Check the ' + lit.join(', ');
  line.className = 'gauge-value ' + (lit.length === 0 ? 'happy' : 'worried');
}

function renderOdometer(odometer) {
  byId('odometer').textContent = odometer
    ? Math.round(odometer.value).toLocaleString() + ' ' + odometer.unit + ' on the clock'
    : '';
}

function renderVIN(vin) {
  byId('vin').textContent = vin || '';
  byId('vin-row').hidden = !vin;
}

function timeAgo(isoTime) {
  const minutes = Math.round((Date.now() - Date.parse(isoTime)) / 60000);
  if (minutes < 1) return 'just now';
  if (minutes < 60) return minutes + ' min ago';
  const hours = Math.round(minutes / 60);
  if (hours < 24) return hours + ' h ago';
  return new Date(isoTime).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}

// Commands

// sendCommand runs one command from tap to popup. Whatever happens on the
// way, the control and the other buttons come back afterwards.
async function sendCommand(action, control) {
  if (commandRunning) return;
  // Also while the PIN or passkey is asked, so a second tap can't open
  // another prompt.
  commandRunning = true;
  let result = { outcome: 'unconfirmed' };
  try {
    const approval = await commandApproval(action);
    if (!approval) return;
    setControlsBusy(true);
    showWorking(control, actionWords[action].working);
    const slowTimer = setTimeout(() => showSlow(control, action), commandSlowAfter);
    try {
      result = await runCommand(action, approval);
    } finally {
      clearTimeout(slowTimer);
      stopWorking(control);
    }
  } catch (error) {
    console.error('Following the command went wrong', error);
  } finally {
    commandRunning = false;
    setControlsBusy(false);
  }
  reportOutcome(action, result);
}

// commandApproval asks for whatever Settings wants before a command: a
// passkey when this device can use one, else the typed PIN. A passkey that
// isn't set up or can't run here falls back to the PIN when one is saved;
// a cancelled prompt or a refused passkey sends nothing.
async function commandApproval(action) {
  if (asksForPasskey()) {
    const approval = passkeysAvailable()
      ? await askForPasskey(action)
      : { error: 'passkey_unavailable' };
    if (approval && approval.token) return { passkeyToken: approval.token };
    if (approval && approval.cancelled) return null;
    if (approval && (approval.error === 'passkey_not_set_up' || approval.error === 'passkey_unavailable')) {
      return pinApprovalAfterPasskey();
    }
    const errorCode = (approval && approval.error) || 'passkey_rejected';
    showToast(messageFor(errorCode), { tone: 'problem', title: 'Passkey not accepted' });
    return null;
  }
  if (asksForPIN()) {
    const pin = await askForPIN('command');
    return pin ? { pin } : null;
  }
  return {};
}

// pinApprovalAfterPasskey is the fallback when a passkey can't approve a
// command here. The owner still asked for approval, so the PIN is asked
// even when Settings normally doesn't. With no saved PIN there's nothing
// to fall back to, so say so instead of sending the command.
async function pinApprovalAfterPasskey() {
  if (!pinSet) await refreshRamPINSet();
  if (!pinSet) {
    if (currentScreen !== 'login') {
      showToast('Passkeys can’t approve this command here, and no Ram PIN is set. Set your PIN in Settings → Security, then try again.', {
        tone: 'problem',
        title: 'Set your Ram PIN first',
      });
    }
    return null;
  }
  const pin = await askForPIN('command');
  return pin ? { pin } : null;
}

// runCommand sends the command and follows it, but never for longer than
// commandPatience, however slow Ram is: whatever is still asking by then
// is called off and the command counts as unconfirmed.
async function runCommand(action, approval) {
  const stop = new AbortController();
  const watch = { ramStatus: '', locationSeenBefore: locationBaseline(Date.now()) };
  try {
    const finished = await Promise.race([
      sendAndFollow(action, approval, watch, stop.signal),
      pause(commandPatience, stop.signal).then(() => null),
    ]);
    return finished || { outcome: 'unconfirmed', ramStatus: watch.ramStatus };
  } finally {
    stop.abort();
  }
}

async function sendAndFollow(action, { pin = '', passkeyToken = '' }, watch, signal) {
  // A PIN typed for this command travels with it, checks and all, and is
  // never saved. Without one, the server uses the saved PIN. A passkey
  // token stands in for the PIN for this command only.
  const body = passkeyToken ? { action, passkeyToken } : pin ? { action, pin } : { action };
  const sent = await api('POST', '/api/truck/commands', body, { signal });
  if (sent.ok) return followCommand(sent.data.commandId, action, watch, signal);
  if (sent.status === 401) return { outcome: 'signed_out' };
  // A passkey approval is spent even when the saved PIN turns out to be
  // missing or refused, so set the PIN now and ask for a fresh approval.
  if (passkeyToken && (sent.error === 'pin_required' || sent.error === 'pin_rejected')) {
    pinSet = false;
    askForPIN('setup');
    return { outcome: 'passkey_pin_required', ramAnswer: sent.ramStatus };
  }
  // With no PIN, or one the server forgot after Ram turned it down, set one
  // first. A PIN just typed and refused is only a mistype; the saved one
  // stays.
  if (!pin && (sent.error === 'pin_required' || sent.error === 'pin_rejected')) {
    pinSet = false;
    askForPIN('setup');
  }
  // Dropped by the phone, it may or may not have reached Ram.
  if (quietErrors.has(sent.error)) return { outcome: 'unconfirmed' };
  return { outcome: sent.error, ramAnswer: sent.ramStatus };
}

// followCommand asks the server how the command is going until Ram says
// it's done or failed. For Locate, Ram may never say, so every so often it
// also looks for a newer location. It keeps Ram's last word in watch, to
// show if the truck never answers. It gives back null once signal stops it.
async function followCommand(commandId, action, watch, signal) {
  const progressPath = '/api/truck/commands/' + encodeURIComponent(commandId);
  let nextTruckLook = Date.now() + truckLookInterval;
  while (!signal.aborted) {
    await pause(commandPollInterval, signal);
    if (signal.aborted) break;

    const progress = await askWithin(commandPollTimeout, signal, 'GET', progressPath);
    if (signal.aborted) break;
    if (progress.status === 401) return { outcome: 'signed_out' };
    if (progress.ok) {
      watch.ramStatus = progress.data.ramStatus || watch.ramStatus;
      if (finishedStates.has(progress.data.state)) return { outcome: progress.data.state, ramStatus: watch.ramStatus };
    }

    if (action === 'locate' && Date.now() >= nextTruckLook) {
      nextTruckLook = Date.now() + truckLookInterval;
      if (await truckReportedNewLocation(watch.locationSeenBefore, signal)) {
        return { outcome: 'succeeded', ramStatus: watch.ramStatus, seenOnTruck: true };
      }
    }
  }
  return null;
}

const finishedStates = new Set(['succeeded', 'failed']);

// askWithin is api() with a time limit. A request that runs over, or that
// signal stops, comes back as 'aborted', which counts as no answer.
async function askWithin(limit, signal, method, path) {
  const ask = new AbortController();
  const stopAsking = () => ask.abort();
  const timer = setTimeout(stopAsking, limit);
  signal.addEventListener('abort', stopAsking, { once: true });
  try {
    return await api(method, path, undefined, { signal: ask.signal });
  } finally {
    clearTimeout(timer);
    signal.removeEventListener('abort', stopAsking);
  }
}

// pause waits, but no longer than until signal stops it.
function pause(milliseconds, signal) {
  return new Promise((resolve) => {
    const timer = setTimeout(resolve, milliseconds);
    signal.addEventListener('abort', () => {
      clearTimeout(timer);
      resolve();
    }, { once: true });
  });
}

// Only Locate is watched on the truck itself. The truck doesn't send a new
// status after other commands (a lock and unlock left the status hours
// old), so their results only come from Ram.

// locationBaseline is when the truck last said where it was, as of the
// tap; only a newer location counts. The phone's clock and the truck's
// don't quite agree, so one from just before the tap counts too.
function locationBaseline(sentAt) {
  const location = truck && truck.status.location;
  return Math.max(sentAt - clockSlack, timeOf(location && location.updatedAt));
}

// truckReportedNewLocation reads the truck and says whether it has a
// location newer than seenBefore. Whatever it read goes on screen, so the
// map moves as soon as the truck reports.
async function truckReportedNewLocation(seenBefore, signal) {
  const reading = await askWithin(commandPollTimeout, signal, 'GET', '/api/truck');
  if (signal.aborted || !reading.ok || !reading.data.status) return false;
  truck = reading.data;
  renderTruck();
  const location = truck.status.location;
  return location ? timeOf(location.updatedAt) > seenBefore : false;
}

function timeOf(isoTime) {
  return isoTime ? Date.parse(isoTime) : 0;
}

// reportOutcome pops up how a command went. ramStatus is Ram's word for the
// command (like FAILURE); ramAnswer is the HTTP status Ram answered with
// when it wouldn't take the command at all.
function reportOutcome(action, { outcome, ramStatus, ramAnswer, seenOnTruck }) {
  if (outcome === 'signed_out') return;
  const words = actionWords[action];
  if (outcome === 'succeeded') {
    rememberSuccess(action);
    showToast(words.done, { tone: 'good', title: words.title, action });
    renderTruck();
    // The truck's own report is what showed it worked, so it's on screen.
    if (!seenOnTruck) loadTruck();
  } else if (outcome === 'failed') {
    showToast(whyItFailed(ramStatus), { tone: 'problem', title: words.failed, detail: inRamsWords(ramStatus), action });
  } else if (outcome === 'unconfirmed') {
    showToast(words.unconfirmed + ' Tap refresh in a minute to see if it worked, before trying again.',
      { tone: 'info', title: 'The truck hasn’t answered yet', detail: lastWordText(ramStatus), action });
  } else {
    showToast(messageFor(outcome), { tone: 'problem', title: words.failed, detail: ramAnswerText(ramAnswer), action });
  }
}

// whyItFailed puts the truck's reason in plain words where it's known.
// Reasons ending in _SOC look like the battery's state of charge: a vent
// came back ERR_ACV_SOC (S12_RO_ACV_FAILED_SOC) on Dec 8. Stellantis
// doesn't publish these codes, so the words stay as sure as that.
function whyItFailed(ramStatus) {
  if (/_SOC$/i.test(ramStatus || '')) {
    return "The truck turned that down over its battery charge, it seems. A drive should top it up.";
  }
  return "The truck didn't do it. It may be out of signal, or something's in the way, like an open door.";
}

function inRamsWords(ramStatus) {
  return ramStatus ? 'Ram says “' + ramStatus + '”' : '';
}

function lastWordText(ramStatus) {
  return ramStatus ? 'Ram’s last word: “' + ramStatus + '”' : 'Ram had no word on it yet';
}

function rememberSuccess(action) {
  if (expectedChanges[action]) {
    expectation = { ...expectedChanges[action], since: Date.now() };
  }
  if (action === 'start') localStorage.setItem('startedAt', String(Date.now()));
  if (action === 'stop') localStorage.removeItem('startedAt');
  if (action === 'vent') ventingUntil = Date.now() + ventShowLength;
  if (action === 'honk') flashHeadlights();
}

function flashHeadlights() {
  const hero = byId('home-hero');
  // Reading the layout between removing and adding the class makes the
  // browser start the animation over.
  hero.classList.remove('flashing');
  void hero.getBoundingClientRect();
  hero.classList.add('flashing');
  setTimeout(() => hero.classList.remove('flashing'), 1600);
}

function setControlsBusy(busy) {
  for (const control of document.querySelectorAll('#home [data-action]')) {
    control.disabled = busy;
  }
}

function showWorking(control, text) {
  control.classList.add('working');
  labelOf(control).textContent = text;
  if (control.id === 'start') byId('start-hint').textContent = 'Ram is passing it on';
}

// showSlow tells the user the truck is taking its time, but still on it.
function showSlow(control, action) {
  labelOf(control).textContent = actionWords[action].slow || 'Still waiting…';
  showHint(control, 'The truck can take a minute');
}

// showHint puts a small line under a control's label. The vent button is
// too small for one.
function showHint(control, text) {
  if (control.id === 'start') {
    byId('start-hint').textContent = text;
    return;
  }
  if (!control.classList.contains('tile')) return;
  let hint = control.querySelector('.tile-hint');
  if (!hint && !text) return;
  if (!hint) {
    hint = document.createElement('span');
    hint.className = 'tile-hint';
    control.append(hint);
  }
  hint.textContent = text;
  hint.hidden = !text;
}

function stopWorking(control) {
  control.classList.remove('working');
  showHint(control, '');
  if (control.id === 'start') {
    renderStartButton(currentEngineOn() === true);
  } else {
    labelOf(control).textContent = labelOf(control).dataset.idle;
  }
}

function labelOf(control) {
  return control.querySelector('.tile-label') || byId('start-label');
}

// Unlock takes a second tap, so a stray tap can't open the truck.
function confirmUnlock(control) {
  if (Date.now() < unlockArmedUntil) {
    unlockArmedUntil = 0;
    disarmUnlock(control);
    return true;
  }
  unlockArmedUntil = Date.now() + confirmWindow;
  control.classList.add('arming');
  labelOf(control).textContent = 'Tap again';
  showHint(control, 'to unlock');
  setTimeout(() => {
    if (!control.classList.contains('working')) disarmUnlock(control);
  }, confirmWindow);
  return false;
}

function disarmUnlock(control) {
  control.classList.remove('arming');
  showHint(control, '');
  labelOf(control).textContent = labelOf(control).dataset.idle;
}

function onTileTap(event) {
  const control = event.currentTarget;
  const action = control.dataset.action;
  if (action === 'unlock' && !confirmUnlock(control)) return;
  sendCommand(action, control);
}

// Hold to start: the fill grows for holdDuration while held (in CSS), and
// letting go early cancels.
function setUpHoldToStart() {
  const button = byId('start');
  let holdTimer = null;

  const beginHold = (event) => {
    if (commandRunning || holdTimer) return;
    event.preventDefault();
    button.classList.add('holding');
    holdTimer = setTimeout(() => {
      holdTimer = null;
      button.classList.remove('holding');
      sendCommand(button.dataset.action, button);
    }, holdDuration);
  };
  const cancelHold = () => {
    if (!holdTimer) return;
    clearTimeout(holdTimer);
    holdTimer = null;
    button.classList.remove('holding');
  };

  button.addEventListener('pointerdown', beginHold);
  for (const name of ['pointerup', 'pointerleave', 'pointercancel']) {
    button.addEventListener(name, cancelHold);
  }
  button.addEventListener('keydown', (event) => {
    if ((event.key === ' ' || event.key === 'Enter') && !event.repeat) beginHold(event);
  });
  button.addEventListener('keyup', cancelHold);
  button.addEventListener('contextmenu', (event) => event.preventDefault());
}

function setUpControls() {
  for (const label of document.querySelectorAll('#home .tile-label')) {
    label.dataset.idle = label.textContent;
  }
  for (const control of document.querySelectorAll('#home [data-action]:not(#start)')) {
    control.addEventListener('click', onTileTap);
  }
  setUpHoldToStart();
  byId('refresh').addEventListener('click', () => loadTruck({ fromUser: true }));
}

// tick keeps the countdown and the vent card current between reports.
// tick keeps the countdown going, and redraws home when a remote start
// runs out while the app is open.
function tick() {
  if (currentScreen !== 'home' || !truck || commandRunning) return;
  const running = currentEngineOn() === true;
  if (running !== byId('home-hero').classList.contains('running')) renderTruck();
  else renderStartButton(running);
  renderVent();
}

function refreshIfHome() {
  if (currentScreen === 'home') loadTruck();
}

// Dark mode follows the phone until the switch is used; after that the
// choice sticks on this device.
const systemDark = matchMedia('(prefers-color-scheme: dark)');

function currentTheme() {
  return localStorage.getItem('theme') || (systemDark.matches ? 'dark' : 'light');
}

function applyTheme() {
  const chosen = localStorage.getItem('theme');
  if (chosen) document.documentElement.dataset.theme = chosen;
  else delete document.documentElement.dataset.theme;

  const theme = currentTheme();
  byId('dark-mode').setAttribute('aria-checked', String(theme === 'dark'));
  // The browser bar matches the page background, whatever the colour theme.
  document.querySelector('meta[name="theme-color"]').content = getComputedStyle(document.body).backgroundColor;
}

function toggleDarkMode() {
  localStorage.setItem('theme', currentTheme() === 'dark' ? 'light' : 'dark');
  applyTheme();
}

byId('login-form').addEventListener('submit', signIn);
byId('sign-out').addEventListener('click', signOut);
byId('dark-mode').addEventListener('click', toggleDarkMode);
byId('all-trips').addEventListener('click', showTrips);
byId('trips-back').addEventListener('click', backToHome);
byId('trip-card').addEventListener('click', openLastJourney);
byId('journey-back').addEventListener('click', closeJourney);
byId('journey-map').addEventListener('load', showJourneyMap);
byId('journey-map').addEventListener('error', hideJourneyMap);
byId('truck-photo').addEventListener('load', showTruckPhoto);
byId('map-photo').addEventListener('load', showStreetMap);
byId('map-photo').addEventListener('error', showMapDrawing);
systemDark.addEventListener('change', applyTheme);
applyTheme();
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) refreshIfHome();
});
setUpControls();
setInterval(refreshIfHome, refreshInterval);
setInterval(tick, 1000);
// The first check waits for the feature scripts after this one, so their
// listeners (offline.js's above all) are in place when it answers.
document.addEventListener('DOMContentLoaded', checkSession);
