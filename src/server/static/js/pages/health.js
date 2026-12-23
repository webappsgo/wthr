'use strict';

(function () {
  const doc = document;
  const win = window;
  function startHealthRefresh() {
    const refresh = doc.querySelector('[data-health-refresh]');
    if (!refresh) return;
    const indicator = doc.createElement('p');
    indicator.className = 'auto-refresh';
    indicator.append(doc.createTextNode(refresh.dataset.countdownLabel + ' '));
    const countdown = doc.createElement('span');
    countdown.id = 'countdown';
    indicator.append(countdown, doc.createTextNode(' '));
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
    const numberFormat = new Intl.NumberFormat(refresh.dataset.locale || 'en');
    function render() {
      const unit = remaining === 1 ? refresh.dataset.unitOne : refresh.dataset.unitOther;
      countdown.textContent = (unit || '{count} seconds').replace('{count}', numberFormat.format(remaining));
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
})();
