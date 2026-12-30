package service

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/database"
)

// WeatherNotificationService handles weather-based notifications
type WeatherNotificationService struct {
	db             *database.Store
	weatherService *WeatherService
	deliverySystem *DeliverySystem
	templateEngine *TemplateEngine
}

// WeatherAlert represents a weather alert
type WeatherAlert struct {
	LocationID   int
	LocationName string
	AlertType    string
	Severity     string
	Message      string
	IssuedAt     time.Time
	ExpiresAt    *time.Time
	Coordinates  struct {
		Latitude  float64
		Longitude float64
	}
}

// NewWeatherNotificationService creates a new weather notification service
func NewWeatherNotificationService(db *database.Store, ws *WeatherService, ds *DeliverySystem, te *TemplateEngine) *WeatherNotificationService {
	return &WeatherNotificationService{
		db:             db,
		weatherService: ws,
		deliverySystem: ds,
		templateEngine: te,
	}
}

// usersDB returns the users.db handle this service was constructed with. Every
// table this service reads or writes (user_saved_locations, users,
// user_notification_channel_preferences, notification_subscriptions,
// user_weather_alert_history) is declared in database.UsersSchema, so the
// injected handle is the correct database for all of them. Rows queued for
// delivery are handed to DeliverySystem, which owns the server.db side.
// Fallback: when the injected handle is nil (unit tests, or construction
// before the global dual DB is wired) the process-global users handle is used
// instead, so a nil handle degrades to the previous behavior rather than
// panicking.
func (wns *WeatherNotificationService) usersDB() *database.Store {
	if wns.db != nil {
		return wns.db
	}
	return database.GetUsersStore()
}

// CheckWeatherAlerts checks all user locations for weather alerts
func (wns *WeatherNotificationService) CheckWeatherAlerts() error {
	// Get all locations with alerts enabled
	rows, err := database.QueryContext(context.Background(), wns.usersDB(), database.TimeoutBulk, `
		SELECT l.id, l.user_id, l.name, l.latitude, l.longitude
		FROM user_saved_locations l
		WHERE l.alerts_enabled = 1
	`)
	if err != nil {
		return fmt.Errorf("failed to query locations: %w", err)
	}
	type locationRecord struct {
		id, userID int
		name       string
		latitude   float64
		longitude  float64
	}
	locations := make([]locationRecord, 0)
	for rows.Next() {
		var location locationRecord
		if err := rows.Scan(&location.id, &location.userID, &location.name, &location.latitude, &location.longitude); err != nil {
			_ = rows.Close()
			return fmt.Errorf("failed to scan weather alert location: %w", err)
		}
		locations = append(locations, location)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("failed to read weather alert locations: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("failed to close weather alert locations: %w", err)
	}

	alertsFound := 0
	for _, location := range locations {

		// Get weather data for this location
		weatherData, err := wns.weatherService.GetCurrentWeather(location.latitude, location.longitude, "imperial")
		if err != nil {
			continue
		}

		// Check for severe weather conditions
		alerts := wns.detectSevereWeather(weatherData, location.name, location.latitude, location.longitude)
		for _, alert := range alerts {
			alert.LocationID = location.id

			// Check if we've already sent this alert recently (within 6 hours)
			if wns.hasRecentAlert(location.userID, location.id, alert.AlertType) {
				continue
			}

			// Send notification to user
			if err := wns.sendWeatherAlert(location.userID, alert); err != nil {
				fmt.Printf("Failed to send weather alert: %v\n", err)
			} else {
				alertsFound++
				// Record that we sent this alert
				wns.recordAlertSent(location.userID, location.id, alert.AlertType)
			}
		}
	}

	if alertsFound > 0 {
		fmt.Printf("%s Sent %d weather alerts\n", display.Emoji("✅", "[OK]"), alertsFound)
	}

	return nil
}

// detectSevereWeather analyzes weather data and returns alerts
func (wns *WeatherNotificationService) detectSevereWeather(weatherData *CurrentWeather, location string, lat, lon float64) []WeatherAlert {
	var alerts []WeatherAlert

	if weatherData == nil {
		return alerts
	}

	// Get current conditions
	temp := weatherData.Temperature
	windSpeed := weatherData.WindSpeed
	weatherCode := float64(weatherData.WeatherCode)
	precipitation := weatherData.Precipitation

	now := time.Now()

	// Extreme temperature alerts
	// >= 100°F / 38°C
	if temp >= 100 {
		alerts = append(alerts, WeatherAlert{
			LocationName: location,
			AlertType:    "Extreme Heat",
			Severity:     "high",
			Message:      fmt.Sprintf("Extreme heat warning: Temperature is %.0f°F. Take precautions to stay cool.", temp),
			IssuedAt:     now,
			Coordinates:  struct{ Latitude, Longitude float64 }{lat, lon},
		})
		// <= 0°F / -18°C
	} else if temp <= 0 {
		alerts = append(alerts, WeatherAlert{
			LocationName: location,
			AlertType:    "Extreme Cold",
			Severity:     "high",
			Message:      fmt.Sprintf("Extreme cold warning: Temperature is %.0f°F. Frostbite danger.", temp),
			IssuedAt:     now,
			Coordinates:  struct{ Latitude, Longitude float64 }{lat, lon},
		})
	}

	// High wind alerts
	// >= 40 mph / 64 km/h
	if windSpeed >= 40 {
		severity := "medium"
		if windSpeed >= 60 {
			severity = "high"
		}
		alerts = append(alerts, WeatherAlert{
			LocationName: location,
			AlertType:    "High Winds",
			Severity:     severity,
			Message:      fmt.Sprintf("High wind warning: Wind speed is %.0f mph. Secure loose objects.", windSpeed),
			IssuedAt:     now,
			Coordinates:  struct{ Latitude, Longitude float64 }{lat, lon},
		})
	}

	// Severe weather based on weather codes
	// 95-99: Thunderstorm
	if weatherCode >= 95 && weatherCode <= 99 {
		alerts = append(alerts, WeatherAlert{
			LocationName: location,
			AlertType:    "Thunderstorm",
			Severity:     "high",
			Message:      "Severe thunderstorm warning: Seek shelter immediately.",
			IssuedAt:     now,
			Coordinates:  struct{ Latitude, Longitude float64 }{lat, lon},
		})
	}

	// 71-77, 85-86: Heavy snow
	if (weatherCode >= 71 && weatherCode <= 77) || (weatherCode >= 85 && weatherCode <= 86) {
		alerts = append(alerts, WeatherAlert{
			LocationName: location,
			AlertType:    "Heavy Snow",
			Severity:     "medium",
			Message:      "Heavy snow warning: Travel may be hazardous.",
			IssuedAt:     now,
			Coordinates:  struct{ Latitude, Longitude float64 }{lat, lon},
		})
	}

	// Heavy precipitation
	// >= 1 inch per hour
	if precipitation >= 1.0 {
		alerts = append(alerts, WeatherAlert{
			LocationName: location,
			AlertType:    "Heavy Rain",
			Severity:     "medium",
			Message:      fmt.Sprintf("Heavy rain warning: %.1f inches per hour. Flooding possible.", precipitation),
			IssuedAt:     now,
			Coordinates:  struct{ Latitude, Longitude float64 }{lat, lon},
		})
	}

	return alerts
}

// sendWeatherAlert sends a weather alert notification to a user
func (wns *WeatherNotificationService) sendWeatherAlert(userID int, alert WeatherAlert) error {
	// Get user's enabled notification preferences
	rows, err := database.QueryContext(context.Background(), wns.usersDB(), database.TimeoutComplexSelect, `
		SELECT unp.channel_type
		FROM user_notification_channel_preferences unp
		JOIN notification_subscriptions ns ON ns.user_id = unp.user_id
		WHERE unp.user_id = ?
		  AND unp.enabled = 1
		  AND ns.subscription_type = 'weather_alerts'
		  AND ns.enabled = 1
		GROUP BY unp.channel_type
	`, userID)
	if err != nil {
		return fmt.Errorf("failed to get user preferences: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close weather alert preference rows: %v", err)
		}
	}()

	channelsSent := 0
	for rows.Next() {
		var channelType string
		if err := rows.Scan(&channelType); err != nil {
			continue
		}

		// Prepare template variables
		variables := map[string]interface{}{
			"Location":    alert.LocationName,
			"AlertType":   alert.AlertType,
			"Severity":    alert.Severity,
			"Message":     alert.Message,
			"IssuedAt":    alert.IssuedAt.Format("Jan 2, 2006 at 3:04 PM"),
			"Coordinates": fmt.Sprintf("%.4f, %.4f", alert.Coordinates.Latitude, alert.Coordinates.Longitude),
		}

		if alert.ExpiresAt != nil {
			variables["ExpiresAt"] = alert.ExpiresAt.Format("Jan 2, 2006 at 3:04 PM")
		}

		// Render template
		subject, body, err := wns.templateEngine.RenderTemplate(channelType, "weather_alert", variables)
		if err != nil {
			// Fallback to default template
			subject = fmt.Sprintf("⚠️ Weather Alert: %s", alert.AlertType)
			body = alert.Message
		}

		// Priority based on severity
		// normal
		priority := 2
		switch alert.Severity {
		case "high":
			// high
			priority = 3
		case "critical":
			// critical
			priority = 4
		}

		// Enqueue notification
		_, err = wns.deliverySystem.Enqueue(&userID, channelType, subject, body, priority, variables)
		if err != nil {
			fmt.Printf("Failed to enqueue notification for channel %s: %v\n", channelType, err)
		} else {
			channelsSent++
		}
	}

	if channelsSent > 0 {
		fmt.Printf("%s Weather alert sent to user %d via %d channels: %s - %s\n", display.Emoji("📢", "*"),
			userID, channelsSent, alert.LocationName, alert.AlertType)
	}

	return nil
}

// alertDedupWindow is how long a delivered weather alert of a given type
// suppresses another alert of the same type for the same saved location.
const alertDedupWindow = 6 * time.Hour

// hasRecentAlert checks if we've sent this alert type recently.
// The dedup window is evaluated in Go instead of with SQLite's
// datetime('now', '-6 hours'): sent_at can hold either the canonical UTC text
// CURRENT_TIMESTAMP emits or the driver's local-zone time.Time.String() layout,
// and datetime() returns NULL for the latter, which silently disabled dedup on
// every such row. Comparing in Go also keeps this query working on PostgreSQL
// and MySQL, where datetime('now', ...) does not exist.
func (wns *WeatherNotificationService) hasRecentAlert(userID, locationID int, alertType string) bool {
	rows, err := database.QueryContext(context.Background(), wns.usersDB(), database.TimeoutSimpleSelect, `
		SELECT sent_at
		FROM user_weather_alert_history
		WHERE user_id = ?
		  AND location_id = ?
		  AND alert_type = ?
		  AND sent_at IS NOT NULL
	`, userID, locationID, alertType)
	if err != nil {
		return false
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close weather alert history rows: %v", err)
		}
	}()

	cutoff := time.Now().Add(-alertDedupWindow)

	for rows.Next() {
		var storedSentAt interface{}
		if scanErr := rows.Scan(&storedSentAt); scanErr != nil {
			return false
		}

		if dbtime.IsAfter(storedSentAt, cutoff) {
			return true
		}
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return false
	}

	return false
}

// recordAlertSent records that we sent an alert.
// sent_at is bound as canonical UTC text rather than produced by SQLite's
// datetime('now') so the write works identically on every supported driver.
func (wns *WeatherNotificationService) recordAlertSent(userID, locationID int, alertType string) {
	_, _ = database.ExecContext(context.Background(), wns.usersDB(), database.TimeoutWrite, `
		INSERT INTO user_weather_alert_history (user_id, location_id, alert_type, sent_at)
		VALUES (?, ?, ?, ?)
	`, userID, locationID, alertType, dbtime.FormatSQLTimestamp(time.Now()))
}

// SendDailyForecast sends daily forecast to subscribed users
func (wns *WeatherNotificationService) SendDailyForecast() error {
	// Get all users subscribed to daily forecast
	rows, err := database.QueryContext(context.Background(), wns.usersDB(), database.TimeoutComplexSelect, `
		SELECT DISTINCT ns.user_id, l.id, l.name, l.latitude, l.longitude
		FROM notification_subscriptions ns
		JOIN user_saved_locations l ON l.user_id = ns.user_id
		WHERE ns.subscription_type = 'daily_forecast'
		  AND ns.enabled = 1
	`)
	if err != nil {
		return fmt.Errorf("failed to query subscriptions: %w", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close forecast subscription rows: %v", err)
		}
	}()

	forecastsSent := 0
	for rows.Next() {
		var userID, locationID int
		var name string
		var lat, lon float64

		if err := rows.Scan(&userID, &locationID, &name, &lat, &lon); err != nil {
			continue
		}

		// Get weather data
		weatherData, err := wns.weatherService.GetCurrentWeather(lat, lon, "imperial")
		if err != nil {
			continue
		}

		if err := wns.sendDailyForecast(userID, name, weatherData); err != nil {
			fmt.Printf("Failed to send daily forecast: %v\n", err)
		} else {
			forecastsSent++
		}
	}

	if forecastsSent > 0 {
		fmt.Printf("%s Sent %d daily forecasts\n", display.Emoji("✅", "[OK]"), forecastsSent)
	}

	return nil
}

// sendDailyForecast sends a daily forecast to a user
func (wns *WeatherNotificationService) sendDailyForecast(userID int, location string, weatherData *CurrentWeather) error {
	// Get user's enabled channels
	rows, err := database.QueryContext(context.Background(), wns.usersDB(), database.TimeoutSimpleSelect, `
		SELECT channel_type
		FROM user_notification_channel_preferences
		WHERE user_id = ? AND enabled = 1
	`, userID)
	if err != nil {
		return err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close daily forecast channel rows: %v", err)
		}
	}()

	condition := wns.weatherService.GetWeatherDescription(weatherData.WeatherCode)
	emoji := wns.weatherService.GetWeatherIcon(weatherData.WeatherCode, weatherData.IsDay == 1)

	variables := map[string]interface{}{
		"Location":    location,
		"Temperature": fmt.Sprintf("%.0f°F", weatherData.Temperature),
		"Condition":   condition,
		"Emoji":       emoji,
		"Date":        time.Now().Format("Monday, January 2"),
	}

	for rows.Next() {
		var channelType string
		if err := rows.Scan(&channelType); err != nil {
			continue
		}

		subject := fmt.Sprintf("🌤️ Daily Forecast for %s", location)
		body := fmt.Sprintf("%s %s - %.0f°F\n\n%s", emoji, condition, weatherData.Temperature, "Have a great day!")

		_, _ = wns.deliverySystem.Enqueue(&userID, channelType, subject, body, 1, variables)
	}

	return nil
}

// SendSystemHealthAlert sends system health alerts to admins
func (wns *WeatherNotificationService) SendSystemHealthAlert(component, message string, severity string) error {
	// Get all admin users
	rows, err := database.QueryContext(context.Background(), wns.usersDB(), database.TimeoutComplexSelect, `
		SELECT u.id
		FROM users u
		JOIN server_roles r ON r.id = u.role_id
		JOIN notification_subscriptions ns ON ns.user_id = u.id
		WHERE r.name = 'admin'
		  AND ns.subscription_type = 'system_notifications'
		  AND ns.enabled = 1
	`)
	if err != nil {
		return err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close system health subscriber rows: %v", err)
		}
	}()

	for rows.Next() {
		var userID int
		if err := rows.Scan(&userID); err != nil {
			continue
		}

		// Get admin's enabled channels
		channels, err := database.QueryContext(context.Background(), wns.usersDB(), database.TimeoutSimpleSelect, `
			SELECT channel_type
			FROM user_notification_channel_preferences
			WHERE user_id = ? AND enabled = 1
		`, userID)
		if err != nil {
			continue
		}
		defer func() {
			if err := channels.Close(); err != nil {
				log.Printf("WARNING: failed to close system health channel rows: %v", err)
			}
		}()

		for channels.Next() {
			var channelType string
			if err := channels.Scan(&channelType); err != nil {
				continue
			}

			variables := map[string]interface{}{
				"Component": component,
				"Message":   message,
				"Priority":  severity,
				"Time":      time.Now().Format("2006-01-02 15:04:05"),
			}

			priority := 2
			switch severity {
			case "critical":
				priority = 4
			case "high":
				priority = 3
			}

			subject := fmt.Sprintf("[%s] System Alert: %s", severity, component)
			body := message

			_, _ = wns.deliverySystem.Enqueue(&userID, channelType, subject, body, priority, variables)
		}
		if err := channels.Close(); err != nil {
			return fmt.Errorf("close weather alert channels: %w", err)
		}
	}

	return nil
}
