'use strict';

// Fuel spending: the home card with this month's spend and a nudge to
// price a new fill-up, the Fuel screen with fill-ups by month, what each
// drive's fuel cost on the journey screen, and the tank and currency in
// Settings. The report is worked out on the server from saved readings,
// trips and prices, so asking for it never asks Ram. A read receipt
// (receipts.js) fills in the form for its fill-up through ram:receipt-use;
// once that's saved, ram:receipt-used lets the scan go. Each render fires
// ram:fuel with the report. Uses app.js's api,
// byId, element, show, showToast, messageFor and clockText. It sits in a
// function so its names can't clash with the other scripts'.
(() => {
  // A fill-up is "Tuesday" for a week, then a date.
  const namedDaysFor = 6;

  // The fuel check's reason codes in plain words.
  const fuelCheckReasons = {
    short_trips: 'more short trips',
    smoothness: 'rougher driving',
    winter: 'cold weather',
  };

  let report = null;
  let loading = null;
  let journeyTripID = null;
  let askKind = 'litre';

  function setUpFuel() {
    document.addEventListener('ram:truck', (event) => {
      if (event.detail) loadFuel();
      else forgetFuel();
    });
    document.addEventListener('ram:journey', (event) => showJourneyCost(event.detail && event.detail.trip));
    document.addEventListener('ram:receipt-use', useReceipt);
    byId('fuel-open').addEventListener('click', openFuel);
    byId('fuel-back').addEventListener('click', closeFuel);
    byId('fuel-ask').addEventListener('submit', savePriceAsked);
    byId('fuel-ask-kind').addEventListener('click', chooseAskKind);
    byId('fuel-ask-dismiss').addEventListener('click', dismissAsked);
    byId('fuel-add-open').addEventListener('click', () => openAddForm(null));
    byId('fuel-add-cancel').addEventListener('click', closeAddForm);
    byId('fuel-add').addEventListener('submit', addFillUp);
    byId('fuel-months').addEventListener('click', onMonthsClick);
    byId('fuel-months').addEventListener('submit', onRowPriceSubmit);
    byId('fuel-settings').addEventListener('submit', saveSettings);
    setUpInsights();
    new MutationObserver(() => { if (!byId('settings').hidden) fillSettings(); })
      .observe(byId('settings'), { attributes: true, attributeFilter: ['hidden'] });
  }

  // The two insights sit just above the months; index.html has no room
  // for them, so they're built here.
  function setUpInsights() {
    if (byId('fuel-insights')) return;
    const insights = element('div', 'fuel-insights');
    insights.id = 'fuel-insights';
    byId('fuel-months').before(insights);
  }

  function forgetFuel() {
    report = null;
    byId('fuel-card').hidden = true;
    announceFuel();
  }

  function announceFuel() {
    document.dispatchEvent(new CustomEvent('ram:fuel', { detail: report }));
  }

  async function loadFuel() {
    if (loading) return loading;
    loading = (async () => {
      const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
      const result = await api('GET', '/api/truck/fuel?zone=' + encodeURIComponent(zone));
      loading = null;
      if (!result.ok) {
        // The card simply stays as it was; the Fuel screen says so.
        if (!byId('fuel').hidden) setStatus(messageFor(result.error));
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
    return {
      currency: safe.currency || 'CAD',
      currencies: safe.currencies || ['CAD'],
      tankLitres: typeof safe.tankLitres === 'number' ? safe.tankLitres : null,
      fillUps: safe.fillUps || [],
      months: safe.months || [],
      askPrice: safe.askPrice || null,
      tripCosts: safe.tripCosts || {},
      nextFillUp: safe.nextFillUp || null,
      fuelCheck: safe.fuelCheck || null,
    };
  }

  function renderAll() {
    renderCard();
    renderInsights();
    if (!byId('fuel').hidden) renderMonths();
    if (journeyTripID) renderJourneyCost();
    if (!byId('settings').hidden) fillSettings();
    announceFuel();
  }

  // Numbers

  function money(amount) {
    try {
      return new Intl.NumberFormat(undefined, { style: 'currency', currency: report.currency }).format(amount);
    } catch {
      return amount.toFixed(2) + ' ' + report.currency;
    }
  }

  function litresText(fillUp) {
    if (typeof fillUp.litres === 'number') {
      return (fillUp.litresEstimated ? 'about ' : '') + fillUp.litres.toFixed(1) + ' L';
    }
    if (typeof fillUp.percentAdded === 'number') return '+' + Math.round(fillUp.percentAdded) + '% of the tank';
    return '';
  }

  function distanceText(fillUp) {
    if (typeof fillUp.distanceSincePrevious !== 'number') return '';
    return Math.round(fillUp.distanceSincePrevious).toLocaleString() + ' km since the last fill-up';
  }

  // "1,55" from a phone set to a comma decimal is the same as "1.55".
  function amountFrom(text) {
    const cleaned = String(text || '').trim().replace(/[^\d.,]/g, '').replace(',', '.');
    if (cleaned === '') return null;
    const value = Number(cleaned);
    return Number.isFinite(value) && value > 0 ? value : NaN;
  }

  function fillUpDay(moment) {
    const day = dayText(moment);
    if (day === 'Today' || day === 'Yesterday') return day.toLowerCase();
    const daysAgo = (Date.now() - moment.getTime()) / 86400000;
    if (daysAgo < namedDaysFor) return 'on ' + moment.toLocaleDateString(undefined, { weekday: 'long' });
    return 'on ' + moment.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
  }

  // The home card

  function renderCard() {
    const thisMonth = report.months[0] || { spend: 0, fillUps: 0 };
    byId('fuel-card').hidden = false;
    byId('fuel-spend').textContent = money(thisMonth.spend || 0);
    byId('fuel-per100').textContent = per100Text(thisMonth);
    renderAsk();
  }

  function per100Text(month) {
    if (typeof month.costPer100 === 'number') return money(month.costPer100) + ' per 100 km driven';
    if (!report.fillUps.length) return 'No fill-ups spotted yet';
    return 'Add what your fill-ups cost to see it per 100 km';
  }

  function renderAsk() {
    const asked = report.askPrice;
    const form = byId('fuel-ask');
    form.hidden = !asked;
    form.dataset.fillUpId = asked ? String(asked.id) : '';
    if (form.dataset.receiptFillUp && form.dataset.receiptFillUp !== form.dataset.fillUpId) {
      // A receipt's price for the fill-up asked about before.
      byId('fuel-ask-amount').value = '';
      forgetAskReceipt();
    }
    if (!asked) return;
    const amount = litresText(asked);
    byId('fuel-ask-text').textContent =
      'Looks like you filled up ' + fillUpDay(new Date(asked.at)) + (amount ? ' (' + amount + ')' : '') + '. What did it cost?';
    renderAskKind();
  }

  function chooseAskKind(event) {
    const button = event.target.closest('[data-kind]');
    if (!button) return;
    askKind = button.dataset.kind;
    renderAskKind();
  }

  function renderAskKind() {
    for (const button of byId('fuel-ask-kind').querySelectorAll('[data-kind]')) {
      button.setAttribute('aria-checked', String(button.dataset.kind === askKind));
    }
    byId('fuel-ask-label').textContent = askKind === 'litre' ? 'Price per litre' : 'Total paid';
    byId('fuel-ask-amount').placeholder = askKind === 'litre' ? '1.55' : '93.00';
  }

  async function savePriceAsked(event) {
    event.preventDefault();
    const asked = report && report.askPrice;
    if (!asked) return;
    const amount = amountFrom(byId('fuel-ask-amount').value);
    if (!amount) {
      showToast('Type the amount, like 1.55.', { tone: 'problem', title: "That isn't a price" });
      return;
    }
    const change = askKind === 'litre' ? { pricePerLitre: amount } : { totalPaid: amount };
    const receipt = byId('fuel-ask').dataset.receipt;
    if (await changeFillUp(asked.id, change, 'Fill-up priced')) {
      byId('fuel-ask-amount').value = '';
      forgetAskReceipt();
      if (receipt) receiptUsed(receipt);
    }
  }

  function forgetAskReceipt() {
    delete byId('fuel-ask').dataset.receipt;
    delete byId('fuel-ask').dataset.receiptFillUp;
  }

  async function dismissAsked() {
    const asked = report && report.askPrice;
    if (asked) await changeFillUp(asked.id, { dismissed: true }, 'Hidden from your fill-ups');
  }

  async function changeFillUp(id, change, savedTitle) {
    const result = await api('PUT', '/api/truck/fuel/fill-ups/' + encodeURIComponent(id), change);
    if (!result.ok) {
      if (result.status !== 401) showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't save the fill-up" });
      return false;
    }
    showToast(savedMessage(change), { tone: 'good', title: savedTitle });
    await loadFuel();
    return true;
  }

  function savedMessage(change) {
    if (change.dismissed) return 'It no longer counts toward your spending.';
    return "It's in this month's spending.";
  }

  // The two insights at the top of the Fuel screen.

  function renderInsights() {
    setUpInsights();
    const area = byId('fuel-insights');
    const cards = [nextFillUpCard(report.nextFillUp), fuelCheckCard(report.fuelCheck)];
    area.hidden = cards.every((card) => card.hidden);
    area.replaceChildren(...cards);
  }

  function nextFillUpCard(next) {
    const card = element('article', 'card fuel-insight');
    card.append(element('h2', 'card-title', 'Next fill-up'));
    const text = next ? nextFillUpText(next) : '';
    card.hidden = !text;
    if (text) card.append(element('p', 'muted fuel-insight-text', text));
    return card;
  }

  function nextFillUpText(next) {
    if (next.fullTank) return "The tank's about full — no fill-up needed yet.";
    const range = typeof next.rangeKm === 'number' ? Math.round(next.rangeKm).toLocaleString() : null;
    const days = typeof next.daysLeft === 'number' ? Math.round(next.daysLeft) : null;
    let text = '';
    if (range !== null) text = 'About ' + range + ' km left';
    if (days !== null) {
      const daysText = days <= 0 ? 'under a day' : days + (days === 1 ? ' day' : ' days');
      text += (text ? ', ' : 'About ') + daysText + ' of driving';
    }
    if (typeof next.costToFill === 'number') {
      const price = typeof next.pricePerLitre === 'number' ? ' at ' + money(next.pricePerLitre) + '/L' : '';
      text += (text ? '. ' : '') + 'A fill-up costs about ' + money(next.costToFill) + price;
    }
    return text ? text + '.' : '';
  }

  function fuelCheckCard(check) {
    const card = element('article', 'card fuel-insight');
    card.append(element('h2', 'card-title', 'Fuel check'));
    card.hidden = !check;
    if (check) card.append(element('p', 'muted fuel-insight-text', fuelCheckText(check)));
    return card;
  }

  function fuelCheckText(check) {
    const worse = Math.max(1, Math.round(check.percentWorse));
    const text = 'Fuel use is up about ' + worse + '% on the 30 days before.';
    const reasons = (check.reasons || []).map((reason) => fuelCheckReasons[reason]).filter(Boolean);
    if (reasons.length) return text + ' Worth checking: ' + reasons.join(', ') + '.';
    return text + ' Worth a look.';
  }

  // The Fuel screen

  function openFuel() {
    show('fuel');
    scrollTo(0, 0);
    closeAddForm();
    if (report) {
      renderInsights();
      renderMonths();
    } else {
      setStatus('Getting your fill-ups…');
    }
    loadFuel();
  }

  function closeFuel() {
    show('home');
    scrollTo(0, 0);
  }

  function setStatus(text) {
    byId('fuel-status').textContent = text || '';
    byId('fuel-status').hidden = !text;
  }

  function renderMonths() {
    setStatus(report.fillUps.length ? '' : "No fill-ups yet. The app spots them in the truck's reports, or add one yourself.");
    const list = byId('fuel-months');
    list.replaceChildren(...report.months.map(monthSection));
  }

  function monthSection(month) {
    const section = element('section', 'card fuel-month');
    const start = new Date(month.month + '-01T12:00:00');
    const head = element('div', 'fuel-month-head');
    head.append(
      element('h2', 'fuel-section-title', start.toLocaleDateString(undefined, { month: 'long', year: 'numeric' })),
      element('span', 'fuel-month-spend', money(month.spend || 0)),
    );
    section.append(head, monthFacts(month));
    const fillUps = report.fillUps.filter((fillUp) => sameMonth(fillUp.at, month.month));
    if (fillUps.length) {
      const rows = element('ul', 'fuel-rows');
      rows.append(...fillUps.map(fillUpRow));
      section.append(rows);
    }
    return section;
  }

  // The server cuts months in this phone's time zone; the fill-up's time is
  // UTC, so its month is worked out the same way here.
  function sameMonth(at, month) {
    const moment = new Date(at);
    const local = moment.getFullYear() + '-' + String(moment.getMonth() + 1).padStart(2, '0');
    return local === month;
  }

  function monthFacts(month) {
    const facts = element('ul', 'fuel-facts');
    const add = (text, className) => facts.append(element('li', 'fuel-fact ' + (className || ''), text));
    add(month.fillUps === 1 ? '1 fill-up' : (month.fillUps || 0) + ' fill-ups');
    if (month.litres) add(month.litres.toFixed(0) + ' L');
    if (typeof month.costPer100 === 'number') add(money(month.costPer100) + ' / 100 km', 'fuel-fact-strong');
    if (month.workCost) add('Work drives ' + money(month.workCost), 'fuel-fact-work');
    if (month.unpriced) add(month.unpriced + ' to price', 'fuel-fact-watch');
    return facts;
  }

  function fillUpRow(fillUp) {
    const row = element('li', 'fuel-row' + (fillUp.dismissed ? ' fuel-row-hidden' : ''));
    row.dataset.id = String(fillUp.id);
    const moment = new Date(fillUp.at);
    const text = element('div', 'fuel-row-text');
    const detail = [clockText(moment), distanceText(fillUp), litresText(fillUp), fillUp.manual ? 'added by you' : '']
      .filter(Boolean).join(' · ');
    text.append(
      element('p', 'fuel-row-when', dayText(moment)),
      element('p', 'muted fuel-row-detail', fillUp.dismissed ? 'Hidden: not counted' : detail),
    );
    const side = element('div', 'fuel-row-side');
    if (fillUp.dismissed) {
      side.append(rowButton('Count it', 'restore'));
    } else {
      if (typeof fillUp.cost === 'number') side.append(element('span', 'fuel-row-cost', money(fillUp.cost)));
      side.append(rowButton(hasPrice(fillUp) ? 'Change' : 'Add price', 'edit'));
    }
    row.append(text, side);
    return row;
  }

  function hasPrice(fillUp) {
    return typeof fillUp.pricePerLitre === 'number' || typeof fillUp.totalPaid === 'number';
  }

  function rowButton(label, action) {
    const button = element('button', 'pill-button fuel-row-button', label);
    button.type = 'button';
    button.dataset.action = action;
    return button;
  }

  function onMonthsClick(event) {
    const button = event.target.closest('button[data-action]');
    if (!button) return;
    const row = button.closest('.fuel-row');
    const fillUp = report.fillUps.find((each) => String(each.id) === row.dataset.id);
    if (!fillUp) return;
    if (button.dataset.action === 'restore') changeFillUp(fillUp.id, priceOf(fillUp), 'Counted again');
    if (button.dataset.action === 'edit') openRowEditor(row, fillUp);
    if (button.dataset.action === 'hide') changeFillUp(fillUp.id, { ...priceOf(fillUp), dismissed: true }, 'Hidden from your fill-ups');
    if (button.dataset.action === 'cancel') renderMonths();
  }

  function priceOf(fillUp) {
    const price = {};
    if (typeof fillUp.totalPaid === 'number') price.totalPaid = fillUp.totalPaid;
    else if (typeof fillUp.pricePerLitre === 'number') price.pricePerLitre = fillUp.pricePerLitre;
    return price;
  }

  // fromReceipt is a receipt's price, which goes in instead of the saved one.
  function openRowEditor(row, fillUp, fromReceipt) {
    for (const open of byId('fuel-months').querySelectorAll('.fuel-row-editor')) open.remove();
    const editor = element('form', 'fuel-row-editor');
    const usesTotal = fromReceipt ? fromReceipt.name === 'totalPaid' : typeof fillUp.totalPaid === 'number';
    const label = element('label', 'fuel-money', usesTotal ? 'Total paid' : 'Price per litre');
    const input = element('input');
    input.type = 'text';
    input.inputMode = 'decimal';
    input.autocomplete = 'off';
    input.name = usesTotal ? 'totalPaid' : 'pricePerLitre';
    input.value = usesTotal ? fillUp.totalPaid : (fillUp.pricePerLitre ? fillUp.pricePerLitre.toFixed(3) : '');
    if (fromReceipt) {
      input.value = fromReceipt.text;
      editor.dataset.receipt = String(fromReceipt.scanID);
    }
    input.placeholder = usesTotal ? '93.00' : '1.55';
    label.append(input);
    const save = element('button', 'primary fuel-row-save', 'Save');
    save.type = 'submit';
    const actions = element('div', 'fuel-row-actions');
    actions.append(rowButton('Not a fill-up', 'hide'), rowButton('Cancel', 'cancel'));
    editor.append(label, save, actions);
    editor.dataset.id = String(fillUp.id);
    row.append(editor);
    input.focus();
  }

  async function onRowPriceSubmit(event) {
    const editor = event.target.closest('.fuel-row-editor');
    if (!editor) return;
    event.preventDefault();
    const input = editor.querySelector('input');
    const amount = amountFrom(input.value);
    if (amount === null || Number.isNaN(amount)) {
      showToast('Type the amount, like 1.55.', { tone: 'problem', title: "That isn't a price" });
      return;
    }
    const receipt = editor.dataset.receipt;
    if (await changeFillUp(Number(editor.dataset.id), { [input.name]: amount }, 'Fill-up priced') && receipt) {
      receiptUsed(receipt);
    }
  }

  // Adding a fill-up the readings missed

  function openAddForm(fromScan) {
    const form = byId('fuel-add');
    form.reset();
    byId('fuel-add-when').value = localInputValue(new Date());
    delete form.dataset.receipt;
    if (fromScan) fillAddFormFrom(fromScan);
    form.hidden = false;
    byId('fuel-add-open').hidden = true;
    byId('fuel-add-litres').focus();
  }

  function closeAddForm() {
    byId('fuel-add').hidden = true;
    byId('fuel-add-open').hidden = false;
    delete byId('fuel-add').dataset.receipt;
  }

  // A receipt's printed time is already the wall time datetime-local wants.
  function fillAddFormFrom(scan) {
    byId('fuel-add-when').value = scan.at || localInputValue(new Date(scan.scannedAt));
    if (typeof scan.litres === 'number') byId('fuel-add-litres').value = String(scan.litres);
    if (typeof scan.pricePerLitre === 'number') byId('fuel-add-price').value = scan.pricePerLitre.toFixed(3);
    if (typeof scan.totalPaid === 'number') byId('fuel-add-total').value = scan.totalPaid.toFixed(2);
    byId('fuel-add').dataset.receipt = String(scan.id);
  }

  // datetime-local wants the phone's own wall time, without a zone.
  function localInputValue(moment) {
    const shifted = new Date(moment.getTime() - moment.getTimezoneOffset() * 60000);
    return shifted.toISOString().slice(0, 16);
  }

  async function addFillUp(event) {
    event.preventDefault();
    const when = new Date(byId('fuel-add-when').value);
    const fillUp = { at: when.toISOString() };
    const fields = { litres: 'fuel-add-litres', pricePerLitre: 'fuel-add-price', totalPaid: 'fuel-add-total' };
    for (const [name, id] of Object.entries(fields)) {
      const amount = amountFrom(byId(id).value);
      if (Number.isNaN(amount)) {
        showToast('Use numbers like 60 or 1.55.', { tone: 'problem', title: "Couldn't add the fill-up" });
        return;
      }
      if (amount !== null) fillUp[name] = amount;
    }
    const receipt = byId('fuel-add').dataset.receipt;
    const result = await api('POST', '/api/truck/fuel/fill-ups', fillUp);
    if (!result.ok) {
      if (result.status !== 401) showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't add the fill-up" });
      return;
    }
    closeAddForm();
    if (receipt) receiptUsed(receipt);
    showToast("It's in your fill-ups.", { tone: 'good', title: 'Fill-up added' });
    loadFuel();
  }

  // From a receipt

  // useReceipt puts a read receipt's numbers in the form for its fill-up:
  // the home card's question when that's the one asked about (onHome),
  // else the fill-up's row on the Fuel screen, else a new fill-up. Nothing
  // is saved until the owner checks it and taps Save.
  function useReceipt(event) {
    const scan = event.detail && event.detail.scan;
    if (!scan || !report) return;
    if (event.detail.onHome) {
      fillAskFrom(scan);
      return;
    }
    const fillUp = report.fillUps.find((each) => each.id === scan.fillUpId && !each.dismissed);
    showFuelAsIs();
    if (fillUp) openRowFrom(scan, fillUp);
    else openAddForm(scan);
  }

  // A total is what was really paid; the litres the truck saw are a guess.
  function receiptPrice(scan) {
    if (typeof scan.totalPaid === 'number') return { name: 'totalPaid', text: scan.totalPaid.toFixed(2), scanID: scan.id };
    if (typeof scan.pricePerLitre === 'number') return { name: 'pricePerLitre', text: scan.pricePerLitre.toFixed(3), scanID: scan.id };
    return null;
  }

  function fillAskFrom(scan) {
    const form = byId('fuel-ask');
    const asked = report.askPrice;
    const price = receiptPrice(scan);
    if (!asked || asked.id !== scan.fillUpId || !price || form.dataset.receipt === String(scan.id)) return;
    askKind = price.name === 'totalPaid' ? 'total' : 'litre';
    renderAskKind();
    byId('fuel-ask-amount').value = price.text;
    form.dataset.receipt = String(scan.id);
    form.dataset.receiptFillUp = String(asked.id);
  }

  // The Fuel screen without reloading the report, which would redraw the
  // rows and close the editor about to open.
  function showFuelAsIs() {
    if (!byId('fuel').hidden) return;
    show('fuel');
    closeAddForm();
    renderInsights();
    renderMonths();
  }

  function openRowFrom(scan, fillUp) {
    const price = receiptPrice(scan);
    const row = byId('fuel-months').querySelector('.fuel-row[data-id="' + fillUp.id + '"]');
    if (!price) {
      showToast('That receipt has no total or price to add.', { tone: 'info', title: 'Nothing to fill in' });
      return;
    }
    if (!row) {
      showToast('That fill-up is older than the months shown here.', { tone: 'info', title: "Couldn't find the fill-up" });
      return;
    }
    openRowEditor(row, fillUp, price);
    row.scrollIntoView({ block: 'center' });
  }

  function receiptUsed(scanID) {
    document.dispatchEvent(new CustomEvent('ram:receipt-used', { detail: { id: Number(scanID) } }));
  }

  // On the journey screen

  function showJourneyCost(trip) {
    journeyTripID = trip && trip.id !== undefined ? String(trip.id) : null;
    byId('journey-fuel-cost').hidden = true;
    if (!journeyTripID) return;
    if (report) renderJourneyCost();
    else loadFuel();
  }

  function renderJourneyCost() {
    const cost = report.tripCosts[journeyTripID];
    const line = byId('journey-fuel-cost');
    line.hidden = typeof cost !== 'number';
    if (line.hidden) return;
    line.replaceChildren(
      element('span', 'journey-fuel-cost-label', 'Fuel for this drive'),
      element('span', 'journey-fuel-cost-value', 'about ' + money(cost)),
    );
  }

  // Settings

  function fillSettings() {
    if (!report) {
      loadFuel();
      return;
    }
    const select = byId('fuel-currency');
    if (select.options.length !== report.currencies.length) {
      select.replaceChildren(...report.currencies.map((code) => {
        const option = element('option', '', code);
        option.value = code;
        return option;
      }));
    }
    select.value = report.currency;
    if (document.activeElement !== byId('fuel-tank')) {
      byId('fuel-tank').value = report.tankLitres === null ? '' : String(report.tankLitres);
    }
  }

  async function saveSettings(event) {
    event.preventDefault();
    const tank = amountFrom(byId('fuel-tank').value);
    if (Number.isNaN(tank)) {
      showToast('Type the tank size in litres, like 98.', { tone: 'problem', title: "That isn't a tank size" });
      return;
    }
    const result = await api('PUT', '/api/truck/fuel/settings', { tankLitres: tank, currency: byId('fuel-currency').value });
    if (!result.ok) {
      if (result.status !== 401) showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't save the fuel settings" });
      return;
    }
    showToast('Fill-ups and costs use them from now on.', { tone: 'good', title: 'Fuel settings saved' });
    loadFuel();
  }

  setUpFuel();
})();
