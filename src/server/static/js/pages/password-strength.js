'use strict';

(function () {
  const doc = document;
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

  enhancePasswordStrength();
})();
