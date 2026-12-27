// Which screen the app opens on. Runs the real app.js and offline.js against
// a stand-in page: just enough of a browser for the first session check.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import vm from 'node:vm';

const readScript = (name) => readFileSync(new URL('../web/' + name, import.meta.url), 'utf8');
const savedHome = JSON.stringify({ savedAt: '2026-12-26T12:00:00Z', truck: { name: 'Ram 1500', status: {} } });

// Any property of a stand-in is another stand-in, unless it was set.
function standIn() {
  const values = new Map();
  return new Proxy(function () {}, {
    get(_, name) {
      if (name === Symbol.toPrimitive) return () => '';
      if (name === Symbol.iterator) return () => [][Symbol.iterator]();
      if (!values.has(name)) values.set(name, standIn());
      return values.get(name);
    },
    set(_, name, value) {
      values.set(name, value);
      return true;
    },
    apply: () => standIn(),
  });
}

function openApp({ answer, savedCopy = null }) {
  const page = new EventTarget();
  const elements = new Map();
  const timers = [];
  const stored = new Map(savedCopy ? [['offlineCopy', savedCopy]] : []);
  page.hidden = false;
  page.documentElement = standIn();
  page.body = standIn();
  page.getElementById = (id) => {
    if (!elements.has(id)) elements.set(id, standIn());
    return elements.get(id);
  };
  page.querySelector = () => standIn();
  page.querySelectorAll = () => [];
  page.createElement = () => standIn();
  page.createElementNS = () => standIn();

  const browser = {
    document: page,
    localStorage: {
      getItem: (key) => stored.get(key) ?? null,
      setItem: (key, value) => stored.set(key, value),
      removeItem: (key) => stored.delete(key),
    },
    fetch: async () => answer(),
    matchMedia: () => standIn(),
    getComputedStyle: () => standIn(),
    addEventListener: () => {},
    navigator: {},
    isSecureContext: false,
    setTimeout: (callback, wait) => timers.push({ callback, wait }),
    clearTimeout: () => {},
    setInterval: () => 0,
    requestAnimationFrame: () => 0,
    CustomEvent, AbortController, Blob, URL, console,
  };
  browser.window = browser;
  vm.createContext(browser);
  vm.runInContext(readScript('app.js') + '\n' + readScript('offline.js'), browser);
  // Only which screen shows matters here, not what home draws on it.
  vm.runInContext('renderTruck = () => {}', browser);
  return {
    timers,
    start: async () => {
      page.dispatchEvent(new Event('DOMContentLoaded'));
      await new Promise((resolve) => setImmediate(resolve));
    },
    screen: () => vm.runInContext('currentScreen', browser),
    notice: () => page.getElementById('login-notice').textContent,
    message: (code) => vm.runInContext(`messages[${JSON.stringify(code)}]`, browser),
    tryAgain: async () => {
      timers.findLast((timer) => timer.wait === 5000).callback();
      await new Promise((resolve) => setImmediate(resolve));
    },
  };
}

const respond = (status, body) => () => new Response(JSON.stringify(body), { status });
const unreachable = () => {
  throw new TypeError('Failed to fetch');
};

for (const [status, error] of [
  [401, 'session_expired'],
  [502, 'ram_unavailable'],
  [502, 'ram_trouble'],
  [502, 'ram_refused'],
  [503, 'ram_busy'],
  [503, 'storage_unavailable'],
  [504, 'ram_slow'],
]) {
  test(`opens the login page with the reason on ${status} ${error}`, async () => {
    const app = openApp({ answer: respond(status, { error }) });
    await app.start();
    assert.equal(app.screen(), 'login');
    assert.ok(app.message(error));
    assert.equal(app.notice(), app.message(error));
  });
}

test('opens the login page when the error has no readable body', async () => {
  const app = openApp({ answer: () => new Response('<h1>Bad gateway</h1>', { status: 502 }) });
  await app.start();
  assert.equal(app.screen(), 'login');
  assert.equal(app.notice(), app.message('ram_unavailable'));
});

test('opens the login page when the server is unreachable and nothing is kept', async () => {
  const app = openApp({ answer: unreachable });
  await app.start();
  assert.equal(app.screen(), 'login');
  assert.equal(app.notice(), app.message('network'));
});

test('still opens the kept copy of home when the server is unreachable', async () => {
  const app = openApp({ answer: unreachable, savedCopy: savedHome });
  await app.start();
  assert.equal(app.screen(), 'home');
});

test('leaves the kept copy of home when the slow first check ends in an error', async () => {
  let finish;
  const app = openApp({ answer: () => new Promise((resolve) => { finish = resolve; }), savedCopy: savedHome });
  await app.start();
  app.timers.find((timer) => timer.wait === 6000).callback();
  assert.equal(app.screen(), 'home');
  finish(respond(504, { error: 'ram_slow' })());
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.equal(app.screen(), 'login');
  await app.tryAgain();
  assert.equal(app.screen(), 'login');
});

test('asks again when the phone dropped the first check', async () => {
  const app = openApp({
    answer: () => {
      throw new DOMException('dropped', 'AbortError');
    },
  });
  await app.start();
  assert.equal(app.screen(), 'loading');
  assert.ok(app.timers.some((timer) => timer.wait === 15000));
});

test('opens home when the session is fine', async () => {
  const app = openApp({ answer: respond(200, { signedIn: true, pinSet: true }) });
  await app.start();
  assert.equal(app.screen(), 'home');
});
