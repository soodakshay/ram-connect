'use strict';

// Driving insights: how each drive went on the journey screen, and this
// week's smoothness above All trips, both from the trip report's own
// scoring of the saved trips. Everything sits inside one function, since
// scripts share their top-level names.
(() => {
  const insightsRefreshGap = 15 * 1000;
  const smoothBand = 90;
  const mostlySmoothBand = 70;

  let insightsLoading = null;
  let insightsRefreshTimer = 0;
  let insightsLastLoaded = 0;

  function setUpInsights() {
    document.addEventListener('ram:journey', (event) => renderJourneyInsights(event.detail && event.detail.trip));
    new MutationObserver(() => { if (!byId('trips').hidden) loadInsights(); })
      .observe(byId('trips'), { attributes: true, attributeFilter: ['hidden'] });
    new MutationObserver(refreshInsightsSoon).observe(byId('trip-list'), { childList: true, subtree: true });
  }

  // How one drive went

  function renderJourneyInsights(trip) {
    const card = byId('journey-insights');
    if (!trip) {
      card.hidden = true;
      return;
    }
    const driving = trip.driving;
    card.hidden = false;
    byId('journey-insights-missing').hidden = Boolean(driving);
    byId('journey-insight-chips').replaceChildren(...(driving ? journeyChips(driving) : []));
    renderDayAndNight(driving);
  }

  function journeyChips(driving) {
    const chips = [];
    if (typeof driving.idleSeconds === 'number') {
      chips.push(chip(durationText(driving.idleSeconds * 1000) + ' idling', 'calm'));
    }
    const hardEvents = [
      [driving.hardBraking, 'hard brake', 'hard brakes'],
      [driving.hardAcceleration, 'hard launch', 'hard launches'],
      [driving.hardCornering, 'hard corner', 'hard corners'],
    ].filter(([count]) => typeof count === 'number');
    const anyHard = hardEvents.some(([count]) => count > 0);
    if (hardEvents.length > 0 && !anyHard) {
      chips.push(chip('No hard brakes, launches or corners', 'good'));
    }
    for (const [count, one, many] of hardEvents) {
      if (count > 0) chips.push(chip(count + ' ' + (count === 1 ? one : many), 'watch'));
    }
    return chips;
  }

  function renderDayAndNight(driving) {
    const night = driving && typeof driving.nightPercent === 'number' ? driving.nightPercent
      : driving && typeof driving.dayPercent === 'number' ? 100 - driving.dayPercent : null;
    const box = byId('journey-daynight');
    box.hidden = night === null;
    if (night === null) return;
    const day = 100 - night;
    byId('journey-day-part').style.setProperty('--day-share', day.toFixed(1) + '%');
    byId('journey-daynight-text').textContent = dayNightText(day, night);
  }

  function dayNightText(day, night) {
    if (night < 0.5) return 'All in daylight';
    if (day < 0.5) return 'All after dark';
    return Math.round(day) + '% in daylight · ' + Math.round(night) + '% after dark';
  }

  // This week's smoothness

  function refreshInsightsSoon() {
    if (byId('trips').hidden || insightsRefreshTimer) return;
    const wait = Math.max(insightsLastLoaded + insightsRefreshGap - Date.now(), 1000);
    insightsRefreshTimer = setTimeout(() => {
      insightsRefreshTimer = 0;
      if (!byId('trips').hidden) loadInsights();
    }, wait);
  }

  async function loadInsights() {
    if (insightsLoading) insightsLoading.abort();
    insightsLoading = new AbortController();
    insightsLastLoaded = Date.now();
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const result = await api('GET', '/api/truck/insights?zone=' + encodeURIComponent(zone), undefined,
      { signal: insightsLoading.signal });
    if (!result.ok) {
      // The trips list already says when the server or Ram is in trouble.
      if (!quietErrors.has(result.error)) console.warn('Insights unavailable:', result.error);
      return;
    }
    renderWeek(result.data);
  }

  function renderWeek(insights) {
    const thisWeek = (insights && insights.thisWeek) || {};
    const lastWeek = (insights && insights.lastWeek) || {};
    const card = byId('drive-insights');
    card.hidden = !thisWeek.scored && !lastWeek.scored;
    if (card.hidden) return;

    const unit = insights.distanceUnit || 'km';
    const score = typeof thisWeek.smoothness === 'number' ? thisWeek.smoothness : null;
    renderGauge(score);
    byId('insights-line').textContent = weekLine(thisWeek, unit);
    renderTrend(score, lastWeek.smoothness);
    byId('insights-facts').replaceChildren(...weekChips(thisWeek));
  }

  function renderGauge(score) {
    const card = byId('drive-insights');
    card.classList.toggle('band-smooth', score !== null && score >= smoothBand);
    card.classList.toggle('band-mostly', score !== null && score >= mostlySmoothBand && score < smoothBand);
    card.classList.toggle('band-rough', score !== null && score < mostlySmoothBand);
    card.classList.toggle('no-score', score === null);
    byId('insights-score').textContent = score === null ? '–' : String(score);
    byId('insights-ring-fill').style.setProperty('--score', String(score === null ? 0 : score));
  }

  function weekLine(week, unit) {
    if (!week.drives) return 'No drives yet this week.';
    if (!week.scored) return "This week's drives were saved before the app kept Ram's notes on them.";
    const distance = Math.round(week.distance) + '\u00a0' + unit;
    if (typeof week.smoothness !== 'number') {
      return 'Not enough driving to score yet: ' + distance + ' so far, it needs 10\u00a0' + unit + '.';
    }
    return bandName(week.smoothness) + ' week: ' + hardEventsText(week) + ' in ' + distance + '.';
  }

  function bandName(score) {
    if (score >= smoothBand) return 'Smooth';
    if (score >= mostlySmoothBand) return 'Mostly smooth';
    return 'A bit rough';
  }

  function hardEventsText(week) {
    const parts = [
      [week.hardBraking, 'hard brake', 'hard brakes'],
      [week.hardAcceleration, 'hard launch', 'hard launches'],
      [week.hardCornering, 'hard corner', 'hard corners'],
    ].filter(([count]) => count > 0).map(([count, one, many]) => count + ' ' + (count === 1 ? one : many));
    if (parts.length === 0) return 'no hard brakes, launches or corners';
    if (parts.length === 1) return parts[0];
    return parts.slice(0, -1).join(', ') + ' and ' + parts[parts.length - 1];
  }

  function renderTrend(score, lastScore) {
    const trend = byId('insights-trend');
    const hasLast = typeof lastScore === 'number';
    trend.hidden = !hasLast;
    trend.classList.remove('trend-up', 'trend-down');
    if (!hasLast) return;
    if (score === null) {
      trend.textContent = 'Last week: ' + lastScore;
      return;
    }
    const change = score - lastScore;
    if (change === 0) {
      trend.textContent = 'Same as last week';
    } else {
      trend.textContent = (change > 0 ? '▲ ' : '▼ ') + Math.abs(change) + ' from last week (' + lastScore + ')';
      trend.classList.add(change > 0 ? 'trend-up' : 'trend-down');
    }
  }

  function weekChips(week) {
    const chips = [];
    if (typeof week.idlePercent === 'number') chips.push(chip('Idling ' + Math.round(week.idlePercent) + '% of the time', 'calm'));
    if (typeof week.nightPercent === 'number') chips.push(chip(Math.round(week.nightPercent) + '% after dark', 'calm'));
    const unscored = (week.drives || 0) - (week.scored || 0);
    if (unscored > 0) chips.push(chip(unscored + (unscored === 1 ? ' drive' : ' drives') + ' not scored', 'calm'));
    return chips;
  }

  function chip(text, tone) {
    const item = document.createElement('li');
    item.className = 'insight-chip insight-' + tone;
    item.textContent = text;
    return item;
  }

  setUpInsights();
})();
