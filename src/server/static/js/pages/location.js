'use strict';

(function () {
  const doc = document;
  const win = window;
  function localizedCoordinate(value, locale, digits) {
    return new Intl.NumberFormat(locale || 'en', { minimumFractionDigits: digits, maximumFractionDigits: digits }).format(value);
  }
  function enhanceGeolocation() {
    doc.querySelectorAll('#location-btn, #moon-location-btn').forEach(function (button) {
      const form = button.closest('form');
      const input = form && form.querySelector('input[name="location"]');
      if (!input || !form) return;
      button.addEventListener('click', function () {
        if (!navigator.geolocation) {
          if (typeof win.wthrToast === 'function') win.wthrToast(button.dataset.unavailableMessage || button.dataset.errorMessage || '', 'warning');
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
          if (typeof win.wthrToast === 'function') win.wthrToast(button.dataset.errorMessage || '', 'error');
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
      doc.getElementById('displayCoords').value = localizedCoordinate(location.latitude, root.dataset.locale, 6) + ' · ' + localizedCoordinate(location.longitude, root.dataset.locale, 6);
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
          detail.textContent = [item.admin1, item.country].filter(Boolean).join(', ') + ' · ' + localizedCoordinate(item.latitude, root.dataset.locale, 4) + ', ' + localizedCoordinate(item.longitude, root.dataset.locale, 4);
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

  enhanceGeolocation();
  enhanceAutocomplete();
  enhanceLocationEditor();
})();
