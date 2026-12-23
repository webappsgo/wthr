'use strict';

(function () {
  const doc = document;
  const win = window;
  function setStatus(node, message, type) {
    if (!node) return;
    node.textContent = message || '';
    node.hidden = !message;
    if (type) node.className = 'alert ' + type;
  }

  function setBusy(form, busy, label) {
    if (!form) return;
    Array.from(form.elements).filter(function (control) { return control.type === 'submit'; }).forEach(function (control) {
      if (busy) {
        if (control.dataset.idleText === undefined) control.dataset.idleText = control.tagName === 'INPUT' ? control.value : control.textContent;
        control.style.setProperty('--btn-hold-width', control.offsetWidth + 'px');
        control.setAttribute('aria-busy', 'true');
        control.setAttribute('aria-disabled', 'true');
        const text = label || control.dataset.loadingText;
        if (text) { if (control.tagName === 'INPUT') control.value = text; else control.textContent = text; }
      } else {
        control.removeAttribute('aria-busy');
        control.removeAttribute('aria-disabled');
        if (control.dataset.idleText !== undefined) {
          if (control.tagName === 'INPUT') control.value = control.dataset.idleText; else control.textContent = control.dataset.idleText;
          delete control.dataset.idleText;
        }
        control.style.removeProperty('--btn-hold-width');
      }
    });
    if (busy) form.dataset.submitting = 'true'; else delete form.dataset.submitting;
  }

  function showToast(message, kind) {
    if (typeof win.wthrToast === 'function') win.wthrToast(message, kind);
  }

  function decodeBase64URL(value) {
    const padded = String(value).replace(/-/g, '+').replace(/_/g, '/') + '==='.slice((String(value).length + 3) % 4);
    const binary = atob(padded);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
    return bytes.buffer;
  }

  function encodeBase64URL(buffer) {
    const bytes = new Uint8Array(buffer);
    let binary = '';
    bytes.forEach(function (byte) { binary += String.fromCharCode(byte); });
    return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
  }

  function publicKeyOptions(value, creation) {
    const options = value.public_key || value.publicKey || value.options || value;
    options.challenge = decodeBase64URL(options.challenge);
    const credentials = creation ? options.excludeCredentials : options.allowCredentials;
    if (Array.isArray(credentials)) {
      const key = creation ? 'excludeCredentials' : 'allowCredentials';
      options[key] = credentials.map(function (credential) {
        return Object.assign({}, credential, { id: decodeBase64URL(credential.id) });
      });
    }
    if (creation && options.user && typeof options.user.id === 'string') options.user.id = decodeBase64URL(options.user.id);
    return options;
  }

  function serializeCredential(credential) {
    const response = credential.response;
    const result = {
      id: credential.id,
      rawId: encodeBase64URL(credential.rawId),
      type: credential.type,
      response: {
        clientDataJSON: encodeBase64URL(response.clientDataJSON)
      }
    };
    if (response.attestationObject) result.response.attestationObject = encodeBase64URL(response.attestationObject);
    if (response.authenticatorData) result.response.authenticatorData = encodeBase64URL(response.authenticatorData);
    if (response.signature) result.response.signature = encodeBase64URL(response.signature);
    if (response.userHandle) result.response.userHandle = encodeBase64URL(response.userHandle);
    return result;
  }

  async function responseJSON(response, message) {
    const payload = await response.json();
    if (!response.ok || payload.ok === false || payload.success === false) {
      const error = payload.error && (payload.error.message || payload.error) || payload.message;
      throw new Error(typeof error === 'string' ? error : message || '');
    }
    return payload.data && typeof payload.data === 'object' ? payload.data : payload;
  }

  function renderRecovery(form, payload, sectionID, listID) {
    const section = doc.getElementById(sectionID);
    const list = doc.getElementById(listID);
    const keys = payload.recovery_keys || payload.recoveryKeys || payload.keys || [];
    const acknowledgement = section && section.querySelector('[data-acknowledgement-id]');
    if (!section || !list || !acknowledgement || !keys.length) throw new Error(form.dataset.msgFailed || '');
    list.replaceChildren();
    keys.forEach(function (key) {
      const item = doc.createElement('li');
      const code = doc.createElement('code');
      code.className = 'api-token';
      code.textContent = key;
      item.appendChild(code);
      list.appendChild(item);
    });
    acknowledgement.value = payload.acknowledgement_id || payload.acknowledgementId || '';
    if (!acknowledgement.value) throw new Error(form.dataset.msgFailed || '');
    section.hidden = false;
    section.focus({ preventScroll: true });
  }

  function enhancePasskeyRegistration() {
    const forms = doc.querySelectorAll('[data-admin-passkey-setup], [data-user-passkey-registration]');
    forms.forEach(function (form) {
      const status = doc.getElementById(form.dataset.userPasskeyRegistration !== undefined ? 'user-passkey-status' : 'admin-passkey-status');
      form.addEventListener('submit', async function (event) {
        event.preventDefault();
        if (!win.isSecureContext || !win.PublicKeyCredential || !navigator.credentials || !navigator.credentials.create) {
          setStatus(status, form.dataset.msgUnsupported || form.dataset.msgFailed || '', 'alert-error');
          return;
        }
        const isUser = form.hasAttribute('data-user-passkey-registration');
        const fields = new FormData(form);
        const csrf = String(fields.get('csrf_token') || '');
        setBusy(form, true, form.dataset.msgStarting || form.dataset.msgWaiting || '');
        setStatus(status, form.dataset.msgStarting || form.dataset.msgWaiting || '', 'alert-info');
        try {
          let started;
          let challengeID;
          if (isUser) {
            started = await fetch(form.action, { method: 'POST', credentials: 'same-origin', body: fields })
              .then(function (response) { return responseJSON(response, form.dataset.msgFailed); });
            challengeID = started.challenge_id || started.challengeId;
          } else {
            const base = form.dataset.apiPath;
            started = await fetch(base + '/passkey/setup', {
              method: 'POST', credentials: 'same-origin',
              headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
              body: JSON.stringify({ current_password: fields.get('current_password') })
            }).then(function (response) { return responseJSON(response, form.dataset.msgFailed); });
            challengeID = started.challenge_id || started.challengeId;
          }
          const credential = await navigator.credentials.create({ publicKey: publicKeyOptions(started, true) });
          if (!credential) throw new Error(form.dataset.msgCancelled || '');
          const credentialData = serializeCredential(credential);
          let completed;
          if (isUser) {
            const completion = new FormData();
            completion.set('csrf_token', csrf);
            completion.set('challenge_id', challengeID || '');
            completion.set('credential', JSON.stringify(credentialData));
            completion.set('name', String(fields.get('name') || ''));
            completed = await fetch(form.dataset.completePath, { method: 'POST', credentials: 'same-origin', body: completion })
              .then(function (response) { return responseJSON(response, form.dataset.msgFailed); });
          } else {
            completed = await fetch(form.dataset.apiPath + '/passkey/register', {
              method: 'POST', credentials: 'same-origin',
              headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
              body: JSON.stringify({ challenge_id: challengeID, credential: credentialData })
            }).then(function (response) { return responseJSON(response, form.dataset.msgFailed); });
          }
          renderRecovery(form, completed, isUser ? 'user-passkey-recovery' : 'admin-passkey-recovery', isUser ? 'user-passkey-recovery-list' : 'admin-passkey-recovery-list');
          setStatus(status, form.dataset.msgSaveKeys || '', 'alert-success');
        } catch (error) {
          const message = error.name === 'NotAllowedError' ? (form.dataset.msgCancelled || '') : (error.message || form.dataset.msgFailed || '');
          setStatus(status, message, 'alert-error');
        } finally {
          setBusy(form, false);
        }
      });
    });
  }

  function enhancePasskeyLogin() {
    const status = doc.getElementById('passkeyStatus');
    if (!status || !status.hasAttribute('data-passkey-login')) return;
    if (!win.PublicKeyCredential || !navigator.credentials || !navigator.credentials.get) {
      setStatus(status, status.dataset.unsupportedMessage || '', 'alert-error');
      return;
    }
    fetch('/server/auth/passkey/challenge', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'X-CSRF-Token': status.dataset.csrfToken || '' }
    }).then(function (response) { return responseJSON(response, status.dataset.startFailedMessage || ''); })
      .then(async function (challenge) {
        const credential = await navigator.credentials.get({ publicKey: publicKeyOptions(challenge.options || challenge, false) });
        if (!credential) throw new Error(status.dataset.cancelledMessage || '');
        const assertion = serializeCredential(credential);
        return fetch('/server/auth/passkey/verify', {
          method: 'POST', credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': status.dataset.csrfToken || '' },
          body: JSON.stringify({ challenge_id: challenge.challenge_id, credential: assertion })
        }).then(function (response) { return responseJSON(response, status.dataset.verifyFailedMessage || ''); });
      }).then(function (result) {
        setStatus(status, status.dataset.successMessage || '', 'alert-success');
        location.assign(result.redirect || '/users/dashboard');
      }).catch(function (error) {
        setStatus(status, error.name === 'NotAllowedError' ? (status.dataset.cancelledMessage || '') : (error.message || status.dataset.failedMessage || ''), 'alert-error');
      });
  }

  function enhanceAdminReauthentication() {
    doc.querySelectorAll('[data-admin-reauth-form]').forEach(function (form) {
      form.addEventListener('submit', async function (event) {
        const fields = new FormData(form);
        if (form.dataset.hasPasskeys !== 'true' || String(fields.get('totp_code') || '').trim() || String(fields.get('credential') || '').trim()) return;
        event.preventDefault();
        if (!win.isSecureContext || !win.PublicKeyCredential || !navigator.credentials || !navigator.credentials.get) {
          showToast(form.dataset.reauthError || '', 'error');
          return;
        }
        setBusy(form, true);
        try {
          const challenge = await fetch(form.dataset.challengePath, {
            method: 'POST', credentials: 'same-origin',
            headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': String(fields.get('csrf_token') || '') },
            body: '{}'
          }).then(function (response) { return responseJSON(response, form.dataset.reauthError); });
          const assertion = await navigator.credentials.get({ publicKey: publicKeyOptions(challenge.public_key, false) });
          if (!assertion) throw new Error(form.dataset.reauthError || '');
          form.querySelector('[name="challenge_id"]').value = challenge.challenge_id;
          form.querySelector('[name="credential"]').value = JSON.stringify(serializeCredential(assertion));
          form.submit();
        } catch (_error) {
          setBusy(form, false);
          showToast(form.dataset.reauthError || '', 'error');
        }
      });
    });
  }


  enhancePasskeyRegistration();
  enhancePasskeyLogin();
  enhanceAdminReauthentication();
})();
