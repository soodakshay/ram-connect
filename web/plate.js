// The truck's licence plate, drawn as a little licence plate mounted on the
// truck's picture and beside the VIN. The server keeps it with the truck's
// VIN. With none saved, home asks once: "Not now" stops asking on this
// phone, and tapping the truck opens the same form any time.
//
// On the drawing the plate hangs on the bumper we drew. On Ram's photo it
// starts at a guess (plate.css), and "Move it on the truck" lets the
// person drag, size and angle it onto the real bumper; the server keeps
// that place with the plate.
//
// It's wrapped in a function so its names stay its own: every script on
// the page shares one global scope.
(() => {
  'use strict';

  // Set when "Not now" is tapped or a plate is saved, so this phone stops
  // asking.
  const askDismissedKey = 'plateAskDismissed';
  const svgNamespace = 'http://www.w3.org/2000/svg';
  // The plate's drawing box, at a real plate's 2:1, and where things sit
  // in it. The side margins keep the characters a tenth of the plate clear
  // of each edge, as on a real plate; a short plate's characters stop at
  // widestCharacter rather than stretching.
  const plateBox = {
    width: 240,
    height: 120,
    sideMargin: 26,
    widestCharacter: 30,
    characterBaseline: 80,
    crownWidth: 16,
    crownGap: 4,
    boltInset: 20,
  };
  const placeholderPlate = 'ABCD 123';
  // How far one arrow key press moves the plate, as a fraction of the
  // picture.
  const arrowStep = 0.005;
  // The place is rounded before it's sent: finer than this can't be seen.
  const placeDecimals = 4;
  const angleDecimals = 1;

  let plateAsked = false;
  let currentPlate = '';
  // Where the plate sits on Ram's photo: { x, y, width, turn, tilt }, or
  // null for plate.css's guess.
  let currentMount = null;
  // The place being tried while placing, null when not placing.
  let draftMount = null;
  // The pointer dragging the plate and where it and the plate started.
  let drag = null;
  // 'ask' when home is asking unprompted, 'edit' when the user opened it.
  let formMode = 'ask';

  document.addEventListener('ram:truck', (event) => {
    if (!event.detail) {
      forgetPlate();
      return;
    }
    if (!plateAsked) loadPlate();
  });

  byId('plate-hero').addEventListener('click', openPlateEditor);
  byId('plate-row-button').addEventListener('click', openPlateEditor);
  byId('plate-later').addEventListener('click', putFormAway);
  byId('plate-input').addEventListener('input', () => showPreview(byId('plate-input').value));
  byId('plate-card').addEventListener('submit', (event) => {
    event.preventDefault();
    savePlate();
  });
  byId('plate-place').addEventListener('click', startPlacing);
  byId('plate-place-cancel').addEventListener('click', () => stopPlacing());
  byId('plate-place-reset').addEventListener('click', placeAtGuess);
  byId('plate-place-card').addEventListener('submit', (event) => {
    event.preventDefault();
    savePlace();
  });
  for (const [sliderID, part] of [['plate-place-size', 'width'], ['plate-place-turn', 'turn'], ['plate-place-tilt', 'tilt']]) {
    byId(sliderID).addEventListener('input', (event) => changeDraft({ [part]: Number(event.target.value) }));
  }
  const mount = byId('plate-mount');
  mount.addEventListener('pointerdown', startDrag);
  mount.addEventListener('pointermove', moveDrag);
  mount.addEventListener('pointerup', endDrag);
  mount.addEventListener('pointercancel', endDrag);
  mount.addEventListener('keydown', nudgeWithArrows);

  // loadPlate asks the server once per sign-in. Trouble just leaves the
  // plate out; the next truck refresh asks again.
  async function loadPlate() {
    plateAsked = true;
    const answer = await api('GET', '/api/truck/plate');
    if (!answer.ok) {
      plateAsked = false;
      return;
    }
    showPlate(answer.data.plate || '', answer.data.mount || null);
    if (!currentPlate && !askDismissed()) openForm('ask');
  }

  function showPlate(plate, mount) {
    const changed = plate !== currentPlate;
    currentPlate = plate;
    currentMount = mount;
    showOnHero(plate, changed);
    showBesideVIN(plate);
  }

  function showOnHero(plate, changed) {
    const button = byId('plate-hero');
    button.hidden = false;
    button.setAttribute('aria-label', plate ? 'Licence plate ' + plate + ', tap to change it' : 'Add your licence plate');
    byId('plate-hero-hint').hidden = Boolean(plate);
    const mount = byId('plate-mount');
    // Drawn again only when it changed, since motion.js bolts a new plate on.
    if (changed) mount.replaceChildren(plate ? drawPlate(plate) : '');
    mount.hidden = !plate;
    placeOnPhoto(currentMount);
  }

  // placeOnPhoto sets where the plate sits on Ram's photo; null leaves it
  // at plate.css's guess. The drawing ignores it.
  function placeOnPhoto(place) {
    const mount = byId('plate-mount');
    for (const part of ['x', 'y', 'width', 'turn', 'tilt']) {
      if (!place) {
        mount.style.removeProperty('--placed-' + part);
      } else {
        const unit = part === 'turn' || part === 'tilt' ? 'deg' : '';
        mount.style.setProperty('--placed-' + part, place[part] + unit);
      }
    }
  }

  function showBesideVIN(plate) {
    const button = byId('plate-row-button');
    byId('plate-row').hidden = false;
    button.classList.toggle('has-plate', Boolean(plate));
    button.setAttribute('aria-label', plate ? 'Licence plate ' + plate + ', tap to change it' : 'Add your licence plate');
    button.replaceChildren(plate ? drawPlate(plate) : 'Add your plate');
  }

  function openPlateEditor() {
    openForm('edit');
    byId('plate-card').scrollIntoView({ block: 'center' });
    byId('plate-input').focus({ preventScroll: true });
  }

  function openForm(mode) {
    formMode = mode;
    const editing = mode === 'edit';
    byId('plate-card-title').textContent = editing && currentPlate ? 'Your licence plate' : 'Add your licence plate?';
    byId('plate-card-hint').textContent = editing
      ? "It goes on the truck's picture. Leave it empty to take it off."
      : "It goes on the truck's picture. Change it any time by tapping the truck.";
    byId('plate-later').textContent = editing ? 'Cancel' : 'Not now';
    byId('plate-input').value = currentPlate;
    // Only Ram's photo needs placing: the drawing's bumper is ours.
    byId('plate-place').hidden = !(editing && currentPlate && photoShown());
    showPreview(currentPlate);
    stopPlacing();
    byId('plate-card').hidden = false;
  }

  function photoShown() {
    return byId('home-hero').classList.contains('has-photo');
  }

  function putFormAway() {
    if (formMode === 'ask') stopAsking();
    byId('plate-card').hidden = true;
  }

  async function savePlate() {
    const saveButton = byId('plate-save');
    saveButton.disabled = true;
    const answer = await api('PUT', '/api/truck/plate', { plate: byId('plate-input').value, mount: currentMount });
    saveButton.disabled = false;
    if (answer.ok) {
      plateSaved(answer.data.plate || '', answer.data.mount || null);
    } else if (answer.error !== 'aborted' && answer.status !== 401) {
      showToast(messageFor(answer.error), { tone: 'problem', title: "Couldn't save the plate", detail: ramAnswerText(answer.ramStatus) });
    }
  }

  function plateSaved(plate, mount) {
    stopAsking();
    showPlate(plate, mount);
    byId('plate-card').hidden = true;
    if (plate) {
      const hint = photoShown() ? " If it's not on the bumper, tap the truck and move it." : '';
      showToast("It's on the truck now." + hint, { tone: 'good', title: 'Plate saved' });
    } else {
      showToast("The truck's picture has no plate now.", { tone: 'info', title: 'Plate taken off' });
    }
  }

  function showPreview(typed) {
    const tidied = tidyPlate(typed);
    const preview = byId('plate-preview');
    preview.classList.toggle('plate-preview-empty', !tidied);
    preview.replaceChildren(drawPlate(tidied || placeholderPlate));
  }

  // Placing: the plate itself is dragged on the picture, and the form under
  // it sizes and angles it. Nothing is kept until "Save spot".

  function startPlacing() {
    byId('plate-card').hidden = true;
    byId('plate-place-card').hidden = false;
    byId('home-hero').classList.add('placing');
    const mount = byId('plate-mount');
    mount.tabIndex = 0;
    mount.setAttribute('role', 'img');
    mount.setAttribute('aria-label', 'Licence plate. Drag it, or use the arrow keys, to move it.');
    draftMount = currentMount ? { ...currentMount } : guessedMount();
    showDraft();
    byId('home-hero').scrollIntoView({ block: 'start', behavior: 'smooth' });
  }

  // stopPlacing puts the plate back where it was kept, unless a new place
  // was just saved.
  function stopPlacing() {
    if (draftMount === null) return;
    draftMount = null;
    drag = null;
    byId('plate-place-card').hidden = true;
    byId('home-hero').classList.remove('placing');
    const mount = byId('plate-mount');
    mount.removeAttribute('tabindex');
    mount.removeAttribute('role');
    mount.removeAttribute('aria-label');
    mount.classList.remove('dragging');
    placeOnPhoto(currentMount);
  }

  // guessedMount reads plate.css's guess for the photo, so placing starts
  // from where the plate was showing.
  function guessedMount() {
    placeOnPhoto(null);
    const style = getComputedStyle(byId('plate-mount'));
    const read = (part) => parseFloat(style.getPropertyValue('--mount-' + part));
    return { x: read('x'), y: read('y'), width: read('width'), turn: read('turn'), tilt: read('tilt') };
  }

  function placeAtGuess() {
    draftMount = guessedMount();
    showDraft();
  }

  function changeDraft(changes) {
    if (!draftMount) return;
    Object.assign(draftMount, changes);
    draftMount.x = clamp(draftMount.x, 0, 1);
    draftMount.y = clamp(draftMount.y, 0, 1);
    showDraft();
  }

  function showDraft() {
    placeOnPhoto(draftMount);
    byId('plate-place-size').value = String(draftMount.width);
    byId('plate-place-turn').value = String(draftMount.turn);
    byId('plate-place-tilt').value = String(draftMount.tilt);
  }

  function startDrag(event) {
    if (!draftMount) return;
    event.preventDefault();
    event.currentTarget.setPointerCapture(event.pointerId);
    event.currentTarget.classList.add('dragging');
    drag = { pointer: event.pointerId, fromX: event.clientX, fromY: event.clientY, startX: draftMount.x, startY: draftMount.y };
  }

  function moveDrag(event) {
    if (!drag || event.pointerId !== drag.pointer) return;
    const stage = byId('truck-stage').getBoundingClientRect();
    changeDraft({
      x: drag.startX + (event.clientX - drag.fromX) / stage.width,
      y: drag.startY + (event.clientY - drag.fromY) / stage.height,
    });
  }

  function endDrag(event) {
    if (!drag || event.pointerId !== drag.pointer) return;
    drag = null;
    event.currentTarget.classList.remove('dragging');
  }

  function nudgeWithArrows(event) {
    const moves = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };
    const move = moves[event.key];
    if (!draftMount || !move) return;
    event.preventDefault();
    changeDraft({ x: draftMount.x + move[0] * arrowStep, y: draftMount.y + move[1] * arrowStep });
  }

  async function savePlace() {
    const saveButton = byId('plate-place-save');
    saveButton.disabled = true;
    const answer = await api('PUT', '/api/truck/plate', { plate: currentPlate, mount: roundedMount(draftMount) });
    saveButton.disabled = false;
    if (answer.ok) {
      currentMount = answer.data.mount || null;
      stopPlacing();
      showToast("It stays there on this truck's picture.", { tone: 'good', title: 'Plate moved' });
    } else if (answer.error !== 'aborted' && answer.status !== 401) {
      showToast(messageFor(answer.error), { tone: 'problem', title: "Couldn't move the plate", detail: ramAnswerText(answer.ramStatus) });
    }
  }

  function roundedMount(mount) {
    const round = (value, decimals) => Number(value.toFixed(decimals));
    return {
      x: round(mount.x, placeDecimals),
      y: round(mount.y, placeDecimals),
      width: round(mount.width, placeDecimals),
      turn: round(mount.turn, angleDecimals),
      tilt: round(mount.tilt, angleDecimals),
    };
  }

  function clamp(value, lowest, highest) {
    return Math.min(highest, Math.max(lowest, value));
  }

  function forgetPlate() {
    stopPlacing();
    plateAsked = false;
    currentPlate = '';
    currentMount = null;
    byId('plate-mount').replaceChildren();
    byId('plate-mount').hidden = true;
    byId('plate-hero').hidden = true;
    byId('plate-row').hidden = true;
    byId('plate-card').hidden = true;
  }

  function askDismissed() {
    return localStorage.getItem(askDismissedKey) === '1';
  }

  function stopAsking() {
    localStorage.setItem(askDismissedKey, '1');
  }

  // tidyPlate writes a plate the way the server keeps it: capitals, one
  // space at most between groups.
  function tidyPlate(typed) {
    return typed.toUpperCase().trim().split(/\s+/).filter(Boolean).join(' ');
  }

  // drawPlate builds the plate as one drawing with a fixed 240 by 120 box:
  // the province label along the top, the characters with a small crown
  // between their two groups, and the motto along the bottom. Every line of
  // text is given its width (textLength), so whatever font the phone picks,
  // nothing runs past the edge. The outer span sets the size on the page.
  function drawPlate(plate) {
    const outer = element('span', 'plate');
    outer.setAttribute('aria-hidden', 'true');
    const face = svgElement('svg', 'plate-face', { viewBox: `0 0 ${plateBox.width} ${plateBox.height}` });
    face.append(
      svgElement('rect', 'plate-back', { x: 2, y: 2, width: plateBox.width - 4, height: plateBox.height - 4, rx: 12 }),
      svgElement('rect', 'plate-shine-line', { x: 5.5, y: 5.5, width: plateBox.width - 11, height: plateBox.height - 11, rx: 9 }),
      drawBolt(plateBox.boltInset),
      drawBolt(plateBox.width - plateBox.boltInset),
      fittedText('plate-province', 'LICENCE', plateBox.width / 2, 27, 112),
      drawCharacters(plate),
      fittedText('plate-motto', 'DRIVE SAFE', plateBox.width / 2, 106, 118),
    );
    outer.append(face);
    return outer;
  }

  // drawCharacters lays the groups out across the room between the side
  // margins: each character gets the same width, no wider than a real
  // plate's, and the crown sits between groups. Pressed into the metal: a
  // highlight above and a soft shadow below, drawn as copies.
  function drawCharacters(plate) {
    const groups = plate.split(' ');
    const characterCount = groups.join('').length;
    const crownRoom = (groups.length - 1) * (plateBox.crownWidth + 2 * plateBox.crownGap);
    const room = plateBox.width - 2 * plateBox.sideMargin - crownRoom;
    const characterWidth = Math.min(plateBox.widestCharacter, room / characterCount);
    const used = characterWidth * characterCount + crownRoom;
    const characters = svgElement('g', 'plate-characters');
    for (const [layer, offset] of [['plate-press-shadow', '0.9 1.1'], ['plate-press-shine', '-0.6 -0.6'], ['plate-ink', '0 0']]) {
      const drawn = drawGroups(groups, layer, (plateBox.width - used) / 2, characterWidth);
      drawn.setAttribute('transform', `translate(${offset})`);
      characters.append(drawn);
    }
    return characters;
  }

  function drawGroups(groups, layer, left, characterWidth) {
    const drawn = svgElement('g', layer);
    let x = left;
    groups.forEach((group, index) => {
      if (index > 0) {
        if (layer === 'plate-ink') drawn.append(drawCrown(x + plateBox.crownGap));
        x += plateBox.crownWidth + 2 * plateBox.crownGap;
      }
      const width = characterWidth * group.length;
      drawn.append(fittedText('plate-group', group, x + width / 2, plateBox.characterBaseline, width));
      x += width;
    });
    return drawn;
  }

  // fittedText is a line of text squeezed or stretched to exactly width.
  function fittedText(className, text, centreX, baseline, width) {
    const line = svgElement('text', className, {
      x: centreX,
      y: baseline,
      'text-anchor': 'middle',
      textLength: width,
      lengthAdjust: 'spacingAndGlyphs',
    });
    line.textContent = text;
    return line;
  }

  // drawCrown is our own simple crown: a band with three points, each with
  // a jewel. It isn't the province's artwork.
  function drawCrown(left) {
    const crown = svgElement('g', 'plate-crown', { transform: `translate(${left} 54) scale(${plateBox.crownWidth / 24})` });
    crown.append(svgElement('path', '', { d: 'M3 17 L4.6 7.5 L9.3 12 L12 4.5 L14.7 12 L19.4 7.5 L21 17 Z M3 18.6 H21 V21 H3 Z' }));
    for (const [x, y] of [[4.6, 5.6], [12, 2.6], [19.4, 5.6]]) {
      crown.append(svgElement('circle', '', { cx: x, cy: y, r: 1.7 }));
    }
    return crown;
  }

  // drawBolt is one of the bolts holding it on; plate.css shows them only
  // on the truck.
  function drawBolt(centreX) {
    return svgElement('circle', 'plate-bolt', { cx: centreX, cy: 15, r: 4.5 });
  }

  function svgElement(tag, className, attributes = {}) {
    const made = document.createElementNS(svgNamespace, tag);
    if (className) made.setAttribute('class', className);
    for (const [name, value] of Object.entries(attributes)) made.setAttribute(name, String(value));
    return made;
  }

  function element(tag, className, text) {
    const made = document.createElement(tag);
    made.className = className;
    if (text !== undefined) made.textContent = text;
    return made;
  }
})();
