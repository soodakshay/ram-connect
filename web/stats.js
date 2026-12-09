'use strict';

// Driving stats at the top of All trips, from the trips the server has
// saved. It reloads when the trips screen opens and, a little behind, as
// the list walks further back and more trips get saved. Everything sits
// inside one function, since scripts share their top-level names and
// app.js has some of the same ones (economyText).
(() => {
  const statsRefreshGap = 15 * 1000;
  const svgNamespace = 'http://www.w3.org/2000/svg';
  const chartHeight = 150;
  const chartTop = 18;
  const chartBottom = 22;
  const chartLeft = 34;
  const widestColumn = 24;

  let tripStats = null;
  let statsPeriod = 'week';
  let statsLoading = null;
  let statsRefreshTimer = 0;
  let statsLastLoaded = 0;

  function setUpStats() {
    setUpRecap();
    for (const button of document.querySelectorAll('.stats-switch button')) {
      button.addEventListener('click', () => choosePeriod(button.dataset.period));
    }
    new MutationObserver(() => { if (!byId('trips').hidden) loadStats(); })
      .observe(byId('trips'), { attributes: true, attributeFilter: ['hidden'] });
    new MutationObserver(refreshStatsSoon).observe(byId('trip-list'), { childList: true, subtree: true });
    new ResizeObserver(() => { if (tripStats) drawStatsChart(); }).observe(byId('stats-plot'));
  }

  // setUpRecap builds the "This month" card in front of the driving stats,
  // since index.html has no room for it here.
  function setUpRecap() {
    const card = element('section', 'month-recap');
    card.id = 'month-recap';
    card.setAttribute('aria-labelledby', 'recap-title');
    card.hidden = true;
    const head = element('div', 'stats-head');
    const title = element('h2', 'stats-title', 'This month');
    title.id = 'recap-title';
    const month = element('span', 'recap-month muted');
    month.id = 'recap-month';
    head.append(title, month);
    const distance = element('p', 'recap-distance');
    distance.id = 'recap-distance';
    const facts = element('p', 'recap-facts');
    facts.id = 'recap-facts';
    const compare = element('ul', 'recap-compare');
    compare.id = 'recap-compare';
    card.append(head, distance, facts, compare);
    byId('drive-stats').before(card);
  }

  // refreshStatsSoon reloads once the list has stopped growing for a moment,
  // and not more often than statsRefreshGap.
  function refreshStatsSoon() {
    if (byId('trips').hidden || statsRefreshTimer) return;
    const wait = Math.max(statsLastLoaded + statsRefreshGap - Date.now(), 1000);
    statsRefreshTimer = setTimeout(() => {
      statsRefreshTimer = 0;
      if (!byId('trips').hidden) loadStats();
    }, wait);
  }

  async function loadStats() {
    if (statsLoading) statsLoading.abort();
    statsLoading = new AbortController();
    statsLastLoaded = Date.now();
    byId('drive-stats').classList.add('refreshing');
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const result = await api('GET', '/api/truck/stats?zone=' + encodeURIComponent(zone), undefined,
      { signal: statsLoading.signal });
    byId('drive-stats').classList.remove('refreshing');
    if (!result.ok) {
      // The trips list already says when the server or Ram is in trouble, so
      // the stats just stay as they were.
      if (!quietErrors.has(result.error)) console.warn('Stats unavailable:', result.error);
      return;
    }
    tripStats = result.data;
    renderStats();
  }

  function choosePeriod(period) {
    statsPeriod = period;
    for (const button of document.querySelectorAll('.stats-switch button')) {
      button.setAttribute('aria-checked', String(button.dataset.period === period));
    }
    if (tripStats) renderStats();
  }

  function renderStats() {
    renderRecap();
    byId('drive-stats').hidden = tripStats.trips === 0;
    if (tripStats.trips === 0) return;
    renderStatsSummary();
    drawStatsChart();
    renderStatsTable();
    byId('stats-based-on').textContent = basedOnText();
  }

  // The recap compares this calendar month with the three before it. It's
  // hidden when the server sent none, which means this month has no trips.
  function renderRecap() {
    const card = byId('month-recap');
    const recap = tripStats && tripStats.recap;
    if (!recap || !recap.now || recap.now.trips === 0) {
      card.hidden = true;
      return;
    }
    card.hidden = false;
    byId('recap-month').textContent = recapMonthName(recap.month);
    byId('recap-distance').textContent = statsDistanceText(recap.now.distance);
    byId('recap-facts').textContent = recapFacts(recap).join(' · ');
    renderRecapCompare(recap);
  }

  function recapMonthName(month) {
    const [year, number] = month.split('-').map(Number);
    return new Date(year, number - 1, 1).toLocaleDateString(undefined, { month: 'long', year: 'numeric' });
  }

  function recapFacts(recap) {
    const facts = [tripCountText(recap.now.trips)];
    if (recap.now.economy !== undefined) facts.push(economyText(recap.now.economy));
    if (typeof recap.fuelCost === 'number') facts.push(recapMoneyText(recap.fuelCost, recap.currency) + ' on fuel');
    if (recap.now.distance > 0) {
      facts.push(statsDistanceText(recap.workDistance) + ' for work');
      facts.push(Math.round(recap.workShare * 100) + '% work');
    }
    return facts;
  }

  // The recap carries the fuel screen's currency, so spend reads like the
  // rest of the fuel costs. A missing currency falls back to CAD.
  function recapMoneyText(amount, currency) {
    const code = currency || 'CAD';
    try {
      return new Intl.NumberFormat(undefined, { style: 'currency', currency: code }).format(amount);
    } catch (error) {
      return amount.toFixed(2) + ' ' + code;
    }
  }

  function renderRecapCompare(recap) {
    const list = byId('recap-compare');
    if (recap.months === 0) {
      list.replaceChildren(element('li', 'recap-empty', 'No earlier months to compare yet.'));
      return;
    }
    const changes = [];
    addRecapChange(changes, 'Distance', recap.now.distance, recap.before.distance, '');
    addRecapChange(changes, 'Economy', recap.now.economy, recap.before.economy, 'lower');
    addRecapChange(changes, 'Fuel spend', recap.fuelCost, recap.beforeFuelCost, 'lower');
    addRecapChange(changes, 'Work distance', recap.workDistance, recap.beforeWorkDistance, 'higher');
    addRecapChange(changes, 'Work share', recap.workShare, recap.beforeWorkShare, 'higher');
    if (changes.length === 0) {
      list.replaceChildren(element('li', 'recap-empty', 'Not enough earlier driving to compare yet.'));
      return;
    }
    list.replaceChildren(...changes);
  }

  // addRecapChange shows the percent change from the earlier average, green
  // when it's the better way. Economy and fuel cost are better lower; work
  // and distance are better higher.
  function addRecapChange(changes, label, now, before, better) {
    if (typeof now !== 'number' || typeof before !== 'number' || before === 0) return;
    const percent = (now - before) / before * 100;
    if (!Number.isFinite(percent)) return;
    const rounded = Math.round(percent);
    let tone = 'neutral';
    if (better === 'lower') tone = rounded < 0 ? 'good' : rounded > 0 ? 'bad' : 'neutral';
    if (better === 'higher') tone = rounded > 0 ? 'good' : rounded < 0 ? 'bad' : 'neutral';
    const arrow = rounded > 0 ? '▲' : rounded < 0 ? '▼' : '•';
    const item = element('li', 'recap-change ' + tone);
    item.append(element('span', 'recap-change-label', label),
      element('span', 'recap-change-value', arrow + ' ' + Math.abs(rounded) + '%'));
    changes.push(item);
  }

  const periodTitles = { week: 'This week', month: 'This month', year: 'This year' };

  function renderStatsSummary() {
    const totals = tripStats[statsPeriod];
    byId('stats-title').textContent = periodTitles[statsPeriod];
    byId('stats-distance').textContent = statsDistanceText(totals.distance);
    byId('stats-facts').textContent = totals.trips === 0
      ? 'No drives saved yet'
      : factsText(totals).join(' · ');
    byId('stats-drives').textContent = thriftText();
  }

  function factsText(totals) {
    const facts = [durationText(totals.seconds * 1000) + ' on the road', tripCountText(totals.trips)];
    if (totals.fuel > 0) facts.push(statsFuelText(totals.fuel));
    if (totals.economy !== undefined) facts.push(economyText(totals.economy));
    return facts;
  }

  function tripCountText(count) {
    return count === 1 ? '1 drive' : count + ' drives';
  }

  // Numbers keep their units on the same line (no-break spaces), so a
  // narrow screen never leaves "L/100 km" on its own.
  const unbroken = (text) => text.replaceAll(' ', '\u00a0');

  function statsDistanceText(distance) {
    const rounded = distance >= 100 ? Math.round(distance).toLocaleString() : distance.toFixed(1);
    return unbroken(rounded + ' ' + tripStats.distanceUnit);
  }

  function statsFuelText(fuel) {
    return unbroken(fuelText({ value: fuel, unit: tripStats.fuelUnit }));
  }

  function economyText(economy) {
    return unbroken(economy.toFixed(1) + ' ' + tripStats.fuelUnit + '/100 ' + tripStats.distanceUnit);
  }

  function thriftText() {
    const { best, worst } = tripStats;
    if (!best || best.id === worst.id) return '';
    return 'Thriftiest drive ' + economyText(best.economy) + ' (' + shortDate(best.startedAt) + ')' +
      ' · thirstiest ' + economyText(worst.economy) + ' (' + shortDate(worst.startedAt) + ')';
  }

  function basedOnText() {
    const oldest = tripStats.oldestTrip ? ', back to ' + shortDate(tripStats.oldestTrip) : '';
    return 'From ' + tripCountText(tripStats.trips) + ' the app has saved' + oldest +
      '. Older drives count once the list below has loaded them.';
  }

  function shortDate(isoTime) {
    const moment = new Date(isoTime);
    const format = { month: 'short', day: 'numeric' };
    if (moment.getFullYear() !== new Date().getFullYear()) format.year = 'numeric';
    return moment.toLocaleDateString(undefined, format);
  }

  // The chart: distance per week for the week view, per month otherwise.

  function chartPeriods() {
    return statsPeriod === 'week' ? tripStats.weeks : tripStats.months;
  }

  function periodName(period) {
    const start = new Date(period.start);
    if (statsPeriod === 'week') {
      return 'Week of ' + start.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
    }
    return start.toLocaleDateString(undefined, { month: 'long', year: 'numeric' });
  }

  function axisLabel(period) {
    const start = new Date(period.start);
    if (statsPeriod === 'week') return start.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
    return start.toLocaleDateString(undefined, { month: 'short' });
  }

  function drawStatsChart() {
    const periods = chartPeriods();
    const plot = byId('stats-plot');
    const width = Math.max(plot.clientWidth, 240);
    const unit = tripStats.distanceUnit;
    byId('stats-chart-title').textContent =
      (statsPeriod === 'week' ? 'Distance per week, last 12 weeks' : 'Distance per month, last 12 months') +
      ' (' + unit + ')';

    const scale = chartScale(periods, width);
    const svg = svgElement('svg', { class: 'stats-svg', viewBox: '0 0 ' + width + ' ' + chartHeight,
      width, height: chartHeight, 'aria-hidden': 'true' });
    svg.append(...gridLines(scale, width), ...columns(periods, scale), ...columnLabels(periods, scale),
      ...axisLabels(periods, scale));

    const tooltip = element('div', 'stats-tooltip');
    tooltip.hidden = true;
    plot.replaceChildren(svg, ...hitTargets(periods, scale, tooltip), tooltip);
    byId('stats-summary-text').textContent = chartSummary(periods);
  }

  // chartScale works out where columns go: a slot per period, columns no
  // wider than widestColumn, and a y scale that ends on a round number.
  function chartScale(periods, width) {
    const tallest = Math.max(...periods.map((period) => period.distance), 0);
    const top = roundUp(tallest);
    const slot = (width - chartLeft) / periods.length;
    const plotHeight = chartHeight - chartTop - chartBottom;
    return {
      top,
      slot,
      column: Math.min(widestColumn, Math.max(slot * 0.62, 4)),
      x: (index) => chartLeft + slot * index + slot / 2,
      y: (distance) => chartTop + plotHeight - (top ? distance / top : 0) * plotHeight,
      baseline: chartTop + plotHeight,
    };
  }

  // roundUp is the next round number at or above value, for the axis top.
  function roundUp(value) {
    if (value <= 0) return 0;
    const magnitude = 10 ** Math.floor(Math.log10(value));
    const steps = [1, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10];
    return magnitude * steps.find((step) => step * magnitude >= value);
  }

  function gridLines(scale, width) {
    if (!scale.top) return [];
    return [0, scale.top / 2, scale.top].flatMap((value) => {
      const y = Math.round(scale.y(value)) + 0.5;
      return [
        svgElement('line', { class: 'stats-grid', x1: chartLeft, x2: width, y1: y, y2: y }),
        svgElement('text', { class: 'stats-tick', x: chartLeft - 6, y: y + 4, 'text-anchor': 'end' },
          Math.round(value).toLocaleString()),
      ];
    });
  }

  function columns(periods, scale) {
    const current = periods.length - 1;
    return periods.filter((period) => period.distance > 0).map((period) => {
      const index = periods.indexOf(period);
      const x = scale.x(index) - scale.column / 2;
      const top = scale.y(period.distance);
      const column = svgElement('path', {
        class: 'stats-column' + (index === current ? ' current' : ''),
        d: roundedTopColumn(x, top, scale.column, scale.baseline - top),
      });
      column.dataset.index = index;
      return column;
    });
  }

  // roundedTopColumn is a column with a 4px rounded top, square on the
  // baseline.
  function roundedTopColumn(x, y, width, height) {
    const radius = Math.min(4, width / 2, height);
    return 'M' + x + ',' + (y + height) +
      'V' + (y + radius) + 'Q' + x + ',' + y + ' ' + (x + radius) + ',' + y +
      'H' + (x + width - radius) + 'Q' + (x + width) + ',' + y + ' ' + (x + width) + ',' + (y + radius) +
      'V' + (y + height) + 'Z';
  }

  // columnLabels puts the number on the current period's column, and on the
  // longest one when it's far enough away not to collide.
  function columnLabels(periods, scale) {
    const current = periods.length - 1;
    const longest = periods.reduce((best, period, index) =>
      period.distance > periods[best].distance ? index : best, 0);
    const labelled = [current];
    if (longest !== current && current - longest > 2 && periods[longest].distance > 0) labelled.push(longest);
    return labelled.filter((index) => periods[index].distance > 0).map((index) =>
      svgElement('text', { class: 'stats-value', x: scale.x(index), y: scale.y(periods[index].distance) - 5,
        'text-anchor': 'middle' }, Math.round(periods[index].distance).toLocaleString()));
  }

  // axisLabels names every few periods, counting back from the current one,
  // as often as they fit.
  function axisLabels(periods, scale) {
    const labelWidth = statsPeriod === 'week' ? 46 : 30;
    const every = Math.max(1, Math.ceil(labelWidth / scale.slot));
    const last = periods.length - 1;
    return periods.flatMap((period, index) => (last - index) % every === 0
      ? [svgElement('text', { class: 'stats-axis', x: scale.x(index), y: chartHeight - 6, 'text-anchor': 'middle' },
        axisLabel(period))]
      : []);
  }

  // hitTargets are buttons over each slot, wider than the columns, that show
  // the period's numbers on hover, touch or keyboard focus.
  function hitTargets(periods, scale, tooltip) {
    return periods.map((period, index) => {
      const target = element('button', 'stats-hit');
      target.type = 'button';
      target.setAttribute('aria-label', periodText(period, index).join(', '));
      target.style.setProperty('--slot-left', (scale.x(index) - scale.slot / 2) + 'px');
      target.style.setProperty('--slot-width', scale.slot + 'px');
      const showIt = () => showPeriodTooltip(tooltip, period, index, scale);
      target.addEventListener('pointerenter', showIt);
      target.addEventListener('focus', showIt);
      target.addEventListener('click', showIt);
      target.addEventListener('pointerleave', () => hidePeriodTooltip(tooltip));
      target.addEventListener('blur', () => hidePeriodTooltip(tooltip));
      return target;
    });
  }

  // beforeSavedTrips says whether a period ended before the oldest saved
  // trip: its zero means the list hasn't loaded that far back, not that
  // the truck stood still.
  function beforeSavedTrips(period, index) {
    const periods = chartPeriods();
    const end = index + 1 < periods.length ? new Date(periods[index + 1].start) : new Date();
    return !tripStats.oldestTrip || end <= new Date(tripStats.oldestTrip);
  }

  function periodText(period, index) {
    if (beforeSavedTrips(period, index)) {
      return ['Not loaded yet', periodName(period), 'The trips list hasn’t reached back this far'];
    }
    const lines = [statsDistanceText(period.distance), periodName(period)];
    if (period.trips > 0) {
      const details = [tripCountText(period.trips)];
      if (period.economy !== undefined) details.push(economyText(period.economy));
      lines.push(details.join(' · '));
    }
    return lines;
  }

  function showPeriodTooltip(tooltip, period, index, scale) {
    const [value, name, details] = periodText(period, index);
    tooltip.replaceChildren(element('strong', '', value), element('span', '', name));
    if (details) tooltip.append(element('span', '', details));
    tooltip.style.setProperty('--tip-x', scale.x(index) + 'px');
    tooltip.classList.toggle('flip', index > chartPeriods().length / 2);
    tooltip.hidden = false;
    for (const column of byId('stats-plot').querySelectorAll('.stats-column')) {
      column.classList.toggle('hover', Number(column.dataset.index) === index);
    }
  }

  function hidePeriodTooltip(tooltip) {
    tooltip.hidden = true;
    for (const column of byId('stats-plot').querySelectorAll('.stats-column.hover')) {
      column.classList.remove('hover');
    }
  }

  function chartSummary(periods) {
    const busiest = periods.reduce((best, period) => (period.distance > best.distance ? period : best));
    const total = periods.reduce((sum, period) => sum + period.distance, 0);
    return byId('stats-chart-title').textContent + ': ' + statsDistanceText(total) + ' in all; the most was ' +
      statsDistanceText(busiest.distance) + ', ' + periodName(busiest) + '.';
  }

  function renderStatsTable() {
    const table = byId('stats-table');
    const head = element('tr');
    for (const title of [statsPeriod === 'week' ? 'Week of' : 'Month', 'Distance', 'Drives', 'Fuel', 'Economy']) {
      head.append(element('th', '', title));
    }
    const periods = chartPeriods();
    const rows = periods.map((period, index) => tableRow(period, index)).reverse();
    table.replaceChildren(element('thead'), element('tbody'));
    table.tHead.append(head);
    table.tBodies[0].append(...rows);
  }

  function tableRow(period, index) {
    const row = element('tr');
    const name = axisLabel(period) + (statsPeriod === 'week' ? '' : ' ' + new Date(period.start).getFullYear());
    if (beforeSavedTrips(period, index)) {
      const notLoaded = element('td', 'muted-cell', 'Not loaded yet');
      notLoaded.colSpan = 4;
      row.append(element('td', '', name), notLoaded);
      return row;
    }
    row.append(
      element('td', '', name),
      element('td', 'number', statsDistanceText(period.distance)),
      element('td', 'number', String(period.trips)),
      element('td', 'number', period.fuel > 0 ? statsFuelText(period.fuel) : '–'),
      element('td', 'number', period.economy !== undefined ? economyText(period.economy) : '–'),
    );
    return row;
  }

  function svgElement(tag, attributes, text) {
    const made = document.createElementNS(svgNamespace, tag);
    for (const [name, value] of Object.entries(attributes)) made.setAttribute(name, value);
    if (text !== undefined) made.textContent = text;
    return made;
  }

  setUpStats();
})();
