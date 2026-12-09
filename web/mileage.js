'use strict';

// The mileage log: marking a trip work or personal on the journey screen,
// a Work chip on the trip tiles, and the spreadsheet export in Settings.
// Everything sits inside one function, since scripts share their top-level
// names.
(() => {
  const purposeWords = { work: 'work', personal: 'personal' };
  const monthsOffered = 12;

  // the owner's own tags by trip number, as the server last gave them.
  let tags = {};
  let tagsLoaded = false;
  let tagsLoading = null;
  let journeyTrip = null;
  let decorateQueued = false;

  // Suggested purposes by trip number, from the places he has tagged
  // before, and the work-use card's last answer.
  let suggestions = {};
  let suggestionsLoading = null;
  let suggestionsLoaded = false;
  let lastWorkUse = null;
  let currency = 'CAD';
  let currencyLoading = null;

  // A spreadsheet fetched and waiting for a tap to share it: iPhones only
  // open the share sheet straight from a tap, not after waiting on the
  // server.
  let readyFile = null;

  function setUpMileage() {
    document.addEventListener('ram:journey', (event) => showJourneyPurpose(event.detail && event.detail.trip));
    document.addEventListener('ram:truck', (event) => { if (!event.detail) forgetTags(); });
    byId('journey-purpose-choices').addEventListener('click', choosePurpose);
    byId('journey-purpose-note').addEventListener('change', saveNote);
    byId('journey-purpose-note').addEventListener('keydown', (event) => {
      if (event.key === 'Enter') event.target.blur();
    });
    new MutationObserver(() => {
      if (!byId('trips').hidden) {
        loadTags();
        loadSuggestions();
      }
    }).observe(byId('trips'), { attributes: true, attributeFilter: ['hidden'] });
    new MutationObserver(decorateTilesSoon).observe(byId('trip-list'), { childList: true, subtree: true });
    new MutationObserver(() => { if (!byId('settings').hidden) openMileageSettings(); })
      .observe(byId('settings'), { attributes: true, attributeFilter: ['hidden'] });
    byId('mileage-only').addEventListener('click', chooseOnly);
    byId('mileage-period').addEventListener('change', () => {
      forgetReadyFile();
      refreshWorkUse();
    });
    byId('mileage-download').addEventListener('click', downloadMileage);
    fillPeriods();
  }

  function forgetTags() {
    tags = {};
    tagsLoaded = false;
    suggestions = {};
    suggestionsLoaded = false;
  }

  async function loadTags() {
    if (tagsLoading) return tagsLoading;
    tagsLoading = (async () => {
      const result = await api('GET', '/api/truck/trips/tags');
      // Not worth a popup: the tiles and journey simply show no marks.
      if (result.ok) {
        tags = (result.data && result.data.tags) || {};
        tagsLoaded = true;
        decorateTilesSoon();
        if (journeyTrip) renderJourneyPurpose();
      }
      tagsLoading = null;
    })();
    return tagsLoading;
  }

  // The trip's purpose: the owner's own word, else Ram's work flag. Ram's
  // "not work" is what it says for every trip nobody marked, so it isn't
  // taken as personal.
  function purposeOf(tripID, ramSaysWork) {
    const own = tags[tripID];
    if (own && own.purpose) return { purpose: own.purpose, byRam: false };
    if (ramSaysWork) return { purpose: 'work', byRam: true };
    return { purpose: '', byRam: false };
  }

  // On the journey screen

  function showJourneyPurpose(trip) {
    journeyTrip = trip && /^\d+$/.test(String(trip.id)) ? trip : null;
    byId('journey-purpose').hidden = !journeyTrip;
    if (!journeyTrip) return;
    renderJourneyPurpose();
    if (!tagsLoaded) loadTags();
  }

  function renderJourneyPurpose() {
    const { purpose, byRam } = purposeOf(journeyTrip.id, journeyTrip.businessByRam === true);
    for (const button of byId('journey-purpose-choices').querySelectorAll('button')) {
      button.setAttribute('aria-checked', String(button.dataset.purpose === purpose));
    }
    byId('journey-purpose-hint').textContent = purposeHint(purpose, byRam);
    const note = byId('journey-purpose-note');
    if (document.activeElement !== note) note.value = (tags[journeyTrip.id] || {}).note || '';
  }

  function purposeHint(purpose, byRam) {
    if (byRam) return "Ram's trip report marked it as work. Tap to decide yourself.";
    if (purpose) return 'Tap it again to unmark the trip.';
    return 'Mark it to have it in the spreadsheet as work or personal.';
  }

  // Tapping the purpose it already has unmarks the trip.
  function choosePurpose(event) {
    const button = event.target.closest('button[data-purpose]');
    if (!button || !journeyTrip) return;
    const own = tags[journeyTrip.id] || {};
    const purpose = own.purpose === button.dataset.purpose ? '' : button.dataset.purpose;
    saveTag(journeyTrip.id, { purpose, note: own.note || '' }, purpose ? 'Saved as ' + purposeWords[purpose] : 'Unmarked');
  }

  function saveNote(event) {
    if (!journeyTrip) return;
    const own = tags[journeyTrip.id] || {};
    const note = event.target.value.trim();
    if (note === (own.note || '')) return;
    saveTag(journeyTrip.id, { purpose: own.purpose || '', note }, note ? 'Note saved' : 'Note taken off');
  }

  async function saveTag(tripID, tag, savedTitle) {
    const result = await api('PUT', '/api/truck/trips/' + encodeURIComponent(tripID) + '/tag', tag);
    if (!result.ok) {
      if (result.status !== 401 && result.error !== 'aborted') {
        showToast(messageFor(result.error), {
          tone: 'problem', title: "Couldn't save that", detail: ramAnswerText(result.ramStatus),
        });
      }
      if (journeyTrip) renderJourneyPurpose();
      return;
    }
    if (result.data.purpose || result.data.note) tags[tripID] = result.data;
    else delete tags[tripID];
    if (journeyTrip && journeyTrip.id === tripID) renderJourneyPurpose();
    decorateTilesSoon();
    showToast('It goes in the mileage spreadsheet that way.', { tone: 'good', title: savedTitle });
  }

  // On the trip tiles

  function decorateTilesSoon() {
    if (decorateQueued) return;
    decorateQueued = true;
    requestAnimationFrame(() => {
      decorateQueued = false;
      decorateTiles();
    });
  }

  // decorateTiles only writes what changed, so its own writes settle the
  // observer that called it.
  function decorateTiles() {
    for (const tile of byId('trip-list').querySelectorAll('.trip-tile[data-trip-id]')) {
      const purpose = purposeOf(tile.dataset.tripId, tile.dataset.ramWork === 'yes').purpose;
      const isWork = purpose === 'work';
      const workChip = tile.querySelector('.trip-purpose-chip');
      if (isWork && !workChip) addWorkChip(tile);
      if (!isWork && workChip) removeWorkChip(tile, workChip);
      const suggestion = purpose ? '' : (suggestions[tile.dataset.tripId] || '');
      const suggestChip = tile.querySelector('.trip-suggest-chip');
      if (suggestion && !suggestChip) addSuggestChip(tile, suggestion);
      if (!suggestion && suggestChip) suggestChip.remove();
    }
  }

  function addWorkChip(tile) {
    const top = tile.querySelector('.trip-tile-top');
    if (!top) return;
    top.insertBefore(element('span', 'trip-purpose-chip', 'Work'), top.querySelector('.trip-tile-distance'));
    tile.setAttribute('aria-label', 'Work trip. ' + tile.getAttribute('aria-label'));
  }

  function removeWorkChip(tile, chip) {
    chip.remove();
    tile.setAttribute('aria-label', tile.getAttribute('aria-label').replace(/^Work trip\. /, ''));
  }

  // The suggestion chip sits inside the trip's button, so it stops its own
  // click from opening the journey.
  function addSuggestChip(tile, purpose) {
    const top = tile.querySelector('.trip-tile-top');
    if (!top) return;
    const chip = element('span', 'trip-suggest-chip', purpose === 'work' ? 'Work?' : 'Personal?');
    chip.setAttribute('role', 'button');
    chip.setAttribute('tabindex', '0');
    const accept = (event) => {
      event.preventDefault();
      event.stopPropagation();
      acceptSuggestion(tile, chip, purpose);
    };
    chip.addEventListener('click', accept);
    chip.addEventListener('keydown', (event) => {
      if (event.key === 'Enter' || event.key === ' ') accept(event);
    });
    top.insertBefore(chip, top.querySelector('.trip-tile-distance'));
  }

  function acceptSuggestion(tile, chip, purpose) {
    chip.remove();
    const tripID = tile.dataset.tripId;
    delete suggestions[tripID];
    const own = tags[tripID] || {};
    saveTag(tripID, { purpose, note: own.note || '' }, 'Saved as ' + purposeWords[purpose]);
  }

  // The spreadsheet

  function fillPeriods() {
    const select = byId('mileage-period');
    const chosen = select.value;
    select.replaceChildren(...periods(new Date()).map(({ label, value }) => {
      const option = element('option', '', label);
      option.value = value;
      return option;
    }));
    if (chosen && [...select.options].some((option) => option.value === chosen)) select.value = chosen;
  }

  // periods offers the last twelve months, this year so far and last year,
  // each as "first|last" days in the phone's own calendar.
  function periods(today) {
    const offered = [];
    for (let back = 0; back < monthsOffered; back++) {
      const first = new Date(today.getFullYear(), today.getMonth() - back, 1);
      const last = new Date(first.getFullYear(), first.getMonth() + 1, 0);
      const name = first.toLocaleDateString(undefined, { month: 'long', year: 'numeric' });
      offered.push({ label: back === 0 ? name + ' so far' : name, value: dayText(first) + '|' + dayText(back === 0 ? today : last) });
    }
    const year = today.getFullYear();
    offered.push({ label: year + ' so far', value: year + '-01-01|' + dayText(today) });
    offered.push({ label: String(year - 1), value: (year - 1) + '-01-01|' + (year - 1) + '-12-31' });
    return offered;
  }

  function dayText(date) {
    const month = String(date.getMonth() + 1).padStart(2, '0');
    const day = String(date.getDate()).padStart(2, '0');
    return date.getFullYear() + '-' + month + '-' + day;
  }

  // The work-use card

  function openMileageSettings() {
    fillPeriods();
    buildWorkUseCard();
    refreshWorkUse();
    loadSuggestions();
    loadCurrency();
  }

  // The card is built here because index.html is only changed for screens
  // it must already carry. It sits just before the export row.
  function buildWorkUseCard() {
    if (byId('mileage-work')) return;
    const exportRow = byId('mileage-period').closest('.settings-row');
    if (!exportRow) return;
    const card = element('div', 'settings-row settings-row-stacked mileage-work');
    card.id = 'mileage-work';
    card.hidden = true;
    const title = element('p', 'mileage-work-title', 'Work use');
    const figures = element('p', 'mileage-work-figures');
    const kilometres = element('strong');
    kilometres.id = 'mileage-work-km';
    const share = element('strong');
    share.id = 'mileage-work-share';
    figures.append(kilometres, document.createTextNode(' km for work · '), share, document.createTextNode(' of the driving'));
    const cost = element('p', 'muted mileage-hint');
    cost.id = 'mileage-work-cost';
    card.append(title, figures, cost);
    exportRow.parentElement.insertBefore(card, exportRow);
  }

  async function refreshWorkUse() {
    const asked = byId('mileage-period').value;
    const [from, to] = asked.split('|');
    if (!from || !to) return;
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const query = new URLSearchParams({ from, to, zone, only: 'all' });
    const result = await api('GET', '/api/truck/mileage?' + query);
    if (byId('mileage-period').value !== asked) return;
    if (!result.ok) {
      if (result.status !== 401 && result.error !== 'aborted') {
        showToast(messageFor(result.error), {
          tone: 'problem', title: "Couldn't work out work use", detail: ramAnswerText(result.ramStatus),
        });
      }
      const card = byId('mileage-work');
      if (card) card.hidden = true;
      return;
    }
    lastWorkUse = (result.data && result.data.workUse) || null;
    renderWorkUse();
  }

  function renderWorkUse() {
    const card = byId('mileage-work');
    if (!card) return;
    if (!lastWorkUse) {
      card.hidden = true;
      return;
    }
    card.hidden = false;
    byId('mileage-work-km').textContent = Math.round(lastWorkUse.workDistance || 0).toLocaleString();
    byId('mileage-work-share').textContent = Math.round((lastWorkUse.workShare || 0) * 100) + '%';
    const parts = [];
    if (typeof lastWorkUse.fuelCost === 'number') {
      const about = lastWorkUse.fuelCostEstimated ? 'about ' : '';
      parts.push(about + money(lastWorkUse.fuelCost) + ' in fuel');
    }
    if (typeof lastWorkUse.workFuelCost === 'number') {
      parts.push('about ' + money(lastWorkUse.workFuelCost) + ' for the work share');
    }
    const cost = byId('mileage-work-cost');
    cost.textContent = parts.join(' · ');
    cost.hidden = parts.length === 0;
  }

  function money(amount) {
    try {
      return new Intl.NumberFormat(undefined, { style: 'currency', currency }).format(amount);
    } catch {
      return amount.toFixed(2) + ' ' + currency;
    }
  }

  async function loadCurrency() {
    if (currencyLoading) return currencyLoading;
    currencyLoading = (async () => {
      const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
      const result = await api('GET', '/api/truck/fuel?zone=' + encodeURIComponent(zone));
      currencyLoading = null;
      if (result.ok && result.data && result.data.currency) {
        currency = result.data.currency;
        renderWorkUse();
      }
    })();
    return currencyLoading;
  }

  // Suggested purposes

  // suggestionsRange covers the same twelve months the export offers, so a
  // trip on the trips screen has its places' history behind it.
  function suggestionsRange() {
    const today = new Date();
    const first = new Date(today.getFullYear(), today.getMonth() - (monthsOffered - 1), 1);
    return { from: dayText(first), to: dayText(today) };
  }

  async function loadSuggestions() {
    if (suggestionsLoaded) return;
    if (suggestionsLoading) return suggestionsLoading;
    suggestionsLoading = (async () => {
      const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
      const { from, to } = suggestionsRange();
      const query = new URLSearchParams({ from, to, zone, only: 'all' });
      const result = await api('GET', '/api/truck/mileage?' + query);
      suggestionsLoading = null;
      // Not worth a popup: the tiles simply show no suggestion.
      if (!result.ok) return;
      const found = {};
      for (const entry of (result.data && result.data.entries) || []) {
        if (entry && entry.suggestedPurpose && entry.number !== undefined && entry.number !== null) {
          found[String(entry.number)] = entry.suggestedPurpose;
        }
      }
      suggestions = found;
      suggestionsLoaded = true;
      decorateTilesSoon();
    })();
    return suggestionsLoading;
  }

  function chooseOnly(event) {
    const button = event.target.closest('button[data-only]');
    if (!button) return;
    for (const choice of byId('mileage-only').querySelectorAll('button')) {
      choice.setAttribute('aria-checked', String(choice === button));
    }
    forgetReadyFile();
  }

  function forgetReadyFile() {
    readyFile = null;
    byId('mileage-download').textContent = 'Get the spreadsheet';
  }

  async function downloadMileage() {
    if (readyFile) {
      shareFile(readyFile);
      return;
    }
    const button = byId('mileage-download');
    button.disabled = true;
    button.textContent = 'Making it…';
    try {
      const file = await fetchSpreadsheet();
      if (!file) return;
      if (canShareFile(file)) {
        readyFile = file;
        showToast('Tap “Save or share” to put it in Files or send it.', { tone: 'info', title: 'Spreadsheet ready' });
      } else {
        saveFile(file);
      }
    } finally {
      button.disabled = false;
      button.textContent = readyFile ? 'Save or share' : 'Get the spreadsheet';
    }
  }

  // fetchSpreadsheet gets the CSV for the chosen period. It's a file, not
  // JSON, so it doesn't go through api(); a 401 still goes to the login page.
  async function fetchSpreadsheet() {
    const [from, to] = byId('mileage-period').value.split('|');
    const only = byId('mileage-only').querySelector('[aria-checked="true"]').dataset.only;
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const query = new URLSearchParams({ from, to, zone, only });
    let response;
    try {
      response = await fetch('/api/truck/mileage.csv?' + query, { cache: 'no-store' });
    } catch {
      showToast(messageFor('network'), { tone: 'problem', title: "Couldn't make the spreadsheet" });
      return null;
    }
    if (!response.ok) {
      await reportSpreadsheetTrouble(response);
      return null;
    }
    const name = fileNameOf(response) || 'mileage.csv';
    return new File([await response.blob()], name, { type: 'text/csv' });
  }

  async function reportSpreadsheetTrouble(response) {
    const answer = await response.json().catch(() => ({}));
    const error = answer.error || 'ram_unavailable';
    if (response.status === 401) {
      forgetTruck();
      showLogin(error);
      return;
    }
    showToast(messageFor(error), {
      tone: 'problem', title: "Couldn't make the spreadsheet", detail: ramAnswerText(answer.ramStatus),
    });
  }

  function fileNameOf(response) {
    const disposition = response.headers.get('Content-Disposition') || '';
    const match = disposition.match(/filename="([^"]+)"/);
    return match ? match[1] : '';
  }

  function canShareFile(file) {
    return Boolean(navigator.canShare && navigator.share && navigator.canShare({ files: [file] }));
  }

  async function shareFile(file) {
    try {
      await navigator.share({ files: [file], title: file.name });
      forgetReadyFile();
    } catch (error) {
      // Closing the share sheet isn't a problem; anything else falls back
      // to an ordinary download.
      if (error.name !== 'AbortError') {
        saveFile(file);
        forgetReadyFile();
      }
    }
  }

  function saveFile(file) {
    const link = element('a');
    link.href = URL.createObjectURL(file);
    link.download = file.name;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(link.href), 60 * 1000);
    showToast(file.name, { tone: 'good', title: 'Spreadsheet downloaded' });
  }

  setUpMileage();
})();
