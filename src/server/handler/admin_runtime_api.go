package handler

import (
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/health"
	"github.com/webappsgo/wthr/src/server/metric"
	"github.com/webappsgo/wthr/src/server/model"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

var adminRequestSample struct {
	sync.Mutex
	total uint64
	at    time.Time
}

func buildAdminRuntimeStatusResponse() serverroute.AdminServerStatusResponse {
	started := GetInitStatus().Started
	now := time.Now().UTC()
	if started.IsZero() {
		started = now
	}
	checks := health.Results()
	responseChecks := make([]serverroute.AdminServerStatusCheck, 0, len(checks))
	for _, check := range checks {
		responseChecks = append(responseChecks, serverroute.AdminServerStatusCheck{Status: string(check.Status), Code: check.Key})
	}
	unhealthy, degraded := health.Worst()
	healthStatus := "ok"
	if degraded {
		healthStatus = "degraded"
	}
	if unhealthy {
		healthStatus = "error"
	}

	return serverroute.AdminServerStatusResponse{
		Version: readVersion(), StartedAt: started.UTC().Format(time.RFC3339),
		UptimeSeconds: int64(now.Sub(started).Seconds()), Health: healthStatus, Checks: responseChecks,
	}
}

func AdminServerStats(db *database.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		RespondData(w, r, buildAdminRuntimeStatsResponse(db, time.Now().UTC()))
	}
}

func buildAdminRuntimeStatsResponse(db *database.Store, now time.Time) serverroute.AdminServerStatsResponse {
	requestsTotal, requestsPerSecond := sampleAdminRequestRate(now)
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	var databaseConnections *int64
	if db != nil {
		connections := int64(db.Stats().OpenConnections)
		databaseConnections = &connections
	}
	var users *int64
	if config.IsMultiUserEnabled() {
		if store := database.GetUsersStore(); store != nil {
			count, err := (&model.UserModel{Store: store}).CountUsers()
			if err == nil {
				value := int64(count)
				users = &value
			}
		}
	}

	return serverroute.AdminServerStatsResponse{
		IntervalTimestamp: now.Format(time.RFC3339), RequestsTotal: requestsTotal,
		RequestsPerSecond: requestsPerSecond, ActiveRequests: adminActiveRequestCount(),
		Goroutines: runtime.NumGoroutine(), MemoryBytes: memory.Alloc,
		DatabaseConnections: databaseConnections, Users: users,
	}
}

func sampleAdminRequestRate(now time.Time) (*uint64, *float64) {
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		return nil, nil
	}
	var total uint64
	for _, family := range families {
		if family.GetName() != "wthr_http_requests_total" {
			continue
		}
		for _, sample := range family.GetMetric() {
			total += uint64(sample.GetCounter().GetValue())
		}
	}
	totalValue := total
	adminRequestSample.Lock()
	defer adminRequestSample.Unlock()
	var rate *float64
	if !adminRequestSample.at.IsZero() && now.After(adminRequestSample.at) && total >= adminRequestSample.total {
		value := float64(total-adminRequestSample.total) / now.Sub(adminRequestSample.at).Seconds()
		rate = &value
	}
	adminRequestSample.total = total
	adminRequestSample.at = now
	return &totalValue, rate
}

func adminActiveRequestCount() float64 {
	var sample dto.Metric
	if err := metric.HTTPActiveRequests.Write(&sample); err != nil {
		return 0
	}
	return sample.GetGauge().GetValue()
}
