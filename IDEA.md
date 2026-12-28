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
- Locale-aware date and time display, with human-readable counts, sizes, and durations on server pages
- Tor hidden service (auto-enabled if Tor is present)
- Backup/restore, scheduler, metrics, email notifications, and signed contact webhooks

**Non-goals:**
- Paid features or premium tiers — all functionality free for all users
- Proprietary weather APIs requiring keys (all sources are free/public)
- Weather data storage beyond caching (no historical data warehouse)
- Mobile apps (responsive web only)
- Organization/multi-tenant features (PART 35 not adopted)
- Custom domain features (PART 36 not adopted)

### Metrics and remote logging

The admin Metrics page configures Prometheus exposure and the optional outbound
Loki sink. Loki receives access, server, error, audit, and security events; debug
events are opt-in. Delivery is asynchronous, bounded, and redacts configured
secrets. The sink supports bearer or Basic authentication and a tenant ID.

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
| Location details | `.location-details-section`, `.location-detail`, `.location-detail-value` | Temperature and measured values | Ready, unavailable |
| Page footer | `.page-footer-main`, `.page-footer-text`, `.page-footer-link`, `.page-footer-divider`, `.page-footer-heart` | Public page footer links | Default, focused |
| API documentation links | `.api-docs`, `.api-docs-link-box`, `.api-docs-button-inline` | API documentation destinations | Default, focused |
| Welcome page | `.welcome-container`, `.welcome-title`, `.welcome-text` | First-run introduction | Default, responsive |
| Console status | `.console-container`, `.console-title`, `.console-label`, `.coffee-spinner`, `.loading-dots`, `.retry-countdown` | Startup and retry feedback | Loading, retrying, complete |
| Loading page | `.loading-page-container`, `.loading-page-title`, `.loading-page-status-item`, `.loading-page-countdown-label`, `.loading-page-countdown-note`, `.loading-page-retry-container`, `.loading-page-retry-button`, `.loading-page-while-wait-box`, `.loading-page-while-wait-title`, `.loading-page-while-wait-text`, `.loading-page-code-box`, `.loading-page-code-line`, `.loading-page-footer-text` | Progress and retry instructions | Loading, retry, failed |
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
| Dashboard panels | `.panel`, `.panel--wide` | Self-contained dashboard summaries; wide panels occupy the grid row | Default, wide, responsive |
| Admin page sections | `.admin-action-link`, `.admin-content`, `.admin-actions`, `.admin-main-col`, `.admin-link-grid`, `.admin-link-card`, `.admin-link-card-link`, `.admin-link-card-text`, `.admin-detail-list`, `.admin-detail-list-term`, `.admin-detail-list-value`, `.admin-settings-note`, `.admin-settings-note-text`, `.section-card`, `.section-card-title` | Admin page content and navigation cards | Default, responsive |
| Admin tables and logs | `.admin-table`, `.admin-table-full`, `.admin-table-header`, `.admin-table-head-row`, `.admin-table-head-cell`, `.admin-table-head-cell-right`, `.admin-table-body-row`, `.admin-table-body-cell`, `.admin-table-body-cell-right`, `.admin-table-caption`, `.admin-table-scroll`, `.admin-table-link`, `.admin-logs-table`, `.admin-logs-cell`, `.admin-logs-cell-comment`, `.admin-logs-cell-cyan`, `.admin-logs-cell-mono` | Admin record and event tables | Empty, populated, scrollable |
| Admin status and records | `.admin-status`, `.admin-status--error`, `.admin-status-dot`, `.admin-status-text`, `.admin-flag`, `.admin-flag--off`, `.admin-flag--on`, `.admin-flag-icon`, `.admin-role-badge`, `.admin-role-badge-admin`, `.admin-role-default-badge`, `.admin-user-primary`, `.admin-alert`, `.admin-alert-success`, `.admin-alert-error`, `.admin-alert-warning`, `.admin-alert-info`, `.admin-error-text`, `.admin-loading-text`, `.admin-no-data-text`, `.admin-warning-box`, `.admin-break-all`, `.admin-token-button`, `.alert-result` | Admin state and operation feedback | Success, warning, error, loading, empty |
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
| Browser geolocation for weather lookup | Choose the location button to use the device's current coordinates for a weather lookup. | Only browser JavaScript can request permission and read coordinates through the Geolocation API; the page retains manual search and server-side IP location when unavailable. File: `static/js/pages/location.js`, loaded on weather, moon, and severe-weather pages. |
| Live subscribed weather alerts | Keep the notifications page current when a subscribed severe weather alert arrives. | HTML and CSS cannot open or receive data from the project's WebSocket notification stream; the page also renders existing notifications without JavaScript. File: `static/js/pages/notifications.js`, loaded on the notifications page. |
| Passkey ceremonies | Choose passkey sign-in, registration, or reauthentication. | The browser WebAuthn API must create or retrieve a credential and return its cryptographic assertion; password and TOTP alternatives remain available where specified. File: `static/js/pages/passkey.js`, loaded on passkey login, account security, and admin passkey pages. |
| Password strength feedback | Type a password on account setup or password-change forms to see its strength. | HTML constraint validation cannot calculate the project's multi-level password strength result; server-side password policy remains authoritative. File: `static/js/pages/password-strength.js`, loaded on password setup and change pages. |
| Location autocomplete | Type a location query and select a matching suggestion. | Suggestions depend on asynchronous geocoding results for the current query; static HTML cannot request and update those results as the user types. File: `static/js/pages/location.js`, loaded on weather, moon, and location editor pages. |
| Earthquake map interaction | Inspect event markers, choose an event, pan or zoom the map, and open its event details. | The map must transform geographic coordinates and respond to pointer and keyboard input; server-rendered HTML cannot update that view after interaction. File: `static/js/pages/earthquake.js`, loaded on earthquake list and detail pages. |
| Health page auto-refresh | Let the public health page refresh every 30 seconds, or pause and resume its countdown. | JavaScript is required for a timed in-place reload and countdown; a plain Refresh link remains available without JavaScript, and reduced-motion visitors start paused. File: `static/js/pages/health.js`, loaded on the public health page. |

### Roles & permissions

| Role | Description | Auth method |
|------|-------------|------------|
| Anonymous | No account — basic API and web access | None |
| Regular User | Registered account — saved locations, subscriptions | Password + session cookie |
| Server Admin | Manages the app configuration and admins | Password with optional TOTP or passkey (AI.md PART 17) |
| Primary Admin | First admin created — cannot be deleted | Password with optional TOTP or passkey (AI.md PART 17) |

Admins manage TOTP from their profile Security page. Enrollment requires a password check and
authenticator verification, and creates ten one-time recovery codes.

Root can recover the primary admin's password and profile API token together, or separately
reset that admin's TOTP, passkeys, and recovery keys. The MFA reset preserves passwords,
profile tokens, sessions, other accounts, and server configuration.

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

Rate limiting is always on. General read/write/health limits use the AI.md PART 12 defaults per IP for anonymous callers and per token for authenticated callers; the global ceiling is 240 requests/minute. Login is limited per IP and identifier, password reset and registration are per IP, invalid/revoked/expired Bearer tokens trigger a per-IP 5-attempt lockout, and operator-token rotation and backup restore use the strict per-IP limit. Counters use Redis/Valkey when configured and persist through `server.db` otherwise. Thresholds and windows are editable in the admin panel.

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

6. **I2P eepsite** — the service is enabled by default in application containers and disabled elsewhere. It uses an app-managed i2pd router when available or an operator-configured external SAM bridge, while keeping its destination identity stable across restarts. The address is public only when the operator enables exposure.

7. **SAML assertion parser** — login responses are validated by the maintained [`github.com/supatype/saml`](https://github.com/supatype/saml) fork at v0.7.0. The fork binds assertion identity and attribute fields to the SAML namespace and addresses Go advisory GO-2026-6909. The existing `crewjam/saml` dependency remains for SP metadata and SLO operations; its vulnerable response parser is not called. `govulncheck` verifies the reachable call graph.

8. **Browser data clearing** — logout, session revocation, account deletion requests, and cookie-consent withdrawal clear browser cache and storage by default. Each action has its own administrator switch; disabling it does not disable the account action, cookie expiry, or audit record.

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
  The user sets their own password, and activation preserves the account's
  existing email verification state.
- When email verification is in effect, self-registered accounts must verify
  their email before sign-in; direct admin activation preserves the existing
  verification state.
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
| GET | `/api/metrics` | Per-service metrics Bearer token (unless unauthenticated metrics are enabled) | Read service metrics | Path/query parameters shown in route; no body | Prometheus text or an authentication error | - (Internal) |
| GET | `/api/metrics/{service}` | Per-service metrics Bearer token (unless unauthenticated metrics are enabled) | Read service metrics | Path/query parameters shown in route; no body | Prometheus text or an authentication error | - (Internal) |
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
| GET | `/api/{api_version}/server/metrics` | Per-service metrics Bearer token (unless unauthenticated metrics are enabled) | Read service metrics | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Internal) |
| GET | `/api/{api_version}/server/metrics/{service}` | Per-service metrics Bearer token (unless unauthenticated metrics are enabled) | Read service metrics | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Internal) |
| GET | `/api/{api_version}/server/{admin_path}/backup/schedule` | Administrator Bearer token required | Read shared daily and hourly backup scheduler settings | No body | `backup.enabled`, `backup.hourly_enabled`, and `backup.schedule` in a typed JSON object | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/backup/schedule` | Administrator Bearer token required | Partially update shared daily and hourly backup scheduler settings | Partial nested JSON `backup` object | Updated typed scheduler settings in the standard JSON envelope | — |
| GET | `/api/{api_version}/server/{admin_path}/backup/stats` | Administrator Bearer token required | Read backup archive count, size, latest archive, and next scheduled run | No body | Typed JSON archive statistics | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/database/optimize` | Administrator Bearer token required | Submit or execute optimize | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/database/vacuum` | Administrator Bearer token required | Queue database vacuum maintenance | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/email/smtp/autodetect` | Administrator Bearer token required | Submit or execute autodetect | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/email/smtp/providers` | Administrator Bearer token required | Read providers | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/logs` | Administrator Bearer token required | Delete logs data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs/archives` | Administrator Bearer token required | Read archives | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/audit` | Administrator Bearer token required | Read audit | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/audit-logs` | Administrator Bearer token required | Read audit logs | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/audit/download` | Administrator Bearer token required | Read download | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/logs/audit/search` | Administrator Bearer token required | Search the resource | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs/audit/stats` | Administrator Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/logs/rotate` | Administrator Bearer token required | Submit or execute rotate | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/logs/stats` | Administrator Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/logs/stream` | Administrator Bearer token required | Read stream | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/export` | Administrator Bearer token required | Export registered metrics | Optional `format` (`prometheus`, `openmetrics`, or `json`); no body | Prometheus text, OpenMetrics text, or the JSON metric-name map | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/list` | Administrator Bearer token required | List registered metric families | No body | Metric families and series counts | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/notifications/channels/{type}` | Administrator Bearer token required | Read metrics for one notification channel | Channel type path parameter; no body | Channel delivery counts and rates | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/notifications/errors` | Administrator Bearer token required | Read recent notification delivery errors | Optional `limit` query parameter; no body | Recent errors and count | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/notifications/health` | Administrator Bearer token required | Read notification queue health | No body | Health state, queue depth, stuck count, and recent error rate | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/notifications/summary` | Administrator Bearer token required | Read notification delivery metrics | No body | Totals, rates, queue depth, and time-period counts | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/metrics/stats` | Administrator Bearer token required | Read registered metrics totals | No body | Family and series totals by metric type | - (Authenticated) |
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
| POST | `/api/{api_version}/server/{admin_path}/security/auth` | Administrator Bearer token required | Submit or execute auth | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/security/encryption` | Administrator Bearer token required | Read encryption | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/settings/all` | Administrator Bearer token required | Read all | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/settings/bulk` | Administrator Bearer token required | Replace bulk | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PUT | `/api/{api_version}/server/{admin_path}/settings/cache` | Administrator Bearer token required | Replace cache | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/settings/cache/clear` | Administrator Bearer token required | Submit or execute clear | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/settings/export` | Administrator Bearer token required | Export the selected data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/settings/import` | Administrator Bearer token required | Import the submitted data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/settings/reload` | Administrator Bearer token required | Submit or execute reload | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/settings/reset` | Administrator Bearer token required | Submit or execute reset | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/settings/search` | Administrator Bearer token required | Search the resource | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/settings/security` | Administrator Bearer token required | Replace security data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/settings/weather` | Administrator Bearer token required | Create or submit weather data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PUT | `/api/{api_version}/server/{admin_path}/settings/web` | Administrator Bearer token required | Replace web data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/settings/{key}` | Administrator Bearer token required | Read settings data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/server/{admin_path}/settings/{key}` | Administrator Bearer token required | Replace settings data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/ssl/status` | Administrator Bearer token required | Read detailed active certificate status | Path/query parameters shown in route; no body | Certificate subject, issuer, expiry, and renewal status | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/ssl/auto-renew` | Administrator Bearer token required | Submit or execute auto renew | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/ssl/dns-records` | Administrator Bearer token required | Read dns records | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/ssl/obtain` | Administrator Bearer token required | Submit or execute obtain | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/ssl/revoke` | Administrator Bearer token required | Submit or execute revoke | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/ssl/verify` | Administrator Bearer token required | Verify the supplied credential | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/status/health` | Administrator Bearer token required | Read privacy-safe health checks | No body | Version, start time, uptime, overall health, and checks containing only status and stable code | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/users/settings` | Administrator Bearer token required | Create or submit settings data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/web/cors` | Administrator Bearer token required | Read cors | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/web/cors` | Administrator Bearer token required | Update cors | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/web/feeds` | Administrator Bearer token required | Update feeds | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}/read` | Administrator Bearer token required | Mark one notification read | No body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/count` | Administrator Bearer token required | Return the resource count | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/read` | Administrator Bearer token required | Update read | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/send` | Administrator Bearer token required | Submit or execute send | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/stats` | Administrator Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/unread` | Administrator Bearer token required | Read unread | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}` | Administrator Bearer token required | Delete notifications data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}/dismiss` | Administrator Bearer token required | Update dismiss | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/server/{admin_path}/{admin_username}/notifications/{id}/read` | Administrator Bearer token required | Update read | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/security/totp` | Administrator Bearer token required | Read totp | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/sessions` | Administrator Bearer token required | Read sessions data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/server/{admin_path}/{admin_username}/profile/sessions/logout-all` | Administrator Bearer token required | Submit or execute logout all | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/severe-weather` | Public; optional Bearer identity | Read severe weather | Arguments: `apiVersion: String!`, `location: String`; no body | JSON success data or a documented API error | severeWeather |
| GET | `/api/{api_version}/severe-weather/{id}` | Public; optional Bearer identity | Read severe weather | Arguments: `apiVersion: String!`, `id: String!`; no body | JSON success data or a documented API error | severeWeatherId |
| GET | `/api/{api_version}/sun` | Public; optional Bearer identity | Read sun | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `date: String`; no body | JSON success data or a documented API error | sun |
| GET | `/api/{api_version}/users/locations` | User session or user Bearer token required | Read locations data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| POST | `/api/{api_version}/users/locations` | User session or user Bearer token required | Create or submit locations data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| DELETE | `/api/{api_version}/users/locations/{id}` | User session or user Bearer token required | Delete locations data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/locations/{id}` | User session or user Bearer token required | Read locations data | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PUT | `/api/{api_version}/users/locations/{id}` | User session or user Bearer token required | Replace locations data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PUT | `/api/{api_version}/users/locations/{id}/alerts` | User session or user Bearer token required | Replace alerts | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/notifications/count` | User session or user Bearer token required | Return the resource count | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| PATCH | `/api/{api_version}/users/notifications/read` | User session or user Bearer token required | Update read | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/users/notifications/stats` | User session or user Bearer token required | Read stats | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| GET | `/api/{api_version}/users/notifications/unread` | User session or user Bearer token required | Read unread | Path/query parameters shown in route; no body | JSON success data or a documented API error | - (Authenticated) |
| DELETE | `/api/{api_version}/users/notifications/{id}` | User session or user Bearer token required | Delete notifications data | Path/query parameters shown in route; no body | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/users/notifications/{id}/dismiss` | User session or user Bearer token required | Update dismiss | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| PATCH | `/api/{api_version}/users/notifications/{id}/read` | User session or user Bearer token required | Update read | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| POST | `/api/{api_version}/users/security/email` | User session or user Bearer token required | Create or submit email data | Endpoint-specific JSON body and path/query parameters shown in route | JSON success data or a documented API error | — |
| GET | `/api/{api_version}/weather` | Public; optional Bearer identity | Read current weather, today's hourly forecast and air quality when available | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `cityId: Int`, `nearest: Boolean`, `units: String`; no body | JSON success data or a documented API error | weather |
| GET | `/api/{api_version}/weather/alerts` | Public; optional Bearer identity | Read alerts | Arguments: `apiVersion: String!`, `location: String`; no body | JSON success data or a documented API error | weatherAlerts |
| GET | `/api/{api_version}/weather/forecast` | Public; optional Bearer identity | Read daily and hourly forecasts with air quality when available | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `days: Int`, `units: String`; no body | JSON success data or a documented API error | weatherForecast |
| GET | `/api/{api_version}/weather/history` | Public; optional Bearer identity | Read history data | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`, `date: String`, `years: Int`; no body | JSON success data or a documented API error | weatherHistory |
| GET | `/api/{api_version}/weather/locations` | Public; optional Bearer identity | Read locations data | Arguments: `apiVersion: String!`; no body | JSON success data or a documented API error | weatherLocations |
| GET | `/api/{api_version}/weather/moon` | Public; optional Bearer identity | Read moon data | Arguments: `apiVersion: String!`, `location: String`, `lat: Float`, `lon: Float`; no body | JSON success data or a documented API error | weatherMoon |
| GET | `/api/{api_version}/weather/{location}` | Public; optional Bearer identity | Read current weather, today's hourly forecast and air quality when available | Arguments: `apiVersion: String!`, `location: String!`, `units: String`; no body | JSON success data or a documented API error | weatherLocation |
### Page routes

| Path | Method | Page or action | Auth | Purpose | Form fields | Paired API route |
|------|--------|----------------|------|---------|-------------|------------------|
| `/server` | GET | Redirect | Public | Permanent redirect to `/server/about`; no rendered page. | N/A | N/A |
| `/users` | GET | Page | Regular User session required | Account home page for the signed-in user. | N/A | N/A |
| `/users/security` | GET | Page | Regular User session required | Account security settings and credential status. | N/A | N/A |
| `/users/security/2fa` | GET | Page | Regular User session required | Manage the user account second-factor settings. | N/A | N/A |
| `/users/security/passkeys` | GET | Page | Regular User session required | Register and manage account passkeys. | N/A | N/A |
| `/users/security/password` | GET | Page | Regular User session required | Change the signed-in user password. | N/A | N/A |
| `/users/security/sessions` | GET | Page | Regular User session required | Review and revoke the signed-in user sessions. | N/A | N/A |
| `/users/tokens` | GET | Page | Regular User session required | List, create, and revoke the signed-in user API tokens. | N/A | N/A |
| `/` | GET | Page | Public | Current weather landing page with visitor location detection | N/A | N/A |
| `/examples` | GET | Page | Public | Interactive API examples page | N/A | N/A |
| `/web` | GET | Page | Public | Weather interface using visitor location detection | N/A | N/A |
| `/web/{location}` | GET | Page | Public | Weather interface for the selected location | N/A | N/A |
| `/moon` | GET | Page | Public | Lunar and solar information for visitor location | N/A | N/A |
| `/moon/{location}` | GET | Page | Public | Lunar and solar information for the selected location | N/A | N/A |
| `/history` | GET | Page | Public | Recent weather history page | N/A | N/A |
| `/earthquakes` | GET | Page | Public | Recent earthquake list and map | N/A | N/A |
| `/earthquakes/detail/{id}` | GET | Page | Public | Earthquake detail page; unavailable upstream feeds show a localized `503` error page | N/A | N/A |
| `/earthquakes/{location}` | GET | Page | Public | Earthquake list scoped to a location | N/A | N/A |
| `/hurricanes` | GET | Page | Public | Active hurricane tracking page | N/A | N/A |
| `/severe-weather` | GET | Page | Public | Severe weather alerts for visitor location | N/A | N/A |
| `/severe-weather/{location}` | GET | Page | Public | Severe weather alerts for the selected location | N/A | N/A |
| `/severe/{type}` | GET | Page | Public | Severe weather alerts filtered by event type | N/A | N/A |
| `/severe/{type}/{location}` | GET | Page | Public | Severe weather alerts filtered by event type and location | N/A | N/A |
| `/weather/{location}` | GET | Page | Public | Current weather page for the selected location | N/A | N/A |
| `/{location}` | GET | Page | Public | Location-based weather compatibility page | N/A | N/A |
| `/server/{admin_path}/info/export` | GET | Download | Administrator session required | Download an explicit allowlist of non-sensitive server runtime information as JSON | N/A | N/A |
| `/server/{admin_path}/info/routes` | GET | Static resource | Administrator session required | Read the registered admin route patterns as plain text | N/A | N/A |
| `/server/{admin_path}/info/gc` | POST | Form action | Administrator session required | CSRF-protected request for runtime garbage collection | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/info/reload` | POST | Form action | Administrator session required | CSRF-protected live configuration reload action | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/database` | POST | Form action | Administrator session required | Administrator session + CSRF; submit the typed database fields `driver`, `url`, `token`, `host`, `port`, `name`, `username`, `password`, and `ssl_mode`; secret fields are write-only, blank preserves and explicit `null` clears; the change applies at next start and never migrates live; paired API: `PUT /api/{api_version}/server/{admin_path}/settings/database` | driver, url, token, host, port, name, username, password, ssl_mode, null | `PUT /api/{api_version}/server/{admin_path}/settings/database |
| `/server/{admin_path}/database/action` | POST | Form action | Administrator session required | Administrator session + CSRF; `operation` is `optimize`, `vacuum`, or `clear-cache`; paired APIs: `POST /api/{api_version}/server/{admin_path}/database/optimize`, `/database/vacuum`, or `/settings/cache/clear` respectively | operation, optimize, vacuum, clear-cache | N/A |
| `/server/{admin_path}/database/test` | POST | Form action | Administrator session required | Administrator session + CSRF; test the typed connection fields without saving; failure gives a generic validation message without credentials; paired API: `POST /api/{api_version}/server/{admin_path}/settings/database/test` | CSRF token and action-specific fields | `POST /api/{api_version}/server/{admin_path}/settings/database/test |
| `/server/{admin_path}/nodes/add` | POST | Form action | Administrator session required | CSRF-protected join-token form with `hostname` and optional `label`; displays the token once | hostname, label | N/A |
| `/server/{admin_path}/nodes/add/enable` | POST | Form action | Administrator session required | CSRF-protected cluster activation form with shared database/cache URLs, the joining node hostname, and optional label | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/nodes/add/join` | GET | Page | Administrator session required | Join an existing cluster from this node using its primary URL and join token | N/A | N/A |
| `/server/{admin_path}/nodes/add/join` | POST | Form action | Administrator session required | CSRF-protected cluster join form with `primary_url`, optional `primary_admin_path`, and `join_token` | primary_url, primary_admin_path, join_token | N/A |
| `/server/{admin_path}/nodes/settings` | POST | Form action | Administrator session required | CSRF-protected identity form with `display_name`, `public_url`, and pre-join `node_id` | display_name, public_url, node_id | N/A |
| `/server/{admin_path}/nodes/settings/api-key` | POST | Form action | Administrator session required | Sensitive-operation form with administrator password and replacement cluster API key | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/nodes/settings/api-key/remove` | POST | Form action | Administrator session required | Sensitive-operation form with administrator password; removes the cluster API key | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/nodes/remove` | POST | Form action | Administrator session required | CSRF-protected leave-cluster form requiring the typed word `LEAVE` | LEAVE | N/A |
| `/server/{admin_path}/network` | POST | Form action | Administrator session required | CSRF-protected network settings form using address, port, trusted proxy addresses and client IP header | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/network/tor/restart` | POST | Form action | Administrator session required | CSRF-protected form that restarts the managed Tor process and redirects back to its status page | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/privacy` | POST | Form action | Administrator session required | CSRF-protected privacy settings form using the documented `privacy.*` keys | privacy.* | N/A |
| `/server/{admin_path}/backup` | POST | Form action | Administrator session required | CSRF-protected backup creation form; optional encryption password | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/backup/settings` | POST | Form action | Administrator session required | CSRF-protected backup settings form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/backup/password` | POST | Form action | Administrator session required | CSRF-protected backup encryption password form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/backup/password/remove` | POST | Form action | Administrator session required | CSRF-protected backup encryption password removal form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/backup/test` | POST | Form action | Administrator session required | CSRF-protected backup verification form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/backup/restore` | POST | Form action | Administrator session required | CSRF-protected backup restore form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/backup/{id}/delete` | POST | Form action | Administrator session required | CSRF-protected backup deletion form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/compliance/standards` | POST | Form action | Administrator session required | CSRF-protected form action to enable or disable a compliance standard | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/compliance/breaches/{breach_id}/investigate` | POST | Form action | Administrator session required | CSRF-protected investigation action | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/compliance/breaches/{breach_id}/contain` | POST | Form action | Administrator session required | CSRF-protected containment action | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/compliance/breaches/{breach_id}/notify` | POST | Form action | Administrator session required | CSRF-protected affected-user notification action | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/compliance/breaches/{breach_id}/resolve` | POST | Form action | Administrator session required | CSRF-protected breach resolution action | CSRF token and action-specific fields | N/A |
| `/uploads/avatars/{filename}` | GET | Page | Public | Privacy-aware serving of one generated avatar variant | N/A | N/A |
| `/server/{admin_path}/settings/weather` | GET | Page | Administrator session required | Weather provider and refresh settings form | N/A | N/A |
| `/server/{admin_path}/settings/weather` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected form with `csrf_token`, `openmeteo_enabled`, `openmeteo_base_url`, `openmeteo_timeout`, `openmeteo_retry_attempts`, `usgs_earthquake_enabled`, `nhc_hurricane_enabled`, `cache_enabled`, `cache_ttl`, `cache_max_size`, `forecast_enabled`, `current_weather_enabled`, `historical_data_enabled`, `alerts_enabled`, `alerts_check_interval`, `alerts_severity_threshold`, `api_rate_limit`, `api_max_forecast_days`, and `api_max_historical_days`; pairs with `POST /api/{api_version}/server/{admin_path}/settings/weather` | csrf_token, openmeteo_enabled, openmeteo_base_url, openmeteo_timeout, openmeteo_retry_attempts, usgs_earthquake_enabled, nhc_hurricane_enabled, cache_enabled, cache_ttl, cache_max_size, forecast_enabled, current_weather_enabled, historical_data_enabled, alerts_enabled, alerts_check_interval, alerts_severity_threshold, api_rate_limit, api_max_forecast_days, api_max_historical_days | N/A |
| `/server/{admin_path}/settings/search` | GET | Page | Administrator session required | Search administrator pages, settings, tasks, audit entries, and users using the `q` query parameter | N/A | N/A |
| `/server/{admin_path}/settings/cache` | POST | Form action | Administrator session required | CSRF-protected cache backend settings form; validates backend settings and persists the configuration | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/settings/nav-state` | POST | Form action | Administrator session required | Save the signed-in administrator's collapsed navigation sections | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/setup/services` | GET | Page | Administrator session required | First-run service configuration step, available only to the active setup session | N/A | N/A |
| `/server/{admin_path}/setup/services` | POST | Form action | Administrator session required | CSRF-protected first-run HTTPS and ACME configuration form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/setup/config` | GET | Page | Administrator session required | First-run server configuration step, available only to the active setup session | N/A | N/A |
| `/server/{admin_path}/setup` | POST | Form action | Administrator session required | Verify the setup token and continue the active first-run wizard | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/setup/config` | POST | Form action | Administrator session required | CSRF-protected first-run application name, domain, and mode form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/setup/security` | GET | Page | Administrator session required | First-run backup and two-factor security choices, available only to the active setup session | N/A | N/A |
| `/server/{admin_path}/setup/security` | POST | Form action | Administrator session required | CSRF-protected first-run backup password and two-factor choices form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/users/settings` | GET | Page | Administrator session required | User registration and account feature settings for administrators | N/A | N/A |
| `/server/{admin_path}/users/settings` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected form using `enabled`, `registration_mode` (`open` or `private`), and `registration_require_email_verification`; pairs with `POST /api/{api_version}/server/{admin_path}/users/settings` | enabled, registration_mode, open, private, registration_require_email_verification | N/A |
| `/server/{admin_path}/notifications/channels/{type}/test` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected channel test form with required `recipient`; pairs with `POST /api/{api_version}/server/{admin_path}/notifications/channels/{type}/test` | recipient | N/A |
| `/server/{admin_path}/security/auth/oidc/new` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected OIDC provider creation form; pairs with the OIDC provider create API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/oidc/{provider}` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected OIDC provider update form; pairs with the OIDC provider update API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/oidc/{provider}/enabled` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected enabled toggle; pairs with the OIDC provider update API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/oidc/{provider}/test` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected live provider test; pairs with the OIDC provider test API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/oidc/{provider}/remove` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected removal with typed provider name; pairs with the OIDC provider delete API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/ldap/new` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected LDAP provider creation form; pairs with the LDAP provider create API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/ldap/{provider}` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected LDAP provider update form; pairs with the LDAP provider update API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/ldap/{provider}/enabled` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected enabled toggle; pairs with the LDAP provider update API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/ldap/{provider}/test` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected live bind and sample lookup; pairs with the LDAP provider test API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/auth/ldap/{provider}/remove` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected removal with typed provider name; pairs with the LDAP provider delete API | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/tokens/{token_id}/revoke` | POST | Form action | Administrator session required | CSRF-protected form with no fields; revokes only the signed-in admin's token | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/tokens/{token_id}/rotate` | POST | Form action | Administrator session required | CSRF-protected form with no fields; rotates only the signed-in admin's token and displays the replacement once | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/secrets/{name}/rotate` | POST | Form action | Administrator session required | CSRF-protected sensitive operation for `installation_secret` or `encryption_key`; requires `password`, typed `ROTATE`, and a 10–500 character `reason` | installation_secret, encryption_key, password, ROTATE, reason | N/A |
| `/server/{admin_path}/security/keypair/public` | GET | Download | Administrator session required | Download the public security-report PGP key as `pgp.pub.asc` | N/A | N/A |
| `/server/{admin_path}/security/keypair/generate` | POST | Form action | Administrator session required | Generate the first security-report keypair; unavailable once a keypair exists | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/keypair/publish` | POST | Form action | Administrator session required | Publish the active public key to configured keyservers | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/keypair/rotate` | POST | Form action | Administrator session required | Sensitive operation requiring administrator password, `ROTATE PGP KEY`, and a reason | ROTATE PGP KEY | N/A |
| `/server/{admin_path}/security/keypair/export` | POST | Form action | Administrator session required | Sensitive private-key download requiring password, `EXPORT PGP KEY`, and a reason | EXPORT PGP KEY | N/A |
| `/server/{admin_path}/security/keypair/import` | POST | Form action | Administrator session required | Sensitive multipart private-key import requiring password, `IMPORT PGP KEY`, and a reason | IMPORT PGP KEY | N/A |
| `/server/{admin_path}/security/keypair/delete` | POST | Form action | Administrator session required | Sensitive deletion requiring password, `DELETE PGP KEY`, and a reason | DELETE PGP KEY | N/A |
| `/server/{admin_path}/email` | POST | Form action | Administrator session required | Administrator session + CSRF; save canonical `notify.email.smtp_host`, `notify.email.smtp_port`, `notify.email.smtp_username`, write-only `notify.email.smtp_password`, `notify.email.smtp_tls`, `notify.email.from_name`, and `notify.email.from_email`; SMTP password is stored only in `secrets.yml`; paired API: `PATCH /api/{api_version}/server/{admin_path}/email` | notify.email.smtp_host, notify.email.smtp_port, notify.email.smtp_username, notify.email.smtp_password, notify.email.smtp_tls, notify.email.from_name, notify.email.from_email, secrets.yml | `PATCH /api/{api_version}/server/{admin_path}/email` |
| `/server/{admin_path}/email/test` | POST | Form action | Administrator session required | Administrator session + CSRF; send a test email to `recipient`; paired API: `POST /api/{api_version}/server/{admin_path}/email/test` | recipient | `POST /api/{api_version}/server/{admin_path}/email/test |
| `/server/{admin_path}/email/autodetect` | POST | Form action | Administrator session required | Administrator session + CSRF; run SMTP server discovery and verify the detected connection without persisting the discovered relay; paired API: `POST /api/{api_version}/server/{admin_path}/email/smtp/autodetect` | CSRF token and action-specific fields | `POST /api/{api_version}/server/{admin_path}/email/smtp/autodetect |
| `/server/{admin_path}/email/templates/{name}` | POST | Form action | Administrator session required | CSRF-protected save of the named email template | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/email/templates/{name}/preview` | POST | Form action | Administrator session required | CSRF-protected preview of unsaved template content | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/email/templates/{name}/test` | POST | Form action | Administrator session required | CSRF-protected template test delivery to the submitted recipient | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/email/templates/{name}/reset` | POST | Form action | Administrator session required | CSRF-protected reset of the named template to its default | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/logs/{type}/clear` | POST | Form action | Administrator session required | CSRF-protected form requiring the typed word `CLEAR`; audit logs remain append-only | CLEAR | N/A |
| `/server/{admin_path}/logs/download` | GET | Download | Administrator session required | Download the default server log as an attachment | N/A | N/A |
| `/server/{admin_path}/logs/settings` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected settings form using canonical `log.*` field names; pairs with `PATCH /api/{api_version}/server/{admin_path}/logs/settings` | log.* | N/A |
| `/server/{admin_path}/logs/test-format` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected fixed-sample format test with `kind`, `type`, and optional `custom`; renders the result on the settings page | kind, type, custom | N/A |
| `/server/{admin_path}/logs/{type}/clear` | POST | Form action | Administrator session required | CSRF-protected typed `CLEAR` action; audit logs cannot be truncated | CLEAR | N/A |
| `/server/{admin_path}/moderation/users/{id}/disable` | POST | Form action | Administrator session required | CSRF-protected action to disable the user and revoke sessions | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/moderation/users/{id}/enable` | POST | Form action | Administrator session required | CSRF-protected action to enable the user | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/moderation/users/{id}/delete` | POST | Form action | Administrator session required | CSRF-protected soft delete with exact username confirmation and a 10–500 character reason | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/moderation/users/{id}/sessions/revoke` | POST | Form action | Administrator session required | CSRF-protected action to revoke every active session | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/moderation/users/{id}/role` | POST | Form action | Administrator session required | CSRF-protected assignment of an existing role | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/moderation/users/{id}/password-reset` | POST | Form action | Administrator session required | CSRF-protected reset-link delivery request with a 10–500 character audit reason | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/moderation/users/{id}/2fa/disable` | POST | Form action | Administrator session required | CSRF-protected TOTP/recovery-key removal with typed target username, 10–500 character reason, and the acting admin's reauthentication (`current_password` or `server_token` for an operator-token session, plus one enrolled second factor when required); revokes target sessions, preserves passkeys, and returns 409 if target MFA is not enabled | current_password, server_token | N/A |
| `/server/{admin_path}/scheduler` | POST | Form action | Administrator session required | CSRF-protected scheduler settings form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/scheduler/{id}` | GET | Page | Administrator session required | Scheduler task detail and history | N/A | N/A |
| `/server/{admin_path}/scheduler/{id}/run` | POST | Form action | Administrator session required | CSRF-protected action to run the selected scheduler task immediately | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/scheduler/{id}/enable` | POST | Form action | Administrator session required | CSRF-protected action to enable the selected scheduler task | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/scheduler/{id}/disable` | POST | Form action | Administrator session required | CSRF-protected action to disable the selected scheduler task | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/notifications/channels` | GET | Page | Administrator session required | Notification channel configuration and delivery status | N/A | N/A |
| `/server/{admin_path}/notifications/channels/{type}` | POST | Form action | Administrator session required | CSRF-protected form to update settings for the selected channel | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/notifications/channels/{type}/enable` | POST | Form action | Administrator session required | CSRF-protected action to enable the selected channel | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/notifications/channels/{type}/disable` | POST | Form action | Administrator session required | CSRF-protected action to disable the selected channel | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/notifications/templates` | GET | Page | Administrator session required | Notification template management page | N/A | N/A |
| `/server/{admin_path}/ssl` | POST | Form action | Administrator session required | CSRF-protected SSL and Let's Encrypt settings form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/ssl/revoke` | POST | Form action | Administrator session required | CSRF-protected certificate revocation form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/ssl/renew` | POST | Form action | Administrator session required | CSRF-protected synchronous renewal form for app-managed certificates | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/ssl/auto-renew` | POST | Form action | Administrator session required | CSRF-protected automatic renewal control form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/ssl/obtain` | POST | Form action | Administrator session required | CSRF-protected certificate obtain form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/ssl/dns-credentials` | POST | Form action | Administrator session required | CSRF-protected DNS provider credential form; secret values are stored outside ordinary settings | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/allowlist` | POST | Form action | Administrator session required | Add a trusted IP address or CIDR | CSRF token, `cidr`, optional `description` | `POST /api/{api_version}/server/{admin_path}/security/allowlist` |
| `/server/{admin_path}/security/allowlist/{id}/delete` | POST | Form action | Administrator session required | Remove a trusted entry | CSRF token | `DELETE /api/{api_version}/server/{admin_path}/security/allowlist/{id}` |
| `/server/{admin_path}/security/allowlist/check` | POST | Form action | Administrator session required | Check whether an IP address is allowlisted; render the result on the same page without mutation or audit event | CSRF token, `ip` (an address, not a CIDR) | `GET /api/{api_version}/server/{admin_path}/security/allowlist/check/{ip}` |
| `/server/{admin_path}/security/locked-accounts/{kind}/{id}/unlock` | POST | Form action | Administrator session required | CSRF-protected unlock action for the selected user or administrator | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/blocked-ips` | POST | Form action | Administrator session required | CSRF-protected manual IP block form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/blocked-ips/{ip}/delete` | POST | Form action | Administrator session required | CSRF-protected unblock action | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/blocked-ips/{ip}/extend` | POST | Form action | Administrator session required | CSRF-protected extension of a temporary IP block | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/blocked-ips/{ip}/permanent` | POST | Form action | Administrator session required | CSRF-protected conversion to a permanent IP block | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/blocked-ips/bulk` | POST | Form action | Administrator session required | CSRF-protected bulk unblock action | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/blocked-ips/expired/delete` | POST | Form action | Administrator session required | CSRF-protected purge of expired runtime blocks | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/security/token/regenerate` | POST | Form action | Administrator session required | CSRF-protected rotation reauthenticated with `current_password` for password sessions or `server_token` for operator-token sessions, plus `totp_code` when enabled; shows the replacement once and revokes operator-token sessions | current_password, server_token, totp_code | N/A |
| `/server/{admin_path}/notify` | GET | Page | Administrator session required | Four-tab administrator, security, abuse, and general contact-notification settings | N/A | N/A |
| `/server/{admin_path}/notify` | POST | Form action | Administrator session required | CSRF-protected contact email and webhook settings form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/notify/test` | POST | Form action | Administrator session required | Send a sample notification through configured transports for the selected role | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/web/robots` | POST | Form action | Administrator session required | CSRF-protected robots.txt form with allow and deny rules or reset | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/web/feeds` | POST | Form action | Administrator session required | CSRF-protected feed settings form with title and maximum item count | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/web/cors` | POST | Form action | Administrator session required | CSRF-protected CORS form with allow-all toggle and allowed origins | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/web/security` | POST | Form action | Administrator session required | CSRF-protected security.txt settings form | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/{admin_username}/profile/security/pgp` | POST | Form action | Administrator session required | URL-encoded, CSRF-protected form with the administrator's armored `public_key`; validates and saves the personal security-report key, then redirects to the profile; no API equivalent | public_key | N/A |
| `/server/{admin_path}/{admin_username}/profile/security/pgp/remove` | POST | Form action | Administrator session required | CSRF-protected form with no fields; removes the administrator's personal security-report key, then redirects to the profile; no API equivalent | CSRF token and action-specific fields | N/A |
| `/server/{admin_path}/{admin_username}/profile/security/sessions` | GET | Page | Administrator session required | List the signed-in administrator's own active sessions | N/A | N/A |

| `/.well-known/acme-challenge/{token}` | GET | Page | Public | Public discovery or site metadata resource at .well-known/acme-challenge/one-time token | N/A | N/A |
| `/.well-known/change-password` | GET | Page | Public | Public discovery or site metadata resource at .well-known/change-password | N/A | N/A |
| `/.well-known/llms.txt` | GET | Page | Public | Public discovery or site metadata resource at .well-known/llms.txt | N/A | N/A |
| `/assets/{name}` | GET | Static resource | Public | Serve a stored public web asset | N/A | N/A |
| `/cli/binaries/{filename}` | GET | Download | Public | Legacy public CLI binary attachment; bearer authentication is required only when `cli.binary_download.require_auth` is enabled | N/A | N/A |
| `/docs` | GET | Page | Public | Public page or resource for docs | N/A | N/A |
| `/favicon.ico` | GET | Page | Public | Public discovery or site metadata resource at favicon.ico | N/A | N/A |
| `/feed.xml` | GET | Page | Public | Public discovery or site metadata resource at feed.xml | N/A | N/A |
| `/llms.txt` | GET | Page | Public | Public discovery or site metadata resource at llms.txt | N/A | N/A |
| `/manifest.json` | GET | Page | Public | Public discovery or site metadata resource at manifest.json | N/A | N/A |
| `/notifications` | GET | Page | Public | Public page or resource for notifications | N/A | N/A |
| `/robots.txt` | GET | Page | Public | Public discovery or site metadata resource at robots.txt | N/A | N/A |
| `/rss.xml` | GET | Page | Public | Public discovery or site metadata resource at rss.xml | N/A | N/A |
| `/server/auth/ldap` | POST | Form action | Public | Authentication form or protocol action for server/auth/ldap | CSRF token and action-specific fields | N/A |
| `/server/auth/ldap` | GET | Page | Public | Enabled LDAP provider chooser linked from the shared login page | N/A | N/A |
| `/server/auth/oidc/{provider}` | GET | Page | Public | Start browser OIDC login for the enabled provider | N/A | N/A |
| `/server/auth/saml` | GET | Page | Public | Enabled SAML provider chooser linked from the shared login page; server-rendered links work without JavaScript | N/A | N/A |
| `/server/auth/saml/{provider}` | GET | Page | Public | Start browser SAML login for the enabled provider | N/A | N/A |
| `/server/auth/saml/{provider}/slo` | POST | Form action | Public | Authentication form or protocol action for server/auth/saml/identity provider/slo | CSRF token and action-specific fields | N/A |
| `/server/contact` | POST | Form action | Public | Administrator form action for server/contact | CSRF token and action-specific fields | N/A |
| `/server/docs/graphql/assets/*` | GET | Page | Public | Server page or resource for server/docs/graphql/assets/* | N/A | N/A |
| `/server/docs/graphql/ui` | GET | Page | Public | Server page or resource for server/docs/graphql/ui | N/A | N/A |
| `/server/docs/swagger/*` | GET | Page | Public | Server page or resource for server/docs/swagger/* | N/A | N/A |
| `/server/tracking.js` | GET | Page | Public | Server page or resource for server/tracking.js | N/A | N/A |
| `/sitemap.xml` | GET | Page | Public | Public discovery or site metadata resource at sitemap.xml | N/A | N/A |
| `/sitemap-{n}.xml` | GET | Page | Public | Split sitemap child files for URL sets larger than 50,000 entries | N/A | N/A |
| `/static/*` | GET | Static resource | Public | Public application static assets | N/A | N/A |
| `/static/css/runtime.css` | GET | Static resource | Public | Generated runtime stylesheet containing theme tokens | N/A | N/A |
| `/sw.js` | GET | Page | Public | Public page or resource for sw.js | N/A | N/A |
| `/users/dashboard` | GET | Page | Regular User session required | Signed-in user page or resource for users/dashboard | N/A | N/A |
| `/users/locations/new` | GET | Page | Regular User session required | Signed-in user page or resource for users/locations/new | N/A | N/A |
| `/users/locations/new` | POST | Form action | Regular User session required | Signed-in user form action for users/locations/new | CSRF token and action-specific fields | N/A |
| `/users/locations/{id}/edit` | GET | Page | Regular User session required | Signed-in user page or resource for users/locations/resource/edit | N/A | N/A |
| `/users/locations/{id}/edit` | POST | Form action | Regular User session required | Signed-in user form action for users/locations/resource/edit | CSRF token and action-specific fields | N/A |
| `/users/profile` | GET | Page | Regular User session required | Permanent redirect to the canonical profile page at `/users` | N/A | N/A |
| `/users/profile` | POST | Form action | Regular User session required | Signed-in user form action for users/profile | CSRF token and action-specific fields | N/A |
| `/users/profile/notifications` | POST | Form action | Regular User session required | Signed-in user form action for users/profile/notifications | CSRF token and action-specific fields | N/A |
| `/users/profile/password` | POST | Form action | Regular User session required | Signed-in user form action for users/profile/password | CSRF token and action-specific fields | N/A |
| `/users/security/sessions/{session_id}/revoke` | POST | Form action | Regular User session required | CSRF-protected form action; revokes one owned session and redirects with a result message | CSRF token and action-specific fields | N/A |
| `/users/security/2fa/disable` | POST | Form action | Regular User session required | Signed-in user form action for users/security/2fa/disable | CSRF token and action-specific fields | N/A |
| `/users/security/2fa/start` | POST | Form action | Regular User session required | Signed-in user form action for users/security/2fa/start | CSRF token and action-specific fields | N/A |
| `/users/security/2fa/verify` | POST | Form action | Regular User session required | Signed-in user form action for users/security/2fa/verify | CSRF token and action-specific fields | N/A |
| `/users/security/passkeys/registration/complete` | POST | Form action | Regular User session required | Signed-in user form action for users/security/passkeys/registration/complete | CSRF token and action-specific fields | N/A |
| `/users/security/passkeys/registration/start` | POST | Form action | Regular User session required | Signed-in user form action for users/security/passkeys/registration/start | CSRF token and action-specific fields | N/A |
| `/users/security/passkeys/{passkey_id}/revoke` | POST | Form action | Regular User session required | Signed-in user form action for users/security/passkeys/{passkey_id}/revoke | CSRF token and action-specific fields | N/A |
| `/users/tokens` | POST | Form action | Regular User session required | Signed-in user form action for users/tokens | CSRF token and action-specific fields | N/A |
| `/users/tokens/{token_id}/delete` | POST | Form action | Regular User session required | Signed-in user form action for users/tokens/{token_id}/delete | CSRF token and action-specific fields | N/A |
| `/users/tokens/{token_id}/rotate` | POST | Form action | Regular User session required | Signed-in user form action for users/tokens/{token_id}/rotate | CSRF token and action-specific fields | N/A |
| `/ws/notifications` | GET | Page | Public | Public page or resource for ws/notifications | N/A | N/A |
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
