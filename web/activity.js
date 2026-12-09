// Recent activity: the commands sent from this app (and the warm-up
// schedule), how each went, and the truck's notifications from Ram. Ram is
// asked when the screen opens and when refresh is tapped, never on a timer.
// Uses app.js's api, byId, element, show, showToast, messageFor,
// ramAnswerText, whyItFailed, dayText and clockText. It sits in a function
// so its names can't clash with the other scripts'.

(() => {
  // What each action is called in the list, for each way it can have gone.
  const activityTitles = {
    lock: { succeeded: 'Locked', failed: "Didn't lock", pending: 'Locking…', unknown: 'Lock sent' },
    unlock: { succeeded: 'Unlocked', failed: "Didn't unlock", pending: 'Unlocking…', unknown: 'Unlock sent' },
    start: { succeeded: 'Engine started', failed: "Didn't start", pending: 'Starting…', unknown: 'Start sent' },
    stop: { succeeded: 'Engine stopped', failed: "Didn't stop", pending: 'Stopping…', unknown: 'Stop sent' },
    honk: { succeeded: 'Honked and flashed', failed: "Didn't honk", pending: 'Honking…', unknown: 'Honk sent' },
    vent: { succeeded: 'Vent on', failed: 'Vent turned down', pending: 'Venting…', unknown: 'Vent sent' },
    locate: { succeeded: 'Found the truck', failed: "Couldn't find it", pending: 'Looking…', unknown: 'Locate sent' },
  };

  // Ram's notifications for commands this app doesn't know by name yet.
  const otherCommandTitles = {
    succeeded: 'A remote command worked', failed: "A remote command didn't work",
    pending: 'A remote command is going', unknown: 'A remote command was sent',
  };

  const activityIcons = {
    lock: 'i-lock', unlock: 'i-unlock', start: 'i-power', stop: 'i-power',
    honk: 'i-honk', vent: 'i-wind', locate: 'i-locate',
  };

  const activityBadges = { schedule: 'Scheduled', ram_app: 'From Ram’s app' };

  // Only the latest request's answer is shown; leaving the screen drops it.
  let activityRequest = null;

  function openActivity() {
    show('activity');
    scrollTo(0, 0);
    byId('activity-list').replaceChildren();
    loadActivity();
  }

  function closeActivity() {
    stopActivityRequest();
    show('home');
    scrollTo(0, 0);
  }

  function stopActivityRequest() {
    if (activityRequest) activityRequest.abort();
    activityRequest = null;
  }

  async function loadActivity() {
    stopActivityRequest();
    const request = new AbortController();
    activityRequest = request;
    setActivityBusy(true);
    setActivityStatus('Getting what happened…');

    const answer = await api('GET', '/api/truck/activity', undefined, { signal: request.signal });
    if (request !== activityRequest) return;
    activityRequest = null;
    setActivityBusy(false);
    if (answer.ok) showActivity(answer.data);
    else reportActivityTrouble(answer);
  }

  function showActivity({ items, ramMissing }) {
    byId('activity-list').replaceChildren(...activityDays(items).map(activityDay));
    if (ramMissing) {
      setActivityStatus('Ram didn’t send the truck’s notifications just now, so this shows only what was sent from here.');
    } else if (items.length === 0) {
      setActivityStatus('Nothing yet. Commands you send show up here, with how they went.');
    } else {
      setActivityStatus('');
    }
  }

  function reportActivityTrouble({ error, status, ramStatus }) {
    if (status === 401 || quietErrors.has(error)) {
      setActivityStatus('');
      return;
    }
    setActivityStatus('Couldn’t get the activity. Tap refresh to try again.');
    showToast(messageFor(error), { tone: 'problem', title: 'Couldn’t get the activity', detail: ramAnswerText(ramStatus) });
  }

  function setActivityStatus(text) {
    const status = byId('activity-status');
    status.textContent = text;
    status.hidden = !text;
  }

  function setActivityBusy(busy) {
    byId('activity-refresh').classList.toggle('spinning', busy);
  }

  // activityDays groups the entries by day, keeping the server's order,
  // newest first. Entries Ram didn't date go last, under "Some time ago".
  function activityDays(items) {
    const days = [];
    for (const item of items) {
      const moment = activityMoment(item);
      const day = moment ? dayText(moment) : 'Some time ago';
      if (days.length === 0 || days[days.length - 1].day !== day) days.push({ day, items: [] });
      days[days.length - 1].items.push(item);
    }
    return days;
  }

  function activityDay({ day, items }) {
    const entries = element('div', 'activity-day-items');
    entries.append(...items.map(activityEntry));
    const section = element('section', 'activity-day');
    section.append(element('h2', 'trip-day-title', day), entries);
    return section;
  }

  function activityEntry(item) {
    const text = element('div', 'activity-text');
    text.append(element('p', 'activity-title', activityTitle(item)));
    const why = activityWhy(item);
    if (why) text.append(element('p', 'activity-why', why));
    text.append(activityMeta(item));

    const entry = element('article', 'activity-item activity-' + item.outcome);
    entry.append(activityIcon(item), text);
    return entry;
  }

  function activityTitle(item) {
    if (item.outcome === 'note') return 'A note from Ram';
    const titles = activityTitles[item.action] || otherCommandTitles;
    return titles[item.outcome] || otherCommandTitles.unknown;
  }

  function activityWhy(item) {
    if (item.outcome === 'failed') return whyItFailed(item.reason);
    if (item.outcome === 'unknown') return 'The truck never said whether it worked.';
    return '';
  }

  // activityMeta is the small print: when, who sent it, and Ram's own words
  // for anything that went wrong or that the app doesn't know by name.
  function activityMeta(item) {
    const meta = element('p', 'activity-meta');
    const badge = activityBadges[item.sender];
    if (badge) meta.append(element('span', 'activity-badge activity-badge-' + item.sender, badge));
    const moment = activityMoment(item);
    if (moment) meta.append(element('span', '', clockText(moment)));
    if (item.reason) meta.append(element('span', 'activity-code', 'Ram says “' + item.reason + '”'));
    else if (item.kind && !activityTitles[item.action]) meta.append(element('span', 'activity-code', item.kind));
    return meta;
  }

  function activityIcon(item) {
    const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    icon.setAttribute('class', 'icon');
    const use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    use.setAttribute('href', '#' + (activityIcons[item.action] || 'i-info'));
    icon.append(use);
    const round = element('span', 'round activity-icon');
    round.setAttribute('aria-hidden', 'true');
    round.append(icon);
    return round;
  }

  // activityMoment is when it happened, or null when Ram didn't say.
  function activityMoment(item) {
    const moment = new Date(item.time);
    return moment.getFullYear() > 2000 ? moment : null;
  }

  byId('open-activity').addEventListener('click', openActivity);
  byId('activity-back').addEventListener('click', closeActivity);
  byId('activity-refresh').addEventListener('click', loadActivity);
})();
