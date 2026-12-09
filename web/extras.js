// The truck's extras on the home screen: recalls, the theft alarm, stolen
// vehicle tracking, the check engine light and a trailer's tires. All but
// the trailer come from GET /api/truck/extras, asked once when the truck
// first loads after signing in (the server keeps Ram's answers for a
// while). Trailer tires come with the truck's own status, so they follow
// every refresh. None of this is something the user asked for, so trouble
// just leaves it out, with no popup.
//
// It's wrapped in a function so its names stay its own: every script on
// the page shares one global scope.
(() => {
  'use strict';

  let extrasAsked = false;
  // The latest truck and health report, kept so the check engine light can
  // join app.js's warning lights again after each truck refresh redraws them.
  let latestTruck = null;
  let latestHealthReport = null;

  // Ram's words for how long the alarm's alerts are paused, from py-uconnect.
  const alarmPauseLengths = {
    TWOHOURS: '2 hours',
    FOURHRS: '4 hours',
    TWELVEHRS: '12 hours',
    TWENTYFOURHRS: 'a day',
    THREEDAYS: '3 days',
    SEVENDAYS: 'a week',
  };

  document.addEventListener('ram:truck', (event) => {
    latestTruck = event.detail;
    if (!latestTruck) {
      forgetExtras();
      return;
    }
    renderTrailerTires(latestTruck.status && latestTruck.status.trailerTires);
    renderCheckEngineLight();
    if (!extrasAsked) loadExtras();
  });

  async function loadExtras() {
    extrasAsked = true;
    const result = await api('GET', '/api/truck/extras');
    if (result.ok) {
      renderExtras(result.data);
    } else {
      // Asked again with the next refresh; the server holds Ram's trouble
      // back for a while, so this doesn't hurry Ram.
      extrasAsked = false;
    }
  }

  function forgetExtras() {
    extrasAsked = false;
    renderExtras({});
    renderTrailerTires(null);
  }

  function renderExtras(extras) {
    renderRecalls(extras.recalls);
    renderRecallsLine(extras.recalls);
    renderAlarm(extras.alarm);
    renderTracking(extras.tracking);
    latestHealthReport = extras.healthReport || null;
    renderCheckEngineLight();
  }

  // Recalls

  // renderRecalls shows the open recalls on their own card. One dismissed
  // in Ram's app still shows: dismissing hides it there but doesn't fix it.
  function renderRecalls(recalls) {
    const open = recalls ? recalls.open : [];
    const card = byId('recalls-card');
    card.hidden = open.length === 0;
    if (card.hidden) {
      byId('recall-list').replaceChildren();
      return;
    }
    byId('recalls-title').textContent = open.length === 1 ? 'Open recall' : open.length + ' open recalls';
    byId('recall-list').replaceChildren(...open.map(recallItem));
  }

  // recallItem is one recall that opens on a tap to say what's wrong and
  // what to do. Ram's owner letters aren't linked: we can't vouch for them.
  function recallItem(recall) {
    const item = document.createElement('details');
    item.className = 'recall';

    const summary = document.createElement('summary');
    summary.className = 'recall-summary';
    const heading = document.createElement('span');
    heading.className = 'recall-heading';
    heading.append(recallTextBlock('span', 'recall-name', recall.title || 'Recall ' + (recall.recallNumber || recall.id)));
    const about = recallAboutText(recall);
    if (about) heading.append(recallTextBlock('span', 'recall-date', about));
    if (recall.dismissed) heading.append(recallTextBlock('span', 'recall-dismissed', "Dismissed in Ram's app"));
    summary.append(heading, recallChevron());
    item.append(summary);

    const body = document.createElement('div');
    body.className = 'recall-body';
    if (recall.conditionAndRisk) body.append(recallLabelledText("What's wrong", recall.conditionAndRisk));
    body.append(recallLabelledText('What to do', recall.repair || 'Book a free repair with a Ram dealer and mention the recall number.'));
    body.append(recallTextBlock('p', 'recall-numbers', recallNumbers(recall)));
    item.append(body);
    return item;
  }

  function recallAboutText(recall) {
    const parts = [];
    if (recall.kind) parts.push(recall.kind);
    if (recall.startedOn) parts.push(recallDateText(recall.startedOn));
    return parts.join(' · ');
  }

  function recallLabelledText(label, text) {
    const paragraph = document.createElement('p');
    paragraph.className = 'recall-text';
    const strong = document.createElement('strong');
    strong.textContent = label + ': ';
    paragraph.append(strong, text);
    return paragraph;
  }

  function recallTextBlock(tag, className, text) {
    const element = document.createElement(tag);
    element.className = className;
    element.textContent = text;
    return element;
  }

  function recallChevron() {
    const icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    icon.setAttribute('class', 'icon recall-chevron');
    icon.setAttribute('aria-hidden', 'true');
    const use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    use.setAttribute('href', '#i-forward');
    icon.append(use);
    return icon;
  }

  // The agency's number is the one a dealer asks for; Ram's own campaign
  // code helps too.
  function recallNumbers(recall) {
    const numbers = [];
    if (recall.recallNumber) numbers.push('Recall no. ' + recall.recallNumber);
    if (recall.id) numbers.push('Ram campaign ' + recall.id);
    return numbers.join(' · ');
  }

  // The day a recall started is shown as Ram's calendar day in UTC; in local
  // time an early-morning start could land on the day before.
  function recallDateText(isoTime) {
    return new Date(isoTime).toLocaleDateString(undefined, {
      year: 'numeric', month: 'short', day: 'numeric', timeZone: 'UTC',
    });
  }

  // renderRecallsLine sums the recalls up quietly under the hood, fixed ones
  // included, so "none open" is something you can see.
  function renderRecallsLine(recalls) {
    const line = byId('recalls-line');
    line.hidden = !recalls;
    if (!recalls) return;
    const parts = [recalls.open.length === 0 ? 'none open' : recalls.open.length + ' open'];
    if (recalls.fixed.length > 0) parts.push(recalls.fixed.length + ' fixed');
    line.textContent = 'Recalls: ' + parts.join(' · ');
    line.classList.toggle('worried', recalls.open.length > 0);
  }

  // The alarm, tracking and check engine light

  function renderAlarm(alarm) {
    const line = byId('alarm-line');
    line.hidden = !alarm;
    if (!alarm) return;
    if (alarm.alertsPaused) {
      line.textContent = 'Alarm alerts paused' + alarmPauseText(alarm);
      line.className = 'gauge-value';
    } else {
      line.textContent = 'Alarm alerts on';
      line.className = 'gauge-value happy';
    }
  }

  function alarmPauseText(alarm) {
    const length = alarmPauseLengths[(alarm.pausedFor || '').toUpperCase()];
    let text = length ? ' for ' + length : '';
    if (alarm.pausedSince) text += ' from ' + momentText(alarm.pausedSince);
    return text;
  }

  // Tracking only shows when it's on: that means the truck was reported
  // stolen, which is worth seeing; off is the everyday case.
  function renderTracking(tracking) {
    const line = byId('tracking-line');
    line.hidden = !tracking || !tracking.active;
    if (line.hidden) return;
    line.textContent = 'Stolen-vehicle tracking on' + (tracking.since ? ' since ' + momentText(tracking.since) : '');
  }

  function momentText(isoTime) {
    return new Date(isoTime).toLocaleString(undefined, {
      month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit',
    });
  }

  // renderCheckEngineLight adds the check engine light, from Ram's health
  // report, to the truck's own warning lights in app.js's line.
  function renderCheckEngineLight() {
    const health = latestTruck && latestTruck.status && latestTruck.status.health;
    if (!health) return;
    const checks = health.checks || [];
    const checkEngineLight = latestHealthReport && latestHealthReport.checkEngineLight;
    if (checkEngineLight === undefined || checkEngineLight === null) {
      renderWarningLights(checks);
      return;
    }
    renderWarningLights([{ name: 'checkEngine', warning: checkEngineLight }, ...checks]);
  }

  // Trailer tires

  // renderTrailerTires shows a trailer's tires on the tires card while Ram
  // reports them. Their names are Ram's own codes, since nobody has seen
  // what it calls them yet.
  function renderTrailerTires(tires) {
    const section = byId('trailer-tires');
    section.hidden = !tires || tires.length === 0;
    const list = byId('trailer-tire-list');
    if (section.hidden) {
      list.replaceChildren();
      return;
    }
    const worrying = tires.filter((tire) => tire.warning);
    const summary = byId('trailer-tires-text');
    summary.textContent = worrying.length === 0
      ? 'All happy'
      : 'Check ' + worrying.map((tire) => tire.position).join(', ');
    summary.className = 'gauge-value ' + (worrying.length === 0 ? 'happy' : 'worried');
    list.replaceChildren(...tires.map(trailerTireItem));
  }

  function trailerTireItem(tire) {
    const item = document.createElement('span');
    item.textContent = tire.position + ' ' + pressureText(tire.pressure) + tireStatusText(tire.status);
    item.classList.toggle('worried', tire.warning);
    return item;
  }
})();
