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
| Weather Forecasts | 16-day global forecasts with hourly/daily breakdown and current/hourly air quality; current weather and forecast GraphQL fields expose the same typed data as REST |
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

### Weather configuration

The Weather settings page persists these project-specific keys in `server.yml` and applies changes without a server restart. Integer durations use the units shown.

| Setting | Default | Meaning |
|---------|---------|---------|
| `weather.sources.openmeteo.enabled` | `true` | Enable the Open-Meteo source. |
| `weather.sources.openmeteo.base_url` | `https://api.open-meteo.com` | Open-Meteo API base URL. |
| `weather.sources.openmeteo.timeout` | `30` seconds | Open-Meteo request timeout; non-negative. |
| `weather.sources.openmeteo.retry_attempts` | `3` | Open-Meteo retry attempts; non-negative. |
| `weather.sources.usgs_earthquake.enabled` | `false` | Enable USGS earthquake data. |
| `weather.sources.nhc_hurricane.enabled` | `false` | Enable NOAA NHC hurricane data. |
| `weather.cache.enabled` | `true` | Enable the weather response cache. |
| `weather.cache.ttl` | `900` seconds | Weather cache lifetime; non-negative. |
| `weather.cache.max_size` | `100` MB | Maximum cache size; non-negative. |
| `weather.features.forecast` | `true` | Enable forecast responses. |
| `weather.features.current_weather` | `true` | Enable current-weather responses. |
| `weather.features.historical_data` | `false` | Enable historical weather responses. |
| `weather.alerts.enabled` | `true` | Enable severe-weather alerts. |
| `weather.alerts.check_interval` | `15` minutes | Alert refresh interval; non-negative. |
| `weather.alerts.severity_threshold` | `moderate` | Minimum severity: `minor`, `moderate`, `severe`, or `extreme`. |
| `weather.api.rate_limit` | `60` requests/minute | Weather API request limit; non-negative. |
| `weather.api.max_forecast_days` | `16` days | Maximum forecast horizon; non-negative. |
| `weather.api.max_historical_days` | `365` days | Maximum history horizon; non-negative. |

### Homepage

- **Title:** `Weather Forecast` (`index.page_heading`)
- **Description:** `Get accurate weather forecasts for any location` (`index.page_subtitle`)
- **Sections, in order:**
  - `weather_lookup`: “Search locations”, using the `Weather lookup` component
  - `current_weather`: “Current Weather”, using the `Current weather` component when a location is available
  - `forecast`: “Forecast”, using the `Forecast` component when weather data is available

### UI components

| Name | Block and elements | Variants | States |
|------|--------------------|----------|--------|
| Current weather | `.current-weather`, `.weather-container`, `.weather-header`, `.weather-details`, `.weather-icon`, `.weather-stats` | Current conditions and unavailable data | Loading, ready, unavailable |
| Weather lookup | `.search-form--lead`, `.weather-form`, `.weather-form-wrapper`, `.weather-form-row`, `.weather-form-input-wrapper`, `.weather-form-input`, `.weather-form-button-row`, `.weather-form-button`, `.weather-form-button--location`, `.weather-form-units` | Search and geolocation | Empty, valid, invalid, submitting |
| Forecast | `.forecast-card`, `.forecast-card-header`, `.forecast-card-content`, `.forecast-icon`, `.forecast-temp`, `.forecast-temp-high`, `.forecast-temp-low`, `.forecast-feels-like`, `.forecast-condition`, `.forecast-details`, `.forecast-details-mobile`, `.forecast-main`, `.forecast-section`, `.forecast-table`, `.day-header`, `.wind-info`, `.precipitation`, `.mobile-forecast` | Daily and hourly forecasts | Ready, empty, unavailable |
| Severe weather alert | `.alert-card`, `.alert-header`, `.alert-title`, `.alert-description`, `.alert-details`, `.alert-instruction` | Severity and alert type | Active, expanded, dismissed |
| Earthquake result and map | `.earthquake-item`, `.earthquake-item-content`, `.earthquake-item--minor`, `.earthquake-item--light`, `.earthquake-item--moderate`, `.earthquake-item--strong`, `.earthquake-item--tsunami`, `.earthquake-map-attribution`, `.earthquake-map-control`, `.earthquake-map-controls`, `.earthquake-map-error`, `.earthquake-map-marker`, `.earthquake-map-marker-hit`, `.earthquake-map-marker-major`, `.earthquake-map-marker-minor`, `.earthquake-map-marker-moderate`, `.earthquake-map-marker-strong`, `.earthquake-map-surface`, `.eq-details`, `.map-fallback` | Magnitude, map focus and expandable event details; native SVG markers and map controls | Default, hover, focused, details expanded, loading, failed |
| Map popup | `.map-popup`, `.map-popup-dialog`, `.map-popup-title`, `.map-popup-place`, `.map-popup-time`, `.map-popup-warning`, `.map-popup-link` | Event-specific content | Default, focused |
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
| Admin page sections | `.admin-action-link`, `.admin-content`, `.admin-actions`, `.admin-main-col`, `.admin-link-grid`, `.admin-link-card`, `.admin-link-card-link`, `.admin-link-card-text`, `.admin-detail-list`, `.admin-detail-list-term`, `.admin-detail-list-value`, `.admin-settings-note`, `.admin-settings-note-text`, `.section-card`, `.section-card-title` | Admin page content and navigation cards | Default, responsive |
| Admin tables and logs | `.admin-table`, `.admin-table-full`, `.admin-table-header`, `.admin-table-head-row`, `.admin-table-head-cell`, `.admin-table-head-cell-right`, `.admin-table-body-row`, `.admin-table-body-cell`, `.admin-table-body-cell-right`, `.admin-table-caption`, `.admin-table-scroll`, `.admin-table-link`, `.admin-logs-table`, `.admin-logs-cell`, `.admin-logs-cell-comment`, `.admin-logs-cell-cyan`, `.admin-logs-cell-mono` | Admin record and event tables | Empty, populated, scrollable |
| Admin status and records | `.admin-status`, `.admin-status-dot`, `.admin-status-text`, `.admin-flag`, `.admin-flag--off`, `.admin-flag--on`, `.admin-flag-icon`, `.admin-role-badge`, `.admin-role-badge-admin`, `.admin-role-default-badge`, `.admin-user-primary`, `.admin-alert`, `.admin-alert-success`, `.admin-alert-error`, `.admin-alert-warning`, `.admin-alert-info`, `.admin-error-text`, `.admin-loading-text`, `.admin-no-data-text`, `.admin-warning-box`, `.admin-break-all`, `.admin-token-button`, `.alert-result` | Admin state and operation feedback | Success, warning, error, loading, empty |
| Statistics box | `.stat-box`, `.stat-box-label`, `.stat-box-value` | Weather and service measurements | Ready, unavailable |
| Weather information panel | `.info-box`, `.info-box-styled`, `.info-box-content`, `.info-box-item`, `.info-box-label`, `.info-box-title`, `.info-box-title--lunar`, `.info-box-title--solar`, `.info-box-value`, `.info-content`, `.info-grid`, `.info-item`, `.info-row` | Weather and lunar information | Ready, unavailable |
| Earthquake details | `.eq-detail-attribute`, `.eq-detail-attribute-label`, `.eq-detail-attribute-meta`, `.eq-detail-attribute-value`, `.eq-detail-grid`, `.eq-detail-summary`, `.eq-detail-title`, `.eq-details`, `.eq-info`, `.eq-magnitude`, `.eq-magnitude-badge`, `.eq-magnitude-badge--light`, `.eq-magnitude-badge--major`, `.eq-magnitude-badge--minor`, `.eq-magnitude-badge--moderate`, `.eq-magnitude-badge--strong`, `.eq-magnitude-label`, `.eq-tsunami-alert` | Event magnitude, location, and tsunami details | Minor, moderate, major, tsunami |
| Alert details | `.alert-area`, `.alert-close`, `.alert-content`, `.alert-dismissible`, `.alert-distance`, `.alert-error`, `.alert-expand`, `.alert-headline`, `.alert-icon`, `.alert-info`, `.alert-message`, `.alert-meta`, `.alert-section`, `.alert-success`, `.alert-type`, `.alert-warning`, `.alerts-grid` | Weather alert summaries and expanded details | Info, success, warning, error, dismissed |
| Settings and theme controls | `.settings-category`, `.settings-category-title`, `.settings-divider`, `.settings-form`, `.settings-grid`, `.settings-label`, `.settings-nav`, `.settings-nav-item`, `.theme-btn`, `.theme-button`, `.theme-icon`, `.theme-option`, `.theme-options`, `.theme-preview`, `.theme-preview--auto`, `.theme-preview--dark`, `.theme-preview--light`, `.theme-toggle-form`, `.theme-toggle-inline`, `.theme-toggle-label`, `.theme-toggle-row` | Server and user preferences | Dark, light, auto, selected |
| Notification center | `.notification-actions`, `.notification-badge`, `.notification-bell`, `.notification-content`, `.notification-dot`, `.notification-dropdown`, `.notification-empty`, `.notification-header`, `.notification-icon`, `.notification-item`, `.notification-record`, `.notification-record--unread`, `.notification-list`, `.notification-message`, `.notification-time`, `.notification-title`, `.notification-type`, `.notification-type--alert`, `.notification-type--error`, `.notification-type--info`, `.notification-type--success`, `.notification-type--warning`, `.bell-button`, `.bell-icon` | Notification list and unread state | Empty, unread, read |
| Notification duration control | `.notification-duration-control`, `.notification-duration-control-range`, `.slider-row`, `.slider-label`, `.slider-label-success`, `.slider-label-info`, `.slider-label-warning` | Configurable notification display duration | Default, focused, disabled |
| API token management | `.token-box`, `.token-dates`, `.token-display`, `.token-info`, `.token-item`, `.token-meta`, `.token-name`, `.token-prefix`, `.token-scopes`, `.token-value` | API token list and copy view | Active, revoked, expired |
| Passkey management | `.admin-passkey-list`, `.admin-passkey-item`, `.admin-passkey-details`, `.admin-passkey-meta`, `.admin-passkey-rename-form`, `.admin-passkey-delete-form`, `.passkey-recovery-list`, `.passkeys-list-heading`, `.passkey-name-field-group`, `.passkey-item`, `.passkey-item-name`, `.passkey-item-meta`, `.passkey-item-delete-btn` | Admin and user passkey registration, recovery-key acknowledgement, listing, rename, and removal | Empty, registered, pending acknowledgement, error |
| Scheduler status | `.scheduler-actions`, `.scheduler-error`, `.scheduler-inline-form`, `.scheduler-legend`, `.scheduler-status`, `.scheduler-summary`, `.scheduler-task-id`, `.scheduler-task-link`, `.scheduler-task-name` | Scheduled task status and controls | Success, failed, running, pending, disabled |
| Authentication pages | `.auth-card`, `.auth-container`, `.auth-form`, `.auth-icon`, `.auth-links`, `.auth-message`, `.auth-subtitle` | Sign-in and account verification | Default, error, success |
| Admin tabs and alerts | `.admin-tabs`, `.admin-tab`, `.admin-tab-content`, `.admin-alert`, `.admin-alert-success`, `.admin-alert-error`, `.admin-alert-warning`, `.admin-alert-info`, `.admin-tab[aria-selected]`, `.admin-tab-content[hidden]`, `.admin-alert[hidden]` | Active tabs and info/success/warning/error alerts | Selected, hidden, shown |
| Setup flow | `.login-container`, `.login-card`, `.login-header`, `.login-subtitle`, `.login-footer`, `.login-info`, `.login-info-text`, `.login-help`, `.login-help-text`, `.setup-container`, `.setup-card`, `.setup-header`, `.setup-icon`, `.setup-subtitle`, `.setup-progress`, `.setup-badge`, `.setup-skip` | Setup steps and standalone screens | Default, error, success |
| Profile menu | `.profile-avatar`, `.avatar`, `.profile-dropdown`, `.profile-dropdown-header`, `.profile-dropdown-name`, `.profile-dropdown-role`, `.profile-dropdown-menu`, `.profile-dropdown-item` | User identity and menu actions | Open, closed, focused |
| Administrative action groups | `.action-buttons`, `.actions`, `.button-group`, `.btn-group`, `.btn-group--vertical`, `.top-actions`, `.admin-breadcrumb-link`, `.admin-settings-note-emphasis` | Grouped actions, breadcrumb links, and emphasized settings notes | Default, focused, responsive |
| Administrative cards | `.action-card`, `.action-info-description`, `.action-info-list`, `.action-info-title`, `.cache-status`, `.card-description`, `.note-box`, `.note-box-text`, `.section-card`, `.section-card-title` | Database, system, and editor information panels | Default, loading, error, ready |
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
| Cookie consent | `.cookie-form`, `.cookie-button-form`, `.cookie-banner-button`, `.cookie-policy-link`, `.cookie-preferences-link` | Consent actions and policy destinations | Unanswered, accepted, declined |
| Help and contact content | `.contact-honeypot`, `.help-content`, `.help-list`, `.help-list-item`, `.help-section`, `.help-summary`, `.help-text`, `.history-form` | Help articles, support forms, and historical lookup controls | Default, empty, submitted |
| Modal and dropdown details | `.dropdown-footer`, `.dropdown-header`, `.modal-auto-close`, `.modal-body-text`, `.modal-body-text-center`, `.modal-body-text-spacing`, `.modal-close`, `.modal-footer`, `.modal-header`, `.modal-title`, `.modal-input-full`, `.modal-md`, `.modal-overlay` | Dialog, dropdown, and form-dialog content | Open, focused, validation error, closed |
| Navigation and page framing | `.back-link`, `.back-link-link`, `.header-actions`, `.header-preferences`, `.nav-collapsed`, `.nav-link--top`, `.nav-list`, `.nav-logout`, `.nav-root`, `.nav-section`, `.nav-section-header`, `.nav-section-icon`, `.navbar`, `.navbar-brand`, `.navbar-brand-logo`, `.navbar-link`, `.mobile-menu-item`, `.dropdown-header`, `.dropdown-footer` | Public and admin navigation framing | Default, current, expanded, focused |
| Notifications and feedback | `.duration-label-info`, `.duration-label-success`, `.duration-label-warning`, `.is-dismissing`, `.mark-all-read`, `.site-banner`, `.site-banner-close`, `.site-banner-dismiss`, `.site-banner-error`, `.site-banner-icon`, `.site-banner-info`, `.site-banner-success`, `.site-banner-text`, `.site-banner-warning`, `.toast-content`, `.toast-title`, `.token-date`, `.top-actions`, `.notification-item--unread` | Notification delivery, status text, timed dismissal and read state | Info, success, warning, dismissing, unread, read |
| Component gallery fixture | `.admin-user-badges`, `.component-banner-stack`, `.component-setup-preview`, `.component-title` | Responsive composition of shared components on `/debug/components` | Default, narrow, RTL |
| Password and account security | `.auth-link`, `.checkbox-confirm`, `.checkbox-group`, `.checkbox-hint`, `.checkbox-label`, `.checkbox-row`, `.custom-checkbox`, `.login-header-description`, `.logout-form`, `.passkeys-list-heading`, `.password-fields`, `.password-strength`, `.password-strength-bar`, `.recovery-key`, `.recovery-keys-container`, `.register-header-description` | Authentication, recovery, and credential-management controls | Empty, weak, medium, strong, error, success |
| Form controls and validation | `.field-error`, `.filter-tab`, `.filter-tabs`, `.form-checkbox`, `.form-checkbox-label`, `.form-error`, `.form-footer-link`, `.form-grid`, `.form-help`, `.form-hint`, `.form-input`, `.form-label`, `.form-row`, `.form-select`, `.form-text`, `.form-textarea`, `.lang-select`, `.radio-group`, `.radio-label`, `.required`, `.select-all`, `.select-input` | Forms, language selection, filters, and validation copy | Default, focused, selected, invalid, disabled |
| Location forms | `.checkbox-group`, `.gps-button`, `.moon-form`, `.moon-form-button`, `.moon-form-button--location`, `.moon-form-input`, `.moon-form-input-wrapper`, `.moon-form-row`, `.moon-form-units`, `.moon-form-wrapper`, `.units-select` | Weather and lunar location search forms | Empty, loading, ready, invalid |
| Progress and setup steps | `.loading-dot`, `.progress-bar`, `.progress-fill`, `.progress-fill--success`, `.progress-fill--warning`, `.progress-fill--danger`, `.progress-fill--step-1`, `.progress-fill--step-2`, `.progress-fill--step-3`, `.progress-fill--step-4`, `.progress-fill--step-5`, `.progress-fill--step-6`, `.progress-stats`, `.progress-steps`, `.setup`, `.setup-skip-link`, `.step`, `.vanity-progress` | Installation, recovery, and long-running operations | Pending, active, complete, failed |
| Service configuration choices | `.optimization-actions`, `.service-option`, `.service-status`, `.sub-options`, `.visibility-content`, `.visibility-content-description`, `.visibility-content-title`, `.visibility-option`, `.visibility-options`, `.visibility-radio` | Service selection and account visibility controls | Selected, disabled, saved |
| Table and section helpers | `.section-count`, `.section-header`, `.section-header-title`, `.section-icon`, `.section-title`, `.subsection-title`, `.tab`, `.tab-content`, `.table`, `.table-scroll` | Grouped settings, tab panels, and scrollable records | Default, selected, empty, populated |
| Setup state badges | `.badge-admin`, `.badge-danger`, `.badge-locked`, `.badge-success`, `.badge-user`, `.btn-copy`, `.btn-delete`, `.btn-edit`, `.btn-login`, `.btn-outline`, `.btn-success`, `.btn-warning`, `.copy-btn.is-copied` | Account-role labels, operation buttons, and copy feedback | Default, success, danger, locked, copied |
| API action and result content | `.api-docs-button-inline`, `.api-docs-link-box`, `.data-footer`, `.data-footer-link`, `.data-footer-text`, `.result-city`, `.result-details`, `.result-item`, `.edit-error-message` | API destinations, source notes, and location results | Ready, empty, invalid, focused |
| History statistics | `.stat-card-value`, `.stat-card-label` | Values and supporting labels in climate summary cards | Ready, unavailable, long value |
| Weather supporting copy | `.weather-description` | Supporting copy in weather and severe-weather summaries | Default, wrapped |
| Password strength | `.password-strength-bar--weak`, `.password-strength-bar--medium`, `.password-strength-bar--strong` | Password quality indicator states | Weak, medium, strong |
| Feedback and forecast variants | `.flash-alert`, `.flash-alert-dismiss`, `.flash-alert-message`, `.forecast-main`, `.forecast-section`, `.info-box-value--primary`, `.info-content-item`, `.info-content-list`, `[aria-current="page"]` | Inline feedback, forecast composition, emphasized measurements, and active state | Default, active, success, warning, error |
| Map, weather, and branding details | `.code-editor`, `.moon-weather-icon`, `.onion-address-box`, `.onion-preview`, `.severity-extreme`, `.tropical-storm`, `.user-name`, `.uuid` | Weather and event metadata, address previews, and account identifiers | Ready, unavailable, long value |
| CAPTCHA provider widgets | `.g-recaptcha`, `.h-captcha` | Bounded mount points for the configured third-party CAPTCHA widget | Configured, loaded |
| Toggle preference content | `.toggle-content`, `.toggle-content-description`, `.toggle-content-title`, `.toggle-group`, `.toggle-item` | Grouped preference controls and supporting copy | Off, on, focused, disabled |
| Admin setting rows | `.setting-description`, `.setting-info`, `.setting-item`, `.setting-key`, `.setting-name`, `.setting-value`, `.update-banner`, `.update-banner-action` | Editable configuration rows and available-update notices | Default, changed, available, error |
| Welcome and empty conditions | `.welcome-section`, `.welcome-section-title`, `.empty-state-text`, `.result-city`, `.result-details`, `.result-item` | First visit, no results, and location selection feedback | Welcome, empty, ready |

### JavaScript features

| Feature | User action | Why HTML and CSS cannot do it |
|---------|-------------|--------------------------------|
| Browser geolocation for weather lookup | Choose the location button to use the device's current coordinates for a weather lookup. | Only browser JavaScript can request permission and read coordinates through the Geolocation API; the page retains manual search and server-side IP location when unavailable. |
| Live subscribed weather alerts | Keep the notifications page current when a subscribed severe weather alert arrives. | HTML and CSS cannot open or receive data from the project's WebSocket notification stream; the page also renders existing notifications without JavaScript. |
| Passkey ceremonies | Choose passkey sign-in, registration, or reauthentication. | The browser WebAuthn API must create or retrieve a credential and return its cryptographic assertion; password and TOTP alternatives remain available where specified. |
| Password strength feedback | Type a password on account setup or password-change forms to see its strength. | HTML constraint validation cannot calculate the project's multi-level password strength result; server-side password policy remains authoritative. |
| Location autocomplete | Type a location query and select a matching suggestion. | Suggestions depend on asynchronous geocoding results for the current query; static HTML cannot request and update those results as the user types. |
| Earthquake map interaction | Inspect event markers, choose an event, pan or zoom the map, and open its event details. | The map must transform geographic coordinates and respond to pointer and keyboard input; server-rendered HTML cannot update that view after interaction. |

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

- **Weather:** location, current conditions, forecasts and last update time.
- **Severe weather alert:** source ID, event, severity, certainty, urgency,
  headline, description, instructions, affected areas, effective and expiry
  times, and source.
- **Earthquake:** USGS ID, magnitude, place, time, coordinates, depth, event
  type, source URL, tsunami indicator, review status, felt reports, intensity
  values, optional PAGER alert level, magnitude type, network and update time.
  Distance from a requested location is calculated for that response.
- **Hurricane:** NOAA ID, name, classification, wind speed, pressure, movement,
  current position and forecast positions.
- **Moon phase:** phase name, illuminated fraction, lunar age, and moonrise and
  moonset times.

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
- GeoIP is always active and can apply configured allow/deny country rules plus unknown-location and active Tor-host policies, but it is never the sole access-control gate or a substitute for authentication; VPN and proxy bypass are expected
- Operators may restrict named public earthquake details by country, `UNKNOWN`, or `TOR`; these policies never grant access or bypass authentication
- Regular users are not required to enable two-factor authentication

### Security decisions & exceptions

1. **Admin sign-in follows AI.md PART 17** — password login with optional TOTP or passkey; recovery of a lost admin login is through the server console.

2. **Regular user accounts use password sign-in** — two-factor authentication and passkeys are optional for users, because saved locations and alert subscriptions are a low-stakes feature.

3. **Anonymous public data** — weather, alerts, earthquake lists, and hurricane data require no login. Operators may restrict specific earthquake details by location; rate limiting and the rest of the security pipeline always remain active.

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

- Regular user accounts: included by this project's required PART 34 implementation.
- Registration: configurable as `open` (default) or `private`; private mode
  disables public registration while admin invitations and direct creation remain
  available.
- Admin-issued user invites bind a fixed username and role, are single-use, and
  store only a token hash; the invitee supplies a normalized unique email and
  password. Invite consumption, account creation, default preferences, and any
  required email-verification token commit atomically. Email verification is
  sent when configured SMTP is enabled; those accounts remain pending until
  the verification link is used. Invite validation reveals only validity,
  fixed username, and expiry; list/detail responses never expose token hashes.
- Direct admin creation accepts username, account email, and one of the built-in
  `admin`, `moderator`, or `user` role slugs, creates a passwordless
  `pending_activation` account, and issues a
  single-use 24-hour activation link. SMTP delivery hides the URL after a
  successful send; otherwise the API returns a copyable URL for manual delivery.
  The user sets their own password, and successful activation marks the
  delivered account email verified.
- Email verification required before account activation
- Save up to 10 locations per user
- Subscribe to alerts for saved locations
- Email notifications for severe alerts (optional, per-user setting)
- No authentication required for basic API access (anonymous)
- User self-service: change password, change email, delete account, manage sessions
- Self-service data exports and account deletion requests require fresh identity verification;
  exports are encrypted and temporary, and deletion has a cooling-off period with a one-time
  status capability.

### Data sources

| Data Type | Source | Update Frequency |
|-----------|--------|------------------|
| Weather Forecasts | Open-Meteo Forecast API | 15 minutes |
| Air Quality | Open-Meteo Air Quality API | 15 minutes |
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
Route-specific request fields and response examples are documented in `docs/api.md`.

| Method | Route | Authentication | Purpose | Request summary | Response summary | GraphQL field |
|--------|-------|----------------|---------|-----------------|------------------|---------------|
| GET | `/api/autodiscover` | Public; optional Bearer identity | Discover server capabilities | Arguments: none; no body | Standard envelope containing `data.name`, `data.version`, `data.api.current_version`, public-origin `data.urls`, and available `data.cli_versions` plus `data.cli_min_version`; exposed `data.onion` / `data.i2p` only when enabled and explicitly exposed; no configuration schema or settings | autodiscover |
| GET | `/api/{api_version}/cli/binaries/{filename}` | Public, or Bearer when `cli.binary_download.require_auth` is enabled | Download a verified CLI release binary | Filename path parameter; no body | Binary data or a documented API error | - (Binary) |
| POST | `/api/graphql` | Optional Bearer token; authorization is enforced per GraphQL field | Execute a GraphQL query operation | GraphQL query document and field-specific query inputs; mutations are not supported | GraphQL data and errors | - (Transport) |
| GET | `/api/graphql` | Public; optional Bearer identity | Execute a GraphQL query | Query string (`query`, optional `variables`, and optional `operationName`); query operations only | GraphQL data and errors | - (Transport) |
| GET | `/api/healthz` | Public; optional Bearer identity | Read server health | Arguments: none; no body | JSON health status | health |
| POST | `/api/mcp` | Bearer token required | Handle an MCP JSON-RPC request | JSON-RPC request and MCP protocol headers | JSON-RPC result or protocol error | — |
| POST | `/mcp` | Bearer token required | Handle an MCP JSON-RPC request through the root alias | JSON-RPC request and MCP protocol headers | JSON-RPC result or protocol error | — |
| GET | `/api/metrics` | Per-service metrics Bearer token (unless unauthenticated metrics are enabled) | Read service metrics | Path/query parameters shown in route; no body | Prometheus text or an authentication error | - (Internal) |
| GET | `/api/metrics/{service}` | Per-service metrics Bearer token (unless unauthenticated metrics are enabled) | Read service metrics | Path/query parameters shown in route; no body | Prometheus text or an authentication error | - (Internal) |
| GET | `/api/swagger` | Public; optional Bearer identity | Read the OpenAPI document | Arguments: none; no body | OpenAPI JSON document | swagger |
| GET | `/api/{api_version}` | Public; optional Bearer identity | Discover the versioned API root | Arguments: `apiVersion: String!`; no body | Same discovery envelope and data as `/api/autodiscover`; `/api/{api_version}/` redirects `301` to this path | api |
| GET | `/api/{api_version}/blocklist` | Public; optional Bearer identity | Read blocklist data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | blocklist |
| GET | `/api/{api_version}/docs` | Public; optional Bearer identity | Read docs | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | docs |
| GET | `/api/{api_version}/earthquakes` | Public; optional Bearer identity | Read earthquakes data | Arguments: `apiVersion: String!`, `feed: String`; no body | JSON success data; upstream failure returns `503` with `Retry-After` | earthquakes |
| GET | `/api/{api_version}/earthquakes/{id}` | Public; optional Bearer identity | Read earthquakes data | Arguments: `apiVersion: String!`, `id: String!`; no body | JSON success data or a documented API error | earthquakesId |
| GET | `/api/{api_version}/forecasts` | Public; optional Bearer identity | Read daily and hourly forecasts with air quality when available | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `days: Int`, `units: String`; no body | JSON success data or a documented API error | forecasts |
| GET | `/api/{api_version}/forecasts/{location}` | Public; optional Bearer identity | Read daily and hourly forecasts with air quality when available | Arguments: `apiVersion: String!`, `location: String!`, `days: Int`, `units: String`; no body | JSON success data or a documented API error | forecastsLocation |
| GET | `/api/{api_version}/history` | Public; optional Bearer identity | Read history data | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `date: String`, `years: Int`; no body | JSON success data or a documented API error | history |
| GET | `/api/{api_version}/ip` | Public; optional Bearer identity | Read ip | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | ip |
| GET | `/api/{api_version}/locations/lookup/coords` | Public; optional Bearer identity | Read coords | Arguments: `apiVersion: String!`, `lat: Float!`, `lon: Float!`; no body | JSON success data or a documented API error | lookupLocationCoordinates |
| GET | `/api/{api_version}/locations/lookup/zip/{code}` | Public; optional Bearer identity | Read zip | Arguments: `apiVersion: String!`, `code: String!`; no body | JSON success data or a documented API error | lookupLocationZip |
| GET | `/api/{api_version}/locations/search` | Public; optional Bearer identity | Search the resource | Arguments: `apiVersion: String!`, `q: String!`; no body | JSON success data or a documented API error | searchLocations |
| GET | `/api/{api_version}/moon` | Public; optional Bearer identity | Read moon data | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`; no body | JSON success data or a documented API error | moon |
| GET | `/api/{api_version}/moon/calendar` | Public; optional Bearer identity | Read calendar | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `year: Int`, `month: Int`; no body | JSON success data or a documented API error | moonCalendar |
| GET | `/api/{api_version}/users/{username}` | Public; optional Bearer identity (only when multi-user is enabled) | Read users data | Arguments: `apiVersion: String!`, `username: String!`; no body | JSON success data or a documented API error | publicUserProfile |
| GET | `/api/{api_version}/server/about` | Public; optional Bearer identity | Read about data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverAbout |
| POST | `/api/{api_version}/server/auth/2fa` | Pending login credential | Submit or execute 2fa | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/admin/passkey/challenge` | WebAuthn challenge credential | Start an authentication challenge | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/admin/passkey/verify` | WebAuthn challenge credential | Verify the supplied credential | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/auth/check` | Bearer token required | Check the supplied value | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/auth/invite/server/{token}` | One-time invitation token | Read server | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/auth/invite/server/{token}` | One-time invitation token | Submit or execute server | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/auth/invite/user/{token}` | One-time invitation token | Read user | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/auth/invite/user/{token}` | One-time invitation token | Submit or execute user | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/login` | Public authentication flow | Sign in | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/password/change-required` | Restricted Bearer token for a must-change account | Change the expired password | `{ "new_password": "…" }` | `200 { "changed": true }`; `422` policy/history failure; `401` missing or unrestricted token | — |
| POST | `/api/{api_version}/server/auth/logout` | Authenticated session or Bearer token | Sign out | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/auth/oidc/{provider}` | Federated identity flow state | Read oidc | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/auth/oidc/{provider}/callback` | Federated identity flow state | Complete the identity-provider callback | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/auth/ldap` | Public LDAP provider chooser | List enabled LDAP providers | No body | Provider IDs and display names only | - (Service auth) |
| POST | `/api/{api_version}/server/auth/ldap/{provider}` | Public LDAP authentication flow | Authenticate against one enabled provider | Username and password JSON body | Session token or documented MFA/username handoff | — |
| POST | `/api/{api_version}/server/auth/ldap/{provider}/exchange` | One-time LDAP onboarding request | Exchange completed browser onboarding for a session | Request ID and one-time code | Session token or documented pending status | — |
| GET | `/api/{api_version}/server/auth/saml` | Federated identity flow state | Read saml | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/auth/saml/{provider}` | Federated identity flow state | Read saml | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/auth/saml/{provider}/metadata` | Public SAML service-provider metadata | Read provider metadata XML | No body | SAML metadata XML | - (transport) |
| POST | `/api/{api_version}/server/auth/saml/{provider}/exchange` | Federated identity flow state | Exchange the identity-provider response | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/saml/{provider}/slo` | Federated identity flow state | Complete single logout | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/passkey/challenge` | WebAuthn challenge credential | Start an authentication challenge | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/passkey/verify` | WebAuthn challenge credential | Verify the supplied credential | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/password/forgot` | Public authentication flow | Submit or execute forgot | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/username/forgot` | Public authentication flow | Request a username reminder | `{ "email": "…" }` | `202` with the generic account-independent response | — |
| POST | `/api/{api_version}/server/auth/password/reset` | One-time password-reset token | Submit or execute reset | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/recovery/use` | Recovery credential | Submit or execute use | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/refresh` | Public authentication flow | Refresh the session | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/auth/register` | Public authentication flow | Submit or execute register | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/auth/activate/{token}` | Public one-time activation token | Validate pending account activation | Path token; no body | Activation readiness and expiry status, or a documented API error | - (Token-Gated) |
| POST | `/api/{api_version}/server/auth/activate/{token}` | Public one-time activation token | Atomically consume the token, set the user's own password, activate the account, and verify the delivered account email | Path token and `{ "password": "…" }` | `200` active status; invalid, expired, or replayed token is generic `404 INVALID_ACTIVATION` | — |
| POST | `/api/{api_version}/server/auth/verify` | Public authentication flow | Verify the supplied credential | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/contact` | Public; optional Bearer identity | Read contact data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverContact |
| POST | `/api/{api_version}/server/contact` | Public; optional Bearer identity | Create or submit contact data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/dpo` | Public; optional Bearer identity | Read dpo data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverDpo |
| POST | `/api/{api_version}/server/graphql` | Public; optional Bearer identity | Execute a GraphQL operation | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | - (Transport) |
| GET | `/api/{api_version}/server/graphql` | Public; optional Bearer identity | Execute a GraphQL query | Query string (`query`, optional `variables`, and optional `operationName`); query operations only | GraphQL data and errors | - (Transport) |
| POST | `/api/{api_version}/server/reports/{name}` | Public; no authentication | Accept browser reports of the documented type; report bodies are never returned | Route-specific JSON media type and body | `204 No Content` | — |
| POST | `/api/{api_version}/server/reports/csp` | Public; no authentication | Accept a browser Content Security Policy report | `application/csp-report` or `application/reports+json` body | `204 No Content` | — |
| POST | `/api/{api_version}/server/reports/nel` | Public; no authentication | Accept a Network Error Logging report | `application/reports+json` body | `204 No Content` | — |
| POST | `/api/{api_version}/server/reports/deprecation` | Public; no authentication | Accept a browser deprecation report | `application/reports+json` body | `204 No Content` | — |
| POST | `/api/{api_version}/server/reports/intervention` | Public; no authentication | Accept a browser intervention report | `application/reports+json` body | `204 No Content` | — |
| POST | `/api/{api_version}/server/reports/crash` | Public; no authentication | Accept a browser crash report | `application/reports+json` body | `204 No Content` | — |
| POST | `/api/{api_version}/server/reports/error` | Public; no authentication | Accept a frontend JavaScript error report | `application/json` body | `204 No Content` | — |
| POST | `/api/{api_version}/server/reports/default` | Public; no authentication | Accept a default-group browser report | `application/reports+json` body | `204 No Content` | — |
| GET | `/api/{api_version}/server/healthz` | Public; optional Bearer identity | Read server health, including cached public IPv4/IPv6 addresses when discovered | Arguments: `apiVersion: String!`; no body | JSON health status | health |
| GET | `/api/{api_version}/server/healthz.txt` | Public; optional Bearer identity | Read server health as flat text | Arguments: `apiVersion: String!`; no body | Flat `key: value` health status | - (Transport) |
| GET | `/api/{api_version}/server/help` | Public; optional Bearer identity | Read help data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverHelp |
| GET | `/api/{api_version}/server/help/mcp` | Public; optional Bearer identity | Handle an MCP JSON-RPC request | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverHelpMcp |
| POST | `/api/{api_version}/server/mcp` | Public; optional Bearer identity | Handle an MCP JSON-RPC request | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/metrics` | Per-service metrics Bearer token (unless unauthenticated metrics are enabled) | Read service metrics | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Internal) |
| GET | `/api/{api_version}/server/metrics/{service}` | Per-service metrics Bearer token (unless unauthenticated metrics are enabled) | Read service metrics | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Internal) |
| GET | `/api/{api_version}/server/preferences` | Guest preference context; authenticated identity is optional | Read preferences data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Personalized) |
| POST | `/api/{api_version}/server/preferences` | Guest preference context; authenticated identity is optional | Create or submit preferences data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/preferences/sync` | Guest preference context; authenticated identity is optional | Synchronize the selected data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Personalized) |
| GET | `/api/{api_version}/server/preferences/sync/import` | Guest preference context; authenticated identity is optional | Import the submitted data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Cookie write) |
| GET | `/api/{api_version}/server/privacy` | Public; optional Bearer identity | Read privacy data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverPrivacy |
| GET | `/api/{api_version}/server/security` | Public; optional Bearer identity | Read security data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverSecurity |
| GET | `/api/{api_version}/server/security/policy` | Public; optional Bearer identity | Read policy | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverSecurityPolicy |
| GET | `/api/{api_version}/server/security/thanks` | Public; optional Bearer identity | Read thanks | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverSecurityThanks |
| GET | `/api/{api_version}/server/swagger` | Public; optional Bearer identity | Read the OpenAPI document | Arguments: `apiVersion: String!`; no body | OpenAPI JSON document | serverSwagger |
| GET | `/api/{api_version}/server/terms` | Public; optional Bearer identity | Read terms data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | serverTerms |
| GET | `/api/{api_version}/server/{admin_path}/admins/count` | Administrator Bearer token required | Read the aggregate administrator count without listing accounts | Path/query parameters shown in route; no body | JSON count or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/admins/invite` | Administrator Bearer token required | Create or validate an invitation | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/admins/invites` | Administrator Bearer token required | List only the caller's own administrator invites; never expose the invite token or hash | Path/query parameters shown in route; no body | JSON invite metadata or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/admins/invites/{id}` | Administrator Bearer token required | Revoke only the caller's own administrator invite | Invite ID path parameter; no body | JSON status or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/admins/{username}` | Administrator Bearer token required | Delete the named non-primary administrator | Username path parameter; no body | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/admins/{username}/disable` | Administrator Bearer token required | Disable the named administrator | Username path parameter; no body | JSON status or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/admins/{username}/enable` | Administrator Bearer token required | Enable the named administrator | Username path parameter; no body | JSON status or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/backup` | Administrator Bearer token required | Read backup data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/backup` | Administrator Bearer token required | Create or submit backup data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/backup/schedule` | Administrator Bearer token required | Read shared daily and hourly backup scheduler settings | No body | `backup.enabled`, `backup.hourly_enabled`, and `backup.schedule` in a typed JSON object | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/backup/schedule` | Administrator Bearer token required | Partially update shared daily and hourly backup scheduler settings | Partial nested JSON `backup` object | Updated typed scheduler settings in the standard JSON envelope | — |
| GET | `/api/{api_version}/server/{admin_path}/backup/stats` | Administrator Bearer token required | Read backup archive count, size, latest archive, and next scheduled run | No body | Typed JSON archive statistics | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/backup/restore` | Administrator Bearer token required | Submit or execute restore | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/backup/{id}` | Administrator Bearer token required | Delete backup data | Backup ID path parameter; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/backup/{id}` | Administrator Bearer token required | Read backup data | Backup ID path parameter; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/backup/{id}/download` | Administrator Bearer token required | Read download | Backup ID path parameter | Binary backup data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/branding` | Administrator Bearer token required | Read branding | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/branding` | Administrator Bearer token required | Update branding | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/database/optimize` | Administrator Bearer token required | Submit or execute optimize | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/database/test` | Administrator Bearer token required | Submit or execute test | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/database/test-config` | Administrator Bearer token required | Submit or execute test config | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/database/vacuum` | Administrator Bearer token required | Queue database vacuum maintenance | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/email` | Administrator Bearer token required | Read email data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/email` | Administrator Bearer token required | Update email data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/email/smtp/autodetect` | Administrator Bearer token required | Submit or execute autodetect | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/email/smtp/providers` | Administrator Bearer token required | Read providers | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/email/templates` | Administrator Bearer token required | Read templates | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/email/templates/{name}` | Administrator Bearer token required | Read templates | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/email/templates/{name}` | Administrator Bearer token required | Replace templates | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/email/templates/{name}/preview` | Administrator Bearer token required | Submit or execute preview | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/email/templates/{name}/reset` | Administrator Bearer token required | Submit or execute reset | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/email/test` | Administrator Bearer token required | Submit or execute test | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/logs` | Administrator Bearer token required | Delete logs data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs` | Administrator Bearer token required | Read logs data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/archives` | Administrator Bearer token required | Read archives | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/audit` | Administrator Bearer token required | Read audit | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/audit-logs` | Administrator Bearer token required | Read audit logs | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/audit/download` | Administrator Bearer token required | Read download | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/logs/audit/search` | Administrator Bearer token required | Search the resource | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs/audit/stats` | Administrator Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/logging/cef/config` | Administrator Bearer token required | Read config | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/logging/export` | Administrator Bearer token required | Export the selected data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/logging/fail2ban/config` | Administrator Bearer token required | Read config | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/logs/logging/fail2ban/configure` | Administrator Bearer token required | Submit or execute configure | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs/logging/formats` | Administrator Bearer token required | Read formats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/logs/logging/formats` | Administrator Bearer token required | Replace formats | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs/logging/syslog/config` | Administrator Bearer token required | Read config | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/logs/logging/syslog/configure` | Administrator Bearer token required | Submit or execute configure | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs/logging/test` | Administrator Bearer token required | Read test | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/logs/rotate` | Administrator Bearer token required | Submit or execute rotate | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs/stats` | Administrator Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/stream` | Administrator Bearer token required | Read stream | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/{type}` | Administrator Bearer token required | Read logs data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/{type}/download` | Administrator Bearer token required | Read download | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics` | Administrator Bearer token required | Read metrics settings | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/metrics` | Administrator Bearer token required | Update metrics settings | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/metrics/export` | Administrator Bearer token required | Export registered metrics | Optional `format` (`prometheus`, `openmetrics`, or `json`); no body | Prometheus text, OpenMetrics text, or the JSON metric-name map | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/list` | Administrator Bearer token required | List registered metric families | No body | Metric families and series counts | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/notifications/channels/{type}` | Administrator Bearer token required | Read metrics for one notification channel | Channel type path parameter; no body | Channel delivery counts and rates | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/notifications/errors` | Administrator Bearer token required | Read recent notification delivery errors | Optional `limit` query parameter; no body | Recent errors and count | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/notifications/health` | Administrator Bearer token required | Read notification queue health | No body | Health state, queue depth, stuck count, and recent error rate | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/notifications/summary` | Administrator Bearer token required | Read notification delivery metrics | No body | Totals, rates, queue depth, and time-period counts | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/stats` | Administrator Bearer token required | Read registered metrics totals | No body | Family and series totals by metric type | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/compliance` | Administrator Bearer token required | Read compliance status and breach count | No body | Enabled standards, assessment, and breach count | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/compliance/standards` | Administrator Bearer token required | List compliance standards | No body | Available standards and enabled state | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/compliance/standards` | Administrator Bearer token required | Enable or disable a compliance standard | Standard identifier and enabled state | Updated standard state or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/compliance/report` | Administrator Bearer token required | Queue a compliance report | Optional enabled `standard` | `202` with report ID, queued status, and status URL | — |
| GET | `/api/{api_version}/server/{admin_path}/compliance/report/{report_id}` | Administrator Bearer token required | Read report status or download completed report | Report ID path parameter | Queued status or immutable JSON report | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/compliance/audit` | Administrator Bearer token required | Read compliance audit events | Optional filters | Audit events or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/compliance/breaches` | Administrator Bearer token required | List breach records | Path/query parameters shown in route; no body | Breach records or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/compliance/breaches` | Administrator Bearer token required | Record a breach | Breach details | Created breach or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}` | Administrator Bearer token required | Read a breach | Breach ID path parameter | Breach details or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}` | Administrator Bearer token required | Update breach status and investigation details | Editable breach fields | Updated breach or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}/affected` | Administrator Bearer token required | List affected users | Breach ID path parameter | Affected-user summary or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}/timeline` | Administrator Bearer token required | Read breach timeline | Breach ID path parameter | Timeline entries or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}/report` | Administrator Bearer token required | Generate an authority report | `authority` and `format` query parameters | JSON or Markdown report | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}/investigate` | Administrator Bearer token required | Start or update an investigation | Investigation notes | Updated breach or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}/contain` | Administrator Bearer token required | Record breach containment | Containment details | Updated breach or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}/notify` | Administrator Bearer token required | Queue affected-user notifications | No body | Notification status or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/compliance/breaches/{breach_id}/resolve` | Administrator Bearer token required | Resolve a breach | Root cause and remediation details | Updated breach or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/network/geoip` | Administrator Bearer token required | Read GeoIP settings and database status | Path/query parameters shown in route; no body | Redacted settings, database status, and update time | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/network/geoip` | Administrator Bearer token required | Update GeoIP settings | Enabled state and database update schedule | Updated settings or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/geoip/update` | Administrator Bearer token required | Trigger a GeoIP database update | No body | Update status or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/network/i2p` | Administrator Bearer token required | Read i2p | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/network/i2p` | Administrator Bearer token required | Update i2p | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/i2p/regenerate` | Administrator Bearer token required | Regenerate the selected credential | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/i2p/restart` | Administrator Bearer token required | Restart the server | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/i2p/validate` | Administrator Bearer token required | Submit or execute validate | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/network/tor` | Administrator Bearer token required | Read tor | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/network/tor` | Administrator Bearer token required | Update tor | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/tor/import` | Administrator Bearer token required | Import the submitted data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/tor/regenerate` | Administrator Bearer token required | Regenerate the selected credential | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/network/tor/vanity` | Administrator Bearer token required | Delete vanity | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/network/tor/vanity` | Administrator Bearer token required | Read vanity | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/network/tor/vanity` | Administrator Bearer token required | Submit or execute vanity | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/tor/vanity/apply` | Administrator Bearer token required | Submit or execute apply | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/notifications/channels` | Administrator Bearer token required | Read channels | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/notifications/channels/definitions` | Administrator Bearer token required | Read definitions | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/notifications/channels/history` | Administrator Bearer token required | Read history data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/notifications/channels/initialize` | Administrator Bearer token required | Submit or execute initialize | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/notifications/channels/queue/stats` | Administrator Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}` | Administrator Bearer token required | Read channels | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}` | Administrator Bearer token required | Replace channels | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}/disable` | Administrator Bearer token required | Disable the feature | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}/enable` | Administrator Bearer token required | Enable the feature | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}/stats` | Administrator Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/notifications/channels/{type}/test` | Administrator Bearer token required | Submit or execute test | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/notifications/templates` | Administrator Bearer token required | Read templates | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/notifications/templates` | Administrator Bearer token required | Submit or execute templates | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/notifications/templates/initialize` | Administrator Bearer token required | Submit or execute initialize | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/notifications/templates/preview` | Administrator Bearer token required | Submit or execute preview | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/notifications/templates/variables` | Administrator Bearer token required | Read variables | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/notifications/templates/{id}` | Administrator Bearer token required | Delete templates | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/notifications/templates/{id}` | Administrator Bearer token required | Read templates | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/notifications/templates/{id}` | Administrator Bearer token required | Replace templates | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/notifications/templates/{id}/clone` | Administrator Bearer token required | Clone the selected resource | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/pages/about` | Administrator Bearer token required | Read about page content | No body | Page content or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/pages/about` | Administrator Bearer token required | Update about page content | Page content | Updated page or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/pages/contact` | Administrator Bearer token required | Read contact page settings | No body | Contact page settings or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/pages/contact` | Administrator Bearer token required | Update contact page settings | Contact page settings | Updated page or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/pages/help` | Administrator Bearer token required | Read help page content | No body | Page content or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/pages/help` | Administrator Bearer token required | Update help page content | Page content | Updated page or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/pages/privacy` | Administrator Bearer token required | Read privacy page content | No body | Page content or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/pages/privacy` | Administrator Bearer token required | Update privacy page content | Page content | Updated page or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/pages/terms` | Administrator Bearer token required | Read terms page content | No body | Page content or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/pages/terms` | Administrator Bearer token required | Update terms page content | Page content | Updated page or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/pages/{page}` | Administrator Bearer token required | Reset page to its default content | Page name path parameter; no body | Reset status or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/pages/{page}/preview` | Administrator Bearer token required | Preview sanitized page content without saving it | Page content | Rendered preview or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/restart` | Administrator Bearer token required | Request a graceful server restart | JSON `{ "confirm": "RESTART" }` | HTTP 202 with `{ "restarting": true }`; HTTP 409 `NO_SUPERVISOR` when no service supervisor can restart the process | — |
| GET | `/api/{api_version}/server/{admin_path}/scheduler` | Administrator Bearer token required | Read scheduler data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/scheduler/{id}` | Administrator Bearer token required | Read scheduler data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/scheduler/{id}` | Administrator Bearer token required | Update scheduler data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/scheduler/{id}/disable` | Administrator Bearer token required | Disable the feature | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/scheduler/{id}/enable` | Administrator Bearer token required | Enable the feature | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/scheduler/{id}/history` | Administrator Bearer token required | Read history data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/scheduler/{id}/run` | Administrator Bearer token required | Run the selected task | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/allowlist` | Administrator Bearer token required | Read allowlist | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/security/allowlist` | Administrator Bearer token required | Add an allowlist entry | JSON body: `cidr`, optional `description` | HTTP 201; data contains `id` and `message` | — |
| GET | `/api/{api_version}/server/{admin_path}/security/allowlist/check/{ip}` | Administrator Bearer token required | Check the supplied value | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/security/allowlist/{id}` | Administrator Bearer token required | Delete an allowlist entry | Path parameter `id`; no body | HTTP 200; data contains `message` | — |
| POST | `/api/{api_version}/server/{admin_path}/security/auth` | Administrator Bearer token required | Submit or execute auth | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/auth/oidc/providers` | Administrator Bearer token required | List configured OIDC providers | No body | Provider summaries without client secrets | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/security/auth/oidc/providers` | Administrator Bearer token required | Create an OIDC provider | Provider configuration including client secret | Created provider without client secret | — |
| GET | `/api/{api_version}/server/{admin_path}/security/auth/oidc/providers/{provider}` | Administrator Bearer token required | Read an OIDC provider | Provider path; no body | Provider configuration without client secret | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/security/auth/oidc/providers/{provider}` | Administrator Bearer token required | Update an OIDC provider | Changed provider configuration | Updated provider without client secret | — |
| DELETE | `/api/{api_version}/server/{admin_path}/security/auth/oidc/providers/{provider}` | Administrator Bearer token required | Remove an OIDC provider | Provider path; no body | Empty success data | — |
| POST | `/api/{api_version}/server/{admin_path}/security/auth/oidc/providers/{provider}/test` | Administrator Bearer token required | Test OIDC discovery | Provider path; no body | Discovery test result without credentials | — |
| GET | `/api/{api_version}/server/{admin_path}/security/auth/ldap/providers` | Administrator Bearer token required | List configured LDAP providers | No body | Provider summaries without bind passwords | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/security/auth/ldap/providers` | Administrator Bearer token required | Create an LDAP provider | Provider configuration including bind password | Created provider without bind password | — |
| GET | `/api/{api_version}/server/{admin_path}/security/auth/ldap/providers/{provider}` | Administrator Bearer token required | Read an LDAP provider | Provider path; no body | Provider configuration without bind password | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/security/auth/ldap/providers/{provider}` | Administrator Bearer token required | Update an LDAP provider | Changed provider configuration | Updated provider without bind password | — |
| DELETE | `/api/{api_version}/server/{admin_path}/security/auth/ldap/providers/{provider}` | Administrator Bearer token required | Remove an LDAP provider | Provider path; no body | Empty success data | — |
| POST | `/api/{api_version}/server/{admin_path}/security/auth/ldap/providers/{provider}/test` | Administrator Bearer token required | Test LDAP bind and sample lookup | Provider path; no body | TLS mode, bind result, and sample groups | — |
| GET | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers` | Administrator Bearer token required | Read providers | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers` | Administrator Bearer token required | Submit or execute providers | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}` | Administrator Bearer token required | Read providers | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}` | Administrator Bearer token required | Update providers | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}` | Administrator Bearer token required | Delete providers | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}/test` | Administrator Bearer token required | Submit or execute test | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}/metadata` | Administrator Bearer token required | Read metadata | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/security/auth/saml/providers/{provider}/certificate` | Administrator Bearer token required | Submit or execute certificate | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/nodes/join` | Public one-time hostname-bound join token or Bearer cluster API key; HTTPS required | Join the cluster | `token`, `version`, and bound `hostname`; node identity is read locally after bootstrap | Encrypted bootstrap response or a documented API error, including `409 VERSION_MISMATCH` | — |
| GET | `/api/{api_version}/server/cluster/identity` | Global cluster API key required | Read the authenticated cluster identity and primary join URL | No body | Instance, node, cluster, role, primary URL, and join URL | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/nodes/leave` | Administrator Bearer token required | Remove this node from the cluster | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/nodes/tokens` | Administrator Bearer token required | Create a hostname-bound join token | Required RFC 1123 `hostname` and optional `label` | One-time token, hostname, label, and expiry | — |
| GET | `/api/{api_version}/server/{admin_path}/nodes` | Administrator Bearer token required | Read nodes data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/nodes/{node}` | Administrator Bearer token required | Read nodes data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/nodes/settings` | Administrator Bearer token required | Read local Node Identity settings | Path/query parameters shown in route; no body | `id`, `display_name`, and `public_url` | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/nodes/settings` | Administrator Bearer token required | Update local Node Identity settings | `display_name`, `public_url`, and pre-join `id` | Saved settings applied before the next heartbeat | — |
| PUT | `/api/{api_version}/server/{admin_path}/nodes/api-key` | Administrator Bearer token required | Replace the global cluster automation key | `key` with 64–512 printable ASCII characters | Standard success envelope with a confirmation message; key stored as a SHA-256 hash | — |
| DELETE | `/api/{api_version}/server/{admin_path}/nodes/api-key` | Administrator Bearer token required | Remove the global cluster automation key | No body | Standard success envelope with a confirmation message; existing nodes remain joined | — |
| GET | `/api/{api_version}/server/{admin_path}/security/blocked-ips` | Administrator Bearer token required | Read blocked ips | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/security/blocked-ips` | Administrator Bearer token required | Submit or execute blocked ips | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/security/blocked-ips/expired` | Administrator Bearer token required | Delete expired | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/security/blocked-ips/{ip}` | Administrator Bearer token required | Delete blocked ips | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/blocked-ips/{ip}` | Administrator Bearer token required | Read blocked ips | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/security/encryption` | Administrator Bearer token required | Read encryption | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/security/encryption` | Administrator Bearer token required | Submit or execute encryption | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/operator-token` | Administrator Bearer token required | Read operator token | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/security/operator-token` | Administrator Bearer token required | Submit or execute operator token | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/tokens` | Administrator Bearer token required | Read tokens data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/security/tokens/{id}` | Administrator Bearer token required | Delete tokens data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/settings` | Administrator Bearer token required | Read settings data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/settings` | Administrator Bearer token required | Update settings data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/settings/all` | Administrator Bearer token required | Read all | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/settings/bulk` | Administrator Bearer token required | Replace bulk | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PUT | `/api/{api_version}/server/{admin_path}/settings/cache` | Administrator Bearer token required | Replace cache | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/settings/cache/clear` | Administrator Bearer token required | Submit or execute clear | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PUT | `/api/{api_version}/server/{admin_path}/settings/database` | Administrator Bearer token required | Replace database data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/settings/export` | Administrator Bearer token required | Export the selected data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/settings/import` | Administrator Bearer token required | Import the submitted data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/ratelimit` | Administrator Bearer token required | Read ratelimit | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/security/ratelimit` | Administrator Bearer token required | Update ratelimit | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/settings/reload` | Administrator Bearer token required | Submit or execute reload | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/settings/reset` | Administrator Bearer token required | Submit or execute reset | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/settings/search` | Administrator Bearer token required | Search the resource | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/settings/security` | Administrator Bearer token required | Replace security data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/settings/weather` | Administrator Bearer token required | Create or submit weather data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PUT | `/api/{api_version}/server/{admin_path}/settings/web` | Administrator Bearer token required | Replace web data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/settings/{key}` | Administrator Bearer token required | Read settings data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/settings/{key}` | Administrator Bearer token required | Replace settings data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/setup` | Setup Bearer token required | Read durable setup progress | No request body | Per-step `done`/`pending` state or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/setup/account` | Setup Bearer token required | Create the pending primary administrator (Step 1) | `username`, `email`, `password`, `confirm_password` | Next step and username; generated password only when disclosed once | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/config` | Setup Bearer token required | Save initial server configuration (Step 3) | `app_name`, `domain`, `mode` | Next step or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/complete` | Setup Bearer token required | Activate setup after all steps and token acknowledgement | No request body | Completion state and login redirect or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/security` | Setup Bearer token required | Save backup-password and two-factor choices (Step 4) | `backup_password`, `confirm_password`, `two_factor` | Saved security status or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/totp/recovery-keys/ack` | Setup Bearer token required | Acknowledge recovery-key storage | `acknowledgement_id` | TOTP activation status or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/totp/setup` | Setup Bearer token required | Start setup-scoped TOTP enrollment | No request body | Enrollment URI and secret or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/totp/verify` | Setup Bearer token required | Verify the pending TOTP code | TOTP `code` | One-time recovery keys and acknowledgement ID | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/services` | Setup Bearer token required | Configure HTTPS and ACME services (Step 5) | `enable_ssl`, `enable_letsencrypt`, optional `ssl_domain`, `ssl_email` | Next step or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/token` | Setup Bearer token required | Generate and disclose the setup API token once (Step 2) | No request body | One-time token and acknowledgement state | — |
| POST | `/api/{api_version}/server/{admin_path}/setup/verify` | Setup Bearer token required | Verify the setup token | Bearer credential; no JSON body | Token validity or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/ssl` | Administrator Bearer token required | Read ssl data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/ssl` | Administrator Bearer token required | Update TLS and Let's Encrypt settings | Writable SSL settings; DNS credentials are a separate write-only resource | Updated redacted SSL settings and restart requirement | — |
| GET | `/api/{api_version}/server/{admin_path}/ssl/status` | Administrator Bearer token required | Read detailed active certificate status | Path/query parameters shown in route; no body | Certificate subject, issuer, expiry, and renewal status | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/ssl/auto-renew` | Administrator Bearer token required | Submit or execute auto renew | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/ssl/dns-records` | Administrator Bearer token required | Read dns records | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/ssl/dns-credentials` | Administrator Bearer token required | Read configured DNS credential names | Path/query parameters shown in route; no body | Provider, configured variable names and validation time; never values | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/ssl/dns-credentials` | Administrator Bearer token required | Update write-only DNS credentials | Credentials map, optional clear flag, current password | Saved variable names and warnings; never values | — |
| POST | `/api/{api_version}/server/{admin_path}/ssl/obtain` | Administrator Bearer token required | Submit or execute obtain | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/ssl/renew` | Administrator Bearer token required | Submit or execute renew | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/ssl/revoke` | Administrator Bearer token required | Submit or execute revoke | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/ssl/verify` | Administrator Bearer token required | Verify the supplied credential | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/stats` | Administrator Bearer token required | Read aggregate runtime statistics | No body | Interval timestamp, aggregate request/runtime/database metrics and nullable capability-gated counts; no per-user or per-token activity | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/status` | Administrator Bearer token required | Read privacy-safe detailed server status | No body | Version, start time, uptime, overall health, and checks containing only status and stable code | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/status/health` | Administrator Bearer token required | Read privacy-safe health checks | No body | Version, start time, uptime, overall health, and checks containing only status and stable code | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/users` | Administrator Bearer token required | List user accounts with privacy-safe profile metadata | No body | Bare array with ID, username, display name, masked email, account status, role, active/ban flags, 2FA status, avatar, bio, timestamps, and last-login timestamp; excludes notification email, phone, ban reason, location, website, preferences, client IP, password, and 2FA secrets | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/users` | Administrator Bearer token required | Create a passwordless pending user account and issue a one-use 24-hour activation link; send it through SMTP or return it for manual delivery | Username, email, and optional built-in role (`admin`, `moderator`, or `user`; default `user`); custom roles use role management; no password | HTTP 201 bare object: `id`, `username`, masked `email`, `status`, nullable one-time `activation_url`, and `delivery` | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/ws` | Administrator session required; same-origin WebSocket upgrade | Open an administrator notification stream | Same-origin WebSocket upgrade; no body | Live notification events | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/users/invites` | Administrator Bearer token required | List invite metadata; never expose raw invite codes or hashes | No body | Invite ID, fixed username, role, expiry, use count, and status | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/users/invites` | Administrator Bearer token required | Create a single-use invite bound to the administrator-selected username and role | `{ "username", "expires_at": "RFC3339 timestamp or null", "role": "user" }` | `201`; ID, one-time code, username, role, expiry, and `max_uses: 1` | — |
| DELETE | `/api/{api_version}/server/{admin_path}/users/invites/{id}` | Administrator Bearer token required | Delete invites | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/users/invites/{id}` | Administrator Bearer token required | Read invite metadata; never expose raw invite codes or hashes | Invite ID path parameter; no body | Invite ID, fixed username, role, expiry, use count, and status | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/users/settings` | Administrator Bearer token required | Create or submit settings data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/web` | Administrator Bearer token required | Read web data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/web` | Administrator Bearer token required | Update web data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/web/cors` | Administrator Bearer token required | Read cors | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/web/cors` | Administrator Bearer token required | Update cors | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/web/feeds` | Administrator Bearer token required | Update feeds | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/web/robots` | Administrator Bearer token required | Read robots | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/web/robots` | Administrator Bearer token required | Update robots | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/web/robots/preview` | Administrator Bearer token required | Read preview | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/web/security` | Administrator Bearer token required | Read security data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/web/security` | Administrator Bearer token required | Update security data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/web/security/preview` | Administrator Bearer token required | Read preview | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications` | Administrator Bearer token required | Read notifications data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications` | Administrator Bearer token required | Clear this administrator's notifications; audit events remain | No body | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/read-all` | Administrator Bearer token required | Mark all notifications read | No body | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{notification_id}/read` | Administrator Bearer token required | Mark one notification read | No body | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}/read` | Administrator Bearer token required | Mark one notification read | No body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/count` | Administrator Bearer token required | Return the resource count | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/preferences` | Administrator Bearer token required | Read preferences data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/preferences` | Administrator Bearer token required | Update preferences data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/read` | Administrator Bearer token required | Update read | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/send` | Administrator Bearer token required | Submit or execute send | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/stats` | Administrator Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/unread` | Administrator Bearer token required | Read unread | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}` | Administrator Bearer token required | Delete notifications data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}/dismiss` | Administrator Bearer token required | Update dismiss | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}/read` | Administrator Bearer token required | Update read | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/preferences` | Administrator Bearer token required | Read appearance preferences | Path/query parameters shown in route; no body | Exactly `theme`, `font_size`, `reduce_motion`, `date_format`, and `time_format` | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/preferences` | Administrator Bearer token required | Update appearance preferences | Partial JSON object containing only `theme`, `font_size`, `reduce_motion`, `date_format`, and `time_format` | Saved five-field preference object or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/profile` | Administrator Bearer token required | Read profile data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/profile` | Administrator Bearer token required | Update profile data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/password` | Administrator Bearer token required | Change the signed-in admin password | `current_password` and `new_password` | `204` with no response body; other sessions are revoked | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security` | Administrator Bearer token required | Read admin MFA status, passkeys, recovery-key count | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkey/setup` | Administrator Bearer token required | Start WebAuthn registration; current password required | Current password JSON body | WebAuthn options and opaque challenge ID, or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkey/register` | Administrator Bearer token required | Complete WebAuthn registration | Challenge ID, credential, and passkey name | One-time recovery keys, acknowledgement ID, and pending status | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/recovery-keys/ack` | Administrator Bearer token required | Acknowledge saved recovery keys and activate the pending credential | Acknowledgement ID and `acknowledged: true` | Active status or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkey/{id}` | Administrator Bearer token required | Rename an owned passkey | Passkey name | Updated passkey metadata or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/passkey/{id}` | Administrator Bearer token required | Revoke an owned passkey | Current password | Success status or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp` | Administrator Bearer token required | Read totp | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp/disable` | Administrator Bearer token required | Disable TOTP | `current_password` and exactly one of `totp_code` or `recovery_key` | Success confirmation or a documented API error; both or neither proof is `422` | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/reauthenticate/passkey/challenge` | Administrator Bearer token required | Start passkey reauthentication for this admin token | No body | Five-minute challenge ID and WebAuthn request options, or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp/recovery-keys` | Administrator Bearer token required | Replace the recovery-key set; old keys stop working | Current password plus TOTP code or a passkey assertion | New recovery keys returned once, or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/recovery-keys/ack` | Administrator Bearer token required | Acknowledge saving the one-time recovery keys and activate the pending credential | Acknowledgement ID and `acknowledged: true` JSON body | Activation status or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp/setup` | Administrator Bearer token required | Start credential enrollment | `current_password` | Secret and QR payload or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp/verify` | Administrator Bearer token required | Verify the TOTP code and return recovery keys once while leaving TOTP pending acknowledgement | Six-digit TOTP code | Recovery keys and acknowledgement ID, or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/sessions` | Administrator Bearer token required | Read sessions data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/sessions/logout-all` | Administrator Bearer token required | Submit or execute logout all | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/token` | Administrator Bearer token required | Read the named profile token metadata | Path/query parameters shown in route; no body | Masked metadata or `404` when no profile token exists | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/token` | Administrator Bearer token required | Create or rotate the named profile token | `current_password`, and `totp_code` when TOTP is enabled | One-time token value with `Cache-Control: no-store` | — |
| GET | `/api/{api_version}/severe-weather` | Public; optional Bearer identity | Read severe weather | Arguments: `apiVersion: String!`, `location: String`; no body | JSON success data or a documented API error | severeWeather |
| GET | `/api/{api_version}/severe-weather/{id}` | Public; optional Bearer identity | Read severe weather | Arguments: `apiVersion: String!`, `id: String!`; no body | JSON success data or a documented API error | severeWeatherId |
| GET | `/api/{api_version}/sun` | Public; optional Bearer identity | Read sun | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `date: String`; no body | JSON success data or a documented API error | sun |
| GET | `/api/{api_version}/users` | User Bearer token or session required | Read the current user profile | Path/query parameters shown in route; no body | Current user profile or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/users` | Public; optional Bearer identity | Update users data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/users/avatar` | User session or user Bearer token required | Delete avatar | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/avatar` | User session or user Bearer token required | Read avatar | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/users/avatar` | User session or user Bearer token required | Update avatar | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/users/avatar` | User session or user Bearer token required | Submit or execute avatar | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/consents` | User session or user Bearer token required | Read consent history and current choices | Path/query parameters shown in route; no body | Consent history and current policy choices | - (Authenticated) |
| PATCH | `/api/{api_version}/users/consents` | User session or user Bearer token required | Update consent choices | Consent category choices and policy version | Updated consent history or a documented API error | — |
| POST | `/api/{api_version}/users/consents/import` | User session or user Bearer token required | Import the visitor's current cookie consent | Consent category choices and policy version | Imported consent history or a documented API error | — |
| POST | `/api/{api_version}/users/reauthenticate` | User session or user Bearer token required | Confirm the user's current password for a sensitive privacy action | Current password | `data.verified` and `data.expires_at` for the short-lived proof | — |
| POST | `/api/{api_version}/users/reauthenticate/passkey/challenge` | User session or user Bearer token required | Start passkey reauthentication | No body | `data.challenge_id` and `data.public_key` WebAuthn options | — |
| POST | `/api/{api_version}/users/data/delete` | User session or user Bearer token required | Request account deletion | Reauthentication proof and request confirmation | Deletion request status and one-time status capability | — |
| POST | `/api/{api_version}/users/data/delete/{request_id}/cancel` | User session or user Bearer token required | Cancel a pending deletion request | Request identifier | Cancellation status or a documented API error | — |
| POST | `/api/{api_version}/users/data/export` | User session or user Bearer token required | Request a personal data export | Reauthentication proof | Export request status and one-time status capability | — |
| GET | `/api/{api_version}/users/data/export/{export_id}` | User session or user Bearer token required | Download an owned export | Export identifier; no body | Private archive download or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/users/data/requests/{request_id}` | User session or user Bearer token required | Read an owned data request status | Request identifier; no body | Request status or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/users/locations` | User session or user Bearer token required | Read locations data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/users/locations` | User session or user Bearer token required | Create or submit locations data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/users/locations/{id}` | User session or user Bearer token required | Delete locations data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/locations/{id}` | User session or user Bearer token required | Read locations data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/users/locations/{id}` | User session or user Bearer token required | Replace locations data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PUT | `/api/{api_version}/users/locations/{id}/alerts` | User session or user Bearer token required | Replace alerts | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/notifications` | User session or user Bearer token required | Read notifications data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/users/notifications/ws` | User session required; same-origin WebSocket upgrade | Open the user's notification stream | Same-origin WebSocket upgrade; no body | Live notification events | - (Authenticated) |
| DELETE | `/api/{api_version}/users/notifications` | User session or user Bearer token required | Clear the current user's notifications | No body | Number of cleared notifications | — |
| POST | `/api/{api_version}/users/notifications/read-all` | User session or user Bearer token required | Mark all current-user notifications as read | No body | Updated notification count | — |
| POST | `/api/{api_version}/users/notifications/{notification_id}/read` | User session or user Bearer token required | Mark one owned notification as read | Notification identifier | Updated notification state or a documented API error | — |
| GET | `/api/{api_version}/users/notifications/count` | User session or user Bearer token required | Return the resource count | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/users/notifications/preferences` | User session or user Bearer token required | Read preferences data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/users/notifications/preferences` | User session or user Bearer token required | Update preferences data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/users/notifications/read` | User session or user Bearer token required | Update read | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/notifications/stats` | User session or user Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/users/notifications/unread` | User session or user Bearer token required | Read unread | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/users/notifications/{id}` | User session or user Bearer token required | Delete notifications data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/users/notifications/{id}/dismiss` | User session or user Bearer token required | Update dismiss | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/users/notifications/{id}/read` | User session or user Bearer token required | Update read | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/security` | User session or user Bearer token required | Read the current account security status | No body | `data.enabled` and `data.recovery_keys_count` | - (Authenticated) |
| GET | `/api/{api_version}/users/security/2fa` | User session or user Bearer token required | Read 2fa | No body | `data.enabled` and `data.recovery_keys_count` | - (Authenticated) |
| GET | `/api/{api_version}/users/security/recovery` | User session or user Bearer token required | Read recovery-key status | No body | `data.enabled` and `data.recovery_keys_count` | - (Authenticated) |
| POST | `/api/{api_version}/users/security/2fa/disable` | User session or user Bearer token required | Disable TOTP after fresh password confirmation | `current_password` and exactly one of `totp_code` or `recovery_key` | Empty `data` object; a recovery key proof is consumed once | — |
| POST | `/api/{api_version}/users/security/2fa/start` | User session or user Bearer token required | Start TOTP enrollment after password confirmation; pending setup expires after 15 minutes | `current_password` JSON body | `data.status`, `data.secret`, and `data.qr_code` | — |
| POST | `/api/{api_version}/users/security/2fa/verify` | User session or user Bearer token required | Verify pending TOTP code and prepare recovery keys | Six-digit `code` JSON body | `data.status`, one-time recovery keys, and `data.acknowledgement_id`; TOTP stays pending until acknowledged | — |
| POST | `/api/{api_version}/users/security/email` | User session or user Bearer token required | Create or submit email data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/security/passkeys` | User session or user Bearer token required | List passkeys | Path/query parameters shown in route; no body | Passkey metadata with opaque IDs or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/users/security/passkeys/registration/start` | User session or user Bearer token required | Start WebAuthn registration; current password required | Current password JSON body | WebAuthn options and opaque challenge ID, or a documented API error | — |
| POST | `/api/{api_version}/users/security/passkeys/registration/complete` | User session or user Bearer token required | Complete WebAuthn registration | Challenge ID, credential, and passkey name | One-time recovery keys, acknowledgement ID, and pending status | — |
| POST | `/api/{api_version}/users/security/recovery-keys/ack` | User session or user Bearer token required | Acknowledge saved recovery keys and activate the pending credential | Acknowledgement ID and `acknowledged: true` | Active status or a documented API error | — |
| DELETE | `/api/{api_version}/users/security/passkeys/{passkey_id}` | User session or user Bearer token required | Revoke an owned passkey | Current password | `204` with no response body, or a documented API error | — |
| POST | `/api/{api_version}/users/security/password` | User session or user Bearer token required | Submit or execute password | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/users/security/recovery/regenerate` | User session or user Bearer token required | Replace recovery keys after fresh password confirmation | `current_password`; TOTP accounts also send `totp_code`, passkey-only accounts send `challenge_id` and `credential`, and accounts without a second factor send neither | New recovery keys shown once; previous keys stop working | — |
| GET | `/api/{api_version}/users/security/sessions` | User session or user Bearer token required | List the caller’s active sessions only | No body | Active session metadata; never expose stored token hashes | - (Authenticated) |
| DELETE | `/api/{api_version}/users/security/sessions/{session_id}` | User session or user Bearer token required | Revoke one active session owned by the caller | No body | Revoked status or a documented API error | — |
| GET | `/api/{api_version}/users/settings` | User session or user Bearer token required | Read settings data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/users/settings` | User session or user Bearer token required | Update settings data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/settings/appearance` | User session or user Bearer token required | Read appearance settings | Path/query parameters shown in route; no body | Flat appearance settings or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/users/settings/appearance` | User session or user Bearer token required | Partially update appearance settings | Partial appearance settings object; unknown fields return `400`, invalid values `422` | Updated flat appearance settings or a documented API error | — |
| GET | `/api/{api_version}/users/settings/privacy` | User session or user Bearer token required | Read privacy settings | Path/query parameters shown in route; no body | Flat privacy settings or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/users/settings/privacy` | User session or user Bearer token required | Partially update privacy settings | Partial `visibility`, `show_email`, and nullable `use_tor_network`; unknown fields return `400`, invalid values `422` | Updated flat privacy settings or a documented API error | — |
| GET | `/api/{api_version}/users/tokens` | User session or user Bearer token required | Read tokens data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/users/tokens` | User session or user Bearer token required | Create or submit tokens data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/tokens/{token_id}` | User session or user Bearer token required | Read owned token metadata | Path/query parameters shown in route; no body | Metadata only; never the token value | - (Authenticated) |
| DELETE | `/api/{api_version}/users/tokens/{token_id}` | User session or user Bearer token required | Revoke an owned token | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/users/tokens/{token_id}/rotate` | User session or user Bearer token required | Rotate an owned token in place | No request body | The same token row and metadata with its new value returned once | — |
| GET | `/api/{api_version}/weather` | Public; optional Bearer identity | Read current weather, today's hourly forecast and air quality when available | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `cityId: Int`, `nearest: Boolean`, `units: String`; no body | JSON success data or a documented API error | weather |
| GET | `/api/{api_version}/weather/alerts` | Public; optional Bearer identity | Read alerts | Arguments: `apiVersion: String!`, `location: String`; no body | JSON success data or a documented API error | weatherAlerts |
| GET | `/api/{api_version}/weather/forecast` | Public; optional Bearer identity | Read daily and hourly forecasts with air quality when available | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `days: Int`, `units: String`; no body | JSON success data or a documented API error | weatherForecast |
| GET | `/api/{api_version}/weather/history` | Public; optional Bearer identity | Read history data | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `date: String`, `years: Int`; no body | JSON success data or a documented API error | weatherHistory |
| GET | `/api/{api_version}/weather/locations` | Public; optional Bearer identity | Read locations data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | weatherLocations |
| GET | `/api/{api_version}/weather/moon` | Public; optional Bearer identity | Read moon data | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`; no body | JSON success data or a documented API error | weatherMoon |
| GET | `/api/{api_version}/weather/{location}` | Public; optional Bearer identity | Read current weather, today's hourly forecast and air quality when available | Arguments: `apiVersion: String!`, `location: String!`, `units: String`; no body | JSON success data or a documented API error | weatherLocation |
| POST | `/mcp` | Bearer token required | Handle an MCP JSON-RPC request | JSON-RPC request and MCP protocol headers | JSON-RPC result or protocol error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/logs/{type}` | Administrator Bearer token required | Delete type data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/moderation/users/{id}` | Administrator Bearer token required | Soft-delete a user after typed confirmation | JSON body: `confirm`, exact `username`, and a 10–500 character `reason` | HTTP 202; data contains string `id`, `status: deleted`, and `purge_after` | — |
| POST | `/api/{api_version}/server/{admin_path}/moderation/users/{id}/2fa/disable` | Administrator Bearer token required | Disable TOTP and recovery keys while retaining passkeys | `confirm: true`, exact username, and a 10–500 character reason | `totp_enabled: false`, active passkey count, and whether MFA remains enabled | — |
| POST | `/api/{api_version}/server/{admin_path}/moderation/users/{id}/disable` | Administrator Bearer token required | Disable the identified user and revoke active sessions | No body | User ID and `status: disabled` | — |
| POST | `/api/{api_version}/server/{admin_path}/moderation/users/{id}/enable` | Administrator Bearer token required | Enable the identified user unless email verification is pending | No body | User ID and `status: active` or `pending_verification` | — |
| POST | `/api/{api_version}/server/{admin_path}/moderation/users/{id}/password-reset` | Administrator Bearer token required | Send the user a password reset link and audit the reason | `reason` of 10–500 characters | HTTP 202 with `sent: true`; link and password are never returned | — |
| POST | `/api/{api_version}/server/{admin_path}/moderation/users/{id}/sessions/revoke` | Administrator Bearer token required | End every active session of the identified user | No body | Number of sessions revoked | — |
| PUT | `/api/{api_version}/server/{admin_path}/moderation/users/{id}/role` | Administrator Bearer token required | Assign an existing regular-user role | JSON `{ "role": "name" }` | Updated role status and user ID | — |
| GET | `/api/{api_version}/server/{admin_path}/moderation/users` | Administrator Bearer token required | List users for moderation using safe profile fields | No body | User IDs, usernames, display names, masked email, derived status (`active`, `disabled`, `pending_verification`, `deleted`), role, active/ban state, and account timestamps; no email-verification field | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/network/blocklists/sources/{id}` | Administrator Bearer token required | Delete id data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/roles/{id}` | Administrator Bearer token required | Delete id data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/security/locked-accounts/{kind}/{id}` | Administrator Bearer token required | Delete id data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/security/policy` | Administrator Bearer token required | Reset the disclosure policy to its built-in default | No body | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/sessions/{id}` | Administrator Bearer token required | Delete id data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/announcements` | Administrator Bearer token required | Read announcements data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/backup/settings` | Administrator Bearer token required | Read settings data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/footer` | Administrator Bearer token required | Read footer data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/moderation/users/{id}` | Administrator Bearer token required | Read the safe user profile and recent activity | Path parameter `id`; no body | Data contains `user`, `recent_login_events`, and 30-day `daily_api_requests` | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/network` | Administrator Bearer token required | Read network data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/network/blocklists` | Administrator Bearer token required | Read blocklists data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/network/blocklists/check/{ip}` | Administrator Bearer token required | Read ip data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/network/blocklists/stats` | Administrator Bearer token required | Read stats data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/notifications` | Administrator Bearer token required | Read notifications data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/pages` | Administrator Bearer token required | Read pages data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/privacy` | Administrator Bearer token required | Read privacy settings | No body | Current `privacy.*` settings object | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/roles` | Administrator Bearer token required | Read roles data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/roles/{id}` | Administrator Bearer token required | Read id data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/security/auth` | Administrator Bearer token required | Read auth data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/security/blocked-ips/export` | Administrator Bearer token required | Read export data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/security/locked-accounts` | Administrator Bearer token required | Read locked-accounts data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/security/policy` | Administrator Bearer token required | Read the effective disclosure policy and whether it uses the built-in default | No body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/security/reports` | Administrator Bearer token required | Read reports data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/security/reports/{tracking_id}` | Administrator Bearer token required | Read tracking id data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/security/settings` | Administrator Bearer token required | Read settings data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/url/settings` | Administrator Bearer token required | Read URL detection settings | Path/query parameters shown in route; no body | Detection policy, learned domains, inferred wildcard, and public origin | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/url/settings` | Administrator Bearer token required | Update URL detection settings | Partial URL detection settings and public origin | Updated settings; unknown keys return `400`, invalid values return `422` | — |
| GET | `/api/{api_version}/server/{admin_path}/updates` | Administrator Bearer token required | Read update policy and staged state | No body | Current version, channel, staged version or `null`, pending flag, and update settings | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/web/well-known` | Administrator Bearer token required | Read well-known data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/web/well-known/preview/{name}` | Administrator Bearer token required | Read name data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/sessions` | Administrator Bearer token required | Read sessions data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/announcements` | Administrator Bearer token required | Update announcements data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/backup/settings` | Administrator Bearer token required | Update settings data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/footer` | Administrator Bearer token required | Update footer data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/network` | Administrator Bearer token required | Update network data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/network/blocklists` | Administrator Bearer token required | Update blocklists data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/network/blocklists/sources/{id}` | Administrator Bearer token required | Update id data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/notifications` | Administrator Bearer token required | Update notifications data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/privacy` | Administrator Bearer token required | Partially update privacy settings | Allowlisted nested `privacy.*` fields only | Updated `privacy.*` settings object | — |
| PATCH | `/api/{api_version}/server/{admin_path}/roles/{id}` | Administrator Bearer token required | Update id data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/security/auth` | Administrator Bearer token required | Update auth data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/security/blocked-ips/{ip}` | Administrator Bearer token required | Update ip data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/security/reports/{tracking_id}` | Administrator Bearer token required | Update tracking id data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/security/settings` | Administrator Bearer token required | Update settings data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PUT | `/api/{api_version}/server/{admin_path}/security/policy` | Administrator Bearer token required | Replace the disclosure policy (at most 65,536 bytes) | JSON body with `policy` | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/updates` | Administrator Bearer token required | Partially update the update policy | Nested `update` object with supported fields only; unknown keys return `400`, invalid values `422` | Updated `settings` subtree | — |
| PATCH | `/api/{api_version}/server/{admin_path}/web/well-known` | Administrator Bearer token required | Update well-known data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/backup/test` | Administrator Bearer token required | Submit or execute test action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/email/templates/{name}/test` | Administrator Bearer token required | Submit or execute test action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/blocklists/sources` | Administrator Bearer token required | Submit or execute sources action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/blocklists/update` | Administrator Bearer token required | Submit or execute update action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/blocklists/update/{id}` | Administrator Bearer token required | Submit or execute id action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/tor/restart` | Administrator Bearer token required | Submit or execute restart action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/network/tor/validate` | Administrator Bearer token required | Submit or execute validate action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/roles` | Administrator Bearer token required | Submit or execute roles action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/security/blocked-ips/bulk` | Administrator Bearer token required | Submit or execute bulk action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/security/tokens/{id}/rotate` | Administrator Bearer token required | Submit or execute rotate action | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/updates/apply` | Administrator Bearer token required | Stage and apply the eligible release | No body | Confirmation message and applied version, or documented update error | — |
| POST | `/api/{api_version}/server/{admin_path}/updates/check` | Administrator Bearer token required | Check the selected release channel | No body | `{current, latest, channel, update_available}` or documented update error | — |
| POST | `/api/{api_version}/server/{admin_path}/updates/dismiss` | Administrator Bearer token required | Hide the update banner for this admin and version | `{ "version": "x.y.z" }` | Confirmation message and dismissed version | — |
### Page routes

| Path | Method | Description |
|------|--------|-------------|
| `/` | GET | Current weather landing page with visitor location detection |
| `/server/ccpa` | POST | Public privacy request form action; not a page; accepts the project's CCPA request payload |
| `/healthz` | GET | Optional root alias for the server health endpoint when `healthz.root.enabled` is true |
| `/debug/routes` | GET | Internal operator-token-protected debug endpoint; not a page; available only when debug mode is enabled |
| `/debug/components` | GET | Internal operator-token-protected component gallery endpoint; not a page; available only when debug mode is enabled |
| `/debug/error500` | GET | Internal operator-token-protected error-rendering endpoint; not a page; available only when debug mode is enabled |
| `/debug/config` | GET | Internal operator-token-protected sanitized configuration endpoint; not a page; available only when debug mode is enabled |
| `/debug/memory` | GET | Internal operator-token-protected runtime memory endpoint; not a page; available only when debug mode is enabled |
| `/debug/db` | GET | Internal operator-token-protected database statistics endpoint; not a page; available only when debug mode is enabled |
| `/debug/cache` | GET | Internal operator-token-protected cache statistics endpoint; not a page; available only when debug mode is enabled |
| `/debug/scheduler` | GET | Internal operator-token-protected scheduler status endpoint; not a page; available only when debug mode is enabled |
| `/debug/goroutines` | GET | Internal operator-token-protected goroutine count and stack summary endpoint; not a page; available only when debug mode is enabled |
| `/debug/pprof` | GET | Internal operator-token-protected runtime profile index; not a page; available only when debug mode is enabled |
| `/debug/pprof/cmdline` | GET | Internal operator-token-protected sanitized process arguments; not a page; available only when debug mode is enabled |
| `/debug/pprof/profile` | GET | Internal operator-token-protected CPU profile; not a page; available only when debug mode is enabled |
| `/debug/pprof/symbol` | GET, POST | Internal operator-token-protected symbol lookup; not a page; available only when debug mode is enabled |
| `/debug/pprof/trace` | GET | Internal operator-token-protected execution trace; not a page; available only when debug mode is enabled |
| `/debug/pprof/allocs` | GET | Internal operator-token-protected allocation profile; not a page; available only when debug mode is enabled |
| `/debug/pprof/block` | GET | Internal operator-token-protected blocking profile; not a page; available only when debug mode is enabled |
| `/debug/pprof/goroutine` | GET | Internal operator-token-protected goroutine profile; not a page; available only when debug mode is enabled |
| `/debug/pprof/heap` | GET | Internal operator-token-protected heap profile; not a page; available only when debug mode is enabled |
| `/debug/pprof/mutex` | GET | Internal operator-token-protected mutex profile; not a page; available only when debug mode is enabled |
| `/debug/pprof/threadcreate` | GET | Internal operator-token-protected thread creation profile; not a page; available only when debug mode is enabled |
| `/debug/vars` | GET | Internal operator-token-protected runtime variables; not a page; available only when debug mode is enabled |
| `/examples` | GET | Interactive API examples page |
| `/web` | GET | Weather interface using visitor location detection |
| `/web/{location}` | GET | Weather interface for the selected location |
| `/moon` | GET | Lunar and solar information for visitor location |
| `/moon/{location}` | GET | Lunar and solar information for the selected location |
| `/history` | GET | Recent weather history page |
| `/earthquakes` | GET | Recent earthquake list and map |
| `/earthquakes/detail/{id}` | GET | Earthquake detail page; unavailable upstream feeds show a localized `503` error page |
| `/earthquakes/{location}` | GET | Earthquake list scoped to a location |
| `/hurricanes` | GET | Active hurricane tracking page |
| `/severe-weather` | GET | Severe weather alerts for visitor location |
| `/severe-weather/{location}` | GET | Severe weather alerts for the selected location |
| `/severe/{type}` | GET | Severe weather alerts filtered by event type |
| `/severe/{type}/{location}` | GET | Severe weather alerts filtered by event type and location |
| `/weather/{location}` | GET | Current weather page for the selected location |
| `/{location}` | GET | Location-based weather compatibility page |
| `/server/{admin_path}/compliance` | GET | Compliance controls and current standard assessments |
| `/server/{admin_path}/info/export` | GET | Download an explicit allowlist of non-sensitive server runtime information as JSON; administrator session required |
| `/server/{admin_path}/info/routes` | GET | Read the registered admin route patterns as plain text; administrator session required |
| `/server/{admin_path}/info/gc` | POST | CSRF-protected request for runtime garbage collection |
| `/server/{admin_path}/info/reload` | POST | CSRF-protected live configuration reload action |
| `/server/{admin_path}/database` | GET | Database and cache status and connection settings page |
| `/server/{admin_path}/database` | POST | CSRF-protected database settings form; password is stored in the secrets file |
| `/server/{admin_path}/database/action` | POST | CSRF-protected bounded maintenance action for database or cache |
| `/server/{admin_path}/database/test-config` | POST | CSRF-protected database connection test using submitted connection settings |
| `/server/{admin_path}/nodes` | GET | Cluster node management page with node list and add, remove, and settings navigation |
| `/server/{admin_path}/nodes/add` | GET | Cluster node enrollment page and one-time join-token form |
| `/server/{admin_path}/nodes/add` | POST | CSRF-protected join-token form with `hostname` and optional `label`; displays the token once |
| `/server/{admin_path}/nodes/add/enable` | POST | CSRF-protected cluster activation form with shared database/cache URLs, the joining node hostname, and optional label |
| `/server/{admin_path}/nodes/add/join` | GET | Join an existing cluster from this node using its primary URL and join token |
| `/server/{admin_path}/nodes/add/join` | POST | CSRF-protected cluster join form with `primary_url`, optional `primary_admin_path`, and `join_token` |
| `/server/{admin_path}/nodes/settings` | GET | Node identity settings page |
| `/server/{admin_path}/nodes/settings` | POST | CSRF-protected identity form with `display_name`, `public_url`, and pre-join `node_id` |
| `/server/{admin_path}/nodes/settings/api-key` | POST | Sensitive-operation form with administrator password and replacement cluster API key |
| `/server/{admin_path}/nodes/settings/api-key/remove` | POST | Sensitive-operation form with administrator password; removes the cluster API key |
| `/server/{admin_path}/nodes/remove` | GET | Confirmation page to remove this node from its cluster |
| `/server/{admin_path}/nodes/remove` | POST | CSRF-protected leave-cluster form requiring the typed word `LEAVE` |
| `/server/{admin_path}/nodes/{node}` | GET | Cluster node detail and latest heartbeat status |
| `/server/{admin_path}/network` | GET | Network settings and listener status |
| `/server/{admin_path}/network` | POST | CSRF-protected network settings form using address, port, trusted proxy addresses and client IP header |
| `/server/{admin_path}/network/tor/restart` | POST | CSRF-protected form that restarts the managed Tor process and redirects back to its status page |
| `/server/{admin_path}/privacy` | GET | Privacy consent, data-request and policy controls |
| `/server/{admin_path}/privacy` | POST | CSRF-protected privacy settings form using the documented `privacy.*` keys |
| `/server/{admin_path}/backup` | GET | Backup management page with archive list and settings |
| `/server/{admin_path}/backup` | POST | CSRF-protected backup creation form; optional encryption password |
| `/server/{admin_path}/backup/settings` | POST | CSRF-protected backup settings form |
| `/server/{admin_path}/backup/password` | POST | CSRF-protected backup encryption password form |
| `/server/{admin_path}/backup/password/remove` | POST | CSRF-protected backup encryption password removal form |
| `/server/{admin_path}/backup/test` | POST | CSRF-protected backup verification form |
| `/server/{admin_path}/backup/restore` | POST | CSRF-protected backup restore form |
| `/server/{admin_path}/backup/{id}/delete` | POST | CSRF-protected backup deletion form |
| `/server/{admin_path}/compliance/standards` | POST | CSRF-protected form action to enable or disable a compliance standard |
| `/server/{admin_path}/compliance/report` | POST | CSRF-protected form action to queue a report for enabled standards |
| `/server/{admin_path}/compliance/report/{report_id}` | GET | Report status or completed JSON snapshot |
| `/server/{admin_path}/compliance/breaches` | GET | Breach history and incident creation form |
| `/server/{admin_path}/compliance/breaches` | POST | CSRF-protected form action to record a breach |
| `/server/{admin_path}/compliance/breaches/{breach_id}` | GET | Breach details, timeline, and lifecycle actions |
| `/server/{admin_path}/compliance/breaches/{breach_id}` | POST | CSRF-protected form action to update investigation details |
| `/server/{admin_path}/compliance/breaches/{breach_id}/investigate` | GET | Investigation notes page |
| `/server/{admin_path}/compliance/breaches/{breach_id}/investigate` | POST | CSRF-protected investigation action |
| `/server/{admin_path}/compliance/breaches/{breach_id}/contain` | POST | CSRF-protected containment action |
| `/server/{admin_path}/compliance/breaches/{breach_id}/notify` | POST | CSRF-protected affected-user notification action |
| `/server/{admin_path}/compliance/breaches/{breach_id}/resolve` | POST | CSRF-protected breach resolution action |
| `/uploads/avatars/{filename}` | GET | Privacy-aware serving of one generated avatar variant |
| `/server/{admin_path}/compliance/breaches/{breach_id}/report` | GET | JSON or Markdown authority report |
| `/server/{admin_path}/settings/weather` | GET | Weather provider and refresh settings form |
| `/server/{admin_path}/settings/weather` | POST | URL-encoded, CSRF-protected form with `csrf_token`, `openmeteo_enabled`, `openmeteo_base_url`, `openmeteo_timeout`, `openmeteo_retry_attempts`, `usgs_earthquake_enabled`, `nhc_hurricane_enabled`, `cache_enabled`, `cache_ttl`, `cache_max_size`, `forecast_enabled`, `current_weather_enabled`, `historical_data_enabled`, `alerts_enabled`, `alerts_check_interval`, `alerts_severity_threshold`, `api_rate_limit`, `api_max_forecast_days`, and `api_max_historical_days`; pairs with `POST /api/{api_version}/server/{admin_path}/settings/weather` |
| `/server/{admin_path}/settings/search` | GET | Search administrator pages, settings, tasks, audit entries, and users using the `q` query parameter |
| `/server/{admin_path}/settings/cache` | POST | CSRF-protected cache backend settings form; validates backend settings and persists the configuration |
| `/server/{admin_path}/settings/nav-state` | POST | Save the signed-in administrator's collapsed navigation sections |
| `/server/{admin_path}/setup/services` | GET | First-run service configuration step, available only to the active setup session |
| `/server/{admin_path}/setup/services` | POST | CSRF-protected first-run HTTPS and ACME configuration form |
| `/server/{admin_path}/setup/config` | GET | First-run server configuration step, available only to the active setup session |
| `/server/{admin_path}/setup` | GET | First-run wizard and setup-token entry page |
| `/server/{admin_path}/setup` | POST | Verify the setup token and continue the active first-run wizard |
| `/server/{admin_path}/setup/config` | POST | CSRF-protected first-run application name, domain, and mode form |
| `/server/{admin_path}/setup/security` | GET | First-run backup and two-factor security choices, available only to the active setup session |
| `/server/{admin_path}/setup/security` | POST | CSRF-protected first-run backup password and two-factor choices form |
| `/server/{admin_path}/users/settings` | GET | User registration and account feature settings for administrators |
| `/server/{admin_path}/users/settings` | POST | URL-encoded, CSRF-protected form using `enabled`, `registration_mode` (`open` or `private`), and `registration_require_email_verification`; pairs with `POST /api/{api_version}/server/{admin_path}/users/settings` |
| `/server/{admin_path}/notifications/channels/{type}/test` | POST | URL-encoded, CSRF-protected channel test form with required `recipient`; pairs with `POST /api/{api_version}/server/{admin_path}/notifications/channels/{type}/test` |
| `/server/{admin_path}/security/auth/oidc` | GET | OIDC provider list with add, edit, enable, test and remove actions |
| `/server/{admin_path}/security/auth/oidc/new` | GET | OIDC provider creation form |
| `/server/{admin_path}/security/auth/oidc/new` | POST | URL-encoded, CSRF-protected OIDC provider creation form; pairs with the OIDC provider create API |
| `/server/{admin_path}/security/auth/oidc/{provider}` | GET | OIDC provider edit form |
| `/server/{admin_path}/security/auth/oidc/{provider}` | POST | URL-encoded, CSRF-protected OIDC provider update form; pairs with the OIDC provider update API |
| `/server/{admin_path}/security/auth/oidc/{provider}/enabled` | POST | URL-encoded, CSRF-protected enabled toggle; pairs with the OIDC provider update API |
| `/server/{admin_path}/security/auth/oidc/{provider}/test` | POST | URL-encoded, CSRF-protected live provider test; pairs with the OIDC provider test API |
| `/server/{admin_path}/security/auth/oidc/{provider}/remove` | POST | URL-encoded, CSRF-protected removal with typed provider name; pairs with the OIDC provider delete API |
| `/server/{admin_path}/security/auth/ldap` | GET | LDAP provider list with add, edit, enable, test and remove actions |
| `/server/{admin_path}/security/auth/ldap/new` | GET | LDAP provider creation form |
| `/server/{admin_path}/security/auth/ldap/new` | POST | URL-encoded, CSRF-protected LDAP provider creation form; pairs with the LDAP provider create API |
| `/server/{admin_path}/security/auth/ldap/{provider}` | GET | LDAP provider edit form |
| `/server/{admin_path}/security/auth/ldap/{provider}` | POST | URL-encoded, CSRF-protected LDAP provider update form; pairs with the LDAP provider update API |
| `/server/{admin_path}/security/auth/ldap/{provider}/enabled` | POST | URL-encoded, CSRF-protected enabled toggle; pairs with the LDAP provider update API |
| `/server/{admin_path}/security/auth/ldap/{provider}/test` | POST | URL-encoded, CSRF-protected live bind and sample lookup; pairs with the LDAP provider test API |
| `/server/{admin_path}/security/auth/ldap/{provider}/remove` | POST | URL-encoded, CSRF-protected removal with typed provider name; pairs with the LDAP provider delete API |
| `/server/{admin_path}/security/tokens` | GET | List user API tokens with masked values and a token creation form; administrator session required |
| `/server/{admin_path}/security/tokens` | POST | CSRF-protected form with `user_id` and `name`; creates one token and shows its plaintext once |
| `/server/{admin_path}/security/tokens/{id}/revoke` | POST | CSRF-protected form with no fields; revokes the selected user API token |
| `/server/{admin_path}/security/encryption` | GET | Security-report encryption settings and key status page |
| `/server/{admin_path}/security/encryption` | POST | CSRF-protected encryption settings form for security-report encryption configuration |
| `/server/{admin_path}/security/keypair` | GET | Manage the security-report PGP keypair and protected key operations |
| `/server/{admin_path}/security/keypair/public` | GET | Download the public security-report PGP key as `pgp.pub.asc` |
| `/server/{admin_path}/security/keypair/generate` | POST | Generate the first security-report keypair; unavailable once a keypair exists |
| `/server/{admin_path}/security/keypair/publish` | POST | Publish the active public key to configured keyservers |
| `/server/{admin_path}/security/keypair/rotate` | POST | Sensitive operation requiring administrator password, `ROTATE PGP KEY`, and a reason |
| `/server/{admin_path}/security/keypair/export` | POST | Sensitive private-key download requiring password, `EXPORT PGP KEY`, and a reason |
| `/server/{admin_path}/security/keypair/import` | POST | Sensitive multipart private-key import requiring password, `IMPORT PGP KEY`, and a reason |
| `/server/{admin_path}/security/keypair/delete` | POST | Sensitive deletion requiring password, `DELETE PGP KEY`, and a reason |
| `/server/{admin_path}/security/keypair/installation-secret/rotate` | POST | Rotate the installation secret with password, typed confirmation and reason |
| `/server/{admin_path}/email` | GET | SMTP configuration page and delivery controls |
| `/server/{admin_path}/email` | POST | CSRF-protected SMTP settings form; SMTP password is stored in the secrets file |
| `/server/{admin_path}/email/test` | POST | CSRF-protected SMTP test email with `recipient` |
| `/server/{admin_path}/email/autodetect` | POST | Run SMTP server discovery and verify the detected connection |
| `/server/{admin_path}/email/templates` | GET | List editable email templates |
| `/server/{admin_path}/email/templates/{name}` | GET | Read a named email template for editing |
| `/server/{admin_path}/email/templates/{name}` | POST | CSRF-protected save of the named email template |
| `/server/{admin_path}/email/templates/{name}/preview` | POST | CSRF-protected preview of unsaved template content |
| `/server/{admin_path}/email/templates/{name}/test` | POST | CSRF-protected template test delivery to the submitted recipient |
| `/server/{admin_path}/email/templates/{name}/reset` | POST | CSRF-protected reset of the named template to its default |
| `/server/{admin_path}/logs` | GET | Log viewer with available log sources |
| `/server/{admin_path}/logs/{type}/clear` | POST | CSRF-protected form requiring the typed word `CLEAR`; audit logs remain append-only |
| `/server/{admin_path}/logs/{type}` | GET | Filterable log entries for one log type |
| `/server/{admin_path}/logs/{type}/download` | GET | Download the selected log file as an attachment |
| `/server/{admin_path}/logs/download` | GET | Download the default server log as an attachment |
| `/server/{admin_path}/logs/{type}/clear` | POST | CSRF-protected typed `CLEAR` action; audit logs cannot be truncated |
| `/server/{admin_path}/logs/audit` | GET | Searchable, append-only audit log viewer |
| `/server/{admin_path}/moderation/users` | GET | Searchable and filterable regular-user moderation list |
| `/server/{admin_path}/moderation/users/{id}` | GET | Read-only user detail with masked email and recent activity |
| `/server/{admin_path}/moderation/users/{id}/disable` | POST | CSRF-protected action to disable the user and revoke sessions |
| `/server/{admin_path}/moderation/users/{id}/enable` | POST | CSRF-protected action to enable the user |
| `/server/{admin_path}/moderation/users/{id}/delete` | POST | CSRF-protected soft delete with exact username confirmation and a 10–500 character reason |
| `/server/{admin_path}/moderation/users/{id}/sessions/revoke` | POST | CSRF-protected action to revoke every active session |
| `/server/{admin_path}/moderation/users/{id}/role` | POST | CSRF-protected assignment of an existing role |
| `/server/{admin_path}/moderation/users/{id}/password-reset` | POST | CSRF-protected reset-link delivery request with a 10–500 character audit reason |
| `/server/{admin_path}/moderation/users/{id}/2fa/disable` | POST | CSRF-protected TOTP and recovery-key removal with typed username confirmation and reason |
| `/server/{admin_path}/scheduler` | GET | Scheduler task list and settings |
| `/server/{admin_path}/scheduler` | POST | CSRF-protected scheduler settings form |
| `/server/{admin_path}/scheduler/{id}` | GET | Scheduler task detail and history |
| `/server/{admin_path}/scheduler/{id}` | POST | CSRF-protected task schedule form using a preset or cron expression |
| `/server/{admin_path}/scheduler/{id}/run` | POST | CSRF-protected action to run the selected scheduler task immediately |
| `/server/{admin_path}/scheduler/{id}/enable` | POST | CSRF-protected action to enable the selected scheduler task |
| `/server/{admin_path}/scheduler/{id}/disable` | POST | CSRF-protected action to disable the selected scheduler task |
| `/server/{admin_path}/notifications/channels` | GET | Notification channel configuration and delivery status |
| `/server/{admin_path}/notifications/channels/{type}` | POST | CSRF-protected form to update settings for the selected channel |
| `/server/{admin_path}/notifications/channels/{type}/enable` | POST | CSRF-protected action to enable the selected channel |
| `/server/{admin_path}/notifications/channels/{type}/disable` | POST | CSRF-protected action to disable the selected channel |
| `/server/{admin_path}/notifications/templates` | GET | Notification template management page |
| `/server/{admin_path}/ssl` | GET | SSL settings, active certificate status, and DNS credential controls |
| `/server/{admin_path}/ssl` | POST | CSRF-protected SSL and Let's Encrypt settings form |
| `/server/{admin_path}/ssl/revoke` | POST | CSRF-protected certificate revocation form |
| `/server/{admin_path}/ssl/renew` | POST | CSRF-protected synchronous renewal form for app-managed certificates |
| `/server/{admin_path}/ssl/auto-renew` | POST | CSRF-protected automatic renewal control form |
| `/server/{admin_path}/ssl/obtain` | POST | CSRF-protected certificate obtain form |
| `/server/{admin_path}/ssl/dns-credentials` | POST | CSRF-protected DNS provider credential form; secret values are stored outside ordinary settings |
| `/server/{admin_path}/security/allowlist` | GET | Review trusted IP and CIDR entries |
| `/server/{admin_path}/security/firewall` | GET | Read-only overview of active rate-limit, blocklist, and GeoIP protections with links to the separate management pages |
| `/server/{admin_path}/security/allowlist` | POST | CSRF-protected add form for a trusted IP or CIDR |
| `/server/{admin_path}/security/allowlist/{id}/delete` | POST | CSRF-protected removal of a trusted entry |
| `/server/{admin_path}/security/locked-accounts` | GET | Review locked user and administrator accounts |
| `/server/{admin_path}/security/locked-accounts/{kind}/{id}/unlock` | POST | CSRF-protected unlock action for the selected user or administrator |
| `/server/{admin_path}/security/blocked-ips` | GET | Review runtime IP blocks and add a block |
| `/server/{admin_path}/security/blocked-ips` | POST | CSRF-protected manual IP block form |
| `/server/{admin_path}/security/blocked-ips/export` | GET | Download runtime IP block data |
| `/server/{admin_path}/security/blocked-ips/{ip}` | GET | Review one IP block and its audit events |
| `/server/{admin_path}/security/blocked-ips/{ip}/delete` | POST | CSRF-protected unblock action |
| `/server/{admin_path}/security/blocked-ips/{ip}/extend` | POST | CSRF-protected extension of a temporary IP block |
| `/server/{admin_path}/security/blocked-ips/{ip}/permanent` | POST | CSRF-protected conversion to a permanent IP block |
| `/server/{admin_path}/security/blocked-ips/bulk` | POST | CSRF-protected bulk unblock action |
| `/server/{admin_path}/security/blocked-ips/expired/delete` | POST | CSRF-protected purge of expired runtime blocks |
| `/server/{admin_path}/security/operator-token` | POST | CSRF-protected rotation with current administrator password; displays the replacement token once |
| `/server/{admin_path}/notify` | GET | Four-tab administrator, security, abuse, and general contact-notification settings |
| `/server/{admin_path}/notify` | POST | CSRF-protected contact email and webhook settings form |
| `/server/{admin_path}/notify/test` | POST | Send a sample notification through configured transports for the selected role |
| `/server/{admin_path}/web` | GET | Web settings overview with robots, feed, CORS and security.txt controls |
| `/server/{admin_path}/web/robots` | POST | CSRF-protected robots.txt form with allow and deny rules or reset |
| `/server/{admin_path}/web/feeds` | POST | CSRF-protected feed settings form with title and maximum item count |
| `/server/{admin_path}/web/cors` | POST | CSRF-protected CORS form with allow-all toggle and allowed origins |
| `/server/{admin_path}/web/security` | POST | CSRF-protected security.txt settings form |
| `/server/{admin_path}/web/well-known` | POST | CSRF-protected security.txt contact and expiry form for the generated well-known resource |
| `/server/{admin_path}/{admin_username}/profile/security/pgp` | POST | URL-encoded, CSRF-protected form with the administrator's armored `public_key`; validates and saves the personal security-report key, then redirects to the profile; no API equivalent |
| `/server/{admin_path}/{admin_username}/profile/security/pgp/remove` | POST | CSRF-protected form with no fields; removes the administrator's personal security-report key, then redirects to the profile; no API equivalent |
| `/server/{admin_path}/{admin_username}/profile/security/sessions` | GET | List the signed-in administrator's own active sessions |
| `/server/{admin_path}/{admin_username}/profile/security/sessions/{id}/revoke` | POST | CSRF-protected revocation of one owned administrator session |
| `/server/{admin_path}/{admin_username}/profile/security/totp/setup` | GET | TOTP enrollment page with a password-gated setup form, QR/manual secret display, and verification form |
| `/server/{admin_path}/{admin_username}/profile/security/reauthenticate/passkey/challenge` | POST | CSRF-protected WebAuthn reauthentication challenge for the signed-in admin profile |
| `/server/auth/passkey/challenge` | POST | Same-origin CSRF-protected WebAuthn assertion challenge for the passkey sign-in page; empty body; returns the same challenge JSON as the API route |

| `/.well-known/acme-challenge/{token}` | GET | Public discovery or site metadata resource at .well-known/acme-challenge/one-time token |
| `/.well-known/change-password` | GET | Public discovery or site metadata resource at .well-known/change-password |
| `/.well-known/llms.txt` | GET | Public discovery or site metadata resource at .well-known/llms.txt |
| `/assets/{name}` | GET | Public static or downloadable resource at assets/resource |
| `/cli/binaries/{filename}` | GET | Legacy public CLI binary download; bearer authentication is required only when `cli.binary_download.require_auth` is enabled |
| `/docs` | GET | Public page or resource for docs |
| `/favicon.ico` | GET | Public discovery or site metadata resource at favicon.ico |
| `/feed.xml` | GET | Public discovery or site metadata resource at feed.xml |
| `/llms.txt` | GET | Public discovery or site metadata resource at llms.txt |
| `/manifest.json` | GET | Public discovery or site metadata resource at manifest.json |
| `/notifications` | GET | Public page or resource for notifications |
| `/robots.txt` | GET | Public discovery or site metadata resource at robots.txt |
| `/rss.xml` | GET | Public discovery or site metadata resource at rss.xml |
| `/server` | GET | Permanent 301 redirect to `/server/about`; no rendered page |
| `/server/about` | GET | Server page or resource for server/about |
| `/server/auth/2fa` | GET | Authentication page or protocol resource for server/auth/2fa |
| `/server/auth/2fa` | POST | Authentication form or protocol action for server/auth/2fa |
| `/server/auth/external/username` | GET | Authentication page or protocol resource for server/auth/external/username |
| `/server/auth/external/username` | POST | Authentication form or protocol action for server/auth/external/username |
| `/server/auth/invite/server/{token}` | GET | Accept a server administrator invite |
| `/server/auth/invite/server/{token}` | POST | Submit the invited administrator's username, email, and password |
| `/server/auth/ldap` | GET | Authentication page or protocol resource for server/auth/ldap |
| `/server/auth/ldap` | POST | Authentication form or protocol action for server/auth/ldap |
| `/server/auth/ldap/{provider}` | GET | Authentication page or protocol resource for server/auth/ldap/provider |
| `/server/auth/ldap/{provider}` | POST | Authentication form or protocol action for server/auth/ldap/provider |
| `/server/auth/login` | GET | Authentication page or protocol resource for server/auth/login |
| `/server/auth/login` | POST | Authentication form or protocol action for server/auth/login |
| `/server/auth/logout` | POST | Authentication form or protocol action for server/auth/logout |
| `/server/auth/password/change-required` | GET | Forced password change form available only to a restricted must-change session |
| `/server/auth/password/change-required` | POST | CSRF-protected action with `new_password`; paired API: `POST /api/{api_version}/server/auth/password/change-required` |
| `/server/auth/oidc/{provider}` | GET | Authentication page or protocol resource for server/auth/oidc/identity provider |
| `/server/auth/oidc/{provider}/callback` | GET | Authentication page or protocol resource for server/auth/oidc/identity provider/callback |
| `/server/auth/passkey` | GET | Authentication page or protocol resource for server/auth/passkey |
| `/server/auth/passkey/verify` | POST | Same-origin CSRF-protected JSON assertion verification; sets the session cookie and returns only a redirect target |
| `/server/auth/password/forgot` | GET | Authentication page or protocol resource for server/auth/password/forgot |
| `/server/auth/password/forgot` | POST | Authentication form or protocol action for server/auth/password/forgot |
| `/server/auth/password/reset/{token}` | GET | Validate the one-time reset token and render the form without consuming it |
| `/server/auth/password/reset/{token}` | POST | CSRF-protected action with `password` and `confirm_password`; the one-time token is in the path |
| `/server/auth/recovery/use` | GET | Authentication page or protocol resource for server/auth/recovery/use |
| `/server/auth/recovery/use` | POST | Authentication form or protocol action for server/auth/recovery/use |
| `/server/auth/saml/{provider}` | GET | Authentication page or protocol resource for server/auth/saml/identity provider |
| `/server/auth/saml/{provider}/acs` | POST | Authentication form or protocol action for server/auth/saml/identity provider/acs |
| `/server/auth/saml/{provider}/metadata` | GET | Authentication page or protocol resource for server/auth/saml/identity provider/metadata |
| `/server/auth/saml/{provider}/slo` | GET | Authentication page or protocol resource for server/auth/saml/identity provider/slo |
| `/server/auth/saml/{provider}/slo` | POST | Authentication form or protocol action for server/auth/saml/identity provider/slo |
| `/server/auth/saml/{provider}/slo/callback` | GET | Authentication page or protocol resource for server/auth/saml/identity provider/slo/callback |
| `/server/auth/saml/{provider}/slo/callback` | POST | Authentication form or protocol action for server/auth/saml/identity provider/slo/callback |
| `/server/auth/username/forgot` | GET | Authentication page or protocol resource for server/auth/username/forgot |
| `/server/auth/username/forgot` | POST | Authentication form or protocol action for server/auth/username/forgot |
| `/server/auth/verify/{token}` | GET/POST | Email verification confirmation page and CSRF-protected one-time token consumption (see AI.md PART 18) |
| `/server/contact` | GET | Server page or resource for server/contact |
| `/server/contact` | POST | Administrator form action for server/contact |
| `/server/docs/graphql/assets/*` | GET | Server page or resource for server/docs/graphql/assets/* |
| `/server/docs/graphql/ui` | GET | Server page or resource for server/docs/graphql/ui |
| `/server/docs/swagger/*` | GET | Server page or resource for server/docs/swagger/* |
| `/server/help` | GET | Server page or resource for server/help |
| `/server/terms` | GET | Server page or resource for server/terms |
| `/server/tracking.js` | GET | Server page or resource for server/tracking.js |
| `/sitemap.xml` | GET | Public discovery or site metadata resource at sitemap.xml |
| `/static/*` | GET | Public static or downloadable resource at static/* |
| `/static/css/runtime.css` | GET | Public static or downloadable resource at static/css/runtime.css |
| `/sw.js` | GET | Public page or resource for sw.js |
| `/theme` | POST | Public form or protocol action for theme |
| `/users` | GET | Signed-in user's profile |
| `/users/dashboard` | GET | Signed-in user page or resource for users/dashboard |
| `/users/locations/new` | GET | Signed-in user page or resource for users/locations/new |
| `/users/locations/new` | POST | Signed-in user form action for users/locations/new |
| `/users/locations/{id}/edit` | GET | Signed-in user page or resource for users/locations/resource/edit |
| `/users/locations/{id}/edit` | POST | Signed-in user form action for users/locations/resource/edit |
| `/users/profile` | GET | Permanent redirect to the canonical profile page at `/users` |
| `/users/profile` | POST | Signed-in user form action for users/profile |
| `/users/profile/notifications` | POST | Signed-in user form action for users/profile/notifications |
| `/users/profile/password` | POST | Signed-in user form action for users/profile/password |
| `/users/security` | GET | Signed-in user page or resource for users/security |
| `/users/security/sessions` | GET | Signed-in user page listing only the signed-in user’s active sessions |
| `/users/security/sessions/{session_id}/revoke` | POST | CSRF-protected form action; revokes one owned session and redirects with a result message |
| `/users/security/2fa` | GET | Signed-in user page or resource for users/security/2fa |
| `/users/security/2fa/disable` | POST | Signed-in user form action for users/security/2fa/disable |
| `/users/security/2fa/start` | POST | Signed-in user form action for users/security/2fa/start |
| `/users/security/2fa/verify` | POST | Signed-in user form action for users/security/2fa/verify |
| `/users/security/passkeys` | GET | Signed-in user page or resource for users/security/passkeys |
| `/users/security/passkeys/registration/complete` | POST | Signed-in user form action for users/security/passkeys/registration/complete |
| `/users/security/passkeys/registration/start` | POST | Signed-in user form action for users/security/passkeys/registration/start |
| `/users/security/passkeys/{passkey_id}/revoke` | POST | Signed-in user form action for users/security/passkeys/{passkey_id}/revoke |
| `/users/security/password` | GET | Signed-in user page or resource for users/security/password |
| `/users/security/recovery-keys/ack` | POST | Signed-in user form action for users/security/recovery-keys/ack |
| `/users/security/recovery/regenerate` | POST | Signed-in user form action for users/security/recovery/regenerate |
| `/users/settings/appearance` | GET | Signed-in user page or resource for users/settings/appearance |
| `/users/settings/appearance` | POST | Signed-in user form action for users/settings/appearance |
| `/users/settings/privacy` | GET | Signed-in user page or resource for users/settings/privacy |
| `/users/settings/privacy` | POST | Signed-in user form action for users/settings/privacy |
| `/users/tokens` | GET | Signed-in user page or resource for users/tokens |
| `/users/tokens` | POST | Signed-in user form action for users/tokens |
| `/users/tokens/{token_id}/delete` | POST | Signed-in user form action for users/tokens/{token_id}/delete |
| `/users/tokens/{token_id}/rotate` | POST | Signed-in user form action for users/tokens/{token_id}/rotate |
| `/ws/notifications` | GET | Public page or resource for ws/notifications |
### Weather capabilities

- **Current weather, forecast and air quality** for a city name, ZIP/postal code, coordinates or the visitor's detected location; hourly and daily weather breakdown, hourly AQI and pollutant readings when available; saved locations for signed-in users
- **Severe weather** — active alerts for the resolved location or by event type, single event detail
- **Earthquakes** — recent events, single event detail
- **Hurricanes** — active tropical storms with forecast tracks, single storm detail
- **Astronomy** — current moon phase, monthly moon calendar, sunrise and sunset
- **Location tools** — search by name, ZIP/postal code lookup, reverse geocoding of coordinates, detect location from the client IP
- **History** — recent weather history for a location
- **Real-time** — WebSocket stream of notifications for subscribed alerts
- **Accounts** — saved locations (up to 10), per-location alert subscriptions, email notifications, self-service profile and session management
- **Administration** — dashboard, settings, admins and users, security, logs, backup, SSL, scheduler, notifications, updates; reachable only by typing the admin URL, never linked from a public page
