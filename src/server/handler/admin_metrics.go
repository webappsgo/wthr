package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"

	"github.com/webappsgo/wthr/src/config"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// tokenMask is what a configured metrics bearer token looks like over the admin
// API. Submitting the mask back leaves the stored token untouched.
const tokenMask = "xxxxx"

// AdminMetricsHandler exposes the PART 21 metrics settings to the admin panel
// and reports on the metric families the process actually registered. The
// metric set itself is defined in code, so this surface configures and
// inspects it rather than creating or deleting metrics.
type AdminMetricsHandler struct {
	gatherer prometheus.Gatherer
	exposer  http.Handler
}

// NewAdminMetricsHandler builds the admin metrics handler around the registry
// the application collects into.
func NewAdminMetricsHandler(gatherer prometheus.Gatherer) *AdminMetricsHandler {
	if gatherer == nil {
		gatherer = prometheus.DefaultGatherer
	}

	return &AdminMetricsHandler{
		gatherer: gatherer,
		exposer: promhttp.HandlerFor(gatherer, promhttp.HandlerOpts{
			EnableOpenMetrics: true,
		}),
	}
}

// AdminMetricsSettings is the admin-facing view of server.metrics. Bearer
// tokens are masked on read and preserved when the mask is submitted back.
type AdminMetricsSettings = serverroute.AdminMetricsSettings

// AdminMetricFamily describes one registered metric family for the admin panel.
type AdminMetricFamily = serverroute.AdminMetricFamily

// GetMetricsSettings returns the live metrics configuration with tokens masked.
func (h *AdminMetricsHandler) GetMetricsSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}

	view := adminMetricsSettingsFrom(cfg.Server.Metrics)
	if err := addMetricsTokenSettings(&view, cfg.Server.Metrics.Auth.Tokens); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}
	if err := addLokiSecretSettings(&view); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}
	RespondData(w, r, view)
}

// UpdateMetricsSettings validates and persists the metrics configuration.
func (h *AdminMetricsHandler) UpdateMetricsSettings(w http.ResponseWriter, r *http.Request) {
	var submitted AdminMetricsSettings

	if err := json.NewDecoder(r.Body).Decode(&submitted); err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.admins.invalid_request_body"))
		return
	}

	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}

	next := cfg.Server.Metrics
	next.Enabled = submitted.Enabled
	next.Root.Enabled = submitted.RootAliasEnabled
	next.Auth.AllowUnauthenticated = submitted.AllowUnauthenticated
	next.IncludeSystem = submitted.IncludeSystem
	next.IncludeRuntime = submitted.IncludeRuntime
	next.Loki.MaxEntries = submitted.LokiMaxEntries
	next.Loki.MaxAge = strings.TrimSpace(submitted.LokiMaxAge)
	next.Loki.Enabled = submitted.LokiPushEnabled
	next.Loki.Debug = submitted.LokiDebug
	next.Loki.URL = strings.TrimSpace(submitted.LokiURL)
	next.Loki.Tenant = strings.TrimSpace(submitted.LokiTenant)
	next.Loki.Environment = strings.TrimSpace(submitted.LokiEnvironment)

	if len(submitted.DurationBuckets) > 0 {
		next.DurationBuckets = submitted.DurationBuckets
	}
	if len(submitted.SizeBuckets) > 0 {
		next.SizeBuckets = submitted.SizeBuckets
	}

	storedTokens, err := readMetricsTokens(cfg.Server.Metrics.Auth.Tokens)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}
	next.Auth.Tokens = mergeMetricsTokens(storedTokens, submitted.Tokens)
	if next.Loki.Enabled {
		if err := util.ValidateLokiPushURL(next.Loki.URL); err != nil {
			BadRequest(w, r, Translate(r, "errors.validation_failed"))
			return
		}
	}
	secrets, err := mergeLokiSecretSettings(submitted)
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.validation_failed"))
		return
	}
	for service, key := range map[string]string{
		MetricServicePrometheus: "metrics.prometheus.token",
		MetricServiceGrafana:    "metrics.grafana.token",
		MetricServiceLoki:       "metrics.loki.token.pull",
	} {
		secrets[key] = next.Auth.Tokens[service]
	}
	if err := util.ValidateLokiCredentials(secrets["metrics.loki.token.push"], secrets["metrics.loki.username"], secrets["metrics.loki.password"]); err != nil {
		BadRequest(w, r, Translate(r, "errors.validation_failed"))
		return
	}

	if errs := config.UpdateMetricsConfig(next); len(errs) > 0 {
		BadRequest(w, r, errs[0].Message)
		return
	}
	for key, value := range secrets {
		if value == "" {
			if err := config.DeleteSetting(key); err != nil {
				InternalError(w, r, Translate(r, "admin.common.settings_save_error"))
				return
			}
		} else if err := config.WriteSetting(key, value); err != nil {
			InternalError(w, r, Translate(r, "admin.common.settings_save_error"))
			return
		}
	}
	if err := util.ReconfigureProcessLoki(); err != nil {
		InternalError(w, r, Translate(r, "admin.common.settings_save_error"))
		return
	}
	view := adminMetricsSettingsFrom(next)
	if err := addMetricsTokenSettings(&view, next.Auth.Tokens); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}
	if err := addLokiSecretSettings(&view); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}

	RespondData(w, r, serverroute.AdminMetricsSettingsUpdateResponse{
		Message:  Translate(r, "success.admin.metrics.metrics_configuration_updated_successfully"),
		Settings: view,
	})
}

func readMetricsTokens(fallback map[string]string) (map[string]string, error) {
	tokens := make(map[string]string, 3)
	for service, token := range fallback {
		tokens[service] = token
	}
	for service, key := range map[string]string{
		MetricServicePrometheus: "metrics.prometheus.token",
		MetricServiceGrafana:    "metrics.grafana.token",
		MetricServiceLoki:       "metrics.loki.token.pull",
	} {
		value, _, err := config.ReadSetting(key)
		if err != nil {
			return nil, err
		}
		if token, ok := value.(string); ok && token != "" {
			tokens[service] = token
		}
	}
	return tokens, nil
}

func addMetricsTokenSettings(view *AdminMetricsSettings, fallback map[string]string) error {
	tokens, err := readMetricsTokens(fallback)
	if err != nil {
		return err
	}
	for service, token := range tokens {
		if token != "" {
			view.Tokens[service] = tokenMask
		}
	}
	return nil
}

func addLokiSecretSettings(view *AdminMetricsSettings) error {
	for key, target := range map[string]*string{
		"metrics.loki.token.push": &view.LokiTokenPush,
		"metrics.loki.username":   &view.LokiUsername,
		"metrics.loki.password":   &view.LokiPassword,
	} {
		value, _, err := config.ReadSetting(key)
		if err != nil {
			return err
		}
		if text, ok := value.(string); ok && text != "" {
			*target = tokenMask
		}
	}
	return nil
}

func mergeLokiSecretSettings(submitted AdminMetricsSettings) (map[string]string, error) {
	result := make(map[string]string, 3)
	for key, value := range map[string]string{
		"metrics.loki.token.push": submitted.LokiTokenPush,
		"metrics.loki.username":   submitted.LokiUsername,
		"metrics.loki.password":   submitted.LokiPassword,
	} {
		if strings.TrimSpace(value) == tokenMask {
			stored, _, err := config.ReadSetting(key)
			if err != nil {
				return nil, err
			}
			result[key], _ = stored.(string)
		} else {
			result[key] = strings.TrimSpace(value)
		}
	}
	if (result["metrics.loki.username"] == "") != (result["metrics.loki.password"] == "") {
		return nil, fmt.Errorf("loki basic authentication requires both username and password")
	}
	return result, nil
}

// GetMetricsStats reports how much the registry currently holds.
func (h *AdminMetricsHandler) GetMetricsStats(w http.ResponseWriter, r *http.Request) {
	families, err := h.gatherer.Gather()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.metrics.failed_to_read_metrics"))
		return
	}

	series := 0
	byType := make(map[string]int)
	for _, family := range families {
		series += len(family.GetMetric())
		byType[metricTypeName(family.GetType())]++
	}

	RespondData(w, r, serverroute.AdminMetricsStatsResponse{Families: len(families), Series: series, ByType: byType})
}

// ListRegisteredMetrics lists every metric family the process exports.
func (h *AdminMetricsHandler) ListRegisteredMetrics(w http.ResponseWriter, r *http.Request) {
	families, err := h.gatherer.Gather()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.metrics.failed_to_read_metrics"))
		return
	}

	listed := make([]AdminMetricFamily, 0, len(families))
	for _, family := range families {
		listed = append(listed, AdminMetricFamily{
			Name:   family.GetName(),
			Type:   metricTypeName(family.GetType()),
			Help:   family.GetHelp(),
			Series: len(family.GetMetric()),
		})
	}

	sort.Slice(listed, func(i, j int) bool { return listed[i].Name < listed[j].Name })

	RespondData(w, r, serverroute.AdminMetricsListResponse{Metrics: listed})
}

// ExportMetrics writes the live registry in the requested format. Prometheus
// text is the default; openmetrics and json are opt-in via ?format=.
func (h *AdminMetricsHandler) ExportMetrics(w http.ResponseWriter, r *http.Request) {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format"))) {
	case "json":
		h.exportJSON(w, r)
	case "openmetrics":
		// promhttp emits OpenMetrics when the client negotiates it
		r.Header.Set("Accept", "application/openmetrics-text; version=1.0.0; charset=utf-8")
		h.exposer.ServeHTTP(w, r)
	default:
		r.Header.Set("Accept", "text/plain; version=0.0.4; charset=utf-8")
		h.exposer.ServeHTTP(w, r)
	}
}

// exportJSON renders the gathered families as JSON for admin tooling that does
// not parse the Prometheus text format.
func (h *AdminMetricsHandler) exportJSON(w http.ResponseWriter, r *http.Request) {
	families, err := h.gatherer.Gather()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.metrics.failed_to_read_metrics"))
		return
	}

	exported := make(serverroute.AdminMetricsExportResponse, len(families))
	for _, family := range families {
		values := make([]serverroute.AdminMetricsExportSample, 0, len(family.GetMetric()))
		for _, metric := range family.GetMetric() {
			labels := make(map[string]string, len(metric.GetLabel()))
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}

			values = append(values, serverroute.AdminMetricsExportSample{Labels: labels, Value: metricValue(family.GetType(), metric)})
		}

		exported[family.GetName()] = serverroute.AdminMetricsExportFamily{Type: metricTypeName(family.GetType()), Help: family.GetHelp(), Values: values}
	}

	RespondData(w, r, exported)
}

// adminMetricsSettingsFrom converts stored config into the admin view, masking
// every configured bearer token.
func adminMetricsSettingsFrom(settings config.MetricsConfig) AdminMetricsSettings {
	tokens := make(map[string]string, len(settings.Auth.Tokens))
	for _, service := range []string{MetricServicePrometheus, MetricServiceGrafana, MetricServiceLoki} {
		if settings.Auth.Tokens[service] != "" {
			tokens[service] = tokenMask
			continue
		}
		tokens[service] = ""
	}

	return AdminMetricsSettings{
		Enabled:              settings.Enabled,
		RootAliasEnabled:     settings.Root.Enabled,
		AllowUnauthenticated: settings.Auth.AllowUnauthenticated,
		Tokens:               tokens,
		IncludeSystem:        settings.IncludeSystem,
		IncludeRuntime:       settings.IncludeRuntime,
		LokiMaxEntries:       settings.Loki.MaxEntries,
		LokiMaxAge:           settings.Loki.MaxAge,
		LokiPushEnabled:      settings.Loki.Enabled,
		LokiDebug:            settings.Loki.Debug,
		LokiURL:              settings.Loki.URL,
		LokiTenant:           settings.Loki.Tenant,
		LokiEnvironment:      settings.Loki.Environment,
		DurationBuckets:      settings.DurationBuckets,
		SizeBuckets:          settings.SizeBuckets,
	}
}

// mergeMetricsTokens keeps each stored token when its form field is blank or masked.
func mergeMetricsTokens(stored, submitted map[string]string) map[string]string {
	merged := make(map[string]string, 3)
	for _, service := range []string{MetricServicePrometheus, MetricServiceGrafana, MetricServiceLoki} {
		value, present := submitted[service]
		if !present || strings.TrimSpace(value) == "" || strings.TrimSpace(value) == tokenMask {
			merged[service] = stored[service]
			continue
		}
		merged[service] = strings.TrimSpace(value)
	}

	return merged
}

// metricTypeName maps the protobuf metric type onto the Prometheus type name.
func metricTypeName(metricType dto.MetricType) string {
	switch metricType {
	case dto.MetricType_COUNTER:
		return "counter"
	case dto.MetricType_GAUGE:
		return "gauge"
	case dto.MetricType_HISTOGRAM:
		return "histogram"
	case dto.MetricType_SUMMARY:
		return "summary"
	case dto.MetricType_UNTYPED:
		return "untyped"
	default:
		return "unknown"
	}
}

// metricValue extracts the scalar an admin cares about for one series: the
// sample value for counters and gauges, the observation count otherwise.
func metricValue(metricType dto.MetricType, metric *dto.Metric) float64 {
	switch metricType {
	case dto.MetricType_COUNTER:
		return metric.GetCounter().GetValue()
	case dto.MetricType_GAUGE:
		return metric.GetGauge().GetValue()
	case dto.MetricType_HISTOGRAM:
		return float64(metric.GetHistogram().GetSampleCount())
	case dto.MetricType_SUMMARY:
		return float64(metric.GetSummary().GetSampleCount())
	default:
		return metric.GetUntyped().GetValue()
	}
}
