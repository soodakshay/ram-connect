// Offline. When ram-connect can't be reached, home shows the copy of the
// truck kept on this device, says how old it is, and holds commands back
// until the server answers again. Where the browser allows a service
// worker (HTTPS only), the app's own files are kept too, so it opens at
// all; over plain HTTP the copy still shows whenever the page loads.
(function offline() {
  // The copy is device storage, like the theme: the truck's overview (it
  // holds the VIN and where the truck was last seen) and the last drive's
  // card. Never a PIN or a token. It goes on sign-out.
  const copyKey = 'offlineCopy';
  // How long the first check may take before home shows the copy.
  const slowStart = 6000;
  const firstRetry = 5000;
  const longestRetry = 60000;
  const askTimeout = 8000;

  let offlineNow = false;
  let retryPause = firstRetry;
  let retryTimer = 0;
  let sawLiveTruck = false;

  function readCopy() {
    try {
      const copy = JSON.parse(localStorage.getItem(copyKey));
      return copy && copy.truck ? copy : null;
    } catch {
      return null;
    }
  }

  function writeCopy(copy) {
    try {
      localStorage.setItem(copyKey, JSON.stringify(copy));
    } catch {
      // Storage full or turned off: there's just no copy next time.
    }
  }

  // Only what home draws is kept.
  function keepTruck(liveTruck) {
    const copy = readCopy() || {};
    copy.savedAt = new Date().toISOString();
    copy.truck = {
      name: liveTruck.name,
      year: liveTruck.year,
      vin: liveTruck.vin,
      status: liveTruck.status,
      doorState: liveTruck.doorState,
      engineState: liveTruck.engineState,
    };
    writeCopy(copy);
  }

  // The last drive's card needs times, numbers and the short names of the
  // two places; the route and full addresses stay on the server.
  function keepLastTrip(trip) {
    const copy = readCopy();
    if (!copy || !trip) return;
    copy.lastTrip = {
      id: trip.id,
      startedAt: trip.startedAt,
      endedAt: trip.endedAt,
      distance: trip.distance,
      averageSpeed: trip.averageSpeed,
      topSpeed: trip.topSpeed,
      fuelUsed: trip.fuelUsed,
      start: shortPlace(trip.start),
      end: shortPlace(trip.end),
    };
    writeCopy(copy);
  }

  function shortPlace(place) {
    const name = placeShort(place);
    return name ? { name } : undefined;
  }

  function forgetCopy() {
    localStorage.removeItem(copyKey);
  }

  function asOfText(savedAt) {
    if (!savedAt) return 'Offline';
    const saved = new Date(savedAt);
    const sameDay = saved.toDateString() === new Date().toDateString();
    return 'Offline · as of ' + (sameDay ? clockText(saved) : dayText(saved) + ', ' + clockText(saved));
  }

  function commandControls() {
    return document.querySelectorAll('#home [data-action]');
  }

  function enterOffline(savedAt) {
    byId('offline-title').textContent = asOfText(savedAt);
    if (offlineNow) return;
    offlineNow = true;
    byId('home').classList.add('offline');
    byId('offline-banner').hidden = false;
    for (const control of commandControls()) control.setAttribute('aria-disabled', 'true');
    retryPause = firstRetry;
    scheduleRetry();
  }

  function leaveOffline() {
    clearTimeout(retryTimer);
    retryPause = firstRetry;
    if (!offlineNow) return;
    offlineNow = false;
    byId('home').classList.remove('offline');
    byId('offline-banner').hidden = true;
    for (const control of commandControls()) control.removeAttribute('aria-disabled');
  }

  // showCopy puts the kept copy on home, when there is one.
  function showCopy() {
    const copy = readCopy();
    if (!copy) return false;
    showHomeFrom(copy.truck, copy.lastTrip);
    enterOffline(copy.savedAt);
    return true;
  }

  function onUnreachable(event) {
    if (currentScreen === 'loading') {
      // With no copy, app.js goes to the login page and says so there.
      if (showCopy()) event.preventDefault();
      return;
    }
    if (offlineNow && event.detail && event.detail.fromUser) {
      showToast("Still can't reach ram-connect. It keeps trying.", { tone: 'info', title: 'Offline' });
    }
    const copy = readCopy();
    enterOffline(copy && copy.savedAt);
    event.preventDefault();
  }

  function scheduleRetry() {
    clearTimeout(retryTimer);
    retryTimer = setTimeout(tryAgain, retryPause);
    retryPause = Math.min(retryPause * 2, longestRetry);
  }

  // tryAgain only asks whether the server answers at all; any answer, even
  // a 401, means it's back, and the app's own reads take it from there.
  async function tryAgain() {
    if (!offlineNow) return;
    if (!(await serverAnswers())) {
      scheduleRetry();
      return;
    }
    leaveOffline();
    // A failed start already went to the login page; don't pull it away
    // from someone typing their password.
    if (currentScreen === 'login') return;
    if (sawLiveTruck) loadTruck();
    else checkSession();
  }

  async function serverAnswers() {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), askTimeout);
    try {
      await fetch('/api/session', { cache: 'no-store', signal: controller.signal });
      return true;
    } catch {
      return false;
    } finally {
      clearTimeout(timer);
    }
  }

  function tryAgainSoon() {
    if (!offlineNow || document.hidden) return;
    retryPause = firstRetry;
    clearTimeout(retryTimer);
    tryAgain();
  }

  // Commands are never queued: a tap while offline says why nothing
  // happens. Capturing first keeps app.js's handlers (and the hold on
  // Start) from ever seeing it.
  function holdBack(event) {
    if (!offlineNow) return;
    const control = event.target.closest('#home [data-action], #trip-card');
    if (!control) return;
    if (event.type === 'keydown' && event.key !== 'Enter' && event.key !== ' ') return;
    event.preventDefault();
    event.stopImmediatePropagation();
    if (event.type === 'pointerdown') return;
    const isTrip = control.id === 'trip-card';
    showToast(isTrip ? 'Trips open once ram-connect answers again.' : "Can't send commands offline. They work again once ram-connect answers.",
      { tone: 'info', title: 'Offline' });
  }

  function onTruck(event) {
    if (event.detail) {
      keepTruck(event.detail);
      sawLiveTruck = true;
    } else {
      forgetCopy();
      sawLiveTruck = false;
    }
    leaveOffline();
  }

  // The service worker. Browsers only allow one on HTTPS (or this
  // computer), so on the tailnet's plain HTTP this does nothing yet.
  function keepAppFiles() {
    if (!window.isSecureContext || !('serviceWorker' in navigator)) return;
    fetch('/app-shell.json', { cache: 'no-store' })
      .then((answer) => (answer.ok ? answer.json() : null))
      .then((shell) => shell && navigator.serviceWorker.register('/sw.js?v=' + encodeURIComponent(shell.version)))
      .then((registration) => registration && tellAboutUpdates(registration))
      .catch(() => {
        // Offline, or the list wasn't there: the worker already kept carries on.
      });
  }

  // A new version is kept in the background and takes over the next time
  // the app opens, so the files on screen always belong together.
  function tellAboutUpdates(registration) {
    registration.addEventListener('updatefound', () => {
      const worker = registration.installing;
      if (!worker) return;
      worker.addEventListener('statechange', () => {
        if (worker.state === 'installed' && navigator.serviceWorker.controller) {
          showToast('Close and reopen the app to use it.', { tone: 'info', title: 'Updated' });
        }
      });
    });
  }

  document.addEventListener('ram:unreachable', onUnreachable);
  document.addEventListener('ram:truck', onTruck);
  document.addEventListener('ram:last-trip', (event) => keepLastTrip(event.detail));
  for (const type of ['click', 'pointerdown', 'keydown']) {
    document.addEventListener(type, holdBack, true);
  }
  window.addEventListener('online', tryAgainSoon);
  document.addEventListener('visibilitychange', tryAgainSoon);
  setTimeout(() => {
    if (currentScreen === 'loading') showCopy();
  }, slowStart);
  keepAppFiles();
})();
