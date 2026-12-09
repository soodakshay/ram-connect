'use strict';

// The battery watch in the "Under the hood" card: the 12-volt battery's
// charge over the last month, which way it's heading, and a plain note when
// it's low. The server saves a reading from each of the truck's reports, so
// GET /api/truck/battery never asks Ram for more. It's read each time
// app.js has read the truck (ram:truck), never on a timer of its own.
// Trouble just leaves it out, with no popup: nobody asked for it.

const batteryNotes = {
  low: 'Low enough that the truck may turn down vent or start. A drive will charge it.',
  watch: 'Dropping fast while it sits. A drive will charge it.',
};

// The sparkline's drawing area, in the SVG's own units.
const batterySparkWidth = 100;
const batterySparkHeight = 40;
const batterySparkPadding = 4;

// The chart always reaches up to full and down past the low line, so a
// small wobble doesn't look like a cliff.
const batteryChartTop = 100;
const batteryChartRoomBelowLow = 10;

let batteryAsking = 0;

document.addEventListener('ram:truck', (event) => {
  if (event.detail) loadBattery();
  else forgetBattery();
});

async function loadBattery() {
  const asking = ++batteryAsking;
  const result = await api('GET', '/api/truck/battery');
  if (asking !== batteryAsking) return;
  if (result.ok) renderBattery(result.data);
  else if (result.error !== 'aborted') forgetBattery();
}

function forgetBattery() {
  batteryAsking++;
  byId('battery-watch').hidden = true;
}

function renderBattery(report) {
  const charged = (report.readings || []).filter((reading) => reading.charge !== undefined);
  const health = report.health || null;
  const watch = byId('battery-watch');
  watch.hidden = charged.length === 0 && !health;
  if (watch.hidden) return;

  watch.className = 'battery-watch ' + (report.level || '') + (health ? ' weakening' : '');
  byId('battery-since').textContent = charged.length ? 'Battery since ' + batteryDay(charged[0].reportedAt) : '';
  byId('battery-trend').textContent = charged.length ? batteryTrendText(report) : '';
  if (charged.length) renderBatterySpark(charged, report.lowChargeBelow);
  else hideBatterySpark();

  const note = byId('battery-note');
  note.textContent = batteryNoteText(report, health);
  note.hidden = !note.textContent;
}

function hideBatterySpark() {
  byId('battery-spark').toggleAttribute('hidden', true);
  byId('battery-legend').hidden = true;
}

// The note says both what the charge is doing and what the voltage
// forecast sees, when either has something to say.
function batteryNoteText(report, health) {
  const parts = [];
  if (batteryNotes[report.level]) parts.push(batteryNotes[report.level]);
  if (health && health.note) parts.push(health.note);
  return parts.join(' ');
}

function batteryTrendText(report) {
  if (report.chargePerDay === undefined) return 'Not enough readings yet for a trend';
  const perDay = Math.abs(report.chargePerDay);
  if (report.trend === 'falling') return 'Falling about ' + perDay + '% a day';
  if (report.trend === 'rising') return 'Charging up, about ' + perDay + '% a day';
  return 'Steady';
}

// renderBatterySpark draws the charge over time, with a dashed line where
// the server calls it low and a dot on the latest reading.
function renderBatterySpark(charged, lowChargeBelow) {
  const spark = byId('battery-spark');
  const bottom = Math.min(lowChargeBelow - batteryChartRoomBelowLow, ...charged.map((reading) => reading.charge));
  const scale = batterySparkScale(charged, bottom);
  const points = charged.map((reading) => scale.x(reading.reportedAt) + ' ' + scale.y(reading.charge));
  const lowLineY = scale.y(lowChargeBelow);

  byId('battery-spark-label').textContent = batterySparkLabel(charged);
  spark.replaceChildren(byId('battery-spark-label'),
    batterySvg('path', 'battery-low-line', 'M0 ' + lowLineY + ' H' + batterySparkWidth),
    batterySvg('path', 'battery-line', 'M' + points.join(' L')),
    batterySvg('path', 'battery-dot', 'M' + points[points.length - 1] + ' h0'));
  spark.toggleAttribute('hidden', charged.length < 2);
  byId('battery-legend-text').textContent = 'Low below ' + lowChargeBelow + '%';
  byId('battery-legend').hidden = charged.length < 2;
}

// batterySparkScale places time across, from the first reading to the
// last, and charge up, from bottom to full.
function batterySparkScale(charged, bottom) {
  const firstTime = Date.parse(charged[0].reportedAt);
  const timeSpan = Math.max(Date.parse(charged[charged.length - 1].reportedAt) - firstTime, 1);
  const drawWidth = batterySparkWidth - 2 * batterySparkPadding;
  const drawHeight = batterySparkHeight - 2 * batterySparkPadding;
  return {
    x: (isoTime) => batterySparkPadding + drawWidth * (Date.parse(isoTime) - firstTime) / timeSpan,
    y: (charge) => batterySparkPadding + drawHeight * (batteryChartTop - charge) / (batteryChartTop - bottom),
  };
}

function batterySvg(tag, className, path) {
  const element = document.createElementNS('http://www.w3.org/2000/svg', tag);
  element.setAttribute('class', className);
  element.setAttribute('d', path);
  return element;
}

function batterySparkLabel(charged) {
  const first = charged[0];
  const latest = charged[charged.length - 1];
  return 'Battery charge from ' + Math.round(first.charge) + '% on ' + batteryDay(first.reportedAt)
    + ' to ' + Math.round(latest.charge) + '% on ' + batteryDay(latest.reportedAt)
    + ', ' + charged.length + ' readings';
}

function batteryDay(isoTime) {
  return new Date(isoTime).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
}
