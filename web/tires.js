'use strict';

// The Tires card: the truck from above, with each tire's pressure beside
// its wheel. It redraws whenever app.js has read the truck (the ram:truck
// event) and changes text and classes in place, so a refresh only stirs up
// what actually changed. Nothing here moves; motion.js and motion.css do.
(() => {
  const tireNames = {
    frontLeft: 'Front left',
    frontRight: 'Front right',
    rearLeft: 'Rear left',
    rearRight: 'Rear right',
  };
  const positions = Object.keys(tireNames);
  // A tire this far from the others' average is worth a word, even when
  // the truck itself isn't warning about it.
  const noticeableSpreadPSI = 3;

  document.addEventListener('ram:truck', (event) => renderTiresCard(event.detail));

  function renderTiresCard(loadedTruck) {
    const status = loadedTruck && loadedTruck.status;
    const tires = (status && status.tires) || [];
    const trailerTires = (status && status.trailerTires) || [];
    const card = byId('tires-card');
    card.hidden = tires.length === 0 && trailerTires.length === 0;
    if (card.hidden) {
      forgetTires();
      return;
    }

    const worrying = tires.filter(isWorried);
    const unread = positions.filter((position) => !readingFor(tires, position));
    card.classList.toggle('all-good', worrying.length === 0 && unread.length === 0);
    card.classList.toggle('has-worry', worrying.length > 0);
    setText(byId('tires-when'), reportedText(status.health));
    setText(byId('tires-text'), summaryText(worrying, unread));
    byId('tires-text').hidden = tires.length === 0;
    document.querySelector('.tires-stage').hidden = tires.length === 0;
    for (const position of positions) {
      renderTire(position, tires.find((tire) => tire.position === position));
    }
    const spread = spreadText(tires);
    setText(byId('tires-spread'), spread);
    byId('tires-spread').hidden = spread === '';
  }

  // forgetTires clears the readings on sign-out, so the next truck's
  // numbers count up from nothing instead of from the last ones.
  function forgetTires() {
    for (const position of positions) renderTire(position, null);
  }

  function renderTire(position, tire) {
    const label = byId('tire-' + position);
    const spot = document.querySelector('.tire-spot-' + position);
    const psi = tire ? psiOf(tire.pressure) : null;
    const worried = Boolean(tire) && isWorried(tire);
    const unknown = !tire || !tire.pressure;

    setText(label.querySelector('.tire-psi'), readingText(tire, psi));
    label.querySelector('.tire-unit').hidden = psi === null;
    const state = label.querySelector('.tire-state');
    setText(state, tire ? stateWord(tire) : '');
    state.hidden = state.textContent === '';

    for (const element of [label, spot]) {
      element.classList.toggle('worried', worried);
      element.classList.toggle('unknown', unknown);
    }
  }

  // readingFor is the tire at a position when Ram gave its pressure.
  function readingFor(tires, position) {
    return tires.find((tire) => tire.position === position && tire.pressure);
  }

  // A tire is worth a look when the truck warns about it or its sensor
  // says anything but the usual NORMAL.
  function isWorried(tire) {
    return tire.warning || Boolean(tire.status && tire.status.toUpperCase() !== 'NORMAL');
  }

  // psiOf turns Ram's reading into whole psi (Ram reports kPa), or null
  // when there's no reading in a unit we know.
  function psiOf(pressure) {
    if (!pressure) return null;
    const unit = pressure.unit.toLowerCase();
    if (unit === 'kpa') return Math.round(pressure.value / kilopascalsPerPSI);
    if (unit === 'psi') return Math.round(pressure.value);
    return null;
  }

  function readingText(tire, psi) {
    if (psi !== null) return String(psi);
    return tire && tire.pressure ? pressureText(tire.pressure) : '–';
  }

  // stateWord is the short label under a tire that needs a look: the
  // sensor's own word, or "check" when only the warning is on.
  function stateWord(tire) {
    if (tire.status && tire.status.toUpperCase() !== 'NORMAL') return tire.status.toLowerCase();
    return tire.warning ? 'check' : '';
  }

  // summaryText puts a tire that needs a look first; a missing reading
  // isn't good news, so "all good" needs all four.
  function summaryText(worrying, unread) {
    if (worrying.length > 0) return 'Check the ' + inWords(worrying.map((tire) => tireNames[tire.position].toLowerCase()));
    if (unread.length === positions.length) return "No pressures in the truck's last report";
    if (unread.length > 0) return 'No reading for the ' + inWords(unread.map((position) => tireNames[position].toLowerCase()));
    return 'All four tires look good';
  }

  function inWords(names) {
    if (names.length < 2) return names.join('');
    return names.slice(0, -1).join(', ') + ' and ' + names[names.length - 1];
  }

  // spreadText names the tire furthest from the others' average, when it's
  // far enough to matter. It needs three readings to have an average.
  function spreadText(tires) {
    const readings = tires
      .map((tire) => ({ position: tire.position, psi: psiOf(tire.pressure) }))
      .filter((reading) => reading.psi !== null);
    if (readings.length < 3) return '';

    let furthest = null;
    for (const reading of readings) {
      const difference = reading.psi - averageOfOthers(readings, reading);
      if (!furthest || Math.abs(difference) > Math.abs(furthest.difference)) furthest = { reading, difference };
    }
    const apart = Math.round(Math.abs(furthest.difference));
    if (apart < noticeableSpreadPSI) return '';
    const direction = furthest.difference < 0 ? 'lower' : 'higher';
    return tireNames[furthest.reading.position] + ' is ' + apart + ' psi ' + direction + ' than the others';
  }

  function averageOfOthers(readings, left) {
    const others = readings.filter((reading) => reading !== left);
    return others.reduce((sum, reading) => sum + reading.psi, 0) / others.length;
  }

  // The pressures are from the truck's last full report, the same one as
  // "Under the hood", which can be hours old.
  function reportedText(health) {
    return health && health.reportedAt ? 'Reported ' + timeAgo(health.reportedAt) : '';
  }

  // setText leaves an element alone when its text is already right, so
  // motion.js only sees real changes.
  function setText(element, text) {
    if (element.textContent !== text) element.textContent = text;
  }
})();
