// Runs before the page is drawn (it isn't deferred), so a saved colour theme
// and light or dark choice are in place for the first paint instead of
// flashing the defaults. app.js and settings.js keep them up to date after.
(() => {
  const palette = localStorage.getItem('palette');
  if (palette) document.documentElement.dataset.palette = palette;
  const theme = localStorage.getItem('theme');
  if (theme) document.documentElement.dataset.theme = theme;
})();
