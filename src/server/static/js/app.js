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
    connectServiceWorker();
    announceOffline();
  }

  if (doc.readyState === 'loading') doc.addEventListener('DOMContentLoaded', init, { once: true });
  else init();
  win.wthrToast = showToast;
})();
