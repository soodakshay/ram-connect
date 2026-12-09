'use strict';

// Motion that CSS can't do alone: the truck driving in, revving and
// honking, sparks, confetti, exhaust, ripples, numbers counting up and the
// theme spreading out from its switch. It only watches the page (classes,
// text, hidden screens) and never changes what app.js shows. When the
// phone asks for less motion, none of it runs.
(() => {
  const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)');
  const motionAllowed = () => !reducedMotion.matches && !document.hidden;

  // Particles never pile up past this, however much is going on.
  const maxPieces = 140;
  const countUpLength = 900;
  // Elements whose numbers count up when they change. Anything else can
  // opt in with a data-count-up attribute.
  const countUpIDs = ['fuel-text', 'odometer', 'trip-distance', 'trip-duration', 'trip-fuel'];

  const layer = document.createElement('div');
  layer.className = 'motion-layer';
  layer.setAttribute('aria-hidden', 'true');

  // Right after the home screen appears, app.js is drawing the truck's
  // state for the first time, not changing it, so nothing bursts then.
  const settleTime = 1500;
  let quietUntil = 0;
  const settled = () => performance.now() > quietUntil;

  const byId = (id) => document.getElementById(id);
  const random = (low, high) => low + Math.random() * (high - low);
  const pick = (list) => list[Math.floor(Math.random() * list.length)];

  // Particles

  function spawn(className, x, y, styles) {
    if (layer.childElementCount >= maxPieces) return null;
    const piece = document.createElement('span');
    piece.className = className;
    Object.assign(piece.style, styles, { left: x + 'px', top: y + 'px' });
    layer.append(piece);
    return piece;
  }

  function fly(piece, keyframes, options) {
    if (!piece) return;
    const animation = piece.animate(keyframes, { fill: 'forwards', ...options });
    animation.onfinish = () => piece.remove();
    animation.oncancel = () => piece.remove();
  }

  // burst throws pieces out from a point; gravity pulls them down after.
  function burst(x, y, { count, colors, speed = 140, size = 8, lift = 60, length = 1200, round = false }) {
    for (let index = 0; index < count; index++) {
      const width = random(size * 0.6, size * 1.2);
      const piece = spawn('motion-piece', x, y, {
        width: width + 'px',
        height: (round ? width : width * random(1.2, 1.8)) + 'px',
        background: pick(colors),
        borderRadius: round ? '50%' : random(1, 4) + 'px',
      });
      const angle = random(0, Math.PI * 2);
      const distance = random(speed * 0.4, speed);
      const endX = Math.cos(angle) * distance;
      const peakY = Math.sin(angle) * distance * 0.6 - lift;
      const spin = random(-540, 540);
      fly(piece, [
        { transform: 'translate(-50%, -50%) rotate(0deg) scale(1)', opacity: 1 },
        { transform: `translate(${endX * 0.7 - width / 2}px, ${peakY}px) rotate(${spin * 0.6}deg) scale(1)`, opacity: 1, offset: 0.45 },
        { transform: `translate(${endX - width / 2}px, ${peakY + random(90, 180)}px) rotate(${spin}deg) scale(0.6)`, opacity: 0 },
      ], { duration: random(length * 0.8, length * 1.2), easing: 'cubic-bezier(0.2, 0.7, 0.4, 1)' });
    }
  }

  function puff(x, y, { driftX = -36, driftY = -30, size = 16, length = 1300 } = {}) {
    const piece = spawn('motion-piece', x, y, {
      width: size + 'px',
      height: size + 'px',
      borderRadius: '50%',
      background: 'color-mix(in srgb, var(--muted) 45%, transparent)',
    });
    fly(piece, [
      { transform: 'translate(-50%, -50%) scale(0.4)', opacity: 0.9 },
      { transform: `translate(${driftX + random(-8, 8)}px, ${driftY + random(-8, 8)}px) scale(${random(2, 2.8)})`, opacity: 0 },
    ], { duration: random(length * 0.8, length * 1.2), easing: 'ease-out' });
  }

  function centreOf(element) {
    const box = element.getBoundingClientRect();
    return { x: box.left + box.width / 2, y: box.top + box.height / 2 };
  }

  function visible(element) {
    return element && element.getClientRects().length > 0;
  }

  // The truck

  // truckElement is what moves when the truck does: the stage holding the
  // picture (or drawing) and the plate on it, so the plate goes along.
  function truckElement() {
    return byId('truck-stage');
  }

  // spotOn turns a point given in fractions of an element into the viewport.
  function spotOn(element, fractionX, fractionY) {
    const box = element.getBoundingClientRect();
    return { x: box.left + box.width * fractionX, y: box.top + box.height * fractionY };
  }

  function heroSpot(fractionX, fractionY) {
    return spotOn(byId('home-hero'), fractionX, fractionY);
  }

  // Ram's picture of the truck faces left: front on the left,
  // tailgate on the right, the other way round from our drawing. If a
  // picture ever faces right, flip this and everything below follows.
  const photoFacesLeft = true;

  function photoShown() {
    return visible(byId('truck-photo'));
  }

  // truckHeading is 1 when the truck on screen faces right (our drawing)
  // and -1 when it faces left, so motion that follows the truck can mirror.
  function truckHeading() {
    return photoShown() && photoFacesLeft ? -1 : 1;
  }

  // tailpipeSpot is where exhaust leaves the truck, always its back, and
  // `away` is the way smoke drifts from there (-1 left, 1 right).
  function tailpipeSpot() {
    if (!photoShown()) return { ...heroSpot(0.08, 0.7), away: -1 };
    const heading = truckHeading();
    return { ...spotOn(byId('truck-photo'), heading < 0 ? 0.9 : 0.1, 0.72), away: -heading };
  }

  // smokePuff is one soft cloud of exhaust: it grows as it rises and drifts
  // away from the truck, fading slowly. Dark ones are the belch on start.
  function smokePuff(spot, { dark = false, size = 18, drift = 36, rise = 66, length = 2100 } = {}) {
    const width = random(size * 0.8, size * 1.2);
    const piece = spawn('motion-piece motion-smoke', spot.x + random(-4, 4), spot.y + random(-3, 3), {
      width: width + 'px',
      height: width + 'px',
      background: dark ? 'var(--smoke-dark)' : 'var(--smoke)',
    });
    const endX = spot.away * Math.min(random(drift * 0.7, drift * 1.3), roomBeside(spot) * 0.6);
    const endY = -random(rise * 0.7, rise * 1.3);
    fly(piece, [
      { transform: 'translate(-50%, -50%) scale(0.45)', opacity: 0 },
      { transform: `translate(calc(-50% + ${endX * 0.3}px), calc(-50% + ${endY * 0.1}px)) scale(1.1)`, opacity: 1, offset: 0.12 },
      { transform: `translate(calc(-50% + ${endX * 0.7}px), calc(-50% + ${endY * 0.5 + random(-6, 6)}px)) scale(${random(1.7, 2.1)})`, opacity: 0.75, offset: 0.5 },
      { transform: `translate(calc(-50% + ${endX}px), calc(-50% + ${endY}px)) scale(${random(2.3, 2.9)})`, opacity: 0 },
    ], { duration: random(length * 0.85, length * 1.15), easing: 'cubic-bezier(0.25, 0.6, 0.35, 1)' });
  }

  // roomBeside is how far smoke can drift before it leaves the screen, since
  // the truck's back sits close to the edge on a phone.
  function roomBeside(spot) {
    return spot.away > 0 ? window.innerWidth - spot.x : spot.x;
  }

  function driveTruckIn() {
    const truck = truckElement();
    if (!motionAllowed() || !visible(truck)) return;
    // It drives in nose first, so a truck facing left comes in from the right.
    const heading = truckHeading();
    truck.animate([
      { transform: `translateX(${-120 * heading}%) skewX(${-14 * heading}deg)` },
      { transform: `translateX(${7 * heading}%) skewX(${9 * heading}deg)`, offset: 0.6 },
      { transform: `translateX(${-2.5 * heading}%) skewX(${-4 * heading}deg)`, offset: 0.8 },
      { transform: 'translateX(0) skewX(0)' },
    ], { duration: 1150, easing: 'cubic-bezier(0.2, 0.8, 0.2, 1)', delay: 150, fill: 'backwards' });
    speedStreaks(heading);
    setTimeout(() => {
      const wheel = heroSpot(heading > 0 ? 0.3 : 0.7, 0.86);
      for (let index = 0; index < 5; index++) puff(wheel.x, wheel.y, { driftX: -50 * heading, driftY: -14, size: 12 });
    }, 820);
  }

  function speedStreaks(heading) {
    for (let index = 0; index < 6; index++) {
      const fromX = heading > 0 ? random(0.55, 1) : random(0, 0.45);
      const start = heroSpot(fromX, random(0.3, 0.85));
      const streak = spawn('motion-piece', start.x, start.y, {
        width: random(30, 70) + 'px',
        height: '3px',
        borderRadius: '2px',
        background: 'color-mix(in srgb, var(--pin-dot) 80%, transparent)',
      });
      fly(streak, [
        { transform: 'translateX(0)', opacity: 0 },
        { opacity: 1, offset: 0.2 },
        { transform: `translateX(${-random(160, 260) * heading}px)`, opacity: 0 },
      ], { duration: random(500, 800), delay: random(100, 600), easing: 'ease-in' });
    }
  }

  // rev shakes the truck and blows smoke when the engine starts.
  function rev() {
    if (!motionAllowed() || !settled()) return;
    truckElement().animate([
      { transform: 'translate(0, 0) rotate(0)' },
      { transform: 'translate(-3px, -2px) rotate(-1.2deg)' },
      { transform: 'translate(3px, 1px) rotate(1deg)' },
      { transform: 'translate(-2px, -1px) rotate(-0.8deg)' },
      { transform: 'translate(2px, 0) rotate(0.5deg)' },
      { transform: 'translate(0, 0) rotate(0)' },
    ], { duration: 520, iterations: 2, easing: 'ease-in-out' });
    belchSmoke();
    const hero = byId('home-hero');
    const glow = centreOf(hero);
    burst(glow.x, glow.y + 20, { count: 14, colors: ['var(--coral)', 'var(--amber-line)'], speed: 160, size: 6, round: true, length: 900 });
    shockwave(centreOf(truckElement()), 'var(--coral)', { size: 140, grow: 3.4 });
    flashEdges('coral');
    rpmGauge();
  }

  // belchSmoke is the engine catching: a quick cough of dark smoke out of
  // the back, then lighter clouds rolling after it.
  function belchSmoke() {
    const tailpipe = tailpipeSpot();
    for (let index = 0; index < 6; index++) {
      setTimeout(() => smokePuff(tailpipe, { dark: true, size: 20, drift: 44, rise: 48, length: 1700 }), index * 70);
    }
    for (let index = 0; index < 8; index++) {
      setTimeout(() => smokePuff(tailpipe, { size: 22, drift: 48, rise: 86, length: 2500 }), 420 + index * 110);
    }
  }

  let exhaustTimer = 0;
  function keepExhausting(running) {
    clearInterval(exhaustTimer);
    exhaustTimer = 0;
    if (!running) return;
    exhaustTimer = setInterval(() => {
      if (!motionAllowed() || !visible(byId('home-hero'))) return;
      smokePuff(tailpipeSpot(), { dark: Math.random() < 0.2 });
    }, 320);
  }

  // honk shakes the screen, sweeps light across the truck and says so.
  function honk() {
    if (!motionAllowed()) return;
    const page = document.querySelector('main');
    page.animate([
      { transform: 'translate(0, 0)' },
      { transform: 'translate(-6px, 2px)' },
      { transform: 'translate(5px, -2px)' },
      { transform: 'translate(-4px, 1px)' },
      { transform: 'translate(3px, 0)' },
      { transform: 'translate(0, 0)' },
    ], { duration: 420, iterations: 2 });
    soundWaves();

    // The lights and the horn are at the truck's front, whichever way it faces.
    const heading = truckHeading();
    const facingClass = heading > 0 ? 'facing-right' : 'facing-left';
    const box = byId('home-hero').getBoundingClientRect();
    for (let index = 0; index < 3; index++) {
      const beam = spawn('motion-piece motion-beam ' + facingClass, box.left, box.top, {
        width: box.width + 'px',
        height: box.height + 'px',
      });
      fly(beam, [{ opacity: 0 }, { opacity: 1, offset: 0.3 }, { opacity: 0 }], { duration: 480, delay: index * 520 });
    }

    const overFront = heroSpot(0.5 + 0.16 * heading, 0.12);
    const bubble = spawn('motion-bubble', overFront.x, overFront.y, {});
    if (bubble) {
      bubble.textContent = 'BEEP BEEP!';
      fly(bubble, [
        { transform: `translate(-50%, 0) scale(0.2) rotate(${-12 * heading}deg)`, opacity: 0 },
        { transform: `translate(-50%, -26px) scale(1.15) rotate(${4 * heading}deg)`, opacity: 1, offset: 0.25 },
        { transform: `translate(-50%, -34px) scale(1) rotate(${-2 * heading}deg)`, opacity: 1, offset: 0.75 },
        { transform: 'translate(-50%, -60px) scale(0.9) rotate(0)', opacity: 0 },
      ], { duration: 1500, easing: 'ease-out' });
    }
  }

  // Controls

  function sparkFrom(element) {
    if (!motionAllowed() || !settled() || !visible(element)) return;
    const centre = centreOf(element);
    const color = getComputedStyle(element).color;
    burst(centre.x, centre.y, { count: 16, colors: [color, 'var(--headlight-on)'], speed: 90, size: 6, lift: 30, round: true, length: 800 });
  }

  function ripple(event) {
    const button = event.target.closest('.tile, .round, .pill-button, .primary, .secondary, .switch-row, .hold');
    if (!button || !motionAllowed()) return;
    const box = button.getBoundingClientRect();
    const radius = Math.hypot(Math.max(event.clientX - box.left, box.right - event.clientX),
      Math.max(event.clientY - box.top, box.bottom - event.clientY));
    const wave = document.createElement('span');
    wave.className = 'motion-ripple';
    Object.assign(wave.style, {
      width: radius * 2 + 'px',
      height: radius * 2 + 'px',
      left: event.clientX - box.left - radius + 'px',
      top: event.clientY - box.top - radius + 'px',
    });
    button.append(wave);
    const animation = wave.animate([
      { transform: 'scale(0)', opacity: 0.32 },
      { transform: 'scale(1)', opacity: 0 },
    ], { duration: 650, easing: 'cubic-bezier(0.2, 0.8, 0.2, 1)' });
    animation.onfinish = () => wave.remove();
  }

  // Sparks stream off the start pill's fill while it's held.
  let holdSparkTimer = 0;
  function sparkWhileHeld(holding) {
    clearInterval(holdSparkTimer);
    holdSparkTimer = 0;
    if (!holding || !motionAllowed()) return;
    const startedAt = performance.now();
    holdSparkTimer = setInterval(() => {
      const hold = byId('start');
      if (!visible(hold)) return;
      const box = hold.getBoundingClientRect();
      const progress = Math.min(1, (performance.now() - startedAt) / 1000);
      const x = box.left + box.width * progress;
      for (let index = 0; index < 2; index++) {
        burst(x, box.top + random(10, box.height - 10), {
          count: 1, colors: ['var(--coral)', 'var(--amber-line)', 'var(--headlight-on)'], speed: 50, size: 5, lift: 20, round: true, length: 600,
        });
      }
    }, 70);
  }

  // Good news gets confetti, once per popup (or inline notice), coloured
  // for what was done.
  const confettiColors = {
    lock: ['var(--mint-bar)', 'var(--mint-mid)', 'var(--headlight-on)'],
    unlock: ['var(--coral)', 'var(--coral-fill)', 'var(--headlight-on)'],
    start: ['var(--coral)', 'var(--amber-line)', 'var(--headlight-on)'],
    stop: ['var(--lavender-ink)', 'var(--mint-bar)', 'var(--amber-line)'],
    vent: ['var(--amber-line)', 'var(--lavender-ink)', 'var(--mint-bar)'],
  };
  const everyColor = ['var(--coral)', 'var(--mint-bar)', 'var(--amber-line)', 'var(--lavender-ink)', 'var(--headlight-on)'];

  function confettiFrom(element, action) {
    if (!motionAllowed()) return;
    const box = element && visible(element)
      ? element.getBoundingClientRect()
      : { left: 0, top: 40, width: innerWidth, height: 0 };
    burst(box.left + box.width / 2, box.top + box.height / 2, {
      count: 42,
      colors: confettiColors[action] || everyColor,
      speed: 220,
      size: 9,
      lift: 90,
      length: 1500,
    });
  }

  const celebratedToasts = new WeakSet();
  function celebrateToast(toast, action) {
    if (toast && celebratedToasts.has(toast)) return;
    if (toast) celebratedToasts.add(toast);
    confettiFrom(toast, action);
  }

  // app.js says when a popup appears; the newest good one is the one to
  // throw confetti from.
  function onToast(event) {
    requestAnimationFrame(() => greetToast(event.detail?.tone));
    if (event.detail?.tone !== 'good') return;
    landImpact(event.detail.action);
    requestAnimationFrame(() => {
      const toasts = document.querySelectorAll('#toasts .toast-good:not(.leaving)');
      celebrateToast(toasts[toasts.length - 1], event.detail.action);
    });
  }

  const celebrated = new WeakMap();
  function celebrate(notice) {
    if (!notice.classList.contains('good') || notice.hidden || !notice.textContent) return;
    if (celebrated.get(notice) === notice.textContent || !motionAllowed()) return;
    celebrated.set(notice, notice.textContent);
    confettiFrom(notice);
  }

  const poppedText = new WeakMap();
  function popText(element) {
    if (poppedText.get(element) === element.textContent) return;
    poppedText.set(element, element.textContent);
    if (!motionAllowed() || !visible(element)) return;
    element.animate([
      { transform: 'scale(0.7) rotate(-3deg)', opacity: 0.2 },
      { transform: 'scale(1.12) rotate(1deg)', opacity: 1, offset: 0.6 },
      { transform: 'scale(1) rotate(0)', opacity: 1 },
    ], { duration: 500, easing: 'ease-out' });
  }

  // Numbers count up

  const numberPattern = /\d[\d,]*(?:\.\d+)?/;
  const lastNumbers = new WeakMap();
  const ownText = new WeakMap();
  const countFrames = new WeakMap();

  function countsUp(element) {
    return element && element.nodeType === 1 && (countUpIDs.includes(element.id) || element.hasAttribute('data-count-up'));
  }

  function countUp(element) {
    const text = element.textContent;
    if (ownText.get(element) === text) return;
    const match = text.match(numberPattern);
    cancelAnimationFrame(countFrames.get(element));
    if (!match) {
      lastNumbers.delete(element);
      return;
    }
    const target = Number(match[0].replace(/,/g, ''));
    const from = lastNumbers.get(element) ?? 0;
    lastNumbers.set(element, target);
    if (from === target || !motionAllowed() || !visible(element)) return;
    if (element.id === 'odometer') {
      if (!onScreen(element)) {
        odometerRolled = false;
        rollOdometerWhenSeen();
        return;
      }
      odometerRolled = true;
      rollDigits(element, text);
      return;
    }

    const decimals = (match[0].split('.')[1] || '').length;
    const grouped = match[0].includes(',');
    const before = text.slice(0, match.index);
    const after = text.slice(match.index + match[0].length);
    const format = (value) => value.toLocaleString('en-US', {
      minimumFractionDigits: decimals, maximumFractionDigits: decimals, useGrouping: grouped,
    });
    const startedAt = performance.now();
    const step = (now) => {
      // A frame's timestamp can be a touch earlier than startedAt.
      const progress = Math.min(1, Math.max(0, (now - startedAt) / countUpLength));
      const eased = 1 - Math.pow(1 - progress, 3);
      const shown = progress < 1 ? before + format(from + (target - from) * eased) + after : text;
      ownText.set(element, shown);
      element.textContent = shown;
      if (progress < 1) countFrames.set(element, requestAnimationFrame(step));
    };
    countFrames.set(element, requestAnimationFrame(step));
  }

  // Trips

  function staggerNewTrips(list) {
    const fresh = list.querySelectorAll('.new-trip');
    fresh.forEach((trip, index) => {
      trip.style.animationDelay = Math.min(index * 55, 660) + 'ms';
    });
  }

  function showSkeleton() {
    const list = byId('trip-list');
    const status = byId('trips-status');
    if (!list || !status) return;
    const loading = !status.hidden && /^Getting/.test(status.textContent);
    list.classList.toggle('motion-skeleton', loading);
  }

  // The theme spreads out in a circle from the switch, where the browser
  // can do view transitions.
  let passingThemeClick = false;
  function revealTheme(event) {
    const button = event.target.closest('#dark-mode');
    if (!button || passingThemeClick || !motionAllowed() || !document.startViewTransition) return;
    event.stopImmediatePropagation();
    event.preventDefault();
    const centre = centreOf(button);
    document.documentElement.style.setProperty('--reveal-x', centre.x + 'px');
    document.documentElement.style.setProperty('--reveal-y', centre.y + 'px');
    // The switch flips exactly once: inside the transition, or straight
    // away if the browser never gets round to the transition's callback.
    let flipped = false;
    const flip = () => {
      if (flipped) return;
      flipped = true;
      passingThemeClick = true;
      button.click();
      passingThemeClick = false;
    };
    document.startViewTransition(flip);
    setTimeout(flip, 400);
  }

  // The Tires card

  // The entrance (outline drawing in, tires dropping into place) runs
  // once each time the card appears, when it's first on screen: on a phone
  // that's usually after scrolling down to it. It isn't replayed when home
  // comes back, since the class comes off once it's over.
  const tiresEntranceLength = 1900;
  const tiresSheenLength = 1500;
  let tiresWatcher = null;

  function arriveTires(card) {
    if (tiresWatcher) tiresWatcher.disconnect();
    tiresWatcher = null;
    if (!motionAllowed()) return;
    // Already on screen: start now, before the card is painted finished.
    if (onScreen(card)) {
      playTiresEntrance(card);
      return;
    }
    // A margin below the screen starts it just before it scrolls into view.
    tiresWatcher = new IntersectionObserver((entries) => {
      if (!entries.some((entry) => entry.isIntersecting)) return;
      tiresWatcher.disconnect();
      tiresWatcher = null;
      if (motionAllowed()) playTiresEntrance(card);
    }, { rootMargin: '0px 0px 80px 0px' });
    tiresWatcher.observe(card);
  }

  function playTiresEntrance(card) {
    card.classList.add('motion-tires-arrive');
    setTimeout(() => countTiresUp(card), 650);
    setTimeout(() => {
      card.classList.remove('motion-tires-arrive');
      if (card.classList.contains('all-good')) sheenTires(card);
    }, tiresEntranceLength);
  }

  // The pressures were usually set while the card was still off screen,
  // so they count up again from nothing as the labels slide in.
  function countTiresUp(card) {
    for (const reading of card.querySelectorAll('.tire-psi')) {
      lastNumbers.delete(reading);
      ownText.delete(reading);
      countUp(reading);
    }
  }

  function sheenTires(card) {
    if (!motionAllowed() || !onScreen(card) || card.classList.contains('motion-tires-arrive')) return;
    if (card.classList.contains('motion-tires-sheen')) return;
    card.classList.add('motion-tires-sheen');
    setTimeout(() => card.classList.remove('motion-tires-sheen'), tiresSheenLength);
  }

  function onScreen(element) {
    if (!visible(element)) return false;
    const box = element.getBoundingClientRect();
    return box.bottom > 0 && box.top < innerHeight;
  }

  // A low tire lets out a little air now and then, while it's on screen.
  function psstFromLowTires() {
    setTimeout(psstFromLowTires, random(2600, 4400));
    const card = byId('tires-card');
    if (!card || !motionAllowed() || !settled() || card.classList.contains('motion-tires-arrive')) return;
    for (const spot of card.querySelectorAll('.tire-spot.worried')) {
      if (onScreen(spot)) psst(spot);
    }
  }

  function psst(spot) {
    const wheel = spot.querySelector('.tire-wheel').getBoundingClientRect();
    const outward = spot.dataset.tire.endsWith('Left') ? -1 : 1;
    const x = outward < 0 ? wheel.left : wheel.right;
    const y = wheel.top + wheel.height * random(0.3, 0.7);
    for (let index = 0; index < 3; index++) {
      const size = random(5, 9);
      const piece = spawn('motion-piece', x, y, {
        width: size + 'px',
        height: size + 'px',
        borderRadius: '50%',
        background: 'color-mix(in srgb, var(--coral) 40%, transparent)',
      });
      fly(piece, [
        { transform: 'translate(-50%, -50%) scale(0.5)', opacity: 0.9 },
        { transform: `translate(${outward * random(18, 34) - size / 2}px, ${random(-18, 6)}px) scale(${random(1.6, 2.4)})`, opacity: 0 },
      ], { duration: random(700, 1100), delay: index * 90, easing: 'ease-out', fill: 'both' });
    }
    if (Math.random() < 0.4) psstWord(x + outward * 10, y - 12, outward);
  }

  function psstWord(x, y, outward) {
    const word = spawn('motion-psst', x, y, {});
    if (!word) return;
    word.textContent = 'psst';
    fly(word, [
      { transform: 'translate(-50%, -50%) scale(0.6)', opacity: 0 },
      { transform: `translate(calc(-50% + ${outward * 10}px), -80%) scale(1)`, opacity: 1, offset: 0.3 },
      { transform: `translate(calc(-50% + ${outward * 22}px), -180%) scale(0.9)`, opacity: 0 },
    ], { duration: 1300, easing: 'ease-out' });
  }

  // The hero's sky

  // The sky behind the truck follows the phone's clock: sun by day, a low
  // warm sun at dawn and dusk, moon and stars at night, with the truck's
  // headlights glinting in the dark. It drifts a little against the page
  // as it scrolls, and with the mouse, so the truck seems to stand in it.
  const skyRefresh = 5 * 60 * 1000;
  const starCount = 18;
  let skyParts = [];
  let heatHaze = null;

  function skyFor(hour) {
    if (hour >= 21 || hour < 5) return 'night';
    if (hour < 8) return 'dawn';
    if (hour >= 18) return 'dusk';
    return 'day';
  }

  function decoration(className) {
    const element = document.createElement('span');
    element.className = className;
    element.setAttribute('aria-hidden', 'true');
    return element;
  }

  function buildSky() {
    const hero = byId('home-hero');
    if (!hero || skyParts.length) return;
    const sky = decoration('motion-sky');
    const stars = decoration('motion-stars');
    for (let index = 0; index < starCount; index++) {
      const star = decoration(Math.random() < 0.3 ? 'motion-star motion-star-big' : 'motion-star');
      Object.assign(star.style, {
        left: random(3, 97) + '%',
        top: random(4, 52) + '%',
        animationDelay: random(0, 4) + 's',
        animationDuration: random(2.2, 4.4) + 's',
      });
      stars.append(star);
    }
    sky.append(decoration('motion-sky-tint'), stars, decoration('motion-sky-orb'));
    const headlamp = decoration('motion-headlamp');
    heatHaze = decoration('motion-heat');
    for (let index = 0; index < 3; index++) heatHaze.append(decoration('motion-heat-wave'));
    hero.prepend(sky);
    hero.append(headlamp, heatHaze);
    skyParts = [sky, headlamp];
    paintSky();
    setInterval(paintSky, skyRefresh);
  }

  function paintSky() {
    const time = skyFor(new Date().getHours());
    for (const part of skyParts) {
      for (const name of ['day', 'dawn', 'dusk', 'night']) part.classList.toggle('sky-' + name, name === time);
    }
    placeOnTruck();
  }

  // placeOnTruck puts the headlight glint at the truck's front and the heat
  // haze over its tailpipe. It reads the layout, not the boxes on screen,
  // which move while the truck drives in or rocks.
  function placeOnTruck() {
    const hero = byId('home-hero');
    if (!hero || !visible(hero) || !skyParts.length) return;
    const heading = truckHeading();
    const lamp = photoShown() ? layoutSpot(heading < 0 ? 0.07 : 0.93, 0.5) : layoutSpot(0.89, 0.57);
    const tailpipe = photoShown() ? layoutSpot(heading < 0 ? 0.9 : 0.1, 0.72) : layoutSpot(0.06, 0.72);
    const headlamp = skyParts[1];
    headlamp.style.setProperty('--at-x', lamp.x + 'px');
    headlamp.style.setProperty('--at-y', lamp.y + 'px');
    heatHaze.style.setProperty('--at-x', tailpipe.x + 'px');
    heatHaze.style.setProperty('--at-y', tailpipe.y + 'px');
  }

  // layoutSpot is a point on the truck's stage, in fractions of it, from
  // the hero's top left corner.
  function layoutSpot(fractionX, fractionY) {
    const hero = byId('home-hero');
    const stage = truckElement();
    let x = 0;
    let y = 0;
    for (let node = stage; node && node !== hero; node = node.offsetParent) {
      x += node.offsetLeft;
      y += node.offsetTop;
    }
    return { x: x + stage.offsetWidth * fractionX, y: y + stage.offsetHeight * fractionY };
  }

  let parallaxFrame = 0;
  let pointerLean = 0;

  function queueParallax() {
    if (!parallaxFrame && skyParts.length) parallaxFrame = requestAnimationFrame(applyParallax);
  }

  function applyParallax() {
    parallaxFrame = 0;
    const hero = byId('home-hero');
    if (!motionAllowed() || !onScreen(hero) || hero.classList.contains('placing')) return;
    const scrolled = Math.max(-1, Math.min(1, hero.getBoundingClientRect().top / innerHeight));
    const sky = skyParts[0];
    sky.style.setProperty('--scrolled', scrolled.toFixed(3));
    sky.style.setProperty('--lean', pointerLean.toFixed(3));
  }

  function leanWithPointer(event) {
    if (event.pointerType !== 'mouse') return;
    const box = event.currentTarget.getBoundingClientRect();
    pointerLean = ((event.clientX - box.left) / box.width - 0.5) * 2;
    queueParallax();
  }

  // Commands land with a thump

  const svgNamespace = 'http://www.w3.org/2000/svg';
  function svgPart(tag, attributes) {
    const part = document.createElementNS(svgNamespace, tag);
    for (const [name, value] of Object.entries(attributes)) part.setAttribute(name, value);
    return part;
  }

  // heroCentre is the middle of the truck, or of the screen when home isn't
  // showing (a command can finish while the user looks at trips).
  function heroCentre() {
    const hero = byId('home-hero');
    if (onScreen(hero)) return centreOf(truckElement());
    return { x: innerWidth / 2, y: innerHeight * 0.4 };
  }

  // shockwave is a ring that rushes out from a point and fades.
  function shockwave(spot, color, { size = 120, grow = 4, length = 700, delay = 0 } = {}) {
    const ring = spawn('motion-piece motion-shockwave', spot.x, spot.y, {
      width: size + 'px',
      height: size + 'px',
      color,
    });
    fly(ring, [
      { transform: 'translate(-50%, -50%) scale(0.15)', opacity: 1 },
      { transform: `translate(-50%, -50%) scale(${grow})`, opacity: 0 },
    ], { duration: length, delay, easing: 'cubic-bezier(0.1, 0.7, 0.3, 1)', fill: 'both' });
  }

  // flashEdges glows the screen's edges in a colour for a moment.
  function flashEdges(tone) {
    const glow = spawn('motion-piece motion-edge-glow ' + tone, 0, 0, {});
    fly(glow, [{ opacity: 0 }, { opacity: 1, offset: 0.2 }, { opacity: 0 }], { duration: 650, easing: 'ease-out' });
  }

  function jolt(element, distance) {
    if (!visible(element)) return;
    element.animate([
      { transform: 'translateY(0)' },
      { transform: `translateY(${distance}px) scaleY(0.98)`, offset: 0.25 },
      { transform: `translateY(${-distance * 0.4}px)`, offset: 0.55 },
      { transform: 'translateY(0)' },
    ], { duration: 420, easing: 'ease-out' });
  }

  // padlock draws a padlock whose shackle can move by itself.
  function padlock(spot, tone) {
    const holder = spawn('motion-piece motion-padlock ' + tone, spot.x, spot.y, {});
    if (!holder) return null;
    const drawing = svgPart('svg', { viewBox: '0 0 48 58' });
    const shackle = svgPart('path', { class: 'motion-padlock-shackle', d: 'M14 28 V17 a10 10 0 0 1 20 0 V28', fill: 'none', 'stroke-width': '6', 'stroke-linecap': 'round' });
    drawing.append(
      shackle,
      svgPart('rect', { class: 'motion-padlock-body', x: '5', y: '25', width: '38', height: '30', rx: '9' }),
      svgPart('circle', { class: 'motion-padlock-hole', cx: '24', cy: '38', r: '4.5' }),
      svgPart('path', { class: 'motion-padlock-hole', d: 'M24 40 V47', 'stroke-width': '4', 'stroke-linecap': 'round' }),
    );
    holder.append(drawing);
    return { holder, shackle };
  }

  // slamLock drops a padlock onto the truck: it lands with a squash, the
  // shackle snaps shut, a ring rushes out and the truck jolts.
  function slamLock() {
    const spot = heroCentre();
    const lock = padlock(spot, 'lock');
    if (!lock) return;
    const impact = 0.34;
    const length = 1500;
    fly(lock.holder, [
      { transform: 'translate(-50%, -330%) scale(1.9) rotate(-14deg)', opacity: 0 },
      { transform: 'translate(-50%, -50%) scale(1.25, 0.78) rotate(0)', opacity: 1, offset: impact, easing: 'ease-out' },
      { transform: 'translate(-50%, -58%) scale(0.9, 1.12)', offset: impact + 0.1 },
      { transform: 'translate(-50%, -50%) scale(1.04, 0.97)', offset: impact + 0.2 },
      { transform: 'translate(-50%, -50%) scale(1)', opacity: 1, offset: 0.82 },
      { transform: 'translate(-50%, -70%) scale(0.6)', opacity: 0 },
    ], { duration: length, easing: 'cubic-bezier(0.55, 0, 0.9, 0.4)' });
    lock.shackle.animate([
      { transform: 'translateY(-9px)' },
      { transform: 'translateY(-9px)', offset: impact + 0.06 },
      { transform: 'translateY(1px)', offset: impact + 0.13 },
      { transform: 'translateY(0)' },
    ], { duration: length, fill: 'forwards' });
    setTimeout(() => {
      shockwave(spot, 'var(--mint-bar)', { size: 140, grow: 3.6 });
      shockwave(spot, 'var(--mint-mid)', { size: 90, grow: 4.5, delay: 90 });
      flashEdges('mint');
      jolt(byId('home-hero'), 7);
      burst(spot.x, spot.y + 20, { count: 26, colors: ['var(--mint-bar)', 'var(--mint-mid)', 'var(--headlight-on)'], speed: 200, size: 7, lift: 30, round: true, length: 900 });
    }, length * impact);
  }

  // springUnlock pops a padlock up whose shackle springs open, and a
  // fountain of coral confetti shoots out of it.
  function springUnlock() {
    const spot = heroCentre();
    const lock = padlock(spot, 'unlock');
    if (!lock) return;
    const length = 1600;
    fly(lock.holder, [
      { transform: 'translate(-50%, -50%) scale(0.2) rotate(-30deg)', opacity: 0 },
      { transform: 'translate(-50%, -50%) scale(1.2) rotate(6deg)', opacity: 1, offset: 0.18 },
      { transform: 'translate(-50%, -50%) scale(1) rotate(0)', offset: 0.28 },
      { transform: 'translate(-50%, -50%) rotate(-8deg)', offset: 0.42 },
      { transform: 'translate(-50%, -50%) rotate(6deg)', offset: 0.5 },
      { transform: 'translate(-50%, -50%) rotate(0)', opacity: 1, offset: 0.82 },
      { transform: 'translate(-50%, -30%) scale(0.6)', opacity: 0 },
    ], { duration: length, easing: 'ease-out' });
    lock.shackle.animate([
      { transform: 'translateY(0) rotate(0)' },
      { transform: 'translateY(0) rotate(0)', offset: 0.3 },
      { transform: 'translateY(-12px) rotate(28deg)', offset: 0.42 },
      { transform: 'translateY(-9px) rotate(20deg)', offset: 0.52 },
      { transform: 'translateY(-10px) rotate(24deg)' },
    ], { duration: length, fill: 'forwards', easing: 'cubic-bezier(0.3, 1.6, 0.5, 1)' });
    setTimeout(() => {
      shockwave(spot, 'var(--coral)', { size: 120, grow: 3.2 });
      flashEdges('coral');
      fountain(spot.x, spot.y - 20, { count: 34, colors: ['var(--coral)', 'var(--coral-fill)', 'var(--headlight-on)', 'var(--amber-line)'] });
    }, length * 0.4);
  }

  // fountain throws pieces up in a narrow spray that falls back down.
  function fountain(x, y, { count, colors }) {
    for (let index = 0; index < count; index++) {
      const width = random(5, 10);
      const piece = spawn('motion-piece', x, y, {
        width: width + 'px',
        height: width * random(1.2, 2) + 'px',
        background: pick(colors),
        borderRadius: random(1, 4) + 'px',
      });
      const sideways = random(-110, 110);
      const height = random(120, 220);
      const spin = random(-720, 720);
      fly(piece, [
        { transform: 'translate(-50%, -50%) rotate(0)', opacity: 1 },
        { transform: `translate(${sideways * 0.6}px, ${-height}px) rotate(${spin * 0.5}deg)`, opacity: 1, offset: 0.4, easing: 'ease-in' },
        { transform: `translate(${sideways}px, ${random(40, 140)}px) rotate(${spin}deg)`, opacity: 0 },
      ], { duration: random(1200, 1700), delay: random(0, 160), easing: 'cubic-bezier(0.2, 0.8, 0.4, 1)', fill: 'both' });
    }
  }

  // soundWaves sends rings out from the truck's front across the screen,
  // one set for each beep.
  function soundWaves() {
    const heading = truckHeading();
    const front = photoShown()
      ? spotOn(byId('truck-photo'), heading < 0 ? 0.08 : 0.92, 0.45)
      : spotOn(byId('truck-art'), 0.9, 0.5);
    const facingClass = heading > 0 ? 'facing-right' : 'facing-left';
    for (let beep = 0; beep < 2; beep++) {
      for (let ring = 0; ring < 3; ring++) {
        const wave = spawn('motion-piece motion-soundwave ' + facingClass, front.x, front.y, {
          color: ring % 2 ? 'var(--coral)' : 'var(--amber-line)',
        });
        fly(wave, [
          { transform: 'translate(-50%, -50%) scale(0.06)', opacity: 0 },
          { transform: 'translate(-50%, -50%) scale(0.2)', opacity: 1, offset: 0.12 },
          { transform: 'translate(-50%, -50%) scale(1)', opacity: 0 },
        ], { duration: 1100, delay: beep * 520 + ring * 130, easing: 'cubic-bezier(0.2, 0.6, 0.4, 1)', fill: 'both' });
      }
    }
  }

  // swirlAir sends streams of air round and round the cabin.
  function swirlAir() {
    const spot = heroCentre();
    const colors = ['var(--amber-line)', 'var(--lavender-ink)', 'var(--mint-bar)', 'var(--pin-dot)'];
    for (let index = 0; index < 22; index++) {
      const stream = spawn('motion-piece motion-air', spot.x, spot.y, {
        width: random(26, 60) + 'px',
        background: pick(colors),
      });
      const radius = random(36, 120);
      const from = random(0, 360);
      const turn = random(260, 420) * (index % 2 ? 1 : -1);
      fly(stream, [
        { transform: `translate(-50%, -50%) rotate(${from}deg) translateX(${radius * 0.5}px) rotate(90deg) scaleX(0.2)`, opacity: 0 },
        { transform: `translate(-50%, -50%) rotate(${from + turn * 0.3}deg) translateX(${radius}px) rotate(90deg) scaleX(1)`, opacity: 0.9, offset: 0.3 },
        { transform: `translate(-50%, -50%) rotate(${from + turn}deg) translateX(${radius * 1.5}px) rotate(90deg) scaleX(0.3)`, opacity: 0 },
      ], { duration: random(1300, 1900), delay: random(0, 300), easing: 'cubic-bezier(0.3, 0.5, 0.5, 1)', fill: 'both' });
    }
  }

  // The radar sweeps over the map while Locate is asking the truck where
  // it is, and pings when it's found.
  let radar = null;
  function sweepRadar(searching) {
    if (radar) {
      const leaving = radar;
      radar = null;
      leaving.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 400, fill: 'forwards' }).onfinish = () => leaving.remove();
    }
    const view = document.querySelector('.home-map .map-view');
    if (!searching || !view || !motionAllowed()) return;
    radar = decoration('motion-radar');
    radar.append(decoration('motion-radar-sweep'), decoration('motion-radar-rings'));
    view.append(radar);
  }

  function pingFound() {
    const view = document.querySelector('.home-map .map-view');
    if (!onScreen(view)) return;
    const box = view.getBoundingClientRect();
    const spot = { x: box.left + box.width / 2, y: box.top + box.height / 2 };
    for (let index = 0; index < 3; index++) {
      shockwave(spot, 'var(--lavender-ink)', { size: 80, grow: 3.4, length: 1100, delay: index * 220 });
    }
    burst(spot.x, spot.y, { count: 18, colors: ['var(--lavender-ink)', 'var(--coral)', 'var(--headlight-on)'], speed: 110, size: 6, lift: 40, round: true, length: 900 });
  }

  // landImpact runs the big moment for each command that went through.
  function landImpact(action) {
    if (!motionAllowed()) return;
    if (action === 'lock') slamLock();
    if (action === 'unlock') springUnlock();
    if (action === 'vent') swirlAir();
    if (action === 'locate') pingFound();
  }

  // The engine

  // rpmGauge pops a little rev counter over the truck whose needle swings
  // to the red line as the engine catches, then settles to idle.
  function rpmGauge() {
    const hero = byId('home-hero');
    if (!onScreen(hero)) return;
    const spot = heroSpot(0.5, 0.2);
    const holder = spawn('motion-piece motion-gauge', spot.x, spot.y, {});
    if (!holder) return;
    const dial = svgPart('svg', { viewBox: '0 0 100 62' });
    const needle = svgPart('path', { class: 'motion-gauge-needle', d: 'M50 54 L50 14', 'stroke-width': '4', 'stroke-linecap': 'round' });
    dial.append(
      svgPart('path', { class: 'motion-gauge-track', d: 'M10 54 A40 40 0 0 1 90 54', fill: 'none', 'stroke-width': '9', 'stroke-linecap': 'round' }),
      svgPart('path', { class: 'motion-gauge-red', d: 'M78.3 25.7 A40 40 0 0 1 90 54', fill: 'none', 'stroke-width': '9', 'stroke-linecap': 'round' }),
      needle,
      svgPart('circle', { class: 'motion-gauge-hub', cx: '50', cy: '54', r: '6' }),
    );
    holder.append(dial);
    const length = 2300;
    fly(holder, [
      { transform: 'translate(-50%, -50%) scale(0.3)', opacity: 0 },
      { transform: 'translate(-50%, -50%) scale(1.08)', opacity: 1, offset: 0.1 },
      { transform: 'translate(-50%, -50%) scale(1)', opacity: 1, offset: 0.16 },
      { transform: 'translate(-50%, -50%) scale(1)', opacity: 1, offset: 0.84 },
      { transform: 'translate(-50%, -80%) scale(0.7)', opacity: 0 },
    ], { duration: length, easing: 'ease-out' });
    needle.animate([
      { transform: 'rotate(-85deg)' },
      { transform: 'rotate(-85deg)', offset: 0.1 },
      { transform: 'rotate(70deg)', offset: 0.28, easing: 'ease-in' },
      { transform: 'rotate(56deg)', offset: 0.34 },
      { transform: 'rotate(74deg)', offset: 0.4 },
      { transform: 'rotate(-30deg)', offset: 0.62, easing: 'cubic-bezier(0.3, 1.5, 0.5, 1)' },
      { transform: 'rotate(-36deg)', offset: 0.75 },
      { transform: 'rotate(-34deg)' },
    ], { duration: length, fill: 'forwards' });
  }

  // settleEngine is the engine stopping: the truck sinks on its springs
  // and lets out one last breath.
  function settleEngine() {
    if (!motionAllowed() || !settled() || !visible(truckElement())) return;
    truckElement().animate([
      { transform: 'translateY(0) scaleY(1)' },
      { transform: 'translateY(3px) scaleY(0.97)', offset: 0.3 },
      { transform: 'translateY(-1px) scaleY(1.01)', offset: 0.65 },
      { transform: 'translateY(0) scaleY(1)' },
    ], { duration: 700, easing: 'ease-out' });
    const tailpipe = tailpipeSpot();
    for (let index = 0; index < 3; index++) {
      setTimeout(() => smokePuff(tailpipe, { size: 16, drift: 30, rise: 50, length: 1800 }), index * 160);
    }
  }

  // wheelie lifts the truck's nose and drops it back with a bounce, from its
  // back wheel, like it's excited to go.
  function wheelie(lift = 1) {
    const truck = truckElement();
    if (!motionAllowed() || !visible(truck)) return;
    const heading = truckHeading();
    const origin = heading > 0 ? '18% 92%' : '82% 92%';
    truck.animate([
      { transform: 'rotate(0)', transformOrigin: origin },
      { transform: `rotate(${-9 * lift * heading}deg)`, transformOrigin: origin, offset: 0.35, easing: 'ease-in' },
      { transform: `rotate(${1.5 * heading}deg)`, transformOrigin: origin, offset: 0.62 },
      { transform: `rotate(${-1.5 * heading}deg)`, transformOrigin: origin, offset: 0.8 },
      { transform: 'rotate(0)', transformOrigin: origin },
    ], { duration: 900, easing: 'ease-out' });
    setTimeout(() => {
      const wheel = heroSpot(heading > 0 ? 0.72 : 0.28, 0.88);
      for (let index = 0; index < 4; index++) puff(wheel.x, wheel.y, { driftX: 30 * heading * random(-1, 1), driftY: -12, size: 12 });
    }, 560);
  }

  // Pull to refresh: dragging the top of home down rears the truck up, and
  // letting go far enough checks on it, just like the refresh button.
  const pullToRefresh = 80;
  let pullStart = null;
  let pulledBy = 0;

  function canPull(event) {
    return !byId('home').hidden && scrollY <= 0 && event.touches.length === 1 &&
      !byId('home-hero').classList.contains('placing') &&
      !event.target.closest('input, textarea, select, .plate-place-card, .plate-card, .toast');
  }

  function startPull(event) {
    pullStart = motionAllowed() && canPull(event) ? event.touches[0].clientY : null;
    pulledBy = 0;
  }

  function followPull(event) {
    if (pullStart === null) return;
    pulledBy = Math.max(0, event.touches[0].clientY - pullStart);
    if (pulledBy < 4) return;
    const truck = truckElement();
    const heading = truckHeading();
    const lean = Math.min(1, pulledBy / pullToRefresh);
    truck.style.transformOrigin = heading > 0 ? '18% 92%' : '82% 92%';
    truck.style.rotate = (-8 * lean * heading).toFixed(2) + 'deg';
    byId('refresh').style.rotate = (lean * 300).toFixed(0) + 'deg';
  }

  function endPull() {
    if (pullStart === null) return;
    pullStart = null;
    const truck = truckElement();
    const leaned = parseFloat(truck.style.rotate) || 0;
    truck.style.rotate = '';
    truck.style.transformOrigin = '';
    byId('refresh').style.rotate = '';
    if (pulledBy < pullToRefresh) {
      if (leaned) truck.animate([{ rotate: leaned + 'deg' }, { rotate: '0deg' }], { duration: 300, easing: 'cubic-bezier(0.3, 1.5, 0.5, 1)' });
      return;
    }
    pulledRecently = performance.now();
    wheelie(1.2);
    smokePuff(tailpipeSpot(), { dark: true, size: 18 });
    byId('refresh').click();
  }

  let pulledRecently = 0;
  function onRefreshSpinning() {
    if (performance.now() - pulledRecently < 1000 || !settled()) return;
    wheelie(0.6);
  }

  // A trip opens out of its tile

  const tileHandoffLength = 800;
  let openedTile = null;

  function rememberTile(event) {
    const tile = event.target.closest('.trip-tile');
    if (!tile) return;
    openedTile = { tile, box: tile.getBoundingClientRect(), at: performance.now() };
  }

  // growFromTile makes the trip's map look like it grew out of the tile
  // that was tapped: a copy of the tile stretches to where the map is and
  // fades while the map grows from where the tile was.
  function growFromTile() {
    const handoff = openedTile;
    openedTile = null;
    if (!handoff || performance.now() - handoff.at > tileHandoffLength || !motionAllowed()) return;
    const view = byId('journey-map-view');
    if (!visible(view)) return;
    // The map's card clips it, so the card is what grows.
    const target = view.closest('.card') || view;
    const from = handoff.box;
    const to = target.getBoundingClientRect();
    const ghost = handoff.tile.cloneNode(true);
    ghost.classList.remove('new-trip');
    ghost.classList.add('motion-ghost');
    ghost.removeAttribute('id');
    if (layer.childElementCount >= maxPieces) return;
    Object.assign(ghost.style, { left: from.left + 'px', top: from.top + 'px', width: from.width + 'px', height: from.height + 'px' });
    layer.append(ghost);
    const length = 560;
    const easing = 'cubic-bezier(0.2, 0.8, 0.2, 1)';
    fly(ghost, [
      { transform: 'translate(0, 0) scale(1, 1)', opacity: 1 },
      { transform: `translate(${to.left - from.left}px, ${to.top - from.top}px) scale(${to.width / from.width}, ${to.height / from.height})`, opacity: 0 },
    ], { duration: length, easing });
    target.animate([
      { transform: `translate(${from.left - to.left}px, ${from.top - to.top}px) scale(${from.width / to.width}, ${from.height / to.height})`, opacity: 0.2, transformOrigin: '0 0' },
      { transform: 'none', opacity: 1, transformOrigin: '0 0' },
    ], { duration: length, easing });
  }

  // Going back from a trip, the list comes forward from behind.
  function comeForward(screen) {
    if (!motionAllowed()) return;
    screen.animate([
      { transform: 'scale(0.9)', opacity: 0 },
      { transform: 'none', opacity: 1 },
    ], { duration: 450, easing: 'cubic-bezier(0.2, 0.8, 0.2, 1)' });
  }

  // Presses

  // pressIn tips a button towards the finger as it goes down and lets it
  // spring back up when it's let go.
  function pressIn(event) {
    const button = event.target.closest('.tile, .pill-button, .primary, .secondary, .round, .trip-tile, .hold');
    if (!button || !motionAllowed() || button.disabled) return;
    const box = button.getBoundingClientRect();
    const across = ((event.clientX - box.left) / box.width - 0.5) * 2;
    const down = ((event.clientY - box.top) / box.height - 0.5) * 2;
    const steepness = 12 * Math.min(1, 140 / box.width);
    const pressed = `perspective(500px) rotateX(${(-down * steepness).toFixed(1)}deg) rotateY(${(across * steepness).toFixed(1)}deg) scale(0.93)`;
    const going = button.animate([{ transform: 'perspective(500px) scale(1)' }, { transform: pressed }],
      { duration: 110, easing: 'ease-out', fill: 'forwards' });
    const letGo = () => {
      removeEventListener('pointerup', letGo);
      removeEventListener('pointercancel', letGo);
      going.cancel();
      button.animate([
        { transform: pressed },
        { transform: 'perspective(500px) scale(1.06)', offset: 0.35 },
        { transform: 'perspective(500px) scale(0.98)', offset: 0.65 },
        { transform: 'perspective(500px) scale(1)' },
      ], { duration: 480, easing: 'ease-out' });
    };
    addEventListener('pointerup', letGo);
    addEventListener('pointercancel', letGo);
  }

  // Popups

  // greetToast gives each popup a little character as it drops in: good
  // news bounces its tick and trails sparkles, a problem shakes its head.
  function greetToast(tone) {
    const toasts = document.querySelectorAll('#toasts .toast:not(.leaving)');
    const toast = toasts[toasts.length - 1];
    if (!toast || !motionAllowed()) return;
    const icon = toast.querySelector('.toast-icon');
    if (tone === 'good') {
      icon?.animate([
        { transform: 'scale(0) rotate(-200deg)' },
        { transform: 'scale(1.5) rotate(15deg)', offset: 0.6 },
        { transform: 'scale(1) rotate(0)' },
      ], { duration: 650, delay: 120, easing: 'ease-out', fill: 'backwards' });
      sparkleAlong(toast);
    } else if (tone === 'problem') {
      toast.animate([
        { transform: 'translateX(0)' },
        { transform: 'translateX(-12px) rotate(-1deg)' },
        { transform: 'translateX(10px) rotate(1deg)' },
        { transform: 'translateX(-7px)' },
        { transform: 'translateX(4px)' },
        { transform: 'translateX(0)' },
      ], { duration: 520, delay: 420, easing: 'ease-out' });
      icon?.animate([
        { transform: 'rotate(0)' }, { transform: 'rotate(-18deg)' }, { transform: 'rotate(14deg)' }, { transform: 'rotate(0)' },
      ], { duration: 500, delay: 420 });
    } else {
      icon?.animate([{ transform: 'scale(0.4)' }, { transform: 'scale(1.25)', offset: 0.6 }, { transform: 'scale(1)' }],
        { duration: 500, delay: 120, fill: 'backwards' });
    }
  }

  function sparkleAlong(toast) {
    const box = toast.getBoundingClientRect();
    for (let index = 0; index < 12; index++) {
      const x = box.left + box.width * (index / 11);
      const y = box.bottom - random(0, 6);
      const star = spawn('motion-piece motion-sparkle', x, y, {});
      fly(star, [
        { transform: 'translate(-50%, -50%) scale(0) rotate(0)', opacity: 1 },
        { transform: `translate(-50%, ${random(-14, 10)}px) scale(${random(0.8, 1.3)}) rotate(90deg)`, opacity: 1, offset: 0.4 },
        { transform: `translate(-50%, ${random(10, 30)}px) scale(0) rotate(180deg)`, opacity: 0 },
      ], { duration: 800, delay: 200 + index * 35, easing: 'ease-out', fill: 'both' });
    }
  }

  // Numbers roll

  // rollDigits turns the odometer like a real one: each digit is a wheel
  // that spins to its number, the last ones spinning the most. It writes
  // the plain text back when it's done.
  const rollLength = 1300;
  function rollDigits(element, text) {
    const reels = decoration('motion-reels');
    const digits = text.replace(/\D/g, '').length;
    let digitIndex = 0;
    for (const character of text) {
      if (!/\d/.test(character)) {
        reels.append(document.createTextNode(character));
        continue;
      }
      digitIndex++;
      const fromEnd = digits - digitIndex;
      const stops = Math.min(3, fromEnd + 1) * 10 + Number(character);
      const reel = decoration('motion-reel');
      const strip = decoration('motion-reel-strip');
      strip.textContent = Array.from({ length: stops + 1 }, (_, stop) => stop % 10).join('\n');
      reel.append(strip);
      reels.append(reel);
      strip.animate([
        { transform: 'translateY(0)' },
        { transform: `translateY(${(-stops / (stops + 1)) * 100}%)` },
      ], { duration: rollLength - fromEnd * 60, delay: digitIndex * 30, easing: 'cubic-bezier(0.2, 0.7, 0.25, 1.03)', fill: 'both' });
    }
    const spoken = document.createElement('span');
    spoken.className = 'motion-reels-text';
    spoken.textContent = text;
    element.replaceChildren(spoken, reels);
    ownText.set(element, element.textContent);
    const startedRolling = performance.now();
    const putTextBack = (now) => {
      if (now - startedRolling < rollLength + 200) {
        countFrames.set(element, requestAnimationFrame(putTextBack));
        return;
      }
      if (ownText.get(element) !== element.textContent) return;
      ownText.set(element, text);
      element.textContent = text;
    };
    countFrames.set(element, requestAnimationFrame(putTextBack));
  }

  // The odometer's number usually arrives while home is still hidden, so
  // its wheels turn the first time it's seen instead.
  let odometerRolled = false;
  let odometerWatcher = null;
  function rollOdometerWhenSeen() {
    const odometer = byId('odometer');
    if (odometerRolled || !odometer || !motionAllowed()) return;
    odometerWatcher?.disconnect();
    const watcher = new IntersectionObserver((entries) => {
      const text = odometer.textContent;
      if (!entries.some((entry) => entry.isIntersecting) || !numberPattern.test(text)) return;
      watcher.disconnect();
      if (odometerRolled || !motionAllowed()) return;
      odometerRolled = true;
      rollDigits(odometer, text);
    });
    watcher.observe(odometer);
    odometerWatcher = watcher;
  }

  // Charts

  // The stats columns spring up one after another, oldest first.
  function staggerColumns(chart) {
    chart.querySelectorAll('.stats-column').forEach((column, index) => {
      column.style.animationDelay = Math.min(index * 45, 700) + 'ms';
    });
  }

  // Watching the page

  // classChanges pairs each class change with the value it changed to: the
  // next change's old value, or the class now.
  function classChanges(records) {
    const byElement = new Map();
    for (const record of records) {
      if (record.type !== 'attributes' || record.attributeName !== 'class') continue;
      if (!byElement.has(record.target)) byElement.set(record.target, []);
      byElement.get(record.target).push(record.oldValue || '');
    }
    const changes = [];
    for (const [element, oldValues] of byElement) {
      oldValues.forEach((oldValue, index) => {
        const newValue = index + 1 < oldValues.length ? oldValues[index + 1] : element.getAttribute('class') || '';
        changes.push({ element, before: oldValue.split(/\s+/), after: newValue.split(/\s+/) });
      });
    }
    return changes;
  }

  const gained = (change, name) => change.after.includes(name) && !change.before.includes(name);
  const lost = (change, name) => change.before.includes(name) && !change.after.includes(name);

  function onClassChange(change) {
    const { element } = change;
    if (element.id === 'home-hero') {
      if (gained(change, 'running')) rev();
      if (lost(change, 'running')) settleEngine();
      if (gained(change, 'running') || lost(change, 'running')) keepExhausting(element.classList.contains('running'));
      if (gained(change, 'flashing')) honk();
    } else if (element.id === 'start') {
      if (gained(change, 'holding') || lost(change, 'holding')) sparkWhileHeld(element.classList.contains('holding'));
    } else if (element.id === 'refresh') {
      if (gained(change, 'spinning')) onRefreshSpinning();
    } else if (element.classList.contains('tile-locate') && (gained(change, 'working') || lost(change, 'working'))) {
      sweepRadar(element.classList.contains('working'));
    } else if (element.matches('.tile, .pill-button') && gained(change, 'on')) {
      sparkFrom(element);
    } else if (element.id === 'tires-card') {
      if (gained(change, 'all-good') && settled()) sheenTires(element);
    } else if (element.classList.contains('notice')) {
      celebrate(element);
    }
  }

  // fitPlate drops the plate onto the truck with a little bounce when it's
  // drawn (put on or changed: plate.js only redraws then), so it looks fitted rather than printed on. It moves
  // the plate inside its mount, so the mount's angle stays.
  function fitPlate(mount) {
    const plate = mount.firstElementChild;
    if (!plate || !motionAllowed() || !settled()) return;
    plate.animate([
      { transform: 'translateY(-70%) scale(1.25)', opacity: 0 },
      { transform: 'translateY(6%) scale(0.96)', opacity: 1, offset: 0.55 },
      { transform: 'translateY(-2%) scale(1.02)', offset: 0.8 },
      { transform: 'none' },
    ], { duration: 700, easing: 'cubic-bezier(0.3, 0.7, 0.4, 1)' });
    const spot = centreOf(mount);
    setTimeout(() => burst(spot.x, spot.y, { count: 8, colors: ['var(--plate-ink)', 'var(--amber-line)'], speed: 70, size: 4, round: true, length: 600 }), 380);
  }

  // journeyOpen is whether the last screen was a trip, so going back to the
  // list can look like stepping back.
  let journeyOpen = false;

  function onShown(element) {
    if (element.id === 'home') {
      quietUntil = performance.now() + settleTime;
      journeyOpen = false;
      paintSky();
      driveTruckIn();
      rollOdometerWhenSeen();
    }
    if (element.id === 'truck-photo') driveTruckIn();
    if (element.id === 'trip-detail') {
      journeyOpen = true;
      growFromTile();
    }
    if (element.id === 'trips' && journeyOpen) {
      journeyOpen = false;
      comeForward(element);
    }
    if (element.id === 'trips') showSkeleton();
    if (element.id === 'tires-card') arriveTires(element);
    if (element.classList.contains('notice')) celebrate(element);
  }

  function onTextChange(element) {
    if (countsUp(element)) countUp(element);
    if (element.id === 'mood') popText(element);
    if (element.id === 'trips-status') showSkeleton();
    if (element.id === 'plate-mount' && !element.hidden) fitPlate(element);
    const chart = element.closest('.stats-chart');
    if (chart) staggerColumns(chart);
    const tripList = element.closest('#trip-list');
    if (tripList) staggerNewTrips(tripList);
    if (element.classList.contains('notice')) celebrate(element);
  }

  function watch(records) {
    for (const change of classChanges(records)) onClassChange(change);
    const textChanged = new Set();
    for (const record of records) {
      if (record.type === 'attributes' && record.attributeName === 'hidden') {
        if (record.target.hidden) celebrated.delete(record.target);
        else onShown(record.target);
      } else if (record.type === 'childList' || record.type === 'characterData') {
        const element = record.target.nodeType === 1 ? record.target : record.target.parentElement;
        if (element && element !== layer && !layer.contains(element)) textChanged.add(element);
      }
    }
    for (const element of textChanged) onTextChange(element);
    for (const record of records) {
      for (const added of record.addedNodes || []) {
        if (added.nodeType === 1 && added.classList.contains('toast-good')) {
          requestAnimationFrame(() => celebrateToast(added));
        }
      }
    }
  }

  function start() {
    document.body.append(layer);
    new MutationObserver(watch).observe(document.body, {
      subtree: true,
      childList: true,
      characterData: true,
      attributes: true,
      attributeFilter: ['class', 'hidden'],
      attributeOldValue: true,
    });
    document.addEventListener('pointerdown', ripple, { passive: true });
    document.addEventListener('pointerdown', pressIn, { passive: true });
    document.addEventListener('click', rememberTile, true);
    document.addEventListener('touchstart', startPull, { passive: true });
    document.addEventListener('touchmove', followPull, { passive: true });
    document.addEventListener('touchend', endPull, { passive: true });
    document.addEventListener('touchcancel', endPull, { passive: true });
    addEventListener('scroll', queueParallax, { passive: true });
    buildSky();
    byId('home-hero').addEventListener('pointermove', leanWithPointer, { passive: true });
    new ResizeObserver(placeOnTruck).observe(truckElement());
    document.addEventListener('ram:toast', onToast);
    document.addEventListener('click', revealTheme, true);
    psstFromLowTires();
    document.addEventListener('visibilitychange', () => {
      document.documentElement.classList.toggle('motion-paused', document.hidden);
    });
    for (const id of countUpIDs) {
      const element = byId(id);
      if (element) countUp(element);
    }
  }

  start();
})();
