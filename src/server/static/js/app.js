'use strict';

(function () {
  const doc = document;
  const win = window;

  const navigationToggle = doc.querySelector('[data-js-nav-toggle]');
  const navigationPanel = doc.querySelector('[data-js-nav-panel]');
  const navigationLinks = doc.querySelector('.nav-links');
  const navigationHeader = navigationToggle && navigationToggle.nextElementSibling;

  if (navigationToggle && navigationPanel && navigationLinks && navigationHeader) {
    const desktopNavigation = win.matchMedia('(min-width: 768px)');
    const updateNavigationOverflow = function () {
      if (!desktopNavigation.matches) {
        doc.documentElement.classList.remove('nav-collapsed');
        return;
      }
      doc.documentElement.classList.toggle('nav-collapsed', navigationLinks.scrollWidth > navigationLinks.clientWidth);
    };
    const focusableNavigationItems = function () {
      return Array.from(navigationPanel.querySelectorAll('a[href], button:not(:disabled), [tabindex]:not([tabindex="-1"])'));
    };

    updateNavigationOverflow();
    win.addEventListener('resize', updateNavigationOverflow, { passive: true });
    if (typeof win.ResizeObserver === 'function') {
      const navigationObserver = new win.ResizeObserver(updateNavigationOverflow);
      navigationObserver.observe(navigationHeader);
      navigationObserver.observe(navigationLinks);
    }

    navigationToggle.addEventListener('change', function () {
      if (navigationToggle.checked) {
        const firstItem = focusableNavigationItems()[0];
        if (firstItem) firstItem.focus();
      } else {
        navigationToggle.focus();
      }
    });

    doc.addEventListener('keydown', function (event) {
      if (!navigationToggle.checked) return;
      if (event.key === 'Escape') {
        navigationToggle.checked = false;
        navigationToggle.focus();
        return;
      }
      if (event.key !== 'Tab') return;
      const items = focusableNavigationItems();
      if (!items.length) return;
      const firstItem = items[0];
      const lastItem = items[items.length - 1];
      if (event.shiftKey && (doc.activeElement === firstItem || !navigationPanel.contains(doc.activeElement))) {
        event.preventDefault();
        lastItem.focus();
      } else if (!event.shiftKey && (doc.activeElement === lastItem || !navigationPanel.contains(doc.activeElement))) {
        event.preventDefault();
        firstItem.focus();
      }
    });
  }

  function offlineStrings() {
    function value(name) {
      const node = doc.querySelector('meta[name="wthr-offline-' + name + '"]');
      return node ? node.content : '';
    }
    return {
      title: value('title'),
      heading: value('heading'),
      message: value('message'),
      unavailable: value('unavailable'),
      unavailable_title: value('unavailable-title'),
      unavailable_heading: value('unavailable-heading'),
      unavailable_message: value('unavailable-message'),
      reload: value('reload'),
      lang: doc.documentElement.lang || 'en',
      dir: doc.documentElement.dir || 'ltr'
    };
  }

  const buildStampNode = doc.querySelector('meta[name="wthr-build-stamp"]');
  const renderedBuildStamp = buildStampNode ? buildStampNode.content : '';
  let buildReloadScheduled = false;
  try {
    if (renderedBuildStamp && win.sessionStorage.getItem('wthr_recovered') === renderedBuildStamp) {
      win.sessionStorage.removeItem('wthr_recovered');
    }
  } catch (_error) {}

  function isFormDirty() {
    return !!doc.querySelector('form[data-dirty="true"]');
  }

  function showBuildReloadAction() {
    const dock = doc.getElementById('banner-dock');
    if (!dock || dock.querySelector('[data-build-reload]')) return;
    const notice = doc.createElement('div');
    notice.className = 'site-banner site-banner-info';
    notice.setAttribute('role', 'status');
    const text = doc.createElement('span');
    text.className = 'site-banner-text';
    text.textContent = dock.dataset.updateAvailable || '';
    const button = doc.createElement('button');
    button.className = 'btn btn-primary btn-sm';
    button.type = 'button';
    button.dataset.buildReload = 'true';
    button.textContent = dock.dataset.updateNow || '';
    button.addEventListener('click', function () { win.location.reload(); });
    notice.append(text, button);
    dock.append(notice);
  }

  function inspectBuildResponse(response) {
    const responseStamp = response.headers.get('X-Build');
    if (!renderedBuildStamp || !responseStamp || responseStamp === renderedBuildStamp || buildReloadScheduled) return Promise.resolve(response);
    buildReloadScheduled = true;
    return response.clone().arrayBuffer().catch(function () {}).then(function () {
      win.setTimeout(function () {
        if (isFormDirty()) {
          showBuildReloadAction();
          return;
        }
        try {
          if (win.sessionStorage.getItem('wthr_recovered') === responseStamp) return;
          win.sessionStorage.setItem('wthr_recovered', responseStamp);
        } catch (_error) {}
        win.location.reload();
      }, 0);
      return response;
    });
  }

  if (typeof win.fetch === 'function') {
    const fetch = win.fetch.bind(win);
    win.fetch = function () {
      return fetch.apply(null, arguments).then(inspectBuildResponse);
    };
  }

  doc.addEventListener('input', function (event) {
    const form = event.target && event.target.closest ? event.target.closest('form') : null;
    if (form && !form.matches('.theme-toggle-form, .cookie-button-form, [method="dialog"]')) form.dataset.dirty = 'true';
  });
  doc.addEventListener('change', function (event) {
    const form = event.target && event.target.closest ? event.target.closest('form') : null;
    if (form && !form.matches('.theme-toggle-form, .cookie-button-form, [method="dialog"]')) form.dataset.dirty = 'true';
  });

  function showBootFailure() {
    const strings = offlineStrings();
    doc.title = strings.title;
    const main = doc.createElement('main');
    main.setAttribute('role', 'alert');
    const heading = doc.createElement('h1');
    heading.textContent = strings.heading;
    const message = doc.createElement('p');
    message.textContent = strings.unavailable;
    const reload = doc.createElement('a');
    reload.href = '#';
    reload.textContent = strings.reload;
    reload.addEventListener('click', function (event) {
      event.preventDefault();
      win.location.reload();
    });
    main.append(heading, message, reload);
    doc.body.replaceChildren(main);
  }

  function startBootWatchdog() {
    const timer = win.setTimeout(function () {
      let recovered = false;
      try {
        recovered = win.sessionStorage.getItem('wthr_recovered') === 'true';
      } catch (_error) {}
      if (recovered) {
        showBootFailure();
        return;
      }
      try {
        win.sessionStorage.setItem('wthr_recovered', 'true');
      } catch (_error) {}
      const clean = Promise.all([
        'serviceWorker' in navigator
          ? navigator.serviceWorker.getRegistrations().then(function (registrations) {
            return Promise.all(registrations.map(function (registration) { return registration.unregister(); }));
          })
          : Promise.resolve(),
        'caches' in win
          ? win.caches.keys().then(function (keys) {
            return Promise.all(keys.map(function (key) { return win.caches.delete(key); }));
          })
          : Promise.resolve()
      ]);
      win.setTimeout(function () { win.location.reload(); }, 1500);
      clean.catch(function () {});
    }, 10000);
    function rendered() { win.clearTimeout(timer); }
    if (doc.readyState === 'loading') doc.addEventListener('DOMContentLoaded', rendered, { once: true });
    else rendered();
  }

  startBootWatchdog();

  function startHealthRefresh() {
    const refresh = doc.querySelector('[data-health-refresh]');
    if (!refresh) return;
    const indicator = doc.createElement('p');
    indicator.className = 'auto-refresh';
    indicator.append(doc.createTextNode(refresh.dataset.countdownLabel + ' '));
    const countdown = doc.createElement('span');
    countdown.id = 'countdown';
    indicator.append(countdown, doc.createTextNode('s '));
    const toggle = doc.createElement('button');
    toggle.type = 'button';
    toggle.setAttribute('aria-pressed', 'false');
    toggle.dataset.pauseLabel = refresh.dataset.pauseLabel;
    toggle.dataset.resumeLabel = refresh.dataset.resumeLabel;
    toggle.textContent = toggle.dataset.pauseLabel;
    indicator.append(toggle);
    refresh.closest('p').after(indicator);
    let remaining = 30;
    let paused = win.matchMedia('(prefers-reduced-motion: reduce)').matches;
    function render() {
      countdown.textContent = String(remaining);
      toggle.setAttribute('aria-pressed', String(paused));
      toggle.textContent = paused ? toggle.dataset.resumeLabel : toggle.dataset.pauseLabel;
    }
    toggle.addEventListener('click', function () {
      paused = !paused;
      if (!paused) remaining = 30;
      render();
    });
    render();
    win.setInterval(function () {
      if (paused) return;
      remaining -= 1;
      if (remaining <= 0) {
        win.location.reload();
        return;
      }
      render();
    }, 1000);
  }

  startHealthRefresh();

  function setStatus(node, message, type) {
    if (!node) return;
    node.textContent = message || '';
    node.hidden = !message;
    if (type) node.className = 'alert ' + type;
  }

  function submitControlLabel(control) {
    return control.tagName === 'INPUT' ? control.value : control.textContent;
  }

  function setSubmitControlLabel(control, label) {
    if (control.tagName === 'INPUT') control.value = label;
    else control.textContent = label;
  }

  function setBusy(form, busy, label) {
    if (!form) return;
    Array.from(form.elements).filter(function (control) {
      return control.type === 'submit';
    }).forEach(function (control) {
      if (busy) {
        if (control.dataset.idleText === undefined) control.dataset.idleText = submitControlLabel(control);
        control.style.setProperty('--btn-hold-width', control.offsetWidth + 'px');
        control.setAttribute('aria-busy', 'true');
        control.setAttribute('aria-disabled', 'true');
        const loadingText = label || control.dataset.loadingText;
        if (loadingText) setSubmitControlLabel(control, loadingText);
      } else {
        control.removeAttribute('aria-busy');
        control.removeAttribute('aria-disabled');
        if (control.dataset.idleText !== undefined) {
          setSubmitControlLabel(control, control.dataset.idleText);
          delete control.dataset.idleText;
        }
        control.style.removeProperty('--btn-hold-width');
      }
    });
    if (busy) form.dataset.submitting = 'true';
    else delete form.dataset.submitting;
  }

  function showToast(message, kind) {
    const region = doc.getElementById('toast-container');
    if (!region || !message) return;
    const toast = doc.createElement('div');
    toast.className = 'toast' + (kind ? ' toast-' + kind : '');
    toast.setAttribute('role', kind === 'error' ? 'alert' : 'status');
    const text = doc.createElement('span');
    text.className = 'toast-message';
    text.textContent = message;
    toast.appendChild(text);
    const close = doc.createElement('button');
    close.type = 'button';
    close.className = 'toast-close';
    close.dataset.jsToastDismiss = '';
    close.setAttribute('aria-label', region.dataset.dismissLabel || '');
    close.textContent = '×';
    toast.appendChild(close);
    region.appendChild(toast);
    const duration = Number(kind === 'warning' ? region.dataset.toastWarningDuration : region.dataset.toastDuration) || 5000;
    win.setTimeout(function () { toast.remove(); }, duration);
  }

  function copyValue(button) {
    const targetID = button.dataset.copyTarget;
    const target = targetID ? doc.getElementById(targetID) : null;
    const value = button.dataset.copy || (target ? (target.innerText || target.textContent) : '');
    if (!value || !navigator.clipboard || !navigator.clipboard.writeText) return;
    navigator.clipboard.writeText(value).then(function () {
      const previous = button.textContent;
      button.textContent = button.dataset.copiedLabel || '';
      button.setAttribute('aria-live', 'polite');
      win.setTimeout(function () { button.textContent = previous; }, 2000);
    }).catch(function () {
      showToast(button.dataset.copyFailure || '', 'error');
    });
  }

  function enhanceForms() {
    doc.addEventListener('submit', function (event) {
      const form = event.target;
      if (!(form instanceof HTMLFormElement)) return;
      if (form.method === 'dialog') return;
      if (form.matches('[data-js-confirm]') && form.dataset.jsConfirmed !== 'true') {
        const dialogID = form.dataset.jsConfirmDialog;
        const dialog = dialogID ? doc.getElementById(dialogID) : null;
        if (dialog instanceof HTMLDialogElement && typeof dialog.showModal === 'function') {
          event.preventDefault();
          if (!form.checkValidity()) {
            form.reportValidity();
            return;
          }
          dialog.pendingForm = form;
          dialog.pendingSubmitter = event.submitter;
          dialog.showModal();
          return;
        }
      }
      if (form.dataset.jsConfirmed === 'true') delete form.dataset.jsConfirmed;
      if (form.dataset.submitting) {
        event.preventDefault();
        return;
      }
      setBusy(form, true, form.dataset.loadingText || '');
    }, true);

    win.addEventListener('pageshow', function (event) {
      if (!event.persisted) return;
      doc.querySelectorAll('form[data-submitting]').forEach(function (form) {
        setBusy(form, false);
      });
    });

    doc.addEventListener('keydown', function (event) {
      if (event.key !== 'Tab') return;
      const dialog = event.target.closest('dialog[open]');
      if (!dialog) return;
      const controls = Array.from(dialog.querySelectorAll('a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])'))
        .filter(function (control) { return control.getClientRects().length > 0; });
      if (controls.length === 0) {
        event.preventDefault();
        dialog.focus();
        return;
      }
      const first = controls[0];
      const last = controls[controls.length - 1];
      if (event.shiftKey && (event.target === first || !dialog.contains(event.target))) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && (event.target === last || !dialog.contains(event.target))) {
        event.preventDefault();
        first.focus();
      }
    }, true);

    doc.addEventListener('click', function (event) {
      const button = event.target.closest('[data-js-copy]');
      if (button) copyValue(button);
      const dismiss = event.target.closest('[data-js-toast-dismiss]');
      if (dismiss) {
        const target = dismiss.closest('.toast, .flash-alert, .alert');
        if (target) target.remove();
      }
      const open = event.target.closest('[data-js-dialog-open]');
      if (open) {
        const dialog = doc.getElementById(open.dataset.jsDialogOpen);
        if (dialog && typeof dialog.showModal === 'function') dialog.showModal();
      }
    });

    doc.addEventListener('close', function (event) {
      const dialog = event.target;
      if (!(dialog instanceof HTMLDialogElement) || !dialog.pendingForm) return;
      const form = dialog.pendingForm;
      const submitter = dialog.pendingSubmitter;
      delete dialog.pendingForm;
      delete dialog.pendingSubmitter;
      if (dialog.returnValue !== 'confirm' || !form.isConnected) {
        if (submitter && submitter.isConnected) submitter.focus();
        return;
      }
      form.dataset.jsConfirmed = 'true';
      if (submitter && submitter.form === form) form.requestSubmit(submitter);
      else form.requestSubmit();
    }, true);

    doc.addEventListener('click', function (event) {
      const dialog = event.target;
      if (dialog instanceof HTMLDialogElement && dialog.open && event.target === dialog) dialog.close();
    });
  }

  function enhanceGeolocation() {
    doc.querySelectorAll('#location-btn, #moon-location-btn').forEach(function (button) {
      const form = button.closest('form');
      const input = form && form.querySelector('input[name="location"]');
      if (!input || !form) return;
      button.addEventListener('click', function () {
        if (!navigator.geolocation) {
          showToast(button.dataset.unavailableMessage || button.dataset.errorMessage || '', 'warning');
          return;
        }
        const original = button.textContent;
        button.disabled = true;
        button.setAttribute('aria-busy', 'true');
        if (button.dataset.loadingLabel) button.textContent = button.dataset.loadingLabel;
        navigator.geolocation.getCurrentPosition(function (position) {
          input.value = position.coords.latitude.toFixed(4) + ',' + position.coords.longitude.toFixed(4);
          button.textContent = button.dataset.successLabel || original;
          form.requestSubmit();
        }, function () {
          button.disabled = false;
          button.removeAttribute('aria-busy');
          button.textContent = original;
          showToast(button.dataset.errorMessage || '', 'error');
        }, { timeout: 15000, maximumAge: 60000 });
      });
    });
  }

  function enhanceAutocomplete() {
    doc.querySelectorAll('#location-input, #moon-location-input').forEach(function (input) {
      const form = input.closest('form');
      const results = doc.getElementById(input.getAttribute('aria-controls'));
      if (!form || !results || !form.dataset.apiPath) return;
      let timer;
      let request = 0;

      function close() {
        results.hidden = true;
        results.replaceChildren();
      }

      function select(result) {
        input.value = result.shortName || result.name || '';
        close();
        form.requestSubmit();
      }

      function render(items) {
        results.replaceChildren();
        if (!items.length) {
          const empty = doc.createElement('p');
          empty.className = 'autocomplete-empty text-muted';
          empty.textContent = form.dataset.noResults || '';
          results.appendChild(empty);
          results.hidden = false;
          return;
        }
        items.forEach(function (result) {
          if (!Number.isFinite(Number(result.latitude)) || !Number.isFinite(Number(result.longitude))) return;
          const option = doc.createElement('button');
          option.type = 'button';
          option.className = 'autocomplete-item';
          option.setAttribute('role', 'option');
          const name = doc.createElement('span');
          name.className = 'city-name';
          name.textContent = result.shortName || result.name || '';
          const details = doc.createElement('span');
          details.className = 'location-details';
          details.textContent = result.fullName || [result.admin1, result.countryCode].filter(Boolean).join(', ');
          option.append(name, details);
          option.addEventListener('click', function () { select(result); });
          results.appendChild(option);
        });
        results.hidden = results.childElementCount === 0;
      }

      input.addEventListener('input', function () {
        window.clearTimeout(timer);
        const query = input.value.trim();
        const current = ++request;
        if (query.length < 2) {
          close();
          return;
        }
        timer = window.setTimeout(function () {
          fetch(form.dataset.apiPath + '/search?q=' + encodeURIComponent(query), { credentials: 'same-origin' })
            .then(function (response) {
              if (!response.ok) throw new Error();
              return response.json();
            })
            .then(function (payload) {
              if (current !== request) return;
              render(Array.isArray(payload.results) ? payload.results : Array.isArray(payload) ? payload : []);
            })
            .catch(function () {
              if (current === request) close();
            });
        }, 300);
      });

      doc.addEventListener('click', function (event) {
        if (!event.target.closest('#' + input.id) && !event.target.closest('#' + results.id)) close();
      });
    });
  }

  function enhanceLocationEditor() {
    const root = doc.querySelector('[data-api-path][aria-labelledby="add-location-methods"]');
    if (!root) return;
    const apiPath = root.dataset.apiPath;
    const form = doc.getElementById('locationForm');
    const results = doc.getElementById('searchResults');
    const message = doc.getElementById('message');
    let searchTimer;
    let matches = [];

    function announce(text, type) {
      if (!message) return;
      message.replaceChildren();
      if (!text) return;
      const alert = doc.createElement('p');
      alert.className = 'alert alert-' + type;
      alert.setAttribute('role', type === 'error' ? 'alert' : 'status');
      alert.textContent = text;
      message.appendChild(alert);
    }

    function select(location) {
      if (!location || !Number.isFinite(Number(location.latitude)) || !Number.isFinite(Number(location.longitude))) return;
      const name = location.name || location.shortName || '';
      doc.getElementById('name').value = name;
      doc.getElementById('displayCity').value = [name, location.admin1, location.country].filter(Boolean).join(', ');
      doc.getElementById('displayCoords').value = Number(location.latitude).toFixed(6) + ', ' + Number(location.longitude).toFixed(6);
      doc.getElementById('latitude').value = String(location.latitude);
      doc.getElementById('longitude').value = String(location.longitude);
      doc.getElementById('timezone').value = location.timezone || '';
      form.hidden = false;
      if (results) results.hidden = true;
      announce('', 'info');
      doc.getElementById('name').focus();
    }

    function renderResults(items) {
      if (!results) return;
      results.replaceChildren();
      matches = Array.isArray(items) ? items.filter(function (item) {
        return item && typeof item.name === 'string' && Number.isFinite(Number(item.latitude)) && Number.isFinite(Number(item.longitude));
      }) : [];
      if (!matches.length) {
        const empty = doc.createElement('p');
        empty.className = 'result-item';
        empty.textContent = root.dataset.noResults || '';
        results.appendChild(empty);
      } else {
        matches.forEach(function (item, index) {
          const option = doc.createElement('button');
          option.type = 'button';
          option.className = 'result-item';
          option.dataset.jsAction = 'add-location-select-result';
          option.dataset.index = String(index);
          option.setAttribute('role', 'option');
          const city = doc.createElement('span');
          city.className = 'result-city';
          city.textContent = item.name;
          const detail = doc.createElement('span');
          detail.className = 'result-details';
          detail.textContent = [item.admin1, item.country].filter(Boolean).join(', ') + ' · ' + Number(item.latitude).toFixed(4) + ', ' + Number(item.longitude).toFixed(4);
          option.append(city, detail);
          results.appendChild(option);
        });
      }
      results.hidden = false;
    }

    function lookup(path) {
      fetch(apiPath + path, { credentials: 'same-origin' }).then(async function (response) {
        const payload = await response.json();
        if (!response.ok) throw new Error(payload.error || '');
        return payload.location || payload;
      }).then(select).catch(function () {
        announce(root.dataset.lookupError || root.dataset.noResults || '', 'error');
      });
    }

    const citySearch = doc.getElementById('citySearch');
    if (citySearch) citySearch.addEventListener('input', function () {
      window.clearTimeout(searchTimer);
      const query = citySearch.value.trim();
      if (query.length < 2) {
        if (results) results.hidden = true;
        return;
      }
      searchTimer = window.setTimeout(function () {
        fetch(apiPath + '/locations/search?q=' + encodeURIComponent(query), { credentials: 'same-origin' })
          .then(function (response) { if (!response.ok) throw new Error(); return response.json(); })
          .then(renderResults)
          .catch(function () { if (results) results.hidden = true; });
      }, 300);
    });

    doc.addEventListener('click', function (event) {
      const action = event.target.closest('[data-js-action]');
      if (!action || !root.contains(action)) return;
      if (action.dataset.jsAction === 'add-location-select-result') {
        select(matches[Number(action.dataset.index)]);
        return;
      }
      if (action.dataset.jsAction === 'add-location-use-current') {
        if (!navigator.geolocation) {
          announce(root.dataset.locationError || '', 'error');
          return;
        }
        action.disabled = true;
        navigator.geolocation.getCurrentPosition(function (position) {
          action.disabled = false;
          const lat = position.coords.latitude;
          const lon = position.coords.longitude;
          lookup('/locations/lookup/coords?lat=' + encodeURIComponent(lat) + '&lon=' + encodeURIComponent(lon));
        }, function () {
          action.disabled = false;
          announce(root.dataset.locationError || '', 'error');
        }, { timeout: 15000, maximumAge: 60000 });
        return;
      }
      if (action.dataset.jsAction === 'add-location-reset') {
        form.reset();
        form.hidden = true;
        announce('', 'info');
      }
    });
  }

  function connectLiveAlerts() {
    if (!doc.querySelector('[data-live-weather-alerts]')) return;
    const pageMeta = doc.querySelector('meta[name="wthr-notifications-page"]');
    const socketMeta = doc.querySelector('meta[name="wthr-notifications-websocket"]');
    if (!win.WebSocket || !pageMeta || !socketMeta || !pageMeta.content || !socketMeta.content) return;
    if (location.pathname !== pageMeta.content && location.pathname.indexOf(pageMeta.content + '/') !== 0) return;
    const socketURL = new URL(socketMeta.content, location.href);
    if (socketURL.origin !== location.origin) return;
    socketURL.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = new WebSocket(socketURL.href);
    socket.addEventListener('message', function () {
      location.reload();
    });
  }

  function scorePassword(value) {
    let score = 0;
    if (value.length >= 8) score += 1;
    if (value.length >= 12) score += 1;
    if (/[a-z]/.test(value) && /[A-Z]/.test(value)) score += 1;
    if (/\d/.test(value) && /[^A-Za-z0-9]/.test(value)) score += 1;
    return score;
  }

  function enhancePasswordStrength() {
    const password = doc.getElementById('password');
    const bar = doc.getElementById('strengthBar');
    const indicator = doc.getElementById('password-strength-indicator');
    if (!password || !bar || !indicator) return;
    const names = {
      weak: bar.dataset.weakLabel || '',
      medium: bar.dataset.mediumLabel || '',
      strong: bar.dataset.strongLabel || ''
    };
    password.addEventListener('input', function () {
      const score = password.value ? scorePassword(password.value) : 0;
      bar.setAttribute('aria-valuenow', String(score));
      bar.className = 'password-strength-bar' + (score ? ' password-strength-bar--' + (score < 2 ? 'weak' : score < 4 ? 'medium' : 'strong') : '');
      indicator.textContent = score ? (names[score < 2 ? 'weak' : score < 4 ? 'medium' : 'strong'] || '') : '';
    });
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


  function connectServiceWorker() {
    if (!('serviceWorker' in navigator)) return;
    const serviceWorkerMeta = doc.querySelector('meta[name="wthr-service-worker"]');
    const workerRequired = doc.querySelector('meta[name="service-worker"][content="required"]') !== null;
    const installed = win.matchMedia('(display-mode: standalone)').matches || navigator.standalone === true;
    if (!installed && !workerRequired) {
      Promise.all([
        navigator.serviceWorker.getRegistrations().then(function (registrations) {
          return Promise.all(registrations.map(function (registration) { return registration.unregister(); }));
        }),
        win.caches.keys().then(function (names) {
          return Promise.all(names.filter(function (name) { return name.startsWith('wthr-'); }).map(function (name) { return win.caches.delete(name); }));
        })
      ]).catch(function () {});
      return;
    }
    if (!serviceWorkerMeta || !serviceWorkerMeta.content) return;
    let acceptedUpdate = false;
    navigator.serviceWorker.addEventListener('controllerchange', function () {
      if (!acceptedUpdate) return;
      acceptedUpdate = false;
      win.location.reload();
    });
    function acceptUpdate(worker) {
      acceptedUpdate = true;
      if (!worker) {
        acceptedUpdate = false;
        win.location.reload();
        return;
      }
      worker.postMessage({ type: 'SKIP_WAITING' });
      win.setTimeout(function () {
        if (!acceptedUpdate) return;
        acceptedUpdate = false;
        win.location.reload();
      }, 5000);
    }
    function showUpdate(registration) {
      const dock = doc.getElementById('banner-dock');
      const installed = win.matchMedia('(display-mode: standalone)').matches || navigator.standalone === true;
      const dirty = doc.querySelector('form[data-dirty="true"]');
      if (installed || dirty) {
        if (!dock || dock.querySelector('[data-update-banner]')) return;
        const notice = doc.createElement('div');
        notice.className = 'site-banner site-banner-info';
        notice.dataset.updateBanner = '';
        const text = doc.createElement('span');
        text.className = 'site-banner-text';
        text.textContent = dock.dataset.updateAvailable || '';
        const button = doc.createElement('button');
        button.className = 'btn btn-primary';
        button.type = 'button';
        button.textContent = dock.dataset.updateNow || '';
        button.addEventListener('click', function () { acceptUpdate(registration.waiting); });
        const later = doc.createElement('button');
        later.className = 'btn btn-secondary';
        later.type = 'button';
        later.textContent = dock.dataset.updateLater || '';
        later.addEventListener('click', function () { notice.remove(); });
        notice.append(text, button, later);
        dock.append(notice);
        return;
      }
      acceptUpdate(registration.waiting);
    }
    window.addEventListener('load', function () {
      navigator.serviceWorker.register(serviceWorkerMeta.content, {
        scope: '/',
        updateViaCache: 'none'
      }).then(function () {
        return navigator.serviceWorker.ready;
      }).then(function (registration) {
        const worker = navigator.serviceWorker.controller || registration.active || registration.waiting;
        if (worker) {
          worker.postMessage({ type: 'OFFLINE_STRINGS', strings: offlineStrings() });
          const variantMeta = doc.querySelector('meta[name="offline-variant"]');
          if (navigator.onLine) {
            worker.postMessage({ type: 'OFFLINE_VARIANT', variant: variantMeta ? variantMeta.content : '' });
          }
        }
        const checkForUpdate = function () {
          registration.update().catch(function () {});
        };
        checkForUpdate();
        doc.addEventListener('visibilitychange', function () {
          if (doc.visibilityState === 'visible') checkForUpdate();
        });
        win.addEventListener('online', checkForUpdate);
        win.setInterval(checkForUpdate, 60 * 60 * 1000);

        registration.addEventListener('updatefound', function () {
          const installing = registration.installing;
          if (!installing) return;
          installing.addEventListener('statechange', function () {
            if (installing.state === 'installed' && navigator.serviceWorker.controller) showUpdate(registration);
          });
        });
        if (registration.waiting && navigator.serviceWorker.controller) acceptUpdate(registration.waiting);
      }).catch(function () {});
    });
    navigator.serviceWorker.addEventListener('message', function (event) {
      if (event.data && event.data.type === 'UPDATE_AVAILABLE') showToast(event.data.message || '', 'info');
    });
  }

  function announceOffline() {
    const update = function () {
      const region = doc.getElementById('toast-container');
      if (!region) return;
      region.dataset.offline = navigator.onLine ? 'false' : 'true';
      if (!navigator.onLine) showToast(region.dataset.offlineMessage || '', 'warning');
    };
    window.addEventListener('online', update);
    window.addEventListener('offline', update);
  }

  function init() {
    enhanceForms();
    enhanceGeolocation();
    enhanceAutocomplete();
    enhanceLocationEditor();
    connectLiveAlerts();
    enhancePasswordStrength();
    enhancePasskeyRegistration();
    enhancePasskeyLogin();
    enhanceAdminReauthentication();
    connectServiceWorker();
    announceOffline();
  }

  if (doc.readyState === 'loading') doc.addEventListener('DOMContentLoaded', init, { once: true });
  else init();
  win.wthrToast = showToast;
})();

function projectMapPoint(latitude, longitude, zoom) {
    const scale = 256 * Math.pow(2, zoom);
    const latitudeRadians = Math.max(-85.05112878, Math.min(85.05112878, latitude)) * Math.PI / 180;
    return {
      x: (longitude + 180) / 360 * scale,
      y: (1 - Math.asinh(Math.tan(latitudeRadians)) / Math.PI) / 2 * scale
    };
  }

function unprojectMapPoint(x, y, zoom) {
    const scale = 256 * Math.pow(2, zoom);
    const n = Math.PI - 2 * Math.PI * y / scale;
    return {
      latitude: Math.atan(Math.sinh(n)) * 180 / Math.PI,
      longitude: x / scale * 360 - 180
    };
  }

function createEarthquakeMap(element, options) {
    const svgNS = 'http://www.w3.org/2000/svg';
    let width = Math.max(element.clientWidth, 320);
    let height = Math.max(element.clientHeight, 240);
    const svg = document.createElementNS(svgNS, 'svg');
    svg.classList.add('earthquake-map-surface');
    svg.setAttribute('viewBox', `0 0 ${width} ${height}`);
    svg.setAttribute('role', 'group');
    svg.setAttribute('aria-label', element.dataset.mapLabel);
    svg.setAttribute('preserveAspectRatio', 'none');
    element.replaceChildren(svg);
    element.classList.add('earthquake-map-enhanced');

    const controls = document.createElement('div');
    controls.className = 'earthquake-map-controls';
    const zoomIn = document.createElement('button');
    zoomIn.type = 'button';
    zoomIn.className = 'btn btn-secondary earthquake-map-control';
    zoomIn.textContent = '+';
    zoomIn.setAttribute('aria-label', element.dataset.zoomInLabel);
    const zoomOut = document.createElement('button');
    zoomOut.type = 'button';
    zoomOut.className = 'btn btn-secondary earthquake-map-control';
    zoomOut.textContent = '−';
    zoomOut.setAttribute('aria-label', element.dataset.zoomOutLabel);
    controls.append(zoomIn, zoomOut);
    element.appendChild(controls);

    const attribution = document.createElement('a');
    attribution.className = 'earthquake-map-attribution';
    attribution.href = 'https://www.openstreetmap.org/copyright';
    attribution.target = '_blank';
    attribution.rel = 'noopener noreferrer';
    attribution.textContent = '© OpenStreetMap contributors';
    element.appendChild(attribution);

    const center = projectMapPoint(options.latitude, options.longitude, options.zoom);
    let zoom = options.zoom;
    let centerX = center.x;
    let centerY = center.y;
    function draw() {
      const left = centerX - width / 2;
      const top = centerY - height / 2;
      svg.replaceChildren();
      svg.setAttribute('viewBox', `${left} ${top} ${width} ${height}`);

      const firstTileX = Math.floor(left / 256);
      const lastTileX = Math.floor((left + width) / 256);
      const firstTileY = Math.max(0, Math.floor(top / 256));
      const lastTileY = Math.min(Math.pow(2, zoom) - 1, Math.floor((top + height) / 256));
      for (let tileY = firstTileY; tileY <= lastTileY; tileY++) {
        for (let tileX = firstTileX; tileX <= lastTileX; tileX++) {
          const wrappedX = ((tileX % Math.pow(2, zoom)) + Math.pow(2, zoom)) % Math.pow(2, zoom);
          const tile = document.createElementNS(svgNS, 'image');
          tile.setAttribute('x', String(tileX * 256));
          tile.setAttribute('y', String(tileY * 256));
          tile.setAttribute('width', '256');
          tile.setAttribute('height', '256');
          tile.setAttribute('href', `https://tile.openstreetmap.org/${zoom}/${wrappedX}/${tileY}.png`);
          tile.setAttribute('aria-hidden', 'true');
          tile.addEventListener('error', function() {
            if (!element.querySelector('.earthquake-map-error')) {
              const error = document.createElement('p');
              error.className = 'earthquake-map-error';
              error.setAttribute('role', 'status');
              error.textContent = element.dataset.errorText;
              element.appendChild(error);
            }
          }, { once: true });
          svg.appendChild(tile);
        }
      }

      options.markers.forEach(function(marker) {
        const point = projectMapPoint(marker.latitude, marker.longitude, zoom);
        const group = document.createElementNS(svgNS, 'g');
        group.classList.add('earthquake-map-marker');
        group.setAttribute('tabindex', '0');
        group.setAttribute('role', 'button');
        group.setAttribute('aria-label', marker.label);
        const circle = document.createElementNS(svgNS, 'circle');
        const severityClass = marker.magnitude < 2 ? 'earthquake-map-marker-minor'
          : marker.magnitude < 5 ? 'earthquake-map-marker-moderate'
          : marker.magnitude < 6 ? 'earthquake-map-marker-strong'
          : 'earthquake-map-marker-major';
        circle.classList.add(severityClass);
        circle.setAttribute('cx', String(point.x));
        circle.setAttribute('cy', String(point.y));
        circle.setAttribute('r', String(Math.max(6, marker.magnitude * 2.5)));
        circle.setAttribute('aria-hidden', 'true');
        const hitTarget = document.createElementNS(svgNS, 'circle');
        hitTarget.classList.add('earthquake-map-marker-hit');
        hitTarget.setAttribute('cx', String(point.x));
        hitTarget.setAttribute('cy', String(point.y));
        hitTarget.setAttribute('r', '22');
        hitTarget.setAttribute('aria-hidden', 'true');
        group.append(circle, hitTarget);
        group.addEventListener('click', function() { showEarthquakeMapDialog(marker, element, group); });
        group.addEventListener('keydown', function(event) {
          if (event.key === 'Enter' || event.key === ' ') {
            event.preventDefault();
            showEarthquakeMapDialog(marker, element, group);
          }
        });
        svg.appendChild(group);
      });
    }

    function setView(latitude, longitude, nextZoom) {
      zoom = Math.max(2, Math.min(18, nextZoom));
      const point = projectMapPoint(latitude, longitude, zoom);
      centerX = point.x;
      centerY = point.y;
      draw();
    }

    zoomIn.addEventListener('click', function() {
      const point = unprojectMapPoint(centerX, centerY, zoom);
      setView(point.latitude, point.longitude, zoom + 1);
    });
    zoomOut.addEventListener('click', function() {
      const point = unprojectMapPoint(centerX, centerY, zoom);
      setView(point.latitude, point.longitude, zoom - 1);
    });

    let drag = null;
    svg.addEventListener('pointerdown', function(event) {
      if (event.target.closest('.earthquake-map-marker')) return;
      drag = { x: event.clientX, y: event.clientY, centerX: centerX, centerY: centerY };
      svg.setPointerCapture(event.pointerId);
    });
    svg.addEventListener('pointermove', function(event) {
      if (!drag) return;
      const scaleX = width / svg.getBoundingClientRect().width;
      const scaleY = height / svg.getBoundingClientRect().height;
      centerX = drag.centerX - (event.clientX - drag.x) * scaleX;
      centerY = drag.centerY - (event.clientY - drag.y) * scaleY;
      svg.setAttribute('viewBox', `${centerX - width / 2} ${centerY - height / 2} ${width} ${height}`);
    });
    svg.addEventListener('pointerup', function() {
      if (!drag) return;
      drag = null;
      draw();
    });
    svg.addEventListener('pointercancel', function() {
      if (!drag) return;
      drag = null;
      draw();
    });
    svg.addEventListener('wheel', function(event) {
      event.preventDefault();
      const point = unprojectMapPoint(centerX, centerY, zoom);
      setView(point.latitude, point.longitude, zoom + (event.deltaY < 0 ? 1 : -1));
    }, { passive: false });

    if ('ResizeObserver' in window) {
      new ResizeObserver(function() {
        width = Math.max(element.clientWidth, 320);
        height = Math.max(element.clientHeight, 240);
        draw();
      }).observe(element);
    } else {
      window.addEventListener('resize', function() {
        width = Math.max(element.clientWidth, 320);
        height = Math.max(element.clientHeight, 240);
        draw();
      }, { passive: true });
    }

    draw();
    return { setView: setView };
  }

function showEarthquakeMapDialog(marker, mapElement, opener) {
    const dialog = document.createElement('dialog');
    dialog.className = 'map-popup-dialog';
    const popup = document.createElement('section');
    popup.className = 'map-popup stack';
    const title = document.createElement('h2');
    title.className = 'map-popup-title';
    title.id = 'map-popup-title';
    title.textContent = 'M ' + marker.magnitude.toFixed(1);
    dialog.setAttribute('aria-labelledby', title.id);
    const place = document.createElement('p');
    place.className = 'map-popup-place';
    place.textContent = marker.place;
    const time = document.createElement('p');
    time.className = 'map-popup-time';
    time.textContent = marker.time;
    const depth = document.createElement('p');
    depth.className = 'map-popup-meta';
    depth.textContent = mapElement.dataset.depthLabel + ': ' + marker.depth.toFixed(1) + 'km';
    popup.append(title, place, time, depth);
    if (marker.tsunami) {
      const warning = document.createElement('p');
      warning.className = 'map-popup-warning';
      warning.textContent = mapElement.dataset.tsunamiLabel;
      popup.appendChild(warning);
    }
    let detailURL = null;
    try {
      const parsedURL = new URL(marker.url, window.location.href);
      if (parsedURL.protocol === 'https:' && parsedURL.hostname === 'earthquake.usgs.gov') {
        detailURL = parsedURL.href;
      }
    } catch (_) {
      detailURL = null;
    }
    if (detailURL) {
      const link = document.createElement('a');
      link.href = detailURL;
      link.target = '_blank';
      link.rel = 'noopener noreferrer';
      link.className = 'map-popup-link';
      link.textContent = mapElement.dataset.detailLabel;
      popup.appendChild(link);
    }
    const close = document.createElement('button');
    close.type = 'button';
    close.className = 'btn btn-secondary';
    close.textContent = mapElement.dataset.closeLabel;
    close.addEventListener('click', function() { dialog.close(); });
    popup.appendChild(close);
    dialog.appendChild(popup);
    dialog.addEventListener('click', function(event) {
      if (event.target === dialog) dialog.close();
    });
    dialog.addEventListener('close', function() {
      dialog.remove();
      if (opener && opener.isConnected) opener.focus();
    });
    document.body.appendChild(dialog);
    dialog.showModal();
  }


function initializeEarthquakeMap() {
  const element = document.getElementById('map');
  if (!element) return;
  let mapOptions;
  if (element.dataset.latitude !== undefined) {
    const latitude = Number(element.dataset.latitude);
    const longitude = Number(element.dataset.longitude);
    const magnitude = Number(element.dataset.magnitude);
    mapOptions = {
      latitude: latitude,
      longitude: longitude,
      zoom: 8,
      markers: [{
        latitude: latitude,
        longitude: longitude,
        magnitude: magnitude,
        place: element.dataset.place || '',
        time: element.dataset.time || '',
        depth: Number(element.dataset.depth) || 0,
        tsunami: element.dataset.tsunami === '1',
        label: 'M ' + magnitude.toFixed(1) + ', ' + (element.dataset.place || '')
      }]
    };
  } else {
    const data = (function () {
      const payload = element.dataset.earthquakeMap;
      if (!payload) return null;
      try { return JSON.parse(payload); } catch (_error) { return null; }
    })();
    if (!data || !Array.isArray(data.earthquakes)) return;
    mapOptions = {
      latitude: Number(data.centerLat),
      longitude: Number(data.centerLon),
      zoom: data.hasLocation ? 6 : 2,
      markers: data.earthquakes.map(function (earthquake) {
        const magnitude = Number(earthquake.mag);
        return {
          latitude: Number(earthquake.lat),
          longitude: Number(earthquake.lng),
          magnitude: magnitude,
          place: earthquake.place || '',
          time: earthquake.time || '',
          depth: Number(earthquake.depth) || 0,
          tsunami: Boolean(earthquake.tsunami),
          url: earthquake.url || '',
          label: 'M ' + magnitude.toFixed(1) + ', ' + (earthquake.place || '')
        };
      })
    };
  }
  const map = createEarthquakeMap(element, mapOptions);
  document.addEventListener('click', function (event) {
    const focus = event.target.closest('[data-js-action="earthquake-focus-map"]');
    if (!focus || !map) return;
    map.setView(Number(focus.dataset.lat), Number(focus.dataset.lng), 8);
  });
}

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', initializeEarthquakeMap, { once: true });
} else {
  initializeEarthquakeMap();
}
