package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// SevereWeatherHandler handles severe weather tracking requests
type SevereWeatherHandler struct {
	severeWeatherService *service.SevereWeatherService
	locationEnhancer     *service.LocationEnhancer
	weatherService       *service.WeatherService
}

// NewSevereWeatherHandler creates a new severe weather handler
func NewSevereWeatherHandler(severeWeatherService *service.SevereWeatherService, locationEnhancer *service.LocationEnhancer, weatherService *service.WeatherService) *SevereWeatherHandler {
	return &SevereWeatherHandler{
		severeWeatherService: severeWeatherService,
		locationEnhancer:     locationEnhancer,
		weatherService:       weatherService,
	}
}

// GetSevereWeatherData returns severe weather data for non-HTTP callers such as GraphQL.
func (h *SevereWeatherHandler) GetSevereWeatherData(location string) (*service.SevereWeatherData, error) {
	if h == nil || h.severeWeatherService == nil {
		return nil, fmt.Errorf("severe weather service not initialized")
	}

	location = strings.TrimSpace(location)
	if location == "" {
		return h.severeWeatherService.GetSevereWeather(0, 0)
	}

	if h.weatherService == nil {
		return nil, fmt.Errorf("weather service not initialized")
	}

	coords, err := h.weatherService.ParseAndResolveLocation(location, "")
	if err != nil {
		return nil, err
	}

	return h.severeWeatherService.GetSevereWeather(coords.Latitude, coords.Longitude)
}

// HandleSevereWeatherRequest handles severe weather page requests
func (h *SevereWeatherHandler) HandleSevereWeatherRequest(w http.ResponseWriter, r *http.Request) {
	// Get location from path parameter or query
	// AI.md: Strip leading/trailing whitespace from all user inputs
	locationParam := strings.TrimSpace(chi.URLParam(r, "location"))
	if locationParam == "" {
		locationParam = strings.TrimSpace(r.URL.Query().Get("location"))
	}

	// Get distance filter from query parameter (default 50 miles)
	distanceParam := strings.TrimSpace(r.URL.Query().Get("distance"))
	// default
	distance := 50.0
	if distanceParam != "" {
		if d, err := strconv.ParseFloat(distanceParam, 64); err == nil {
			distance = d
		}
	}

	// Parse coordinates from location or get from persistent storage
	var latitude, longitude float64
	var locationName string
	var locationCoords *service.Coordinates

	if locationParam != "" {
		// Try to parse as coordinates first
		lat, lon, err := util.ParseCoordinates(locationParam)
		if err == nil {
			latitude = lat
			longitude = lon
			locationName = fmt.Sprintf("%.4f, %.4f", latitude, longitude)
		} else {
			// Geocode the location using weather service (proper resolution)
			clientIP := util.TrustedGetClientIP(r)
			coords, err := h.weatherService.ParseAndResolveLocation(locationParam, clientIP, r.Context())
			if err == nil {
				locationCoords = coords
				latitude = coords.Latitude
				longitude = coords.Longitude
				locationName = coords.ShortName
				if locationName == "" {
					locationName = coords.Name
				}
			}
		}
	} else if latitude == 0 && longitude == 0 {
		// Only check cookies if NO location was explicitly provided in URL
		if latCookie, err := r.Cookie("user_lat"); err == nil {
			if lat, err := strconv.ParseFloat(latCookie.Value, 64); err == nil {
				latitude = lat
			}
		}
		if lonCookie, err := r.Cookie("user_lon"); err == nil {
			if lon, err := strconv.ParseFloat(lonCookie.Value, 64); err == nil {
				longitude = lon
			}
		}
		if nameCookie, err := r.Cookie("user_location_name"); err == nil {
			locationName = nameCookie.Value
			// Re-resolve the location to get full data
			clientIP := util.TrustedGetClientIP(r)
			coords, err := h.weatherService.ParseAndResolveLocation(locationName, clientIP, r.Context())
			if err == nil {
				locationCoords = coords
			}
		}
	}

	// If still no location, use IP-based geolocation as fallback
	if latitude == 0 && longitude == 0 {
		clientIP := util.TrustedGetClientIP(r)
		coords, err := h.weatherService.GetCoordinatesFromIP(clientIP, r.Context())
		if err == nil {
			locationCoords = coords
			enhanced := h.locationEnhancer.EnhanceLocation(coords)
			latitude = enhanced.Latitude
			longitude = enhanced.Longitude
			locationName = enhanced.ShortName
			if locationName == "" {
				locationName = enhanced.Name
			}
		}
	}

	// Fetch severe weather data with distance filter
	data, err := h.severeWeatherService.GetSevereWeatherWithDistanceContext(r.Context(), latitude, longitude, distance)
	if err != nil {
		// AI.md requirements/11: log the internal error but never return err.Error()
		// to the client; the negotiation helpers pick the right format.
		log.Printf("ERROR: HandleSevereWeatherRequest: failed to fetch severe weather data: %v", err)
		NegotiateErrorResponse(w, r, http.StatusInternalServerError, "page/severe_weather.tmpl", ErrInternal,
			Translate(r, "errors.severe_weather_fetch_failed"),
			PublicTemplateData(r, map[string]interface{}{
				"Title":        Translate(r, "severe.weather_heading"),
				"page":         "severe-weather",
				"Error":        Translate(r, "errors.severe_weather_fetch_failed"),
				"LocationName": locationName,
				"HostInfo":     util.GetHostInfo(r),
			}))
		return
	}

	// Save location to cookies for persistence across navigation
	if latitude != 0 && longitude != 0 && locationName != "" {
		middleware.SaveLocationCookies(w, r, latitude, longitude, locationName)
	}

	// Type filter is an allow-list; anything else behaves as "all"
	typeFilter := strings.TrimSpace(r.URL.Query().Get("type"))
	switch typeFilter {
	case "hurricanes":
		data.TornadoWarnings, data.SevereStorms, data.WinterStorms, data.FloodWarnings, data.OtherAlerts = nil, nil, nil, nil, nil
	case "tornadoes":
		data.Hurricanes, data.SevereStorms, data.WinterStorms, data.FloodWarnings, data.OtherAlerts = nil, nil, nil, nil, nil
	case "storms":
		data.Hurricanes, data.TornadoWarnings, data.WinterStorms, data.FloodWarnings, data.OtherAlerts = nil, nil, nil, nil, nil
	case "winter":
		data.Hurricanes, data.TornadoWarnings, data.SevereStorms, data.FloodWarnings, data.OtherAlerts = nil, nil, nil, nil, nil
	case "floods":
		data.Hurricanes, data.TornadoWarnings, data.SevereStorms, data.WinterStorms, data.OtherAlerts = nil, nil, nil, nil, nil
	default:
		typeFilter = "all"
	}

	// Calculate totals
	totalAlerts := len(data.TornadoWarnings) + len(data.SevereStorms) + len(data.WinterStorms) + len(data.FloodWarnings) + len(data.OtherAlerts)
	totalStorms := len(data.Hurricanes)

	// Build the template data first so the shared PART 14 negotiation helper
	// can write the response in a single place for every accepted format.
	hostInfo := util.GetHostInfo(r)

	// Create Location object for uniform display
	var locationData interface{}
	if latitude != 0 || longitude != 0 {
		// Use the full locationCoords if available, otherwise create minimal coords
		var enhanced *service.Coordinates
		if locationCoords != nil {
			enhanced = locationCoords
		} else {
			// Create minimal coords and enhance
			coords := &service.Coordinates{
				Latitude:  latitude,
				Longitude: longitude,
				Name:      locationName,
				ShortName: locationName,
			}
			enhanced = h.locationEnhancer.EnhanceLocation(coords)
		}

		// Format population with commas
		popFormatted := ""
		if enhanced.Population > 0 {
			popFormatted = formatPopulation(enhanced.Population)
		}

		locationData = map[string]interface{}{
			"Location": map[string]interface{}{
				"Name":                enhanced.FullName,
				"ShortName":           enhanced.ShortName,
				"NameEncoded":         strings.ReplaceAll(enhanced.ShortName, " ", "+"),
				"Country":             enhanced.Country,
				"CountryCode":         enhanced.CountryCode,
				"Latitude":            latitude,
				"Longitude":           longitude,
				"Timezone":            enhanced.Timezone,
				"Population":          enhanced.Population,
				"PopulationFormatted": popFormatted,
			},
		}
	}

	// Distance filter from the query string
	distanceFilter := fmt.Sprintf("%.0f", distance)

	// Always use full detected location for clarity
	displayLocation := locationName

	// AI.md requirements: hand the assembled page data to the shared negotiation
	// helper so HTML, text, and JSON clients each get their own format.
	NegotiateResponse(w, r, "page/severe_weather.tmpl", map[string]interface{}{
		"Title":          Translate(r, "severe.weather_heading"),
		"page":           "severe-weather",
		"Data":           data,
		"TotalAlerts":    totalAlerts,
		"TotalStorms":    totalStorms,
		"LocationName":   displayLocation,
		"LocationData":   locationData,
		"Latitude":       latitude,
		"Longitude":      longitude,
		"Distance":       distance,
		"DistanceFilter": distanceFilter,
		"TypeFilter":     typeFilter,
		"HasLocation":    latitude != 0 && longitude != 0,
		"HostInfo":       hostInfo,
	})
}

// HandleSevereWeatherByType handles severe weather requests filtered by type
func (h *SevereWeatherHandler) HandleSevereWeatherByType(w http.ResponseWriter, r *http.Request) {
	alertType := chi.URLParam(r, "type")
	locationParam := chi.URLParam(r, "location")

	// Get distance filter from query parameter (default 50 miles)
	distanceParam := r.URL.Query().Get("distance")
	distance := 50.0
	if distanceParam != "" {
		if d, err := strconv.ParseFloat(distanceParam, 64); err == nil {
			distance = d
		}
	}

	// Parse location if provided
	var latitude, longitude float64
	var locationName string
	var locationCoords *service.Coordinates

	if locationParam != "" {
		// Try to parse as coordinates first
		lat, lon, err := util.ParseCoordinates(locationParam)
		if err == nil {
			latitude = lat
			longitude = lon
			locationName = fmt.Sprintf("%.4f, %.4f", latitude, longitude)
		} else {
			// Geocode the location using weather service (proper resolution)
			clientIP := util.TrustedGetClientIP(r)
			coords, err := h.weatherService.ParseAndResolveLocation(locationParam, clientIP, r.Context())
			if err == nil {
				locationCoords = coords
				latitude = coords.Latitude
				longitude = coords.Longitude
				locationName = coords.ShortName
				if locationName == "" {
					locationName = coords.Name
				}
			}
		}
	} else if latitude == 0 && longitude == 0 {
		// Only check cookies if NO location was explicitly provided in URL
		if latCookie, err := r.Cookie("user_lat"); err == nil {
			if lat, err := strconv.ParseFloat(latCookie.Value, 64); err == nil {
				latitude = lat
			}
		}
		if lonCookie, err := r.Cookie("user_lon"); err == nil {
			if lon, err := strconv.ParseFloat(lonCookie.Value, 64); err == nil {
				longitude = lon
			}
		}
		if nameCookie, err := r.Cookie("user_location_name"); err == nil {
			locationName = nameCookie.Value
			// Re-resolve the location to get full data
			clientIP := util.TrustedGetClientIP(r)
			coords, err := h.weatherService.ParseAndResolveLocation(locationName, clientIP, r.Context())
			if err == nil {
				locationCoords = coords
			}
		}
	}

	// If still no location, use IP-based fallback
	if latitude == 0 && longitude == 0 {
		clientIP := util.TrustedGetClientIP(r)
		coords, err := h.weatherService.GetCoordinatesFromIP(clientIP, r.Context())
		if err == nil {
			locationCoords = coords
			enhanced := h.locationEnhancer.EnhanceLocation(coords)
			latitude = enhanced.Latitude
			longitude = enhanced.Longitude
			locationName = enhanced.ShortName
			if locationName == "" {
				locationName = enhanced.Name
			}
		}
	}

	// Fetch severe weather data with distance filter
	data, err := h.severeWeatherService.GetSevereWeatherWithDistanceContext(r.Context(), latitude, longitude, distance)
	if err != nil {
		accept := r.Header.Get("Accept")
		wantsJSON := strings.Contains(accept, "application/json")
		if wantsJSON {
			RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Failed to fetch severe weather data")
		} else {
			writeText(w, http.StatusInternalServerError, "Failed to fetch severe weather data: %v", err)
		}
		return
	}

	// Save location to cookies for persistence across navigation
	if latitude != 0 && longitude != 0 && locationName != "" {
		middleware.SaveLocationCookies(w, r, latitude, longitude, locationName)
	}

	// Filter data by type
	filteredData := &service.SevereWeatherData{
		LastUpdate: data.LastUpdate,
	}

	switch strings.ToLower(alertType) {
	case "hurricanes":
		filteredData.Hurricanes = data.Hurricanes
	case "tornadoes":
		filteredData.TornadoWarnings = data.TornadoWarnings
	case "floods":
		filteredData.FloodWarnings = data.FloodWarnings
	case "winter":
		filteredData.WinterStorms = data.WinterStorms
	case "storms":
		filteredData.SevereStorms = data.SevereStorms
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, "Invalid alert type. Use: hurricanes, tornadoes, floods, winter, or storms")
		return
	}

	// Calculate totals for filtered data
	totalAlerts := len(filteredData.TornadoWarnings) + len(filteredData.SevereStorms) +
		len(filteredData.WinterStorms) + len(filteredData.FloodWarnings)
	totalStorms := len(filteredData.Hurricanes)

	// Check if user wants JSON
	accept := r.Header.Get("Accept")
	wantsJSON := strings.Contains(accept, "application/json")

	if wantsJSON {
		RespondNegotiatedData(w, r, http.StatusOK, severeWeatherResponse(filteredData))
		return
	}

	// Check user agent to determine if browser or console
	isBrowser := util.IsBrowser(r)

	if isBrowser {
		// Render HTML template
		hostInfo := util.GetHostInfo(r)

		// Create Location object for uniform display
		var locationData interface{}
		if latitude != 0 || longitude != 0 {
			// Use the full locationCoords if available, otherwise create minimal coords
			var enhanced *service.Coordinates
			if locationCoords != nil {
				enhanced = locationCoords
			} else {
				// Create minimal coords and enhance
				coords := &service.Coordinates{
					Latitude:  latitude,
					Longitude: longitude,
					Name:      locationName,
					ShortName: locationName,
				}
				enhanced = h.locationEnhancer.EnhanceLocation(coords)
			}

			// Format population with commas
			popFormatted := ""
			if enhanced.Population > 0 {
				popFormatted = formatPopulation(enhanced.Population)
			}

			locationData = map[string]interface{}{
				"Location": map[string]interface{}{
					"Name":                enhanced.FullName,
					"ShortName":           enhanced.ShortName,
					"NameEncoded":         strings.ReplaceAll(enhanced.ShortName, " ", "+"),
					"Country":             enhanced.Country,
					"CountryCode":         enhanced.CountryCode,
					"Latitude":            latitude,
					"Longitude":           longitude,
					"Timezone":            enhanced.Timezone,
					"Population":          enhanced.Population,
					"PopulationFormatted": popFormatted,
				},
			}
		}

		// Get distance filter
		distanceFilter := fmt.Sprintf("%.0f", distance)

		// Always use full detected location for clarity
		displayLocation := locationName

		middleware.RenderHTML(w, r, http.StatusOK, "page/severe_weather.tmpl", PublicTemplateData(r, map[string]interface{}{
			"Title":          fmt.Sprintf("%s - %s", cases.Title(language.English).String(alertType), Translate(r, "severe.weather_heading")),
			"page":           "severe-weather",
			"Data":           filteredData,
			"TotalAlerts":    totalAlerts,
			"TotalStorms":    totalStorms,
			"LocationName":   displayLocation,
			"LocationData":   locationData,
			"Latitude":       latitude,
			"Longitude":      longitude,
			"Distance":       distance,
			"DistanceFilter": distanceFilter,
			"TypeFilter":     strings.ToLower(alertType),
			"HasLocation":    latitude != 0 && longitude != 0,
			"HostInfo":       hostInfo,
		}))
	} else {
		// Render console output
		output := h.renderConsoleOutput(filteredData, locationName)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, output)
	}
}

// HandleSevereWeatherAPI handles JSON API requests for severe weather data
// @Summary Get severe weather alerts
// @Description Get active severe weather alerts including hurricanes, tornadoes, floods, and winter storms
// @Tags severe-weather
// @Accept json
// @Produce json
// @Param location query string false "Location (city name, zip code, or coordinates)"
// @Success 200 {object} map[string]interface{} "Severe weather data with categorized alerts"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/severe-weather [get]
func (h *SevereWeatherHandler) HandleSevereWeatherAPI(w http.ResponseWriter, r *http.Request) {
	locationParam := r.URL.Query().Get("location")

	var latitude, longitude float64

	if locationParam != "" {
		// Try to parse as coordinates
		lat, lon, err := util.ParseCoordinates(locationParam)
		if err == nil {
			latitude = lat
			longitude = lon
		} else {
			// Geocode using proper resolution
			clientIP := util.TrustedGetClientIP(r)
			coords, err := h.weatherService.ParseAndResolveLocation(locationParam, clientIP, r.Context())
			if err == nil {
				latitude = coords.Latitude
				longitude = coords.Longitude
			}
		}
	}

	data, err := h.severeWeatherService.GetSevereWeatherContext(r.Context(), latitude, longitude)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Failed to fetch severe weather data")
		return
	}

	RespondNegotiatedData(w, r, http.StatusOK, severeWeatherResponse(data))
}

// HandleAlertByIDAPI handles JSON API requests for a specific alert by ID
// @Summary Get alert by ID
// @Description Get detailed information for a specific weather alert by its ID
// @Tags severe-weather
// @Accept json
// @Produce json
// @Param id path string true "Alert ID"
// @Success 200 {object} map[string]interface{} "Alert details"
// @Failure 400 {object} map[string]interface{} "Bad request - ID required"
// @Failure 404 {object} map[string]interface{} "Alert not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/severe-weather/{id} [get]
func (h *SevereWeatherHandler) HandleAlertByIDAPI(w http.ResponseWriter, r *http.Request) {
	alertID := chi.URLParam(r, "id")
	if alertID == "" {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Alert ID required")
		return
	}

	// Get all severe weather data
	data, err := h.severeWeatherService.GetSevereWeatherContext(r.Context(), 0, 0)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Failed to fetch severe weather data")
		return
	}

	// Search through all alert categories
	var foundAlert *service.Alert

	// Check tornado warnings
	for i := range data.TornadoWarnings {
		if data.TornadoWarnings[i].ID == alertID {
			foundAlert = &data.TornadoWarnings[i]
			break
		}
	}

	// Check severe storms
	if foundAlert == nil {
		for i := range data.SevereStorms {
			if data.SevereStorms[i].ID == alertID {
				foundAlert = &data.SevereStorms[i]
				break
			}
		}
	}

	// Check winter storms
	if foundAlert == nil {
		for i := range data.WinterStorms {
			if data.WinterStorms[i].ID == alertID {
				foundAlert = &data.WinterStorms[i]
				break
			}
		}
	}

	// Check flood warnings
	if foundAlert == nil {
		for i := range data.FloodWarnings {
			if data.FloodWarnings[i].ID == alertID {
				foundAlert = &data.FloodWarnings[i]
				break
			}
		}
	}

	// Check other alerts
	if foundAlert == nil {
		for i := range data.OtherAlerts {
			if data.OtherAlerts[i].ID == alertID {
				foundAlert = &data.OtherAlerts[i]
				break
			}
		}
	}

	if foundAlert == nil {
		NotFound(w, r, "Alert not found")
		return
	}

	RespondNegotiatedData(w, r, http.StatusOK, route.SevereWeatherAlertResponse{
		OK: true, Alert: severeWeatherAlertResponse(*foundAlert),
	})
}

func severeWeatherResponse(data *service.SevereWeatherData) route.SevereWeatherData {
	return route.SevereWeatherData{
		Hurricanes:      hurricaneStormsResponse(data.Hurricanes),
		TornadoWarnings: severeWeatherAlertsResponse(data.TornadoWarnings),
		SevereStorms:    severeWeatherAlertsResponse(data.SevereStorms),
		WinterStorms:    severeWeatherAlertsResponse(data.WinterStorms),
		FloodWarnings:   severeWeatherAlertsResponse(data.FloodWarnings),
		OtherAlerts:     severeWeatherAlertsResponse(data.OtherAlerts),
		LastUpdate:      data.LastUpdate,
	}
}

func hurricaneStormsResponse(storms []service.Storm) []route.HurricaneStorm {
	response := make([]route.HurricaneStorm, 0, len(storms))
	for _, storm := range storms {
		response = append(response, route.HurricaneStorm{
			ID: storm.ID, BinNumber: storm.BinNumber, Name: storm.Name,
			Classification: storm.Classification, Intensity: storm.Intensity,
			Pressure: storm.Pressure, WindSpeed: storm.WindSpeed,
			MovementSpeed: storm.MovementSpeed, MovementDir: storm.MovementDir,
			Latitude: storm.Latitude, Longitude: storm.Longitude,
			LastUpdate: storm.LastUpdate, Basin: storm.Basin,
			DistanceMiles: storm.DistanceMiles, PublicAdvisory: storm.PublicAdvisory,
			ForecastAdvisory: storm.ForecastAdvisory, DiscussionLink: storm.DiscussionLink,
		})
	}
	return response
}

func severeWeatherAlertsResponse(alerts []service.Alert) []route.SevereWeatherAlert {
	response := make([]route.SevereWeatherAlert, 0, len(alerts))
	for _, alert := range alerts {
		response = append(response, severeWeatherAlertResponse(alert))
	}
	return response
}

func severeWeatherAlertResponse(alert service.Alert) route.SevereWeatherAlert {
	return route.SevereWeatherAlert{
		ID: alert.ID, Country: alert.Country, Event: alert.Event,
		Headline: alert.Headline, Description: alert.Description,
		Severity: alert.Severity, Urgency: alert.Urgency, Status: alert.Status,
		MessageType: alert.MessageType, Category: alert.Category,
		AreaDesc: alert.AreaDesc, Sent: alert.Sent, Effective: alert.Effective,
		Expires: alert.Expires, SenderName: alert.SenderName,
		Instruction: alert.Instruction, Response: alert.Response,
		Parameters: severeWeatherParameters(alert.Parameters), Geometry: severeWeatherGeometry(alert.Geometry),
		DistanceMiles: alert.DistanceMiles,
	}
}

func severeWeatherParameters(parameters map[string]interface{}) map[string][]string {
	if parameters == nil {
		return nil
	}
	result := make(map[string][]string, len(parameters))
	for name, raw := range parameters {
		switch value := raw.(type) {
		case []string:
			result[name] = append([]string(nil), value...)
		case []interface{}:
			values := make([]string, 0, len(value))
			for _, item := range value {
				values = append(values, fmt.Sprint(item))
			}
			result[name] = values
		case nil:
			result[name] = []string{}
		default:
			result[name] = []string{fmt.Sprint(value)}
		}
	}
	return result
}

func severeWeatherGeometry(geometry interface{}) *route.GeoJSONGeometry {
	if geometry == nil {
		return nil
	}
	data, err := json.Marshal(geometry)
	if err != nil {
		return nil
	}
	var result route.GeoJSONGeometry
	if err := json.Unmarshal(data, &result); err != nil {
		return nil
	}
	return &result
}

// renderConsoleOutput renders severe weather data for console/terminal
func (h *SevereWeatherHandler) renderConsoleOutput(data *service.SevereWeatherData, locationName string) string {
	output := "⚠️  Severe Weather Alerts\n"
	output += "═══════════════════════════════════════\n\n"

	if locationName != "" {
		output += "📍 Location: " + locationName + "\n"
		output += "───────────────────────────────────────\n\n"
	}

	// Hurricanes
	if len(data.Hurricanes) > 0 {
		output += "🌀 HURRICANES & TROPICAL STORMS (" + fmt.Sprintf("%d", len(data.Hurricanes)) + ")\n"
		output += "───────────────────────────────────────\n"
		for _, storm := range data.Hurricanes {
			icon := h.severeWeatherService.GetStormIcon(storm.Classification, storm.WindSpeed)
			category := h.severeWeatherService.GetStormCategory(storm.WindSpeed)

			output += icon + " " + storm.Name + "\n"
			output += "   Category: " + category + "\n"
			output += "   Wind: " + formatInt(storm.WindSpeed) + " mph\n"
			output += "   Pressure: " + formatInt(storm.Pressure) + " mb\n"
			output += "   Location: " + formatFloat(storm.Latitude) + ", " + formatFloat(storm.Longitude) + "\n"

			if storm.DistanceMiles > 0 {
				output += "   Distance: " + formatFloat(storm.DistanceMiles) + " miles\n"
			}

			if storm.MovementSpeed > 0 {
				output += "   Movement: " + storm.MovementDir + " at " + formatInt(storm.MovementSpeed) + " mph\n"
			}

			output += "\n"
		}
		output += "\n"
	}

	// Tornado Warnings
	if len(data.TornadoWarnings) > 0 {
		output += "🌪️  TORNADO WARNINGS (" + fmt.Sprintf("%d", len(data.TornadoWarnings)) + ")\n"
		output += "───────────────────────────────────────\n"
		for _, alert := range data.TornadoWarnings {
			output += h.formatAlert(alert)
		}
		output += "\n"
	}

	// Severe Thunderstorms
	if len(data.SevereStorms) > 0 {
		output += "⛈️  SEVERE THUNDERSTORM WARNINGS (" + fmt.Sprintf("%d", len(data.SevereStorms)) + ")\n"
		output += "───────────────────────────────────────\n"
		for _, alert := range data.SevereStorms {
			output += h.formatAlert(alert)
		}
		output += "\n"
	}

	// Winter Storms
	if len(data.WinterStorms) > 0 {
		output += "❄️  WINTER STORM WARNINGS (" + fmt.Sprintf("%d", len(data.WinterStorms)) + ")\n"
		output += "───────────────────────────────────────\n"
		for _, alert := range data.WinterStorms {
			output += h.formatAlert(alert)
		}
		output += "\n"
	}

	// Flood Warnings
	if len(data.FloodWarnings) > 0 {
		output += "🌊 FLOOD WARNINGS (" + fmt.Sprintf("%d", len(data.FloodWarnings)) + ")\n"
		output += "───────────────────────────────────────\n"
		for _, alert := range data.FloodWarnings {
			output += h.formatAlert(alert)
		}
		output += "\n"
	}

	// Other Alerts
	if len(data.OtherAlerts) > 0 {
		output += "⚠️  OTHER ALERTS (" + fmt.Sprintf("%d", len(data.OtherAlerts)) + ")\n"
		output += "───────────────────────────────────────\n"
		for _, alert := range data.OtherAlerts {
			output += h.formatAlert(alert)
		}
		output += "\n"
	}

	// No alerts
	if len(data.Hurricanes) == 0 && len(data.TornadoWarnings) == 0 && len(data.SevereStorms) == 0 &&
		len(data.WinterStorms) == 0 && len(data.FloodWarnings) == 0 && len(data.OtherAlerts) == 0 {
		output += "✅ No active severe weather alerts at this time.\n\n"
	}

	output += "Data from NOAA & National Weather Service\n"
	output += "Updates every 5 minutes\n\n"

	return output
}

// formatAlert formats an alert for console output
func (h *SevereWeatherHandler) formatAlert(alert service.Alert) string {
	icon := h.severeWeatherService.GetAlertIcon(alert.Event)
	output := icon + " " + alert.Event + "\n"
	output += "   Area: " + alert.AreaDesc + "\n"
	output += "   Severity: " + alert.Severity + " | Urgency: " + alert.Urgency + "\n"

	if alert.Headline != "" {
		// Truncate headline if too long
		headline := alert.Headline
		if len(headline) > 80 {
			headline = headline[:77] + "..."
		}
		output += "   " + headline + "\n"
	}

	if alert.Expires != "" {
		output += "   Expires: " + alert.Expires + "\n"
	}

	output += "\n"
	return output
}
