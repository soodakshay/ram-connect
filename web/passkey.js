// Touch ID / Face ID: passkeys that approve a command on this device. A
// passkey is enrolled here, listed, and removed here; app.js asks for one
// before a command when Settings says so (`askPasskey`). The server still
// uses the Ram PIN it keeps sealed, so a PIN has to be set first.
// Uses app.js's api, byId, element, show, showToast, messageFor,
// ramAnswerText, messages, quietErrors, currentScreen, passkeyProblem,
// passkeysAvailable, ramPINSet and refreshRamPINSet. It sits in a function
// so its names can't clash with the other scripts'.

(() => {
  // The saved list, or null until it has been read once.
  let passkeys = null;
  let loadingPasskeys = false;
  // Bumped on sign-out so a list request already on its way can't put the
  // old device's passkeys back after they were forgotten.
  let passkeysGeneration = 0;
  // Why the server can't offer passkeys right now, if it said. A plain
  // server problem is shown as a note; `serverUnavailable` means passkeys
  // themselves are turned off, which also changes the row and switch.
  let serverProblem = '';
  let serverUnavailable = false;
  // The origin the server says passkeys belong to, when it sends one.
  let serverOrigin = '';
  // Whether this device has a screen lock and platform authenticator.
  // Null means it hasn't been checked, or the browser doesn't say.
  let platformUsable = null;
  let platformCheck = null;
  // app.js's resolver while a command waits for its passkey, and a count
  // so a slow old ceremony can't answer a newer command.
  let pendingAnswer = null;
  let answerGeneration = 0;

  function asksForPasskey() {
    return localStorage.getItem('askPasskey') === 'yes';
  }

  function showAskSwitch() {
    byId('passkeys-ask').setAttribute('aria-checked', String(asksForPasskey()));
  }

  function platformProblem() {
    if (platformUsable !== false) return '';
    return 'This device has no screen lock or platform authenticator set up, so Touch ID / Face ID can’t approve commands. Set a screen lock, or use your Ram PIN.';
  }

  function originProblem() {
    if (!serverOrigin) return '';
    try {
      if (new URL(serverOrigin).origin === location.origin) return '';
    } catch (error) {
      // A broken origin from the server can't match this page either.
    }
    return 'Passkeys are set up for a different address. Open the app at its HTTPS tailnet address, then try again.';
  }

  function isUnavailable() {
    return Boolean(passkeyProblem()) || platformUsable === false || Boolean(originProblem()) || serverUnavailable;
  }

  function passkeyState() {
    if (isUnavailable()) return 'unavailable';
    if (!passkeys || passkeys.length === 0) return 'setup';
    return asksForPasskey() ? 'on' : 'off';
  }

  // The Settings row and the screen both say whether a passkey is set up,
  // whether approval is on, or that passkeys can't be used here at all.
  function updateRow() {
    const state = passkeyState();
    const value = byId('settings-passkeys-value');
    if (value) {
      value.textContent = {
        unavailable: 'Unavailable',
        setup: 'Set up',
        on: 'On',
        off: 'Off',
      }[state];
    }
    const status = byId('passkeys-status');
    if (status) {
      if (state === 'unavailable') status.textContent = 'Passkeys can’t be used here right now.';
      else if (passkeys === null) status.textContent = 'Checking for passkeys…';
      else if (state === 'setup') status.textContent = 'No passkey is set up on this device yet.';
      else if (state === 'on') status.textContent = 'Commands ask for Touch ID or Face ID on this device.';
      else status.textContent = 'A passkey is set up, but commands don’t ask for one.';
    }
  }

  function refreshPasskeyRow() {
    updateRow();
    if (!passkeysAvailable()) return;
    refreshPlatformAvailability();
    if (passkeys === null && !loadingPasskeys) loadPasskeys();
  }

  function enrollmentProblem() {
    if (passkeyProblem()) return passkeyProblem();
    if (platformProblem()) return platformProblem();
    if (originProblem()) return originProblem();
    if (serverUnavailable) return messages.passkey_unavailable;
    if (!ramPINSet()) {
      return 'Set your Ram PIN first (Settings → Security). A passkey approves a command, but the server still uses the PIN it keeps sealed.';
    }
    return '';
  }

  function canEnroll() {
    return enrollmentProblem() === '';
  }

  function switchOnProblem() {
    const problem = enrollmentProblem();
    if (problem) return problem;
    if (passkeys === null) return 'Still checking for passkeys. Try again in a moment.';
    if (passkeys.length === 0) return 'Add this device first, so a passkey can approve commands.';
    return '';
  }

  function updateAddButton() {
    const button = byId('passkeys-add');
    if (!button) return;
    button.disabled = !canEnroll();
  }

  function updateNote() {
    const note = byId('passkeys-note');
    if (!note) return;
    let text = passkeyProblem();
    if (!text) text = platformProblem();
    if (!text) text = originProblem();
    if (!text && serverUnavailable) text = messages.passkey_unavailable;
    if (!text) text = serverProblem;
    if (!text && !ramPINSet()) {
      text = 'Set your Ram PIN first (Settings → Security). A passkey approves a command, but the server still uses the PIN it keeps sealed.';
    }
    note.textContent = text;
    note.hidden = !text;
    updateAddButton();
  }

  // An already-on switch must not survive losing the last passkey, a
  // screen-lock change, a different origin, or the server turning passkeys
  // off. A network hiccup doesn't come through here, so it leaves the
  // switch alone.
  function enforceAskSwitch() {
    if (!asksForPasskey()) {
      showAskSwitch();
      return;
    }
    if (passkeys === null) {
      showAskSwitch();
      return;
    }
    const problem = switchOnProblem();
    if (!problem) {
      showAskSwitch();
      return;
    }
    localStorage.removeItem('askPasskey');
    showAskSwitch();
    updateRow();
    showToast(problem, { tone: 'info', title: 'Ask before every command is off' });
  }

  async function refreshPlatformAvailability() {
    if (!window.PublicKeyCredential ||
        typeof window.PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable !== 'function') {
      platformUsable = null;
      updateRow();
      renderPasskeys();
      return platformUsable;
    }
    if (!platformCheck) {
      platformCheck = Promise.resolve()
        .then(() => window.PublicKeyCredential.isUserVerifyingPlatformAuthenticatorAvailable())
        .then((answer) => { platformUsable = answer === true; })
        .catch(() => { platformUsable = false; })
        .finally(() => { platformCheck = null; });
    }
    await platformCheck;
    updateRow();
    renderPasskeys();
    return platformUsable;
  }

  function toggleAskSwitch() {
    if (asksForPasskey()) {
      localStorage.removeItem('askPasskey');
      showAskSwitch();
      updateRow();
      return;
    }
    const problem = switchOnProblem();
    if (problem) {
      showToast(problem, { tone: 'problem', title: "Can't turn on passkey approval" });
      showAskSwitch();
      updateRow();
      return;
    }
    localStorage.setItem('askPasskey', 'yes');
    showAskSwitch();
    updateRow();
  }

  async function openPasskeys() {
    show('passkeys');
    scrollTo(0, 0);
    showAskSwitch();
    updateNote();
    // The PIN may have been set since app.js last checked the session.
    if (!ramPINSet()) {
      await refreshRamPINSet();
      if (currentScreen !== 'passkeys') return;
      updateNote();
    }
    await refreshPlatformAvailability();
    if (currentScreen !== 'passkeys') return;
    updateNote();
    updateRow();
    await loadPasskeys();
  }

  function closePasskeys() {
    refreshPasskeyRow();
    show('settings');
    scrollTo(0, 0);
    byId('settings-passkeys').focus();
  }

  async function loadPasskeys() {
    if (loadingPasskeys) return;
    loadingPasskeys = true;
    const generation = passkeysGeneration;
    updateRow();
    const result = await api('GET', '/api/passkeys');
    if (generation !== passkeysGeneration) return;
    loadingPasskeys = false;
    if (result.ok) {
      const data = result.data || {};
      serverUnavailable = data.available === false;
      passkeys = serverUnavailable ? [] : data.passkeys || [];
      serverOrigin = typeof data.origin === 'string' ? data.origin : '';
      serverProblem = '';
    } else if (result.status === 401 || quietErrors.has(result.error)) {
      updateRow();
      return;
    } else if (result.error === 'passkey_unavailable') {
      serverUnavailable = true;
      serverProblem = '';
      serverOrigin = '';
      if (passkeys === null) passkeys = [];
    } else {
      // A network or storage problem isn't proof that the passkeys are
      // gone, so keep the list and the switch as they were.
      serverProblem = messageFor(result.error);
      if (passkeys !== null) renderPasskeys();
      updateRow();
      updateNote();
      return;
    }
    renderPasskeys();
    updateNote();
    enforceAskSwitch();
    updateRow();
  }

  function renderPasskeys() {
    const list = byId('passkeys-list');
    if (!list) return;
    if (!passkeys || passkeys.length === 0) {
      const text = isUnavailable()
        ? 'Passkeys can’t be used here right now.'
        : 'No passkeys yet. Add this device to approve commands with its screen lock.';
      list.replaceChildren(element('p', 'muted passkeys-empty', text));
      return;
    }
    list.replaceChildren(...passkeys.map(passkeyRow));
  }

  function passkeyRow(passkey) {
    const text = element('div', 'passkey-row-text');
    text.append(element('span', 'passkey-name', passkey.name || 'This device'));
    const detail = passkeyDetail(passkey);
    if (detail) text.append(element('span', 'muted passkey-detail', detail));

    const remove = element('button', 'passkey-remove', 'Remove');
    remove.type = 'button';
    remove.setAttribute('aria-label', 'Remove ' + (passkey.name || 'this passkey'));
    remove.addEventListener('click', () => removePasskey(passkey, remove));

    const row = element('div', 'settings-row passkey-row');
    row.append(text, remove);
    return row;
  }

  function passkeyDetail(passkey) {
    const parts = [];
    const added = passkeyDate(passkey.createdAt);
    if (added) parts.push('Added ' + added);
    const used = passkeyDate(passkey.lastUsedAt);
    if (used) parts.push('Last used ' + used);
    else parts.push('Not used yet');
    return parts.join(' · ');
  }

  function passkeyDate(isoTime) {
    if (!isoTime) return '';
    const moment = new Date(isoTime);
    if (Number.isNaN(moment.getTime())) return '';
    return moment.toLocaleDateString(undefined, { month: 'short', day: 'numeric', year: 'numeric' });
  }

  async function addPasskey() {
    if (!canEnroll()) return;
    const platform = await refreshPlatformAvailability();
    if (platform === false) {
      updateNote();
      updateRow();
      showToast(platformProblem(), { tone: 'problem', title: "Couldn't add a passkey" });
      return;
    }
    if (!canEnroll()) return;
    const button = byId('passkeys-add');
    button.disabled = true;
    button.textContent = 'Waiting for Touch ID…';
    try {
      const optionsAnswer = await api('POST', '/api/passkeys/options', {});
      if (!optionsAnswer.ok) {
        noteServerUnavailable(optionsAnswer);
        reportPasskeyError(optionsAnswer);
        return;
      }
      let publicKey;
      try {
        const data = optionsAnswer.data || {};
        publicKey = creationOptions(data.publicKey || data);
      } catch (error) {
        showToast('The server sent a passkey request the app couldn’t read.', {
          tone: 'problem',
          title: "Couldn't add a passkey",
        });
        return;
      }
      let credential;
      try {
        credential = await navigator.credentials.create({ publicKey });
      } catch (error) {
        if (!cancelled(error)) {
          showToast('Couldn’t add a passkey. Make sure this device has a screen lock set up.', {
            tone: 'problem',
            title: "Couldn't add a passkey",
          });
        }
        return;
      }
      if (!credential) return;

      const saved = await api('POST', '/api/passkeys', credentialJSON(credential));
      if (!saved.ok) {
        noteServerUnavailable(saved);
        reportPasskeyError(saved);
        return;
      }
      showToast('Commands can now be approved with Touch ID or Face ID.', {
        tone: 'good',
        title: 'Passkey added',
      });
      passkeys = null;
      await loadPasskeys();
    } finally {
      button.textContent = 'Add this device';
      updateAddButton();
    }
  }

  async function removePasskey(passkey, button) {
    button.disabled = true;
    const result = await api('DELETE', '/api/passkeys/' + encodeURIComponent(passkey.id));
    button.disabled = false;
    if (!result.ok) {
      if (result.error === 'passkey_not_found') {
        showToast(messages.passkey_not_found, { tone: 'info', title: 'Passkey not there any more' });
        forgetPasskey(passkey);
        await loadPasskeys();
        return;
      }
      reportPasskeyError(result);
      return;
    }
    showToast('That passkey won’t approve commands any more.', { tone: 'good', title: 'Passkey removed' });
    forgetPasskey(passkey);
    await loadPasskeys();
  }

  function forgetPasskey(passkey) {
    passkeys = (passkeys || []).filter((kept) => kept.id !== passkey.id);
    renderPasskeys();
    updateRow();
    enforceAskSwitch();
  }

  // Only enrolment and the saved list turn the screen's note on; an
  // assertion can say "unavailable" simply because no passkey is enrolled,
  // which is what "Add this device" fixes.
  function noteServerUnavailable(result) {
    if (result && result.error === 'passkey_unavailable') {
      serverUnavailable = true;
      serverProblem = '';
      serverOrigin = '';
      updateNote();
    }
  }

  function reportPasskeyError(result) {
    if (!result || result.status === 401 || quietErrors.has(result.error)) return;
    showToast(messageFor(result.error), {
      tone: 'problem',
      title: "Passkey didn't work",
      detail: ramAnswerText(result.ramStatus),
    });
  }

  // WebAuthn uses ArrayBuffers; the server sends base64url text. These two
  // helpers are the only place the two meet.
  function base64urlToBuffer(value) {
    const base64 = String(value).replace(/-/g, '+').replace(/_/g, '/');
    const padded = base64.padEnd(Math.ceil(base64.length / 4) * 4, '=');
    const binary = atob(padded);
    const bytes = new Uint8Array(binary.length);
    for (let index = 0; index < binary.length; index++) bytes[index] = binary.charCodeAt(index);
    return bytes.buffer;
  }

  function bufferToBase64url(value) {
    const bytes = new Uint8Array(value);
    let binary = '';
    for (let index = 0; index < bytes.length; index++) binary += String.fromCharCode(bytes[index]);
    return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }

  function descriptorFrom(credential) {
    return { ...credential, id: base64urlToBuffer(credential.id) };
  }

  function creationOptions(publicKey) {
    const options = { ...publicKey, challenge: base64urlToBuffer(publicKey.challenge) };
    if (publicKey.user) options.user = { ...publicKey.user, id: base64urlToBuffer(publicKey.user.id) };
    if (publicKey.excludeCredentials) {
      options.excludeCredentials = publicKey.excludeCredentials.map(descriptorFrom);
    }
    return options;
  }

  function requestOptions(publicKey) {
    const options = { ...publicKey, challenge: base64urlToBuffer(publicKey.challenge) };
    if (publicKey.allowCredentials) {
      options.allowCredentials = publicKey.allowCredentials.map(descriptorFrom);
    }
    return options;
  }

  // The standard PublicKeyCredential JSON the server reads. Newer browsers
  // can do this themselves; the fallback covers the rest.
  function credentialJSON(credential) {
    if (typeof credential.toJSON === 'function') return credential.toJSON();
    const response = credential.response;
    const answer = {
      id: credential.id,
      rawId: bufferToBase64url(credential.rawId),
      type: credential.type,
      response: {},
      clientExtensionResults: credential.getClientExtensionResults ? credential.getClientExtensionResults() : {},
    };
    if (credential.authenticatorAttachment) answer.authenticatorAttachment = credential.authenticatorAttachment;
    if (response.clientDataJSON) answer.response.clientDataJSON = bufferToBase64url(response.clientDataJSON);
    if (response.attestationObject) answer.response.attestationObject = bufferToBase64url(response.attestationObject);
    if (response.authenticatorData) answer.response.authenticatorData = bufferToBase64url(response.authenticatorData);
    if (response.signature) answer.response.signature = bufferToBase64url(response.signature);
    if (response.userHandle) answer.response.userHandle = bufferToBase64url(response.userHandle);
    if (typeof response.getTransports === 'function') answer.response.transports = response.getTransports();
    if (typeof response.getPublicKeyAlgorithm === 'function') {
      answer.response.publicKeyAlgorithm = response.getPublicKeyAlgorithm();
    }
    if (typeof response.getPublicKey === 'function') {
      const publicKey = response.getPublicKey();
      if (publicKey) answer.response.publicKey = bufferToBase64url(publicKey);
    }
    return answer;
  }

  function cancelled(error) {
    return Boolean(error) && (error.name === 'NotAllowedError' || error.name === 'AbortError');
  }

  function finishPasskey(result, generation) {
    if (generation !== answerGeneration) return;
    const answer = pendingAnswer;
    pendingAnswer = null;
    if (answer) answer(result);
  }

  // A passkey_unavailable from an assertion is usually "no passkey is
  // enrolled"; the list says so when it is known. The app falls back to the
  // PIN for either that or the service being off.
  function approvalErrorFrom(result) {
    if (result.error === 'passkey_unavailable') {
      return passkeys && passkeys.length === 0 ? 'passkey_not_set_up' : 'passkey_unavailable';
    }
    if (result.error === 'passkey_not_set_up') return 'passkey_not_set_up';
    if (result.error === 'passkey_not_found') return 'passkey_not_set_up';
    if (result.error === 'passkey_rejected') return 'passkey_rejected';
    return result.error || 'passkey_rejected';
  }

  async function answerPasskeyRequest(detail) {
    if (typeof detail.answer !== 'function') return;
    if (pendingAnswer) pendingAnswer({ cancelled: true });
    answerGeneration += 1;
    const generation = answerGeneration;
    pendingAnswer = detail.answer;
    const finish = (result) => finishPasskey(result, generation);

    if (!passkeysAvailable()) {
      finish({ error: 'passkey_unavailable' });
      return;
    }
    const platform = await refreshPlatformAvailability();
    if (platform === false) {
      finish({ error: 'passkey_unavailable' });
      return;
    }
    if (originProblem() || serverUnavailable) {
      finish({ error: 'passkey_unavailable' });
      return;
    }

    try {
      const optionsAnswer = await api('POST', '/api/passkeys/assert/options?action=' + encodeURIComponent(detail.action));
      if (!optionsAnswer.ok) {
        finish({ error: approvalErrorFrom(optionsAnswer) });
        return;
      }

      let publicKey;
      try {
        const data = optionsAnswer.data || {};
        publicKey = requestOptions(data.publicKey || data);
      } catch (error) {
        finish({ error: 'passkey_rejected' });
        return;
      }

      let credential;
      try {
        credential = await navigator.credentials.get({ publicKey });
      } catch (error) {
        finish(cancelled(error) ? { cancelled: true } : { error: 'passkey_rejected' });
        return;
      }
      if (!credential) {
        finish({ cancelled: true });
        return;
      }

      const verified = await api('POST', '/api/passkeys/assert?action=' + encodeURIComponent(detail.action), credentialJSON(credential));
      if (!verified.ok) {
        finish({ error: approvalErrorFrom(verified) });
        return;
      }
      const token = verified.data && verified.data.token;
      finish(token ? { token } : { error: 'passkey_rejected' });
    } catch (error) {
      finish({ error: 'passkey_rejected' });
    }
  }

  byId('passkeys-back').addEventListener('click', closePasskeys);
  byId('passkeys-add').addEventListener('click', addPasskey);
  byId('passkeys-ask').addEventListener('click', toggleAskSwitch);
  document.addEventListener('ram:passkey-needed', (event) => {
    answerPasskeyRequest(event.detail || {});
  });
  // Signing out calls off a command waiting on a passkey, forgets the list
  // (passkeys belong to the device cookie that just went away), and turns
  // approval off so the next session doesn't ask for an orphaned one.
  document.addEventListener('ram:truck', (event) => {
    if (event.detail !== null) return;
    finishPasskey({ cancelled: true }, answerGeneration);
    passkeysGeneration += 1;
    loadingPasskeys = false;
    passkeys = null;
    serverProblem = '';
    serverUnavailable = false;
    serverOrigin = '';
    platformUsable = null;
    localStorage.removeItem('askPasskey');
    showAskSwitch();
    renderPasskeys();
    updateRow();
  });

  // settings.js opens the screen and refreshes its row through these.
  window.openPasskeys = openPasskeys;
  window.refreshPasskeyRow = refreshPasskeyRow;

  showAskSwitch();
  updateRow();
})();
