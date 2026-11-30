## Project description

A unified weather information platform that aggregates global meteorological data from authoritative sources into a single, accessible service for developers, businesses, and end users. Provides weather forecasts, severe weather alerts, earthquake data, hurricane tracking, and lunar phases through a single API and web interface.

**Target Users:**
1. **Developers** — Building weather-aware applications; need a single API instead of 10+ integrations
2. **System Administrators** — Need self-hosted weather services with full data control
3. **Emergency Services** — Monitoring severe weather and seismic activity in real-time
4. **News Organizations** — Require reliable weather data feeds for broadcast/web
5. **IoT/Smart Home** — Systems needing weather integration for automation
6. **General Public** — Clean, ad-free weather interface with location detection

**Key Features:**

| Feature | Description |
|---------|-------------|
| Weather Forecasts | 16-day global forecasts with hourly/daily breakdown |
| Severe Weather Alerts | Real-time alerts from 6 countries (US, Canada, UK, Australia, Japan, Mexico) |
| Hurricane Tracking | Active tropical storm monitoring from NOAA NHC |
| Earthquake Data | Real-time seismic activity from USGS |
| Moon Phases | Lunar cycles, illumination, rise/set times |
| Installable Web App | Browser installation and offline access to previously visited public pages |
| Location Detection | Automatic IP-based geolocation |
| Multi-Format API | JSON, text/plain, read-only GraphQL support |
| Terminal Output | ASCII/ANSI colored weather for curl/terminal |
| Bash Integration | Shell function for terminal weather (`/:bash.function`) |
| WebSocket Alerts | Real-time push notifications for severe weather |
| Contact Webhooks | Signed, role-based outbound notifications for contact and security events |
| User Locations | Save favorite locations for quick access |
| Alert Subscriptions | Subscribe to alerts for specific regions |
| API Documentation | Interactive REST and GraphQL documentation |
| i18n | English, Spanish, French, German, Italian, Arabic, Japanese, Chinese |

All weather data sources are free/public APIs and require no operator API keys or provider accounts. Live forecasts, alerts, and related lookups require outbound network access to those providers. GeoIP databases are downloaded on first run and updated weekly by the scheduler (never embedded in the binary). The service can be self-hosted, with cached-data fallback behavior described below when providers are unavailable.

## Project variables

    project_name:     wthr
    project_org:      webappsgo
    # STABLE - set at first-time setup; change only on an explicit rename or fork reset
    internal_name:    wthr
    # STABLE - set at first-time setup; change only on an explicit rename or fork reset
    internal_org:     webappsgo
    app_name:         Weather
    official_site:    https://wthr.top
    project_repo:     https://github.com/webappsgo/wthr
    maintainer_name:  webappsgo
    maintainer_email: casjay@yahoo.com
    module_path:      github.com/webappsgo/wthr
    uses_geolocation: true

## Business logic

### Product scope & non-goals

**In scope:**
- Weather forecasts (16-day global via Open-Meteo)
- Severe weather alerts (US/Canada/UK/Australia/Japan/Mexico)
- Earthquake data (USGS, real-time)
- Hurricane/tropical storm tracking (NOAA NHC)
- Moon phases (calculated locally, no external API)
- Location detection (GeoIP databases downloaded on first run and updated by the scheduler)
- Multi-format API (REST JSON, plain text, GraphQL)
- Terminal/curl-friendly output with ASCII art
- WebSocket real-time alert push
- Admin panel for all settings
- Syndication: `/feed.xml` (Atom) and `/rss.xml` (RSS) list the most recent earthquakes; `/sitemap.xml` lists the public pages
- User accounts with saved locations and alert subscriptions
- Tor hidden service (auto-enabled if Tor is present)
- Backup/restore, scheduler, metrics, email notifications, and signed contact webhooks

**Non-goals:**
- Paid features or premium tiers — all functionality free for all users
- Proprietary weather APIs requiring keys (all sources are free/public)
- Weather data storage beyond caching (no historical data warehouse)
- Mobile apps (responsive web only)
- Organization/multi-tenant features (PART 35 not adopted)
- Custom domain features (PART 36 not adopted)

### UI components

| Name | Block and elements | Variants | States |
|------|--------------------|----------|--------|
| Current weather | `.current-weather`, `.weather-container`, `.weather-header`, `.weather-details`, `.weather-icon`, `.weather-stats` | Current conditions and unavailable data | Loading, ready, unavailable |
| Weather lookup | `.weather-form`, `.weather-form-wrapper`, `.weather-form-row`, `.weather-form-input-wrapper`, `.weather-form-input`, `.weather-form-button-row`, `.weather-form-button`, `.weather-form-button--location`, `.weather-form-units` | Search and geolocation | Empty, valid, invalid, submitting |
| Forecast | `.forecast-card`, `.forecast-card-header`, `.forecast-card-content`, `.forecast-icon`, `.forecast-temp`, `.forecast-temp-high`, `.forecast-temp-low`, `.forecast-feels-like`, `.forecast-condition`, `.forecast-details`, `.forecast-details-mobile`, `.forecast-main`, `.forecast-section`, `.forecast-table`, `.day-header`, `.wind-info`, `.precipitation`, `.mobile-forecast` | Daily and hourly forecasts | Ready, empty, unavailable |
| Severe weather alert | `.alert-card`, `.alert-header`, `.alert-title`, `.alert-description`, `.alert-details`, `.alert-instruction` | Severity and alert type | Active, expanded, dismissed |
| Earthquake result | `.earthquake-item`, `.earthquake-item-content`, `.earthquake-item--minor`, `.earthquake-item--light`, `.earthquake-item--moderate`, `.earthquake-item--strong`, `.earthquake-item--tsunami`, `.eq-details` | Magnitude, map focus and expandable event details | Default, hover, focused, details expanded |
| Map popup | `.map-popup`, `.map-popup-title`, `.map-popup-place`, `.map-popup-time`, `.map-popup-warning`, `.map-popup-link` | Event-specific content | Default, focused |
| Storm card | `.storm-card`, `.storm-name`, `.storm-classification`, `.storm-location`, `.storm-details` | Storm classification | Active, unavailable |
| Location card | `.location-card`, `.location-detail-row`, `.location-detail-label`, `.location-detail-value` | Search result and saved location | Default, selected, unavailable |
| City list | `.city-grid`, `.city-grid-title`, `.city-link` | Country or region grouping | Default, focused |
| Moon weather | `.moon-weather-icon` | Weather icon alongside lunar data | Ready, unavailable |
| Location details | `.location-details-section`, `.location-detail`, `.location-detail-value`, `.location-detail-value`, `.location-detail-value` | Temperature and measured values | Ready, unavailable |
| Page footer | `.page-footer-main`, `.page-footer-text`, `.page-footer-link`, `.page-footer-link`, `.page-footer-divider`, `.page-footer-heart` | Public page footer links | Default, focused |
| API documentation links | `.api-docs-link-box`, `.api-docs-button-inline` | API documentation destinations | Default, focused |
| Welcome page | `.welcome-container`, `.welcome-title`, `.welcome-text` | First-run introduction | Default, responsive |
| Console status | `.console-container`, `.console-title`, `.console-label`, `.coffee-spinner`, `.loading-dots`, `.retry-countdown` | Startup and retry feedback | Loading, retrying, complete |
| Loading page | `.loading-page-container`, `.loading-page-title`, `.loading-page-status-item`, `.loading-page-status-item`, `.loading-page-status-item`, `.loading-page-countdown-label`, `.loading-page-countdown-note`, `.loading-page-retry-container`, `.loading-page-retry-button`, `.loading-page-while-wait-box`, `.loading-page-while-wait-title`, `.loading-page-while-wait-text`, `.loading-page-code-box`, `.loading-page-code-line`, `.loading-page-code-line`, `.loading-page-code-line`, `.loading-page-footer-text` | Progress and retry instructions | Loading, retry, failed |
| Error page | `.error-container`, `.error-icon`, `.error-title`, `.error-message`, `.error-actions`, `.error-message-box` | Themed server errors | Error, retryable |
| Preserved text | `.preserved-text` | User supplied or policy text with line breaks preserved and long tokens wrapped | Default, long content |
| Profile page | `.profile-container`, `.profile-card`, `.profile-card-header-title`, `.profile-form-actions`, `.profile-password-button` | Account details and password actions | Default, editing, saved |
| Password field | `.password-field`, `.input-with-toggle`, `.btn-toggle-password` | Password visibility control | Hidden, visible, focused |
| Registration page | `.register-container`, `.register-header`, `.register-password-mismatch`, `.register-password-match` | Registration and password validation | Empty, valid, invalid, submitting |
| Form footer | `.form-footer` | Secondary form actions | Default, focused |
| Location search | `.city-grid-container`, `.location-detail`, `.search-results`, `.gps-button`, `.add-location-header`, `.add-location-back-link`, `.add-location-form`, `.add-location-form-title`, `.add-location-form-actions`, `.add-location-result-opacity`, `.edit-error-message` | Search, geolocation, saved location | Empty, loading, ready, invalid |
| Earthquake details | `.eq-details` | Event metadata | Ready, unavailable |
| Preferences form | `.preferences-form`, `.preferences-current`, `.preferences-label`, `.preferences-fieldset`, `.preferences-option`, `.preferences-option-icon`, `.preferences-option-text`, `.preferences-option-title`, `.preferences-option-hint`, `.preferences-save`, `.tabs` | Account preference sections | Default, selected, saved |
| Setup form | `.setup-admin-form-hint`, `.setup-complete-link`, `.login-container`, `.login-header` | Initial admin configuration | Default, invalid, complete |
| Admin shell and navigation | `.admin-shell`, `.admin-body`, `.admin-topbar`, `.admin-sidebar`, `.admin-drawer-state`, `.admin-drawer-btn`, `.admin-drawer-btn-icon`, `.admin-drawer-btn-label`, `.admin-drawer-scrim`, `.admin-brand`, `.admin-brand-mark`, `.admin-brand-suffix`, `.admin-brand-text`, `.admin-account`, `.admin-account-name`, `.admin-search`, `.admin-search-input`, `.admin-search-label`, `.admin-search-submit`, `.admin-logout`, `.admin-logout-form`, `.admin-footer`, `.admin-footer-item`, `.admin-footer-link`, `.admin-footer-value`, `.admin-breadcrumb`, `.admin-breadcrumb-item`, `.admin-breadcrumb-list` | Responsive admin navigation and identity | Open, closed, focused |
| Admin page sections | `.admin-action-link`, `.admin-content`, `.admin-page-card`, `.admin-page-card-title`, `.admin-page-container`, `.admin-header`, `.admin-section`, `.admin-section-card`, `.admin-section-title`, `.admin-actions`, `.admin-page-intro`, `.admin-main-col`, `.admin-card`, `.admin-link-grid`, `.admin-link-card`, `.admin-link-card-link`, `.admin-link-card-text`, `.admin-detail-list`, `.admin-detail-list-term`, `.admin-detail-list-value`, `.admin-settings-note`, `.admin-settings-note-text` | Admin page content and navigation cards | Default, responsive |
| Admin tables and logs | `.admin-table`, `.admin-table-full`, `.admin-table-header`, `.admin-table-head-row`, `.admin-table-head-cell`, `.admin-table-head-cell-right`, `.admin-table-body-row`, `.admin-table-body-cell`, `.admin-table-body-cell-right`, `.admin-table-caption`, `.admin-table-scroll`, `.admin-logs-table`, `.admin-logs-cell`, `.admin-logs-cell-comment`, `.admin-logs-cell-cyan`, `.admin-logs-cell-mono` | Admin record and event tables | Empty, populated, scrollable |
| Admin status and records | `.admin-status`, `.admin-status-dot`, `.admin-status-text`, `.admin-flag`, `.admin-flag--off`, `.admin-flag--on`, `.admin-flag-icon`, `.admin-role-badge`, `.admin-role-badge-admin`, `.admin-role-default-badge`, `.admin-user-primary`, `.admin-alert`, `.admin-alert-success`, `.admin-alert-error`, `.admin-alert-warning`, `.admin-alert-info`, `.admin-error-text`, `.admin-loading-text`, `.admin-no-data-text`, `.admin-warning-box`, `.admin-break-all`, `.admin-token-button`, `.alert-result` | Admin state and operation feedback | Success, warning, error, loading, empty |
| Statistics box | `.stat-box`, `.stat-box-label`, `.stat-box-value` | Weather and service measurements | Ready, unavailable |
| Weather information panel | `.info-box`, `.info-box-styled`, `.info-box-content`, `.info-box-item`, `.info-box-label`, `.info-box-title`, `.info-box-title--lunar`, `.info-box-title--solar`, `.info-box-value`, `.info-content`, `.info-grid`, `.info-item`, `.info-row` | Weather and lunar information | Ready, unavailable |
| Earthquake details | `.eq-detail-attribute`, `.eq-detail-attribute-label`, `.eq-detail-attribute-meta`, `.eq-detail-attribute-value`, `.eq-detail-grid`, `.eq-detail-summary`, `.eq-detail-title`, `.eq-details`, `.eq-info`, `.eq-magnitude`, `.eq-magnitude-badge`, `.eq-magnitude-badge--light`, `.eq-magnitude-badge--major`, `.eq-magnitude-badge--minor`, `.eq-magnitude-badge--moderate`, `.eq-magnitude-badge--strong`, `.eq-magnitude-label`, `.eq-tsunami-alert` | Event magnitude, location, and tsunami details | Minor, moderate, major, tsunami |
| Alert details | `.alert-area`, `.alert-close`, `.alert-content`, `.alert-dismissible`, `.alert-distance`, `.alert-error`, `.alert-expand`, `.alert-headline`, `.alert-icon`, `.alert-info`, `.alert-message`, `.alert-meta`, `.alert-section`, `.alert-success`, `.alert-type`, `.alert-warning`, `.alerts-grid` | Weather alert summaries and expanded details | Info, success, warning, error, dismissed |
| Settings and theme controls | `.settings-category`, `.settings-category-title`, `.settings-divider`, `.settings-form`, `.settings-grid`, `.settings-label`, `.settings-nav`, `.settings-nav-item`, `.theme-btn`, `.theme-button`, `.theme-icon`, `.theme-option`, `.theme-options`, `.theme-preview`, `.theme-preview--auto`, `.theme-preview--dark`, `.theme-preview--light`, `.theme-toggle-form`, `.theme-toggle-inline`, `.theme-toggle-label`, `.theme-toggle-row` | Server and user preferences | Dark, light, auto, selected |
| Notification center | `.notification-actions`, `.notification-badge`, `.notification-bell`, `.notification-content`, `.notification-dot`, `.notification-dropdown`, `.notification-empty`, `.notification-header`, `.notification-icon`, `.notification-item`, `.notification-record`, `.notification-record--unread`, `.notification-list`, `.notification-message`, `.notification-time`, `.notification-title`, `.notification-type`, `.notification-type--alert`, `.notification-type--error`, `.notification-type--info`, `.notification-type--success`, `.notification-type--warning`, `.bell-button`, `.bell-icon` | Notification list and unread state | Empty, unread, read |
| Notification duration control | `.notification-duration-control`, `.notification-duration-control-range`, `.slider-row`, `.slider-label`, `.slider-label-success`, `.slider-label-info`, `.slider-label-warning` | Configurable notification display duration | Default, focused, disabled |
| API token management | `.token-box`, `.token-dates`, `.token-display`, `.token-info`, `.token-item`, `.token-meta`, `.token-name`, `.token-prefix`, `.token-scopes`, `.token-value` | API token list and copy view | Active, revoked, expired |
| Passkey management | `.passkey-item`, `.passkey-item-delete-btn`, `.passkey-item-meta`, `.passkey-item-name`, `.passkey-name-field-group` | Passkey registration and removal | Ready, pending, error |
| Scheduler status | `.scheduler-actions`, `.scheduler-error`, `.scheduler-inline-form`, `.scheduler-legend`, `.scheduler-status`, `.scheduler-summary`, `.scheduler-task-id`, `.scheduler-task-link`, `.scheduler-task-name` | Scheduled task status and controls | Success, failed, running, pending, disabled |
| Authentication pages | `.auth-card`, `.auth-container`, `.auth-form`, `.auth-icon`, `.auth-links`, `.auth-message`, `.auth-subtitle` | Sign-in and account verification | Default, error, success |
| Admin page card | `.admin-page-card`, `.admin-page-card-title`, `.admin-content`, `.admin-header`, `.admin-page-container`, `.admin-page-container--wide` | Standard and wide content layouts | Default, responsive |
| Admin tabs and alerts | `.admin-tabs`, `.admin-tab`, `.admin-tab-content`, `.admin-alert`, `.admin-alert-success`, `.admin-alert-error`, `.admin-alert-warning`, `.admin-alert-info`, `.admin-tab[aria-selected]`, `.admin-tab-content[hidden]`, `.admin-alert[hidden]` | Active tabs and info/success/warning/error alerts | Selected, hidden, shown |
| Setup flow | `.login-container`, `.login-card`, `.login-header`, `.login-subtitle`, `.login-footer`, `.login-info`, `.login-info-text`, `.login-help`, `.login-help-text`, `.setup-container`, `.setup-card`, `.setup-header`, `.setup-icon`, `.setup-subtitle`, `.setup-progress`, `.setup-badge`, `.setup-skip` | Setup steps and standalone screens | Default, error, success |
| Profile menu | `.profile-avatar`, `.avatar`, `.profile-dropdown`, `.profile-dropdown-header`, `.profile-dropdown-name`, `.profile-dropdown-role`, `.profile-dropdown-menu`, `.profile-dropdown-item` | User identity and menu actions | Open, closed, focused |
| Administrative action groups | `.action-buttons`, `.actions`, `.button-group`, `.btn-group`, `.btn-group--vertical`, `.top-actions`, `.admin-breadcrumb-link`, `.admin-settings-note-emphasis` | Grouped actions, breadcrumb links, and emphasized settings notes | Default, focused, responsive |
| Administrative cards | `.action-card`, `.action-info-description`, `.action-info-list`, `.action-info-title`, `.cache-status`, `.card`, `.card-body`, `.card-description`, `.card-footer`, `.card-header`, `.card-title`, `.content-header`, `.note-box`, `.note-box-text` | Database, system, and editor information panels | Default, loading, error, ready |
| Admin service status | `.status-badge`, `.status-connected`, `.status-disconnected`, `.status-indicator`, `.status-row`, `.status-success`, `.warning-text`, `.success-box`, `.error-box` | Service and operation state details | Connected, disconnected, success, warning, error |
| Weather advisory links | `.advisory-link`, `.advisory-links`, `.alert-area`, `.alert-close`, `.alert-content`, `.alert-dismissible`, `.alert-distance`, `.alert-expand`, `.alert-headline`, `.alert-icon`, `.alert-message`, `.alert-meta`, `.alert-result`, `.alert-section`, `.alert-type`, `.alerts-grid`, `.severity-extreme` | Severe weather summaries, actions, and hazard details | Info, warning, severe, dismissed |
| Weather lookup controls | `.autocomplete-dropdown`, `.autocomplete-item`, `.city-links-grid`, `.city-name`, `.location-info`, `.location-input`, `.search-button`, `.search-button--primary`, `.search-button--secondary`, `.search-form`, `.search-input-wrapper`, `.search-row-single`, `.results-dropdown` | Location search, autocomplete, and selection | Empty, loading, results, invalid |
| Location detail values | `.detail-item`, `.detail-label`, `.detail-value`, `.location-detail-value--coords`, `.location-detail-value--country`, `.location-detail-value--name`, `.location-detail-value--population`, `.location-detail-value--timezone`, `.location-details`, `.location-input` | Geographic and saved-location attributes | Ready, unavailable, long value |
| Storm categories | `.category-1`, `.category-2`, `.category-3`, `.category-4`, `.category-5`, `.storm-count`, `.storm-update`, `.tropical-storm` | Tropical cyclone category and update information | Tropical storm, categories one through five |
| Earthquake and magnitude details | `.magnitude-badge`, `.magnitude-badge--light`, `.magnitude-badge--major`, `.magnitude-badge--minor`, `.magnitude-badge--moderate`, `.magnitude-badge--strong`, `.map-container`, `.map-popup-meta`, `.no-storms-icon` | Event magnitude, map context, and unavailable-state icon | Minor, moderate, strong, major, unavailable |
| Forecast and historical data | `.coldest-year`, `.desktop-table`, `.forecast-table-head`, `.forecast-table-row`, `.temperature`, `.warmest-year`, `.wettest-year`, `.year-data-table`, `.year-data-table-head`, `.year-data-table-row` | Forecast tables and historical climate records | Ready, empty, mobile, desktop |
| Weather information values | `.info-content-item`, `.info-content-list`, `.moon-temp-display`, `.metric`, `.metric-preview`, `.metrics-grid`, `.stats-summary`, `.stat`, `.stat-card`, `.stat-card-link`, `.stat-card-title`, `.stat-icon`, `.stat-item`, `.stat-label`, `.stat-value` | Weather measurements and summary statistics | Ready, unavailable, highlighted |
| Console and command output | `.command-item`, `.console-commands`, `.console-section`, `.console-section-label`, `.console-section-title`, `.code-wrapper`, `.mobile-code`, `.scroll-container` | Copyable command output and long-form terminal content | Default, wrapped, scrollable |
| API and documentation embeds | `.docs-tool-frame`, `.resource-name`, `.qr-code`, `.qr-code-image`, `.totp-qr` | API reference frame, resource identity, and setup QR codes | Ready, unavailable, narrow viewport |
| Cookie consent | `.cookie-form`, `.cookie-policy-link`, `.cookie-preferences-link` | Consent actions and policy destinations | Unanswered, accepted, declined |
| Help and contact content | `.contact-honeypot`, `.help-content`, `.help-list`, `.help-list-item`, `.help-section`, `.help-summary`, `.help-text`, `.history-form` | Help articles, support forms, and historical lookup controls | Default, empty, submitted |
| Modal and dropdown details | `.dropdown-footer`, `.dropdown-header`, `.modal-auto-close`, `.modal-body-text`, `.modal-body-text-center`, `.modal-body-text-spacing`, `.modal-close`, `.modal-footer`, `.modal-header`, `.modal-title`, `.modal-input-full`, `.modal-md`, `.modal-overlay` | Dialog, dropdown, and form-dialog content | Open, focused, validation error, closed |
| Navigation and page framing | `.back-link`, `.back-link-link`, `.header-actions`, `.header-preferences`, `.nav-collapsed`, `.nav-link--top`, `.nav-list`, `.nav-logout`, `.nav-root`, `.nav-section`, `.nav-section-header`, `.nav-section-icon`, `.navbar`, `.navbar-brand`, `.navbar-brand-logo`, `.navbar-link`, `.mobile-menu-item`, `.dropdown-header`, `.dropdown-footer` | Public and admin navigation framing | Default, current, expanded, focused |
| Notifications and feedback | `.duration-label-info`, `.duration-label-success`, `.duration-label-warning`, `.mark-all-read`, `.site-banner`, `.site-banner-close`, `.site-banner-dismiss`, `.site-banner-error`, `.site-banner-icon`, `.site-banner-info`, `.site-banner-success`, `.site-banner-text`, `.site-banner-warning`, `.toast-content`, `.toast-title`, `.token-date`, `.top-actions`, `.notification-item--unread` | Notification delivery, status text, and read state | Info, success, warning, unread, read |
| Password and account security | `.auth-link`, `.checkbox-confirm`, `.checkbox-group`, `.checkbox-hint`, `.checkbox-label`, `.checkbox-row`, `.custom-checkbox`, `.login-header-description`, `.logout-form`, `.passkeys-list-heading`, `.password-fields`, `.password-strength`, `.password-strength-bar`, `.recovery-key`, `.recovery-keys-container`, `.register-header-description` | Authentication, recovery, and credential-management controls | Empty, weak, medium, strong, error, success |
| Form controls and validation | `.field-error`, `.filter-tab`, `.filter-tabs`, `.form-checkbox`, `.form-checkbox-label`, `.form-error`, `.form-footer-link`, `.form-grid`, `.form-help`, `.form-hint`, `.form-input`, `.form-label`, `.form-row`, `.form-select`, `.form-text`, `.form-textarea`, `.lang-select`, `.radio-group`, `.radio-label`, `.required`, `.select-all`, `.select-input` | Forms, language selection, filters, and validation copy | Default, focused, selected, invalid, disabled |
| Location forms | `.checkbox-group`, `.gps-button`, `.moon-form`, `.moon-form-button`, `.moon-form-button--location`, `.moon-form-input`, `.moon-form-input-wrapper`, `.moon-form-row`, `.moon-form-units`, `.moon-form-wrapper`, `.units-select` | Weather and lunar location search forms | Empty, loading, ready, invalid |
| Progress and setup steps | `.loading-dot`, `.progress-bar`, `.progress-fill`, `.progress-fill--success`, `.progress-fill--warning`, `.progress-fill--danger`, `.progress-fill--step-1`, `.progress-fill--step-2`, `.progress-fill--step-3`, `.progress-fill--step-4`, `.progress-fill--step-5`, `.progress-fill--step-6`, `.progress-stats`, `.progress-steps`, `.setup`, `.setup-skip-link`, `.step`, `.vanity-progress` | Installation, recovery, and long-running operations | Pending, active, complete, failed |
| Service configuration choices | `.optimization-actions`, `.service-option`, `.service-status`, `.sub-options`, `.visibility-content`, `.visibility-content-description`, `.visibility-content-title`, `.visibility-option`, `.visibility-options`, `.visibility-radio` | Service selection and account visibility controls | Selected, disabled, saved |
| Table and section helpers | `.section-count`, `.section-header`, `.section-header-title`, `.section-icon`, `.section-title`, `.subsection-title`, `.tab`, `.tab-content`, `.table`, `.table-scroll` | Grouped settings, tab panels, and scrollable records | Default, selected, empty, populated |
| Setup state badges | `.badge-admin`, `.badge-danger`, `.badge-locked`, `.badge-success`, `.badge-user`, `.btn-copy`, `.btn-delete`, `.btn-edit`, `.btn-login`, `.btn-outline`, `.btn-success`, `.btn-warning`, `.copy-btn--copied` | Account-role labels, operation buttons, and copy feedback | Default, success, danger, locked, copied |
| API action and result content | `.api-docs-button-inline`, `.api-docs-link-box`, `.data-footer`, `.data-footer-link`, `.data-footer-text`, `.result-city`, `.result-details`, `.result-item`, `.edit-error-message` | API destinations, source notes, and location results | Ready, empty, invalid, focused |
| History statistics | `.stat-card-value`, `.stat-card-label` | Values and supporting labels in climate summary cards | Ready, unavailable, long value |
| Page subtitles | `.page-header-subtitle` | Supporting copy under page headings | Default, wrapped |
| Weather supporting copy | `.weather-description` | Supporting copy in weather and severe-weather summaries | Default, wrapped |
| Password strength | `.password-strength-bar--weak`, `.password-strength-bar--medium`, `.password-strength-bar--strong` | Password quality indicator states | Weak, medium, strong |
| Feedback and forecast variants | `.flash-alert`, `.flash-alert-dismiss`, `.flash-alert-message`, `.forecast-main`, `.forecast-section`, `.info-box-value--primary`, `.info-content-item`, `.info-content-list`, `[aria-current="page"]` | Inline feedback, forecast composition, emphasized measurements, and active state | Default, active, success, warning, error |
| Map, weather, and branding details | `.code-editor`, `.moon-weather-icon`, `.onion-address-box`, `.onion-preview`, `.severity-extreme`, `.tropical-storm`, `.user-name`, `.uuid` | Weather and event metadata, address previews, and account identifiers | Ready, unavailable, long value |
| Toggle preference content | `.toggle-content`, `.toggle-content-description`, `.toggle-content-title`, `.toggle-group`, `.toggle-item` | Grouped preference controls and supporting copy | Off, on, focused, disabled |
| Admin setting rows | `.setting-description`, `.setting-info`, `.setting-item`, `.setting-key`, `.setting-name`, `.setting-value`, `.update-banner`, `.update-banner-action` | Editable configuration rows and available-update notices | Default, changed, available, error |
| Welcome and empty conditions | `.welcome-section`, `.welcome-section-title`, `.empty-state-text`, `.result-city`, `.result-details`, `.result-item` | First visit, no results, and location selection feedback | Welcome, empty, ready |

### Roles & permissions

| Role | Description | Auth method |
|------|-------------|------------|
| Anonymous | No account — basic API and web access | None |
| Regular User | Registered account — saved locations, subscriptions | Password + session cookie |
| Server Admin | Manages the app configuration and admins | Password with optional TOTP or passkey (AI.md PART 17) |
| Primary Admin | First admin created — cannot be deleted | Password with optional TOTP or passkey (AI.md PART 17) |

Admins manage TOTP from their profile Security page. Enrollment requires a password check and
authenticator verification, and creates ten one-time recovery codes.

**Permission matrix:**

| Action | Anonymous | Regular User | Server Admin |
|--------|-----------|--------------|--------------|
| View weather/alerts/earthquakes/hurricanes/moon | ✅ | ✅ | ✅ |
| curl/terminal output | ✅ | ✅ | ✅ |
| GraphQL queries (read) | ✅ | ✅ | ✅ |
| Save locations (up to 10) | ❌ | ✅ | — |
| Alert subscriptions | ❌ | ✅ | — |
| Admin panel | ❌ | ❌ | ✅ |
| Manage server config | ❌ | ❌ | ✅ |
| Manage admins | ❌ | ❌ | ✅ |
| Manage regular users | ❌ | ❌ | ✅ |

Rate limiting is always on. General read/write/health limits use the AI.md PART 12 defaults per IP for anonymous callers and per token for authenticated callers; the global ceiling is 240 requests/minute. Login is limited per IP and identifier, password reset and registration are per IP, invalid/revoked/expired Bearer tokens trigger a per-IP 5-attempt lockout, and operator-token reveal/rotation and backup restore use the strict per-IP limit. Counters use Redis/Valkey when configured and persist through `server.db` otherwise. Thresholds and windows are editable in the admin panel.

### Cluster administration

The admin panel provides node enrollment with expiring join tokens, node status
details, and shared cluster settings. In shared-database cluster mode, nodes
synchronize versioned server configuration, application secrets, and PGP keys
through the shared database. Node management pages provide the join, status,
settings, and removal flows.

### Data model & sensitivity

**Stored data:** application configuration, admin accounts, regular user accounts, saved locations, alert subscriptions, sessions, the audit log and scheduler state (storage layout: AI.md PART 10).

Scheduled infrastructure alerts monitor database connectivity and disk capacity.
Database probes alert Server Admins after consecutive failures and log recovery;
disk alerts deduplicate paths by filesystem, repeat at most daily, and clear
after usage falls five percentage points below the configured threshold.

**Sensitive data:**
- Admin and user passwords and session tokens are never stored or shown in plaintext (AI.md PART 11)
- SMTP password: stored encrypted
- No third-party API keys are needed (all weather sources are public)

**Cached data (non-sensitive):**
- Weather forecasts stay cached for at most 15 minutes
- Alert data stays cached for at most 5 minutes
- GeoIP lookups are held in memory only for the session

**Data models:**

```go
// Weather represents current conditions and forecast
type Weather struct {
    Location    Location      `json:"location"`
    Current     Current       `json:"current"`
    Forecast    []DayForecast `json:"forecast"`
    LastUpdated time.Time     `json:"last_updated"`
}

// SevereWeatherAlert represents a weather alert
type SevereWeatherAlert struct {
    ID          string    `json:"id"`
    Event       string    `json:"event"`       // tornado, flood, winter_storm, etc.
    Severity    string    `json:"severity"`    // extreme, severe, moderate, minor
    Certainty   string    `json:"certainty"`   // observed, likely, possible
    Urgency     string    `json:"urgency"`     // immediate, expected, future
    Headline    string    `json:"headline"`
    Description string    `json:"description"`
    Instruction string    `json:"instruction"`
    Areas       []string  `json:"areas"`
    Effective   time.Time `json:"effective"`
    Expires     time.Time `json:"expires"`
    Source      string    `json:"source"`      // NOAA, Environment Canada, etc.
}

// Earthquake represents a seismic event
type Earthquake struct {
    ID        string    `json:"id"`
    Magnitude float64   `json:"magnitude"`
    Location  string    `json:"location"`
    Depth     float64   `json:"depth"`       // km
    Time      time.Time `json:"time"`
    Latitude  float64   `json:"lat"`
    Longitude float64   `json:"lon"`
    Tsunami   bool      `json:"tsunami"`
    URL       string    `json:"url"`
}

// Hurricane represents a tropical storm
type Hurricane struct {
    ID        string                   `json:"id"`
    Name      string                   `json:"name"`
    Category  int                      `json:"category"`    // 1-5, 0 for tropical storm
    WindSpeed int                      `json:"wind_speed"`  // mph
    Pressure  int                      `json:"pressure"`    // mb
    Movement  string                   `json:"movement"`    // direction and speed
    Location  string                   `json:"location"`
    Latitude  float64                  `json:"lat"`
    Longitude float64                  `json:"lon"`
    Forecast  []HurricaneForecastPoint `json:"forecast"`
}

// MoonPhase represents lunar data
type MoonPhase struct {
    Phase        string    `json:"phase"`        // new, waxing_crescent, first_quarter, etc.
    Illumination float64   `json:"illumination"` // 0.0-1.0
    Age          float64   `json:"age"`          // days since new moon
    Moonrise     time.Time `json:"moonrise"`
    Moonset      time.Time `json:"moonset"`
}
```

### Trust boundaries & external services

| Service | Trust level | Failure mode |
|---------|-------------|-------------|
| Open-Meteo API | Untrusted (external) | Return cached data; if no cache, return 503 |
| NOAA Weather API | Untrusted (external) | Return cached alerts; if no cache, empty list with stale warning |
| Environment Canada | Untrusted (external) | Same as NOAA |
| UK Met Office | Untrusted (external) | Same as NOAA |
| Australian BOM | Untrusted (external) | Same as NOAA |
| JMA (Japan) | Untrusted (external) | Same as NOAA |
| CONAGUA (Mexico) | Untrusted (external) | Same as NOAA |
| USGS Earthquake API | Untrusted (external) | Return cached; if no cache, empty list |
| NOAA NHC (Hurricanes) | Untrusted (external) | Return cached; if no cache, empty list |
| sapics/ip-location-db | Trusted (downloaded on first run, updated weekly by the scheduler, never embedded) | Fall back to default location on lookup failure |
| Client IP address | Untrusted | Used for GeoIP lookup, security logs, rate limiting, and IP blocklist checks; never trusted as identity |
| User-supplied location | Untrusted | Validate and sanitize before use |
| Admin input (config) | Trusted (authenticated admin) | Validate schema; reject invalid values |

All external API responses are validated before use. Network calls have 30-second timeout. Failed external calls never crash the server.

### Threat model & abuse cases

**Primary assets being protected:**
- Admin credentials and session tokens
- Regular user account data and saved locations
- Server configuration (sensitive SMTP credentials)
- Service availability (DoS protection)

**Trusted inputs:**
- Authenticated admin sessions
- Authenticated user sessions
- Internal scheduler jobs

**Untrusted inputs:**
- All HTTP requests (headers, query params, body, path)
- All external API responses (Open-Meteo, NOAA, USGS, etc.)
- Client IP addresses
- User-supplied location strings

**Main attacker/abuser goals:**
1. Gain admin panel access (credential theft, session hijacking)
2. Scrape weather data to avoid rate limits
3. Exploit external API response parsing (malformed data)
4. Enumerate user accounts
5. Abuse alert subscription system for spam
6. DoS via unbounded queries or expensive lookups
7. SSRF via location parameter
8. Path traversal via location strings or backup filenames

**Required defenses:**
| Threat | Defense |
|--------|---------|
| Credential theft | Passwords are never recoverable and login comparison leaks no timing (AI.md PART 11) |
| Session hijacking | Unguessable session tokens that scripts cannot read (AI.md PART 11) |
| Account enumeration | Same message + timing for wrong-password vs no-such-user |
| Scraping | Rate limiting (AI.md defaults, per IP or per token), 429 + Retry-After |
| Malformed API response | Schema validation before use, never eval/exec |
| SSRF | Location input validated against allowed formats (city name, coordinates, ZIP); no URL input |
| Path traversal | Backup filenames sanitized; never use user input directly in file paths |
| DoS on expensive queries | Rate limit + pagination on all list endpoints; timeouts on all external calls |
| Alert spam | Subscription requires verified user account |

**Explicit non-goals (acceptable risk):**
- GeoIP can apply a configured deny-only country rule, but it is never the sole access-control gate or a substitute for authentication; VPN and proxy bypass are expected
- Regular users are not required to enable two-factor authentication

### Security decisions & exceptions

1. **Admin sign-in follows AI.md PART 17** — password login with optional TOTP or passkey; recovery of a lost admin login is through the server console.

2. **Regular user accounts use password sign-in** — two-factor authentication and passkeys are optional for users, because saved locations and alert subscriptions are a low-stakes feature.

3. **Anonymous weather access** — core weather/alert/earthquake/hurricane data is public with no auth required. Rate limiting is the only protection. This is intentional: weather data is public information.

4. **External API data is fetched server-side** — no client-side fetches to external APIs. This prevents CORS issues and keeps API call patterns server-controlled.

5. **Tor hidden service** — auto-enabled when `tor` binary is found. The .onion address is shown in admin panel. This is a privacy feature, not a security exception.

6. **SAML assertion parser** — login responses are validated by the maintained [`github.com/supatype/saml`](https://github.com/supatype/saml) fork at v0.7.0. The fork binds assertion identity and attribute fields to the SAML namespace and addresses Go advisory GO-2026-6909. The existing `crewjam/saml` dependency remains for SP metadata and SLO operations; its vulnerable response parser is not called. `govulncheck` verifies the reachable call graph.

### Weather data rules

- Cache weather data for 15 minutes (reduce external API calls)
- Accept city name, ZIP/postal code, coordinates, or auto-detect from IP
- ZIP code lookup service for US postal codes
- Return metric or imperial units based on user preference or region
- Fall back to cached data if external API unavailable
- Include data attribution for all external sources

### Severe weather alert rules

- Poll alert sources every 5 minutes
- Deduplicate alerts by ID across sources
- Filter alerts by severity threshold (configurable: extreme, severe, moderate, minor)
- Alerts expire automatically based on expiration timestamp
- WebSocket push for new alerts matching user subscriptions

### User account rules (Multi-User — PART 34 REQUIRED)

- Registration: configurable (open/private); default open. Per AI.md PART 34 the
  mode controls only whether the public self-registration form is reachable —
  admin invite and direct admin create work in both modes
- Email verification required before account activation
- Save up to 10 locations per user
- Subscribe to alerts for saved locations
- Email notifications for severe alerts (optional, per-user setting)
- No authentication required for basic API access (anonymous)
- User self-service: change password, change email, delete account, manage sessions

### Data sources

| Data Type | Source | Update Frequency |
|-----------|--------|------------------|
| Weather Forecasts | Open-Meteo API | 15 minutes |
| US Severe Weather | NOAA Weather API | 5 minutes |
| Canada Alerts | Environment Canada | 5 minutes |
| UK Alerts | UK Met Office | 5 minutes |
| Australia Alerts | Australian BOM | 5 minutes |
| Japan Alerts | JMA (Japan Meteorological Agency) | 5 minutes |
| Mexico Alerts | CONAGUA | 5 minutes |
| Earthquakes | USGS Earthquake API | 1 minute |
| Hurricanes | NOAA National Hurricane Center | 15 minutes |
| Moon Phases | Calculated (no external API) | N/A |
| IP Geolocation | sapics/ip-location-db | Weekly |

### Interfaces & compatibility

**Interfaces.** Every feature is available as a web page (HTML for browsers, plain
text for curl and terminals), as a versioned JSON API, as GraphQL and OpenAPI, and
through the CLI client. An MCP server (Streamable HTTP, public weather operations
as tools) lets AI assistants use the service and is always enabled. The standard server pages (about, help, MCP help, privacy, terms, contact,
security reporting, data protection officer contact, health, preferences) have
real content derived from this document.

### API routes

The versioned JSON API and public API aliases are part of the shipped product contract.
This inventory is checked against the generated OpenAPI document and router registrations.

| Method | Route |
|--------|-------|
| `GET` | `/api/autodiscover` |
| `POST` | `/api/graphql` |
| `GET` | `/api/healthz` |
| `POST` | `/api/mcp` |
| `GET` | `/api/metrics` |
| `GET` | `/api/metrics/{service}` |
| `GET` | `/api/swagger` |
| `GET` | `/api/{api_version}/` |
| `GET` | `/api/{api_version}/blocklist` |
| `GET` | `/api/{api_version}/docs` |
| `GET` | `/api/{api_version}/earthquakes` |
| `GET` | `/api/{api_version}/earthquakes/{id}` |
| `GET` | `/api/{api_version}/forecasts` |
| `GET` | `/api/{api_version}/forecasts/{location}` |
| `GET` | `/api/{api_version}/history` |
| `GET` | `/api/{api_version}/ip` |
| `GET` | `/api/{api_version}/locations/lookup/coords` |
| `GET` | `/api/{api_version}/locations/lookup/zip/{code}` |
| `GET` | `/api/{api_version}/locations/search` |
| `GET` | `/api/{api_version}/moon` |
| `GET` | `/api/{api_version}/moon/calendar` |
| `GET` | `/api/{api_version}/public/users/{username}` |
| `GET` | `/api/{api_version}/server/about` |
| `POST` | `/api/{api_version}/server/auth/2fa` |
| `POST` | `/api/{api_version}/server/auth/admin/passkey/challenge` |
| `POST` | `/api/{api_version}/server/auth/admin/passkey/verify` |
| `GET` | `/api/{api_version}/server/auth/check` |
| `GET` | `/api/{api_version}/server/auth/invite/server/{token}` |
| `POST` | `/api/{api_version}/server/auth/invite/server/{token}` |
| `GET` | `/api/{api_version}/server/auth/invite/user/{token}` |
| `POST` | `/api/{api_version}/server/auth/invite/user/{token}` |
| `POST` | `/api/{api_version}/server/auth/login` |
| `POST` | `/api/{api_version}/server/auth/logout` |
| `GET` | `/api/{api_version}/server/auth/oidc/{provider}` |
| `POST` | `/api/{api_version}/server/auth/oidc/{provider}/callback` |
| `GET` | `/api/{api_version}/server/auth/saml` |
| `GET` | `/api/{api_version}/server/auth/saml/{provider}` |
| `POST` | `/api/{api_version}/server/auth/saml/{provider}/exchange` |
| `POST` | `/api/{api_version}/server/auth/saml/{provider}/slo` |
| `POST` | `/api/{api_version}/server/auth/passkey/challenge` |
| `POST` | `/api/{api_version}/server/auth/passkey/verify` |
| `POST` | `/api/{api_version}/server/auth/password/forgot` |
| `POST` | `/api/{api_version}/server/auth/password/reset` |
| `POST` | `/api/{api_version}/server/auth/recovery/use` |
| `POST` | `/api/{api_version}/server/auth/refresh` |
| `POST` | `/api/{api_version}/server/auth/register` |
| `POST` | `/api/{api_version}/server/auth/verify` |
| `GET` | `/api/{api_version}/server/contact` |
| `POST` | `/api/{api_version}/server/contact` |
| `GET` | `/api/{api_version}/server/dpo` |
| `POST` | `/api/{api_version}/server/graphql` |
| `GET` | `/api/{api_version}/server/healthz` |
| `GET` | `/api/{api_version}/server/help` |
| `GET` | `/api/{api_version}/server/help/mcp` |
| `POST` | `/api/{api_version}/server/mcp` |
| `GET` | `/api/{api_version}/server/metrics` |
| `GET` | `/api/{api_version}/server/metrics/{service}` |
| `GET` | `/api/{api_version}/server/preferences` |
| `POST` | `/api/{api_version}/server/preferences` |
| `GET` | `/api/{api_version}/server/preferences/sync` |
| `GET` | `/api/{api_version}/server/preferences/sync/import` |
| `GET` | `/api/{api_version}/server/preferences/export` |
| `GET` | `/api/{api_version}/server/preferences/import` |
| `GET` | `/api/{api_version}/server/privacy` |
| `GET` | `/api/{api_version}/server/security` |
| `GET` | `/api/{api_version}/server/security/policy` |
| `GET` | `/api/{api_version}/server/security/thanks` |
| `GET` | `/api/{api_version}/server/swagger` |
| `GET` | `/api/{api_version}/server/terms` |
| `GET` | `/api/{api_version}/server/{admin_path}/admins` |
| `POST` | `/api/{api_version}/server/{admin_path}/admins/invite` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/admins/{id}` |
| `GET` | `/api/{api_version}/server/{admin_path}/admins/{id}` |
| `POST` | `/api/{api_version}/server/{admin_path}/admins/{id}/disable` |
| `POST` | `/api/{api_version}/server/{admin_path}/admins/{id}/enable` |
| `GET` | `/api/{api_version}/server/{admin_path}/backup` |
| `POST` | `/api/{api_version}/server/{admin_path}/backup` |
| `POST` | `/api/{api_version}/server/{admin_path}/backup/restore` |
| `GET` | `/api/{api_version}/server/{admin_path}/backup/schedule` |
| `POST` | `/api/{api_version}/server/{admin_path}/backup/schedule` |
| `GET` | `/api/{api_version}/server/{admin_path}/backup/stats` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/backup/{filename}` |
| `GET` | `/api/{api_version}/server/{admin_path}/backup/{filename}` |
| `GET` | `/api/{api_version}/server/{admin_path}/backup/{filename}/download` |
| `GET` | `/api/{api_version}/server/{admin_path}/branding` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/branding` |
| `POST` | `/api/{api_version}/server/{admin_path}/database/optimize` |
| `POST` | `/api/{api_version}/server/{admin_path}/database/test` |
| `POST` | `/api/{api_version}/server/{admin_path}/database/test-config` |
| `POST` | `/api/{api_version}/server/{admin_path}/database/vacuum` |
| `GET` | `/api/{api_version}/server/{admin_path}/email` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/email` |
| `POST` | `/api/{api_version}/server/{admin_path}/email/smtp/autodetect` |
| `GET` | `/api/{api_version}/server/{admin_path}/email/smtp/providers` |
| `GET` | `/api/{api_version}/server/{admin_path}/email/templates` |
| `GET` | `/api/{api_version}/server/{admin_path}/email/templates/{name}` |
| `PUT` | `/api/{api_version}/server/{admin_path}/email/templates/{name}` |
| `POST` | `/api/{api_version}/server/{admin_path}/email/templates/{name}/preview` |
| `POST` | `/api/{api_version}/server/{admin_path}/email/templates/{name}/reset` |
| `POST` | `/api/{api_version}/server/{admin_path}/email/test` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/logs` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/archives` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/audit` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/logs/audit-logs` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/audit-logs` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/audit/download` |
| `POST` | `/api/{api_version}/server/{admin_path}/logs/audit/search` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/audit/stats` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/logging/cef/config` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/logging/export` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/logging/fail2ban/config` |
| `POST` | `/api/{api_version}/server/{admin_path}/logs/logging/fail2ban/configure` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/logging/formats` |
| `PUT` | `/api/{api_version}/server/{admin_path}/logs/logging/formats` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/logging/syslog/config` |
| `POST` | `/api/{api_version}/server/{admin_path}/logs/logging/syslog/configure` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/logging/test` |
| `POST` | `/api/{api_version}/server/{admin_path}/logs/rotate` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/stats` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/stream` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/{type}` |
| `GET` | `/api/{api_version}/server/{admin_path}/logs/{type}/download` |
| `GET` | `/api/{api_version}/server/{admin_path}/metrics/config` |
| `PUT` | `/api/{api_version}/server/{admin_path}/metrics/config` |
| `GET` | `/api/{api_version}/server/{admin_path}/metrics/export` |
| `GET` | `/api/{api_version}/server/{admin_path}/metrics/list` |
| `GET` | `/api/{api_version}/server/{admin_path}/metrics/notifications/channels/{type}` |
| `GET` | `/api/{api_version}/server/{admin_path}/metrics/notifications/errors` |
| `GET` | `/api/{api_version}/server/{admin_path}/metrics/notifications/health` |
| `GET` | `/api/{api_version}/server/{admin_path}/metrics/notifications/summary` |
| `GET` | `/api/{api_version}/server/{admin_path}/metrics/stats` |
| `POST` | `/api/{api_version}/server/{admin_path}/network/geoip` |
| `GET` | `/api/{api_version}/server/{admin_path}/network/i2p` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/network/i2p` |
| `POST` | `/api/{api_version}/server/{admin_path}/network/i2p/regenerate` |
| `POST` | `/api/{api_version}/server/{admin_path}/network/i2p/restart` |
| `POST` | `/api/{api_version}/server/{admin_path}/network/i2p/validate` |
| `GET` | `/api/{api_version}/server/{admin_path}/network/tor` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/network/tor` |
| `POST` | `/api/{api_version}/server/{admin_path}/network/tor/import` |
| `POST` | `/api/{api_version}/server/{admin_path}/network/tor/regenerate` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/network/tor/vanity` |
| `GET` | `/api/{api_version}/server/{admin_path}/network/tor/vanity` |
| `POST` | `/api/{api_version}/server/{admin_path}/network/tor/vanity` |
| `POST` | `/api/{api_version}/server/{admin_path}/network/tor/vanity/apply` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/channels` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/channels/definitions` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/channels/history` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications/channels/initialize` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/channels/queue/stats` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}` |
| `PUT` | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}/disable` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}/enable` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}/stats` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}/test` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/templates` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications/templates` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications/templates/initialize` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications/templates/preview` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/templates/variables` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/notifications/templates/{id}` |
| `GET` | `/api/{api_version}/server/{admin_path}/notifications/templates/{id}` |
| `PUT` | `/api/{api_version}/server/{admin_path}/notifications/templates/{id}` |
| `POST` | `/api/{api_version}/server/{admin_path}/notifications/templates/{id}/clone` |
| `GET` | `/api/{api_version}/server/{admin_path}/pages` |
| `GET` | `/api/{api_version}/server/{admin_path}/pages/{name}` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/pages/{name}` |
| `POST` | `/api/{api_version}/server/{admin_path}/restart` |
| `GET` | `/api/{api_version}/server/{admin_path}/scheduler` |
| `GET` | `/api/{api_version}/server/{admin_path}/scheduler/{name}` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/scheduler/{name}` |
| `POST` | `/api/{api_version}/server/{admin_path}/scheduler/{name}/disable` |
| `POST` | `/api/{api_version}/server/{admin_path}/scheduler/{name}/enable` |
| `GET` | `/api/{api_version}/server/{admin_path}/scheduler/{name}/history` |
| `POST` | `/api/{api_version}/server/{admin_path}/scheduler/{name}/run` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/allowlist` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/allowlist` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/allowlist/check/{ip}` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/security/allowlist/{id}` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/auth` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}/test` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}/metadata` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}/certificate` |
| `POST` | `/api/{api_version}/server/{admin_path}/nodes/join` |
| `POST` | `/api/{api_version}/server/{admin_path}/nodes/leave` |
| `POST` | `/api/{api_version}/server/{admin_path}/nodes/token` |
| `GET` | `/api/{api_version}/server/{admin_path}/nodes` |
| `GET` | `/api/{api_version}/server/{admin_path}/nodes/{node}` |
| `GET` | `/api/{api_version}/server/{admin_path}/nodes/settings` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/nodes/settings` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/blocked-ips` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/blocked-ips` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/security/blocked-ips/expired` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/security/blocked-ips/{ip}` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/blocked-ips/{ip}` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/encryption` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/encryption` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/operator-token` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/operator-token` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/tokens` |
| `POST` | `/api/{api_version}/server/{admin_path}/security/tokens` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/security/tokens/{id}` |
| `GET` | `/api/{api_version}/server/{admin_path}/settings` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/settings` |
| `GET` | `/api/{api_version}/server/{admin_path}/settings/all` |
| `PUT` | `/api/{api_version}/server/{admin_path}/settings/bulk` |
| `PUT` | `/api/{api_version}/server/{admin_path}/settings/cache` |
| `POST` | `/api/{api_version}/server/{admin_path}/settings/cache/clear` |
| `PUT` | `/api/{api_version}/server/{admin_path}/settings/database` |
| `GET` | `/api/{api_version}/server/{admin_path}/settings/export` |
| `POST` | `/api/{api_version}/server/{admin_path}/settings/import` |
| `PUT` | `/api/{api_version}/server/{admin_path}/settings/rate-limit` |
| `GET` | `/api/{api_version}/server/{admin_path}/security/ratelimit` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/security/ratelimit` |
| `POST` | `/api/{api_version}/server/{admin_path}/settings/reload` |
| `POST` | `/api/{api_version}/server/{admin_path}/settings/reset` |
| `GET` | `/api/{api_version}/server/{admin_path}/settings/search` |
| `PUT` | `/api/{api_version}/server/{admin_path}/settings/security` |
| `POST` | `/api/{api_version}/server/{admin_path}/settings/weather` |
| `PUT` | `/api/{api_version}/server/{admin_path}/settings/web` |
| `GET` | `/api/{api_version}/server/{admin_path}/settings/{key}` |
| `PUT` | `/api/{api_version}/server/{admin_path}/settings/{key}` |
| `GET` | `/api/{api_version}/server/{admin_path}/setup` |
| `POST` | `/api/{api_version}/server/{admin_path}/setup` |
| `POST` | `/api/{api_version}/server/{admin_path}/setup/account` |
| `POST` | `/api/{api_version}/server/{admin_path}/setup/complete` |
| `POST` | `/api/{api_version}/server/{admin_path}/setup/security` |
| `POST` | `/api/{api_version}/server/{admin_path}/setup/services` |
| `POST` | `/api/{api_version}/server/{admin_path}/setup/token` |
| `POST` | `/api/{api_version}/server/{admin_path}/setup/verify` |
| `GET` | `/api/{api_version}/server/{admin_path}/ssl` |
| `POST` | `/api/{api_version}/server/{admin_path}/ssl/auto-renew` |
| `GET` | `/api/{api_version}/server/{admin_path}/ssl/dns` |
| `PUT` | `/api/{api_version}/server/{admin_path}/ssl/dns` |
| `GET` | `/api/{api_version}/server/{admin_path}/ssl/dns-records` |
| `POST` | `/api/{api_version}/server/{admin_path}/ssl/dns/check` |
| `POST` | `/api/{api_version}/server/{admin_path}/ssl/obtain` |
| `POST` | `/api/{api_version}/server/{admin_path}/ssl/renew` |
| `POST` | `/api/{api_version}/server/{admin_path}/ssl/revoke` |
| `POST` | `/api/{api_version}/server/{admin_path}/ssl/verify` |
| `GET` | `/api/{api_version}/server/{admin_path}/stats` |
| `GET` | `/api/{api_version}/server/{admin_path}/status` |
| `GET` | `/api/{api_version}/server/{admin_path}/status/health` |
| `GET` | `/api/{api_version}/server/{admin_path}/users` |
| `GET` | `/api/{api_version}/server/{admin_path}/users/invites` |
| `POST` | `/api/{api_version}/server/{admin_path}/users/invites` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/users/invites/{id}` |
| `GET` | `/api/{api_version}/server/{admin_path}/users/invites/{id}` |
| `POST` | `/api/{api_version}/server/{admin_path}/users/settings` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/users/{id}` |
| `PUT` | `/api/{api_version}/server/{admin_path}/users/{id}` |
| `GET` | `/api/{api_version}/server/{admin_path}/web` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/web` |
| `GET` | `/api/{api_version}/server/{admin_path}/web/cors` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/web/cors` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/web/feeds` |
| `GET` | `/api/{api_version}/server/{admin_path}/web/robots` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/web/robots` |
| `GET` | `/api/{api_version}/server/{admin_path}/web/robots/preview` |
| `GET` | `/api/{api_version}/server/{admin_path}/web/security` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/web/security` |
| `GET` | `/api/{api_version}/server/{admin_path}/web/security/preview` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/count` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/preferences` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/preferences` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/read` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/send` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/stats` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/unread` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}/dismiss` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}/read` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/preferences` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/{admin_username}/preferences` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile` |
| `PATCH` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/password` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkeys` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkeys` |
| `DELETE` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkeys/{passkey_id}` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp/disable` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp/enable` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp/recovery/regenerate` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp/setup` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/sessions` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/sessions/logout-all` |
| `GET` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/token` |
| `POST` | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/token` |
| `GET` | `/api/{api_version}/severe-weather` |
| `GET` | `/api/{api_version}/severe-weather/{id}` |
| `GET` | `/api/{api_version}/sun` |
| `GET` | `/api/{api_version}/users` |
| `PATCH` | `/api/{api_version}/users` |
| `DELETE` | `/api/{api_version}/users/account` |
| `DELETE` | `/api/{api_version}/users/avatar` |
| `GET` | `/api/{api_version}/users/avatar` |
| `PATCH` | `/api/{api_version}/users/avatar` |
| `POST` | `/api/{api_version}/users/avatar` |
| `GET` | `/api/{api_version}/users/locations` |
| `POST` | `/api/{api_version}/users/locations` |
| `DELETE` | `/api/{api_version}/users/locations/{id}` |
| `GET` | `/api/{api_version}/users/locations/{id}` |
| `PUT` | `/api/{api_version}/users/locations/{id}` |
| `PUT` | `/api/{api_version}/users/locations/{id}/alerts` |
| `GET` | `/api/{api_version}/users/notifications` |
| `GET` | `/api/{api_version}/users/notifications/count` |
| `GET` | `/api/{api_version}/users/notifications/preferences` |
| `PATCH` | `/api/{api_version}/users/notifications/preferences` |
| `PATCH` | `/api/{api_version}/users/notifications/read` |
| `GET` | `/api/{api_version}/users/notifications/stats` |
| `GET` | `/api/{api_version}/users/notifications/unread` |
| `DELETE` | `/api/{api_version}/users/notifications/{id}` |
| `PATCH` | `/api/{api_version}/users/notifications/{id}/dismiss` |
| `PATCH` | `/api/{api_version}/users/notifications/{id}/read` |
| `GET` | `/api/{api_version}/users/preferences` |
| `POST` | `/api/{api_version}/users/preferences` |
| `DELETE` | `/api/{api_version}/users/preferences/{id}` |
| `PUT` | `/api/{api_version}/users/preferences/{id}` |
| `GET` | `/api/{api_version}/users/security/2fa` |
| `POST` | `/api/{api_version}/users/security/2fa/disable` |
| `POST` | `/api/{api_version}/users/security/2fa/enable` |
| `GET` | `/api/{api_version}/users/security/2fa/setup` |
| `POST` | `/api/{api_version}/users/security/2fa/verify` |
| `POST` | `/api/{api_version}/users/security/email` |
| `GET` | `/api/{api_version}/users/security/passkeys` |
| `POST` | `/api/{api_version}/users/security/passkeys` |
| `DELETE` | `/api/{api_version}/users/security/passkeys/{passkey_id}` |
| `POST` | `/api/{api_version}/users/security/password` |
| `POST` | `/api/{api_version}/users/security/recovery/regenerate` |
| `DELETE` | `/api/{api_version}/users/sessions` |
| `GET` | `/api/{api_version}/users/sessions` |
| `DELETE` | `/api/{api_version}/users/sessions/{id}` |
| `GET` | `/api/{api_version}/users/settings` |
| `PATCH` | `/api/{api_version}/users/settings` |
| `GET` | `/api/{api_version}/users/subscriptions` |
| `POST` | `/api/{api_version}/users/subscriptions` |
| `PUT` | `/api/{api_version}/users/subscriptions/{id}` |
| `GET` | `/api/{api_version}/users/tokens` |
| `POST` | `/api/{api_version}/users/tokens` |
| `DELETE` | `/api/{api_version}/users/tokens/{id}` |
| `GET` | `/api/{api_version}/weather` |
| `GET` | `/api/{api_version}/weather/alerts` |
| `GET` | `/api/{api_version}/weather/forecast` |
| `GET` | `/api/{api_version}/weather/history` |
| `GET` | `/api/{api_version}/weather/locations` |
| `GET` | `/api/{api_version}/weather/moon` |
| `GET` | `/api/{api_version}/weather/{location}` |
| `POST` | `/mcp` |

**Syndication.** The primary public resource is the earthquake list (USGS events of
magnitude 2.5 and above from the last seven days, each linked to its detail page). The
Atom and RSS feeds always serve it, newest first, with plain-text titles and summaries;
a failed upstream read yields a valid empty feed. The sitemap lists only public pages
that `robots.txt` allows.

**Compatibility.** No external weather service's API is emulated. Feature
compatibility only. No RFC-defined protocol is implemented by the application
itself.

**Guest preferences (cookies, never stored server-side).**

| Cookie | Allowed values | Default | Export/import |
|--------|----------------|---------|---------------|
| `wthr_pref_units` | `metric`, `imperial` | region based | exported and imported with `theme` and `lang` |

### Weather capabilities

- **Current weather and forecast** for a city name, ZIP/postal code, coordinates or the visitor's detected location; hourly and daily breakdown; saved locations for signed-in users
- **Severe weather** — active alerts for the resolved location or by event type, single event detail
- **Earthquakes** — recent events, single event detail
- **Hurricanes** — active tropical storms with forecast tracks, single storm detail
- **Astronomy** — current moon phase, monthly moon calendar, sunrise and sunset
- **Location tools** — search by name, ZIP/postal code lookup, reverse geocoding of coordinates, detect location from the client IP
- **History** — recent weather history for a location
- **Real-time** — WebSocket stream of notifications for subscribed alerts
- **Accounts** — saved locations (up to 10), per-location alert subscriptions, email notifications, self-service profile and session management
- **Administration** — dashboard, settings, admins and users, security, logs, backup, SSL, scheduler, notifications, updates; reachable only by typing the admin URL, never linked from a public page
