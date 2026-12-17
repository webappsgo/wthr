package handler

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// NotificationMetricsHandler handles notification metrics API endpoints
type NotificationMetricsHandler struct {
	metrics *service.NotificationMetrics
}

// NewNotificationMetricsHandler creates a new notification metrics handler
func NewNotificationMetricsHandler(metrics *service.NotificationMetrics) *NotificationMetricsHandler {
	return &NotificationMetricsHandler{
		metrics: metrics,
	}
}

// GetSummary returns overall notification system metrics
// GET /api/admin/metrics/notifications/summary
func (h *NotificationMetricsHandler) GetSummary(w http.ResponseWriter, r *http.Request) {
	summary, err := h.metrics.GetSummary()
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "load notification metrics summary", err)
		return
	}

	RespondData(w, r, serverroute.AdminNotificationMetricsSummaryResponse{
		TotalNotifications: summary.TotalNotifications,
		ByState:            summary.ByState,
		ByChannel:          summary.ByChannel,
		ByPriority:         summary.ByPriority,
		QueueDepth:         summary.QueueDepth,
		AvgDeliveryTime:    summary.AvgDeliveryTime,
		DeliveryRate:       summary.DeliveryRate,
		ErrorRate:          summary.ErrorRate,
		Last24Hours:        notificationMetricsTimePeriod(summary.Last24Hours),
		Last7Days:          notificationMetricsTimePeriod(summary.Last7Days),
	})
}

// GetChannelMetrics returns metrics for a specific channel
// GET /api/admin/metrics/notifications/channels/{type}
func (h *NotificationMetricsHandler) GetChannelMetrics(w http.ResponseWriter, r *http.Request) {
	channelType := chi.URLParam(r, "type")

	metrics, err := h.metrics.GetChannelMetrics(channelType)
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "load notification channel metrics", err)
		return
	}

	RespondData(w, r, serverroute.AdminNotificationChannelMetricsResponse{
		ChannelType: metrics.ChannelType,
		Total:       metrics.Total, Delivered: metrics.Delivered, Failed: metrics.Failed, Pending: metrics.Pending,
		DeliveryRate: metrics.DeliveryRate, AvgDeliveryTime: metrics.AvgDeliveryTime,
	})
}

// GetRecentErrors returns recent notification errors
// GET /api/admin/metrics/notifications/errors
func (h *NotificationMetricsHandler) GetRecentErrors(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 500 {
			limit = l
		}
	}

	errors, err := h.metrics.GetRecentErrors(limit)
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "load recent notification errors", err)
		return
	}

	response := serverroute.AdminNotificationMetricsErrorsResponse{Errors: make([]serverroute.AdminNotificationMetricError, 0, len(errors)), Count: len(errors)}
	for _, item := range errors {
		response.Errors = append(response.Errors, serverroute.AdminNotificationMetricError{
			ID: int(item["id"].(int)), ChannelType: item["channel_type"].(string), Subject: item["subject"].(string),
			Error: item["error"].(string), RetryCount: item["retry_count"].(int), CreatedAt: item["created_at"].(string),
		})
	}
	RespondData(w, r, response)
}

// GetHealthStatus returns the health status of the notification system
// GET /api/admin/metrics/notifications/health
func (h *NotificationMetricsHandler) GetHealthStatus(w http.ResponseWriter, r *http.Request) {
	status := h.metrics.GetHealthStatus()
	response := serverroute.AdminNotificationMetricsHealthResponse{
		Healthy: status["healthy"].(bool), Timestamp: status["timestamp"].(string),
		QueueDepth: status["queue_depth"].(int64), StuckNotifications: status["stuck_notifications"].(int64),
	}
	response.QueueDepthError, _ = status["queue_depth_error"].(string)
	response.Warning, _ = status["warning"].(string)
	response.RecentErrorRate, _ = status["recent_error_rate"].(string)
	RespondData(w, r, response)
}

func notificationMetricsTimePeriod(period *service.TimePeriodMetrics) *serverroute.NotificationMetricsTimePeriod {
	if period == nil {
		return nil
	}
	return &serverroute.NotificationMetricsTimePeriod{
		Total: period.Total, Delivered: period.Delivered, Failed: period.Failed, Pending: period.Pending, ByChannel: period.ByChannel,
	}
}
