/**
 * Weather Service - Application JavaScript
 * Provides utilities for modals, alerts, toasts, and interactive components
 */

(function() {
  'use strict';

  // ============================================
  // API PATHS
  // ============================================

  // Rendered by partial/head.tmpl as a JSON data island; CSP forbids inline executable script.
  (function readApiPaths() {
    const el = document.getElementById('api-paths-data');
    if (!el) return;
    try {
      window.API_PATHS = JSON.parse(el.textContent);
    } catch (err) {
      console.error('Failed to parse api-paths-data:', err);
    }
  })();

  // ============================================
  // UTILITY FUNCTIONS
  // ============================================

  const Utils = {
    /**
     * Create and dispatch a custom event
     */
    dispatchEvent: function(eventName, detail = {}) {
      const event = new CustomEvent(eventName, { detail, bubbles: true });
      document.dispatchEvent(event);
    },

    /**
     * Escape a string for safe interpolation into an HTML fragment
     */
    escapeHtml: function(text) {
      const div = document.createElement('div');
      div.textContent = text == null ? '' : String(text);
      return div.innerHTML;
    },

    /**
     * Debounce function calls
     */
    debounce: function(func, wait) {
      let timeout;
      return function executedFunction(...args) {
        const later = () => {
          clearTimeout(timeout);
          func(...args);
        };
        clearTimeout(timeout);
        timeout = setTimeout(later, wait);
      };
    },

    /**
     * Generate unique ID
     */
    generateId: function() {
      return 'id_' + Math.random().toString(36).substr(2, 9);
    },

    /**
     * Escape a value for safe use inside an HTML attribute value, e.g.
     * `data-filename="' + Utils.escapeAttr(name) + '"`. Text-node escaping
     * (textContent -> innerHTML) does not encode quote characters, so it is
     * NOT safe for attribute context on its own - use this instead whenever
     * an untrusted string is concatenated into an attribute value.
     */
    escapeAttr: function(value) {
      const str = value === null || value === undefined ? '' : String(value);
      return str
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
    },

    setErrorMessage: function(container, className, message) {
      if (!container) return;
      const paragraph = document.createElement('p');
      paragraph.className = className;
      paragraph.textContent = message;
      container.replaceChildren(paragraph);
    }
  };

  // ============================================
  // MODAL SYSTEM
  // ============================================

  const Modal = {
    /**
     * Open a modal
     */
    open: function(modalId, opener = document.activeElement) {
      const dialog = document.getElementById(modalId);
      if (!(dialog instanceof HTMLDialogElement)) return;
      if (!dialog.dataset.modalEventsBound) {
        dialog.addEventListener('close', function() {
          if (dialog.dataset.created === 'true') dialog.remove();
          if (dialog.returnFocus instanceof HTMLElement && dialog.returnFocus.isConnected) dialog.returnFocus.focus();
          Utils.dispatchEvent('modal:closed', { modalId });
        });
        dialog.addEventListener('click', function(event) {
          if (event.target === dialog && dialog.dataset.closeable !== 'false') Modal.close(modalId);
        });
        dialog.addEventListener('cancel', function(event) {
          event.preventDefault();
          if (dialog.dataset.closeable !== 'false') Modal.close(modalId);
        });
        dialog.addEventListener('keydown', function(event) {
          if (event.key !== 'Tab') return;
          const focusable = Array.from(dialog.querySelectorAll('button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'))
            .filter(element => element.tabIndex >= 0 && element.getClientRects().length > 0);
          if (focusable.length === 0) {
            event.preventDefault();
            dialog.focus();
            return;
          }
          const first = focusable[0];
          const last = focusable[focusable.length - 1];
          if (event.shiftKey && (document.activeElement === first || !dialog.contains(document.activeElement))) {
            event.preventDefault();
            last.focus();
          } else if (!event.shiftKey && (document.activeElement === last || !dialog.contains(document.activeElement))) {
            event.preventDefault();
            first.focus();
          }
        });
        dialog.dataset.modalEventsBound = 'true';
      }
      if (!dialog.open) {
        dialog.returnFocus = opener instanceof HTMLElement ? opener : document.activeElement;
        dialog.showModal();
      }
      const focusable = dialog.querySelector('button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])');
      if (focusable) focusable.focus();
      Utils.dispatchEvent('modal:opened', { modalId });
    },

    /**
     * Close a native dialog and restore focus to its opener.
     */
    close: function(modalId) {
      const dialog = document.getElementById(modalId);
      if (!(dialog instanceof HTMLDialogElement)) return;
      const intervalId = dialog.getAttribute('data-auto-close-interval');
      if (intervalId) clearInterval(parseInt(intervalId, 10));
      if (dialog.open) dialog.close();
    },

    /**
     * Create and show a modal programmatically
     */
    create: function(options) {
      const {
        title = 'Modal',
        body = '',
        footer = '',
        onClose = null,
        size = 'md',
        autoClose = 0,  // Auto-close after N seconds (0 = no auto-close)
        closeable = true
      } = options;
      const safeSize = ['sm', 'md', 'lg', 'xl'].includes(size) ? size : 'md';

      const modalId = Utils.generateId();
      const autoCloseHtml = autoClose > 0
        ? `<div class="modal-auto-close">Auto-closing in <span id="${modalId}-countdown">${autoClose}</span>s</div>`
        : '';

      const modalHTML = `
        <dialog id="${modalId}" class="modal-overlay" data-created="true" data-closeable="${closeable}" aria-labelledby="${modalId}-title">
          <div class="modal modal-${safeSize}">
            <div class="modal-header">
              <h2 id="${modalId}-title" class="modal-title">${Utils.escapeHtml(title)}</h2>
              ${closeable ? `<button class="modal-close" data-action="modal-close" aria-label="Close">&times;</button>` : ''}
            </div>
            <div class="modal-body">
              ${body}
              ${autoCloseHtml}
            </div>
            ${footer ? `<div class="modal-footer">${footer}</div>` : ''}
          </div>
        </dialog>
      `;

      document.body.insertAdjacentHTML('beforeend', modalHTML);

      const dialog = document.getElementById(modalId);
      if (onClose) dialog.addEventListener('close', onClose, { once: true });

      // Auto-close countdown
      if (autoClose > 0) {
        let remaining = autoClose;
        const countdownEl = document.getElementById(`${modalId}-countdown`);

        const interval = setInterval(() => {
          remaining--;
          if (countdownEl) {
            countdownEl.textContent = remaining;
          }

          if (remaining <= 0) {
            clearInterval(interval);
            Modal.close(modalId);
            if (onClose) onClose();
          }
        }, 1000);

        // Store interval ID to clear if manually closed
        dialog.setAttribute('data-auto-close-interval', interval);
      }

      Modal.open(modalId);
      return modalId;
    }
  };

  // ============================================
  // TOAST NOTIFICATIONS
  // ============================================

  const Toast = {
    container: null,

    /**
     * Initialize toast container
     */
    init: function() {
      if (!this.container) {
        this.container = document.getElementById('toast-container');
      }
    },

    /**
     * Show a toast notification
     */
    show: function(message, options = {}) {
      this.init();

      if (typeof options === 'string') options = { type: options };

      const {
        type = 'info',  // 'success', 'error', 'warning', 'info'
        title = '',
        dismissible = true
      } = options;
      const safeType = ['success', 'error', 'warning', 'info'].includes(type) ? type : 'info';
      if (!this.container) return;
      const configuredDuration = safeType === 'warning'
        ? Number(this.container.dataset.toastWarningDuration)
        : Number(this.container.dataset.toastDuration);
      const durationSeconds = safeType === 'error'
        ? 0
        : Number.isFinite(configuredDuration) && configuredDuration >= 0 && configuredDuration <= 60
          ? configuredDuration
          : safeType === 'warning' ? 5 : 3;
      const duration = durationSeconds * 1000;

      const icons = {
        success: '✓',
        error: '✗',
        warning: '⚠',
        info: 'ℹ'
      };

      const toastId = Utils.generateId();
      const toastHTML = `
        <div id="${toastId}" class="toast toast-${safeType}">
          <div class="toast-icon">${icons[safeType]}</div>
          <div class="toast-content">
            ${title ? `<div class="toast-title">${Utils.escapeHtml(title)}</div>` : ''}
            <div class="toast-message">${Utils.escapeHtml(message)}</div>
          </div>
          ${dismissible ? '<button class="toast-close" data-action="toast-dismiss" aria-label="Dismiss">&times;</button>' : ''}
          ${duration > 0 ? '<div class="toast-progress" aria-hidden="true"></div>' : ''}
        </div>
      `;

      this.container.insertAdjacentHTML('beforeend', toastHTML);

      if (duration > 0) {
        setTimeout(() => this.dismiss(toastId), duration);
      }

      Utils.dispatchEvent('toast:shown', { toastId, type: safeType, message });
      return toastId;
    },

    /**
     * Dismiss a toast
     */
    dismiss: function(toastId) {
      const toast = document.getElementById(toastId);
      if (toast) {
        toast.classList.add('is-dismissing');
        setTimeout(() => toast.remove(), 300);
        Utils.dispatchEvent('toast:dismissed', { toastId });
      }
    },

    /**
     * Convenience methods
     */
    success: function(message, options = {}) {
      return this.show(message, { ...options, type: 'success' });
    },

    error: function(message, options = {}) {
      return this.show(message, { ...options, type: 'error' });
    },

    warning: function(message, options = {}) {
      return this.show(message, { ...options, type: 'warning' });
    },

    info: function(message, options = {}) {
      return this.show(message, { ...options, type: 'info' });
    }
  };

  // ============================================
  // ALERT SYSTEM
  // ============================================

  const Alert = {
    /**
     * Create an alert element
     */
    create: function(message, options = {}) {
      const {
        type = 'info',  // 'success', 'error', 'warning', 'info'
        title = '',
        dismissible = true,
        container = null
      } = options;
      const safeType = ['success', 'error', 'warning', 'info'].includes(type) ? type : 'info';

      const icons = {
        success: '✓',
        error: '✗',
        warning: '⚠',
        info: 'ℹ'
      };

      const alertId = Utils.generateId();
      const alertHTML = `
        <div id="${alertId}" class="alert alert-${safeType} ${dismissible ? 'alert-dismissible' : ''}">
          <div class="alert-icon">${icons[safeType]}</div>
          <div class="alert-content">
            ${title ? `<div class="alert-title">${Utils.escapeHtml(title)}</div>` : ''}
            <div class="alert-message">${Utils.escapeHtml(message)}</div>
          </div>
          ${dismissible ? '<button class="alert-close" data-action="alert-dismiss" aria-label="Dismiss">&times;</button>' : ''}
        </div>
      `;

      if (container) {
        const containerEl = typeof container === 'string'
          ? document.getElementById(container) || document.querySelector(container)
          : container;

        if (containerEl) {
          containerEl.insertAdjacentHTML('beforeend', alertHTML);
        }
      }

      return alertId;
    },

    /**
     * Dismiss an alert
     */
    dismiss: function(alertId) {
      const alert = document.getElementById(alertId);
      if (alert) {
        alert.style.opacity = '0';
        setTimeout(() => alert.remove(), 300);
      }
    }
  };

  // ============================================
  // DROPDOWN SYSTEM
  // ============================================

  const Dropdown = {
    activeDropdown: null,

    /**
     * Toggle dropdown visibility
     */
    toggle: function(dropdownId, triggerId = null) {
      const dropdown = document.getElementById(dropdownId);
      if (!dropdown) return;

      const isActive = !dropdown.hidden;

      // Close any other open dropdowns
      this.closeAll();

      if (!isActive) {
        // Open dropdown
        dropdown.hidden = false;
        const trigger = triggerId ? document.getElementById(triggerId) : document.querySelector('[data-dropdown-id="' + dropdownId + '"]');
        if (trigger) trigger.setAttribute('aria-expanded', 'true');
        this.activeDropdown = dropdownId;

        // Fetch notifications when notification dropdown opens
        if (dropdownId === 'notification-dropdown' && typeof Notifications !== 'undefined') {
          Notifications.fetchList();
        }

        // CSS handles positioning via position:absolute + right:0 on the dropdown.
        // Do not override with viewport-relative inline styles — the dropdown is
        // position:absolute inside a position:relative parent, so right:0 already
        // aligns it correctly. Overriding broke mobile (pushed off-screen left).

        Utils.dispatchEvent('dropdown:opened', { dropdownId });
      }
    },

    /**
     * Close a specific dropdown
     */
    close: function(dropdownId) {
      const dropdown = document.getElementById(dropdownId);
      if (dropdown) {
        dropdown.hidden = true;
        const trigger = document.querySelector('[data-dropdown-id="' + dropdownId + '"]');
        if (trigger) trigger.setAttribute('aria-expanded', 'false');
        if (this.activeDropdown === dropdownId) {
          this.activeDropdown = null;
        }
        Utils.dispatchEvent('dropdown:closed', { dropdownId });
      }
    },

    /**
     * Close all dropdowns
     */
    closeAll: function() {
      document.querySelectorAll('.profile-dropdown, .notification-dropdown').forEach(dropdown => {
        dropdown.hidden = true;
        const trigger = document.querySelector('[data-dropdown-id="' + dropdown.id + '"]');
        if (trigger) trigger.setAttribute('aria-expanded', 'false');
      });
      this.activeDropdown = null;
    }
  };

  // ============================================
  // MOBILE MENU
  // ============================================

  const MobileMenu = {
    /**
     * Toggle mobile menu
     */
    toggle: function() {
      const toggle = document.getElementById('nav-toggle');
      if (toggle) {
        toggle.checked = !toggle.checked;
        Utils.dispatchEvent('mobile-menu:toggled', {
          isActive: toggle.checked
        });
      }
    },

    /**
     * Close mobile menu
     */
    close: function() {
      const toggle = document.getElementById('nav-toggle');
      if (toggle) toggle.checked = false;
    }
  };

  // Locale: strings from /locales/{lang}.json (AI.md PART 31), English fallback when a key or the file is missing
  const Locale = {
    messages: null,
    pending: null,

    lang: function() {
      return (document.documentElement.lang || 'en').split('-')[0];
    },

    load: function() {
      if (Locale.messages) {
        return Promise.resolve(Locale.messages);
      }
      if (!Locale.pending) {
        Locale.pending = fetch('/locales/' + encodeURIComponent(Locale.lang()) + '.json')
          .then(function(response) { return response.ok ? response.json() : {}; })
          .catch(function() { return {}; })
          .then(function(messages) { Locale.messages = messages || {}; return Locale.messages; });
      }
      return Locale.pending;
    },

    t: function(key, fallback) {
      const value = Locale.messages && Locale.messages[key];
      return typeof value === 'string' && value !== '' ? value : fallback;
    },

    ago: function(seconds) {
      try {
        const formatter = new Intl.RelativeTimeFormat(Locale.lang(), { numeric: 'auto' });
        if (seconds < 60) return formatter.format(0, 'second');
        if (seconds < 3600) return formatter.format(-Math.floor(seconds / 60), 'minute');
        if (seconds < 86400) return formatter.format(-Math.floor(seconds / 3600), 'hour');
        return formatter.format(-Math.floor(seconds / 86400), 'day');
      } catch (e) {
        return '';
      }
    }
  };

  // ============================================
  // NOTIFICATION SYSTEM
  // ============================================

  const Notifications = {
    unreadCount: 0,
    notifications: [],

    /**
     * Get API base path
     */
    getBasePath: function() {
      return (window.API_PATHS && window.API_PATHS.notifications)
        ? window.API_PATHS.notifications
        : '/api/v1/users/notifications';
    },

    /**
     * Update notification badge count
     */
    updateBadge: function(count) {
      this.unreadCount = count;
      const badge = document.getElementById('notification-badge');

      if (badge) {
        if (count > 0) {
          badge.textContent = count > 9 ? '9+' : count;
        } else {
          badge.textContent = '';
        }
      }

      Utils.dispatchEvent('notifications:updated', { count });
    },

    /**
     * Fetch and update notification count
     */
    fetch: async function() {
      try {
        const response = await fetch(this.getBasePath() + '/unread', {
          credentials: 'same-origin'
        });

        // Stop polling if unauthorized (user logged out)
        if (response.status === 401) {
          this.stopPolling();
          return;
        }

        if (response.ok) {
          const data = await response.json();
          this.updateBadge(data.unread_count || 0);
        }
      } catch (error) {
        console.error('Failed to fetch notifications:', error);
      }
    },

    /**
     * Fetch notifications list for dropdown
     */
    fetchList: async function() {
      try {
        await Locale.load();
        const response = await fetch(this.getBasePath() + '?limit=5', {
          credentials: 'same-origin'
        });

        if (response.ok) {
          const data = await response.json();
          this.notifications = data.notifications || [];
          this.renderList();
        }
      } catch (error) {
        console.error('Failed to fetch notifications list:', error);
      }
    },

    /**
     * Render notifications in dropdown
     */
    renderList: function() {
      const list = document.getElementById('notification-list');
      if (!list) return;

      if (this.notifications.length === 0) {
        list.innerHTML = '<div class="notification-empty">' + Utils.escapeHtml(Locale.t('nav.no_notifications', 'No notifications')) + '</div>';
        return;
      }

      list.innerHTML = this.notifications.map(function(n) {
        var icon = n.type === 'error' ? '❌' : n.type === 'warning' ? '⚠️' : n.type === 'success' ? '✅' : 'ℹ️';
        var unreadClass = n.read ? '' : ' notification-item--unread';
        var timeAgo = Notifications.formatTimeAgo(n.created_at);
        var link = typeof n.link === 'string' && (/^https?:\/\//i.test(n.link) || (n.link.charAt(0) === '/' && n.link.charAt(1) !== '/' && n.link.charAt(1) !== '\\'))
          ? n.link
          : '/users/notifications';
        return '<a href="' + Utils.escapeAttr(link) + '" class="notification-item' + unreadClass + '" data-id="' + Utils.escapeAttr(n.id) + '">' +
          '<span class="notification-dot"></span>' +
          '<span class="notification-icon">' + icon + '</span>' +
          '<div class="notification-content">' +
            '<span class="notification-title">' + Utils.escapeHtml(n.title || Locale.t('notifications.default_title', 'Notification')) + '</span>' +
            '<span class="notification-message">' + Utils.escapeHtml(n.message || '') + '</span>' +
            '<span class="notification-time">' + Utils.escapeHtml(timeAgo) + '</span>' +
          '</div>' +
        '</a>';
      }).join('');
    },

    /**
     * Format timestamp to relative time
     */
    formatTimeAgo: function(timestamp) {
      if (!timestamp) return '';
      var date = new Date(timestamp);
      var now = new Date();
      var diff = Math.floor((now - date) / 1000);

      return Locale.ago(diff);
    },

    /**
     * Mark all notifications as read
     */
    markAllRead: async function() {
      try {
        const response = await fetch(this.getBasePath() + '/read-all', {
          method: 'POST',
          credentials: 'same-origin',
          headers: {
            'Content-Type': 'application/json'
          }
        });

        if (response.ok) {
          this.updateBadge(0);
          this.notifications.forEach(function(n) { n.read = true; });
          this.renderList();
          Toast.show(Locale.t('notifications.all_marked_read', 'All notifications marked as read'), 'success');
        }
      } catch (error) {
        console.error('Failed to mark notifications as read:', error);
      }
    },

    /**
     * Start polling for notifications
     */
    startPolling: function(interval = 30000) {
      this.fetch(); // Initial fetch
      this.pollInterval = setInterval(() => this.fetch(), interval);
    },

    /**
     * Stop polling
     */
    stopPolling: function() {
      if (this.pollInterval) {
        clearInterval(this.pollInterval);
        this.pollInterval = null;
      }
    }
  };

  // ============================================
  // FORM UTILITIES
  // ============================================

  const Forms = {
    /**
     * Serialize form data to JSON
     */
    serializeToJSON: function(formElement) {
      const formData = new FormData(formElement);
      const json = {};

      for (const [key, value] of formData.entries()) {
        if (json[key]) {
          if (!Array.isArray(json[key])) {
            json[key] = [json[key]];
          }
          json[key].push(value);
        } else {
          json[key] = value;
        }
      }

      return json;
    },

    /**
     * Validate form
     */
    validate: function(formElement) {
      if (!formElement.checkValidity()) {
        formElement.reportValidity();
        return false;
      }
      return true;
    },

    /**
     * Show form errors
     */
    showErrors: function(formElement, errors) {
      // Clear existing errors
      formElement.querySelectorAll('.form-error').forEach(el => el.remove());

      // Add new errors
      Object.entries(errors).forEach(([field, message]) => {
        const input = formElement.querySelector(`[name="${field}"]`);
        if (input) {
          const error = document.createElement('div');
          error.className = 'form-error';
          error.textContent = message;
          input.parentNode.appendChild(error);
        }
      });
    }
  };

  // ============================================
  // LOADING STATES
  // ============================================

  const Loading = {
    /**
     * Show loading spinner
     */
    show: function(element, size = 'md') {
      const spinner = document.createElement('div');
      spinner.className = `spinner spinner-${size}`;
      spinner.setAttribute('data-loading', 'true');

      if (typeof element === 'string') {
        element = document.querySelector(element);
      }

      if (element) {
        element.appendChild(spinner);
      }
    },

    /**
     * Hide loading spinner
     */
    hide: function(element) {
      if (typeof element === 'string') {
        element = document.querySelector(element);
      }

      if (element) {
        const spinner = element.querySelector('[data-loading="true"]');
        if (spinner) {
          spinner.remove();
        }
      }
    },

    /**
     * Set button loading state
     */
    setButtonLoading: function(button, isLoading) {
      if (typeof button === 'string') {
        button = document.querySelector(button);
      }

      if (!button) return;

      if (button.type === 'submit' && button.form && window.setFormBusy) {
        window.setFormBusy(button.form, isLoading);
        return;
      }

      if (isLoading) {
        button.disabled = true;
        button.setAttribute('data-original-text', button.textContent);
        button.innerHTML = '<span class="loading-dots"><span class="loading-dot"></span><span class="loading-dot"></span><span class="loading-dot"></span></span>';
      } else {
        button.disabled = false;
        const originalText = button.getAttribute('data-original-text');
        if (originalText) {
          button.textContent = originalText;
          button.removeAttribute('data-original-text');
        }
      }
    }
  };

  // ============================================
  // GLOBAL EVENT HANDLERS
  // ============================================

  function initNavigation() {
    const checkbox = document.querySelector('.nav-checkbox');
    const links = document.querySelector('.nav-links');
    const panel = document.querySelector('.nav-panel');
    if (!checkbox || !links || !panel) return;

    const menuItems = () => Array.from(panel.querySelectorAll('a[href], button:not([disabled]), [tabindex]:not([tabindex="-1"])'));
    const updateOverflow = () => {
      const desktop = window.matchMedia('(min-width: 768px)').matches;
      const linkItems = Array.from(links.querySelectorAll('a'));
      const brand = document.querySelector('.site-brand');
      const actions = document.querySelector('.site-header-actions');
      const brandBounds = brand && brand.getBoundingClientRect();
      const actionBounds = actions && actions.getBoundingClientRect();
      const overlaps = brand && actions && linkItems.some((item) => {
        const bounds = item.getBoundingClientRect();
        const overlapsBrand = bounds.right > brandBounds.left && bounds.left < brandBounds.right;
        const overlapsActions = bounds.right > actionBounds.left && bounds.left < actionBounds.right;
        return overlapsBrand || overlapsActions;
      });
      const overflows = links.scrollWidth > links.clientWidth + 1 || overlaps;
      document.documentElement.classList.toggle('nav-collapsed', desktop && Boolean(overflows));
      if (!desktop && checkbox.checked) checkbox.checked = false;
    };

    const focusFirstItem = () => {
      const first = menuItems()[0];
      if (first) first.focus();
    };

    checkbox.addEventListener('change', () => {
      if (checkbox.checked) focusFirstItem();
      else checkbox.focus();
    });

    document.addEventListener('keydown', (event) => {
      if (!checkbox.checked) return;
      if (event.key === 'Escape') {
        checkbox.checked = false;
        checkbox.dispatchEvent(new Event('change', { bubbles: true }));
        return;
      }
      if (event.key !== 'Tab') return;
      const items = menuItems();
      if (!items.length) {
        event.preventDefault();
        return;
      }
      const first = items[0];
      const last = items[items.length - 1];
      if (event.shiftKey && (document.activeElement === first || !panel.contains(document.activeElement))) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && (document.activeElement === last || !panel.contains(document.activeElement))) {
        event.preventDefault();
        first.focus();
      }
    });

    document.addEventListener('focusin', (event) => {
      if (checkbox.checked && !panel.contains(event.target)) focusFirstItem();
    });

    updateOverflow();
    window.addEventListener('resize', updateOverflow, { passive: true });
    window.addEventListener('load', updateOverflow, { once: true });
  }

  function initializeEarthquakeMaps() {
    EarthquakeDetailPage.init();
    EarthquakePage.init();
  }

  document.addEventListener('DOMContentLoaded', function() {
    initNavigation();
    // The browser exposes an indeterminate checkbox state only as a DOM property.
    document.querySelectorAll('input[type="checkbox"][data-indeterminate]').forEach(function(box) {
      box.indeterminate = true;
    });
    document.addEventListener('click', function(event) {
      const trigger = event.target.closest('[data-open-component-modal]');
      if (!trigger) return;
      const dialog = trigger.parentElement.querySelector('dialog.modal-overlay');
      if (!dialog || typeof dialog.showModal !== 'function') return;
      Modal.open(dialog.id, trigger);
    });
    // A checkbox that shows/hides another element, optionally toggling `required`
    // on the fields inside it. data-toggle-invert means "checked hides the target".
    function applyCheckboxToggle(box) {
      const target = document.querySelector(box.dataset.toggleTarget);
      if (!target) return;
      const invert = box.dataset.toggleInvert === 'true';
      const visible = invert ? !box.checked : box.checked;
      target.hidden = !visible;
      if (box.dataset.toggleRequired === 'true') {
        target.querySelectorAll('input, select, textarea').forEach(function(field) {
          if (visible) {
            field.setAttribute('required', 'required');
          } else {
            field.removeAttribute('required');
          }
        });
      }
    }
    document.querySelectorAll('input[type="checkbox"][data-toggle-target]').forEach(applyCheckboxToggle);

    // A checkbox that gates another control (e.g. "I saved my token" -> enable Continue)
    function applyCheckboxGate(box) {
      const target = document.querySelector(box.dataset.enables);
      if (target) target.disabled = !box.checked;
    }
    document.querySelectorAll('input[type="checkbox"][data-enables]').forEach(applyCheckboxGate);

    document.addEventListener('change', function(e) {
      const box = e.target.closest('input[type="checkbox"]');
      if (!box) return;
      if (box.dataset.toggleTarget) applyCheckboxToggle(box);
      if (box.dataset.enables) applyCheckboxGate(box);
    });

    // Confirmation fields validate against their partner natively so the browser
    // blocks submission and :user-invalid styling applies - no alert() needed.
    document.addEventListener('input', function(e) {
      const field = e.target.closest('input[data-match-with]');
      if (!field) return;
      const partner = document.querySelector(field.dataset.matchWith);
      if (!partner) return;
      field.setCustomValidity(field.value === partner.value ? '' : (field.dataset.mismatchMessage || 'Values do not match'));
    });

    // PART 16: submit forms once and show progress without disabling the submitter.
    const submitButtonStates = new WeakMap();
    function setFormBusy(form, busy, loadingText) {
      Array.from(form.elements).filter(function(element) {
        return element.type === 'submit';
      }).forEach(function(button) {
        if (busy) {
          if (!submitButtonStates.has(button)) {
            submitButtonStates.set(button, {
              children: button instanceof HTMLButtonElement
                ? Array.from(button.childNodes).map(function(node) { return node.cloneNode(true); })
                : null,
              value: button.value,
              minWidth: button.style.minWidth,
              busyStatus: null
            });
          }
          button.style.minWidth = button.offsetWidth + 'px';
          button.setAttribute('aria-busy', 'true');
          button.setAttribute('aria-disabled', 'true');
          const defaultLabel = form.method === 'get'
            ? document.body.dataset.submitGetText
            : document.body.dataset.submitPostText;
          const label = loadingText || button.dataset.loadingText || button.dataset.labelSaving || button.dataset.labelSubmitting || defaultLabel || '';
          if (label && button instanceof HTMLButtonElement) {
            button.textContent = label;
          }
          if (button instanceof HTMLButtonElement && !button.querySelector('.spinner')) {
            const spinner = document.createElement('span');
            spinner.className = 'spinner';
            spinner.setAttribute('aria-hidden', 'true');
            button.prepend(spinner);
          } else if (button instanceof HTMLInputElement && label) {
            const state = submitButtonStates.get(button);
            if (!state.busyStatus) {
              const status = document.createElement('span');
              status.setAttribute('role', 'status');
              status.setAttribute('aria-live', 'polite');
              const spinner = document.createElement('span');
              spinner.className = 'spinner';
              spinner.setAttribute('aria-hidden', 'true');
              status.append(spinner, document.createTextNode(' ' + label));
              button.insertAdjacentElement('afterend', status);
              state.busyStatus = status;
            }
          }
        } else {
          button.removeAttribute('aria-busy');
          button.removeAttribute('aria-disabled');
          const state = submitButtonStates.get(button);
          if (state) {
            if (state.children) button.replaceChildren.apply(button, state.children);
            else button.value = state.value;
            button.style.minWidth = state.minWidth;
            if (state.busyStatus) state.busyStatus.remove();
            submitButtonStates.delete(button);
          }
        }
      });
      if (busy) form.dataset.submitting = 'true';
      else delete form.dataset.submitting;
    }
    window.setFormBusy = setFormBusy;
    document.addEventListener('submit', function(event) {
      const form = event.target;
      if (!(form instanceof HTMLFormElement) || form.method === 'dialog') return;
      if (form.dataset.submitting) {
        event.preventDefault();
        return;
      }
      setFormBusy(form, true);
    }, true);
    window.addEventListener('pageshow', function(event) {
      if (!event.persisted) return;
      document.querySelectorAll('form[data-submitting]').forEach(function(form) {
        setFormBusy(form, false);
      });
    });

    // Close dropdowns when clicking outside
    document.addEventListener('click', function(event) {
      const button = event.target.closest('[data-js-copy]');
      if (!button) return;

      const target = button.dataset.copyTarget && document.getElementById(button.dataset.copyTarget);
      const targetText = target && target.matches('ol, ul')
        ? Array.from(target.querySelectorAll('li')).map(function(item) { return item.textContent.trim(); }).join('\n')
        : target?.textContent.trim();
      const text = button.dataset.copy || targetText || button.previousElementSibling?.textContent.trim();
      if (!text || !navigator.clipboard || typeof navigator.clipboard.writeText !== 'function') {
        Toast.error('Copy is unavailable in this browser context');
        return;
      }

      navigator.clipboard.writeText(text).then(function() {
        const originalText = button.textContent;
        const copiedLabel = button.dataset.copiedLabel || 'Copied!';
        button.textContent = '✓ ' + copiedLabel;
        button.classList.add('is-copied');
        window.setTimeout(function() {
          button.textContent = originalText;
          button.classList.remove('is-copied');
        }, 2000);
      }).catch(function() {
        Toast.error('Failed to copy');
      });
    });

    document.addEventListener('click', function(e) {
      if (!e.target.closest('.profile-avatar') && !e.target.closest('.notification-bell') && !e.target.closest('.dropdown')) {
        Dropdown.closeAll();
      }
    });

    // Close mobile menu when clicking links
    document.querySelectorAll('.nav-panel .mobile-menu-item').forEach(link => {
      link.addEventListener('click', () => MobileMenu.close());
    });

    document.addEventListener('keydown', function(e) {
      if (e.key === 'Escape') {
        // Close dropdowns
        Dropdown.closeAll();

        // Close mobile menu
        MobileMenu.close();
      }
    });
  });

  // ============================================
  // MODERN ALERT & CONFIRM REPLACEMENTS
  // ============================================

  /**
   * Modern alert replacement using modals
   */
  window.showAlert = function(message, title = 'Alert') {
    return new Promise((resolve) => {
      Modal.create({
        title: title,
        body: `<p class="modal-body-text">${Utils.escapeHtml(message)}</p>`,
        footer: `
          <button class="btn btn-primary" data-action="dialog-alert-ok">
            OK
          </button>
        `,
        size: 'sm',
        onClose: () => resolve()
      });
      window._alertResolve = resolve;
    });
  };

  /**
   * Modern confirm replacement using modals
   */
  window.showConfirm = function(message, title = 'Confirm') {
    return new Promise((resolve) => {
      Modal.create({
        title: title,
        body: `<p class="modal-body-text">${Utils.escapeHtml(message)}</p>`,
        footer: `
          <button class="btn btn-secondary" data-action="dialog-confirm-cancel">
            Cancel
          </button>
          <button class="btn btn-primary" data-action="dialog-confirm-ok">
            OK
          </button>
        `,
        size: 'sm',
        onClose: () => resolve(false)
      });
      window._confirmResolve = resolve;
    });
  };

  /**
   * Modern prompt replacement using modals
   */
  window.showPrompt = function(message, defaultValue = '', title = 'Input', inputType = 'text') {
    return new Promise((resolve) => {
      const inputId = Utils.generateId();
      const safeInputType = inputType === 'password' ? 'password' : 'text';
      const modalId = Modal.create({
        title: title,
        body: `
          <p class="modal-body-text-spacing">${Utils.escapeHtml(message)}</p>
          <input type="${safeInputType}" id="${inputId}" class="modal-input-full" aria-label="${Utils.escapeAttr(message)}" value="${Utils.escapeAttr(defaultValue)}"
                 placeholder="Enter value...">
        `,
        footer: `
          <button class="btn btn-secondary" data-action="dialog-prompt-cancel">
            Cancel
          </button>
          <button class="btn btn-primary" data-action="dialog-prompt-ok" data-input-id="${inputId}">
            OK
          </button>
        `,
        size: 'sm',
        onClose: () => resolve(null)
      });

      window._promptResolve = resolve;

      // Focus input and allow Enter to submit
      setTimeout(() => {
        const input = document.getElementById(inputId);
        if (input) {
          input.focus();
          input.addEventListener('keypress', (e) => {
            if (e.key === 'Enter') {
              const value = input.value;
              Modal.close(modalId);
              resolve(value);
            }
          });
        }
      }, 100);
    });
  };

  // ============================================
  // EXPOSE TO GLOBAL SCOPE
  // ============================================

  window.Modal = Modal;
  window.Toast = Toast;
  window.Alert = Alert;
  window.Dropdown = Dropdown;
  window.MobileMenu = MobileMenu;
  window.Notifications = Notifications;
  window.Forms = Forms;
  window.Loading = Loading;
  window.Utils = Utils;

  // Auto-start notification polling if user is authenticated
  // Only poll if notification bell exists (user is logged in)
  if (document.querySelector('.notification-bell')) {
    Notifications.startPolling();
  }

  // Pages whose data goes stale opt in with data-auto-refresh-seconds="N".
  (function autoRefreshPage() {
    const refreshPage = document.querySelector('[data-auto-refresh-seconds]');
    const seconds = parseInt(refreshPage?.dataset.autoRefreshSeconds, 10);
    if (!seconds || seconds <= 0) return;
    setTimeout(function() { window.location.reload(); }, seconds * 1000);
  })();

  // ============================================
  // ADMIN PANEL (AI.md PART 18)
  // ============================================

  const AdminPanel = {
    /**
     * Initialize admin panel
     */
    init: function() {
      this.initializeKeyboardShortcuts();
    },

    /**
     * Keyboard shortcuts per AI.md PART 18
     */
    initializeKeyboardShortcuts: function() {
      document.addEventListener('keydown', function(e) {
        // Ctrl/Cmd + K: Focus the admin search field, which submits to the
        // server-side global search route
        if ((e.ctrlKey || e.metaKey) && e.key === 'k') {
          e.preventDefault();
          document.getElementById('admin-search-input')?.focus();
        }

        // Ctrl/Cmd + B: Toggle sidebar
        if ((e.ctrlKey || e.metaKey) && e.key === 'b') {
          e.preventDefault();
          AdminPanel.toggleSidebar();
        }
      });
    },

    /**
     * Toggle the sidebar drawer.
     * The drawer is a pure-CSS checkbox in the admin chrome, so it already
     * works without JavaScript; this only adds the keyboard shortcut.
     */
    toggleSidebar: function() {
      const drawer = document.getElementById('admin-drawer');
      if (drawer) {
        drawer.checked = !drawer.checked;
      }
    }
  };

  // ============================================
  // ADMIN AUTH SETTINGS (AI.md PART 16, 11)
  // ============================================

  const AdminAuthSettings = {
    /**
     * Append a blank OIDC provider row to #oidcProviders.
     * Bound via data-action delegation (CSP blocks inline onclick).
     */
    addOIDCProvider: function() {
      const container = document.getElementById('oidcProviders');
      if (!container) return;

      const index = container.children.length;
      const labels = container.dataset;
      const row = document.createElement('div');
      row.className = 'oidc-provider-row';
      row.dataset.index = String(index);
      row.innerHTML = `
        <div class="form-group">
          <label class="form-label">${labels.labelName || 'Name'}</label>
          <input class="form-input" type="text" name="oidc_provider_name">
        </div>
        <div class="form-group">
          <label class="form-label">${labels.labelClientId || 'Client ID'}</label>
          <input class="form-input" type="text" name="oidc_provider_client_id">
        </div>
        <div class="form-group">
          <label class="form-label">${labels.labelClientSecret || 'Client Secret'}</label>
          <input class="form-input" type="password" name="oidc_provider_client_secret">
        </div>
        <div class="form-group">
          <label class="form-label">${labels.labelIssuerUrl || 'Issuer URL'}</label>
          <input class="form-input" type="text" name="oidc_provider_issuer_url">
        </div>
        <div class="form-group">
          <label class="form-label">${labels.labelRedirectUrl || 'Redirect URL'}</label>
          <input class="form-input" type="text" name="oidc_provider_redirect_url">
        </div>
        <button type="button" class="btn btn-sm btn-danger" data-action="remove-oidc-provider">${labels.labelRemove || 'Remove'}</button>
      `;
      container.appendChild(row);
    },

    /**
     * Remove the OIDC provider row containing the clicked button.
     */
    removeOIDCProvider: function(button) {
      const row = button.closest('.oidc-provider-row');
      if (row) row.remove();
    },

    /**
     * Read every .oidc-provider-row into the OIDCProvider JSON shape
     * expected by UpdateAuthSettings.
     */
    collectOIDCProviders: function(form) {
      const rows = form.querySelectorAll('#oidcProviders .oidc-provider-row');
      return Array.from(rows).filter(function(row) {
        const remove = row.querySelector('[name="oidc_provider_remove"]');
        if (remove && remove.checked) return false;
        return Array.from(row.querySelectorAll('input')).some(function(input) {
          return input.name !== 'oidc_provider_remove' && input.value.trim() !== '';
        });
      }).map(function(row) {
        return {
          name: row.querySelector('[name="oidc_provider_name"]').value,
          client_id: row.querySelector('[name="oidc_provider_client_id"]').value,
          client_secret: row.querySelector('[name="oidc_provider_client_secret"]').value,
          issuer_url: row.querySelector('[name="oidc_provider_issuer_url"]').value,
          redirect_url: row.querySelector('[name="oidc_provider_redirect_url"]').value
        };
      });
    },

    /**
     * Serialize #authSettingsForm into the request shape UpdateAuthSettings expects.
     */
    serialize: function(form) {
      const data = new FormData(form);
      return {
        oidc_enabled: form.querySelector('[name="oidc_enabled"]').checked,
        oidc_providers: AdminAuthSettings.collectOIDCProviders(form),
        ldap_enabled: form.querySelector('[name="ldap_enabled"]').checked,
        ldap_server: data.get('ldap_server') || '',
        ldap_port: parseInt(data.get('ldap_port'), 10) || 0,
        ldap_bind_dn: data.get('ldap_bind_dn') || '',
        ldap_bind_password: data.get('ldap_bind_password') || '',
        ldap_base_dn: data.get('ldap_base_dn') || '',
        ldap_user_filter: data.get('ldap_user_filter') || '',
        totp_enabled: form.querySelector('[name="totp_enabled"]').checked,
        totp_issuer: data.get('totp_issuer') || '',
        totp_digits: parseInt(data.get('totp_digits'), 10) || 0,
        totp_period: parseInt(data.get('totp_period'), 10) || 0,
        passkeys_enabled: form.querySelector('[name="passkeys_enabled"]').checked,
        passkeys_rp_id: data.get('passkeys_rp_id') || '',
        passkeys_rp_name: data.get('passkeys_rp_name') || ''
      };
    },

    /**
     * Serialize and POST #authSettingsForm to its action URL, showing
     * saving/saved/error state via the button and Toast (i18n-driven
     * data-label- and data-msg- attributes, no hardcoded strings).
     */
    submitForm: function(form) {
      const submitBtn = form.querySelector('button[type="submit"]');
      const csrfInput = form.querySelector('[name="csrf_token"]');
      const savingLabel = submitBtn ? submitBtn.dataset.labelSaving : '';
      window.setFormBusy(form, true, savingLabel);

      fetch(form.action, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': csrfInput ? csrfInput.value : ''
        },
        body: JSON.stringify(AdminAuthSettings.serialize(form))
      })
        .then(function(response) {
          return response.json().then(function(payload) {
            return { ok: response.ok && payload.ok, payload: payload };
          });
        })
        .then(function(result) {
          if (result.ok) {
            Toast.show(form.dataset.msgSaved, 'success');
          } else {
            Toast.show((result.payload && result.payload.message) || form.dataset.msgError, 'error');
          }
        })
        .catch(function() {
          Toast.show(form.dataset.msgError, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    }
  };

  const AdminSettingsPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminSettingsPage.dataPayload) {
        const el = document.getElementById('admin-settings-data');
        AdminSettingsPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '', adminApiPath: '' };
      }
      return AdminSettingsPage.dataPayload;
    },

    switchTab: function(btn, tabName) {
      document.querySelectorAll('.tab-content').forEach(function(tab) {
        tab.hidden = true;
      });
      document.querySelectorAll('.tab').forEach(function(tabBtn) {
        tabBtn.setAttribute('aria-selected', 'false');
      });
      const target = document.getElementById('tab-' + tabName);
      if (target) target.hidden = false;
      btn.setAttribute('aria-selected', 'true');
    },

    saveSettings: function(form, category) {
      const formData = new FormData(form);
      const settings = {};
      for (const [key, value] of formData.entries()) {
        if (form.elements[key].type === 'checkbox') {
          settings[key] = form.elements[key].checked;
        } else {
          settings[key] = value;
        }
      }
      const adminApiPath = AdminSettingsPage.getData().adminApiPath;
      const updates = Object.entries(settings).map(function(entry) {
        const key = entry[0];
        const value = entry[1];
        return fetch(adminApiPath + '/server/settings/' + key, {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ value: value })
        }).then(function(response) {
          if (!response.ok) throw new Error('Failed to update ' + key);
        });
      });
      Promise.all(updates)
        .then(function() {
          Toast.success(category + ' settings saved successfully');
          setTimeout(function() {
            window.location.reload();
          }, 1500);
        })
        .catch(function(error) {
          Toast.error('Failed to save settings: ' + error.message);
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    saveCacheConfig: async function(form) {
      const field = function(name) {
        return form.elements.namedItem(name);
      };
      const value = function(name) {
        const input = field(name);
        return input ? input.value.trim() : '';
      };
      const checked = function(name) {
        const input = field(name);
        return Boolean(input && input.checked);
      };
      const clearUrl = checked('clear_url');
      const clearUsername = checked('clear_username');
      const clearPassword = checked('clear_password');
      const body = {
        type: value('type'),
        url: clearUrl ? '' : value('url'),
        host: value('host'),
        port: Number(value('port')),
        username: clearUsername ? '' : value('username'),
        password: clearPassword ? '' : value('password'),
        db: Number(value('db')),
        tls: checked('tls'),
        tls_skip_verify: checked('tls_skip_verify'),
        pool_size: Number(value('pool_size')),
        min_idle: Number(value('min_idle')),
        timeout: value('timeout'),
        prefix: value('prefix'),
        ttl: value('ttl'),
        cluster: checked('cluster'),
        cluster_nodes: value('cluster_nodes'),
        clear_url: clearUrl,
        clear_username: clearUsername,
        clear_password: clearPassword
      };
      const result = form.querySelector('[data-cache-config-result]');
      if (result) {
        result.hidden = true;
        result.textContent = '';
      }

      try {
        const headers = { 'Content-Type': 'application/json' };
        const csrf = field('csrf_token');
        if (csrf && csrf.value) headers['X-CSRF-Token'] = csrf.value;
        const response = await fetch(AdminSettingsPage.getData().adminApiPath + '/settings/cache', {
          method: 'PUT',
          headers: headers,
          body: JSON.stringify(body)
        });
        const payload = await response.json().catch(function() { return {}; });
        if (!response.ok || payload.ok === false) throw new Error('cache configuration request failed');

        const data = payload.data || payload;
        const restart = data.requires_restart !== undefined ? data.requires_restart : data.restart_required;
        const restartRequired = Array.isArray(restart) ? restart.length > 0 : Boolean(restart);
        const message = restartRequired
          ? form.dataset.saveSuccess + ' ' + form.dataset.restartRequired
          : form.dataset.saveSuccess;
        if (result) {
          result.textContent = message;
          result.hidden = false;
        }
        if (restartRequired) Toast.info(message);
        else Toast.success(message);
      } catch {
        const message = form.dataset.saveError;
        if (result) {
          result.textContent = message;
          result.hidden = false;
        }
        Toast.error(message);
      } finally {
        window.setFormBusy(form, false);
      }
    },


    init: function() {
      document.querySelectorAll('form[data-settings-category]').forEach(function(form) {
        form.addEventListener('submit', function(e) {
          e.preventDefault();
          AdminSettingsPage.saveSettings(form, form.dataset.settingsCategory);
        });
      });
      document.querySelectorAll('form[data-cache-config-form]').forEach(function(form) {
        form.addEventListener('submit', function(e) {
          e.preventDefault();
          AdminSettingsPage.saveCacheConfig(form);
        });
      });
      if (document.getElementById('admin-settings-data')) {
        document.querySelectorAll('.tab-content').forEach(function(tab, index) {
          tab.hidden = index !== 0;
        });
        document.querySelectorAll('.tabs .tab').forEach(function(tab, index) {
          tab.setAttribute('aria-selected', String(index === 0));
        });
        Notifications.fetch();
        Notifications.startPolling(60000);
      }
    }
  };

  const AdminDatabasePage = {
    dataPayload: null,

    getData: function() {
      if (!AdminDatabasePage.dataPayload) {
        const el = document.getElementById('admin-database-data');
        AdminDatabasePage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '', adminApiPath: '' };
      }
      return AdminDatabasePage.dataPayload;
    },

    formatBytes: function(bytes) {
      if (bytes === 0) return '0 Bytes';
      const k = 1024;
      const sizes = ['Bytes', 'KB', 'MB', 'GB'];
      const i = Math.floor(Math.log(bytes) / Math.log(k));
      return Math.round(bytes / Math.pow(k, i) * 100) / 100 + ' ' + sizes[i];
    },

    showOperationResult: function(message, type) {
      const result = document.getElementById('operation-result');
      result.className = 'alert alert-result alert-' + (type === 'success' ? 'success' : 'danger');
      result.textContent = message;
      result.hidden = false;
      setTimeout(function() {
        result.hidden = true;
      }, 5000);
    },

    showCacheResult: function(message, type) {
      const result = document.getElementById('cache-result');
      result.className = 'alert alert-result alert-' + (type === 'success' ? 'success' : 'danger');
      result.textContent = message;
      result.hidden = false;
      setTimeout(function() {
        result.hidden = true;
      }, 5000);
    },

    showNotification: function(message, type) {
      Toast.show(message, { type: type === 'success' ? 'success' : 'error' });
    },

    showDatabaseConfigResult: function(message, type) {
      const result = document.getElementById('db-config-result');
      result.className = 'alert alert-result alert-' + (type === 'success' ? 'success' : type === 'info' ? 'info' : 'danger');
      result.textContent = message;
      result.hidden = false;
      setTimeout(function() {
        result.hidden = true;
      }, 5000);
    },

    loadDatabaseStats: function() {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      fetch(adminApiPath + '/server/stats')
        .then(function(response) {
          return response.json();
        })
        .then(function(data) {
          if (data.database) {
            document.getElementById('db-status').innerHTML = '<span class="badge badge-success">✅ Connected</span>';
            document.getElementById('db-type').textContent = data.database.type || 'SQLite';
            document.getElementById('db-size').textContent = AdminDatabasePage.formatBytes(data.database.size || 0);
            document.getElementById('db-tables').textContent = data.database.tables || '0';
          } else {
            document.getElementById('db-status').innerHTML = '<span class="badge badge-danger">❌ Error</span>';
          }
        })
        .catch(function(error) {
          console.error('Failed to load database stats:', error);
          document.getElementById('db-status').innerHTML = '<span class="badge badge-danger">❌ Error</span>';
        });
    },

    loadCacheStats: function() {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      fetch(adminApiPath + '/server/stats')
        .then(function(response) {
          return response.json();
        })
        .then(function(data) {
          if (data.cache && data.cache.enabled) {
            document.getElementById('cache-status').innerHTML = '<span class="badge badge-success">✅ Enabled</span>';
            document.getElementById('cache-type').textContent = data.cache.type || 'Redis';
            document.getElementById('cache-hitrate').textContent = (data.cache.hit_rate || 0) + '%';
          } else {
            document.getElementById('cache-status').innerHTML = '<span class="badge badge-secondary">⚪ Disabled</span>';
            document.getElementById('cache-type').textContent = 'None';
            document.getElementById('cache-hitrate').textContent = 'N/A';
          }
        })
        .catch(function(error) {
          console.error('Failed to load cache stats:', error);
        });
    },

    loadSettings: function() {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      fetch(adminApiPath + '/server/settings/all')
        .then(function(response) {
          return response.json();
        })
        .then(function(data) {
          if (data.settings) {
            Object.entries(data.settings).forEach(function(entry) {
              const key = entry[0];
              const setting = entry[1];
              const input = document.querySelector('[name="' + key + '"]');
              if (input) {
                if (input.type === 'checkbox') {
                  input.checked = setting.value === 'true';
                } else {
                  input.value = setting.value || '';
                }
              }
            });
          }
        })
        .catch(function(error) {
          console.error('Failed to load settings:', error);
        });
    },

    optimizeDatabase: function() {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      const btn = document.getElementById('optimize-btn');
      const form = btn.form;
      window.setFormBusy(form, true);
      fetch(adminApiPath + '/server/database/optimize', { method: 'POST' })
        .then(function(response) {
          return response.json().then(function(data) {
            return { ok: response.ok, data: data };
          });
        })
        .then(function(result) {
          if (result.ok) {
            AdminDatabasePage.showOperationResult('✅ Database optimized successfully! Performance improved.', 'success');
            AdminDatabasePage.refreshStats();
          } else {
            throw new Error((result.data.error && result.data.error.message) || 'Optimization failed');
          }
        })
        .catch(function(error) {
          AdminDatabasePage.showOperationResult('❌ ' + error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    vacuumDatabase: function() {
      const btn = document.getElementById('vacuum-btn');
      const queuedMessage = document.getElementById('database-vacuum-queued-message');
      const failedMessage = document.getElementById('database-vacuum-failed-message');
      const form = btn.form;
      window.setFormBusy(form, true);
      fetch(form.action, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
        body: new URLSearchParams(new FormData(form))
      })
        .then(function(response) {
          if (!response.ok) throw new Error(failedMessage ? failedMessage.textContent.trim() : '');
          AdminDatabasePage.showOperationResult('✅ ' + (queuedMessage ? queuedMessage.textContent.trim() : ''), 'success');
        })
        .catch(function(error) {
          AdminDatabasePage.showOperationResult('❌ ' + error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    testConnection: function() {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      const btn = document.getElementById('test-btn');
      const form = btn.form;
      window.setFormBusy(form, true);
      fetch(adminApiPath + '/server/database/test', { method: 'POST' })
        .then(function(response) {
          return response.json().then(function(data) {
            return { ok: response.ok, data: data };
          });
        })
        .then(function(result) {
          if (result.ok) {
            AdminDatabasePage.showOperationResult('✅ Connection test passed! Response time: ' + (result.data.response_time || 'N/A'), 'success');
          } else {
            throw new Error((result.data.error && result.data.error.message) || 'Connection test failed');
          }
        })
        .catch(function(error) {
          AdminDatabasePage.showOperationResult('❌ ' + error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    clearCache: function() {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      showConfirm('Clear all cached data? This will temporarily slow down the application until cache rebuilds.', 'Clear Cache')
        .then(function(confirmed) {
          if (!confirmed) return;
          const form = document.getElementById('clear-cache-btn').form;
          window.setFormBusy(form, true);
          fetch(adminApiPath + '/server/cache/clear', { method: 'POST' })
            .then(function(response) {
              return response.json().then(function(data) {
                return { ok: response.ok, data: data };
              });
            })
            .then(function(result) {
              if (result.ok) {
                AdminDatabasePage.showCacheResult('✅ Cache cleared successfully!', 'success');
                AdminDatabasePage.refreshCacheStats();
              } else {
                throw new Error((result.data.error && result.data.error.message) || 'Failed to clear cache');
              }
            })
            .catch(function(error) {
              AdminDatabasePage.showCacheResult('❌ ' + error.message, 'error');
            })
            .finally(function() {
              window.setFormBusy(form, false);
            });
        });
    },

    refreshStats: function() {
      AdminDatabasePage.loadDatabaseStats();
    },

    refreshCacheStats: function() {
      AdminDatabasePage.loadCacheStats();
    },

    submitSettingsForm: function(form) {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      const formData = new FormData(form);
      const settings = {};
      for (const [key, value] of formData.entries()) {
        settings[key] = value;
      }
      settings['database.auto_optimize'] = document.getElementById('db_auto_optimize').checked ? 'true' : 'false';
      fetch(adminApiPath + '/server/settings/bulk', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ settings: settings })
      })
        .then(function(response) {
          return response.json().then(function(data) {
            return { ok: response.ok, data: data };
          });
        })
        .then(function(result) {
          if (result.ok) {
            AdminDatabasePage.showNotification('Database settings saved successfully', 'success');
          } else {
            throw new Error((result.data.error && result.data.error.message) || 'Failed to save settings');
          }
        })
        .catch(function(error) {
          AdminDatabasePage.showNotification(error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    loadDatabaseConfig: function() {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      fetch(adminApiPath + '/server/settings/all')
        .then(function(response) {
          return response.json();
        })
        .then(function(data) {
          if (data.settings) {
            const driver = data.settings['database.driver'] || 'file';
            document.getElementById('db_driver').value = driver;
            document.getElementById('db_host').value = data.settings['database.host'] || '';
            document.getElementById('db_port').value = data.settings['database.port'] || '';
            document.getElementById('db_name').value = data.settings['database.name'] || '';
            document.getElementById('db_username').value = data.settings['database.username'] || '';
            document.getElementById('db_password').value = data.settings['database.password'] || '';
            document.getElementById('db_sslmode').value = data.settings['database.sslmode'] || 'disable';
            AdminDatabasePage.updateDatabaseFieldVisibility(driver);
          }
        })
        .catch(function(error) {
          console.error('Failed to load database configuration:', error);
        });
    },

    setupDatabaseDriverListener: function() {
      const driverSelect = document.getElementById('db_driver');
      driverSelect.addEventListener('change', function() {
        AdminDatabasePage.updateDatabaseFieldVisibility(this.value);
      });
    },

    updateDatabaseFieldVisibility: function(driver) {
      const remoteFields = document.getElementById('remote-db-fields');
      const postgresFields = document.getElementById('postgres-fields');
      if (driver === 'file' || driver === 'sqlite') {
        remoteFields.hidden = true;
        postgresFields.hidden = true;
      } else {
        remoteFields.hidden = false;
        if (driver === 'postgres' || driver === 'postgresql') {
          postgresFields.hidden = false;
        } else {
          postgresFields.hidden = true;
        }
      }
    },

    togglePasswordVisibility: function() {
      const passwordInput = document.getElementById('db_password');
      const toggleButton = document.getElementById('toggle-password');
      if (passwordInput.type === 'password') {
        passwordInput.type = 'text';
        toggleButton.textContent = '👁️‍🗨️';
      } else {
        passwordInput.type = 'password';
        toggleButton.textContent = '👁️';
      }
    },

    testDatabaseConnectionConfig: function() {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      const btn = document.getElementById('test-db-connection-btn');
      const form = btn.form;
      window.setFormBusy(form, true);
      const driver = document.getElementById('db_driver').value;
      const config = { driver: driver };
      if (driver !== 'file' && driver !== 'sqlite') {
        config.host = document.getElementById('db_host').value;
        config.port = parseInt(document.getElementById('db_port').value, 10);
        config.name = document.getElementById('db_name').value;
        config.username = document.getElementById('db_username').value;
        config.password = document.getElementById('db_password').value;
        if (driver === 'postgres' || driver === 'postgresql') {
          config.sslmode = document.getElementById('db_sslmode').value;
        }
      }
      fetch(adminApiPath + '/server/database/test-config', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(config)
      })
        .then(function(response) {
          return response.json().then(function(data) {
            return { ok: response.ok, data: data };
          });
        })
        .then(function(result) {
          if (result.ok && result.data.success) {
            AdminDatabasePage.showDatabaseConfigResult('✅ Connection test passed! Database is accessible.', 'success');
          } else {
            throw new Error(result.data.error || 'Connection test failed');
          }
        })
        .catch(function(error) {
          AdminDatabasePage.showDatabaseConfigResult('❌ ' + error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    cancelDatabaseConfig: function() {
      AdminDatabasePage.loadDatabaseConfig();
      AdminDatabasePage.showDatabaseConfigResult('Configuration changes cancelled', 'info');
    },

    submitConfigForm: function(form) {
      const adminApiPath = AdminDatabasePage.getData().adminApiPath;
      const driver = document.getElementById('db_driver').value;
      const settings = { 'database.driver': driver };
      if (driver !== 'file' && driver !== 'sqlite') {
        settings['database.host'] = document.getElementById('db_host').value;
        settings['database.port'] = document.getElementById('db_port').value;
        settings['database.name'] = document.getElementById('db_name').value;
        settings['database.username'] = document.getElementById('db_username').value;
        settings['database.password'] = document.getElementById('db_password').value;
        if (driver === 'postgres' || driver === 'postgresql') {
          settings['database.sslmode'] = document.getElementById('db_sslmode').value;
        }
        if (!settings['database.host']) {
          AdminDatabasePage.showDatabaseConfigResult('❌ Host is required for remote databases', 'error');
          window.setFormBusy(form, false);
          return;
        }
        if (!settings['database.port']) {
          AdminDatabasePage.showDatabaseConfigResult('❌ Port is required for remote databases', 'error');
          window.setFormBusy(form, false);
          return;
        }
        if (!settings['database.name']) {
          AdminDatabasePage.showDatabaseConfigResult('❌ Database name is required for remote databases', 'error');
          window.setFormBusy(form, false);
          return;
        }
      }
      fetch(adminApiPath + '/server/settings/database', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(settings)
      })
        .then(function(response) {
          return response.json().then(function(data) {
            return { ok: response.ok, data: data };
          });
        })
        .then(function(result) {
          if (result.ok) {
            AdminDatabasePage.showDatabaseConfigResult('✅ Database configuration saved successfully! Please restart the server for changes to take effect.', 'success');
          } else {
            throw new Error(result.data.error || 'Failed to save database configuration');
          }
        })
        .catch(function(error) {
          AdminDatabasePage.showDatabaseConfigResult('❌ ' + error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    init: function() {
      if (!document.getElementById('admin-database-data')) return;
      AdminDatabasePage.loadDatabaseStats();
      AdminDatabasePage.loadCacheStats();
      AdminDatabasePage.loadSettings();
      AdminDatabasePage.loadDatabaseConfig();
      AdminDatabasePage.setupDatabaseDriverListener();

      const settingsForm = document.getElementById('db-settings-form');
      if (settingsForm) {
        settingsForm.addEventListener('submit', function(e) {
          e.preventDefault();
          AdminDatabasePage.submitSettingsForm(settingsForm);
        });
      }

      const configForm = document.getElementById('db-config-form');
      if (configForm) {
        configForm.addEventListener('submit', function(e) {
          e.preventDefault();
          AdminDatabasePage.submitConfigForm(configForm);
        });
      }
    }
  };

  const AdminBackupPage = {
    dataPayload: null,
    refreshTimer: null,

    getData: function() {
      if (!AdminBackupPage.dataPayload) {
        const el = document.getElementById('admin-backup-data');
        AdminBackupPage.dataPayload = el ? JSON.parse(el.textContent) : { adminApiPath: '', text: {} };
      }
      return AdminBackupPage.dataPayload;
    },

    backupApi: function() {
      return AdminBackupPage.getData().adminApiPath + '/backup';
    },

    request: function(url, options) {
      return fetch(url, options).then(function(response) {
        return response.json().catch(function() {
          return null;
        }).then(function(payload) {
          if (!response.ok) {
            throw new Error(payload && payload.message ? payload.message : String(response.status));
          }
          return payload;
        });
      });
    },

    formatBytes: function(bytes) {
      const value = Number(bytes) || 0;
      const units = ['B', 'KB', 'MB', 'GB', 'TB'];
      let index = 0;
      let size = value;
      while (size >= 1024 && index < units.length - 1) {
        size /= 1024;
        index += 1;
      }
      return (index === 0 ? size : size.toFixed(1)) + ' ' + units[index];
    },

    formatMoment: function(value) {
      const text = AdminBackupPage.getData().text;
      if (!value) {
        return text.never;
      }
      const parsed = new Date(value);
      return isNaN(parsed.getTime()) ? value : parsed.toLocaleString();
    },

    escapeText: function(value) {
      const holder = document.createElement('span');
      holder.textContent = value === null || value === undefined ? '' : String(value);
      return holder.innerHTML;
    },

    loadStats: function() {
      const text = AdminBackupPage.getData().text;
      AdminBackupPage.request(AdminBackupPage.backupApi() + '/stats')
        .then(function(stats) {
          document.getElementById('totalBackups').textContent = stats.count || 0;
          document.getElementById('totalSize').textContent = AdminBackupPage.formatBytes(stats.total_size);
          document.getElementById('lastBackup').textContent = AdminBackupPage.formatMoment(stats.last_backup);
          document.getElementById('nextBackup').textContent = stats.next_backup ? AdminBackupPage.formatMoment(stats.next_backup) : '-';
        })
        .catch(function(error) {
          AdminBackupPage.showError(text.loadFailed + ' ' + error.message);
        });
    },

    loadBackups: function() {
      const text = AdminBackupPage.getData().text;
      const container = document.getElementById('backupList');
      AdminBackupPage.request(AdminBackupPage.backupApi())
        .then(function(backups) {
          if (!Array.isArray(backups) || backups.length === 0) {
            container.innerHTML = '<p class="text-center text-muted p-3">' + AdminBackupPage.escapeText(text.empty) + '</p>';
            return;
          }
          container.innerHTML = backups.map(function(backup) {
            const encrypted = backup.filename.endsWith('.enc') ? text.encryptedYes : text.encryptedNo;
            const name = AdminBackupPage.escapeText(backup.filename);
            const nameAttr = Utils.escapeAttr(backup.filename);
            return '<div class="backup-item">' +
              '<div class="backup-info">' +
                '<h3>' + name + '</h3>' +
                '<div class="backup-meta">' + AdminBackupPage.escapeText(AdminBackupPage.formatBytes(backup.size)) + ' &bull; ' + AdminBackupPage.escapeText(AdminBackupPage.formatMoment(backup.created)) + ' &bull; ' + AdminBackupPage.escapeText(encrypted) + '</div>' +
              '</div>' +
              '<div class="btn-group">' +
                '<button type="button" class="btn btn-sm btn-primary" data-action="download-backup" data-filename="' + nameAttr + '">⬇️ ' + AdminBackupPage.escapeText(text.downloadAction) + '</button>' +
                '<button type="button" class="btn btn-sm btn-success" data-action="restore-backup" data-filename="' + nameAttr + '">🔄 ' + AdminBackupPage.escapeText(text.restoreAction) + '</button>' +
                '<button type="button" class="btn btn-sm btn-danger" data-action="delete-backup" data-filename="' + nameAttr + '">🗑️ ' + AdminBackupPage.escapeText(text.deleteAction) + '</button>' +
              '</div>' +
            '</div>';
          }).join('');
        })
        .catch(function(error) {
          AdminBackupPage.showError(text.loadFailed + ' ' + error.message);
        });
    },

    handleListClick: function(filename, action) {
      if (action === 'download-backup') {
        window.location.href = AdminBackupPage.backupApi() + '/' + encodeURIComponent(filename) + '/download';
      } else if (action === 'restore-backup') {
        AdminBackupPage.restoreBackup(filename);
      } else if (action === 'delete-backup') {
        AdminBackupPage.deleteBackup(filename);
      }
    },

    submitCreateForm: function(form) {
      const text = AdminBackupPage.getData().text;
      window.setFormBusy(form, true, text.creating);
      AdminBackupPage.request(AdminBackupPage.backupApi(), {
        method: 'POST',
        body: new FormData(form)
      })
        .then(function() {
          AdminBackupPage.showSuccess(text.created);
          document.getElementById('backupPassword').value = '';
          AdminBackupPage.loadBackups();
          AdminBackupPage.loadStats();
        })
        .catch(function(error) {
          AdminBackupPage.showError(text.createFailed + ' ' + error.message);
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    restoreBackup: function(filename) {
      const text = AdminBackupPage.getData().text;
      showConfirm(text.restoreConfirm + ' ' + filename, text.restoreAction).then(function(confirmed) {
        if (!confirmed) return;
        const body = new FormData();
        body.append('filename', filename);
        body.append('csrf_token', document.querySelector('#createForm [name="csrf_token"]').value);
        if (filename.endsWith('.enc')) {
          body.append('password', document.getElementById('backupPassword').value);
        }
        AdminBackupPage.request(AdminBackupPage.backupApi() + '/restore', { method: 'POST', body: body })
          .then(function() {
            AdminBackupPage.showSuccess(text.restored);
          })
          .catch(function(error) {
            AdminBackupPage.showError(text.restoreFailed + ' ' + error.message);
          });
      });
    },

    deleteBackup: function(filename) {
      const text = AdminBackupPage.getData().text;
      showConfirm(text.deleteConfirm + ' ' + filename, text.deleteAction).then(function(confirmed) {
        if (!confirmed) return;
        AdminBackupPage.request(AdminBackupPage.backupApi() + '/' + encodeURIComponent(filename), { method: 'DELETE' })
          .then(function() {
            AdminBackupPage.showSuccess(text.deleted);
            AdminBackupPage.loadBackups();
            AdminBackupPage.loadStats();
          })
          .catch(function(error) {
            AdminBackupPage.showError(text.deleteFailed + ' ' + error.message);
          });
      });
    },

    loadSchedule: function() {
      const text = AdminBackupPage.getData().text;
      AdminBackupPage.request(AdminBackupPage.backupApi() + '/schedule')
        .then(function(schedule) {
          document.getElementById('autoBackup').checked = schedule.enabled !== false;
          document.getElementById('interval').value = schedule.interval;
          document.getElementById('retention').value = schedule.retention;
          if (schedule.restore) {
            document.getElementById('restoreMaxArchiveSize').value = schedule.restore.max_archive_size;
            document.getElementById('restoreMaxExpandedSize').value = schedule.restore.max_expanded_size;
            document.getElementById('restoreMaxFiles').value = schedule.restore.max_files;
            document.getElementById('restoreMaxFileSize').value = schedule.restore.max_file_size;
            document.getElementById('restoreMaxRatio').value = schedule.restore.max_ratio;
          }
        })
        .catch(function(error) {
          AdminBackupPage.showError(text.loadFailed + ' ' + error.message);
        });
    },

    submitScheduleForm: function(form) {
      const text = AdminBackupPage.getData().text;
      window.setFormBusy(form, true);
      const payload = {
        enabled: document.getElementById('autoBackup').checked,
        interval: parseInt(document.getElementById('interval').value, 10),
        retention: parseInt(document.getElementById('retention').value, 10),
        restore_max_archive_size: document.getElementById('restoreMaxArchiveSize').value,
        restore_max_expanded_size: document.getElementById('restoreMaxExpandedSize').value,
        restore_max_files: parseInt(document.getElementById('restoreMaxFiles').value, 10),
        restore_max_file_size: document.getElementById('restoreMaxFileSize').value,
        restore_max_ratio: parseInt(document.getElementById('restoreMaxRatio').value, 10)
      };
      AdminBackupPage.request(AdminBackupPage.backupApi() + '/schedule', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
        .then(function() {
          AdminBackupPage.showSuccess(text.scheduleSaved);
          AdminBackupPage.loadStats();
        })
        .catch(function(error) {
          AdminBackupPage.showError(text.scheduleFailed + ' ' + error.message);
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    showSuccess: function(msg) {
      const alert = document.getElementById('successAlert');
      alert.textContent = msg;
      alert.hidden = false;
      setTimeout(function() {
        alert.hidden = true;
      }, 5000);
    },

    showError: function(msg) {
      const alert = document.getElementById('errorAlert');
      alert.textContent = msg;
      alert.hidden = false;
      setTimeout(function() {
        alert.hidden = true;
      }, 5000);
    },

    init: function() {
      if (!document.getElementById('admin-backup-data')) return;

      AdminBackupPage.loadStats();
      AdminBackupPage.loadBackups();
      AdminBackupPage.loadSchedule();

      document.getElementById('backupList').addEventListener('click', function(event) {
        const button = event.target.closest('[data-action]');
        if (!button) return;
        AdminBackupPage.handleListClick(button.getAttribute('data-filename'), button.getAttribute('data-action'));
      });

      document.getElementById('createForm').addEventListener('submit', function(event) {
        event.preventDefault();
        AdminBackupPage.submitCreateForm(event.target);
      });

      document.getElementById('scheduleForm').addEventListener('submit', function(event) {
        event.preventDefault();
        AdminBackupPage.submitScheduleForm(event.target);
      });

      AdminBackupPage.refreshTimer = setInterval(function() {
        AdminBackupPage.loadStats();
        AdminBackupPage.loadBackups();
      }, 30000);
    }
  };

  const AdminEmailEditorPage = {
    dataPayload: null,

    sampleData: {
      app_name: 'Weather API Manager',
      app_url: 'https://weather.example.com',
      admin_email: 'admin@example.com',
      current_year: new Date().getFullYear(),
      reset_link: 'https://weather.example.com/reset?token=abc123',
      backup_file: 'weather_backup_2025-12-13.sql.gz',
      error_message: 'Database connection timeout',
      days_until_expiry: '7',
      ip_address: '192.168.1.100',
      timestamp: new Date().toLocaleString()
    },

    getData: function() {
      if (!AdminEmailEditorPage.dataPayload) {
        const el = document.getElementById('admin-email-editor-data');
        AdminEmailEditorPage.dataPayload = JSON.parse(el.textContent);
      }
      return AdminEmailEditorPage.dataPayload;
    },

    updatePreview: function() {
      const subject = document.getElementById('templateSubject').value;
      const body = document.getElementById('templateBody').value;
      let previewSubject = subject;
      let previewBody = body;

      for (const [key, value] of Object.entries(AdminEmailEditorPage.sampleData)) {
        const regex = new RegExp('\\{' + key + '\\}', 'g');
        previewSubject = previewSubject.replace(regex, value);
        previewBody = previewBody.replace(regex, value);
      }

      const data = AdminEmailEditorPage.getData();
      document.getElementById('previewSubject').textContent = previewSubject || data.subjectPlaceholder;
      document.getElementById('previewBody').textContent = previewBody || data.bodyPlaceholder;
    },

    reloadTemplate: function() {
      const data = AdminEmailEditorPage.getData();
      showConfirm(data.reloadConfirm, data.reloadTitle)
        .then(function(confirmed) {
          if (!confirmed) return;
          window.location.reload();
        });
    },

    init: function() {
      if (!document.getElementById('admin-email-editor-data')) return;

      document.querySelectorAll('.variable-tag').forEach(function(tag) {
        tag.addEventListener('click', function() {
          const textarea = document.getElementById('templateBody');
          const cursorPos = textarea.selectionStart;
          const textBefore = textarea.value.substring(0, cursorPos);
          const textAfter = textarea.value.substring(textarea.selectionEnd);

          textarea.value = textBefore + this.dataset.var + textAfter;
          textarea.focus();
          textarea.setSelectionRange(cursorPos + this.dataset.var.length, cursorPos + this.dataset.var.length);

          AdminEmailEditorPage.updatePreview();
        });
      });

      document.getElementById('templateSubject').addEventListener('input', AdminEmailEditorPage.updatePreview);
      document.getElementById('templateBody').addEventListener('input', AdminEmailEditorPage.updatePreview);

      const reloadBtn = document.getElementById('reloadBtn');
      if (reloadBtn) {
        reloadBtn.addEventListener('click', AdminEmailEditorPage.reloadTemplate);
      }

      AdminEmailEditorPage.updatePreview();
    }
  };

  const AdminEmailPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminEmailPage.dataPayload) {
        const el = document.getElementById('admin-email-data');
        AdminEmailPage.dataPayload = JSON.parse(el.textContent);
      }
      return AdminEmailPage.dataPayload;
    },

    toggleSMTPFields: function() {
      const enabled = document.getElementById('smtp_enabled').checked;
      const fields = document.getElementById('smtp-fields');
      fields.style.opacity = enabled ? '1' : '0.5';
      fields.style.pointerEvents = enabled ? 'auto' : 'none';
    },

    loadSettings: function() {
      const adminApiPath = AdminEmailPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/settings/all')
        .then(function(response) {
          return response.json();
        })
        .then(function(data) {
          if (!data.settings) return;
          for (const [key, setting] of Object.entries(data.settings)) {
            const input = document.querySelector('[name="' + key + '"]');
            if (input) {
              if (input.type === 'checkbox') {
                input.checked = setting.value === 'true';
              } else {
                input.value = setting.value || '';
              }
            }
          }
          AdminEmailPage.toggleSMTPFields();
        })
        .catch(function(error) {
          AdminEmailPage.showNotification('Failed to load settings', 'error');
        });
    },

    submitSMTPForm: function(form) {
      const adminApiPath = AdminEmailPage.getData().adminApiPath;
      const formData = new FormData(form);
      const settings = {};

      for (const [key, value] of formData.entries()) {
        settings[key] = value;
      }

      settings['smtp.enabled'] = document.getElementById('smtp_enabled').checked ? 'true' : 'false';

      fetch(adminApiPath + '/server/settings/bulk', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ settings: settings })
      })
        .then(function(response) {
          return response.json().then(function(data) {
            if (!response.ok) {
              throw new Error((data.error && data.error.message) || 'Failed to save settings');
            }
            AdminEmailPage.showNotification('SMTP settings saved successfully', 'success');
          });
        })
        .catch(function(error) {
          AdminEmailPage.showNotification(error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    sendTestEmail: function(form) {
      const adminApiPath = AdminEmailPage.getData().adminApiPath;
      window.setFormBusy(form, true, form.querySelector('#test-email-btn').dataset.loadingText);

      fetch(adminApiPath + '/server/test/email', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' }
      })
        .then(function(response) {
          return response.json().then(function(data) {
            if (!response.ok) {
              throw new Error((data.error && data.error.message) || 'Failed to send test email');
            }
            AdminEmailPage.showTestResult('Test email sent successfully! Check your inbox.', 'success');
          });
        })
        .catch(function(error) {
          AdminEmailPage.showTestResult(error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    autodetectSMTP: function(form) {
      const adminApiPath = AdminEmailPage.getData().adminApiPath;
      window.setFormBusy(form, true, form.querySelector('#autodetect-btn').dataset.loadingText);

      fetch(adminApiPath + '/server/smtp/autodetect', { method: 'POST' })
        .then(function(response) {
          return response.json().then(function(data) {
            return { ok: response.ok, data: data };
          });
        })
        .then(function(result) {
          if (result.ok && result.data.detected) {
            AdminEmailPage.showNotification('SMTP server detected at ' + result.data.host, 'success');
            AdminEmailPage.loadSettings();
          } else {
            AdminEmailPage.showNotification('No SMTP server detected on local network', 'info');
          }
        })
        .catch(function(error) {
          AdminEmailPage.showNotification('Auto-detection failed', 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    showNotification: function(message, type) {
      const toastType = type === 'success' ? 'success' : type === 'error' ? 'error' : 'info';
      Toast.show(message, { type: toastType });
    },

    showTestResult: function(message, type) {
      const result = document.getElementById('test-result');
      result.className = 'alert alert-' + (type === 'success' ? 'success' : 'danger');
      result.textContent = message;
      result.hidden = false;

      setTimeout(function() {
        result.hidden = true;
      }, 5000);
    },

    init: function() {
      if (!document.getElementById('admin-email-data')) return;

      AdminEmailPage.loadSettings();
      AdminEmailPage.toggleSMTPFields();

      document.getElementById('smtp_enabled').addEventListener('change', AdminEmailPage.toggleSMTPFields);

      document.getElementById('smtp-form').addEventListener('submit', function(e) {
        if (e.submitter && e.submitter.id === 'test-email-btn') {
          e.preventDefault();
          AdminEmailPage.sendTestEmail(e.target);
          return;
        }
        if (e.submitter && e.submitter.id === 'autodetect-btn') {
          e.preventDefault();
          AdminEmailPage.autodetectSMTP(e.target);
          return;
        }
        e.preventDefault();
        AdminEmailPage.submitSMTPForm(e.target);
      });

    }
  };

  const AdminLogsPage = {
    dataPayload: null,
    logs: [],
    filteredLogs: [],
    autoRefreshInterval: null,

    getData: function() {
      if (!AdminLogsPage.dataPayload) {
        const el = document.getElementById('admin-logs-data');
        AdminLogsPage.dataPayload = JSON.parse(el.textContent);
      }
      return AdminLogsPage.dataPayload;
    },

    fetchLogs: function() {
      const adminApiPath = AdminLogsPage.getData().adminApiPath;
      const refreshBtn = document.getElementById('refreshBtn');
      const originalText = refreshBtn.innerHTML;
      refreshBtn.disabled = true;
      refreshBtn.innerHTML = '<span class="spinner" aria-hidden="true"></span> Loading...';

      const tailLines = document.getElementById('tailLines').value;

      fetch(adminApiPath + '/logs?tail=' + tailLines)
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to fetch logs');
          return response.json();
        })
        .then(function(data) {
          AdminLogsPage.logs = data.logs || [];
          AdminLogsPage.applyFilters();
          AdminLogsPage.updateStats();
        })
        .catch(function(error) {
          AdminLogsPage.showNoLogs('Error loading logs: ' + error.message);
        })
        .finally(function() {
          refreshBtn.disabled = false;
          refreshBtn.innerHTML = originalText;
        });
    },

    applyFilters: function() {
      const level = document.getElementById('logLevel').value;
      const source = document.getElementById('logSource').value;
      const search = document.getElementById('searchQuery').value.toLowerCase();

      AdminLogsPage.filteredLogs = AdminLogsPage.logs.filter(function(log) {
        if (level !== 'all' && log.level !== level) return false;
        if (source !== 'all' && log.source !== source) return false;
        if (search && !log.message.toLowerCase().includes(search)) return false;
        return true;
      });

      AdminLogsPage.renderLogs();
    },

    renderLogs: function() {
      const container = document.getElementById('logsContainer');

      if (AdminLogsPage.filteredLogs.length === 0) {
        AdminLogsPage.showNoLogs('No logs match the current filters');
        return;
      }

      const search = document.getElementById('searchQuery').value;
      let html = '';

      AdminLogsPage.filteredLogs.forEach(function(log) {
        let message = AdminLogsPage.escapeHtml(log.message);

        if (search) {
          const regex = new RegExp('(' + AdminLogsPage.escapeRegex(search) + ')', 'gi');
          message = message.replace(regex, '<span class="search-highlight">$1</span>');
        }

        const level = String(log.level || 'INFO');
        const safeLevel = ['TRACE', 'DEBUG', 'INFO', 'WARN', 'WARNING', 'ERROR', 'FATAL'].includes(level.toUpperCase()) ? level.toLowerCase() : 'info';
        html += '<div class="log-entry">' +
          '<span class="log-timestamp">' + AdminLogsPage.escapeHtml(log.timestamp) + '</span>' +
          '<span class="log-level log-level-' + safeLevel + '">' + AdminLogsPage.escapeHtml(level) + '</span>' +
          '<span class="log-message">' + message + '</span>' +
          '</div>';
      });

      container.innerHTML = html;
      container.scrollTop = container.scrollHeight;
    },

    showNoLogs: function(message) {
      const container = document.getElementById('logsContainer');
      const paragraph = document.createElement('p');
      paragraph.textContent = message;
      const emptyState = document.createElement('div');
      emptyState.className = 'no-logs';
      emptyState.appendChild(paragraph);
      container.replaceChildren(emptyState);
    },

    updateStats: function() {
      document.getElementById('totalEntries').textContent = AdminLogsPage.logs.length;
      document.getElementById('filteredEntries').textContent = AdminLogsPage.filteredLogs.length;

      const errorCount = AdminLogsPage.logs.filter(function(log) {
        return log.level === 'ERROR' || log.level === 'FATAL';
      }).length;
      const warnCount = AdminLogsPage.logs.filter(function(log) {
        return log.level === 'WARN';
      }).length;

      document.getElementById('errorCount').textContent = errorCount;
      document.getElementById('warnCount').textContent = warnCount;
    },

    downloadLogs: function() {
      const adminApiPath = AdminLogsPage.getData().adminApiPath;
      fetch(adminApiPath + '/logs/download')
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to download logs');
          return response.blob();
        })
        .then(function(blob) {
          const url = window.URL.createObjectURL(blob);
          const a = document.createElement('a');
          a.href = url;
          a.download = 'logs_' + new Date().toISOString().split('T')[0] + '.log';
          document.body.appendChild(a);
          a.click();
          document.body.removeChild(a);
          window.URL.revokeObjectURL(url);
        })
        .catch(function(error) {
          Toast.show('Error downloading logs: ' + error.message, 'error');
        });
    },

    clearLogs: function() {
      const adminApiPath = AdminLogsPage.getData().adminApiPath;
      showConfirm('Are you sure you want to clear all logs? This action cannot be undone.', 'Clear Logs')
        .then(function(confirmed) {
          if (!confirmed) return;

          fetch(adminApiPath + '/logs', { method: 'DELETE' })
            .then(function(response) {
              if (!response.ok) throw new Error('Failed to clear logs');
              AdminLogsPage.logs = [];
              AdminLogsPage.filteredLogs = [];
              AdminLogsPage.renderLogs();
              AdminLogsPage.updateStats();
              Toast.show('Logs cleared successfully', 'success');
            })
            .catch(function(error) {
              Toast.show('Error clearing logs: ' + error.message, 'error');
            });
        });
    },

    clearFilters: function() {
      document.getElementById('logLevel').value = 'all';
      document.getElementById('logSource').value = 'all';
      document.getElementById('searchQuery').value = '';
      AdminLogsPage.applyFilters();
    },

    toggleAutoRefresh: function() {
      const enabled = document.getElementById('autoRefresh').checked;

      if (enabled) {
        AdminLogsPage.autoRefreshInterval = setInterval(AdminLogsPage.fetchLogs, 5000);
      } else if (AdminLogsPage.autoRefreshInterval) {
        clearInterval(AdminLogsPage.autoRefreshInterval);
        AdminLogsPage.autoRefreshInterval = null;
      }
    },

    escapeHtml: function(text) {
      const div = document.createElement('div');
      div.textContent = text;
      return div.innerHTML;
    },

    escapeRegex: function(text) {
      return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    },

    init: function() {
      if (!document.getElementById('admin-logs-data')) return;

      document.getElementById('logLevel').addEventListener('change', AdminLogsPage.applyFilters);
      document.getElementById('logSource').addEventListener('change', AdminLogsPage.applyFilters);
      document.getElementById('searchQuery').addEventListener('input', AdminLogsPage.applyFilters);
      document.getElementById('tailLines').addEventListener('change', AdminLogsPage.fetchLogs);
      document.getElementById('refreshBtn').addEventListener('click', AdminLogsPage.fetchLogs);
      document.getElementById('downloadBtn').addEventListener('click', AdminLogsPage.downloadLogs);
      document.getElementById('clearLogsBtn').addEventListener('click', AdminLogsPage.clearLogs);
      document.getElementById('clearFilterBtn').addEventListener('click', AdminLogsPage.clearFilters);
      document.getElementById('autoRefresh').addEventListener('change', AdminLogsPage.toggleAutoRefresh);

      AdminLogsPage.fetchLogs();

      window.addEventListener('beforeunload', function() {
        if (AdminLogsPage.autoRefreshInterval) {
          clearInterval(AdminLogsPage.autoRefreshInterval);
        }
      });
    }
  };

  const AdminMetricsPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminMetricsPage.dataPayload) {
        AdminMetricsPage.dataPayload = JSON.parse(document.getElementById('admin-metrics-data').textContent);
      }
      return AdminMetricsPage.dataPayload;
    },

    switchTab: function(tab) {
      document.querySelectorAll('.admin-tab').forEach(function(candidate) {
        const selected = candidate === tab;
        candidate.setAttribute('aria-selected', String(selected));
        candidate.tabIndex = selected ? 0 : -1;
      });
      document.querySelectorAll('.admin-tab-content').forEach(function(panel) {
        panel.hidden = panel.id !== tab.dataset.tab;
      });
    },

    /**
     * Base path of the admin metrics API, derived from the rendered payload.
     */
    apiBase: function() {
      return AdminMetricsPage.getData().adminApiPath + '/metrics';
    },

    /**
     * Populate the live registry counters from the /stats endpoint.
     */
    loadStats: function() {
      fetch(AdminMetricsPage.apiBase() + '/stats')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          document.getElementById('totalMetrics').textContent = data.families || 0;
          document.getElementById('seriesMetrics').textContent = data.series || 0;
        })
        .catch(function() {
          AdminMetricsPage.showError(AdminMetricsPage.getData().msgLoadError);
        });
    },

    /**
     * Load the stored metrics settings into the form. Configured tokens come
     * back masked, so submitting the mask unchanged preserves the stored value.
     */
    loadSettings: function() {
      fetch(AdminMetricsPage.apiBase())
        .then(function(response) { return response.json(); })
        .then(function(data) {
          const tokens = data.tokens || {};

          document.getElementById('metricsEnabled').checked = !!data.enabled;
          document.getElementById('rootAliasEnabled').checked = !!data.rootAliasEnabled;
          document.getElementById('allowUnauthenticated').checked = !!data.allowUnauthenticated;
          document.getElementById('includeSystem').checked = !!data.includeSystem;
          document.getElementById('includeRuntime').checked = !!data.includeRuntime;
          document.getElementById('lokiMaxEntries').value = data.lokiMaxEntries || 0;
          document.getElementById('lokiMaxAge').value = data.lokiMaxAge || '';
          document.getElementById('tokenPrometheus').value = tokens.prometheus || '';
          document.getElementById('tokenGrafana').value = tokens.grafana || '';
          document.getElementById('tokenLoki').value = tokens.loki || '';

          AdminMetricsPage.renderIntegration(!!data.rootAliasEnabled);
        })
        .catch(function() {
          AdminMetricsPage.showError(AdminMetricsPage.getData().msgLoadError);
        });
    },

    /**
     * Show the scrape target using the host the admin is already browsing,
     * never a hardcoded loopback or placeholder address.
     */
    renderIntegration: function(rootAliasEnabled) {
      const path = rootAliasEnabled ? '/metrics' : AdminMetricsPage.getData().apiPath + '/server/metrics';
      const endpoint = window.location.origin + path;

      document.getElementById('metricsEndpointDisplay').textContent = endpoint;
      document.getElementById('scrapeConfigDisplay').textContent =
        'scrape_configs:\n' +
        '  - job_name: wthr\n' +
        '    metrics_path: ' + path + '\n' +
        '    scheme: ' + window.location.protocol.replace(':', '') + '\n' +
        '    static_configs:\n' +
        '      - targets: [' + window.location.host + ']';
    },

    /**
     * Render the live registry contents into the registered-metrics table.
     */
    loadRegistered: function() {
      fetch(AdminMetricsPage.apiBase() + '/list')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          const body = document.getElementById('registeredMetricsBody');
          const metrics = data.metrics || [];

          body.textContent = '';

          if (metrics.length === 0) {
            const row = document.createElement('tr');
            const cell = document.createElement('td');
            cell.colSpan = 4;
            cell.className = 'text-center text-muted p-3';
            cell.textContent = AdminMetricsPage.getData().registeredEmpty;
            row.appendChild(cell);
            body.appendChild(row);
            return;
          }

          metrics.forEach(function(metric) {
            const row = document.createElement('tr');
            [metric.name, metric.type, metric.series, metric.help].forEach(function(value) {
              const cell = document.createElement('td');
              cell.textContent = value === undefined || value === null ? '' : String(value);
              row.appendChild(cell);
            });
            body.appendChild(row);
          });
        })
        .catch(function() {
          AdminMetricsPage.showError(AdminMetricsPage.getData().msgLoadError);
        });
    },

    /**
     * Persist the metrics settings. Token fields left at their masked value
     * are sent back unchanged and the server keeps the stored secret.
     */
    saveConfig: function(e) {
      e.preventDefault();

      const form = e.target;
      const submitBtn = form.querySelector('button[type="submit"]');
      const savingLabel = submitBtn ? submitBtn.dataset.labelSaving : '';
      window.setFormBusy(form, true, savingLabel);

      const settings = {
        enabled: document.getElementById('metricsEnabled').checked,
        rootAliasEnabled: document.getElementById('rootAliasEnabled').checked,
        allowUnauthenticated: document.getElementById('allowUnauthenticated').checked,
        includeSystem: document.getElementById('includeSystem').checked,
        includeRuntime: document.getElementById('includeRuntime').checked,
        lokiMaxEntries: parseInt(document.getElementById('lokiMaxEntries').value, 10) || 0,
        lokiMaxAge: document.getElementById('lokiMaxAge').value,
        tokens: {
          prometheus: document.getElementById('tokenPrometheus').value,
          grafana: document.getElementById('tokenGrafana').value,
          loki: document.getElementById('tokenLoki').value
        }
      };

      fetch(AdminMetricsPage.apiBase(), {
        method: 'PATCH',
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': AdminMetricsPage.getData().csrfToken
        },
        body: JSON.stringify(settings)
      })
        .then(function(response) {
          if (!response.ok) throw new Error('save failed');
          AdminMetricsPage.showSuccess(form.dataset.msgSaved);
          AdminMetricsPage.loadSettings();
        })
        .catch(function() {
          AdminMetricsPage.showError(form.dataset.msgError);
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    /**
     * Verify the admin export endpoint responds, which exercises the same
     * gatherer the public exposition endpoint uses without needing a token.
     */
    testEndpoint: function(e) {
      const button = e.target;

      fetch(AdminMetricsPage.apiBase() + '/export')
        .then(function(response) {
          if (response.ok) {
            AdminMetricsPage.showSuccess(button.dataset.msgSuccess);
          } else {
            AdminMetricsPage.showError(button.dataset.msgError);
          }
        })
        .catch(function() {
          AdminMetricsPage.showError(button.dataset.msgError);
        });
    },

    /**
     * Fetch one export format into the preview pane.
     */
    exportFormat: function(format) {
      const query = format ? '?format=' + encodeURIComponent(format) : '';

      fetch(AdminMetricsPage.apiBase() + '/export' + query)
        .then(function(response) {
          if (!response.ok) throw new Error('export failed');
          return response.text();
        })
        .then(function(text) {
          document.getElementById('exportPreview').textContent = text;
        })
        .catch(function() {
          AdminMetricsPage.showError(AdminMetricsPage.getData().msgExportError);
        });
    },

    showSuccess: function(msg) {
      const alert = document.getElementById('successAlert');
      alert.textContent = msg;
      alert.hidden = false;
      setTimeout(function() { alert.hidden = true; }, 5000);
    },

    showError: function(msg) {
      const alert = document.getElementById('errorAlert');
      alert.textContent = msg;
      alert.hidden = false;
      setTimeout(function() { alert.hidden = true; }, 5000);
    },

    init: function() {
      if (!document.getElementById('admin-metrics-data')) return;

      document.querySelectorAll('.admin-tab').forEach(function(tab) {
        tab.addEventListener('click', function() { AdminMetricsPage.switchTab(tab); });
        tab.addEventListener('keydown', function(event) {
          const tabs = Array.from(document.querySelectorAll('.admin-tab'));
          const index = tabs.indexOf(tab);
          const rtl = getComputedStyle(tab.closest('.admin-tabs')).direction === 'rtl';
          let next = index;
          if (event.key === 'Home') next = 0;
          else if (event.key === 'End') next = tabs.length - 1;
          else if (event.key === 'ArrowRight') next = (index + (rtl ? -1 : 1) + tabs.length) % tabs.length;
          else if (event.key === 'ArrowLeft') next = (index + (rtl ? 1 : -1) + tabs.length) % tabs.length;
          else return;
          event.preventDefault();
          tabs[next].focus();
          AdminMetricsPage.switchTab(tabs[next]);
        });
      });

      document.getElementById('prometheusForm').addEventListener('submit', AdminMetricsPage.saveConfig);
      document.getElementById('testPrometheusBtn').addEventListener('click', AdminMetricsPage.testEndpoint);
      document.getElementById('exportPrometheusBtn').addEventListener('click', function() {
        AdminMetricsPage.exportFormat('');
      });
      document.getElementById('exportJsonBtn').addEventListener('click', function() {
        AdminMetricsPage.exportFormat('json');
      });
      document.getElementById('exportOpenMetricsBtn').addEventListener('click', function() {
        AdminMetricsPage.exportFormat('openmetrics');
      });

      AdminMetricsPage.loadStats();
      AdminMetricsPage.loadSettings();
      AdminMetricsPage.loadRegistered();
    }
  };

  const AdminNotificationsPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminNotificationsPage.dataPayload) {
        AdminNotificationsPage.dataPayload = JSON.parse(document.getElementById('admin-notifications-data').textContent);
      }
      return AdminNotificationsPage.dataPayload;
    },

    updateDurationLabel: function(type, value) {
      const label = type.charAt(0).toUpperCase() + type.slice(1);
      document.getElementById('adminDurationLabel' + label).textContent = value + 's';
    },

    loadPreferences: function() {
      fetch(AdminNotificationsPage.getData().adminApiPath + '/notifications/preferences')
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to load preferences');
          return response.json();
        })
        .then(function(prefs) {
          document.getElementById('adminEnableToast').checked = prefs.enable_toast !== false;
          document.getElementById('adminEnableBanner').checked = prefs.enable_banner !== false;
          document.getElementById('adminEnableCenter').checked = prefs.enable_center !== false;
          document.getElementById('adminEnableSound').checked = prefs.enable_sound === true;

          const successDuration = prefs.toast_duration_success || 5;
          const infoDuration = prefs.toast_duration_info || 5;
          const warningDuration = prefs.toast_duration_warning || 10;

          document.getElementById('adminToastDurationSuccess').value = successDuration;
          document.getElementById('adminToastDurationInfo').value = infoDuration;
          document.getElementById('adminToastDurationWarning').value = warningDuration;

          AdminNotificationsPage.updateDurationLabel('success', successDuration);
          AdminNotificationsPage.updateDurationLabel('info', infoDuration);
          AdminNotificationsPage.updateDurationLabel('warning', warningDuration);
        })
        .catch(function(error) {
          console.error('Failed to load admin notification preferences:', error);
        });
    },

    savePreferences: function(e) {
      if (e.submitter && e.submitter.name === 'reset') return;
      e.preventDefault();
      const form = e.target;

      const preferences = {
        enable_toast: document.getElementById('adminEnableToast').checked,
        enable_banner: document.getElementById('adminEnableBanner').checked,
        enable_center: document.getElementById('adminEnableCenter').checked,
        enable_sound: document.getElementById('adminEnableSound').checked,
        toast_duration_success: parseInt(document.getElementById('adminToastDurationSuccess').value),
        toast_duration_info: parseInt(document.getElementById('adminToastDurationInfo').value),
        toast_duration_warning: parseInt(document.getElementById('adminToastDurationWarning').value)
      };

      fetch(AdminNotificationsPage.getData().adminApiPath + '/notifications/preferences', {
        method: 'PATCH',
        headers: {
          'Content-Type': 'application/json'
        },
        body: JSON.stringify(preferences)
      })
        .then(function(response) {
          if (!response.ok) {
            return response.json().then(function(error) {
              throw new Error(error.error || 'Failed to update preferences');
            });
          }

          if (typeof notificationManager !== 'undefined') {
            notificationManager.preferences = preferences;
            notificationManager.showToast({
              type: 'success',
              title: 'Preferences Saved',
              message: 'Your notification preferences have been updated successfully.',
              display: 'toast'
            });
          } else {
            Toast.show('Notification preferences updated successfully!', 'success');
          }
        })
        .catch(function(error) {
          if (typeof notificationManager !== 'undefined') {
            notificationManager.showToast({
              type: 'error',
              title: 'Save Failed',
              message: 'Failed to update preferences: ' + error.message,
              display: 'toast'
            });
          } else {
            Toast.show('Failed to update preferences: ' + error.message, 'error');
          }
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    init: function() {
      if (!document.getElementById('admin-notifications-data')) return;

      document.getElementById('adminToastDurationSuccess').addEventListener('input', function() {
        AdminNotificationsPage.updateDurationLabel('success', this.value);
      });
      document.getElementById('adminToastDurationInfo').addEventListener('input', function() {
        AdminNotificationsPage.updateDurationLabel('info', this.value);
      });
      document.getElementById('adminToastDurationWarning').addEventListener('input', function() {
        AdminNotificationsPage.updateDurationLabel('warning', this.value);
      });

      document.getElementById('adminNotificationPreferencesForm').addEventListener('submit', AdminNotificationsPage.savePreferences);

      AdminNotificationsPage.loadPreferences();
    }
  };

  const AdminPasskeyLoginPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminPasskeyLoginPage.dataPayload) {
        AdminPasskeyLoginPage.dataPayload = JSON.parse(document.getElementById('admin-passkey-login-data').textContent);
      }
      return AdminPasskeyLoginPage.dataPayload;
    },

    bufferToBase64url: function(buffer) {
      const bytes = new Uint8Array(buffer);
      let binary = '';
      for (let i = 0; i < bytes.byteLength; i++) binary += String.fromCharCode(bytes[i]);
      return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
    },

    base64urlToBuffer: function(b64url) {
      const padded = (b64url + '==='.slice((b64url.length + 3) % 4))
        .replace(/-/g, '+').replace(/_/g, '/');
      const binary = atob(padded);
      const bytes = new Uint8Array(binary.length);
      for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
      return bytes.buffer;
    },

    normalizeOptions: function(options) {
      const pk = options.publicKey || options;
      pk.challenge = AdminPasskeyLoginPage.base64urlToBuffer(pk.challenge);
      if (Array.isArray(pk.allowCredentials)) {
        pk.allowCredentials = pk.allowCredentials.map(function(cred) {
          return Object.assign({}, cred, { id: AdminPasskeyLoginPage.base64urlToBuffer(cred.id) });
        });
      }
      return pk;
    },

    serializeAssertion: function(assertion, ceremonyToken) {
      return {
        ceremony_token: ceremonyToken,
        id: assertion.id,
        rawId: AdminPasskeyLoginPage.bufferToBase64url(assertion.rawId),
        type: assertion.type,
        response: {
          authenticatorData: AdminPasskeyLoginPage.bufferToBase64url(assertion.response.authenticatorData),
          clientDataJSON: AdminPasskeyLoginPage.bufferToBase64url(assertion.response.clientDataJSON),
          signature: AdminPasskeyLoginPage.bufferToBase64url(assertion.response.signature),
          userHandle: assertion.response.userHandle
            ? AdminPasskeyLoginPage.bufferToBase64url(assertion.response.userHandle)
            : null,
        },
      };
    },

    setStatus: function(msg, cls) {
      const box = document.getElementById('passkeyStatus');
      if (!box) return;
      box.className = 'status-box ' + cls;
      box.textContent = msg;
    },

    run: function() {
      const pendingToken = AdminPasskeyLoginPage.getData().pendingToken;
      const adminPath = AdminPasskeyLoginPage.getData().adminPath;

      if (!pendingToken) {
        AdminPasskeyLoginPage.setStatus('Session expired or invalid. Please log in again at /server/auth/login.', 'status-error');
        return;
      }
      if (!window.PublicKeyCredential || !navigator.credentials || !navigator.credentials.get) {
        AdminPasskeyLoginPage.setStatus('This browser does not support passkeys. Please use a modern browser.', 'status-error');
        return;
      }

      let challengeData;
      fetch('/api/v1/server/auth/admin/passkey/challenge', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ session_token: pendingToken }),
      })
        .then(function(challengeResp) {
          return challengeResp.json().then(function(data) {
            if (!challengeResp.ok || !data.ok) {
              throw new Error(data.error || 'Failed to start passkey authentication');
            }
            return data;
          });
        })
        .then(function(data) {
          challengeData = data;
          AdminPasskeyLoginPage.setStatus('Touch your security key or use your device passkey to continue…', 'status-info');
          return navigator.credentials.get({
            publicKey: AdminPasskeyLoginPage.normalizeOptions(challengeData.options),
          });
        })
        .then(function(credential) {
          if (!credential) {
            throw new Error('Passkey authentication was cancelled');
          }
          AdminPasskeyLoginPage.setStatus('Verifying credential…', 'status-info');
          const payload = AdminPasskeyLoginPage.serializeAssertion(credential, challengeData.ceremony_token);
          return fetch('/api/v1/server/auth/admin/passkey/verify', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload),
          });
        })
        .then(function(verifyResp) {
          return verifyResp.json().then(function(verifyData) {
            if (!verifyResp.ok || !verifyData.ok) {
              throw new Error(verifyData.error || 'Passkey verification failed');
            }
            AdminPasskeyLoginPage.setStatus('Authentication successful. Redirecting…', 'status-success');
            window.location.href = '/' + adminPath;
          });
        })
        .catch(function(err) {
          AdminPasskeyLoginPage.setStatus('Passkey authentication failed: ' + (err.message || String(err)) +
            ' Try again at /server/auth/login.', 'status-error');
        });
    },

    init: function() {
      if (!document.getElementById('admin-passkey-login-data')) return;
      AdminPasskeyLoginPage.run();
    }
  };

  const AdminSecurityPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminSecurityPage.dataPayload) {
        AdminSecurityPage.dataPayload = JSON.parse(document.getElementById('admin-security-data').textContent);
      }
      return AdminSecurityPage.dataPayload;
    },

    toggleCORSFields: function() {
      const enabled = document.getElementById('cors_enabled').checked;
      const fields = document.getElementById('cors-fields');
      fields.style.opacity = enabled ? '1' : '0.5';
      fields.style.pointerEvents = enabled ? 'auto' : 'none';
    },


    loadSettings: function() {
      const adminApiPath = AdminSecurityPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/settings/all')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (data.settings) {
            Object.entries(data.settings).forEach(function(entry) {
              const key = entry[0];
              const setting = entry[1];
              const input = document.querySelector('[name="' + key + '"]');
              if (input) {
                if (input.type === 'checkbox') {
                  input.checked = setting.value === 'true';
                } else {
                  input.value = setting.value || '';
                }
              }
            });
            AdminSecurityPage.toggleCORSFields();
          }
        })
        .catch(function(error) {
          console.error('Failed to load settings:', error);
          AdminSecurityPage.showNotification('Failed to load settings', 'error');
        });
    },

    saveFormSettings: function(form, successMessage) {
      const adminApiPath = AdminSecurityPage.getData().adminApiPath;
      const formData = new FormData(form);
      const settings = {};

      formData.forEach(function(value, key) {
        settings[key] = value;
      });

      form.querySelectorAll('input[type="checkbox"]').forEach(function(cb) {
        settings[cb.name] = cb.checked ? 'true' : 'false';
      });

      let responseOk = false;
      fetch(adminApiPath + '/server/settings/bulk', {
        method: 'PUT',
        headers: {
          'Content-Type': 'application/json',
        },
        body: JSON.stringify({ settings: settings })
      })
        .then(function(response) {
          responseOk = response.ok;
          return response.json();
        })
        .then(function(data) {
          if (responseOk) {
            AdminSecurityPage.showNotification(successMessage, 'success');
          } else {
            throw new Error((data.error && data.error.message) || 'Failed to save settings');
          }
        })
        .catch(function(error) {
          console.error('Save error:', error);
          AdminSecurityPage.showNotification(error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    showNotification: function(message, type) {
      Toast.show(message, { type: type === 'success' ? 'success' : 'error' });
    },

    pkBufToBase64url: function(buffer) {
      const bytes = new Uint8Array(buffer);
      let binary = '';
      bytes.forEach(function(b) { binary += String.fromCharCode(b); });
      return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
    },

    pkBase64urlToBuf: function(b64url) {
      const padded = (b64url + '==='.slice((b64url.length + 3) % 4))
        .replace(/-/g, '+').replace(/_/g, '/');
      const binary = atob(padded);
      const bytes = new Uint8Array(binary.length);
      for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
      return bytes.buffer;
    },

    pkNormalizeCreation: function(options) {
      const pk = options.publicKey || options;
      pk.challenge = AdminSecurityPage.pkBase64urlToBuf(pk.challenge);
      pk.user.id = AdminSecurityPage.pkBase64urlToBuf(pk.user.id);
      if (Array.isArray(pk.excludeCredentials)) {
        pk.excludeCredentials = pk.excludeCredentials.map(function(c) {
          return Object.assign({}, c, { id: AdminSecurityPage.pkBase64urlToBuf(c.id) });
        });
      }
      return pk;
    },

    pkSerializeCredential: function(cred, ceremonyToken) {
      return {
        ceremony_token: ceremonyToken,
        id: cred.id,
        rawId: AdminSecurityPage.pkBufToBase64url(cred.rawId),
        type: cred.type,
        response: {
          attestationObject: AdminSecurityPage.pkBufToBase64url(cred.response.attestationObject),
          clientDataJSON: AdminSecurityPage.pkBufToBase64url(cred.response.clientDataJSON),
          publicKey: cred.response.getPublicKey
            ? AdminSecurityPage.pkBufToBase64url(cred.response.getPublicKey())
            : undefined,
          authenticatorData: cred.response.getAuthenticatorData
            ? AdminSecurityPage.pkBufToBase64url(cred.response.getAuthenticatorData())
            : undefined,
        },
      };
    },

    pkSetOpStatus: function(msg, cls) {
      const el = document.getElementById('passkey-op-status');
      if (!el) return;
      el.hidden = false;
      el.className = 'alert ' + (cls || 'alert-info');
      el.textContent = msg;
    },

    escHtml: function(str) {
      return String(str)
        .replace(/&/g, '&amp;').replace(/</g, '&lt;')
        .replace(/>/g, '&gt;').replace(/"/g, '&quot;');
    },

    loadAdminPasskeys: function() {
      const adminApiPath = AdminSecurityPage.getData().adminApiPath;
      const statusEl = document.getElementById('passkeys-status');
      const listEl = document.getElementById('passkeys-list');
      const itemsEl = document.getElementById('passkeys-items');
      let respOk = false;
      fetch(adminApiPath + '/profile/security/passkeys')
        .then(function(resp) {
          respOk = resp.ok;
          return resp.json();
        })
        .then(function(data) {
          if (!respOk || !data.ok) throw new Error(data.error || 'Failed to load passkeys');

          const passkeys = data.passkeys || [];
          if (passkeys.length === 0) {
            statusEl.className = 'alert alert-info';
            statusEl.textContent = 'No passkeys registered yet. Add one below to enable passkey-based login.';
            listEl.hidden = true;
          } else {
            statusEl.className = 'alert alert-success';
            statusEl.textContent = passkeys.length + ' passkey' + (passkeys.length === 1 ? '' : 's') + ' registered.';
            itemsEl.innerHTML = passkeys.map(function(pk) {
              const name = pk.name || pk.Name || 'Unnamed';
              const createdAt = pk.created_at || pk.CreatedAt || '';
              const lastUsedAt = pk.last_used_at || pk.LastUsedAt;
              const id = pk.id || pk.ID;
              return '<div class="passkey-item">' +
                '<div>' +
                '<div class="passkey-item-name">' + AdminSecurityPage.escHtml(name) + '</div>' +
                '<div class="passkey-item-meta">' +
                'Added ' + AdminSecurityPage.escHtml(createdAt) +
                (lastUsedAt ? ' · Last used ' + AdminSecurityPage.escHtml(lastUsedAt) : '') +
                '</div>' +
                '</div>' +
                '<button type="button" class="btn btn-danger passkey-item-delete-btn" ' +
                'data-action="delete-admin-passkey" ' +
                'data-passkey-id="' + Utils.escapeAttr(id) + '" ' +
                'data-passkey-name="' + Utils.escapeAttr(name) + '" ' +
                'aria-label="Delete passkey ' + Utils.escapeAttr(name) + '"' +
                '>Delete</button>' +
                '</div>';
            }).join('');
            listEl.hidden = false;
          }
        })
        .catch(function(err) {
          statusEl.className = 'alert alert-error';
          statusEl.textContent = 'Failed to load passkeys: ' + err.message;
        });
    },

    registerAdminPasskey: function() {
      if (!window.PublicKeyCredential || !navigator.credentials || !navigator.credentials.create) {
        AdminSecurityPage.pkSetOpStatus('This browser does not support passkeys.', 'alert-error');
        return;
      }

      const adminApiPath = AdminSecurityPage.getData().adminApiPath;
      const name = document.getElementById('adminPasskeyName').value.trim();
      const password = document.getElementById('adminPasskeyPassword').value;
      if (!name || !password) {
        AdminSecurityPage.pkSetOpStatus('Passkey name and admin password are required.', 'alert-error');
        return;
      }

      const btn = document.getElementById('registerPasskeyBtn');
      btn.disabled = true;
      AdminSecurityPage.pkSetOpStatus('Starting passkey registration…', 'alert-info');

      let startData = null;
      let startResp = null;
      fetch(adminApiPath + '/profile/security/passkeys', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name: name, password: password }),
      })
        .then(function(resp) {
          startResp = resp;
          return resp.json();
        })
        .then(function(data) {
          startData = data;
          if (!startResp.ok || !startData.ok) {
            throw new Error(startData.error || 'Failed to start registration');
          }

          AdminSecurityPage.pkSetOpStatus('Touch your security key or use your device passkey prompt…', 'alert-info');

          return navigator.credentials.create({
            publicKey: AdminSecurityPage.pkNormalizeCreation(startData.options),
          });
        })
        .then(function(credential) {
          if (!credential) throw new Error('Passkey registration was cancelled');

          AdminSecurityPage.pkSetOpStatus('Completing registration…', 'alert-info');

          let finishResp = null;
          return fetch(adminApiPath + '/profile/security/passkeys', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(AdminSecurityPage.pkSerializeCredential(credential, startData.ceremony_token)),
          })
            .then(function(resp) {
              finishResp = resp;
              return resp.json();
            })
            .then(function(finishData) {
              if (!finishResp.ok || !finishData.ok) {
                throw new Error(finishData.error || 'Failed to complete registration');
              }

              AdminSecurityPage.pkSetOpStatus('Passkey registered successfully.', 'alert-success');
              document.getElementById('adminPasskeyName').value = '';
              document.getElementById('adminPasskeyPassword').value = '';
              AdminSecurityPage.loadAdminPasskeys();
            });
        })
        .catch(function(err) {
          AdminSecurityPage.pkSetOpStatus('Registration failed: ' + err.message, 'alert-error');
        })
        .finally(function() {
          btn.disabled = false;
        });
    },

    deleteAdminPasskey: function(passkeyID, name) {
      showConfirm('Delete passkey "' + name + '"? You will no longer be able to use it for login.').then(function(confirmed) {
        if (!confirmed) return;

        const adminApiPath = AdminSecurityPage.getData().adminApiPath;
        AdminSecurityPage.pkSetOpStatus('Deleting passkey…', 'alert-info');
        let respOk = false;
        fetch(adminApiPath + '/profile/security/passkeys/' + encodeURIComponent(passkeyID), {
          method: 'DELETE',
        })
          .then(function(resp) {
            respOk = resp.ok;
            return resp.json();
          })
          .then(function(data) {
            if (!respOk || !data.ok) throw new Error(data.error || 'Failed to delete passkey');

            AdminSecurityPage.pkSetOpStatus('Passkey deleted.', 'alert-success');
            AdminSecurityPage.loadAdminPasskeys();
          })
          .catch(function(err) {
            AdminSecurityPage.pkSetOpStatus('Delete failed: ' + err.message, 'alert-error');
          });
      });
    },

    init: function() {
      if (!document.getElementById('admin-security-data')) return;

      AdminSecurityPage.loadSettings();
      AdminSecurityPage.loadAdminPasskeys();

      document.getElementById('cors_enabled').addEventListener('change', AdminSecurityPage.toggleCORSFields);

      document.getElementById('headers-form').addEventListener('submit', function(e) {
        e.preventDefault();
        AdminSecurityPage.saveFormSettings(this, 'Security headers saved successfully');
      });

      document.getElementById('cors-form').addEventListener('submit', function(e) {
        e.preventDefault();
        AdminSecurityPage.saveFormSettings(this, 'CORS settings saved successfully');
      });

      document.getElementById('auth-form').addEventListener('submit', function(e) {
        e.preventDefault();
        AdminSecurityPage.saveFormSettings(this, 'Authentication settings saved successfully');
      });

      document.getElementById('registerPasskeyBtn').addEventListener('click', AdminSecurityPage.registerAdminPasskey);
    }
  };

  const AdminSslPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminSslPage.dataPayload) {
        AdminSslPage.dataPayload = JSON.parse(document.getElementById('admin-ssl-data').textContent);
      }
      return AdminSslPage.dataPayload;
    },

    message: function(key) {
      return AdminSslPage.getData().messages[key] || '';
    },

    api: function(path, options) {
      const data = AdminSslPage.getData();
      const settings = options || {};
      const headers = Object.assign({ 'Accept': 'application/json', 'X-CSRF-Token': data.csrfToken }, settings.headers || {});
      if (settings.body) headers['Content-Type'] = 'application/json';
      return fetch(data.adminApiPath + '/ssl' + path, Object.assign({}, settings, { headers: headers, credentials: 'same-origin' }));
    },

    failureText: function(body) {
      let text = (body && body.message) || AdminSslPage.message('request_failed');
      const variables = body && body.details && body.details.variables;
      if (variables && variables.length) {
        text += ' ' + AdminSslPage.message('check_variables') + ' ' + variables.join(', ');
      }
      return text;
    },

    loadCertStatus: function() {
      AdminSslPage.api('/status')
        .then(function(response) { return response.json(); })
        .then(AdminSslPage.renderCertStatus)
        .catch(function() {
          Toast.show(AdminSslPage.message('load_failed'), 'error');
        });
    },

    renderCertStatus: function(data) {
      const container = document.getElementById('certStatus');
      container.textContent = '';

      if (!data.certificate) {
        const empty = document.createElement('p');
        empty.className = 'text-center p-4 text-muted';
        empty.textContent = AdminSslPage.message('no_certificate');
        container.appendChild(empty);
        return;
      }

      const cert = data.certificate;
      const rows = [
        [AdminSslPage.message('subject'), cert.subject || '-'],
        [AdminSslPage.message('issuer'), cert.issuer || '-'],
        [AdminSslPage.message('valid_until'), new Date(cert.notAfter).toLocaleDateString()],
        [AdminSslPage.message('days_remaining'), String(cert.daysRemaining)]
      ];
      const grid = document.createElement('div');
      grid.className = 'info-grid';
      rows.forEach(function(row) {
        const line = document.createElement('div');
        line.className = 'info-row';
        const label = document.createElement('span');
        label.className = 'info-label';
        label.textContent = row[0];
        const value = document.createElement('span');
        value.className = 'info-value';
        value.textContent = row[1];
        line.appendChild(label);
        line.appendChild(value);
        grid.appendChild(line);
      });
      container.appendChild(grid);
    },

    submitLetsEncryptForm: function(e) {
      e.preventDefault();
      const form = e.target;
      window.setFormBusy(form, true);

      const body = {
        domain: document.getElementById('domain').value.trim(),
        email: document.getElementById('email').value.trim(),
        altNames: document.getElementById('altNames').value.split('\n').map(function(n) { return n.trim(); }).filter(Boolean),
        challengeType: document.getElementById('challengeType').value,
        staging: document.getElementById('staging').checked
      };

      AdminSslPage.api('/obtain', { method: 'POST', body: JSON.stringify(body) })
        .then(function(response) {
          return response.json().then(function(json) { return { ok: response.ok, json: json }; });
        })
        .then(function(result) {
          if (!result.ok) throw new Error(AdminSslPage.failureText(result.json));
          Toast.show(AdminSslPage.message('obtained'), 'success');
          AdminSslPage.loadCertStatus();
          AdminSslPage.loadDNS();
        })
        .catch(function(error) {
          Toast.show(error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    renewCert: function() {
      showConfirm(AdminSslPage.message('confirm_renew')).then(function(confirmed) {
        if (!confirmed) return;
        const renewBtn = document.getElementById('renewBtn');
        renewBtn.disabled = true;

        const body = {
          domain: document.getElementById('domain').value.trim(),
          challengeType: document.getElementById('challengeType').value,
          force: true
        };
        AdminSslPage.api('/renew', { method: 'POST', body: JSON.stringify(body) })
          .then(function(response) {
            return response.json().then(function(json) { return { ok: response.ok, json: json }; });
          })
          .then(function(result) {
            if (!result.ok) throw new Error(AdminSslPage.failureText(result.json));
            Toast.show(AdminSslPage.message('renewed'), 'success');
            AdminSslPage.loadCertStatus();
            AdminSslPage.loadDNS();
          })
          .catch(function(error) {
            Toast.show(error.message, 'error');
          })
          .finally(function() {
            renewBtn.disabled = false;
          });
      });
    },

    verifyCert: function() {
      AdminSslPage.api('/verify', { method: 'POST' })
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (data.valid) {
            Toast.show(AdminSslPage.message('valid'), 'success');
          } else {
            Toast.show(data.error || AdminSslPage.message('request_failed'), 'error');
          }
        })
        .catch(function() {
          Toast.show(AdminSslPage.message('request_failed'), 'error');
        });
    },

    addDNSVariable: function(name, stored) {
      const holder = document.getElementById('dnsVariables');
      const row = document.createElement('div');
      row.className = 'form-group dns-variable';

      const nameInput = document.createElement('input');
      nameInput.type = 'text';
      nameInput.className = 'form-input dns-variable-name';
      nameInput.value = name || '';
      nameInput.setAttribute('aria-label', AdminSslPage.dnsLabels.name);
      nameInput.setAttribute('placeholder', AdminSslPage.dnsLabels.name);
      nameInput.setAttribute('autocomplete', 'off');
      nameInput.setAttribute('spellcheck', 'false');

      const valueInput = document.createElement('input');
      valueInput.type = 'password';
      valueInput.className = 'form-input dns-variable-value';
      valueInput.value = '';
      valueInput.setAttribute('aria-label', AdminSslPage.dnsLabels.value);
      valueInput.setAttribute('placeholder', stored ? '********' : AdminSslPage.dnsLabels.value);
      valueInput.setAttribute('autocomplete', 'new-password');
      if (name) valueInput.name = 'credential[' + name + ']';

      row.appendChild(nameInput);
      row.appendChild(valueInput);
      holder.appendChild(row);
    },

    collectDNS: function() {
      const credentials = {};
      document.querySelectorAll('#dnsVariables .dns-variable').forEach(function(row) {
        const name = row.querySelector('.dns-variable-name').value.trim();
        const value = row.querySelector('.dns-variable-value').value;
        if (name && value !== '') credentials[name] = value;
      });
      return {
        credentials: credentials,
        clear: document.querySelector('#dnsForm [name="clear"]').checked,
        current_password: document.getElementById('dnsCurrentPassword').value
      };
    },

    loadDNS: function(warnings) {
      AdminSslPage.api('/dns-credentials')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          const select = document.getElementById('dnsProvider');
          select.value = data.provider || '';
          document.getElementById('dnsVariables').textContent = '';
          (data.variables || []).forEach(function(variable) {
            AdminSslPage.addDNSVariable(variable.name, variable.set);
          });
          document.getElementById('dnsValidated').textContent = warnings && warnings.length
            ? warnings.join(', ')
            : data.validated_at
            ? AdminSslPage.dnsLabels.validated + ' ' + new Date(data.validated_at).toLocaleString()
            : '';
        })
        .catch(function() {
          Toast.show(AdminSslPage.message('load_failed'), 'error');
        });
    },

    sendDNS: function(form, path, method, successToast) {
      window.setFormBusy(form, true);
      AdminSslPage.api(path, { method: method, body: JSON.stringify(AdminSslPage.collectDNS()) })
        .then(function(response) {
          return response.json().then(function(json) { return { ok: response.ok, json: json }; });
        })
        .then(function(result) {
          if (!result.ok) throw new Error(AdminSslPage.failureText(result.json));
          Toast.show(result.json.message || successToast || AdminSslPage.message('dns_saved'), 'success');
          document.getElementById('dnsCurrentPassword').value = '';
          document.querySelector('#dnsForm [name="clear"]').checked = false;
          AdminSslPage.loadDNS(result.json.warnings || []);
        })
        .catch(function(error) {
          Toast.show(error.message, 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    init: function() {
      if (!document.getElementById('admin-ssl-data')) return;

      AdminSslPage.dnsLabels = {
        name: document.getElementById('dnsVariableAdd').dataset.nameLabel || 'Variable',
        value: document.getElementById('dnsVariableAdd').dataset.valueLabel || 'Value',
        validated: document.getElementById('dnsValidated').dataset.label || ''
      };

      document.getElementById('letsEncryptForm').addEventListener('submit', AdminSslPage.submitLetsEncryptForm);
      document.getElementById('renewBtn').addEventListener('click', AdminSslPage.renewCert);
      document.getElementById('refreshBtn').addEventListener('click', AdminSslPage.loadCertStatus);
      document.getElementById('verifyBtn').addEventListener('click', AdminSslPage.verifyCert);
      document.getElementById('dnsVariableAdd').addEventListener('click', function() { AdminSslPage.addDNSVariable('', false); });
      document.getElementById('dnsForm').addEventListener('submit', function(e) {
        e.preventDefault();
        AdminSslPage.sendDNS(e.target, '/dns-credentials', 'PATCH', '');
      });

      AdminSslPage.loadCertStatus();
      AdminSslPage.loadDNS();
    }
  };

  const AdminSystemPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminSystemPage.dataPayload) {
        AdminSystemPage.dataPayload = JSON.parse(document.getElementById('admin-system-data').textContent);
      }
      return AdminSystemPage.dataPayload;
    },

    loadSystemInfo: function() {
      const adminApiPath = AdminSystemPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/stats')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (!data) return;

          document.getElementById('uptime').textContent = AdminSystemPage.formatUptime(data.uptime_seconds || 0);
          document.getElementById('version').textContent = data.version || 'dev';
          document.getElementById('build-date').textContent = data.build_date || 'unknown';

          document.getElementById('os').textContent = data.os || '-';
          document.getElementById('arch').textContent = data.arch || '-';
          document.getElementById('go-version').textContent = data.go_version || '-';
          document.getElementById('hostname').textContent = data.hostname || '-';
          document.getElementById('working-dir').textContent = data.working_dir || '-';
          document.getElementById('pid').textContent = data.pid || '-';

          document.getElementById('mode').textContent = data.mode || 'production';
          document.getElementById('debug').textContent = data.debug ? 'Yes' : 'No';
        })
        .catch(function(error) {
          console.error('Failed to load system info:', error);
        });
    },

    loadResourceUsage: function() {
      const adminApiPath = AdminSystemPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/stats')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (!data.memory) return;

          document.getElementById('memory-alloc').textContent = AdminSystemPage.formatBytes(data.memory.alloc || 0);
          document.getElementById('memory-sys').textContent = AdminSystemPage.formatBytes(data.memory.sys || 0);
          document.getElementById('goroutines').textContent = data.goroutines || '0';
          document.getElementById('gc-runs').textContent = data.memory.num_gc || '0';
        })
        .catch(function(error) {
          console.error('Failed to load resource usage:', error);
        });
    },

    loadNetworkInfo: function() {
      const adminApiPath = AdminSystemPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/stats')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          document.getElementById('http-port').textContent = data.http_port || '-';
          document.getElementById('https-port').textContent = data.https_port || '-';
          document.getElementById('https-enabled').textContent = data.https_enabled ? 'Yes' : 'No';
          document.getElementById('server-url').textContent = data.server_url || window.location.origin;

          if (data.tor) {
            document.getElementById('tor-status').innerHTML = data.tor.enabled ?
              '<span class="badge badge-success">✅ Running</span>' :
              '<span class="badge badge-secondary">⚪ Disabled</span>';
            document.getElementById('onion-address').textContent = data.tor.address || 'Not configured';
          }
        })
        .catch(function(error) {
          console.error('Failed to load network info:', error);
        });
    },

    loadSettings: function() {
      const adminApiPath = AdminSystemPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/settings/all')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (!data.settings) return;

          document.getElementById('data-dir').textContent = (data.settings['server.data_dir'] && data.settings['server.data_dir'].value) || '-';
          document.getElementById('config-dir').textContent = (data.settings['server.config_dir'] && data.settings['server.config_dir'].value) || '-';
          document.getElementById('log-dir').textContent = (data.settings['server.log_dir'] && data.settings['server.log_dir'].value) || '-';
          document.getElementById('timezone').textContent = (data.settings['server.timezone'] && data.settings['server.timezone'].value) || '-';
        })
        .catch(function(error) {
          console.error('Failed to load settings:', error);
        });
    },

    triggerGC: function() {
      fetch('/debug/gc', { method: 'POST' })
        .then(function(response) {
          if (!response.ok) throw new Error('GC trigger failed');

          AdminSystemPage.showActionResult('✅ Garbage collection completed', 'success');
          setTimeout(AdminSystemPage.loadResourceUsage, 1000);
        })
        .catch(function(error) {
          AdminSystemPage.showActionResult('❌ Failed to trigger GC: ' + error.message, 'error');
        });
    },

    reloadConfig: function() {
      const adminApiPath = AdminSystemPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/reload', { method: 'POST' })
        .then(function(response) {
          return response.json().then(function(data) {
            if (!response.ok) throw new Error((data.error && data.error.message) || 'Reload failed');

            AdminSystemPage.showActionResult('✅ Configuration reloaded successfully', 'success');
          });
        })
        .catch(function(error) {
          AdminSystemPage.showActionResult('❌ ' + error.message, 'error');
        });
    },

    viewAllRoutes: function() {
      window.open('/debug/routes', '_blank');
    },

    exportSystemInfo: function() {
      const adminApiPath = AdminSystemPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/stats')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
          const url = URL.createObjectURL(blob);
          const a = document.createElement('a');
          a.href = url;
          a.download = 'system-info-' + new Date().toISOString().split('T')[0] + '.json';
          document.body.appendChild(a);
          a.click();
          document.body.removeChild(a);
          URL.revokeObjectURL(url);
          AdminSystemPage.showActionResult('✅ System info exported', 'success');
        })
        .catch(function(error) {
          AdminSystemPage.showActionResult('❌ Export failed: ' + error.message, 'error');
        });
    },

    refreshSystemInfo: function() {
      AdminSystemPage.loadSystemInfo();
      AdminSystemPage.loadNetworkInfo();
      AdminSystemPage.loadSettings();
    },

    refreshResourceUsage: function() {
      AdminSystemPage.loadResourceUsage();
    },

    showActionResult: function(message, type) {
      const result = document.getElementById('action-result');
      result.className = 'alert alert-' + (type === 'success' ? 'success' : 'danger');
      result.textContent = message;
      result.hidden = false;

      setTimeout(function() {
        result.hidden = true;
      }, 5000);
    },

    formatUptime: function(seconds) {
      const days = Math.floor(seconds / 86400);
      const hours = Math.floor((seconds % 86400) / 3600);
      const minutes = Math.floor((seconds % 3600) / 60);

      if (days > 0) {
        return days + 'd ' + hours + 'h ' + minutes + 'm';
      } else if (hours > 0) {
        return hours + 'h ' + minutes + 'm';
      } else {
        return minutes + 'm';
      }
    },

    formatBytes: function(bytes) {
      if (bytes === 0) return '0 B';
      const k = 1024;
      const sizes = ['B', 'KB', 'MB', 'GB'];
      const i = Math.floor(Math.log(bytes) / Math.log(k));
      return Math.round(bytes / Math.pow(k, i) * 100) / 100 + ' ' + sizes[i];
    },

    init: function() {
      if (!document.getElementById('admin-system-data')) return;

      AdminSystemPage.loadSystemInfo();
      AdminSystemPage.loadResourceUsage();
      AdminSystemPage.loadNetworkInfo();
      AdminSystemPage.loadSettings();

      setInterval(AdminSystemPage.loadResourceUsage, 30000);
    }
  };

  const AddLocationPage = {
    dataPayload: null,
    searchTimeout: null,
    selectedLocation: null,
    searchResults: [],

    getData: function() {
      if (!AddLocationPage.dataPayload) {
        const el = document.getElementById('add-location-data');
        AddLocationPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '' };
      }
      return AddLocationPage.dataPayload;
    },

    escHtml: function(str) {
      const div = document.createElement('div');
      div.textContent = str;
      return div.innerHTML;
    },

    switchTab: function(tabName, btn) {
      document.querySelectorAll('#add-location-tabs .tab-content').forEach(function(tab) {
        tab.hidden = true;
      });
      document.querySelectorAll('#add-location-tabs .tab').forEach(function(tabBtn) {
        tabBtn.setAttribute('aria-selected', 'false');
      });
      const target = document.getElementById(tabName + '-tab');
      if (target) target.hidden = false;
      if (btn) btn.setAttribute('aria-selected', 'true');
      AddLocationPage.resetForm();
    },

    searchCities: function(query) {
      clearTimeout(AddLocationPage.searchTimeout);

      if (query.length < 2) {
        document.getElementById('searchResults').hidden = true;
        return;
      }

      AddLocationPage.searchTimeout = setTimeout(function() {
        fetch(AddLocationPage.getData().apiPath + '/locations/search?q=' + encodeURIComponent(query))
          .then(function(response) { return response.json(); })
          .then(function(results) { AddLocationPage.displaySearchResults(results); })
          .catch(function(error) { console.error('Search failed:', error); });
      }, 300);
    },

    displaySearchResults: function(results) {
      const container = document.getElementById('searchResults');
      const validResults = Array.isArray(results) ? results.filter(function(result) {
        return result && typeof result.name === 'string' && typeof result.country === 'string' &&
          Number.isFinite(result.latitude) && Number.isFinite(result.longitude);
      }) : [];
      AddLocationPage.searchResults = validResults;

      if (validResults.length === 0) {
        container.innerHTML = '<div class="result-item">' + Utils.escapeHtml(Locale.t('add.location_search_no_results', 'No locations found.')) + '</div>';
        container.hidden = false;
        return;
      }

      container.innerHTML = validResults.map(function(result, index) {
        return '<div class="result-item" data-action="add-location-select-result" data-index="' + index + '">' +
          '<div class="result-city">' + AddLocationPage.escHtml(result.name) + '</div>' +
          '<div class="result-details">' +
          (typeof result.admin1 === 'string' && result.admin1 ? AddLocationPage.escHtml(result.admin1) + ', ' : '') + AddLocationPage.escHtml(result.country) +
          '<span class="add-location-result-opacity">• ' + result.latitude.toFixed(4) + ', ' + result.longitude.toFixed(4) + '</span>' +
          '</div>' +
          '</div>';
      }).join('');

      container.hidden = false;
    },

    selectSearchResult: function(index) {
      const result = AddLocationPage.searchResults[index];
      if (result) AddLocationPage.selectLocation(result);
    },

    selectLocation: function(location) {
      AddLocationPage.selectedLocation = location;
      document.getElementById('searchResults').hidden = true;

      document.getElementById('name').value = location.name;
      document.getElementById('displayCity').value = location.name + ', ' + (location.admin1 ? location.admin1 + ', ' : '') + location.country;
      document.getElementById('displayCoords').value = location.latitude.toFixed(6) + ', ' + location.longitude.toFixed(6);
      document.getElementById('latitude').value = location.latitude;
      document.getElementById('longitude').value = location.longitude;
      document.getElementById('timezone').value = location.timezone || '';

      document.getElementById('locationForm').hidden = false;
      AddLocationPage.showMessage('Location selected! Adjust the name if needed and click Save.', 'success');
    },

    lookupZipCode: function() {
      const zipCode = document.getElementById('zipCode').value.trim();

      if (!zipCode) {
        AddLocationPage.showMessage('Please enter a ZIP or postal code', 'error');
        return;
      }

      Loading.show('#zip-tab');

      fetch(AddLocationPage.getData().apiPath + '/locations/lookup/zip/' + encodeURIComponent(zipCode))
        .then(function(response) {
          return response.json().then(function(location) { return { ok: response.ok, location: location }; });
        })
        .then(function(result) {
          if (result.ok) {
            AddLocationPage.selectLocation(result.location);
          } else {
            AddLocationPage.showMessage(result.location.error || 'ZIP code not found', 'error');
          }
        })
        .catch(function() {
          AddLocationPage.showMessage('Failed to look up ZIP code', 'error');
        })
        .finally(function() {
          Loading.hide('#zip-tab');
        });
    },

    lookupCoordinates: function() {
      const lat = parseFloat(document.getElementById('manualLat').value);
      const lon = parseFloat(document.getElementById('manualLon').value);

      if (isNaN(lat) || isNaN(lon)) {
        AddLocationPage.showMessage('Please enter valid coordinates', 'error');
        return;
      }

      Loading.show('#coords-tab');

      fetch(AddLocationPage.getData().apiPath + '/locations/lookup/coords?lat=' + lat + '&lon=' + lon)
        .then(function(response) {
          return response.json().then(function(location) { return { ok: response.ok, location: location }; });
        })
        .then(function(result) {
          if (result.ok) {
            AddLocationPage.selectLocation(result.location);
          } else {
            AddLocationPage.showMessage(result.location.error || 'Location not found', 'error');
          }
        })
        .catch(function() {
          AddLocationPage.showMessage('Failed to look up coordinates', 'error');
        })
        .finally(function() {
          Loading.hide('#coords-tab');
        });
    },

    useCurrentLocation: function() {
      if (!navigator.geolocation) {
        AddLocationPage.showMessage('Geolocation is not supported by your browser', 'error');
        return;
      }

      AddLocationPage.showMessage('Getting your location...', 'info');

      navigator.geolocation.getCurrentPosition(
        function(position) {
          const lat = position.coords.latitude;
          const lon = position.coords.longitude;

          fetch(AddLocationPage.getData().apiPath + '/locations/lookup/coords?lat=' + lat + '&lon=' + lon)
            .then(function(response) {
              return response.json().then(function(location) { return { ok: response.ok, location: location }; });
            })
            .then(function(result) {
              if (result.ok) {
                AddLocationPage.selectLocation(result.location);
              } else {
                AddLocationPage.showMessage('Could not identify your location', 'error');
              }
            })
            .catch(function() {
              AddLocationPage.showMessage('Failed to look up your location', 'error');
            });
        },
        function(error) {
          AddLocationPage.showMessage('Unable to get your location: ' + error.message, 'error');
        }
      );
    },

    resetForm: function() {
      document.getElementById('locationForm').hidden = true;
      document.getElementById('searchResults').hidden = true;
      document.getElementById('citySearch').value = '';
      document.getElementById('zipCode').value = '';
      document.getElementById('manualLat').value = '';
      document.getElementById('manualLon').value = '';
      AddLocationPage.selectedLocation = null;
      AddLocationPage.clearMessage();
    },

    handleSubmit: function(e) {
      e.preventDefault();
      const form = e.target;

      const data = {
        name: document.getElementById('name').value,
        latitude: parseFloat(document.getElementById('latitude').value),
        longitude: parseFloat(document.getElementById('longitude').value),
        timezone: document.getElementById('timezone').value || ''
      };

      fetch(AddLocationPage.getData().apiPath + '/users/locations', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(data)
      })
        .then(function(response) {
          if (response.ok) {
            Toast.success('Location saved successfully!');
            setTimeout(function() {
              window.location.href = '/users/dashboard';
            }, 1500);
            return;
          }
          return response.json().then(function(error) {
            AddLocationPage.showMessage(error.error || 'Failed to save location', 'error');
          });
        })
        .catch(function() {
          AddLocationPage.showMessage('Error saving location', 'error');
        })
        .finally(function() {
          window.setFormBusy(form, false);
        });
    },

    showMessage: function(message, type) {
      AddLocationPage.clearMessage();
      Alert.create(message, {
        type: type,
        container: '#message'
      });
    },

    clearMessage: function() {
      const msgEl = document.getElementById('message');
      if (msgEl) {
        msgEl.innerHTML = '';
      }
    },

    init: function() {
      const form = document.getElementById('locationForm');
      if (!form) return;

      const citySearch = document.getElementById('citySearch');
      if (citySearch) {
        citySearch.addEventListener('input', function() {
          AddLocationPage.searchCities(this.value);
        });
      }

      form.addEventListener('submit', function(e) {
        AddLocationPage.handleSubmit(e);
      });
    }
  };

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

  const EarthquakeDetailPage = {
    getData: function() {
      const el = document.getElementById('map');
      if (!el) return null;
      return {
        latitude: Number(el.dataset.latitude),
        longitude: Number(el.dataset.longitude),
        magnitude: Number(el.dataset.magnitude),
        place: el.dataset.place,
        time: el.dataset.time,
        depth: Number(el.dataset.depth),
        tsunami: Number(el.dataset.tsunami)
      };
    },

    init: function() {
      const mapEl = document.getElementById('map');
      const data = EarthquakeDetailPage.getData();
      if (!mapEl || !data || !('latitude' in mapEl.dataset)) return;
      EarthquakeDetailPage.map = createEarthquakeMap(mapEl, {
        latitude: data.latitude,
        longitude: data.longitude,
        zoom: 8,
        markers: [{
          latitude: data.latitude,
          longitude: data.longitude,
          magnitude: data.magnitude,
          place: data.place,
          time: data.time,
          depth: data.depth,
          tsunami: data.tsunami === 1,
          label: 'M ' + data.magnitude.toFixed(1) + ', ' + data.place
        }]
      });
    }
  };

  const EarthquakePage = {
    map: null,

    getData: function() {
      const el = document.getElementById('earthquake-page-data');
      return el ? JSON.parse(el.textContent) : null;
    },

    autoFillClosestLocation: function(data) {
      if (data.hasLocation || data.earthquakes.length === 0) return;
      let closest = data.earthquakes[0];
      let minDist = Number.MAX_VALUE;
      data.earthquakes.forEach(function(eq) {
        const dist = Math.sqrt(Math.pow(eq.lat - data.centerLat, 2) + Math.pow(eq.lng - data.centerLon, 2));
        if (dist < minDist) {
          minDist = dist;
          closest = eq;
        }
      });
      const match = closest.place.match(/(?:of|near)\s+([^,]+(?:,\s*[^,]+)?)/i);
      const locationName = match ? match[1].trim() : closest.place;
      const input = document.getElementById('eq-location-input');
      if (input) input.placeholder = '🔍 ' + locationName + ' (closest)';
    },

    focusEarthquake: function(lat, lng) {
      if (EarthquakePage.map) EarthquakePage.map.setView(lat, lng, 8);
    },

    init: function() {
      const mapEl = document.getElementById('map');
      const data = EarthquakePage.getData();
      if (!mapEl || !data) return;
      EarthquakePage.autoFillClosestLocation(data);
      EarthquakePage.map = createEarthquakeMap(mapEl, {
        latitude: data.centerLat,
        longitude: data.centerLon,
        zoom: data.hasLocation ? 6 : 2,
        markers: data.earthquakes.map(function(eq) {
          return {
            latitude: eq.lat,
            longitude: eq.lng,
            magnitude: eq.mag,
            place: eq.place,
            time: eq.time,
            depth: eq.depth,
            tsunami: Boolean(eq.tsunami),
            url: eq.url,
            label: 'M ' + eq.mag.toFixed(1) + ', ' + eq.place
          };
        })
      });
    }
  };

  const EditLocationPage = {
    dataPayload: null,

    getData: function() {
      if (!EditLocationPage.dataPayload) {
        const el = document.getElementById('edit-location-data');
        EditLocationPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '', locationId: 0 };
      }
      return EditLocationPage.dataPayload;
    },

    showMessage: function(text, type) {
      const messageDiv = document.getElementById('message');
      if (!messageDiv) return;
      messageDiv.className = type === 'error' ? 'error-message edit-error-message' : 'success-message edit-error-message';
      messageDiv.textContent = text;
      messageDiv.setAttribute('role', 'alert');
      messageDiv.setAttribute('aria-live', type === 'error' ? 'assertive' : 'polite');
    },

    handleSubmit: function(e) {
      e.preventDefault();
      const form = e.target;

      const data = EditLocationPage.getData();
      const body = {
        name: document.getElementById('name').value,
        latitude: parseFloat(document.getElementById('latitude').value),
        longitude: parseFloat(document.getElementById('longitude').value),
        timezone: document.getElementById('timezone').value || '',
        alerts_enabled: document.getElementById('alerts_enabled').checked
      };

      fetch(data.apiPath + '/users/locations/' + data.locationId, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body)
      }).then(function(response) {
        if (response.ok) {
          EditLocationPage.showMessage('Location updated successfully! Redirecting...', 'success');
          setTimeout(function() {
            window.location.href = '/users/dashboard';
          }, 1500);
        } else {
          response.json().then(function(error) {
            EditLocationPage.showMessage(error.error || 'Failed to update location', 'error');
          });
        }
      }).catch(function(error) {
        EditLocationPage.showMessage('Network error: ' + error.message, 'error');
      }).finally(function() {
        window.setFormBusy(form, false);
      });
    },

    handleDelete: function() {
      if (!showConfirm('Are you sure you want to delete this location? This cannot be undone.')) {
        return;
      }

      const data = EditLocationPage.getData();

      fetch(data.apiPath + '/users/locations/' + data.locationId, {
        method: 'DELETE'
      }).then(function(response) {
        if (response.ok) {
          EditLocationPage.showMessage('Location deleted successfully! Redirecting...', 'success');
          setTimeout(function() {
            window.location.href = '/users/dashboard';
          }, 1500);
        } else {
          response.json().then(function(error) {
            EditLocationPage.showMessage(error.error || 'Failed to delete location', 'error');
          });
        }
      }).catch(function(error) {
        EditLocationPage.showMessage('Network error: ' + error.message, 'error');
      });
    },

    init: function() {
      const form = document.getElementById('locationForm');
      if (!form) return;
      form.addEventListener('submit', EditLocationPage.handleSubmit);
    }
  };

  const SecurityPage = {
    dataPayload: null,
    setup2FASecret: '',
    recoveryKeysList: [],
    recoveryReturnFocus: null,

    getData: function() {
      if (!SecurityPage.dataPayload) {
        const el = document.getElementById('security-data');
        SecurityPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '', twoFactorEnabled: false };
      }
      return SecurityPage.dataPayload;
    },

    enable2FA: async function() {
      window.location.assign('/users/security/2fa');
    },

    nextSetupStep: function() {
      document.getElementById('setupStep1').hidden = true;
      document.getElementById('setupStep2').hidden = false;
      document.getElementById('verificationCode').focus();
    },

    prevSetupStep: function() {
      document.getElementById('setupStep2').hidden = true;
      document.getElementById('setupStep1').hidden = false;
    },

    displayRecoveryKeys: function(keys) {
      const container = document.getElementById('user-recovery-keys-list');
      const section = document.getElementById('user-recovery-keys-result');
      if (!container || !section || !Array.isArray(keys) || keys.length === 0) return;
      const keyElements = keys.map(function(key) {
        const item = document.createElement('li');
        const code = document.createElement('code');
        code.className = 'api-token';
        code.textContent = key;
        item.appendChild(code);
        return item;
      });
      container.replaceChildren(...keyElements);
      section.hidden = false;
      const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      section.scrollIntoView({ behavior: reduceMotion ? 'auto' : 'smooth', block: 'center' });
      section.focus({ preventScroll: true });
    },

    downloadRecoveryKeys: function() {
      const section = document.getElementById('user-recovery-keys-result');
      if (!section || SecurityPage.recoveryKeysList.length === 0) return;
      const text = section.dataset.downloadTitle + '\n\n' +
        section.dataset.downloadMessage + '\n\n' +
        SecurityPage.recoveryKeysList.join('\n');

      const blob = new Blob([text], { type: 'text/plain' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = 'recovery-keys.txt';
      a.click();
      window.setTimeout(function() { URL.revokeObjectURL(url); }, 1000);
    },

    closeRecoveryKeys: function() {
      const section = document.getElementById('user-recovery-keys-result');
      const container = document.getElementById('user-recovery-keys-list');
      if (section) section.hidden = true;
      if (container) container.replaceChildren();
      SecurityPage.recoveryKeysList = [];
      if (SecurityPage.recoveryReturnFocus && SecurityPage.recoveryReturnFocus.isConnected) {
        SecurityPage.recoveryReturnFocus.focus();
      }
      SecurityPage.recoveryReturnFocus = null;
    },

    finishSetup: function() {
      SecurityPage.closeSetupModal();
      Toast.success('Two-factor authentication enabled successfully!');
      setTimeout(() => window.location.reload(), 1000);
    },

    closeSetupModal: function() {
      Modal.close('setup2FAModal');
      document.getElementById('verificationCode').value = '';
      SecurityPage.setup2FASecret = '';
      SecurityPage.recoveryKeysList = [];
    },

    disable2FA: function() {
      Modal.open('disable2FAModal');
    },

    closeDisableModal: function() {
      Modal.close('disable2FAModal');
      document.getElementById('disablePassword').value = '';
      document.getElementById('disableTOTP').value = '';
      document.getElementById('disableRecovery').value = '';
    },

    regenerateRecoveryKeys: async function(trigger) {
      const passwordPrompt = trigger && trigger.dataset.passwordPrompt || 'Current password';
      const totpPrompt = trigger && trigger.dataset.totpPrompt || 'Verification code';
      const regenerateTitle = trigger && trigger.dataset.regenerateTitle || 'Regenerate recovery keys';
      const currentPassword = await showPrompt(passwordPrompt, '', passwordPrompt, 'password');
      if (!currentPassword) return;
      let totpCode = '';
      if (SecurityPage.getData().twoFactorEnabled) {
        totpCode = await showPrompt(totpPrompt, '', regenerateTitle);
        if (!totpCode) return;
      }

      try {
        const response = await fetch(SecurityPage.getData().apiPath + '/users/security/recovery/regenerate', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ current_password: currentPassword, totp_code: totpCode })
        });

        if (!response.ok) {
          const error = await response.json();
          throw new Error(error.error || 'Failed to regenerate recovery keys');
        }

        const data = await response.json();
        SecurityPage.recoveryKeysList = data.recovery_keys;
        SecurityPage.recoveryReturnFocus = trigger;
        SecurityPage.displayRecoveryKeys(SecurityPage.recoveryKeysList);
      } catch (error) {
        Toast.error('Failed to regenerate recovery keys: ' + error.message);
      }
    },

    init: function() {
      if (!document.getElementById('security-data')) return;
      document.querySelectorAll('[data-security-js-only]').forEach(function(element) {
        element.hidden = false;
      });

      const disableForm = document.getElementById('disable2FAForm');
      if (disableForm) {
        const totpInput = document.getElementById('disableTOTP');
        const recoveryInput = document.getElementById('disableRecovery');
        [totpInput, recoveryInput].forEach(function(input) {
          input.addEventListener('input', function() {
            input.setCustomValidity('');
          });
        });
        disableForm.addEventListener('submit', async function(e) {
          e.preventDefault();

          const currentPassword = document.getElementById('disablePassword').value;
          const totpCode = totpInput.value.trim();
          const recoveryKey = recoveryInput.value.trim();
          if ((totpCode === '') === (recoveryKey === '')) {
            const proofInput = totpCode === '' ? totpInput : recoveryInput;
            proofInput.setCustomValidity(disableForm.dataset.secondFactorChoice);
            proofInput.reportValidity();
            proofInput.focus();
            window.setFormBusy(disableForm, false);
            return;
          }

          try {
            const response = await fetch(SecurityPage.getData().apiPath + '/users/security/2fa/disable', {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ current_password: currentPassword, totp_code: totpCode, recovery_key: recoveryKey })
            });

            if (!response.ok) {
              const error = await response.json();
              throw new Error(error.error || 'Failed to disable 2FA');
            }

            Toast.success('Two-factor authentication disabled');
            setTimeout(() => window.location.reload(), 1000);
          } catch (error) {
            Toast.error('Failed to disable 2FA: ' + error.message);
          } finally {
            document.getElementById('disablePassword').value = '';
            document.getElementById('disableTOTP').value = '';
            document.getElementById('disableRecovery').value = '';
            window.setFormBusy(disableForm, false);
          }
        });
      }
      document.querySelectorAll('[data-action="download-recovery-keys"]').forEach(function(button) {
        button.addEventListener('click', SecurityPage.downloadRecoveryKeys);
      });
      document.querySelectorAll('[data-action="close-recovery-keys"]').forEach(function(button) {
        button.addEventListener('click', function() { SecurityPage.closeRecoveryKeys(); });
      });
    }
  };

  const SettingsTokensPage = {
    dataPayload: null,

    getData: function() {
      if (!SettingsTokensPage.dataPayload) {
        const el = document.getElementById('settings-tokens-data');
        SettingsTokensPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '' };
      }
      return SettingsTokensPage.dataPayload;
    },

    showNewModal: function() {
      Modal.open('newTokenModal');
    },

    closeNewModal: function() {
      Modal.close('newTokenModal');
      document.getElementById('newTokenForm').reset();
    },

    closeCreatedModal: function() {
      Modal.close('tokenCreatedModal');
      window.location.reload();
    },

    copyCreatedToken: function() {
      const tokenInput = document.getElementById('createdToken');
      tokenInput.select();
      document.execCommand('copy');
      Toast.success('Token copied to clipboard');
    },

    revokeToken: async function(tokenId) {
      if (!await showConfirm('Are you sure you want to revoke this token? This action cannot be undone.', 'Revoke Token')) {
        return;
      }

      try {
        const response = await fetch(SettingsTokensPage.getData().apiPath + '/users/tokens/' + tokenId, {
          method: 'DELETE'
        });

        if (!response.ok) {
          const error = await response.json();
          throw new Error(error.error || 'Failed to revoke token');
        }

        Toast.success('Token revoked');
        document.querySelectorAll('[data-token-id]').forEach(function(element) {
          if (element.dataset.tokenId === String(tokenId)) element.remove();
        });
      } catch (error) {
        Toast.error('Failed to revoke token: ' + error.message);
      }
    },

    init: function() {
      const newTokenForm = document.getElementById('newTokenForm');
      if (!newTokenForm) return;

      newTokenForm.addEventListener('submit', async function(e) {
        e.preventDefault();
        const form = e.target;

        const data = {
          name: document.getElementById('tokenName').value,
          scopes: document.getElementById('tokenScopes').value,
          expires_in: parseInt(document.getElementById('tokenExpires').value)
        };

        try {
          const response = await fetch(SettingsTokensPage.getData().apiPath + '/users/tokens', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data)
          });

          if (!response.ok) {
            const error = await response.json();
            throw new Error(error.error || 'Failed to create token');
          }

          const result = await response.json();

          SettingsTokensPage.closeNewModal();
          document.getElementById('createdToken').value = result.token;
          Modal.open('tokenCreatedModal');
        } catch (error) {
          Toast.error('Failed to create token: ' + error.message);
        } finally {
          window.setFormBusy(form, false);
        }
      });
    }
  };

  const SettingsPage = {
    dataPayload: null,

    getData: function() {
      if (!SettingsPage.dataPayload) {
        const el = document.getElementById('settings-data');
        SettingsPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '' };
      }
      return SettingsPage.dataPayload;
    },

    resetForm: function() {
      document.getElementById('accountSettingsForm').reset();
    },

    init: function() {
      const form = document.getElementById('accountSettingsForm');
      if (!form) return;

      const bio = document.getElementById('bio');
      bio.addEventListener('input', function() {
        document.getElementById('bioCount').textContent = this.value.length;
      });

      form.addEventListener('submit', async function(e) {
        e.preventDefault();

        const data = {
          account: {
            display_name: document.getElementById('displayName').value,
            bio: document.getElementById('bio').value,
            location: document.getElementById('location').value,
            website: document.getElementById('website').value,
            timezone: document.getElementById('timezone').value
          }
        };

        try {
          const response = await fetch(SettingsPage.getData().apiPath + '/users/settings', {
            method: 'PATCH',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(data)
          });

          if (!response.ok) {
            const error = await response.json();
            throw new Error(error.error || 'Failed to save settings');
          }

          Toast.success('Settings saved successfully!');
        } catch (error) {
          Toast.error('Failed to save settings: ' + error.message);
        } finally {
          window.setFormBusy(form, false);
        }
      });
    }
  };

  const ProfilePage = {
    dataPayload: null,

    getData: function() {
      if (!ProfilePage.dataPayload) {
        const el = document.getElementById('profile-data');
        ProfilePage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '' };
      }
      return ProfilePage.dataPayload;
    },

    resetForm: function() {
      document.getElementById('profileForm').reset();
    },

    init: function() {
      const profileForm = document.getElementById('profileForm');
      if (!profileForm) return;

      profileForm.addEventListener('submit', async function(e) {
        e.preventDefault();
        const form = e.target;

        const formData = {
          display_name: document.getElementById('displayName').value,
          phone: document.getElementById('phone').value
        };

        try {
          const response = await fetch(ProfilePage.getData().apiPath + '/users', {
            method: 'PATCH',
            headers: {
              'Content-Type': 'application/json'
            },
            body: JSON.stringify(formData)
          });

          if (!response.ok) {
            const error = await response.json();
            throw new Error(error.error || 'Failed to update profile');
          }

          Toast.success('Profile updated successfully!');

          setTimeout(() => window.location.reload(), 1000);
        } catch (error) {
          Toast.error('Failed to update profile: ' + error.message);
        } finally {
          window.setFormBusy(form, false);
        }
      });

      document.getElementById('passwordForm').addEventListener('submit', async function(e) {
        e.preventDefault();
        const form = e.target;

        const currentPassword = document.getElementById('currentPassword').value;
        const newPassword = document.getElementById('newPassword').value;
        const confirmPassword = document.getElementById('confirmPassword').value;

        if (newPassword !== confirmPassword) {
          Toast.error('Passwords do not match');
          window.setFormBusy(form, false);
          return;
        }

        if (newPassword.length < 8) {
          Toast.error('Password must be at least 8 characters');
          window.setFormBusy(form, false);
          return;
        }

        try {
          const response = await fetch(ProfilePage.getData().apiPath + '/users/security/password', {
            method: 'POST',
            headers: {
              'Content-Type': 'application/json'
            },
            body: JSON.stringify({
              current_password: currentPassword,
              new_password: newPassword
            })
          });

          if (!response.ok) {
            const error = await response.json();
            throw new Error(error.error || 'Failed to change password');
          }

          Toast.success('Password changed successfully!');

          document.getElementById('currentPassword').value = '';
          document.getElementById('newPassword').value = '';
          document.getElementById('confirmPassword').value = '';
        } catch (error) {
          Toast.error('Failed to change password: ' + error.message);
        } finally {
          window.setFormBusy(form, false);
        }
      });

    }
  };

  const NotificationsListPage = {
    dataPayload: null,
    currentFilter: 'all',

    getData: function() {
      if (!NotificationsListPage.dataPayload) {
        const el = document.getElementById('notifications-list');
        NotificationsListPage.dataPayload = {
          apiPath: el ? el.dataset.apiPath || '' : '',
          emptyTitle: el ? el.dataset.emptyTitle || '' : '',
          emptyMessage: el ? el.dataset.emptyMessage || '' : '',
          markRead: el ? el.dataset.markRead || '' : '',
          view: el ? el.dataset.view || '' : '',
          delete: el ? el.dataset.delete || '' : '',
          deleteConfirm: el ? el.dataset.deleteConfirm || '' : ''
        };
      }
      return NotificationsListPage.dataPayload;
    },

    load: async function() {
      const unreadParam = NotificationsListPage.currentFilter === 'unread' ? '?unread=true' : '';
      const response = await fetch(`${NotificationsListPage.getData().apiPath}/users/notifications${unreadParam}`);
      const data = await response.json();

      const container = document.getElementById('notifications-list');
        const messages = NotificationsListPage.getData();
      const markReadLabel = Utils.escapeAttr(messages.markRead);
      const deleteLabel = Utils.escapeAttr(messages.delete);

      if (!data.notifications || data.notifications.length === 0) {
        container.innerHTML = `
                <div class="empty-state">
                    <div class="empty-state-icon">📭</div>
                    <h3 class="empty-state-title">${Utils.escapeAttr(messages.emptyTitle)}</h3>
                    <p class="empty-state-message">${Utils.escapeAttr(messages.emptyMessage)}</p>
                </div>
            `;
        return;
      }

      container.innerHTML = data.notifications.map(n => {
        const time = Utils.escapeAttr(new Date(n.created_at).toLocaleString());
        const title = Utils.escapeAttr(n.title);
        const type = Utils.escapeAttr(n.type || 'info');
        const message = Utils.escapeAttr(n.message);
        const id = Utils.escapeAttr(n.id);
        const unreadClass = n.read ? '' : 'notification-record--unread';
        // Only render the link if it is a same-origin absolute path or an
        // http(s) URL, to prevent a javascript: URI or markup injection.
        const safeLink = typeof n.link === 'string' && (/^https?:\/\//i.test(n.link) || (n.link.charAt(0) === '/' && n.link.charAt(1) !== '/' && n.link.charAt(1) !== '\\')) ? Utils.escapeAttr(n.link) : '';

        return `
                <div class="notification-record ${unreadClass}" data-id="${id}">
                    <div class="notification-header">
                        <div>
                            <span class="notification-title">${title}</span>
                            <span class="notification-type notification-type--${type}">${type}</span>
                        </div>
                        <span class="notification-time">${time}</span>
                    </div>
                    <div class="notification-message">${message}</div>
                    <div class="notification-actions">
                        ${!n.read ? `<button class="btn btn-outline btn-sm" data-action="notifications-list-mark-read" data-id="${id}" aria-label="${markReadLabel}">${markReadLabel}</button>` : ''}
                        ${safeLink ? `<a href="${safeLink}" class="btn btn-outline btn-sm">${Utils.escapeAttr(messages.view)}</a>` : ''}
                        <button class="btn btn-danger btn-sm" data-action="notifications-list-delete" data-id="${id}" aria-label="${deleteLabel}">${deleteLabel}</button>
                    </div>
                </div>
            `;
      }).join('');
    },

    markAsRead: async function(id) {
      await fetch(`${NotificationsListPage.getData().apiPath}/users/notifications/${id}/read`, { method: 'POST' });
      NotificationsListPage.load();
    },

    deleteNotification: async function(id) {
      if (!await showConfirm(NotificationsListPage.getData().deleteConfirm)) return;
      await fetch(`${NotificationsListPage.getData().apiPath}/users/notifications/${id}`, { method: 'DELETE' });
      NotificationsListPage.load();
    },

    init: function() {
      const list = document.getElementById('notifications-list');
      if (!list) return;
      const activeFilter = document.querySelector('.filter-tab[aria-current="page"]');
      NotificationsListPage.currentFilter = activeFilter ? activeFilter.dataset.filter : 'all';

      document.getElementById('mark-all-read').addEventListener('click', async (event) => {
        event.preventDefault();
        await fetch(NotificationsListPage.getData().apiPath + '/users/notifications/read-all', { method: 'POST' });
        NotificationsListPage.load();
      });

      document.querySelectorAll('.filter-tab').forEach(tab => {
        tab.addEventListener('click', (event) => {
          event.preventDefault();
          document.querySelectorAll('.filter-tab').forEach(t => t.removeAttribute('aria-current'));
          tab.setAttribute('aria-current', 'page');
          NotificationsListPage.currentFilter = tab.dataset.filter;
          NotificationsListPage.load();
        });
      });

      NotificationsListPage.load();
      setInterval(NotificationsListPage.load, 30000);

      if (typeof Notifications !== 'undefined') {
        Notifications.startPolling(30000);
      }
    }
  };

  const AdminWebPage = {
    dataPayload: null,

    getData: function() {
      if (!AdminWebPage.dataPayload) {
        const el = document.getElementById('admin-web-data');
        AdminWebPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '', adminApiPath: '' };
      }
      return AdminWebPage.dataPayload;
    },

    loadSettings: function() {
      const adminApiPath = AdminWebPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/settings/all')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (!data.settings) return;
          for (const key in data.settings) {
            const input = document.querySelector('[name="' + key + '"]');
            if (input) input.value = data.settings[key].value || '';
          }
        })
        .catch(function(error) {
          console.error('Failed to load settings:', error);
          Toast.error('Failed to load settings');
        });
    },

    saveFormSettings: function(form, successMessage) {
      const formData = new FormData(form);
      const settings = {};
      for (const entry of formData.entries()) {
        settings[entry[0]] = entry[1];
      }

      const adminApiPath = AdminWebPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/settings/bulk', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ settings: settings })
      }).then(function(response) {
        return response.json().then(function(data) {
          if (!response.ok) {
            throw new Error((data.error && data.error.message) || 'Failed to save settings');
          }
          Toast.success(successMessage);
        });
      }).catch(function(error) {
        console.error('Save error:', error);
        Toast.error(error.message);
      }).finally(function() {
        window.setFormBusy(form, false);
      });
    },

    previewSecurityTxt: function() {
      window.open('/.well-known/security.txt', '_blank');
    },

    init: function() {
      const brandingForm = document.getElementById('branding-form');
      if (!brandingForm) return;

      AdminWebPage.loadSettings();

      brandingForm.addEventListener('submit', function(e) {
        e.preventDefault();
        AdminWebPage.saveFormSettings(brandingForm, 'Branding settings saved successfully');
      });

      const seoForm = document.getElementById('seo-form');
      if (seoForm) {
        seoForm.addEventListener('submit', function(e) {
          e.preventDefault();
          AdminWebPage.saveFormSettings(seoForm, 'SEO settings saved successfully');
        });
      }

      const securityTxtForm = document.getElementById('security-txt-form');
      if (securityTxtForm) {
        securityTxtForm.addEventListener('submit', function(e) {
          e.preventDefault();
          AdminWebPage.saveFormSettings(securityTxtForm, 'security.txt saved successfully');
        });
      }

      const mcpForm = document.getElementById('mcp-form');
      if (mcpForm) {
        mcpForm.addEventListener('submit', function(e) {
          e.preventDefault();
          const value = mcpForm.querySelector('#mcp_enabled');
          const adminApiPath = AdminWebPage.getData().adminApiPath;
          fetch(adminApiPath + '/web', {
            method: 'PATCH',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ mcp_enabled: value ? value.value === 'true' : false })
          }).then(function(response) {
            return response.json().then(function(data) {
              if (!response.ok) throw new Error(data.message || 'Failed to save MCP settings');
              Toast.success('MCP settings saved successfully');
            });
          }).catch(function(error) {
            Toast.error(error.message);
          }).finally(function() {
            window.setFormBusy(mcpForm, false);
          });
        });
      }
    }
  };

  const HealthzPage = {
    init: function() {
      const countdown = document.getElementById('health-countdown');
      if (!countdown) return;

      let remaining = 30;
      setInterval(function() {
        remaining -= 1;
        if (remaining <= 0) {
          window.location.reload();
          return;
        }
        countdown.textContent = String(remaining);
      }, 1000);
    }
  };

  const LoadingPage = {
    countdown: 30,
    countdownInterval: null,
    healthCheckInterval: null,
    firstCheckDone: false,

    updateCountdown: function() {
      const el = document.getElementById('countdown');
      if (el) el.textContent = String(Math.max(LoadingPage.countdown, 0));
      LoadingPage.countdown -= 1;

      if (LoadingPage.countdown < 0) {
        clearInterval(LoadingPage.countdownInterval);
        LoadingPage.retryConnection();
      }
    },

    startCountdown: function(seconds) {
      if (LoadingPage.countdownInterval) {
        clearInterval(LoadingPage.countdownInterval);
      }
      LoadingPage.countdown = seconds;
      LoadingPage.countdownInterval = setInterval(LoadingPage.updateCountdown, 1000);
    },

    redirectToTarget: function() {
      const urlParams = new URLSearchParams(window.location.search);
      const raw = urlParams.get('redirect') || '/';
      // Only allow a same-origin, absolute-path target (single leading slash,
      // not `//`/`/\` which browsers treat as protocol-relative) to prevent
      // an open redirect via the `redirect` query parameter.
      const safe = (typeof raw === 'string' && raw.charAt(0) === '/' && raw.charAt(1) !== '/' && raw.charAt(1) !== '\\') ? raw : '/';
      window.location.href = safe;
    },

    checkHealth: function() {
      fetch('/server/healthz')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (data.ready === true) {
            if (LoadingPage.countdownInterval) clearInterval(LoadingPage.countdownInterval);
            if (LoadingPage.healthCheckInterval) clearInterval(LoadingPage.healthCheckInterval);
            LoadingPage.redirectToTarget();
          } else if (!LoadingPage.firstCheckDone) {
            LoadingPage.firstCheckDone = true;
            if (LoadingPage.healthCheckInterval) clearInterval(LoadingPage.healthCheckInterval);
            LoadingPage.healthCheckInterval = setInterval(LoadingPage.checkHealth, 15000);
            LoadingPage.startCountdown(15);
          }
        })
        .catch(function() {
          if (!LoadingPage.firstCheckDone) {
            LoadingPage.firstCheckDone = true;
            if (LoadingPage.healthCheckInterval) clearInterval(LoadingPage.healthCheckInterval);
            LoadingPage.healthCheckInterval = setInterval(LoadingPage.checkHealth, 15000);
            LoadingPage.startCountdown(15);
          }
        });
    },

    retryConnection: function() {
      if (LoadingPage.countdownInterval) {
        clearInterval(LoadingPage.countdownInterval);
      }

      const retryBtn = document.getElementById('retry-btn');
      if (retryBtn) {
        retryBtn.textContent = '☕ Checking...';
        retryBtn.disabled = true;
      }

      fetch('/server/healthz')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (data.ready === true) {
            if (LoadingPage.healthCheckInterval) clearInterval(LoadingPage.healthCheckInterval);
            LoadingPage.redirectToTarget();
          } else {
            throw new Error('Service not ready');
          }
        })
        .catch(function() {
          if (retryBtn) {
            retryBtn.textContent = '🔄 Try Again Now';
            retryBtn.disabled = false;
          }
          LoadingPage.startCountdown(15);
        });
    },

    init: function() {
      if (!document.getElementById('retry-btn')) return;

      LoadingPage.startCountdown(30);
      setTimeout(LoadingPage.checkHealth, 30000);
    }
  };

  const AdminTorPage = {
    dataPayload: null,
    vanityPolling: null,

    getData: function() {
      if (!AdminTorPage.dataPayload) {
        const el = document.getElementById('admin-tor-data');
        AdminTorPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '', adminApiPath: '' };
      }
      return AdminTorPage.dataPayload;
    },

    enableTor: function() {
      const adminApiPath = AdminTorPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/tor/enable', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' }
      }).then(function(response) {
        return response.json().then(function(data) {
          if (!response.ok) {
            throw new Error((data.error && data.error.message) || 'Unknown error');
          }
          Toast.success('Tor enabled successfully!');
          location.reload();
        });
      }).catch(function(error) {
        Toast.error('Failed to enable Tor: ' + error.message);
      });
    },

    disableTor: function() {
      showConfirm('Are you sure you want to disable Tor?', 'Disable Tor').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminTorPage.getData().adminApiPath;
        fetch(adminApiPath + '/server/tor/disable', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' }
        }).then(function(response) {
          return response.json().then(function(data) {
            if (!response.ok) {
              throw new Error((data.error && data.error.message) || 'Unknown error');
            }
            Toast.success('Tor disabled successfully!');
            location.reload();
          });
        }).catch(function(error) {
          Toast.error('Failed to disable Tor: ' + error.message);
        });
      });
    },

    showRegenerateModal: function() {
      const modal = document.getElementById('regenerate-modal');
      if (modal) Modal.open('regenerate-modal');
    },

    closeRegenerateModal: function() {
      const modal = document.getElementById('regenerate-modal');
      if (modal) Modal.close('regenerate-modal');
    },

    confirmRegenerate: function() {
      AdminTorPage.closeRegenerateModal();
      const adminApiPath = AdminTorPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/tor/regenerate', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' }
      }).then(function(response) {
        return response.json().then(function(data) {
          if (!response.ok) {
            throw new Error((data.error && data.error.message) || 'Unknown error');
          }
          Toast.success('Address regenerated successfully!');
          location.reload();
        });
      }).catch(function(error) {
        Toast.error('Failed to regenerate: ' + error.message);
      });
    },

    generateVanity: function() {
      const prefixInput = document.getElementById('vanity-prefix');
      const prefix = prefixInput ? prefixInput.value.toLowerCase() : '';
      if (!prefix || prefix.length < 1 || prefix.length > 6) {
        Toast.error('Please enter a prefix between 1-6 characters');
        return;
      }
      if (!/^[a-z2-7]+$/.test(prefix)) {
        Toast.error('Please use only lowercase letters (a-z) and numbers (2-7)');
        return;
      }

      const adminApiPath = AdminTorPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/tor/vanity/generate', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ prefix: prefix })
      }).then(function(response) {
        return response.json().then(function(data) {
          if (!response.ok) {
            throw new Error((data.error && data.error.message) || 'Unknown error');
          }
          const display = document.getElementById('vanity-prefix-display');
          if (display) display.textContent = prefix;
          const progress = document.getElementById('vanity-progress');
          if (progress) progress.hidden = false;
          const generateBtn = document.getElementById('generate-vanity-btn');
          if (generateBtn) generateBtn.disabled = true;
          AdminTorPage.startVanityPolling();
        });
      }).catch(function(error) {
        Toast.error('Failed to start generation: ' + error.message);
      });
    },

    startVanityPolling: function() {
      AdminTorPage.vanityPolling = setInterval(AdminTorPage.updateVanityStatus, 1000);
    },

    updateVanityStatus: function() {
      const adminApiPath = AdminTorPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/tor/vanity/status')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (data.running) {
            const attempts = document.getElementById('attempts-count');
            if (attempts) attempts.textContent = data.attempts.toLocaleString();
            const elapsed = Math.floor((Date.now() - new Date(data.start_time)) / 1000);
            const elapsedEl = document.getElementById('elapsed-time');
            if (elapsedEl) elapsedEl.textContent = AdminTorPage.formatDuration(elapsed);
            const estimated = document.getElementById('estimated-time');
            if (estimated) estimated.textContent = data.estimated_time || 'Calculating...';
          } else if (data.address) {
            clearInterval(AdminTorPage.vanityPolling);
            const success = document.getElementById('vanity-success');
            if (success) success.hidden = false;
            const result = document.getElementById('vanity-address-result');
            if (result) result.textContent = data.address;
          }
        })
        .catch(function(error) {
          console.error('Error polling status:', error);
        });
    },

    formatDuration: function(seconds) {
      if (seconds < 60) return seconds + 's';
      const minutes = Math.floor(seconds / 60);
      if (minutes < 60) return minutes + 'm ' + (seconds % 60) + 's';
      const hours = Math.floor(minutes / 60);
      return hours + 'h ' + (minutes % 60) + 'm';
    },

    cancelVanity: function() {
      const adminApiPath = AdminTorPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/tor/vanity/cancel', { method: 'POST' })
        .then(function() {
          clearInterval(AdminTorPage.vanityPolling);
          const progress = document.getElementById('vanity-progress');
          if (progress) progress.hidden = true;
          const generateBtn = document.getElementById('generate-vanity-btn');
          if (generateBtn) generateBtn.disabled = false;
        })
        .catch(function(error) {
          Toast.error('Error: ' + error.message);
        });
    },

    applyVanity: function() {
      showConfirm('Apply this vanity address? Your current address will be replaced.', 'Apply Vanity Address').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminTorPage.getData().adminApiPath;
        fetch(adminApiPath + '/server/tor/vanity/apply', { method: 'POST' })
          .then(function(response) {
            return response.json().then(function(data) {
              if (!response.ok) {
                throw new Error((data.error && data.error.message) || 'Unknown error');
              }
              Toast.success('Vanity address applied successfully!');
              location.reload();
            });
          })
          .catch(function(error) {
            Toast.error('Failed to apply: ' + error.message);
          });
      });
    },

    importKeys: function(e) {
      e.preventDefault();
      const form = e.target;
      const formData = new FormData(form);
      const adminApiPath = AdminTorPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/tor/keys/import', {
        method: 'POST',
        body: formData
      }).then(function(response) {
        return response.json().then(function(data) {
          if (!response.ok) {
            throw new Error((data.error && data.error.message) || 'Unknown error');
          }
          Toast.success('Keys imported successfully!');
          location.reload();
        });
      }).catch(function(error) {
        Toast.error('Failed to import: ' + error.message);
      }).finally(function() {
        window.setFormBusy(form, false);
      });
    },

    exportKeys: function() {
      const adminApiPath = AdminTorPage.getData().adminApiPath;
      window.location.href = adminApiPath + '/server/tor/keys/export';
    },

    init: function() {
      const importForm = document.getElementById('import-form');
      if (importForm) {
        importForm.addEventListener('submit', AdminTorPage.importKeys);
      }
    }
  };

  // ============================================
  // ADMIN DASHBOARD - legacy tabbed panel (AI.md PART 17)
  // ============================================

  const AdminDashboardPage = {
    dataPayload: null,
    changedSettings: new Set(),

    getData: function() {
      if (!AdminDashboardPage.dataPayload) {
        const el = document.getElementById('admin-dashboard-data');
        AdminDashboardPage.dataPayload = el ? JSON.parse(el.textContent) : { apiPath: '', adminApiPath: '' };
      }
      return AdminDashboardPage.dataPayload;
    },

    switchTab: function(tabId) {
      const tabs = document.querySelectorAll('.tab');
      const tabContents = document.querySelectorAll('.tab-content');
      tabs.forEach(function(t) { t.setAttribute('aria-selected', 'false'); });
      tabContents.forEach(function(tc) { tc.hidden = true; });

      const activeTab = document.querySelector('.tab[data-tab="' + tabId + '"]');
      if (activeTab) activeTab.setAttribute('aria-selected', 'true');
      const activeContent = document.getElementById(tabId);
      if (activeContent) activeContent.hidden = false;

      if (tabId === 'users') AdminDashboardPage.loadUsers();
      if (tabId === 'settings') AdminDashboardPage.loadSettings();
      if (tabId === 'tokens') AdminDashboardPage.loadTokens();
      if (tabId === 'logs') AdminDashboardPage.loadLogs();
      if (tabId === 'backup') AdminDashboardPage.loadBackupList();
    },

    // User Management

    loadUsers: function() {
      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/users')
        .then(function(response) { return response.json(); })
        .then(function(users) {
          const html = '<table class="admin-table-full">' +
            '<thead><tr class="admin-table-head-row">' +
            '<th class="admin-table-head-cell">ID</th>' +
            '<th class="admin-table-head-cell">Email</th>' +
            '<th class="admin-table-head-cell">Role</th>' +
            '<th class="admin-table-head-cell">Created</th>' +
            '<th class="admin-table-head-cell-right">Actions</th>' +
            '</tr></thead><tbody>' +
            users.map(function(user) {
              const isFirstAdmin = user.id === 1;
              const idAttr = Utils.escapeAttr(user.id);
              const actionButtons = isFirstAdmin
                ? '<button data-action="admin-dashboard-edit-admin-user" data-user-id="' + idAttr + '" data-user-email="' + Utils.escapeAttr(user.email) + '" class="btn-edit">Edit</button>'
                : '<button data-action="admin-dashboard-delete-user" data-user-id="' + idAttr + '" class="btn-delete">Delete</button>';
              const role = user.role === 'admin' ? 'admin' : 'user';

              return '<tr class="admin-table-body-row">' +
                '<td class="admin-table-body-cell">' + Utils.escapeHtml(user.id) + (isFirstAdmin ? ' <span class="admin-user-primary">(Primary)</span>' : '') + '</td>' +
                '<td class="admin-table-body-cell">' + Utils.escapeHtml(user.email) + '</td>' +
                '<td class="admin-table-body-cell"><span class="' + (role === 'admin' ? 'admin-role-badge-admin' : 'admin-role-badge') + '">' + role + '</span></td>' +
                '<td class="admin-table-body-cell">' + new Date(user.created_at).toLocaleDateString() + '</td>' +
                '<td class="admin-table-body-cell-right">' + actionButtons + '</td>' +
                '</tr>';
            }).join('') +
            '</tbody></table>';
          document.getElementById('users-list').innerHTML = html;
        })
        .catch(function() {
          document.getElementById('users-list').innerHTML = '<p class="admin-error-text">Error loading users</p>';
        });
    },

    deleteUser: function(id) {
      showConfirm('Are you sure you want to delete this user? This action cannot be undone.', 'Delete User').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/server/users/' + id, { method: 'DELETE' })
          .then(function() {
            Toast.success('User deleted successfully');
            AdminDashboardPage.loadUsers();
          })
          .catch(function() {
            Toast.error('Failed to delete user');
          });
      });
    },

    editAdminUser: function(userId, currentEmail) {
      const modalId = 'edit-admin-modal-' + Date.now();

      Modal.create({
        id: modalId,
        title: 'Edit Primary Admin Account',
        body: '<form id="editAdminForm">' +
          '<div class="form-group">' +
          '<label for="editAdminEmail">Email Address</label>' +
          '<input type="email" id="editAdminEmail" class="form-input" required value="' + Utils.escapeAttr(currentEmail) + '" placeholder="admin@example.com">' +
          '<small class="text-muted">Update the email address for this account</small>' +
          '</div>' +
          '<div class="form-group">' +
          '<label for="editAdminPassword">New Password (optional)</label>' +
          '<input type="password" id="editAdminPassword" class="form-input" minlength="8" placeholder="Leave blank to keep current password">' +
          '<small class="text-muted">Minimum 8 characters (leave blank to keep current password)</small>' +
          '</div>' +
          '<div class="form-group">' +
          '<label for="editAdminPasswordConfirm">Confirm New Password</label>' +
          '<input type="password" id="editAdminPasswordConfirm" class="form-input" minlength="8" placeholder="Re-enter new password">' +
          '<small class="text-muted">Must match the new password above</small>' +
          '</div>' +
          '<div class="admin-settings-note">' +
          '<p class="admin-settings-note-text">ℹ️ <strong class="admin-settings-note-emphasis">Note:</strong> This is the primary admin account and cannot be deleted. You can update the email and/or password.</p>' +
          '</div>' +
          '</form>',
        footer: '<button class="btn btn-secondary" data-action="modal-cancel">Cancel</button>' +
          '<button class="btn btn-primary" data-action="admin-dashboard-update-admin-user" data-user-id="' + userId + '" data-modal-id="' + modalId + '">Update Account</button>',
        size: 'md'
      });
    },

    updateAdminUser: function(userId, modalId) {
      const email = document.getElementById('editAdminEmail').value;
      const password = document.getElementById('editAdminPassword').value;
      const passwordConfirm = document.getElementById('editAdminPasswordConfirm').value;

      if (!email) {
        Toast.error('Please enter an email address');
        return;
      }

      if (password || passwordConfirm) {
        if (password !== passwordConfirm) {
          Toast.error('Passwords do not match');
          return;
        }
        if (password.length < 8) {
          Toast.error('Password must be at least 8 characters');
          return;
        }
      }

      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/users/' + userId, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ email: email })
      })
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to update user');
          if (!password) return null;
          return fetch(adminApiPath + '/server/users/' + userId + '/password', {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ password: password })
          }).then(function(pwResponse) {
            if (!pwResponse.ok) throw new Error('Failed to update password');
          });
        })
        .then(function() {
          Modal.close(modalId);
          Toast.success('Admin account updated successfully');
          AdminDashboardPage.loadUsers();
        })
        .catch(function(error) {
          Toast.error('Failed to update admin account: ' + error.message);
        });
    },

    showAddUserModal: function() {
      const modalId = 'add-user-modal-' + Date.now();

      Modal.create({
        id: modalId,
        title: 'Add New User',
        body: '<form id="addUserForm">' +
          '<div class="form-group">' +
          '<label for="newUsername">Username</label>' +
          '<input type="text" id="newUsername" class="form-input" required placeholder="username" pattern="[a-zA-Z0-9_]+" minlength="3" maxlength="50">' +
          '<small class="text-muted">3-50 characters, letters, numbers, and underscores only</small>' +
          '</div>' +
          '<div class="form-group">' +
          '<label for="newUserEmail">Email Address</label>' +
          '<input type="email" id="newUserEmail" class="form-input" required placeholder="user@example.com">' +
          '</div>' +
          '<div class="form-group">' +
          '<label for="newUserPassword">Password</label>' +
          '<input type="password" id="newUserPassword" class="form-input" required minlength="8" placeholder="Minimum 8 characters">' +
          '<small class="text-muted">Minimum 8 characters</small>' +
          '</div>' +
          '<div class="form-group">' +
          '<label for="newUserRole">Role</label>' +
          '<select id="newUserRole" class="form-input">' +
          '<option value="user">User</option>' +
          '<option value="admin">Admin</option>' +
          '</select>' +
          '</div>' +
          '</form>',
        footer: '<button class="btn btn-secondary" data-action="modal-cancel">Cancel</button>' +
          '<button class="btn btn-primary" data-action="admin-dashboard-create-user-from-modal" data-modal-id="' + modalId + '">Create User</button>',
        size: 'md'
      });
    },

    createUserFromModal: function(modalId) {
      const username = document.getElementById('newUsername').value;
      const email = document.getElementById('newUserEmail').value;
      const password = document.getElementById('newUserPassword').value;
      const role = document.getElementById('newUserRole').value;

      if (!username || !email || !password) {
        Toast.error('Please fill in all fields');
        return;
      }

      if (password.length < 8) {
        Toast.error('Password must be at least 8 characters');
        return;
      }

      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/users', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: username, email: email, password: password, role: role })
      })
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to create user');
          Modal.close(modalId);
          Toast.success('User created successfully');
          AdminDashboardPage.loadUsers();
        })
        .catch(function(error) {
          Toast.error('Failed to create user: ' + error.message);
        });
    },

    // Settings Management

    formatSettingLabel: function(key) {
      const labelMap = {
        'smtp.test_recipient': 'Test Email Recipient',
        'smtp.from_address': 'From Email Address',
        'smtp.from_name': 'From Name',
        'smtp.use_tls': 'Use TLS/SSL',
        'smtp.password': 'SMTP Password',
        'auth.session_timeout': 'Session Timeout (seconds)',
        'rate_limit.anonymous': 'Anonymous Rate Limit',
        'rate_limit.window': 'Rate Limit Window (seconds)',
        'log.format': 'Log Format',
        'log.level': 'Log Level',
        'backup.enabled': 'Enable Backups',
        'backup.interval': 'Backup Interval (seconds)',
        'alerts.enabled': 'Enable Weather Alerts',
        'alerts.check_interval': 'Alert Check Interval (seconds)',
        'weather.refresh_interval': 'Weather Cache Refresh (seconds)',
        'notifications.enabled': 'Enable Notifications',
        'notifications.retry_max': 'Max Retry Attempts',
        'notifications.queue_workers': 'Queue Workers',
        'notifications.retry_backoff': 'Retry Backoff Strategy'
      };

      if (labelMap[key]) return labelMap[key];

      const parts = key.split('.');
      const lastPart = parts[parts.length - 1];
      return lastPart
        .replace(/_/g, ' ')
        .split(' ')
        .map(function(word) { return word.charAt(0).toUpperCase() + word.slice(1); })
        .join(' ');
    },

    loadSettings: function() {
      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/settings')
        .then(function(response) { return response.json(); })
        .then(function(settings) {
          const grouped = {};
          settings.forEach(function(setting) {
            const category = setting.key.split('.')[0];
            if (!grouped[category]) grouped[category] = [];
            grouped[category].push(setting);
          });

          const categoryNames = {
            'server': '🌐 Server',
            'auth': '🔐 Authentication',
            'rate_limit': '⏱️ Rate Limiting',
            'smtp': '📧 Email (SMTP)',
            'notifications': '🔔 Notifications',
            'weather': '🌤️ Weather',
            'alerts': '⚠️ Alerts',
            'backup': '💾 Backup',
            'log': '📝 Logging',
            'audit': '📋 Audit',
            'security': '🔒 Security',
            'features': '✨ Features'
          };

          const enumFields = {
            'log.level': ['info', 'debug', 'warn', 'error'],
            'log.format': ['apache', 'json'],
            'notifications.retry_backoff': ['linear', 'exponential']
          };

          let html = '';
          Object.keys(grouped).forEach(function(category) {
            const categorySettings = grouped[category];
            const displayName = categoryNames[category] || category;
            html += '<div class="settings-category">' +
              '<h3 class="settings-category-title">' + Utils.escapeHtml(displayName) + '</h3>' +
              '<div class="settings-grid">' +
              categorySettings.map(function(setting) {
                const name = AdminDashboardPage.formatSettingLabel(setting.key);
                const key = String(setting.key || '');
                const value = setting.value === null || setting.value === undefined ? '' : String(setting.value);
                const escapedKey = Utils.escapeAttr(key);
                const escapedValue = Utils.escapeAttr(value);
                const isBool = value === 'true' || value === 'false';
                const isNumber = value !== '' && !isNaN(value);
                const isPassword = key.indexOf('password') !== -1;

                let inputHtml = '';

                if (isBool) {
                  const checked = setting.value === 'true' ? 'checked' : '';
                  inputHtml = '<label class="custom-checkbox">' +
                    '<input type="checkbox" data-key="' + escapedKey + '" ' + checked + '>' +
                    '<span class="checkbox-checkmark"></span>' +
                    '<span class="checkbox-label">' + (checked ? 'Enabled' : 'Disabled') + '</span>' +
                    '</label>';
                } else if (enumFields[key]) {
                  const options = enumFields[key].map(function(opt) {
                    return '<option value="' + opt + '" ' + (setting.value === opt ? 'selected' : '') + '>' + (opt.charAt(0).toUpperCase() + opt.slice(1)) + '</option>';
                  }).join('');
                  inputHtml = '<select class="form-input" data-key="' + escapedKey + '">' + options + '</select>';
                } else if (isPassword) {
                  inputHtml = '<input type="password" class="form-input" data-key="' + escapedKey + '" value="' + escapedValue + '" placeholder="••••••••">';
                } else if (isNumber) {
                  inputHtml = '<input type="number" class="form-input" data-key="' + escapedKey + '" value="' + escapedValue + '" min="0">';
                } else {
                  inputHtml = '<input type="text" class="form-input" data-key="' + escapedKey + '" value="' + escapedValue + '">';
                }

                return '<div class="setting-item">' +
                  '<div class="setting-info">' +
                  '<div class="setting-name">' + Utils.escapeHtml(name) + '</div>' +
                  '<div class="setting-key">' + Utils.escapeHtml(key) + '</div>' +
                  (setting.description ? '<div class="setting-description">' + Utils.escapeHtml(setting.description) + '</div>' : '') +
                  '</div>' +
                  '<div class="setting-value">' + inputHtml + '</div>' +
                  '</div>';
              }).join('') +
              '</div></div>';
          });

          document.getElementById('settings-list').innerHTML = html;
        })
        .catch(function() {
          Utils.setErrorMessage(document.getElementById('settings-list'), 'status-error text-center', 'Error loading settings.');
        });
    },

    markSettingChanged: function(key) {
      AdminDashboardPage.changedSettings.add(key);
      const applyBtn = document.getElementById('apply-settings-btn');
      if (AdminDashboardPage.changedSettings.size > 0) {
        applyBtn.textContent = '✓ Apply ' + AdminDashboardPage.changedSettings.size + ' Change(s) & Reload';
        applyBtn.classList.add('btn-warning');
      }
    },

    applyAllSettings: function() {
      if (AdminDashboardPage.changedSettings.size === 0) {
        showAlert('No changes to apply', 'Info');
        return;
      }

      showConfirm(
        'Apply ' + AdminDashboardPage.changedSettings.size + ' setting(s) and reload server configuration?',
        'Apply Settings'
      ).then(function(confirmApply) {
        if (!confirmApply) return;

        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        const applyBtn = document.getElementById('apply-settings-btn');
        applyBtn.disabled = true;
        applyBtn.textContent = '⏳ Applying...';

        const updates = {};
        const inputs = document.querySelectorAll('[data-key]');
        inputs.forEach(function(input) {
          if (AdminDashboardPage.changedSettings.has(input.dataset.key)) {
            updates[input.dataset.key] = input.value;
          }
        });

        fetch(adminApiPath + '/settings/bulk', {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ settings: updates })
        })
          .then(function() {
            return fetch(adminApiPath + '/reload', { method: 'POST' });
          })
          .then(function() {
            Modal.create({
              title: '✅ Settings Applied',
              body: '<p class="modal-body-text-center">' + AdminDashboardPage.changedSettings.size + ' setting(s) applied successfully.<br>Server configuration reloaded.</p>',
              size: 'sm',
              autoClose: 3,
              closeable: true
            });

            AdminDashboardPage.changedSettings.clear();
            applyBtn.textContent = '✓ Apply All & Reload';
            applyBtn.classList.remove('btn-warning');
            applyBtn.disabled = false;

            setTimeout(function() { AdminDashboardPage.loadSettings(); }, 500);
          })
          .catch(function(error) {
            applyBtn.disabled = false;
            applyBtn.textContent = '✓ Apply All & Reload';
            showAlert('Failed to apply settings: ' + error.message, 'Error');
          });
      });
    },

    // Token Management

    loadTokens: function() {
      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/tokens')
        .then(function(response) {
          if (!response.ok) throw new Error('HTTP ' + response.status + ': ' + response.statusText);
          return response.json();
        })
        .then(function(tokens) {
          if (!Array.isArray(tokens) || tokens.length === 0) {
            document.getElementById('tokens-list').innerHTML = '<p class="admin-no-data-text">No API tokens found. Generate one to get started.</p>';
            return;
          }

          const html = '<table class="admin-table-full">' +
            '<thead><tr class="admin-table-head-row">' +
            '<th class="admin-table-head-cell">ID</th>' +
            '<th class="admin-table-head-cell">User</th>' +
            '<th class="admin-table-head-cell">Name</th>' +
            '<th class="admin-table-head-cell">Created</th>' +
            '<th class="admin-table-head-cell">Last Used</th>' +
            '<th class="admin-table-head-cell-right">Actions</th>' +
            '</tr></thead><tbody>' +
            tokens.map(function(token) {
              const id = Utils.escapeAttr(token.id);
              return '<tr class="admin-table-body-row">' +
                '<td class="admin-table-body-cell">' + Utils.escapeHtml(token.id) + '</td>' +
                '<td class="admin-table-body-cell">' + Utils.escapeHtml(token.user_email || 'N/A') + '</td>' +
                '<td class="admin-table-body-cell">' + Utils.escapeHtml(token.name) + '</td>' +
                '<td class="admin-table-body-cell">' + new Date(token.created_at).toLocaleDateString() + '</td>' +
                '<td class="admin-table-body-cell">' + (token.last_used_at ? new Date(token.last_used_at).toLocaleDateString() : 'Never') + '</td>' +
                '<td class="admin-table-body-cell-right">' +
                '<button data-action="admin-dashboard-revoke-token" data-token-id="' + id + '" class="admin-token-button">Revoke</button>' +
                '</td></tr>';
            }).join('') +
            '</tbody></table>';
          document.getElementById('tokens-list').innerHTML = html;
        })
        .catch(function() {
          Utils.setErrorMessage(document.getElementById('tokens-list'), 'admin-error-text', 'Error loading tokens.');
        });
    },

    revokeToken: function(id) {
      showConfirm('Are you sure you want to revoke this token? Applications using this token will no longer have access.', 'Revoke Token').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/server/security/tokens/' + id, { method: 'DELETE' })
          .then(function() {
            Toast.success('Token revoked successfully');
            AdminDashboardPage.loadTokens();
          })
          .catch(function() {
            Toast.error('Failed to revoke token');
          });
      });
    },

    showGenerateTokenModal: function() {
      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/users')
        .then(function(response) { return response.json(); })
        .then(function(users) {
          const userOptions = users.map(function(u) {
            return '<option value="' + Utils.escapeAttr(u.id) + '">' + Utils.escapeHtml(u.email) + '</option>';
          }).join('');

          const modalId = 'generate-token-modal-' + Date.now();

          Modal.create({
            id: modalId,
            title: 'Generate API Token',
            body: '<form id="generateTokenForm">' +
              '<div class="form-group">' +
              '<label for="tokenUser">Select User</label>' +
              '<select id="tokenUser" class="form-input" required>' +
              '<option value="">-- Select User --</option>' + userOptions +
              '</select>' +
              '</div>' +
              '<div class="form-group">' +
              '<label for="tokenName">Token Name</label>' +
              '<input type="text" id="tokenName" class="form-input" required placeholder="e.g., Production API Key">' +
              '<small class="text-muted">A descriptive name to identify this token</small>' +
              '</div>' +
              '</form>',
            footer: '<button class="btn btn-secondary" data-action="modal-cancel">Cancel</button>' +
              '<button class="btn btn-primary" data-action="admin-dashboard-generate-token-from-modal" data-modal-id="' + modalId + '">Generate Token</button>',
            size: 'md'
          });
        });
    },

    generateTokenFromModal: function(modalId) {
      const userId = document.getElementById('tokenUser').value;
      const tokenName = document.getElementById('tokenName').value;

      if (!userId || !tokenName) {
        Toast.error('Please fill in all fields');
        return;
      }

      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/tokens', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ user_id: parseInt(userId, 10), name: tokenName })
      })
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to generate token');
          return response.json();
        })
        .then(function(result) {
          Modal.close(modalId);
          AdminDashboardPage.showTokenModal(result.token);
          AdminDashboardPage.loadTokens();
        })
        .catch(function(error) {
          Toast.error('Failed to generate token: ' + error.message);
        });
    },

    showTokenModal: function(token) {
      const modalId = 'token-display-modal-' + Date.now();

      Modal.create({
        id: modalId,
        title: '✅ Token Generated Successfully',
        body: '<div class="margin-bottom-1">' +
          '<p class="text-muted margin-bottom-1">⚠️ <strong>Important:</strong> Copy this token now. For security reasons, it will not be shown again!</p>' +
          '<div class="admin-settings-note">' +
          '<code class="text-mono break-anywhere text-muted font-size-09">' + Utils.escapeHtml(token) + '</code>' +
          '</div></div>',
        footer: '<button class="btn btn-primary" data-action="admin-dashboard-copy-token" data-token="' + Utils.escapeAttr(token) + '">📋 Copy to Clipboard</button>' +
          '<button class="btn btn-secondary" data-action="modal-close">Close</button>',
        size: 'lg'
      });
    },

    copyToken: function(token) {
      navigator.clipboard.writeText(token).then(function() {
        Toast.success('Token copied to clipboard!');
      }).catch(function() {
        const textarea = document.createElement('textarea');
        textarea.value = token;
        document.body.appendChild(textarea);
        textarea.select();
        document.execCommand('copy');
        document.body.removeChild(textarea);
        Toast.success('Token copied to clipboard!');
      });
    },

    // Logs Management

    loadLogs: function() {
      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/logs?limit=50')
        .then(function(response) {
          if (!response.ok) throw new Error('HTTP ' + response.status + ': ' + response.statusText);
          return response.json();
        })
        .then(function(logs) {
          if (!Array.isArray(logs) || logs.length === 0) {
            document.getElementById('logs-list').innerHTML = '<p class="admin-loading-text">No audit logs found</p>';
            return;
          }

          const html = '<table class="admin-logs-table">' +
            '<thead><tr class="admin-table-head-row">' +
            '<th class="admin-table-head-cell">Time</th>' +
            '<th class="admin-table-head-cell">User</th>' +
            '<th class="admin-table-head-cell">Action</th>' +
            '<th class="admin-table-head-cell">Resource</th>' +
            '<th class="admin-table-head-cell">IP</th>' +
            '</tr></thead><tbody>' +
            logs.map(function(log) {
              return '<tr class="admin-table-body-row">' +
                '<td class="admin-logs-cell-mono">' + Utils.escapeHtml(new Date(log.created_at).toLocaleString()) + '</td>' +
                '<td class="admin-logs-cell">' + Utils.escapeHtml(log.user_email || 'Anonymous') + '</td>' +
                '<td class="text-muted">' + Utils.escapeHtml(log.action) + '</td>' +
                '<td class="admin-logs-cell-comment">' + Utils.escapeHtml(log.resource || '-') + '</td>' +
                '<td class="admin-logs-cell-mono">' + Utils.escapeHtml(log.ip_address || '-') + '</td>' +
                '</tr>';
            }).join('') +
            '</tbody></table>';
          document.getElementById('logs-list').innerHTML = html;
        })
        .catch(function() {
          Utils.setErrorMessage(document.getElementById('logs-list'), 'admin-error-text', 'Error loading logs.');
        });
    },

    clearAuditLogs: function() {
      const modalId = 'clear-logs-modal-' + Date.now();

      Modal.create({
        id: modalId,
        title: 'Clear Audit Logs',
        body: '<form id="clearLogsForm">' +
          '<div class="form-group">' +
          '<label for="logDays">Delete logs older than (days)</label>' +
          '<input type="number" id="logDays" class="form-input" value="30" min="1" required>' +
          '<small class="text-muted">Logs older than this many days will be permanently deleted</small>' +
          '</div>' +
          '<div class="admin-warning-box">' +
          '<p class="text-muted margin-0">⚠️ <strong>Warning:</strong> This action cannot be undone. Deleted logs cannot be recovered.</p>' +
          '</div>' +
          '</form>',
        footer: '<button class="btn btn-secondary" data-action="modal-cancel">Cancel</button>' +
          '<button class="btn btn-danger" data-action="admin-dashboard-confirm-clear-logs" data-modal-id="' + modalId + '">Delete Logs</button>',
        size: 'md'
      });
    },

    confirmClearLogs: function(modalId) {
      const days = document.getElementById('logDays').value;

      if (!days || days < 1) {
        Toast.error('Please enter a valid number of days');
        return;
      }

      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/logs?days=' + days, { method: 'DELETE' })
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to clear logs');
          Modal.close(modalId);
          Toast.success('Audit logs older than ' + days + ' days have been deleted');
          AdminDashboardPage.loadLogs();
        })
        .catch(function(error) {
          Toast.error('Failed to clear logs: ' + error.message);
        });
    },

    // Formatting helpers

    formatRelativeTime: function(dateStr) {
      if (!dateStr) return 'N/A';
      const now = new Date();
      const target = new Date(dateStr);
      const diff = target - now;

      if (diff < 0) return 'Overdue';

      const mins = Math.floor(diff / 60000);
      const hours = Math.floor(mins / 60);
      const days = Math.floor(hours / 24);

      if (days > 0) return 'in ' + days + 'd ' + (hours % 24) + 'h';
      if (hours > 0) return 'in ' + hours + 'h ' + (mins % 60) + 'm';
      return 'in ' + mins + 'm';
    },

    formatInterval: function(seconds) {
      if (!seconds || seconds === 0) return 'N/A';

      const minutes = Math.floor(seconds / 60);
      const hours = Math.floor(minutes / 60);
      const days = Math.floor(hours / 24);
      const weeks = Math.floor(days / 7);

      if (weeks > 0) return weeks + ' week' + (weeks > 1 ? 's' : '');
      if (days > 0) return days + ' day' + (days > 1 ? 's' : '');
      if (hours > 0) return hours + ' hour' + (hours > 1 ? 's' : '');
      if (minutes > 0) return minutes + ' minute' + (minutes > 1 ? 's' : '');
      return seconds + ' second' + (seconds > 1 ? 's' : '');
    },

    formatBytes: function(bytes) {
      if (bytes === 0) return '0 Bytes';
      const k = 1024;
      const sizes = ['Bytes', 'KB', 'MB', 'GB'];
      const i = Math.floor(Math.log(bytes) / Math.log(k));
      return Math.round(bytes / Math.pow(k, i) * 100) / 100 + ' ' + sizes[i];
    },


    // Web Settings

    saveWebSettings: function() {
      const settings = {
        title: document.getElementById('web-title').value,
        tagline: document.getElementById('web-tagline').value,
        footer: document.getElementById('web-footer').value,
        theme: document.getElementById('web-theme').value,
        page_size: parseInt(document.getElementById('web-page-size').value, 10),
        analytics: document.getElementById('web-analytics').checked
      };

      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/settings/web', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(settings)
      })
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to save settings');
          Toast.success('Web settings saved successfully!');
        })
        .catch(function(error) {
          Toast.error('Error saving web settings: ' + error.message);
        });
    },

    // Security Settings

    saveSecuritySettings: function() {
      const settings = {
        hsts_enabled: document.getElementById('sec-hsts').checked,
        csp: document.getElementById('sec-csp').value,
        blocked_ips: document.getElementById('sec-blocked-ips').value.split('\n').filter(function(ip) { return ip.trim(); }),
        require_https: document.getElementById('sec-require-https').checked
      };

      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/settings/security', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(settings)
      })
        .then(function(response) {
          if (!response.ok) throw new Error('Failed to save settings');
          Toast.success('Security settings saved successfully!');
        })
        .catch(function(error) {
          Toast.error('Error saving security settings: ' + error.message);
        });
    },

    // Database

    testDatabaseConnection: function() {
      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/database/test')
        .then(function(response) { return response.json(); })
        .then(function(result) {
          if (result.success) {
            Toast.success('Database connection successful!');
          } else {
            Toast.error('Database connection failed: ' + result.error);
          }
        })
        .catch(function(error) {
          Toast.error('Error testing database: ' + error.message);
        });
    },

    optimizeDatabase: function() {
      showConfirm('Optimize database? This may take a few moments.').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/database/optimize', { method: 'POST' })
          .then(function(response) { return response.json(); })
          .then(function(result) {
            if (result.success) {
              Toast.success('Database optimized successfully!');
            } else {
              Toast.error('Optimization failed: ' + result.error);
            }
          })
          .catch(function(error) {
            Toast.error('Error optimizing database: ' + error.message);
          });
      });
    },

    clearCache: function() {
      showConfirm('Clear all cache? This will temporarily slow down requests.').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/cache/clear', { method: 'POST' })
          .then(function(response) { return response.json(); })
          .then(function(result) {
            if (result.success) {
              Toast.success('Cache cleared successfully!');
            } else {
              Toast.error('Failed to clear cache: ' + result.error);
            }
          })
          .catch(function(error) {
            Toast.error('Error clearing cache: ' + error.message);
          });
      });
    },

    // SSL/TLS

    testSSLCertificate: function() {
      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/ssl/verify')
        .then(function(response) { return response.json(); })
        .then(function(result) {
          if (result.valid) {
            Toast.success('Certificate valid! Expires: ' + new Date(result.expires).toLocaleDateString());
          } else {
            Toast.error('Certificate invalid or expired');
          }
        })
        .catch(function(error) {
          Toast.error('Error verifying certificate: ' + error.message);
        });
    },

    obtainCertificate: function() {
      const domain = document.getElementById('ssl-domain').value;
      const email = document.getElementById('ssl-email').value;

      if (!domain || !email) {
        Toast.error('Please enter domain and email');
        return;
      }

      showConfirm('Obtain SSL certificate for ' + domain + '? This requires port 80/443 to be accessible.').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/ssl/obtain', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ domain: domain, email: email, provider: document.getElementById('ssl-provider').value })
        })
          .then(function(response) { return response.json(); })
          .then(function(result) {
            if (result.success) {
              Toast.success('Certificate obtained successfully!');
            } else {
              Toast.error('Failed to obtain certificate: ' + result.error);
            }
          })
          .catch(function(error) {
            Toast.error('Error obtaining certificate: ' + error.message);
          });
      });
    },

    renewCertificate: function() {
      showConfirm('Renew SSL certificate?').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/ssl/renew', { method: 'POST' })
          .then(function(response) { return response.json(); })
          .then(function(result) {
            if (result.success) {
              Toast.success('Certificate renewed successfully!');
            } else {
              Toast.error('Renewal failed: ' + result.error);
            }
          })
          .catch(function(error) {
            Toast.error('Error renewing certificate: ' + error.message);
          });
      });
    },

    // Backup

    createBackup: function() {
      showConfirm('Create backup now? This may take a few moments.').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/server/backup', { method: 'POST' })
          .then(function(response) { return response.json(); })
          .then(function(result) {
            if (result.success) {
              Toast.success('Backup created: ' + result.filename);
              AdminDashboardPage.loadBackupList();
            } else {
              Toast.error('Backup failed: ' + result.error);
            }
          })
          .catch(function(error) {
            Toast.error('Error creating backup: ' + error.message);
          });
      });
    },

    restoreBackup: function() {
      const fileInput = document.getElementById('backup-upload');

      if (!fileInput.files.length) {
        Toast.error('Please select a backup file');
        return;
      }

      showConfirm('⚠️ WARNING: This will replace all current data and restart the server. Continue?', 'Restore Backup').then(function(confirmed) {
        if (!confirmed) return;

        const formData = new FormData();
        formData.append('backup', fileInput.files[0]);

        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/backup/restore', {
          method: 'POST',
          body: formData
        })
          .then(function(response) { return response.json(); })
          .then(function(result) {
            if (result.success) {
              Toast.success('Backup restored! Server restarting...');
              setTimeout(function() { window.location.reload(); }, 3000);
            } else {
              Toast.error('Restore failed: ' + result.error);
            }
          })
          .catch(function(error) {
            Toast.error('Error restoring backup: ' + error.message);
          });
      });
    },

    loadBackupList: function() {
      const adminApiPath = AdminDashboardPage.getData().adminApiPath;
      fetch(adminApiPath + '/server/backup')
        .then(function(response) { return response.json(); })
        .then(function(backups) {
          const html = backups.length
            ? '<table class="admin-table-full"><thead><tr class="admin-table-head-row">' +
              '<th class="admin-table-head-cell">Filename</th>' +
              '<th class="admin-table-head-cell">Size</th>' +
              '<th class="admin-table-head-cell">Date</th>' +
              '<th class="admin-table-head-cell-right">Actions</th>' +
              '</tr></thead><tbody>' +
              backups.map(function(backup) {
                const name = Utils.escapeAttr(backup.filename);
                const encodedName = encodeURIComponent(backup.filename);
                return '<tr class="admin-table-body-row">' +
                  '<td class="admin-table-body-cell admin-logs-cell-mono">' + name + '</td>' +
                  '<td class="admin-table-body-cell">' + AdminDashboardPage.formatBytes(backup.size) + '</td>' +
                  '<td class="admin-table-body-cell">' + new Date(backup.created).toLocaleString() + '</td>' +
                  '<td class="admin-table-body-cell-right">' +
                  '<a href="' + adminApiPath + '/server/backup/' + encodedName + '/download" class="btn btn-sm btn-primary">Download</a>' +
                  '<button data-action="admin-dashboard-delete-backup" data-filename="' + name + '" class="btn btn-sm btn-danger">Delete</button>' +
                  '</td></tr>';
              }).join('') +
              '</tbody></table>'
            : '<p class="text-muted admin-loading-text">No backups available</p>';

          document.getElementById('backup-list').innerHTML = html;
        })
        .catch(function() {
          document.getElementById('backup-list').innerHTML = '<p class="admin-error-text">Error loading backups</p>';
        });
    },

    deleteBackup: function(filename) {
      showConfirm('Delete backup ' + filename + '?', 'Delete Backup').then(function(confirmed) {
        if (!confirmed) return;
        const adminApiPath = AdminDashboardPage.getData().adminApiPath;
        fetch(adminApiPath + '/server/backup/' + filename, { method: 'DELETE' })
          .then(function(response) { return response.json(); })
          .then(function(result) {
            if (result.success) {
              Toast.success('Backup deleted');
              AdminDashboardPage.loadBackupList();
            } else {
              Toast.error('Failed to delete backup: ' + result.error);
            }
          })
          .catch(function(error) {
            Toast.error('Error deleting backup: ' + error.message);
          });
      });
    },

    init: function() {
      if (!document.getElementById('admin-dashboard-data')) return;

      AdminDashboardPage.loadUsers();

      const settingsList = document.getElementById('settings-list');
      if (settingsList) {
        settingsList.addEventListener('change', function(e) {
          const input = e.target.closest('[data-key]');
          if (!input) return;
          if (input.type === 'checkbox') {
            const label = input.closest('.custom-checkbox');
            const labelSpan = label ? label.querySelector('.checkbox-label') : null;
            if (labelSpan) labelSpan.textContent = input.checked ? 'Enabled' : 'Disabled';
          }
          AdminDashboardPage.markSettingChanged(input.dataset.key);
        });
      }
    }
  };

  const SetupTokenPage = {
    strings: null,

    getStrings: function() {
      if (!SetupTokenPage.strings) {
        const el = document.getElementById('setup-token-data');
        SetupTokenPage.strings = el ? JSON.parse(el.textContent) : {};
      }
      return SetupTokenPage.strings;
    },

    showError: function(errorMsg, text) {
      errorMsg.textContent = text;
      errorMsg.classList.add('edit-error-message');
    },

    submit: function(form) {
      const strings = SetupTokenPage.getStrings();
      const errorMsg = document.getElementById('error-message');
      const pathsElement = document.getElementById('api-paths-data');
      const token = form.querySelector('#setup_token').value.trim().toLowerCase();

      errorMsg.classList.remove('edit-error-message');

      if (!/^[a-f0-9]{32}$/.test(token)) {
        SetupTokenPage.showError(errorMsg, strings.invalidFormat);
        window.setFormBusy(form, false);
        return;
      }

      window.setFormBusy(form, true, strings.verifying);

      const restore = function(text) {
        SetupTokenPage.showError(errorMsg, text);
        window.setFormBusy(form, false);
      };

      let adminAPIPath = '';
      try {
        adminAPIPath = JSON.parse(pathsElement.textContent).admin;
      } catch (_) {
        restore(strings.networkError);
        return;
      }
      if (!adminAPIPath) {
        restore(strings.networkError);
        return;
      }

      fetch(adminAPIPath.replace(/\/$/, '') + '/setup/verify', {
        method: 'POST',
        headers: {
          'Accept': 'application/json',
          'Content-Type': 'application/json',
          'Authorization': 'Bearer ' + token
        },
        body: '{}'
      })
        .then(function(response) {
          return response.json().then(function(result) {
            if (response.ok) {
              form.submit();
            } else {
              restore(result.error || strings.invalidToken);
            }
          });
        })
        .catch(function() {
          restore(strings.networkError);
        });
    },

    init: function() {
      const form = document.getElementById('token-form');
      if (!form || !document.getElementById('setup-token-data')) return;
      form.addEventListener('submit', function(e) {
        e.preventDefault();
        SetupTokenPage.submit(form);
      });
    }
  };

  const LoginPage = {
    strings: null,

    getStrings: function() {
      if (!LoginPage.strings) {
        const el = document.getElementById('login-data');
        LoginPage.strings = el ? JSON.parse(el.textContent) : {};
      }
      return LoginPage.strings;
    },

    init: function() {
      const toggleLink = document.getElementById('toggleRecoveryKey');
      const input = document.getElementById('two_factor_code');
      const label = document.getElementById('twoFactorLabel');
      const flag = document.getElementById('use_recovery_key');
      if (!toggleLink || !input || !label || !flag) return;

      const strings = LoginPage.getStrings();
      let usingRecoveryKey = false;

      toggleLink.addEventListener('click', function(e) {
        e.preventDefault();
        usingRecoveryKey = !usingRecoveryKey;

        if (usingRecoveryKey) {
          label.textContent = strings.recoveryKeyLabel;
          input.placeholder = strings.recoveryKeyPlaceholder;
          input.maxLength = 19;
          toggleLink.textContent = strings.useAuthenticatorCodeLink;
          flag.value = 'true';
        } else {
          label.textContent = strings.twoFactorCodeLabel;
          input.placeholder = strings.twoFactorCodePlaceholder;
          input.maxLength = 6;
          toggleLink.textContent = strings.useRecoveryKeyLink;
          flag.value = 'false';
        }

        input.value = '';
        input.focus();
      });
    }
  };

  const IndexPage = {
    strings: null,

    unitsParam: function() {
      const units = document.getElementById('units-select').value;
      return units !== 'imperial' ? '?units=' + encodeURIComponent(units) : '';
    },

    showError: function(node) {
      const form = document.querySelector('form');
      form.parentNode.insertBefore(node, form.nextSibling);
      setTimeout(function() { node.remove(); }, 6000);
    },

    getPosition: function(options) {
      return new Promise(function(resolve, reject) {
        navigator.geolocation.getCurrentPosition(resolve, reject, options);
      });
    },

    locate: function() {
      const strings = IndexPage.strings;
      const button = document.getElementById('location-btn');
      if (!button) return;

      const originalText = button.textContent;
      button.textContent = '📍 ' + strings.getting;
      button.disabled = true;

      if (!navigator.geolocation) {
        IndexPage.ipFallback(button, originalText);
        return;
      }

      const forceRefresh = button.dataset.forceRefresh === 'true';
      button.dataset.forceRefresh = 'false';
      button.textContent = '📍 ' + strings.gps;

      IndexPage.getPosition({
        timeout: forceRefresh ? 30000 : 20000,
        enableHighAccuracy: true,
        maximumAge: forceRefresh ? 0 : 60000
      })
        .then(function(position) {
          if (position.coords.accuracy > 1000) {
            button.textContent = '📍 ' + strings.lowAccuracy;
          }
          return position;
        })
        .catch(function() {
          button.textContent = '📍 ' + strings.locating;
          return IndexPage.getPosition({
            timeout: 12000,
            enableHighAccuracy: false,
            maximumAge: 600000
          });
        })
        .then(function(position) {
          const lat = position.coords.latitude.toFixed(4);
          const lon = position.coords.longitude.toFixed(4);
          button.textContent = '📍 ' + strings.found;
          const target = window.location.origin + '/' + lat + ',' + lon + IndexPage.unitsParam();
          setTimeout(function() { window.location.href = target; }, 500);
        })
        .catch(function() {
          IndexPage.ipFallback(button, originalText);
        });
    },

    ipFallback: function(button, originalText) {
      const strings = IndexPage.strings;
      button.textContent = '📍 ' + strings.ipLocation;

      fetch('/api/v1/weather/locations')
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (!data.location || !data.location.shortName) throw new Error(strings.locationUnavailable);
          const target = window.location.origin + '/' +
            data.location.shortName.replace(/ /g, '+') + IndexPage.unitsParam();
          button.textContent = '📍 ' + strings.found;
          setTimeout(function() { window.location.href = target; }, 800);
        })
        .catch(function() {
          button.textContent = originalText;
          button.disabled = false;

          const input = document.querySelector('input[name="location"]');
          const current = (input && input.value) || strings.approximateLocation;
          const notice = document.createElement('div');
          notice.className = 'status-info';
          notice.innerHTML = '📍 ' + Utils.escapeHtml(strings.locationNotAvailable) + '<br>' +
            Utils.escapeHtml(strings.locationPrefilled) + ' <strong>' + Utils.escapeHtml(current) + '</strong>';
          IndexPage.showError(notice);
        });
    },

    hideAutocomplete: function() {
      document.getElementById('autocomplete-dropdown').hidden = true;
    },

    showAutocomplete: function(results) {
      const dropdown = document.getElementById('autocomplete-dropdown');
      dropdown.innerHTML = '';

      results.forEach(function(result) {
        const item = document.createElement('div');
        item.className = 'autocomplete-item';
        item.innerHTML =
          '<div class="city-name">' + Utils.escapeHtml(result.shortName || result.name) + '</div>' +
          '<div class="location-details">' + Utils.escapeHtml(result.fullName) + '</div>';

        item.addEventListener('click', function() {
          document.getElementById('location-input').value = result.shortName || result.name;
          IndexPage.hideAutocomplete();
          const coords = result.latitude.toFixed(4) + ',' + result.longitude.toFixed(4);
          window.location.href = window.location.origin + '/' + coords + IndexPage.unitsParam();
        });

        dropdown.appendChild(item);
      });

      dropdown.hidden = false;
    },

    searchLocations: function(query) {
      const base = (window.API_PATHS && window.API_PATHS.base) || '/api/v1';
      fetch(base + '/search?q=' + encodeURIComponent(query))
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (data.results && data.results.length > 0) {
            IndexPage.showAutocomplete(data.results);
          } else {
            IndexPage.hideAutocomplete();
          }
        })
        .catch(function() {
          IndexPage.hideAutocomplete();
        });
    },

    bindForm: function(locationInput, weatherForm) {
      weatherForm.addEventListener('submit', function(e) {
        e.preventDefault();
        const location = locationInput.value.trim().replace(/ /g, '+');
        window.location.href = window.location.origin + '/' + location + IndexPage.unitsParam();
      });

      let autocompleteTimeout;
      locationInput.addEventListener('input', function() {
        const query = this.value.trim();
        clearTimeout(autocompleteTimeout);
        if (query.length < 3) {
          IndexPage.hideAutocomplete();
          return;
        }
        autocompleteTimeout = setTimeout(function() {
          IndexPage.searchLocations(query);
        }, 300);
      });

      document.addEventListener('click', function(e) {
        if (!e.target.closest('#location-input') && !e.target.closest('#autocomplete-dropdown')) {
          IndexPage.hideAutocomplete();
        }
      });
    },

    bindLocationButton: function(locationBtn) {
      let lastTap = 0;
      let tapTimeout;

      locationBtn.addEventListener('click', function(e) {
        e.preventDefault();
        const now = Date.now();
        const tapLength = now - lastTap;
        clearTimeout(tapTimeout);

        if (tapLength < 500 && tapLength > 0) {
          this.dataset.forceRefresh = 'true';
          this.textContent = '🔄 ' + IndexPage.strings.forceRefresh;
          IndexPage.locate();
        } else {
          tapTimeout = setTimeout(IndexPage.locate, 250);
        }

        lastTap = now;
      });

      locationBtn.title = IndexPage.strings.locationBtnTooltip;
    },

    init: function() {
      const data = document.getElementById('index-data');
      const weatherForm = document.getElementById('weather-form');
      const locationInput = document.getElementById('location-input');
      if (!data || !weatherForm || !locationInput) return;

      IndexPage.strings = JSON.parse(data.textContent);

      if (!locationInput.value) locationInput.focus();
      IndexPage.bindForm(locationInput, weatherForm);

      const locationBtn = document.getElementById('location-btn');
      if (locationBtn) IndexPage.bindLocationButton(locationBtn);
    }
  };

  const MoonPage = {
    strings: null,

    unitsParam: function() {
      const units = document.getElementById('moon-units-select').value;
      return units !== 'imperial' ? '?units=' + encodeURIComponent(units) : '';
    },

    navigate: function(path) {
      window.location.href = window.location.origin + '/moon/' + path + MoonPage.unitsParam();
    },

    hideAutocomplete: function() {
      const dropdown = document.getElementById('moon-autocomplete-dropdown');
      if (!dropdown) return;
      dropdown.hidden = true;
      dropdown.innerHTML = '';
    },

    showAutocomplete: function(results) {
      const dropdown = document.getElementById('moon-autocomplete-dropdown');
      dropdown.innerHTML = '';

      results.forEach(function(result) {
        const item = document.createElement('div');
        item.className = 'autocomplete-item';
        const region = result.admin1 ? result.admin1 + ', ' : '';
        item.innerHTML =
          '<span class="autocomplete-item city-name">' + Utils.escapeHtml(result.name) + '</span>' +
          '<span class="autocomplete-item location-details">' +
          Utils.escapeHtml(region + result.countryCode) + '</span>';

        item.addEventListener('click', function() {
          MoonPage.hideAutocomplete();
          MoonPage.navigate(result.latitude.toFixed(4) + ',' + result.longitude.toFixed(4));
        });

        dropdown.appendChild(item);
      });

      dropdown.hidden = false;
    },

    searchLocations: function(query) {
      fetch(MoonPage.strings.apiPath + '/search?q=' + encodeURIComponent(query))
        .then(function(response) { return response.json(); })
        .then(function(data) {
          if (data.results && data.results.length > 0) {
            MoonPage.showAutocomplete(data.results);
          } else {
            MoonPage.hideAutocomplete();
          }
        })
        .catch(function() {
          MoonPage.hideAutocomplete();
        });
    },

    locate: function(button) {
      const strings = MoonPage.strings;
      const originalText = button.textContent;
      button.disabled = true;
      button.textContent = '📍 ' + strings.gettingLocation;

      new Promise(function(resolve, reject) {
        if (!navigator.geolocation) {
          reject(new Error('unsupported'));
          return;
        }
        navigator.geolocation.getCurrentPosition(resolve, reject, {
          timeout: 10000,
          enableHighAccuracy: true
        });
      })
        .then(function(position) {
          button.textContent = '📍 ' + strings.foundLocation;
          const coords = position.coords.latitude.toFixed(4) + ',' + position.coords.longitude.toFixed(4);
          setTimeout(function() { MoonPage.navigate(coords); }, 500);
        })
        .catch(function() {
          fetch('/api/v1/weather/locations')
            .then(function(response) { return response.json(); })
            .then(function(data) {
              if (!data.location || !data.location.shortName) throw new Error('no location');
              button.textContent = '📍 ' + strings.foundLocation;
              const detected = data.location.shortName.replace(/ /g, '+');
              setTimeout(function() { MoonPage.navigate(detected); }, 500);
            })
            .catch(function() {
              button.textContent = originalText;
              button.disabled = false;
              showAlert(strings.locationError);
            });
        });
    },

    init: function() {
      const data = document.getElementById('moon-data');
      if (!data) return;

      MoonPage.strings = JSON.parse(data.textContent);

      const moonForm = document.getElementById('moon-form');
      const locationInput = document.getElementById('moon-location-input');
      const locationBtn = document.getElementById('moon-location-btn');

      if (moonForm) {
        moonForm.addEventListener('submit', function(e) {
          e.preventDefault();
          const location = locationInput.value.trim();
          if (!location) {
            window.location.href = window.location.origin + '/moon';
            return;
          }
          MoonPage.navigate(location.replace(/ /g, '+'));
        });
      }

      if (locationBtn) {
        locationBtn.addEventListener('click', function() {
          MoonPage.locate(this);
        });
      }

      if (locationInput) {
        let autocompleteTimeout;
        locationInput.addEventListener('input', function(e) {
          clearTimeout(autocompleteTimeout);
          const query = e.target.value.trim();
          if (query.length < 2) {
            MoonPage.hideAutocomplete();
            return;
          }
          autocompleteTimeout = setTimeout(function() {
            MoonPage.searchLocations(query);
          }, 300);
        });

        document.addEventListener('click', function(e) {
          if (!e.target.closest('#moon-location-input') && !e.target.closest('#moon-autocomplete-dropdown')) {
            MoonPage.hideAutocomplete();
          }
        });
      }
    }
  };

  const PasskeyLoginPage = {
    normalizeRequestOptions: function(options) {
      const publicKey = options.publicKey || options;
      publicKey.challenge = AdminPasskeyLoginPage.base64urlToBuffer(publicKey.challenge);
      if (Array.isArray(publicKey.allowCredentials)) {
        publicKey.allowCredentials = publicKey.allowCredentials.map(function(credential) {
          return Object.assign({}, credential, {
            id: AdminPasskeyLoginPage.base64urlToBuffer(credential.id)
          });
        });
      }
      return publicKey;
    },

    serializeAssertion: function(assertion) {
      const encode = AdminPasskeyLoginPage.bufferToBase64url;
      return {
        id: assertion.id,
        rawId: encode(assertion.rawId),
        type: assertion.type,
        response: {
          authenticatorData: encode(assertion.response.authenticatorData),
          clientDataJSON: encode(assertion.response.clientDataJSON),
          signature: encode(assertion.response.signature),
          userHandle: assertion.response.userHandle ? encode(assertion.response.userHandle) : null
        }
      };
    },

    start: function(status, strings) {
      if (!window.PublicKeyCredential || !navigator.credentials || !navigator.credentials.get) {
        status.className = 'alert alert-error';
        status.textContent = strings.unsupportedBrowser;
        return;
      }

      fetch('/api/v1/server/auth/passkey/challenge', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}'
      })
        .then(function(response) {
          return response.json().then(function(payload) {
            if (!response.ok || !payload.ok) throw new Error(payload.error || strings.failedStart);
            status.textContent = strings.touchPrompt;
            return navigator.credentials.get({
              publicKey: PasskeyLoginPage.normalizeRequestOptions(payload.options)
            });
          });
        })
        .then(function(credential) {
          if (!credential) throw new Error(strings.cancelled);
          return fetch('/api/v1/server/auth/passkey/verify', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(PasskeyLoginPage.serializeAssertion(credential))
          });
        })
        .then(function(response) {
          return response.json().then(function(payload) {
            if (!response.ok || !payload.ok) throw new Error(payload.error || strings.failedVerify);
            status.className = 'alert alert-success';
            status.textContent = strings.successRedirecting;
            window.location.href = '/users/dashboard';
          });
        })
        .catch(function(error) {
          status.className = 'alert alert-error';
          status.textContent = error.message || strings.failedGeneric;
        });
    },

    init: function() {
      const status = document.getElementById('passkeyStatus');
      const data = document.getElementById('passkey-login-data');
      if (!status || !data) return;
      PasskeyLoginPage.start(status, JSON.parse(data.textContent));
    }
  };

  const RegisterPage = {
    init: function() {
      const password = document.getElementById('password');
      const bar = document.getElementById('strengthBar');
      const indicator = document.getElementById('password-strength-indicator');
      const data = document.getElementById('register-data');
      if (!password || !bar || !indicator || !data) return;

      const strings = JSON.parse(data.textContent);

      password.addEventListener('input', function() {
        const value = password.value;
        let strength = 0;
        if (value.length >= 8) strength++;
        if (/[a-z]/.test(value) && /[A-Z]/.test(value)) strength++;
        if (/[0-9]/.test(value)) strength++;
        if (/[^a-zA-Z0-9]/.test(value)) strength++;

        const level = strength <= 1 ? 'weak' : (strength <= 3 ? 'medium' : 'strong');
        bar.className = 'password-strength-bar password-strength-bar--' + level;
        bar.setAttribute('aria-valuenow', strength);
        indicator.textContent = strings[level];
      });
    }
  };

  document.addEventListener('DOMContentLoaded', function() {
    IndexPage.init();
    MoonPage.init();
    RegisterPage.init();
    LoginPage.init();
    PasskeyLoginPage.init();
    SetupTokenPage.init();
    AdminSettingsPage.init();
    AdminDatabasePage.init();
    AdminBackupPage.init();
    AdminEmailEditorPage.init();
    AdminEmailPage.init();
    AdminLogsPage.init();
    AdminMetricsPage.init();
    AdminNotificationsPage.init();
    AdminPasskeyLoginPage.init();
    AdminSecurityPage.init();
    AdminSslPage.init();
    AdminSystemPage.init();
    AddLocationPage.init();
    initializeEarthquakeMaps();
    EditLocationPage.init();
    HealthzPage.init();
    AdminWebPage.init();
    AdminTorPage.init();
    AdminDashboardPage.init();
    LoadingPage.init();
    SecurityPage.init();
    SettingsTokensPage.init();
    SettingsPage.init();
    ProfilePage.init();
    NotificationsListPage.init();

    document.addEventListener('click', function(e) {
      const btn = e.target.closest('[data-action]');
      if (!btn) return;
      if (btn.type === 'submit' && btn.form) return;

      switch (btn.dataset.action) {
        case 'add-oidc-provider':
          AdminAuthSettings.addOIDCProvider();
          break;
        case 'remove-oidc-provider':
          AdminAuthSettings.removeOIDCProvider(btn);
          break;
        case 'switch-settings-tab':
          AdminSettingsPage.switchTab(btn, btn.dataset.tab);
          break;
        case 'navigate':
          window.location.href = btn.dataset.href;
          break;
        case 'toggle-nav-section':
          AdminNavPage.toggleSection(btn);
          break;
        case 'stop-propagation':
          break;
        case 'earthquake-focus-map':
          EarthquakePage.focusEarthquake(Number(btn.dataset.lat), Number(btn.dataset.lng));
          break;
        case 'earthquake-toggle-details': {
          const item = btn.closest('.earthquake-item');
          const details = item && item.querySelector('.eq-details');
          if (details) {
            details.hidden = !details.hidden;
            btn.setAttribute('aria-expanded', String(!details.hidden));
          }
          break;
        }
        case 'edit-location-delete':
          EditLocationPage.handleDelete();
          break;
        case 'admin-web-preview-security':
          AdminWebPage.previewSecurityTxt();
          break;
        case 'admin-tor-disable':
          AdminTorPage.disableTor();
          break;
        case 'admin-tor-show-regenerate-modal':
          AdminTorPage.showRegenerateModal();
          break;
        case 'admin-tor-enable':
          AdminTorPage.enableTor();
          break;
        case 'admin-tor-generate-vanity':
          AdminTorPage.generateVanity();
          break;
        case 'admin-tor-cancel-vanity':
          AdminTorPage.cancelVanity();
          break;
        case 'admin-tor-apply-vanity':
          AdminTorPage.applyVanity();
          break;
        case 'admin-tor-export-keys':
          AdminTorPage.exportKeys();
          break;
        case 'admin-tor-confirm-regenerate':
          AdminTorPage.confirmRegenerate();
          break;
        case 'admin-tor-close-regenerate-modal':
          AdminTorPage.closeRegenerateModal();
          break;
        case 'delete-admin-passkey':
          AdminSecurityPage.deleteAdminPasskey(btn.dataset.passkeyId, btn.dataset.passkeyName);
          break;
        case 'refresh-system-info':
          AdminSystemPage.refreshSystemInfo();
          break;
        case 'trigger-gc':
          AdminSystemPage.triggerGC();
          break;
        case 'refresh-resource-usage':
          AdminSystemPage.refreshResourceUsage();
          break;
        case 'reload-config':
          AdminSystemPage.reloadConfig();
          break;
        case 'view-all-routes':
          AdminSystemPage.viewAllRoutes();
          break;
        case 'export-system-info':
          AdminSystemPage.exportSystemInfo();
          break;
        case 'reset-admin-notification-prefs':
          AdminNotificationsPage.loadPreferences();
          break;
        case 'db-refresh-stats':
          AdminDatabasePage.refreshStats();
          break;
        case 'db-optimize':
          AdminDatabasePage.optimizeDatabase();
          break;
        case 'db-vacuum':
          AdminDatabasePage.vacuumDatabase();
          break;
        case 'db-test-connection':
          AdminDatabasePage.testConnection();
          break;
        case 'db-clear-cache':
          AdminDatabasePage.clearCache();
          break;
        case 'db-refresh-cache-stats':
          AdminDatabasePage.refreshCacheStats();
          break;
        case 'db-toggle-password':
          AdminDatabasePage.togglePasswordVisibility();
          break;
        case 'db-test-connection-config':
          AdminDatabasePage.testDatabaseConnectionConfig();
          break;
        case 'db-cancel-config':
          AdminDatabasePage.cancelDatabaseConfig();
          break;
        case 'modal-close':
        case 'modal-cancel': {
          const overlay = btn.closest('.modal-overlay');
          if (overlay) Modal.close(overlay.id);
          break;
        }
        case 'add-location-use-current':
          AddLocationPage.useCurrentLocation();
          break;
        case 'add-location-switch-tab':
          AddLocationPage.switchTab(btn.dataset.tab, btn);
          break;
        case 'add-location-lookup-zip':
          AddLocationPage.lookupZipCode();
          break;
        case 'add-location-lookup-coords':
          AddLocationPage.lookupCoordinates();
          break;
        case 'add-location-reset':
          AddLocationPage.resetForm();
          break;
        case 'add-location-select-result':
          AddLocationPage.selectSearchResult(parseInt(btn.dataset.index, 10));
          break;
        case 'toast-dismiss': {
          const toast = btn.closest('.toast');
          if (toast) Toast.dismiss(toast.id);
          break;
        }
        case 'alert-dismiss': {
          const alertEl = btn.closest('.alert');
          if (alertEl) Alert.dismiss(alertEl.id);
          break;
        }
        // Server-rendered flash markup carries no id, so remove the node directly.
        case 'dismiss-flash': {
          const flashEl = btn.closest('.flash-alert');
          if (flashEl) flashEl.remove();
          break;
        }
        case 'dialog-alert-ok': {
          const overlay = btn.closest('.modal-overlay');
          if (overlay) Modal.close(overlay.id);
          if (window._alertResolve) window._alertResolve();
          break;
        }
        case 'dialog-confirm-cancel': {
          const overlay = btn.closest('.modal-overlay');
          if (overlay) Modal.close(overlay.id);
          if (window._confirmResolve) window._confirmResolve(false);
          break;
        }
        case 'dialog-confirm-ok': {
          const overlay = btn.closest('.modal-overlay');
          if (overlay) Modal.close(overlay.id);
          if (window._confirmResolve) window._confirmResolve(true);
          break;
        }
        case 'dialog-prompt-cancel': {
          const overlay = btn.closest('.modal-overlay');
          if (overlay) Modal.close(overlay.id);
          if (window._promptResolve) window._promptResolve(null);
          break;
        }
        case 'dialog-prompt-ok': {
          const overlay = btn.closest('.modal-overlay');
          const input = document.getElementById(btn.dataset.inputId);
          const value = input ? input.value : null;
          if (overlay) Modal.close(overlay.id);
          if (window._promptResolve) window._promptResolve(value);
          break;
        }
        case 'admin-dashboard-switch-tab':
          AdminDashboardPage.switchTab(btn.dataset.tab);
          break;
        case 'admin-dashboard-show-add-user-modal':
          AdminDashboardPage.showAddUserModal();
          break;
        case 'admin-dashboard-edit-admin-user':
          AdminDashboardPage.editAdminUser(btn.dataset.userId, btn.dataset.userEmail);
          break;
        case 'admin-dashboard-delete-user':
          AdminDashboardPage.deleteUser(btn.dataset.userId);
          break;
        case 'admin-dashboard-update-admin-user':
          AdminDashboardPage.updateAdminUser(btn.dataset.userId, btn.dataset.modalId);
          break;
        case 'admin-dashboard-create-user-from-modal':
          AdminDashboardPage.createUserFromModal(btn.dataset.modalId);
          break;
        case 'admin-dashboard-apply-all-settings':
          AdminDashboardPage.applyAllSettings();
          break;
        case 'admin-dashboard-revoke-token':
          AdminDashboardPage.revokeToken(btn.dataset.tokenId);
          break;
        case 'admin-dashboard-show-generate-token-modal':
          AdminDashboardPage.showGenerateTokenModal();
          break;
        case 'admin-dashboard-generate-token-from-modal':
          AdminDashboardPage.generateTokenFromModal(btn.dataset.modalId);
          break;
        case 'admin-dashboard-copy-token':
          AdminDashboardPage.copyToken(btn.dataset.token);
          break;
        case 'admin-dashboard-clear-audit-logs':
          AdminDashboardPage.clearAuditLogs();
          break;
        case 'admin-dashboard-confirm-clear-logs':
          AdminDashboardPage.confirmClearLogs(btn.dataset.modalId);
          break;
        case 'admin-dashboard-save-web-settings':
          AdminDashboardPage.saveWebSettings();
          break;
        case 'admin-dashboard-save-security-settings':
          AdminDashboardPage.saveSecuritySettings();
          break;
        case 'admin-dashboard-test-database-connection':
          AdminDashboardPage.testDatabaseConnection();
          break;
        case 'admin-dashboard-optimize-database':
          AdminDashboardPage.optimizeDatabase();
          break;
        case 'admin-dashboard-clear-cache':
          AdminDashboardPage.clearCache();
          break;
        case 'admin-dashboard-test-ssl-certificate':
          AdminDashboardPage.testSSLCertificate();
          break;
        case 'admin-dashboard-obtain-certificate':
          AdminDashboardPage.obtainCertificate();
          break;
        case 'admin-dashboard-renew-certificate':
          AdminDashboardPage.renewCertificate();
          break;
        case 'admin-dashboard-create-backup':
          AdminDashboardPage.createBackup();
          break;
        case 'admin-dashboard-restore-backup':
          AdminDashboardPage.restoreBackup();
          break;
        case 'admin-dashboard-delete-backup':
          AdminDashboardPage.deleteBackup(btn.dataset.filename);
          break;
        case 'loading-retry':
          LoadingPage.retryConnection();
          break;
        case 'nav-dropdown-toggle':
          Dropdown.toggle(btn.dataset.dropdownId, btn.dataset.triggerId);
          break;
        case 'nav-notifications-mark-all-read':
          Notifications.markAllRead();
          break;
        case 'regenerate-recovery-keys':
          SecurityPage.regenerateRecoveryKeys(btn);
          break;
        case 'disable-2fa':
          SecurityPage.disable2FA();
          break;
        case 'enable-2fa':
          SecurityPage.enable2FA();
          break;
        case 'close-setup-2fa-modal':
          SecurityPage.closeSetupModal();
          break;
        case 'setup-2fa-next-step':
          SecurityPage.nextSetupStep();
          break;
        case 'setup-2fa-prev-step':
          SecurityPage.prevSetupStep();
          break;
        case 'download-recovery-keys':
          SecurityPage.downloadRecoveryKeys();
          break;
        case 'finish-2fa-setup':
          SecurityPage.finishSetup();
          break;
        case 'close-disable-2fa-modal':
          SecurityPage.closeDisableModal();
          break;
        case 'tokens-show-new-modal':
          SettingsTokensPage.showNewModal();
          break;
        case 'tokens-close-new-modal':
          SettingsTokensPage.closeNewModal();
          break;
        case 'tokens-close-created-modal':
          SettingsTokensPage.closeCreatedModal();
          break;
        case 'tokens-copy-created':
          SettingsTokensPage.copyCreatedToken();
          break;
        case 'tokens-revoke':
          SettingsTokensPage.revokeToken(btn.dataset.tokenId);
          break;
        case 'settings-reset-form':
          SettingsPage.resetForm();
          break;
        case 'profile-reset-form':
          ProfilePage.resetForm();
          break;
        case 'notifications-list-mark-read':
          NotificationsListPage.markAsRead(btn.dataset.id);
          break;
        case 'notifications-list-delete':
          NotificationsListPage.deleteNotification(btn.dataset.id);
          break;
      }
    });
  });

  window.AdminAuthSettings = AdminAuthSettings;

  /**
   * Confirmation dialog (replaces JS alerts per AI.md PART 18)
   */
  window.confirmAction = function(message, callback) {
    Modal.create({
      title: 'Confirm Action',
      body: `<p class="modal-body-text">${Utils.escapeHtml(message)}</p>`,
      footer: `
        <button class="btn btn-secondary" data-action="modal-cancel">Cancel</button>
        <button class="btn btn-danger" id="confirmActionBtn">Confirm</button>
      `,
      size: 'sm',
      onClose: function() {}
    });

    // Set up confirm button handler after modal is created
    setTimeout(function() {
      const confirmBtn = document.getElementById('confirmActionBtn');
      if (confirmBtn) {
        confirmBtn.addEventListener('click', function() {
          const overlay = this.closest('.modal-overlay');
          if (overlay) Modal.close(overlay.id);
          if (callback) callback();
        });
      }
    }, 50);
  };

  // ============================================
  // ADMIN SIDEBAR STATE (AI.md PART 17)
  // "Remember state | Persist expanded/collapsed state"
  // ============================================

  /**
   * Persists which admin sidebar sections are collapsed. The markup renders
   * the server-known state on every load, so navigation works with JavaScript
   * disabled; this only records the admin's later choices. The stored value
   * is a UI preference, never a session token.
   */
  const AdminNavPage = {
    /**
     * Persist the sidebar's collapsed sections to the server after a toggle.
     * The cookie stays HttpOnly, so the list is POSTed to the session-auth
     * admin route and the next server render reads it back. Failure to save
     * only costs the preference; the section already toggled correctly.
     */
    toggleSection: function(btn) {
      const nav = document.getElementById('admin-nav');
      if (!nav) return;

      const url = nav.dataset.navStateUrl;
      if (!url) return;

      const collapsed = [];
      nav.querySelectorAll('[data-nav-section]').forEach(section => {
        if (!section.open) collapsed.push(section.dataset.navSection);
      });

      fetch(url, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': nav.dataset.navStateCsrf || ''
        },
        body: JSON.stringify({ collapsed: collapsed })
      }).catch(function() {
        return;
      });
    }
  };

  // Expose AdminPanel
  window.AdminPanel = AdminPanel;

  // Initialize admin panel if on admin page
  if (document.querySelector('.admin-sidebar')) {
    AdminPanel.init();
  }

  // ============================================
  // THEME SYSTEM (AI.md PART 16)
  // Dark theme is DEFAULT per AI.md spec
  // ============================================

  // Cycle order per AI.md PART 16: dark -> light -> auto -> dark
  const THEME_CYCLE = ['dark', 'light', 'auto'];

  const Theme = {
    // Available themes: dark (default), light, auto
    THEMES: THEME_CYCLE,
    COOKIE_NAME: 'theme',

    /**
     * Read a cookie value by name (AI.md PART 16: theme preference is
     * persisted server-readable in the theme cookie, never localStorage)
     */
    getCookie: function(name) {
      var match = document.cookie.match(new RegExp('(?:^|; )' + name + '=([^;]*)'));
      return match ? decodeURIComponent(match[1]) : null;
    },

    /**
     * Write the theme cookie - mirrors what SetThemeHandler (POST /theme)
     * would set server-side, so the class swaps instantly without a
     * reload while staying server-readable on the next navigation
     */
    setCookie: function(theme) {
      if (document.documentElement.dataset.gpcOptOut === 'true') {
        return;
      }
      var secure = window.location.protocol === 'https:' ? '; Secure' : '';
      document.cookie = this.COOKIE_NAME + '=' + encodeURIComponent(theme) +
        '; path=/; max-age=31536000; SameSite=Strict' + secure;
    },

    /**
     * Get the LIVE theme from the theme-* class the server rendered on
     * <html> (AI.md PART 16). The class is the single source of truth
     * because it also reflects switches this script already applied in
     * the current page view - the cookie and a form's hidden value are
     * both stale after the first JS-driven switch, which is exactly what
     * makes a hardcoded next-target stick after one click.
     */
    get: function() {
      var match = document.documentElement.className.match(/theme-(dark|light|auto)/);
      return match ? match[1] : 'dark';
    },

    /**
     * Set theme and persist to the theme cookie (server-readable)
     */
    set: function(theme) {
      if (!this.THEMES.includes(theme)) {
        theme = 'dark';
      }
      this.setCookie(theme);
      this.apply(theme);
      Utils.dispatchEvent('theme:changed', { theme });
    },

    /**
     * Apply theme to document
     */
    apply: function(theme) {
      // Theme tokens resolve auto mode and keep browser chrome in sync.
      var root = document.documentElement;
      THEME_CYCLE.forEach(function(name) {
        root.classList.remove('theme-' + name);
      });
      root.classList.add('theme-' + theme);
      // Update theme-color meta tag
      var themeColor = getComputedStyle(document.documentElement).getPropertyValue('--color-bg').trim();
      var metaThemeColor = document.querySelector('meta[name="theme-color"]');
      if (metaThemeColor) {
        metaThemeColor.setAttribute('content', themeColor);
      }
      // Update active button in profile dropdown
      this.updateActiveButton(theme);
    },

    /**
     * Update active theme button in profile dropdown
     */
    updateActiveButton: function(theme) {
      // Mark the selected theme for assistive technology and styling.
      document.querySelectorAll('.theme-btn, .theme-toggle-inline .theme-button').forEach(function(btn) {
        btn.setAttribute('aria-pressed', 'false');
      });
      // Add active class to the button representing the current theme:
      // data-theme on the dropdown buttons, value on the guest 3-button form
      var activeBtn = document.querySelector('.theme-btn[data-theme="' + theme + '"]') ||
        document.querySelector('.theme-toggle-inline .theme-button[value="' + theme + '"]');
      if (activeBtn) {
        activeBtn.setAttribute('aria-pressed', 'true');
      }
    },

    /**
     * Toggle between dark and light themes
     */
    toggle: function() {
      var current = this.get();
      var next = current === 'dark' ? 'light' : 'dark';
      this.set(next);
      return next;
    },

    /**
     * Cycle through all themes: dark -> light -> auto -> dark
     */
    cycle: function() {
      var current = this.get();
      var index = this.THEMES.indexOf(current);
      var next = this.THEMES[(index + 1) % this.THEMES.length];
      this.set(next);
      return next;
    },

    /**
     * Initialize theme system
     */
    init: function() {
      // The server already rendered the correct theme-* class on <html>;
      // JS never re-resolves it, it only syncs the button states to it.
      this.updateActiveButton(this.get());

      // Instant preview: the form still submits normally (no preventDefault)
      // so the server persists the value and re-renders the next target.
      document.querySelectorAll('.theme-toggle-form, .theme-toggle-row').forEach(function(form) {
        form.addEventListener('submit', function() {
          var next = THEME_CYCLE[(THEME_CYCLE.indexOf(Theme.get()) + 1) % THEME_CYCLE.length];
          Theme.apply(next);
        });
      });

      // Guest 3-button form: preview the exact mode that was submitted
      document.querySelectorAll('.theme-toggle-inline .theme-button').forEach(function(btn) {
        btn.addEventListener('click', function() {
          if (THEME_CYCLE.includes(btn.value)) {
            Theme.apply(btn.value);
          }
        });
      });

      // theme-color meta only: auto follows the OS through CSS on its own
      window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', function() {
        if (Theme.get() === 'auto') {
          Theme.apply('auto');
        }
      });
    }
  };

  // Expose Theme globally
  window.Theme = Theme;

  // Initialize theme system
  Theme.init();

  // PWA: service worker registration, update prompt, and boot watchdog (AI.md PART 16)
  const Pwa = {
    recoveredFlag: 'wthr_recovered',

    // True once the user pressed "Update now"; only then may controllerchange reload the page
    updateAccepted: false,

    deferredInstallPrompt: null,

    // True after the single reload so the page never reloads twice
    reloading: false,

    reloadOnce() {
      if (Pwa.reloading) {
        return;
      }
      Pwa.reloading = true;
      window.location.reload();
    },

    isInstalled() {
      return window.matchMedia('(display-mode: standalone)').matches || window.navigator.standalone === true;
    },

    showInstallPrompt() {
      const button = document.querySelector('[data-install-action]');
      if (button && !this.isInstalled() && this.deferredInstallPrompt) button.hidden = false;
    },

    hideInstallPrompt() {
      const button = document.querySelector('[data-install-action]');
      if (button) button.hidden = true;
    },

    async installApp() {
      const prompt = this.deferredInstallPrompt;
      if (!prompt) return;
      this.deferredInstallPrompt = null;
      try {
        await prompt.prompt();
        await prompt.userChoice;
      } catch {
        this.hideInstallPrompt();
        return;
      }
      this.hideInstallPrompt();
    },

    strings: {
      'pwa.update_available': 'A new version is available',
      'pwa.update_now': 'Update now',
      'pwa.later': 'Later'
    },

    async loadStrings() {
      const lang = (document.documentElement.lang || 'en').split('-')[0];
      try {
        const controller = new AbortController();
        const timer = setTimeout(function() { controller.abort(); }, 30000);
        const response = await fetch('/locales/' + encodeURIComponent(lang) + '.json', { signal: controller.signal });
        clearTimeout(timer);
        if (response.ok) {
          const messages = await response.json();
          Object.keys(Pwa.strings).forEach(function(key) {
            if (typeof messages[key] === 'string' && messages[key] !== '') {
              Pwa.strings[key] = messages[key];
            }
          });
        }
      } catch (e) {
        // English fallback strings stay in place
      }
    },

    cacheOfflineStrings() {
      const data = document.getElementById('offline-strings-data');
      if (!data || !window.caches) {
        return;
      }
      if (!data.dataset.title || !data.dataset.heading || !data.dataset.message) {
        return;
      }
      const strings = {
        lang: data.dataset.lang || document.documentElement.lang,
        dir: data.dataset.dir || 'ltr',
        title: data.dataset.title,
        heading: data.dataset.heading,
        message: data.dataset.message
      };
      caches.open('wthr-offline-strings')
        .then(function(cache) {
          return cache.put('/offline-strings.json', new Response(JSON.stringify(strings), {
            headers: { 'Content-Type': 'application/json' }
          }));
        })
        .catch(function() {
          // Offline support remains an enhancement if Cache Storage is unavailable.
        });
    },

    async showUpdate() {
      if (document.querySelector('[data-js-pwa-update]')) {
        return;
      }
      await Pwa.loadStrings();
      const banner = document.createElement('div');
      banner.className = 'site-banner site-banner-info';
      banner.dataset.jsPwaUpdate = '';
      banner.setAttribute('role', 'status');
      banner.setAttribute('aria-live', 'polite');
      const label = document.createElement('span');
      label.className = 'site-banner-text';
      label.textContent = Pwa.strings['pwa.update_available'];
      const update = document.createElement('button');
      update.type = 'button';
      update.className = 'btn btn-primary';
      update.textContent = Pwa.strings['pwa.update_now'];
      update.addEventListener('click', function() {
        Pwa.updateAccepted = true;
        navigator.serviceWorker.ready.then(function(registration) {
          if (registration.waiting) {
            registration.waiting.postMessage({ type: 'SKIP_WAITING' });
            // The takeover normally fires controllerchange within a moment; if it does not, reload anyway
            setTimeout(Pwa.reloadOnce, 5000);
          } else {
            Pwa.reloadOnce();
          }
        });
      });
      const later = document.createElement('button');
      later.type = 'button';
      later.className = 'btn btn-secondary';
      later.textContent = Pwa.strings['pwa.later'];
      later.addEventListener('click', function() { banner.remove(); });
      banner.append(label, update, later);
      const dock = document.querySelector('.banner-dock');
      if (dock) dock.appendChild(banner);
    },

    register() {
      const installButton = document.querySelector('[data-install-action]');
      if (installButton) {
        installButton.addEventListener('click', function() { Pwa.installApp(); });
        window.addEventListener('beforeinstallprompt', function(event) {
          if (Pwa.isInstalled()) return;
          event.preventDefault();
          Pwa.deferredInstallPrompt = event;
          Pwa.showInstallPrompt();
        });
        window.addEventListener('appinstalled', function() {
          Pwa.deferredInstallPrompt = null;
          Pwa.hideInstallPrompt();
        });
      }
      if (!('serviceWorker' in navigator)) {
        return;
      }
      // Registered once at page load, never inside the click handler: reloads only after the user accepted the update
      navigator.serviceWorker.addEventListener('controllerchange', function() {
        if (Pwa.updateAccepted) {
          Pwa.reloadOnce();
        }
      });
      window.addEventListener('load', async function() {
        try {
          const registration = await navigator.serviceWorker.register('/sw.js', { scope: '/' });
          registration.addEventListener('updatefound', function() {
            const worker = registration.installing;
            if (!worker) {
              return;
            }
            worker.addEventListener('statechange', function() {
              if (worker.state === 'installed' && navigator.serviceWorker.controller) {
                Pwa.showUpdate();
              }
            });
          });
          setInterval(function() { registration.update(); }, 60 * 60 * 1000);
        } catch (e) {
          // The site is fully usable without a service worker
        }
      });
    },

    // Boot watchdog: if the first render never completes, unregister every
    // service worker, drop every cache and reload once per tab; a second
    // expiry leaves the page as is instead of looping.
    watchdog() {
      const timer = setTimeout(async function() {
        try {
          if (sessionStorage.getItem(Pwa.recoveredFlag)) {
            return;
          }
          sessionStorage.setItem(Pwa.recoveredFlag, '1');
        } catch (e) {
          return;
        }
        try {
          if ('serviceWorker' in navigator) {
            const registrations = await navigator.serviceWorker.getRegistrations();
            await Promise.all(registrations.map(function(r) { return r.unregister(); }));
          }
          if (window.caches) {
            const keys = await caches.keys();
            await Promise.all(keys.map(function(k) { return caches.delete(k); }));
          }
        } finally {
          window.location.reload();
        }
      }, 10000);
      const done = function() { clearTimeout(timer); };
      if (document.readyState === 'complete') {
        done();
      } else {
        window.addEventListener('load', done);
      }
    }
  };

  Pwa.watchdog();
  Pwa.cacheOfflineStrings();
  Pwa.register();

})();

// Severe weather page: location form, filters and autocomplete (runs only when its markup is present)
(function () {
  'use strict';

  const dataElement = document.getElementById('severe-weather-page-data');
  const form = document.getElementById('severe-weather-form');
  const locationInput = document.getElementById('location-input');
  const typeSelect = document.getElementById('type-select');
  const distanceSelect = document.getElementById('distance-select');
  const locationButton = document.getElementById('location-btn');
  if (!dataElement || !form || !locationInput || !typeSelect || !distanceSelect) return;

  const pageData = JSON.parse(dataElement.textContent);

  function updateLocation() {
    const location = locationInput.value.trim();
    const type = typeSelect.value;
    const distance = distanceSelect.value;
    if (!location) {
      window.location.href = `${window.location.origin}/severe-weather`;
      return;
    }

    const query = new URLSearchParams();
    if (type !== 'all') query.set('type', type);
    if (distance !== '50') query.set('distance', distance);
    const suffix = query.size ? `?${query}` : '';
    window.location.href = `${window.location.origin}/severe-weather/${encodeURIComponent(location).replace(/%20/g, '+')}${suffix}`;
  }

  function hideAutocomplete() {
    const dropdown = document.getElementById('severe-autocomplete-dropdown');
    if (!dropdown) return;
    dropdown.hidden = true;
    dropdown.replaceChildren();
  }

  function showAutocomplete(results) {
    const dropdown = document.getElementById('severe-autocomplete-dropdown');
    if (!dropdown) return;
    dropdown.replaceChildren();

    results.forEach((result) => {
      if (typeof result.name !== 'string' || !Number.isFinite(result.latitude) || !Number.isFinite(result.longitude)) return;
      const item = document.createElement('div');
      item.className = 'autocomplete-item';

      const name = document.createElement('span');
      name.className = 'autocomplete-item city-name';
      name.textContent = result.name;
      const details = document.createElement('span');
      details.className = 'autocomplete-item location-details';
      details.textContent = [result.admin1, result.countryCode].filter((part) => typeof part === 'string' && part).join(', ');
      item.append(name, details);

      item.addEventListener('click', () => {
        locationInput.value = `${result.latitude.toFixed(4)},${result.longitude.toFixed(4)}`;
        hideAutocomplete();
        updateLocation();
      });
      dropdown.appendChild(item);
    });
    dropdown.hidden = false;
  }

  async function searchLocations(query, generation) {
    try {
      const response = await fetch(`${pageData.apiPath}/search?q=${encodeURIComponent(query)}`);
      if (!response.ok) throw new Error('Location search failed');
      const result = await response.json();
      if (generation !== autocompleteGeneration) return;
      if (Array.isArray(result.results) && result.results.length > 0) showAutocomplete(result.results);
      else hideAutocomplete();
    } catch {
      if (generation === autocompleteGeneration) hideAutocomplete();
    }
  }

  form.addEventListener('submit', (event) => {
    event.preventDefault();
    updateLocation();
  });
  typeSelect.addEventListener('change', updateLocation);
  distanceSelect.addEventListener('change', updateLocation);

  if (locationButton) {
    locationButton.addEventListener('click', async function () {
      const originalText = this.textContent;
      this.disabled = true;
      this.textContent = `📍 ${pageData.gettingLocation}`;
      try {
        const position = await new Promise((resolve, reject) => {
          if (!navigator.geolocation) {
            reject(new Error('Geolocation unavailable'));
            return;
          }
          navigator.geolocation.getCurrentPosition(resolve, reject, { timeout: 10000, enableHighAccuracy: true });
        });
        locationInput.value = `${position.coords.latitude.toFixed(4)},${position.coords.longitude.toFixed(4)}`;
        this.textContent = `📍 ${pageData.foundLocation}`;
        setTimeout(updateLocation, 500);
      } catch {
        try {
          const response = await fetch('/api/v1/weather/locations');
          if (!response.ok) throw new Error('IP location lookup failed');
          const result = await response.json();
          if (typeof result.location?.shortName !== 'string' || !result.location.shortName) throw new Error('IP location unavailable');
          locationInput.value = result.location.shortName;
          this.textContent = `📍 ${pageData.foundLocation}`;
          setTimeout(updateLocation, 500);
        } catch {
          this.textContent = originalText;
          this.disabled = false;
          showAlert(pageData.locationError);
        }
      }
    });
  }

  let autocompleteTimeout;
  let autocompleteGeneration = 0;
  locationInput.addEventListener('input', (event) => {
    clearTimeout(autocompleteTimeout);
    const generation = ++autocompleteGeneration;
    const query = event.target.value.trim();
    if (query.length < 2) {
      hideAutocomplete();
      return;
    }
    autocompleteTimeout = setTimeout(() => searchLocations(query, generation), 300);
  });
  document.addEventListener('click', (event) => {
    if (!event.target.closest('#location-input') && !event.target.closest('#severe-autocomplete-dropdown')) hideAutocomplete();
  });

})();

// Boot watchdog (AI.md PART 9 "Version-Change Purge"): if the first render has not completed
// within 10 seconds, drop every service worker and Cache API cache and reload, at most once
// per tab. A second expiry shows a static error line instead of looping.
(function() {
  const recoveredKey = 'wthr_recovered';
  const timer = setTimeout(function() {
    let alreadyRecovered = false;
    try {
      alreadyRecovered = sessionStorage.getItem(recoveredKey) === '1';
      sessionStorage.setItem(recoveredKey, '1');
    } catch (e) {
      alreadyRecovered = true;
    }
    if (alreadyRecovered) {
      const meta = document.querySelector('meta[name="wthr-boot-error"]');
      const notice = document.createElement('p');
      notice.setAttribute('role', 'alert');
      notice.textContent = meta ? meta.content : '';
      document.body.prepend(notice);
      return;
    }
    const jobs = [];
    if (navigator.serviceWorker && navigator.serviceWorker.getRegistrations) {
      jobs.push(navigator.serviceWorker.getRegistrations().then(function(registrations) {
        return Promise.all(registrations.map(function(registration) { return registration.unregister(); }));
      }));
    }
    if (window.caches && caches.keys) {
      jobs.push(caches.keys().then(function(keys) {
        return Promise.all(keys.map(function(key) { return caches.delete(key); }));
      }));
    }
    Promise.all(jobs).catch(function() {}).then(function() { location.reload(); });
  }, 10000);
  window.addEventListener('load', function() { clearTimeout(timer); try { sessionStorage.removeItem(recoveredKey); } catch (e) {} });
})();

(function() {
  'use strict';

  function decodeBase64URL(value) {
    const padded = (value + '==='.slice((value.length + 3) % 4))
      .replace(/-/g, '+').replace(/_/g, '/');
    const binary = atob(padded);
    const bytes = new Uint8Array(binary.length);
    for (let index = 0; index < binary.length; index += 1) {
      bytes[index] = binary.charCodeAt(index);
    }
    return bytes.buffer;
  }

  function encodeBase64URL(buffer) {
    const bytes = new Uint8Array(buffer);
    let binary = '';
    bytes.forEach(function(byte) { binary += String.fromCharCode(byte); });
    return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
  }

  function normalizeCreationOptions(value) {
    const options = value.public_key || value.publicKey || value.options || value;
    options.challenge = decodeBase64URL(options.challenge);
    if (options.user && typeof options.user.id === 'string') {
      options.user.id = decodeBase64URL(options.user.id);
    }
    if (Array.isArray(options.excludeCredentials)) {
      options.excludeCredentials = options.excludeCredentials.map(function(item) {
        return Object.assign({}, item, { id: decodeBase64URL(item.id) });
      });
    }
    return options;
  }

  function serializeCredential(credential) {
    return {
      id: credential.id,
      rawId: encodeBase64URL(credential.rawId),
      type: credential.type,
      response: {
        attestationObject: encodeBase64URL(credential.response.attestationObject),
        clientDataJSON: encodeBase64URL(credential.response.clientDataJSON)
      }
    };
  }

  async function readJSON(response, fallback) {
    const payload = await response.json();
    if (!response.ok || payload.ok === false || payload.success === false) {
      const detail = payload.error && (payload.error.message || payload.error) || payload.message;
      throw new Error(typeof detail === 'string' ? detail : fallback);
    }
    return payload;
  }

  function renderRecoveryKeys(form, payload) {
    const section = document.getElementById('admin-passkey-recovery');
    const list = document.getElementById('admin-passkey-recovery-list');
    const keyList = payload.recovery_keys || payload.recoveryKeys || payload.keys || [];
    if (!section || !list || !keyList.length) {
      throw new Error(form.dataset.msgFailed);
    }
    list.replaceChildren();
    keyList.forEach(function(key) {
      const item = document.createElement('li');
      const code = document.createElement('code');
      code.className = 'api-token';
      code.textContent = key;
      item.appendChild(code);
      list.appendChild(item);
    });
    const acknowledgement = section.querySelector('[data-acknowledgement-id]');
    acknowledgement.value = payload.acknowledgement_id || payload.acknowledgementId || '';
    if (!acknowledgement.value) {
      throw new Error(form.dataset.msgFailed);
    }
    section.hidden = false;
    section.scrollIntoView({ block: 'start' });
  }

  document.addEventListener('DOMContentLoaded', function() {
    const form = document.querySelector('[data-admin-passkey-setup]');
    if (!form) return;

    form.addEventListener('submit', async function(event) {
      event.preventDefault();
      const status = document.getElementById('admin-passkey-status');
      const formData = new FormData(form);
      const csrf = formData.get('csrf_token');
      const apiPath = form.dataset.apiPath;
      const password = formData.get('current_password');
      const setStatus = function(message, type) {
        status.hidden = false;
        status.className = 'alert ' + type;
        status.textContent = message;
      };

      if (!window.PublicKeyCredential || !navigator.credentials || !navigator.credentials.create) {
        setStatus(form.dataset.msgUnsupported, 'alert-error');
        window.setFormBusy(form, false);
        return;
      }

      window.setFormBusy(form, true, form.dataset.msgWaiting);
      setStatus(form.dataset.msgWaiting, 'alert-info');
      try {
        const start = await fetch(apiPath + '/passkey/setup', {
          method: 'POST',
          credentials: 'same-origin',
          headers: {
            'Content-Type': 'application/json',
            'X-CSRF-Token': csrf
          },
          body: JSON.stringify({ current_password: password })
        }).then(function(response) { return readJSON(response, form.dataset.msgFailed); });

        const credential = await navigator.credentials.create({
          publicKey: normalizeCreationOptions(start)
        });
        if (!credential) {
          const cancelled = new Error(form.dataset.msgCancelled);
          cancelled.name = 'PasskeyCancelled';
          throw cancelled;
        }

        const registered = await fetch(apiPath + '/passkey/register', {
          method: 'POST',
          credentials: 'same-origin',
          headers: {
            'Content-Type': 'application/json',
            'X-CSRF-Token': csrf
          },
          body: JSON.stringify({
            challenge_id: start.challenge_id || start.challengeId,
            credential: serializeCredential(credential)
          })
        }).then(function(response) { return readJSON(response, form.dataset.msgFailed); });

        form.querySelector('[name="current_password"]').value = '';
        renderRecoveryKeys(form, registered);
        setStatus(form.dataset.msgSaveKeys, 'alert-success');
      } catch (error) {
        const message = error.name === 'NotAllowedError' || error.name === 'PasskeyCancelled'
          ? form.dataset.msgCancelled
          : (error.message || form.dataset.msgFailed);
        setStatus(message, 'alert-error');
      } finally {
        window.setFormBusy(form, false);
      }
    });
  });
})();

(function() {
  'use strict';

  function decodeBase64URL(value) {
    const padded = (value + '==='.slice((value.length + 3) % 4))
      .replace(/-/g, '+').replace(/_/g, '/');
    const binary = atob(padded);
    const bytes = new Uint8Array(binary.length);
    for (let index = 0; index < binary.length; index += 1) {
      bytes[index] = binary.charCodeAt(index);
    }
    return bytes.buffer;
  }

  function encodeBase64URL(buffer) {
    const bytes = new Uint8Array(buffer);
    let binary = '';
    bytes.forEach(function(byte) { binary += String.fromCharCode(byte); });
    return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
  }

  function normalizeCreationOptions(value) {
    const options = value.public_key || value.publicKey || value.options || value;
    options.challenge = decodeBase64URL(options.challenge);
    if (options.user && typeof options.user.id === 'string') {
      options.user.id = decodeBase64URL(options.user.id);
    }
    if (Array.isArray(options.excludeCredentials)) {
      options.excludeCredentials = options.excludeCredentials.map(function(item) {
        return Object.assign({}, item, { id: decodeBase64URL(item.id) });
      });
    }
    return options;
  }

  function serializeCredential(credential) {
    return {
      id: credential.id,
      rawId: encodeBase64URL(credential.rawId),
      type: credential.type,
      response: {
        attestationObject: encodeBase64URL(credential.response.attestationObject),
        clientDataJSON: encodeBase64URL(credential.response.clientDataJSON)
      }
    };
  }

  async function readJSON(response, fallback) {
    const payload = await response.json();
    if (!response.ok || payload.ok === false || payload.success === false) {
      const detail = payload.error && (payload.error.message || payload.error) || payload.message;
      throw new Error(typeof detail === 'string' ? detail : fallback);
    }
    return payload.data && typeof payload.data === 'object' ? payload.data : payload;
  }

  function showRecoveryKeys(form, payload) {
    const section = document.getElementById('user-passkey-recovery');
    const list = document.getElementById('user-passkey-recovery-list');
    const keys = payload.recovery_keys || payload.recoveryKeys || [];
    const acknowledgementID = payload.acknowledgement_id || payload.acknowledgementId;
    if (!section || !list || !Array.isArray(keys) || keys.length === 0 || !acknowledgementID) {
      throw new Error(form.dataset.msgFailed);
    }
    list.replaceChildren();
    keys.forEach(function(key) {
      const item = document.createElement('li');
      const code = document.createElement('code');
      code.className = 'api-token';
      code.textContent = key;
      item.appendChild(code);
      list.appendChild(item);
    });
    section.querySelector('[data-acknowledgement-id]').value = acknowledgementID;
    section.hidden = false;
    form.hidden = true;
    const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    section.scrollIntoView({ behavior: reduceMotion ? 'auto' : 'smooth', block: 'start' });
    section.focus({ preventScroll: true });
  }

  function recoveryKeyText(section) {
    const list = section.querySelector('.passkey-recovery-list');
    if (!list) return '';
    return Array.from(list.querySelectorAll('code')).map(function(code) {
      return code.textContent;
    }).join('\n');
  }

  function downloadRecoveryKeys(section) {
    const keys = recoveryKeyText(section);
    if (!keys) return;
    const text = section.dataset.downloadTitle + '\n\n' +
      section.dataset.downloadMessage + '\n\n' + keys;
    const blob = new Blob([text], { type: 'text/plain' });
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = 'recovery-keys.txt';
    link.click();
    window.setTimeout(function() { URL.revokeObjectURL(url); }, 1000);
  }

  document.addEventListener('DOMContentLoaded', function() {
    const recoverySection = document.getElementById('user-passkey-recovery');
    if (recoverySection) {
      recoverySection.querySelectorAll('[data-user-passkey-recovery-action]').forEach(function(button) {
        button.addEventListener('click', function() {
          if (button.dataset.userPasskeyRecoveryAction === 'download') {
            downloadRecoveryKeys(recoverySection);
          }
        });
      });
    }

    const form = document.querySelector('[data-user-passkey-registration]');
    if (!form) return;
    const status = document.getElementById('user-passkey-status');
    const supported = window.isSecureContext && window.PublicKeyCredential &&
      navigator.credentials && navigator.credentials.create;
    if (!supported) {
      status.hidden = false;
      status.className = 'alert alert-info';
      status.textContent = form.dataset.msgUnsupported;
      return;
    }
    form.hidden = false;

    form.addEventListener('submit', async function(event) {
      event.preventDefault();
      const name = String(form.querySelector('[name="name"]').value || '').trim();
      const password = String(form.querySelector('[name="current_password"]').value || '');
      const csrf = String(form.querySelector('[name="csrf_token"]').value || '');
      const startData = new FormData();
      startData.set('current_password', password);
      startData.set('csrf_token', csrf);
      const setStatus = function(message, type) {
        status.hidden = false;
        status.className = 'alert ' + type;
        status.textContent = message;
      };

      window.setFormBusy(form, true, form.dataset.msgStarting);
      setStatus(form.dataset.msgStarting, 'alert-info');
      try {
        const started = await fetch(form.action, {
          method: 'POST',
          credentials: 'same-origin',
          body: startData
        }).then(function(response) {
          return readJSON(response, form.dataset.msgFailed);
        });
        const challengeID = started.challenge_id || started.challengeId;
        if (!challengeID) throw new Error(form.dataset.msgFailed);

        setStatus(form.dataset.msgWaiting, 'alert-info');
        const credential = await navigator.credentials.create({
          publicKey: normalizeCreationOptions(started)
        });
        if (!credential) {
          const cancelled = new Error(form.dataset.msgCancelled);
          cancelled.name = 'PasskeyCancelled';
          throw cancelled;
        }

        const completionData = new FormData();
        completionData.set('csrf_token', csrf);
        completionData.set('challenge_id', challengeID);
        completionData.set('credential', JSON.stringify(serializeCredential(credential)));
        completionData.set('name', name);
        const completed = await fetch(form.dataset.completePath, {
          method: 'POST',
          credentials: 'same-origin',
          body: completionData
        }).then(function(response) {
          return readJSON(response, form.dataset.msgFailed);
        });

        form.querySelector('[name="current_password"]').value = '';
        showRecoveryKeys(form, completed);
        setStatus(form.dataset.msgSaveKeys, 'alert-success');
      } catch (error) {
        const message = error.name === 'NotAllowedError' || error.name === 'PasskeyCancelled'
          ? form.dataset.msgCancelled
          : (error.message || form.dataset.msgFailed);
        setStatus(message, 'alert-error');
      } finally {
        window.setFormBusy(form, false);
      }
    });
  });
})();

// Initialize the vendored GraphiQL application on its standalone page.
(function initializeGraphiQL() {
  const container = document.getElementById('graphiql');
  if (!container || !window.GraphiQL || !window.ReactDOM) return;

  const endpoint = container.dataset.endpoint || '/api/graphql';
  const url = location.protocol + '//' + location.host + endpoint;
  const wsProto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const subscriptionUrl = wsProto + '//' + location.host + endpoint;
  const fetcher = window.GraphiQL.createFetcher({ url: url, subscriptionUrl: subscriptionUrl });
  window.ReactDOM.render(
    window.React.createElement(window.GraphiQL, {
      fetcher: fetcher,
      isHeadersEditorEnabled: true,
      shouldPersistHeaders: true
    }),
    container
  );

  const labels = [
    container.dataset.queryLabel,
    container.dataset.variablesLabel,
    container.dataset.headersLabel
  ];
  const labelEditors = () => {
    container.querySelectorAll('.CodeMirror textarea').forEach((editor, index) => {
      if (!editor.hasAttribute('aria-label')) {
        editor.setAttribute('aria-label', labels[index] || labels[0]);
      }
    });
  };
  const observer = new MutationObserver(labelEditors);
  observer.observe(container, { childList: true, subtree: true });
  labelEditors();
})();
