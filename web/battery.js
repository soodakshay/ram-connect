'use strict';

// The 12-volt battery: a home card with the charge, voltage, which way it's
// heading and the month's sparkline, and the Battery screen with a charge
// graph over a week to six months, the voltage, and what the readings add
// up to. The server saves a reading from each of the truck's reports, so
// GET /api/truck/battery never asks Ram for more. The card is read each
// time app.js has read the truck (ram:truck), never on a timer of its own;
// trouble just leaves the sparkline out, with no popup, since nobody asked.
// Uses app.js's api, byId, element, show, timeAgo, clockText, dayText and
// messageFor. It sits in a function so its names can't clash with the
// other scripts'.
(() => {
  const levelNotes = {
    low: 'Low enough that the truck may turn down vent or start. A drive will charge it.',
    watch: 'Dropping fast while it sits. A drive will charge it.',
  };
  const levelChips = { ok: 'Fine', watch: 'Worth watching', low: 'Low' };
  const voltWords = {
    charging: 'charging', full: 'full at rest', good: 'good at rest', fair: 'getting low', low: 'low',
  };

  // The home card's month is always 30 days; the screen remembers its pick
  // while the app is open.
  const homeDays = 30;
  let screenDays = homeDays;
  let homeReport = null;
  let screenReport = null;
  let truckHealth = null;
  let homeAsking = 0;
  let screenAsking = 0;

  // Readings further apart than this aren't joined on the graph: the truck
  // may have done anything in between.
  const gapNotJoined = 3 * 24 * 60 * 60 * 1000;

  // The sparkline's drawing area, in the SVG's own units.
  const spark = { width: 100, height: 40, padding: 4 };

  // The big charts' drawing area: room on the left for the scale and below
  // for the dates.
  const chart = { width: 320, height: 170, left: 34, right: 10, top: 10, bottom: 24 };

  // The healthy resting band and where the voltage is called low.
  const restingBand = { from: 12.4, to: 12.7 };
  const lowVoltsBelow = 12.2;

  function setUpBattery() {
    document.addEventListener('ram:truck', (event) => {
      if (event.detail) {
        truckHealth = (event.detail.status || {}).health || null;
        renderCardHead();
        loadHome();
      } else {
        forgetBattery();
      }
    });
    byId('battery-open').addEventListener('click', openBattery);
    byId('battery-back').addEventListener('click', closeBattery);
    byId('battery-range').addEventListener('click', pickRange);
    byId('battery-chart').addEventListener('pointerdown', readOut);
    byId('battery-chart').addEventListener('pointermove', (event) => { if (event.buttons) readOut(event); });
  }

  function forgetBattery() {
    homeAsking++;
    screenAsking++;
    homeReport = null;
    screenReport = null;
    truckHealth = null;
    byId('battery-card').hidden = true;
  }

  async function fetchBattery(days) {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    return api('GET', '/api/truck/battery?days=' + days + '&zone=' + encodeURIComponent(zone));
  }

  async function loadHome() {
    const asking = ++homeAsking;
    const result = await fetchBattery(homeDays);
    if (asking !== homeAsking) return;
    homeReport = result.ok ? normalised(result.data) : null;
    renderCard();
  }

  // Go sends an empty list as null, so the list is made a list here.
  function normalised(data) {
    const safe = data || {};
    return { ...safe, readings: safe.readings || [], insights: safe.insights || null };
  }

  function charged(report) {
    return report.readings.filter((reading) => typeof reading.charge === 'number');
  }

  function withVolts(report) {
    return report.readings.filter((reading) => typeof reading.volts === 'number');
  }

  // Words and numbers

  function percentText(charge) {
    return Math.round(charge) + '%';
  }

  function voltsText(volts) {
    return volts.toFixed(1) + ' V';
  }

  function dateText(isoTime) {
    return new Date(isoTime).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
  }

  function momentText(isoTime) {
    const moment = new Date(isoTime);
    return dayText(moment) + ', ' + clockText(moment);
  }

  function trendText(report) {
    if (typeof report.chargePerDay !== 'number') return 'Not enough readings yet for a trend';
    const perDay = Math.abs(report.chargePerDay);
    if (report.trend === 'falling') return 'Falling about ' + perDay + '% a day';
    if (report.trend === 'rising') return 'Charging up, about ' + perDay + '% a day';
    return 'Steady';
  }

  // The note says both what the charge is doing and what the voltage
  // forecast sees, when either has something to say.
  function noteText(report) {
    const parts = [];
    if (levelNotes[report.level]) parts.push(levelNotes[report.level]);
    if (report.health && report.health.note) parts.push(report.health.note);
    return parts.join(' ');
  }

  function setNote(id, text) {
    byId(id).textContent = text;
    byId(id).hidden = !text;
  }

  // The home card

  // The newest charge and voltage: the saved report's when there is one,
  // else straight from the truck's health, so the card shows at once.
  function newestReading() {
    const latest = homeReport && homeReport.latest;
    if (latest) return latest;
    if (!truckHealth || (truckHealth.batteryCharge === undefined && truckHealth.batteryVolts === undefined)) return null;
    return { reportedAt: truckHealth.reportedAt, charge: truckHealth.batteryCharge, volts: truckHealth.batteryVolts };
  }

  function renderCardHead() {
    const reading = newestReading();
    byId('battery-card').hidden = !reading;
    if (!reading) return;
    byId('battery-charge').textContent = typeof reading.charge === 'number' ? percentText(reading.charge) : voltsText(reading.volts);
    byId('battery-volts').textContent = typeof reading.charge === 'number' && typeof reading.volts === 'number'
      ? voltsText(reading.volts) : '';
    const level = homeReport ? homeReport.level || '' : '';
    byId('battery-card').className = 'card battery-card home-battery ' + level
      + (homeReport && homeReport.health ? ' weakening' : '');
  }

  function renderCard() {
    renderCardHead();
    if (byId('battery-card').hidden) return;
    const points = homeReport ? charged(homeReport) : [];
    byId('battery-trend').textContent = points.length ? trendText(homeReport) : '';
    if (points.length >= 2) drawSpark(points, homeReport.lowChargeBelow);
    byId('battery-spark').toggleAttribute('hidden', points.length < 2);
    setNote('battery-note', homeReport ? noteText(homeReport) : '');
  }

  // drawSpark draws the month's charge, with a dashed line where the server
  // calls it low and a dot on the latest reading.
  function drawSpark(points, lowChargeBelow) {
    const bottom = Math.min(lowChargeBelow - 10, ...points.map((reading) => reading.charge));
    const area = { left: spark.padding, right: spark.width - spark.padding, top: spark.padding, bottom: spark.height - spark.padding };
    const scale = scaleFor(points, area, { low: bottom, high: 100 });
    const line = linePath(points, scale, (reading) => reading.charge);
    const last = points[points.length - 1];
    byId('battery-spark-label').textContent = sparkLabel(points);
    byId('battery-spark').replaceChildren(byId('battery-spark-label'),
      svg('path', { class: 'battery-low-line', d: 'M0 ' + scale.y(lowChargeBelow) + ' H' + spark.width }),
      svg('path', { class: 'battery-line', d: line }),
      svg('path', { class: 'battery-dot', d: 'M' + scale.x(last.reportedAt) + ' ' + scale.y(last.charge) + ' h0' }));
  }

  function sparkLabel(points) {
    const first = points[0];
    const latest = points[points.length - 1];
    return 'Battery charge from ' + percentText(first.charge) + ' on ' + dateText(first.reportedAt)
      + ' to ' + percentText(latest.charge) + ' on ' + dateText(latest.reportedAt) + ', ' + points.length + ' readings';
  }

  // Drawing

  function svg(tag, attributes, text) {
    const node = document.createElementNS('http://www.w3.org/2000/svg', tag);
    for (const [name, value] of Object.entries(attributes)) node.setAttribute(name, value);
    if (text !== undefined) node.textContent = text;
    return node;
  }

  // scaleFor places time across, from the first reading to the last (or
  // over the stretch shown), and the value up, from low to high.
  function scaleFor(points, area, range, span) {
    const firstTime = span ? span.from : Date.parse(points[0].reportedAt);
    const lastTime = span ? span.to : Date.parse(points[points.length - 1].reportedAt);
    const timeSpan = Math.max(lastTime - firstTime, 1);
    const round = (value) => Math.round(value * 10) / 10;
    return {
      x: (isoTime) => round(area.left + (area.right - area.left) * (Date.parse(isoTime) - firstTime) / timeSpan),
      y: (value) => round(area.top + (area.bottom - area.top) * (range.high - value) / (range.high - range.low)),
      time: (x) => firstTime + timeSpan * (x - area.left) / (area.right - area.left),
    };
  }

  // linePath joins the readings, lifting the pen over long gaps.
  function linePath(points, scale, value) {
    return points.map((reading, index) => {
      const joined = index > 0 && Date.parse(reading.reportedAt) - Date.parse(points[index - 1].reportedAt) <= gapNotJoined;
      return (joined ? 'L' : 'M') + scale.x(reading.reportedAt) + ' ' + scale.y(value(reading));
    }).join(' ');
  }

  // The Battery screen

  function openBattery() {
    show('battery');
    scrollTo(0, 0);
    markRange();
    if (screenReport) renderScreen();
    else if (homeReport && screenDays === homeDays) {
      screenReport = homeReport;
      renderScreen();
    } else {
      setStatus('Getting the battery readings…');
    }
    loadScreen();
  }

  function closeBattery() {
    show('home');
    scrollTo(0, 0);
  }

  function setStatus(text) {
    byId('battery-status').textContent = text || '';
    byId('battery-status').hidden = !text;
  }

  function pickRange(event) {
    const button = event.target.closest('[data-days]');
    if (!button) return;
    screenDays = Number(button.dataset.days);
    markRange();
    loadScreen();
  }

  function markRange() {
    for (const button of byId('battery-range').querySelectorAll('[data-days]')) {
      button.setAttribute('aria-checked', String(Number(button.dataset.days) === screenDays));
    }
  }

  async function loadScreen() {
    const asking = ++screenAsking;
    const days = screenDays;
    const result = await fetchBattery(days);
    if (asking !== screenAsking) return;
    if (!result.ok) {
      if (result.error !== 'aborted') setStatus(messageFor(result.error));
      return;
    }
    screenReport = normalised(result.data);
    if (days === homeDays) {
      homeReport = screenReport;
      renderCard();
    }
    renderScreen();
  }

  function renderScreen() {
    const report = screenReport;
    const points = charged(report);
    setStatus(report.readings.length ? '' : 'No readings in this stretch yet. Each time the app checks on the truck, it saves one.');
    renderNow(report);
    byId('battery-charts').hidden = !report.readings.length;
    if (points.length) drawChargeChart(points, report);
    else clearChart('battery-chart', 'battery-chart-label');
    byId('battery-readout').textContent = points.length > 1 ? 'Tap the graph for a reading' : '';
    byId('battery-legend-text').textContent = 'Low below ' + report.lowChargeBelow + '%';
    const voltPoints = withVolts(report);
    byId('battery-volts-card').hidden = voltPoints.length < 2;
    if (voltPoints.length >= 2) drawVoltsChart(voltPoints, report);
    byId('battery-insights').replaceChildren(...insightTiles(report));
  }

  function renderNow(report) {
    const latest = report.latest || newestReading();
    byId('battery-now').hidden = !latest;
    if (!latest) return;
    byId('battery-now-charge').textContent = typeof latest.charge === 'number' ? percentText(latest.charge) : voltsText(latest.volts);
    const chip = byId('battery-now-chip');
    chip.textContent = levelChips[report.level] || '';
    chip.hidden = !chip.textContent;
    chip.className = 'battery-chip ' + (report.level || '');
    byId('battery-now-detail').textContent = nowDetail(report, latest);
    setNote('battery-now-note', noteText(report));
  }

  function nowDetail(report, latest) {
    const parts = [];
    const volts = report.insights && report.insights.volts;
    if (typeof latest.volts === 'number') {
      const band = volts && volts.reportedAt === latest.reportedAt ? ' (' + voltWords[volts.state] + ')' : '';
      parts.push(voltsText(latest.volts) + band);
    }
    if (charged(report).length) parts.push(trendText(report));
    if (latest.reportedAt) parts.push('Reported ' + timeAgo(latest.reportedAt));
    return parts.join(' · ');
  }

  function clearChart(chartId, labelId) {
    byId(chartId).replaceChildren(byId(labelId));
  }

  // The stretch shown runs from the days picked back to now, so a quiet
  // week shows as a gap rather than a stretched line.
  function shownSpan(report) {
    const to = Date.now();
    return { from: to - report.days * 24 * 60 * 60 * 1000, to };
  }

  function chartArea() {
    return { left: chart.left, right: chart.width - chart.right, top: chart.top, bottom: chart.height - chart.bottom };
  }

  function drawChargeChart(points, report) {
    const area = chartArea();
    const lowest = Math.min(...points.map((reading) => reading.charge));
    const range = { low: Math.max(0, Math.floor(Math.min(lowest, report.lowChargeBelow - 10) / 10) * 10), high: 100 };
    const scale = scaleFor(points, area, range, shownSpan(report));
    const value = (reading) => reading.charge;
    const line = linePath(points, scale, value);
    const lowY = scale.y(report.lowChargeBelow);

    byId('battery-chart-label').textContent = chargeLabel(points, report);
    byId('battery-chart').replaceChildren(byId('battery-chart-label'),
      ...gridLines(scale, area, stepsBetween(range, 10, 5), (step) => step + '%'),
      ...dateTicks(scale, area, report),
      svg('rect', { class: 'battery-low-zone', x: area.left, y: lowY, width: area.right - area.left, height: Math.max(0, area.bottom - lowY) }),
      svg('path', { class: 'battery-low-line', d: 'M' + area.left + ' ' + lowY + ' H' + area.right }),
      svg('path', { class: 'battery-area', d: areaPath(points, scale, value, area.bottom) }),
      svg('path', { class: 'battery-line', d: line }),
      ...points.map((reading) => readingDot(reading, scale, value, reading.charge < report.lowChargeBelow)),
      svg('path', { id: 'battery-marker-line', class: 'battery-marker-line', d: '' }),
      svg('path', { id: 'battery-marker-dot', class: 'battery-marker-dot', d: '' }));
    chargeChartPoints = { points, scale };
  }

  // The scale's steps: every `every` from low to high, thinned to at most
  // `most` lines.
  function stepsBetween(range, every, most) {
    let step = every;
    while ((range.high - range.low) / step > most) step *= 2;
    const steps = [];
    for (let value = Math.ceil(range.low / step) * step; value <= range.high + 1e-9; value += step) {
      steps.push(Math.round(value * 100) / 100);
    }
    return steps;
  }

  function gridLines(scale, area, steps, label) {
    return steps.flatMap((step) => [
      svg('path', { class: 'battery-grid', d: 'M' + area.left + ' ' + scale.y(step) + ' H' + area.right }),
      svg('text', { class: 'battery-axis', x: area.left - 6, y: scale.y(step) + 3.5, 'text-anchor': 'end' }, label(step)),
    ]);
  }

  // Four dates along the bottom, from the start of the stretch to today.
  function dateTicks(scale, area, report) {
    const span = shownSpan(report);
    const ticks = [];
    for (let index = 0; index <= 3; index++) {
      const time = new Date(span.from + (span.to - span.from) * index / 3).toISOString();
      const anchor = index === 0 ? 'start' : index === 3 ? 'end' : 'middle';
      ticks.push(svg('text', { class: 'battery-axis', x: scale.x(time), y: chart.height - 6, 'text-anchor': anchor }, dateText(time)));
    }
    return ticks;
  }

  // areaPath fills under each joined run of the line, down to the bottom.
  function areaPath(points, scale, value, bottom) {
    const runs = [];
    let run = [];
    points.forEach((reading, index) => {
      if (index > 0 && Date.parse(reading.reportedAt) - Date.parse(points[index - 1].reportedAt) > gapNotJoined) {
        runs.push(run);
        run = [];
      }
      run.push(reading);
    });
    runs.push(run);
    return runs.filter((part) => part.length > 1).map((part) => {
      const top = part.map((reading) => scale.x(reading.reportedAt) + ' ' + scale.y(value(reading))).join(' L');
      return 'M' + scale.x(part[0].reportedAt) + ' ' + bottom + ' L' + top + ' L' + scale.x(part[part.length - 1].reportedAt) + ' ' + bottom + ' Z';
    }).join(' ');
  }

  function readingDot(reading, scale, value, low) {
    return svg('path', {
      class: 'battery-point' + (low ? ' low' : ''),
      d: 'M' + scale.x(reading.reportedAt) + ' ' + scale.y(value(reading)) + ' h0',
    });
  }

  function chargeLabel(points, report) {
    const insights = report.insights || {};
    let text = 'Battery charge over the last ' + report.days + ' days, ' + points.length + ' readings';
    if (insights.lowest) text += ', lowest ' + percentText(insights.lowest.charge) + ' on ' + dateText(insights.lowest.reportedAt);
    if (insights.highest) text += ', highest ' + percentText(insights.highest.charge) + ' on ' + dateText(insights.highest.reportedAt);
    return text;
  }

  function drawVoltsChart(points, report) {
    const area = chartArea();
    const volts = points.map((reading) => reading.volts);
    const range = {
      low: Math.min(12, Math.floor(Math.min(...volts) * 5) / 5),
      high: Math.max(13, Math.ceil(Math.max(...volts) * 5) / 5),
    };
    const scale = scaleFor(points, area, range, shownSpan(report));
    const value = (reading) => reading.volts;
    byId('battery-volts-label').textContent = 'Battery voltage over the last ' + report.days + ' days, from '
      + voltsText(points[0].volts) + ' to ' + voltsText(points[points.length - 1].volts) + ', ' + points.length + ' readings';
    byId('battery-volts-chart').replaceChildren(byId('battery-volts-label'),
      ...gridLines(scale, area, stepsBetween(range, 0.2, 5), (step) => step.toFixed(1)),
      ...dateTicks(scale, area, report),
      svg('rect', {
        class: 'battery-band', x: area.left, y: scale.y(restingBand.to),
        width: area.right - area.left, height: scale.y(restingBand.from) - scale.y(restingBand.to),
      }),
      svg('path', { class: 'battery-low-line', d: 'M' + area.left + ' ' + scale.y(lowVoltsBelow) + ' H' + area.right }),
      svg('path', { class: 'battery-line battery-volts-line', d: linePath(points, scale, value) }),
      ...points.map((reading) => readingDot(reading, scale, value, reading.volts < lowVoltsBelow)));
  }

  // Tapping or dragging on the charge graph shows the nearest reading.
  let chargeChartPoints = null;

  function readOut(event) {
    if (!chargeChartPoints || chargeChartPoints.points.length < 2) return;
    const box = byId('battery-chart').getBoundingClientRect();
    const time = chargeChartPoints.scale.time((event.clientX - box.left) * chart.width / box.width);
    const nearest = chargeChartPoints.points.reduce((best, reading) =>
      Math.abs(Date.parse(reading.reportedAt) - time) < Math.abs(Date.parse(best.reportedAt) - time) ? reading : best);
    const { scale } = chargeChartPoints;
    const x = scale.x(nearest.reportedAt);
    byId('battery-marker-line').setAttribute('d', 'M' + x + ' ' + chart.top + ' V' + (chart.height - chart.bottom));
    byId('battery-marker-dot').setAttribute('d', 'M' + x + ' ' + scale.y(nearest.charge) + ' h0');
    const parts = [momentText(nearest.reportedAt), percentText(nearest.charge)];
    if (typeof nearest.volts === 'number') parts.push(voltsText(nearest.volts));
    byId('battery-readout').textContent = parts.join(' · ');
  }

  // The insights

  function insightTiles(report) {
    const insights = report.insights;
    if (!insights || insights.averageCharge === undefined) return [];
    const tiles = [
      tile('Lowest', percentText(insights.lowest.charge), momentText(insights.lowest.reportedAt), insights.lowest.charge < report.lowChargeBelow ? 'low' : ''),
      tile('Highest', percentText(insights.highest.charge), momentText(insights.highest.reportedAt)),
      tile('Average', percentText(insights.averageCharge), charged(report).length + ' readings'),
      tile('Under ' + report.lowChargeBelow + '%', insights.daysBelowLow + (insights.daysBelowLow === 1 ? ' day' : ' days'),
        'of ' + insights.daysRecorded + ' with a reading', insights.daysBelowLow ? 'low' : ''),
    ];
    if (typeof insights.parkedDrainPerDay === 'number') {
      tiles.push(tile('While parked', drainText(insights.parkedDrainPerDay), 'lost a day, typically', insights.parkedDrainPerDay >= 3 ? 'watch' : ''));
    }
    tiles.push(rechargeTile(insights));
    if (typeof insights.daysToLow === 'number') {
      tiles.push(tile('At this pace', insights.daysToLow + (insights.daysToLow === 1 ? ' day' : ' days'),
        'until it reaches ' + report.lowChargeBelow + '%, if it just sits', insights.daysToLow <= 7 ? 'watch' : ''));
    }
    return tiles;
  }

  function drainText(perDay) {
    return perDay === 0 ? 'None' : perDay.toFixed(1) + '%';
  }

  function rechargeTile(insights) {
    const last = insights.lastRecharge;
    if (!last) return tile('Top-ups', 'None', 'no rise of 5% or more');
    const detail = 'last ' + dateText(last.reportedAt) + ': ' + percentText(last.from) + ' → ' + percentText(last.to);
    return tile('Top-ups', String(insights.recharges), detail);
  }

  function tile(label, value, detail, tone) {
    const box = element('div', 'card battery-insight' + (tone ? ' ' + tone : ''));
    box.append(element('p', 'muted battery-insight-label', label), element('p', 'battery-insight-value', value),
      element('p', 'muted battery-insight-detail', detail));
    return box;
  }

  setUpBattery();
})();
