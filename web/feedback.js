// Command feedback: a short buzz and a chime when a command's result lands.
// iOS Safari has no Vibration API, so there the chime is all there is. The
// browser won't start audio without a tap, so it is unlocked on the command
// press; the result can come much later. app.js's ram:toast says which
// command and how it went; this changes nothing else.

(() => {
  const patterns = {
    good: { notes: [660, 880], buzz: [40, 60, 40] },
    problem: { notes: [330, 247], buzz: [90] },
    info: { notes: [520], buzz: [40] },
  };
  const noteLength = 0.12;
  const volume = 0.06;

  let audio = null;

  function audioContext() {
    if (audio) return audio;
    const Audio = window.AudioContext || window.webkitAudioContext;
    if (!Audio) return null;
    audio = new Audio();
    return audio;
  }

  // Called from the press that starts a command, while the browser still
  // counts it as a gesture.
  function unlockAudio() {
    const context = audioContext();
    if (context && context.state === 'suspended') context.resume();
  }

  function play(notes) {
    const context = audioContext();
    if (!context) return;
    if (context.state === 'running') {
      schedule(context, notes);
    } else {
      context.resume().then(() => schedule(context, notes)).catch(() => {});
    }
  }

  function schedule(context, notes) {
    if (context.state !== 'running') return;
    const start = context.currentTime;
    notes.forEach((frequency, index) => {
      const at = start + index * (noteLength + 0.04);
      const oscillator = context.createOscillator();
      const gain = context.createGain();
      oscillator.type = 'sine';
      oscillator.frequency.value = frequency;
      gain.gain.setValueAtTime(0, at);
      gain.gain.linearRampToValueAtTime(volume, at + 0.01);
      gain.gain.exponentialRampToValueAtTime(0.0001, at + noteLength);
      oscillator.connect(gain).connect(context.destination);
      oscillator.start(at);
      oscillator.stop(at + noteLength + 0.02);
    });
  }

  function buzz(pattern) {
    if (!navigator.vibrate) return;
    navigator.vibrate(pattern);
  }

  function onToast(event) {
    const { tone, action } = event.detail || {};
    if (!action) return;
    const pattern = patterns[tone] || patterns.info;
    buzz(pattern.buzz);
    play(pattern.notes);
  }

  function onPress(event) {
    if (event.target.closest && event.target.closest('[data-action]')) unlockAudio();
  }

  document.addEventListener('pointerdown', onPress, { passive: true });
  document.addEventListener('keydown', onPress);
  document.addEventListener('ram:toast', onToast);
})();
