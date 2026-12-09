'use strict';

// Service reminders: a home card while something is coming due, with
// "Done it" and "Later", and the Service screen listing every item with
// how far along it is, when it's next due, its history, and forms to
// record a service or change how often. The report is worked out on the
// server from saved services and fuel readings, so asking for it never
// asks Ram. Uses app.js's api, byId, element, show, showToast and
// messageFor. It sits in a function so its names can't clash with the
// other scripts'.
(() => {
  // "Later" hides the card for a week, on this phone only.
  const snoozeKey = 'serviceSnoozed';
  const snoozeDays = 7;
  const daysInMonth = 30.44;
  const stateWords = {
    ok: 'OK', soon: 'Due soon', due: 'Due', overdue: 'Overdue', never: 'Not done yet', unknown: 'Needs a reading', off: 'Off',
  };
  const urgency = { soon: 1, due: 2, overdue: 3 };

  let report = null;
  let loading = null;
  let truckOdometer = null;
  let ramService = null;
  // Which item has which panel open ('record', 'edit' or 'history'), kept
  // across re-renders.
  let openPanel = null;
  let cameFrom = 'home';
  let armedForget = null;

  function setUpService() {
    document.addEventListener('ram:truck', (event) => {
      if (event.detail) {
        noteTruck(event.detail);
        loadService();
      } else {
        forgetService();
      }
    });
    byId('service-open').addEventListener('click', () => openService(null, 'home'));
    byId('service-card-done').addEventListener('click', recordFromCard);
    byId('service-card-later').addEventListener('click', snoozeCard);
    byId('service-back').addEventListener('click', closeService);
    byId('settings-service').addEventListener('click', () => openService(null, 'settings'));
    byId('service-add-open').addEventListener('click', openAddForm);
    byId('service-add-cancel').addEventListener('click', closeAddForm);
    byId('service-add').addEventListener('submit', addItem);
    byId('service-list').addEventListener('click', onListClick);
    byId('service-list').addEventListener('submit', onListSubmit);
    const forecast = element('p', 'card service-next service-forecast');
    forecast.id = 'service-forecast';
    forecast.hidden = true;
    byId('service-list').before(forecast);
    new MutationObserver(() => { if (!byId('settings').hidden) renderSettingsValue(); })
      .observe(byId('settings'), { attributes: true, attributeFilter: ['hidden'] });
  }

  // The overview's odometer is the newest there is; Ram's own service
  // reminder, when the truck sends one, rides along with its health.
  function noteTruck(truck) {
    const status = truck.status || {};
    const odometer = status.odometer;
    truckOdometer = odometer && /^km$/i.test(odometer.unit) ? odometer.value : null;
    const health = status.health || {};
    ramService = health.serviceIn || typeof health.serviceInDays === 'number'
      ? { distance: health.serviceIn || null, days: typeof health.serviceInDays === 'number' ? health.serviceInDays : null }
      : null;
  }

  function forgetService() {
    report = null;
    truckOdometer = null;
    ramService = null;
    byId('service-card').hidden = true;
  }

  async function loadService() {
    if (loading) return loading;
    loading = (async () => {
      const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
      const result = await api('GET', '/api/truck/service?zone=' + encodeURIComponent(zone));
      loading = null;
      if (!result.ok) {
        // The card stays as it was; the Service screen says so.
        if (!byId('service').hidden) setStatus(messageFor(result.error));
        return;
      }
      report = normalised(result.data);
      renderAll();
    })();
    return loading;
  }

  // Go sends an empty list as null, so lists are made lists here.
  function normalised(data) {
    const safe = data || {};
    const items = (safe.items || []).map((item) => ({ ...item, history: item.history || [] }));
    return {
      items,
      next: safe.next || null,
      odometer: typeof safe.odometer === 'number' ? safe.odometer : null,
      kmPerDay: typeof safe.kmPerDay === 'number' ? safe.kmPerDay : null,
      today: safe.today || todayText(),
    };
  }

  function renderAll() {
    renderCard();
    if (!byId('service').hidden) renderScreen();
    if (!byId('settings').hidden) renderSettingsValue();
  }

  // Words and numbers

  function kmText(km) {
    return Math.round(km).toLocaleString() + ' km';
  }

  function dateFrom(text) {
    const [year, month, day] = String(text).split('-').map(Number);
    return new Date(year, month - 1, day);
  }

  function dateText(text) {
    const date = dateFrom(text);
    const format = { month: 'short', day: 'numeric' };
    if (date.getFullYear() !== new Date().getFullYear()) format.year = 'numeric';
    return date.toLocaleDateString(undefined, format);
  }

  function todayText() {
    const now = new Date();
    return [now.getFullYear(), String(now.getMonth() + 1).padStart(2, '0'), String(now.getDate()).padStart(2, '0')].join('-');
  }

  function daysText(days) {
    if (days === 1) return 'tomorrow';
    if (days === -1) return 'yesterday';
    if (days === 0) return 'today';
    return days > 0 ? 'in ' + days + ' days' : Math.abs(days) + ' days ago';
  }

  function everyText(item) {
    const parts = [];
    if (typeof item.intervalKm === 'number') parts.push(kmText(item.intervalKm));
    if (typeof item.intervalMonths === 'number') parts.push(item.intervalMonths + (item.intervalMonths === 1 ? ' month' : ' months'));
    if (parts.length === 2) return 'Every ' + parts.join(' or ') + ', whichever comes first';
    return parts.length ? 'Every ' + parts[0] : '';
  }

  // nearerSide is the km or the months side, whichever comes first: by
  // date when the km side has an estimate, else as a share of each
  // interval.
  function nearerSide(item) {
    const hasKm = typeof item.kmLeft === 'number';
    const hasDays = typeof item.daysLeft === 'number';
    if (hasKm && hasDays && item.kmLeft > 0 && item.estimatedDate) {
      return item.estimatedDate <= item.dueDate ? 'km' : 'days';
    }
    if (hasKm && hasDays) {
      const kmShare = item.kmLeft / item.intervalKm;
      const dayShare = item.daysLeft / (item.intervalMonths * daysInMonth);
      return kmShare <= dayShare ? 'km' : 'days';
    }
    if (hasKm) return 'km';
    return hasDays ? 'days' : null;
  }

  // nextText says when the item is next due, by whichever side comes
  // first: "in about 1,200 km, around Jan 20" or "by Mar 9, in 12 days".
  function nextText(item) {
    const side = nearerSide(item);
    if (side === 'km') {
      if (item.kmLeft <= 0) return kmText(-item.kmLeft) + ' past due';
      const around = item.estimatedDate ? ', around ' + dateText(item.estimatedDate) : '';
      return 'In about ' + kmText(item.kmLeft) + around;
    }
    if (side === 'days') {
      if (item.daysLeft < 0) return 'Was due ' + dateText(item.dueDate) + ', ' + daysText(item.daysLeft);
      return 'By ' + dateText(item.dueDate) + ', ' + daysText(item.daysLeft);
    }
    if (item.state === 'never') return 'Say when it was last done, and the app keeps count.';
    if (item.state === 'unknown') return 'Add the odometer from the last service to count the km.';
    return '';
  }

  function lastText(item) {
    if (!item.lastDone) return '';
    const odometer = typeof item.lastDone.odometer === 'number' ? ' at ' + kmText(item.lastDone.odometer) : '';
    return 'Last done ' + dateText(item.lastDone.date) + odometer;
  }

  function headline(item) {
    if (item.state === 'overdue') return item.name + ' is overdue';
    if (item.state === 'due') return item.name + ' is due';
    return item.name + ' is due soon';
  }

  function ramServiceText() {
    if (!ramService) return '';
    const parts = [];
    if (ramService.distance) parts.push('in ' + Math.round(ramService.distance.value).toLocaleString() + ' ' + ramService.distance.unit);
    if (ramService.days !== null) parts.push(daysText(Math.round(ramService.days)));
    return "Ram's own reminder: service " + parts.join(', ');
  }

  // The home card

  function snoozed() {
    try {
      return JSON.parse(localStorage.getItem(snoozeKey) || '{}') || {};
    } catch {
      return {};
    }
  }

  function isSnoozed(item) {
    const until = snoozed()[item.id];
    return typeof until === 'number' && until > Date.now();
  }

  // mostPressing is the item most in need of doing that isn't snoozed.
  function mostPressing() {
    const pressing = report.items.filter((item) => urgency[item.state] && item.enabled && !isSnoozed(item));
    pressing.sort((a, b) => urgency[b.state] - urgency[a.state] || (b.progress || 0) - (a.progress || 0));
    return pressing[0] || null;
  }

  function renderCard() {
    const item = report ? mostPressing() : null;
    const card = byId('service-card');
    card.hidden = !item;
    if (!item) return;
    card.dataset.item = item.id;
    for (const state of Object.keys(urgency)) card.classList.toggle('service-' + state, item.state === state);
    byId('service-card-title').textContent = headline(item);
    byId('service-card-detail').textContent = nextText(item);
  }

  function snoozeCard() {
    const id = byId('service-card').dataset.item;
    const kept = snoozed();
    kept[id] = Date.now() + snoozeDays * 86400000;
    localStorage.setItem(snoozeKey, JSON.stringify(kept));
    renderCard();
    showToast("It'll be back in a week, or sooner on the Service screen.", { tone: 'info', title: 'Reminder hidden for now' });
  }

  function recordFromCard() {
    openService(Number(byId('service-card').dataset.item), 'home');
  }

  // The Service screen

  function openService(recordItemID, from) {
    cameFrom = from;
    openPanel = recordItemID ? { id: recordItemID, panel: 'record' } : null;
    byId('service-back').setAttribute('aria-label', from === 'settings' ? 'Back to settings' : 'Back to the truck');
    show('service');
    scrollTo(0, 0);
    closeAddForm();
    if (report) renderScreen();
    else setStatus('Getting your reminders…');
    loadService();
  }

  function closeService() {
    show(cameFrom === 'settings' ? 'settings' : 'home');
    scrollTo(0, 0);
  }

  function setStatus(text) {
    byId('service-status').textContent = text || '';
    byId('service-status').hidden = !text;
  }

  function renderScreen() {
    setStatus('');
    renderForecast();
    byId('service-list').replaceChildren(...report.items.map(itemCard));
    byId('service-odometer').textContent = odometerNote();
    focusOpenForm();
  }

  // The forecast card above the list: the one item the server says is
  // next, by its date or else the km left.
  function renderForecast() {
    const forecast = byId('service-forecast');
    const next = report.next;
    forecast.hidden = !next;
    if (!next) return;
    forecast.className = 'card service-next service-forecast' + (urgency[next.state] ? ' service-' + next.state : '');
    forecast.textContent = forecastText(next);
  }

  function forecastText(next) {
    const date = next.estimatedDate || next.dueDate;
    if (date) return 'Next up: ' + next.name + ' due around ' + dateText(date);
    if (typeof next.kmLeft === 'number') {
      return next.kmLeft > 0
        ? 'Next up: ' + next.name + ', ' + kmText(next.kmLeft) + ' left'
        : 'Next up: ' + next.name + ', ' + kmText(-next.kmLeft) + ' past due';
    }
    if (typeof next.daysLeft === 'number') return 'Next up: ' + next.name + ', ' + daysText(next.daysLeft);
    return 'Next up: ' + next.name;
  }

  function odometerNote() {
    const odometer = currentOdometer();
    if (odometer === null) return 'The km side starts counting once the truck reports its odometer.';
    const pace = report.kmPerDay !== null ? ' You drive about ' + kmText(report.kmPerDay) + ' a day.' : '';
    return 'Odometer ' + kmText(odometer) + '.' + pace;
  }

  function currentOdometer() {
    return truckOdometer !== null ? truckOdometer : report.odometer;
  }

  function itemCard(item) {
    const card = element('article', 'card service-item service-' + item.state);
    card.dataset.item = item.id;
    const head = element('div', 'service-item-head');
    head.append(element('h2', 'service-item-name', item.name), element('span', 'service-chip', stateWords[item.state] || ''));
    card.append(head);
    if (typeof item.progress === 'number' && item.enabled) card.append(progressBar(item));
    appendLine(card, 'service-next', nextText(item));
    appendLine(card, 'muted service-line', lastText(item));
    appendLine(card, 'muted service-line', everyText(item));
    if (item.kind === 'oil' && ramService) appendLine(card, 'service-ram-line', ramServiceText());
    card.append(itemActions(item));
    const panel = openPanel && openPanel.id === item.id ? openPanel.panel : null;
    if (panel === 'record') card.append(recordForm(item));
    if (panel === 'edit') card.append(editForm(item));
    if (panel === 'history') card.append(historyList(item));
    return card;
  }

  function appendLine(card, className, text) {
    if (text) card.append(element('p', className, text));
  }

  function progressBar(item) {
    const bar = element('div', 'service-bar');
    bar.setAttribute('role', 'img');
    bar.setAttribute('aria-label', Math.round(item.progress * 100) + '% of the way to due');
    const fill = element('div', 'service-bar-fill');
    fill.style.setProperty('--progress', String(Math.min(1, Math.max(0, item.progress))));
    bar.append(fill);
    return bar;
  }

  function itemActions(item) {
    const actions = element('div', 'service-item-actions');
    actions.append(actionButton(item.state === 'never' ? 'Add the last time' : 'Done it', 'record', item, 'pill-button pill-mint'));
    actions.append(actionButton('Change', 'edit', item, 'pill-button'));
    if (item.history.length) actions.append(actionButton('History (' + item.history.length + ')', 'history', item, 'pill-button'));
    return actions;
  }

  function actionButton(text, panel, item, className) {
    const button = element('button', className, text);
    button.type = 'button';
    button.dataset.panel = panel;
    button.setAttribute('aria-expanded', String(Boolean(openPanel && openPanel.id === item.id && openPanel.panel === panel)));
    return button;
  }

  function field(labelText, input) {
    const label = element('label', '', labelText);
    label.append(input);
    return label;
  }

  function textInput(name, value, { mode = 'text', placeholder = '', maxLength = 0 } = {}) {
    const input = element('input');
    input.name = name;
    input.type = 'text';
    input.autocomplete = 'off';
    input.inputMode = mode;
    if (placeholder) input.placeholder = placeholder;
    if (maxLength) input.maxLength = maxLength;
    if (value !== null && value !== undefined) input.value = value;
    return input;
  }

  function recordForm(item) {
    const form = element('form', 'service-form service-panel');
    form.dataset.form = 'record';
    const date = element('input');
    date.name = 'date';
    date.type = 'date';
    date.required = true;
    date.max = report.today;
    date.value = report.today;
    const odometer = currentOdometer();
    form.append(
      element('h3', 'service-form-title', item.state === 'never' ? 'When was it last done?' : 'When was it done?'),
      field('Date', date),
      field('Odometer (km)', textInput('odometer', odometer !== null ? Math.round(odometer) : '', { mode: 'numeric', placeholder: '12,000' })),
      field('Note (optional)', textInput('note', '', { placeholder: 'Like the shop', maxLength: 80 })),
      formActions('Save'),
    );
    return form;
  }

  function editForm(item) {
    const form = element('form', 'service-form service-panel');
    form.dataset.form = 'edit';
    const grid = element('div', 'service-form-grid');
    grid.append(
      field('Every (km)', textInput('km', typeof item.intervalKm === 'number' ? Math.round(item.intervalKm) : '', { mode: 'numeric', placeholder: 'No km' })),
      field('Or months', textInput('months', typeof item.intervalMonths === 'number' ? item.intervalMonths : '', { mode: 'numeric', placeholder: 'No months' })),
    );
    const enabled = element('input');
    enabled.type = 'checkbox';
    enabled.name = 'enabled';
    enabled.checked = item.enabled;
    const toggle = element('label', 'service-toggle');
    toggle.append(enabled, element('span', '', 'Remind me about this'));
    form.append(
      element('h3', 'service-form-title', 'How often'),
      field('Name', textInput('name', item.name, { maxLength: 40 })),
      grid,
      toggle,
      formActions('Save'),
    );
    return form;
  }

  function formActions(saveText) {
    const actions = element('div', 'service-form-actions');
    const cancel = element('button', 'secondary', 'Cancel');
    cancel.type = 'button';
    cancel.dataset.panel = 'close';
    const save = element('button', 'primary', saveText);
    save.type = 'submit';
    actions.append(cancel, save);
    return actions;
  }

  function historyList(item) {
    const list = element('ul', 'service-history service-panel');
    for (const done of item.history) {
      const row = element('li', 'service-history-row');
      const words = element('span', 'service-history-text', dateText(done.date)
        + (typeof done.odometer === 'number' ? ' · ' + kmText(done.odometer) : ''));
      if (done.note) words.append(element('span', 'muted service-history-note', done.note));
      const remove = element('button', 'link-button service-forget', armedForget === done.id ? 'Tap again to remove' : 'Remove');
      remove.type = 'button';
      remove.dataset.record = done.id;
      row.append(words, remove);
      list.append(row);
    }
    return list;
  }

  function focusOpenForm() {
    const first = byId('service-list').querySelector('.service-panel input:not([type="checkbox"])');
    if (first) first.focus({ preventScroll: false });
  }

  function onListClick(event) {
    const forget = event.target.closest('.service-forget');
    if (forget) {
      forgetRecord(Number(forget.dataset.record));
      return;
    }
    const button = event.target.closest('button[data-panel]');
    if (!button) return;
    const id = Number(button.closest('.service-item').dataset.item);
    const panel = button.dataset.panel;
    const sameOpen = openPanel && openPanel.id === id && openPanel.panel === panel;
    openPanel = panel === 'close' || sameOpen ? null : { id, panel };
    armedForget = null;
    renderScreen();
  }

  function onListSubmit(event) {
    event.preventDefault();
    const form = event.target;
    const id = Number(form.closest('.service-item').dataset.item);
    if (form.dataset.form === 'record') saveRecord(id, form);
    else saveItem(id, form);
  }

  // "20,000" or "20 000" from a phone is twenty thousand; empty is none.
  function wholeNumberFrom(text) {
    const cleaned = String(text || '').replace(/[\s,._]/g, '');
    if (cleaned === '') return null;
    return /^\d+$/.test(cleaned) ? Number(cleaned) : NaN;
  }

  async function saveRecord(id, form) {
    const odometer = wholeNumberFrom(form.elements.odometer.value);
    if (Number.isNaN(odometer)) {
      showToast('Use whole km, like 12,000, or leave it empty.', { tone: 'problem', title: "That isn't an odometer reading" });
      return;
    }
    const done = { date: form.elements.date.value, note: form.elements.note.value };
    if (odometer !== null) done.odometer = odometer;
    const result = await api('POST', '/api/truck/service/items/' + id + '/done', done);
    if (!result.ok) {
      if (result.status !== 401) showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't save the service" });
      return;
    }
    openPanel = null;
    const item = report.items.find((each) => each.id === id);
    showToast('The count starts again from ' + dateText(result.data.date) + '.', { tone: 'good', title: (item ? item.name : 'Service') + ' done' });
    await loadService();
  }

  async function saveItem(id, form) {
    const change = intervalsFrom(form);
    if (!change) return;
    change.name = form.elements.name.value;
    change.enabled = form.elements.enabled.checked;
    const result = await api('PUT', '/api/truck/service/items/' + id, change);
    if (!result.ok) {
      if (result.status !== 401) showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't save the reminder" });
      return;
    }
    openPanel = null;
    showToast(result.data.enabled ? everyText(result.data) + '.' : "You won't be reminded about it.", { tone: 'good', title: result.data.name + ' saved' });
    await loadService();
  }

  // intervalsFrom reads the km and months boxes, saying so when either
  // isn't a whole number.
  function intervalsFrom(form) {
    const km = wholeNumberFrom(form.elements.km.value);
    const months = wholeNumberFrom(form.elements.months.value);
    if (Number.isNaN(km) || Number.isNaN(months)) {
      showToast('Use whole numbers, like 8,000 km or 6 months.', { tone: 'problem', title: "That isn't an interval" });
      return null;
    }
    return { intervalKm: km, intervalMonths: months };
  }

  async function forgetRecord(recordID) {
    if (armedForget !== recordID) {
      armedForget = recordID;
      renderScreen();
      return;
    }
    armedForget = null;
    const result = await api('DELETE', '/api/truck/service/records/' + recordID);
    if (!result.ok) {
      if (result.status !== 401) showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't take it off" });
      return;
    }
    showToast('That service is off the history.', { tone: 'good', title: 'Taken off' });
    await loadService();
  }

  // Adding a reminder of your own

  function openAddForm() {
    byId('service-add').hidden = false;
    byId('service-add-name').focus();
  }

  function closeAddForm() {
    byId('service-add').reset();
    byId('service-add').hidden = true;
  }

  async function addItem(event) {
    event.preventDefault();
    const form = byId('service-add');
    const change = intervalsFrom({ elements: { km: byId('service-add-km'), months: byId('service-add-months') } });
    if (!change) return;
    change.name = byId('service-add-name').value;
    const result = await api('POST', '/api/truck/service/items', change);
    if (!result.ok) {
      if (result.status !== 401) showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't add the reminder" });
      return;
    }
    form.reset();
    form.hidden = true;
    showToast('Say when it was last done, and the app keeps count.', { tone: 'good', title: result.data.name + ' added' });
    await loadService();
  }

  // Settings

  function renderSettingsValue() {
    if (!report) {
      byId('settings-service-value').textContent = '';
      return;
    }
    const pressing = report.items.filter((item) => urgency[item.state] && item.enabled).length;
    byId('settings-service-value').textContent = pressing ? pressing + ' coming due' : 'All good';
  }

  setUpService();
})();
