package scheduler

import (
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/server/service"
)

// DataSourceRefresher holds references to all data sources that need periodic updates
type DataSourceRefresher struct {
	locationEnhancer *service.LocationEnhancer
	zipcodeService   *service.ZipcodeService
	airportService   *service.AirportService
	geoipService     *service.GeoIPService
}

// NewDataSourceRefresher creates a new data source refresher
func NewDataSourceRefresher(
	locationEnhancer *service.LocationEnhancer,
	zipcodeService *service.ZipcodeService,
	airportService *service.AirportService,
	geoipService *service.GeoIPService,
) *DataSourceRefresher {
	return &DataSourceRefresher{
		locationEnhancer: locationEnhancer,
		zipcodeService:   zipcodeService,
		airportService:   airportService,
		geoipService:     geoipService,
	}
}

// RefreshAllDataSources refreshes all location data sources
func (dsr *DataSourceRefresher) RefreshAllDataSources() error {
	schedulerLogf("DEBUG: Starting data source refresh...")
	startTime := time.Now()

	errors := make([]error, 0)

	// Refresh countries and cities (location enhancer)
	if err := dsr.locationEnhancer.Reload(); err != nil {
		schedulerLogf("ERROR: Failed to refresh countries/cities: %v", err)
		errors = append(errors, fmt.Errorf("countries/cities: %w", err))
	}

	// Refresh zipcodes
	if err := dsr.zipcodeService.Reload(); err != nil {
		schedulerLogf("ERROR: Failed to refresh zipcodes: %v", err)
		errors = append(errors, fmt.Errorf("zipcodes: %w", err))
	}

	// Refresh airports
	if err := dsr.airportService.Reload(); err != nil {
		schedulerLogf("ERROR: Failed to refresh airports: %v", err)
		errors = append(errors, fmt.Errorf("airports: %w", err))
	}

	// Refresh GeoIP database
	if err := dsr.geoipService.Reload(); err != nil {
		schedulerLogf("ERROR: Failed to refresh GeoIP: %v", err)
		errors = append(errors, fmt.Errorf("geoip: %w", err))
	}

	elapsed := time.Since(startTime)

	if len(errors) > 0 {
		schedulerLogf("WARNING: Data source refresh completed with %d error(s) in %.2f seconds", len(errors), elapsed.Seconds())
		return fmt.Errorf("refresh completed with errors: %v", errors)
	}

	schedulerLogf("DEBUG: All data sources refreshed successfully in %.2f seconds", elapsed.Seconds())
	return nil
}

// CalculateNextRunTime calculates the next occurrence of the specified time (HH:MM format)
func CalculateNextRunTime(targetTime string) time.Duration {
	now := time.Now()

	// Parse target time (format: "HH:MM")
	var hour, minute int
	if _, err := fmt.Sscanf(targetTime, "%d:%d", &hour, &minute); err != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0
	}

	// Create target time for today
	target := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())

	// If target time has already passed today, schedule for tomorrow
	if target.Before(now) {
		target = target.Add(24 * time.Hour)
	}

	duration := target.Sub(now)
	return duration
}

// ScheduleDataSourceRefresh registers the refresh with the built-in scheduler.
func (s *Scheduler) ScheduleDataSourceRefresh(refresher *DataSourceRefresher, targetTime string) error {
	schedule, err := dailyCronFromClockTime(targetTime)
	if err != nil {
		return err
	}
	if err := s.AddTask("data_source_refresh", schedule, refresher.RefreshAllDataSources); err != nil {
		return fmt.Errorf("register data source refresh task: %w", err)
	}
	schedulerLogf("DEBUG: Data source refresh scheduled for %s", targetTime)
	return nil
}
