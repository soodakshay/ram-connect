// The Ram PIN screen: asked straight after signing in, when a command finds
// no PIN or Ram turned it down, from Settings → Security to change it, and
// before every command when Settings asks for it. The PIN is typed twice
// and only sent once both match; the server checks it with Ram before
// keeping it. A command's PIN is typed once, used for that command only and
// never saved. app.js fires `ram:pin-needed` with the mode ('setup',
// 'change' or 'command'), and in command mode an `answer` to resolve with
// the PIN or null. Uses app.js's byId, show, showHome, api, signOut,
// showToast, messages, messageFor and ramAnswerText. It sits in a function
// so its names can't clash with the other scripts'.

(() => {
  const pinLength = 4;
  // Long enough to see the fourth dot land before the next step.
  const stepPause = 180;

  const input = byId('pin-input');
  const boxes = [...document.querySelectorAll('.pin-box')];
  const nextButton = byId('pin-next');
  const showButton = byId('pin-show');

  let mode = 'setup';
  // The first entry, kept only until the second one matches it or not.
  let firstEntry = '';
  // app.js's resolver while a command waits for its PIN.
  let answerPIN = null;
  let saving = false;
  let showingDigits = false;

  function openPINScreen(newMode, answer) {
    mode = newMode === 'change' || newMode === 'command' ? newMode : 'setup';
    answerPIN = mode === 'command' ? answer : null;
    byId('pin-title').textContent =
      mode === 'change' ? 'Change your Ram PIN' : mode === 'command' ? 'Confirm your Ram PIN' : 'Set your Ram PIN';
    const back = byId('pin-back');
    back.hidden = mode === 'setup';
    back.setAttribute('aria-label', mode === 'command' ? 'Cancel and go home' : 'Back to settings');
    byId('pin-sign-out').hidden = mode !== 'setup';
    startOver();
    show('pin-screen');
    input.focus();
  }

  function startOver() {
    firstEntry = '';
    setStep(
      mode === 'change' ? 'Enter your new PIN' : 'Enter your PIN',
      mode === 'command' ? 'Send' : 'Next',
    );
    clearEntry();
  }

  function setStep(stepText, buttonText) {
    byId('pin-step').textContent = stepText;
    nextButton.textContent = buttonText;
  }

  function clearEntry() {
    input.value = '';
    drawBoxes();
  }

  function digitsIn(text) {
    return text.replace(/\D/g, '').slice(0, pinLength);
  }

  function drawBoxes() {
    const digits = input.value;
    boxes.forEach((box, index) => {
      box.classList.toggle('filled', index < digits.length);
      box.classList.toggle('current', index === digits.length);
      box.textContent = showingDigits && index < digits.length ? digits[index] : '';
    });
    nextButton.disabled = saving || digits.length < pinLength;
  }

  // typed keeps only digits (a pasted "12 34" becomes 1234) and moves on by
  // itself once all four are in.
  function typed() {
    const digits = digitsIn(input.value);
    if (digits !== input.value) input.value = digits;
    drawBoxes();
    if (digits.length === pinLength) setTimeout(advance, stepPause);
  }

  // advance runs from the fourth digit, the button or Enter, so it does
  // nothing unless there's a whole PIN waiting.
  function advance() {
    const entered = input.value;
    if (entered.length !== pinLength || saving) return;
    if (mode === 'command') {
      finishCommandPIN(entered);
      return;
    }
    if (!firstEntry) {
      firstEntry = entered;
      setStep('Enter it again', mode === 'change' ? 'Save new PIN' : 'Save PIN');
      clearEntry();
      input.focus();
      return;
    }
    if (entered !== firstEntry) {
      showToast(messages.pins_differ, { tone: 'problem', title: "The PINs didn't match" });
      startOver();
      input.focus();
      return;
    }
    savePIN(entered);
  }

  // finishCommandPIN hands the typing back to app.js and returns home. The
  // PIN is checked with Ram when the command is sent, not here, and it's
  // never kept.
  function finishCommandPIN(pin) {
    answerCommandPIN(pin);
    firstEntry = '';
    clearEntry();
    showHome();
  }

  function answerCommandPIN(pin) {
    const answer = answerPIN;
    answerPIN = null;
    if (answer) answer(pin);
  }

  async function savePIN(pin) {
    saving = true;
    nextButton.textContent = 'Checking with Ram…';
    drawBoxes();
    const result = await api('PUT', '/api/session/pin', { pin });
    saving = false;

    if (result.ok) {
      pinSaved();
      return;
    }
    // A 401 has already gone to the login page.
    if (result.status === 401) return;
    startOver();
    if (quietErrors.has(result.error)) return;
    showToast(messageFor(result.error), {
      tone: 'problem',
      title: "Couldn't save the PIN",
      detail: ramAnswerText(result.ramStatus),
    });
  }

  function pinSaved() {
    firstEntry = '';
    clearEntry();
    if (mode === 'change') {
      showToast('Commands use the new PIN from now on.', { tone: 'good', title: 'PIN updated' });
      show('settings');
    } else {
      showToast('Your truck is ready for commands.', { tone: 'good', title: 'PIN saved' });
      showHome();
    }
  }

  function toggleDigits() {
    showingDigits = !showingDigits;
    showButton.setAttribute('aria-pressed', String(showingDigits));
    showButton.setAttribute('aria-label', showingDigits ? 'Hide the digits' : 'Show the digits');
    drawBoxes();
    input.focus();
  }

  input.addEventListener('input', typed);
  input.addEventListener('keydown', (event) => {
    if (event.key === 'Enter') advance();
  });
  // The boxes follow the caret's place only while the field has focus.
  input.addEventListener('focus', drawBoxes);
  nextButton.addEventListener('click', advance);
  showButton.addEventListener('click', toggleDigits);
  byId('pin-back').addEventListener('click', () => {
    if (mode === 'command') {
      finishCommandPIN(null);
      return;
    }
    show('settings');
  });
  byId('pin-sign-out').addEventListener('click', signOut);
  byId('settings-security-pin').addEventListener('click', () => openPINScreen('change'));
  document.addEventListener('ram:pin-needed', (event) => {
    const detail = event.detail || {};
    openPINScreen(detail.mode, detail.answer);
  });
  // Signing out leaves nothing of a half-typed PIN behind, and a command
  // waiting on one is called off.
  document.addEventListener('ram:truck', (event) => {
    if (event.detail !== null) return;
    answerCommandPIN(null);
    startOver();
  });
})();
