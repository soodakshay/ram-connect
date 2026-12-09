'use strict';

// The morning warm-up card on home. The plan lives on the server, which
// starts the truck at the planned minute when every limit allows (cold
// enough, battery at 60% or more, engine off, doors locked), at most once
// a day. GET /api/truck/warmup reads only the database, never Ram. Edits
// are a draft until Save, so a refresh never throws them away. Everything
// sits inside one function, since scripts share their top-level names.

(() => {
  const warmupDays = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];
  const warmupDayNames = {
    mon: 'Monday', tue: 'Tuesday', wed: 'Wednesday', thu: 'Thursday', fri: 'Friday', sat: 'Saturday', sun: 'Sunday',
  };
  const warmupColdest = -40;
  const warmupMildest = 15;

  // Why a warm-up didn't go ahead, finishing "Skipped Tuesday: …".
  const warmupReasons = {
    no_outside_temperature: "Ram didn't say how cold it was",
    battery_unknown: "the truck didn't say how charged its battery was",
    engine_unknown: "the truck didn't say whether the engine was off",
    engine_running: 'the engine was already running',
    doors_unknown: "the truck didn't say whether it was locked",
    doors_unlocked: 'a door was unlocked',
    signed_out: 'you were signed out of Ram',
    no_status: "Ram didn't send the truck's status",
    pin_rejected: 'Ram turned the PIN down',
    not_taken: "Ram didn't take the start",
  };

  // What the server last said, and the plan as edited since.
  let warmupView = null;
  let warmupDraft = null;
  let warmupAsking = 0;
  let warmupSaving = false;

  new MutationObserver(() => {
    if (!byId('home').hidden) loadWarmup();
  }).observe(byId('home'), { attributes: true, attributeFilter: ['hidden'] });

  // A truck read can mean a warm-up just ran, so the next and last lines are
  // read again; a sign-out puts the card away.
  document.addEventListener('ram:truck', (event) => {
    if (event.detail) loadWarmup();
    else forgetWarmup();
  });

  byId('warmup-switch').addEventListener('click', () => changeWarmup({ enabled: !warmupDraft.enabled }));
  byId('warmup-time').addEventListener('change', (event) => changeWarmup({ time: event.target.value }));
  byId('warmup-colder').addEventListener('click', () => changeWarmup({ belowCelsius: warmupDraft.belowCelsius - 1 }));
  byId('warmup-warmer').addEventListener('click', () => changeWarmup({ belowCelsius: warmupDraft.belowCelsius + 1 }));
  byId('warmup-save').addEventListener('click', saveWarmup);
  makeWarmupDayChips();

  function makeWarmupDayChips() {
    for (const day of warmupDays) {
      const chip = document.createElement('button');
      chip.type = 'button';
      chip.className = 'warmup-day';
      chip.dataset.day = day;
      chip.textContent = warmupDayNames[day].slice(0, 1);
      chip.setAttribute('aria-label', warmupDayNames[day]);
      chip.setAttribute('aria-pressed', 'false');
      chip.addEventListener('click', () => toggleWarmupDay(day));
      byId('warmup-days').append(chip);
    }
  }

  async function loadWarmup() {
    const asking = ++warmupAsking;
    const result = await api('GET', '/api/truck/warmup');
    if (asking !== warmupAsking) return;
    if (result.ok) renderWarmup(result.data);
  }

  function forgetWarmup() {
    warmupAsking++;
    warmupView = null;
    warmupDraft = null;
    byId('warmup-card').hidden = true;
  }

  // renderWarmup shows what the server said. The draft follows it only when
  // nothing is being edited.
  function renderWarmup(answer) {
    const editing = warmupDraft && warmupChanged();
    const view = { ...answer, plan: { ...answer.plan, days: answer.plan.days || [] } };
    warmupView = view;
    if (!editing) warmupDraft = { ...view.plan, days: [...view.plan.days] };
    byId('warmup-card').hidden = false;
    renderWarmupStatus();
    renderWarmupDraft();
  }

  function changeWarmup(change) {
    warmupDraft = { ...warmupDraft, ...change };
    warmupDraft.belowCelsius = Math.min(warmupMildest, Math.max(warmupColdest, warmupDraft.belowCelsius));
    renderWarmupDraft();
  }

  function toggleWarmupDay(day) {
    const days = warmupDraft.days.includes(day)
      ? warmupDraft.days.filter((picked) => picked !== day)
      : [...warmupDraft.days, day];
    changeWarmup({ days: warmupDays.filter((known) => days.includes(known)) });
  }

  function renderWarmupDraft() {
    const draft = warmupDraft;
    byId('warmup-switch').setAttribute('aria-checked', String(draft.enabled));
    byId('warmup-summary').textContent = warmupSummary(draft);
    byId('warmup-settings').hidden = !draft.enabled;
    byId('warmup-practice').hidden = !draft.enabled || warmupView.sends;
    byId('warmup-no-temperature').hidden = !draft.enabled || warmupView.knowsOutsideTemperature;
    if (byId('warmup-time').value !== draft.time) byId('warmup-time').value = draft.time;
    for (const chip of byId('warmup-days').children) {
      chip.setAttribute('aria-pressed', String(draft.days.includes(chip.dataset.day)));
    }
    byId('warmup-threshold').textContent = celsiusText(draft.belowCelsius);
    byId('warmup-colder').disabled = draft.belowCelsius <= warmupColdest;
    byId('warmup-warmer').disabled = draft.belowCelsius >= warmupMildest;
    renderWarmupSaveRow();
  }

  function renderWarmupSaveRow() {
    const changed = warmupChanged();
    const problem = warmupProblem(warmupDraft);
    byId('warmup-save-row').hidden = !changed;
    byId('warmup-unsaved').textContent = problem || 'Not saved yet';
    byId('warmup-save').disabled = Boolean(problem) || warmupSaving;
  }

  function renderWarmupStatus() {
    const next = byId('warmup-next');
    next.textContent = warmupView.nextRun ? 'Next: ' + nextWarmupText(new Date(warmupView.nextRun)) : '';
    next.hidden = !next.textContent;
    const last = byId('warmup-last');
    last.textContent = warmupView.lastOutcome ? 'Last: ' + warmupOutcomeText(warmupView.lastOutcome) : '';
    last.hidden = !last.textContent;
  }

  function warmupChanged() {
    const saved = warmupView.plan;
    const draft = warmupDraft;
    return draft.enabled !== saved.enabled || draft.time !== saved.time ||
      draft.belowCelsius !== saved.belowCelsius || draft.days.join() !== saved.days.join();
  }

  function warmupProblem(draft) {
    if (!draft.time) return 'Pick a start time';
    if (draft.days.length === 0) return 'Pick at least one day';
    return '';
  }

  async function saveWarmup() {
    warmupSaving = true;
    renderWarmupSaveRow();
    const plan = { ...warmupDraft, zone: Intl.DateTimeFormat().resolvedOptions().timeZone };
    const result = await api('PUT', '/api/truck/warmup', plan);
    warmupSaving = false;

    if (result.ok) {
      warmupDraft = null;
      renderWarmup(result.data);
      showToast(savedWarmupText(warmupView), { tone: 'good', title: warmupView.plan.enabled ? 'Warm-up saved' : 'Warm-up off' });
    } else {
      renderWarmupSaveRow();
      if (result.status !== 401 && !quietErrors.has(result.error)) {
        showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't save the warm-up" });
      }
    }
  }

  function savedWarmupText(view) {
    if (!view.plan.enabled) return "The truck won't start by itself.";
    const next = view.nextRun ? ' Next: ' + nextWarmupText(new Date(view.nextRun)) + '.' : '';
    const practice = view.sends ? '' : " It's practice mode, so nothing is sent yet.";
    return warmupSummary(view.plan) + next + practice;
  }

  function warmupSummary(plan) {
    if (!plan.enabled) return 'Off. Turn it on to start the truck by itself on cold mornings.';
    if (plan.days.length === 0) return 'Pick the days it should start the truck.';
    return 'Starts the truck at ' + planClockText(plan.time) + ' ' + daysText(plan.days) +
      " when it's colder than " + celsiusText(plan.belowCelsius) + '.';
  }

  function daysText(days) {
    const picked = days.join();
    if (picked === warmupDays.join()) return 'every day';
    if (picked === 'mon,tue,wed,thu,fri') return 'on weekdays';
    if (picked === 'sat,sun') return 'on weekends';
    if (days.length === 1) return 'on ' + warmupDayNames[days[0]] + 's';
    return 'on ' + days.map((day) => warmupDayNames[day].slice(0, 3)).join(', ');
  }

  // planClockText shows "07:30" the way the phone shows times.
  function planClockText(time) {
    if (!time) return '–';
    const [hour, minute] = time.split(':').map(Number);
    return clockText(new Date(2000, 0, 1, hour, minute));
  }

  function nextWarmupText(moment) {
    return warmupDayWord(moment, { ahead: true }) + ' at ' + clockText(moment);
  }

  function warmupOutcomeText(outcome) {
    const day = warmupDayWord(new Date(outcome.at), { ahead: false });
    if (outcome.result === 'sent') return 'Started the truck ' + day;
    if (outcome.result === 'practice') return 'Would have started the truck ' + day + ' (practice mode)';
    const why = warmupReasonText(outcome);
    if (outcome.result === 'failed') return "Couldn't start the truck " + day + ': ' + why;
    return 'Skipped ' + day + ': ' + why;
  }

  function warmupReasonText(outcome) {
    if (outcome.reason === 'battery_low') return 'battery at ' + Math.round(outcome.batteryCharge) + '%';
    if (outcome.reason === 'warm_enough') {
      return outcome.outsideCelsius === undefined
        ? 'not cold enough'
        : celsiusText(Math.round(outcome.outsideCelsius)) + ' outside, not cold enough';
    }
    return warmupReasons[outcome.reason] || 'something went wrong';
  }

  // warmupDayWord says "today", "tomorrow" or "yesterday", a weekday within
  // the week, and a date beyond that.
  function warmupDayWord(moment, { ahead }) {
    const today = new Date();
    const startOfDay = (date) => new Date(date.getFullYear(), date.getMonth(), date.getDate());
    const daysAway = Math.round((startOfDay(moment) - startOfDay(today)) / (24 * 60 * 60 * 1000));
    if (daysAway === 0) return 'today';
    if (daysAway === 1) return 'tomorrow';
    if (daysAway === -1) return 'yesterday';
    if (Math.abs(daysAway) < 7) return (ahead ? '' : 'on ') + moment.toLocaleDateString(undefined, { weekday: 'long' });
    return 'on ' + moment.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
  }

  function celsiusText(celsius) {
    return (celsius < 0 ? '−' : '') + Math.abs(celsius) + ' °C';
  }
})();
