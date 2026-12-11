// Settings: the colour theme, light or dark, whether commands ask for the
// PIN, and signing out. The choices stay in this browser's localStorage
// (`palette`, `theme` as the header switch uses it, and `askPin`); nothing
// goes to the server.
// Uses app.js's byId, show, applyTheme and currentTheme. It sits in a
// function so its names can't clash with the other scripts'.

(() => {
  // Sunrise is app.css's own colours; the rest are in themes.css.
  const palettes = [
    { id: 'sunrise', name: 'Sunrise', note: 'Warm cream and coral, the original' },
    { id: 'glacier', name: 'Glacier', note: 'Icy blues and a deep-blue truck' },
    { id: 'forest', name: 'Forest', note: 'Pine green and a cedar truck' },
    { id: 'midnight', name: 'Midnight Ram', note: 'Steel and chrome, a crimson spark' },
    { id: 'desert', name: 'Desert Sand', note: 'Terracotta, sand and sage' },
    { id: 'ocean', name: 'Ocean', note: 'Deep teal and a coral truck' },
    { id: 'grape', name: 'Grape', note: 'Plum, lilac and a golden truck' },
    { id: 'ember', name: 'Ember', note: 'Burnt orange, smoky air and a low sun' },
    { id: 'neon', name: 'Neon', note: 'Electric pink, scanlines and sharp corners' },
    { id: 'aurora', name: 'Aurora', note: 'Green and violet ribbons over polar night' },
    { id: 'sakura', name: 'Sakura', note: 'Blossom pink, soft corners and ink' },
  ];
  const defaultPalette = 'sunrise';
  const svgNamespace = 'http://www.w3.org/2000/svg';

  function savedPalette() {
    const saved = localStorage.getItem('palette');
    return palettes.some((palette) => palette.id === saved) ? saved : defaultPalette;
  }

  function paletteNamed(id) {
    return palettes.find((palette) => palette.id === id);
  }

  // Sunrise is the page's own colours, so it needs no attribute.
  function applyPalette() {
    const palette = savedPalette();
    if (palette === defaultPalette) delete document.documentElement.dataset.palette;
    else document.documentElement.dataset.palette = palette;
    applyTheme();
    showThemeRow();
  }

  function choosePalette(id) {
    if (id === savedPalette()) return;
    if (id === defaultPalette) localStorage.removeItem('palette');
    else localStorage.setItem('palette', id);
    applyPalette();
    markChosenTheme();
    document.dispatchEvent(new CustomEvent('ram:palette', { detail: { palette: id } }));
  }

  function showThemeRow() {
    const palette = savedPalette();
    byId('settings-theme-name').textContent = paletteNamed(palette).name;
    byId('settings-theme-swatch').dataset.palette = palette;
  }

  function savedAppearance() {
    return localStorage.getItem('theme') || 'phone';
  }

  function chooseAppearance(appearance) {
    if (appearance === 'phone') localStorage.removeItem('theme');
    else localStorage.setItem('theme', appearance);
    applyTheme();
    markChosenAppearance();
  }

  function markChosenAppearance() {
    const chosen = savedAppearance();
    for (const choice of byId('appearance-choices').querySelectorAll('[role="radio"]')) {
      const picked = choice.dataset.appearance === chosen;
      choice.setAttribute('aria-checked', String(picked));
      choice.tabIndex = picked ? 0 : -1;
    }
  }

  // Whether every command asks for the PIN is this device's choice too.
  // app.js reads `askPin` as each command goes out.
  function asksForPIN() {
    return localStorage.getItem('askPin') === 'yes';
  }

  function showPINSwitch() {
    byId('settings-ask-pin').setAttribute('aria-checked', String(asksForPIN()));
  }

  function togglePINSwitch() {
    if (asksForPIN()) {
      localStorage.removeItem('askPin');
    } else {
      localStorage.setItem('askPin', 'yes');
      showToast('Lock and Stop engine still go straight out.', { tone: 'info', title: 'The PIN is asked before commands' });
    }
    showPINSwitch();
  }

  function markChosenTheme() {
    const chosen = savedPalette();
    for (const card of byId('theme-choices').querySelectorAll('[role="radio"]')) {
      const picked = card.dataset.palette === chosen;
      card.setAttribute('aria-checked', String(picked));
      card.tabIndex = picked ? 0 : -1;
    }
  }

  function svgPart(name, attributes) {
    const part = document.createElementNS(svgNamespace, name);
    for (const [key, value] of Object.entries(attributes)) part.setAttribute(key, value);
    return part;
  }

  // A tiny version of the hero's truck, in the card's own theme colours.
  function miniTruck() {
    const drawing = svgPart('svg', { viewBox: '0 0 200 92', class: 'theme-preview-truck', 'aria-hidden': 'true' });
    drawing.append(
      svgPart('ellipse', { class: 'ground', cx: 102, cy: 85, rx: 84, ry: 4 }),
      svgPart('rect', { class: 'art-paint', x: 16, y: 42, width: 80, height: 30, rx: 10 }),
      svgPart('rect', { class: 'art-paint', x: 84, y: 16, width: 58, height: 56, rx: 16 }),
      svgPart('rect', { class: 'art-paint', x: 128, y: 40, width: 58, height: 32, rx: 14 }),
      svgPart('rect', { class: 'art-glass', x: 94, y: 24, width: 38, height: 20, rx: 7 }),
      svgPart('rect', { class: 'art-stripe', x: 20, y: 44, width: 66, height: 6, rx: 3 }),
      svgPart('circle', { class: 'headlight', cx: 178, cy: 52, r: 5 }),
      svgPart('circle', { class: 'art-wheel', cx: 52, cy: 72, r: 13 }),
      svgPart('circle', { class: 'art-hub', cx: 52, cy: 72, r: 5 }),
      svgPart('circle', { class: 'art-wheel', cx: 156, cy: 72, r: 13 }),
      svgPart('circle', { class: 'art-hub', cx: 156, cy: 72, r: 5 }),
    );
    return drawing;
  }

  function spanWith(className, text = '') {
    const part = document.createElement('span');
    part.className = className;
    part.textContent = text;
    return part;
  }

  // A small home screen: the sky with the truck, a row of tiles and the
  // main button, all drawn from the theme's variables.
  function themePreview() {
    const preview = spanWith('theme-preview');
    const sky = spanWith('theme-preview-sky');
    sky.append(miniTruck());
    const tiles = spanWith('theme-preview-tiles');
    for (const tone of ['coral', 'mint', 'lavender']) {
      const tile = spanWith('theme-preview-tile');
      tile.append(spanWith(`theme-preview-dot theme-preview-${tone}`));
      tiles.append(tile);
    }
    preview.append(sky, tiles, spanWith('theme-preview-button'));
    return preview;
  }

  function themeCard(palette) {
    const card = document.createElement('button');
    card.type = 'button';
    card.className = 'theme-card';
    card.setAttribute('role', 'radio');
    card.dataset.palette = palette.id;
    const words = spanWith('theme-card-words');
    words.append(spanWith('theme-card-name', palette.name), spanWith('theme-card-note', palette.note));
    const check = svgPart('svg', { class: 'icon theme-card-check', 'aria-hidden': 'true' });
    check.append(svgPart('use', { href: '#i-check' }));
    const foot = spanWith('theme-card-foot');
    foot.append(words, check);
    card.append(themePreview(), foot);
    card.addEventListener('click', () => choosePalette(palette.id));
    return card;
  }

  function drawThemeCards() {
    byId('theme-choices').replaceChildren(...palettes.map(themeCard));
    markChosenTheme();
  }

  // Arrow keys move through a radio group and pick as they go, the way
  // radio buttons do.
  function moveWithArrows(group, pick) {
    group.addEventListener('keydown', (event) => {
      const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[event.key];
      if (!step) return;
      event.preventDefault();
      const choices = [...group.querySelectorAll('[role="radio"]')];
      const from = choices.indexOf(document.activeElement);
      const next = choices[(from + step + choices.length) % choices.length];
      next.focus();
      pick(next);
    });
  }

  function openSettings() {
    showThemeRow();
    markChosenAppearance();
    showPINSwitch();
    // passkey.js loads after this script, so it may not have defined the
    // row's updater yet on the very first run.
    if (typeof window.refreshPasskeyRow === 'function') window.refreshPasskeyRow();
    show('settings');
    scrollTo(0, 0);
  }

  function closeSettings() {
    show('home');
    scrollTo(0, 0);
  }

  function openThemes() {
    if (!byId('theme-choices').childElementCount) drawThemeCards();
    markChosenTheme();
    show('themes');
    scrollTo(0, 0);
  }

  function backToSettings() {
    openSettings();
    byId('settings-themes').focus();
  }

  byId('open-settings').addEventListener('click', openSettings);
  byId('settings-back').addEventListener('click', closeSettings);
  byId('settings-ask-pin').addEventListener('click', togglePINSwitch);
  byId('settings-passkeys').addEventListener('click', () => {
    if (typeof window.openPasskeys === 'function') window.openPasskeys();
  });
  byId('settings-themes').addEventListener('click', openThemes);
  byId('themes-back').addEventListener('click', backToSettings);
  for (const choice of byId('appearance-choices').querySelectorAll('[role="radio"]')) {
    choice.addEventListener('click', () => chooseAppearance(choice.dataset.appearance));
  }
  moveWithArrows(byId('appearance-choices'), (choice) => chooseAppearance(choice.dataset.appearance));
  moveWithArrows(byId('theme-choices'), (card) => choosePalette(card.dataset.palette));
  applyPalette();
})();
