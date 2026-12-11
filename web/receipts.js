'use strict';

// Fuel receipts: a photo of a receipt or a pump's screen, read by a vision
// model on the home server. The photo is shrunk here, which also leaves its
// location and the rest of its EXIF behind, then queued on the server.
// Reading takes seconds, or minutes while the model loads, so this checks
// back until it's done. A read scan's numbers go to fuel.js through
// ram:receipt-use, which fills in the form for its fill-up; once that's
// saved, ram:receipt-used deletes the scan. Uses app.js's api, byId,
// element, showToast, messageFor, dayText and clockText, and listens for
// ram:truck and fuel.js's ram:fuel. It sits in a function so its names
// can't clash with the other scripts'.
(() => {
  // Small print still reads at this size, and the upload stays a few
  // hundred kilobytes.
  const longestSide = 1600;
  const photoQuality = 0.85;
  const checkEvery = 3000;
  // A model loading itself can take a couple of minutes. Past this the app
  // stops checking until it's opened again; the server keeps reading.
  const checkFor = 5 * 60 * 1000;

  // Why a scan couldn't be read, from the server's failure codes.
  const failureWords = {
    not_a_receipt: "That doesn't look like a fuel receipt or a pump's screen. Try a closer, straighter photo.",
    unreadable: "The reader couldn't make sense of that photo. Try a sharper one.",
    reader_unreachable: "The home server's reader didn't answer for over an hour. Check LM Studio is running, then scan it again.",
    photo_lost: "That photo can't be opened any more. Scan it again.",
  };

  let available = false;
  let scans = [];
  let fuel = null;
  let loading = null;
  let photoFor = null;
  let checkTimer = null;
  let checkingUntil = 0;
  // Each scan's status when last seen, so finishing gets a popup.
  const lastSeen = new Map();

  function setUpReceipts() {
    document.addEventListener('ram:truck', (event) => {
      if (event.detail) loadReceipts().then(() => { if (hasWaiting()) keepChecking(); });
      else forgetReceipts();
    });
    document.addEventListener('ram:fuel', (event) => {
      fuel = event.detail;
      render();
    });
    document.addEventListener('ram:receipt-used', (event) => forgetScan(event.detail && event.detail.id, ''));
    document.addEventListener('visibilitychange', () => {
      if (!document.hidden && hasWaiting()) keepChecking();
    });
    byId('receipt-scan').addEventListener('click', () => choosePhoto(null));
    byId('fuel-ask-scan').addEventListener('click', () => choosePhoto(byId('fuel-ask').dataset.fillUpId || null));
    byId('receipt-photo').addEventListener('change', sendChosenPhoto);
    byId('receipt-list').addEventListener('click', onListClick);
  }

  function forgetReceipts() {
    available = false;
    scans = [];
    lastSeen.clear();
    clearTimeout(checkTimer);
    checkTimer = null;
    render();
  }

  function loadReceipts() {
    if (!loading) loading = fetchReceipts().finally(() => { loading = null; });
    return loading;
  }

  async function fetchReceipts() {
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const result = await api('GET', '/api/truck/fuel/receipts?zone=' + encodeURIComponent(zone));
    // The list simply stays as it was; it's checked again soon.
    if (!result.ok) return;
    const data = result.data || {};
    available = Boolean(data.available);
    const fresh = data.scans || [];
    tellWhatFinished(fresh);
    scans = fresh;
    render();
  }

  function isWaiting(status) {
    return status === 'waiting' || status === 'reading';
  }

  function hasWaiting() {
    return scans.some((scan) => isWaiting(scan.status));
  }

  // Checking back

  function keepChecking() {
    checkingUntil = Date.now() + checkFor;
    scheduleCheck();
  }

  function scheduleCheck() {
    clearTimeout(checkTimer);
    checkTimer = null;
    if (!hasWaiting() || document.hidden || Date.now() > checkingUntil) return;
    checkTimer = setTimeout(async () => {
      checkTimer = null;
      await loadReceipts();
      scheduleCheck();
    }, checkEvery);
  }

  // Only a scan seen waiting gets a popup when it's done, so opening the
  // app doesn't announce old ones.
  function tellWhatFinished(fresh) {
    for (const scan of fresh) {
      const before = lastSeen.get(scan.id);
      lastSeen.set(scan.id, scan.status);
      if (!isWaiting(before) || isWaiting(scan.status)) continue;
      if (scan.status === 'read') tellRead(scan);
      else tellFailed(scan);
    }
  }

  function tellRead(scan) {
    const text = isForAsk(scan) && hasPrice(scan)
      ? 'It’s filled in on the fuel card. Check it, then Save.'
      : 'It’s under Fuel › Receipts. Check the numbers, then use them.';
    showToast(text, { tone: 'good', title: 'Receipt read' });
  }

  function tellFailed(scan) {
    showToast(failureText(scan), { tone: 'problem', title: "Couldn't read the receipt" });
  }

  function failureText(scan) {
    return failureWords[scan.failure] || failureWords.unreadable;
  }

  // Taking and sending a photo

  function choosePhoto(fillUpID) {
    photoFor = fillUpID;
    byId('receipt-photo').click();
  }

  async function sendChosenPhoto() {
    const input = byId('receipt-photo');
    const file = input.files && input.files[0];
    // Cleared so choosing the same photo again still counts as a change.
    input.value = '';
    if (!file) return;
    setSending(true);
    try {
      const photo = await shrunkPhoto(file);
      if (photo) await sendPhoto(photo);
      else showToast("That photo couldn't be opened. Try another, or take it again.", { tone: 'problem', title: "Couldn't use that photo" });
    } finally {
      setSending(false);
    }
  }

  function setSending(sending) {
    byId('receipt-scan').disabled = sending;
    byId('fuel-ask-scan').disabled = sending;
  }

  // shrunkPhoto draws the photo again as a JPEG no bigger than longestSide,
  // upright, with none of the original's EXIF. It's null for a file the
  // phone can't open. createImageBitmap needs no blob: URL, which the
  // page's Content-Security-Policy wouldn't allow.
  async function shrunkPhoto(file) {
    let bitmap;
    try {
      bitmap = await createImageBitmap(file, { imageOrientation: 'from-image' });
    } catch {
      return null;
    }
    const scale = Math.min(1, longestSide / Math.max(bitmap.width, bitmap.height));
    const canvas = document.createElement('canvas');
    canvas.width = Math.max(1, Math.round(bitmap.width * scale));
    canvas.height = Math.max(1, Math.round(bitmap.height * scale));
    const context = canvas.getContext('2d');
    // A see-through screenshot would go black as a JPEG; paper is white.
    context.fillStyle = 'white';
    context.fillRect(0, 0, canvas.width, canvas.height);
    context.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
    bitmap.close();
    return new Promise((resolve) => canvas.toBlob(resolve, 'image/jpeg', photoQuality));
  }

  async function sendPhoto(photo) {
    const query = photoFor ? '?fillUp=' + encodeURIComponent(photoFor) : '';
    const result = await api('POST', '/api/truck/fuel/receipts' + query, photo);
    if (!result.ok) {
      if (result.status !== 401 && result.error !== 'aborted') {
        showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't send the receipt" });
      }
      return;
    }
    const scan = result.data;
    lastSeen.set(scan.id, scan.status);
    scans = [scan, ...scans.filter((each) => each.id !== scan.id)];
    available = true;
    render();
    showToast('The home server is reading it. That takes a few seconds.', { tone: 'info', title: 'Receipt sent' });
    keepChecking();
  }

  // Using or throwing away a scan

  function onListClick(event) {
    const button = event.target.closest('button[data-action]');
    if (!button) return;
    const id = Number(button.closest('.receipt').dataset.id);
    const scan = scans.find((each) => each.id === id);
    if (!scan) return;
    if (button.dataset.action === 'use') {
      document.dispatchEvent(new CustomEvent('ram:receipt-use', { detail: { scan } }));
    }
    if (button.dataset.action === 'forget') {
      forgetScan(id, isWaiting(scan.status) ? 'Receipt cancelled' : 'Receipt thrown away');
    }
  }

  // forgetScan deletes a scan. With a title it was the owner's tap and
  // says so; without one it's a scan just used, and fuel.js has spoken.
  async function forgetScan(id, title) {
    if (!Number.isInteger(id)) return;
    const result = await api('DELETE', '/api/truck/fuel/receipts/' + id);
    if (!result.ok && result.error !== 'no_receipt') {
      if (title && result.status !== 401) showToast(messageFor(result.error), { tone: 'problem', title: "Couldn't take the receipt off" });
      return;
    }
    scans = scans.filter((scan) => scan.id !== id);
    lastSeen.delete(id);
    render();
    if (title) showToast('It won’t be kept.', { tone: 'info', title });
  }

  // Showing them

  function render() {
    byId('receipts').hidden = !available;
    byId('fuel-ask-scan').hidden = !available;
    byId('receipt-list').replaceChildren(...scans.map(scanItem));
    renderAskNote();
    fillAskFromReceipt();
  }

  // The newest scan for the fill-up the home card asks about.
  function scanForAsk() {
    return scans.find(isForAsk) || null;
  }

  function isForAsk(scan) {
    const ask = byId('fuel-ask');
    return !ask.hidden && Boolean(ask.dataset.fillUpId) && String(scan.fillUpId) === ask.dataset.fillUpId;
  }

  function hasPrice(scan) {
    return typeof scan.totalPaid === 'number' || typeof scan.pricePerLitre === 'number';
  }

  function renderAskNote() {
    const scan = scanForAsk();
    const note = byId('fuel-ask-receipt');
    note.textContent = scan ? askNoteText(scan) : '';
    note.hidden = !scan;
  }

  function askNoteText(scan) {
    if (isWaiting(scan.status)) return 'Reading your receipt…';
    if (scan.status === 'failed') return "Couldn't read that receipt. Try another photo, or type the price.";
    if (!hasPrice(scan)) return 'Your receipt had no price on it. Type it in.';
    return 'Filled in from your receipt. Check it, then Save.';
  }

  // fuel.js fills a read scan's price in only once, so asking every render
  // is fine.
  function fillAskFromReceipt() {
    const scan = scanForAsk();
    if (scan && scan.status === 'read') {
      document.dispatchEvent(new CustomEvent('ram:receipt-use', { detail: { scan, onHome: true } }));
    }
  }

  function scanItem(scan) {
    const item = element('li', 'receipt receipt-' + scan.status);
    item.dataset.id = String(scan.id);
    if (isWaiting(scan.status)) {
      item.append(
        element('p', 'receipt-title', 'Reading the receipt…'),
        element('p', 'muted receipt-detail', 'Sent ' + whenText(new Date(scan.scannedAt))),
        actionRow(['Cancel', 'forget']),
      );
    } else if (scan.status === 'read') {
      item.append(element('p', 'receipt-title', numbersText(scan)), element('p', 'muted receipt-detail', readDetail(scan)));
      if (looksWrong(scan)) {
        item.append(element('p', 'receipt-warning', 'These don’t quite add up. Check them against the receipt.'));
      }
      item.append(actionRow(['Use it', 'use', true], ['Discard', 'forget']));
    } else {
      item.append(
        element('p', 'receipt-title', "Couldn't read this one"),
        element('p', 'muted receipt-detail', failureText(scan)),
        actionRow(['Discard', 'forget']),
      );
    }
    return item;
  }

  function actionRow(...buttons) {
    const row = element('div', 'receipt-actions');
    for (const [label, action, main] of buttons) {
      const button = element('button', (main ? 'primary' : 'secondary') + ' receipt-action', label);
      button.type = 'button';
      button.dataset.action = action;
      row.append(button);
    }
    return row;
  }

  function numbersText(scan) {
    const parts = [];
    if (typeof scan.totalPaid === 'number') parts.push(money(scan.totalPaid, 2));
    if (typeof scan.litres === 'number') parts.push(scan.litres.toFixed(2) + ' L');
    if (typeof scan.pricePerLitre === 'number') parts.push(money(scan.pricePerLitre, 3) + '/L');
    return parts.join(' · ');
  }

  // A receipt's printed time is a wall time, which Date reads as this
  // phone's own.
  function readDetail(scan) {
    const when = scan.at ? 'From ' + whenText(new Date(scan.at)) : 'Scanned ' + whenText(new Date(scan.scannedAt));
    return when + ' · ' + matchText(scan);
  }

  function matchText(scan) {
    const fillUp = fuel && fuel.fillUps.find((each) => each.id === scan.fillUpId);
    if (!fillUp) return 'adds a new fill-up';
    return 'prices the fill-up from ' + whenText(new Date(fillUp.at));
  }

  // The server says whether all three agree; with one missing there's
  // nothing to check.
  function looksWrong(scan) {
    const hasAll = ['totalPaid', 'litres', 'pricePerLitre'].every((key) => typeof scan[key] === 'number');
    return hasAll && !scan.addsUp;
  }

  function whenText(moment) {
    const day = dayText(moment);
    const named = day === 'Today' || day === 'Yesterday' ? day.toLowerCase() : day;
    return named + ', ' + clockText(moment);
  }

  function money(amount, digits) {
    const currency = (fuel && fuel.currency) || 'CAD';
    try {
      return new Intl.NumberFormat(undefined, {
        style: 'currency', currency, minimumFractionDigits: digits, maximumFractionDigits: digits,
      }).format(amount);
    } catch {
      return amount.toFixed(digits) + ' ' + currency;
    }
  }

  setUpReceipts();
})();
