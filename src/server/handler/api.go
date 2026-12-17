package handler

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// APIHandler handles JSON API routes under the configured /api/{api_version} prefix
type APIHandler struct {
	weatherService   *service.WeatherService
	locationEnhancer *service.LocationEnhancer
}

// NewAPIHandler creates a new API handler
func NewAPIHandler(ws *service.WeatherService, le *service.LocationEnhancer) *APIHandler {
	return &APIHandler{
		weatherService:   ws,
		locationEnhancer: le,
	}
}

// GetWeather returns current weather with today's forecast (GET /api/v1/weather)
// @Summary Get current weather
// @Description Get current weather conditions and today's forecast for a location
// @Tags Weather
// @Accept json
// @Produce json
// @Param location query string false "Location name (city, address, or place)"
// @Param lat query number false "Latitude coordinate"
// @Param lon query number false "Longitude coordinate"
// @Param city_id query integer false "City ID from database"
// @Param nearest query boolean false "Find nearest city to coordinates (default: false)"
// @Param units query string false "Units system: metric, imperial, or standard (default: metric)" Enums(metric, imperial, standard)
// @Success 200 {object} map[string]interface{} "Weather data with current conditions and forecast"
// @Failure 400 {object} map[string]interface{} "Invalid request parameters"
// @Failure 404 {object} map[string]interface{} "Location not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/weather [get]
func (h *APIHandler) GetWeather(w http.ResponseWriter, r *http.Request) {
	// AI.md: Strip leading/trailing whitespace from all user inputs
	location := strings.TrimSpace(r.URL.Query().Get("location"))
	lat := strings.TrimSpace(r.URL.Query().Get("lat"))
	lon := strings.TrimSpace(r.URL.Query().Get("lon"))
	cityID := strings.TrimSpace(r.URL.Query().Get("city_id"))
	nearest := strings.TrimSpace(r.URL.Query().Get("nearest"))
	unitsParam := strings.TrimSpace(r.URL.Query().Get("units"))

	var coords *service.Coordinates
	var enhanced *service.EnhancedLocation
	var err error

	// Priority: city_id > lat/lon > nearest > location > IP
	if cityID != "" {
		// Find city by ID
		id, parseErr := strconv.Atoi(cityID)
		if parseErr != nil {
			InvalidInput(w, r, "Invalid city ID format")
			return
		}
		enhanced, err = h.locationEnhancer.FindCityByID(id)
		if err != nil {
			NotFound(w, r, fmt.Sprintf("City ID %d not found", id))
			return
		}
	} else if lat != "" || lon != "" {
		// Validate that both lat and lon are provided
		if lat == "" || lon == "" {
			InvalidInput(w, r, "Both 'lat' and 'lon' parameters are required")
			return
		}

		// Use coordinates
		latitude, latErr := strconv.ParseFloat(lat, 64)
		longitude, lonErr := strconv.ParseFloat(lon, 64)

		// Validate coordinate parsing
		if latErr != nil {
			InvalidInput(w, r, "Invalid latitude format")
			return
		}
		if lonErr != nil {
			InvalidInput(w, r, "Invalid longitude format")
			return
		}

		// Validate coordinate ranges
		if latitude < -90 || latitude > 90 {
			InvalidInput(w, r, "Latitude must be between -90 and 90")
			return
		}
		if longitude < -180 || longitude > 180 {
			InvalidInput(w, r, "Longitude must be between -180 and 180")
			return
		}

		if nearest == "true" || nearest == "1" {
			// Find nearest city to coordinates
			enhanced, err = h.locationEnhancer.FindNearestCity(latitude, longitude)
			if err != nil {
				// Fallback to coordinate-based location
				coords, err = h.weatherService.GetCoordinates(fmt.Sprintf("%f,%f", latitude, longitude), "", r.Context())
				if err != nil {
					BadRequest(w, r, "Could not determine the requested location. Provide a location name or valid coordinates.")
					return
				}
				// Convert to GeocodeResult and enhance
				geocodeResult := &service.GeocodeResult{
					Latitude:    coords.Latitude,
					Longitude:   coords.Longitude,
					Name:        coords.Name,
					Country:     coords.Country,
					CountryCode: coords.CountryCode,
					Admin1:      coords.Admin1,
					Admin2:      coords.Admin2,
					Timezone:    coords.Timezone,
					Population:  coords.Population,
				}
				enhanced, _ = h.locationEnhancer.EnhanceLocationData(geocodeResult)
			}
		} else {
			coords, err = h.weatherService.GetCoordinates(fmt.Sprintf("%f,%f", latitude, longitude), "", r.Context())
			if err != nil {
				RespondError(w, r, http.StatusBadRequest, "LOCATION_ERROR", "Could not determine the requested location.")
				return
			}
			// Convert to GeocodeResult and enhance
			geocodeResult := &service.GeocodeResult{
				Latitude:    coords.Latitude,
				Longitude:   coords.Longitude,
				Name:        coords.Name,
				Country:     coords.Country,
				CountryCode: coords.CountryCode,
				Admin1:      coords.Admin1,
				Admin2:      coords.Admin2,
				Timezone:    coords.Timezone,
				Population:  coords.Population,
			}
			enhanced, _ = h.locationEnhancer.EnhanceLocationData(geocodeResult)
		}
	} else if location != "" {
		clientIP := util.TrustedGetClientIP(r)
		coords, err = h.weatherService.ParseAndResolveLocation(location, clientIP, r.Context())
		if err != nil {
			RespondError(w, r, http.StatusBadRequest, "LOCATION_ERROR", "Could not resolve the requested location.")
			return
		}
		// Convert to GeocodeResult and enhance
		geocodeResult := &service.GeocodeResult{
			Latitude:    coords.Latitude,
			Longitude:   coords.Longitude,
			Name:        coords.Name,
			Country:     coords.Country,
			CountryCode: coords.CountryCode,
			Admin1:      coords.Admin1,
			Admin2:      coords.Admin2,
			Timezone:    coords.Timezone,
			Population:  coords.Population,
		}
		enhanced, _ = h.locationEnhancer.EnhanceLocationData(geocodeResult)
	} else {
		// IP-based location detection
		clientIP := util.TrustedGetClientIP(r)
		coords, err = h.weatherService.GetCoordinatesFromIP(clientIP, r.Context())
		if err != nil {
			RespondError(w, r, http.StatusBadRequest, "LOCATION_ERROR", "Could not determine your location. Provide a location name or coordinates.")
			return
		}
		// Convert to GeocodeResult and enhance
		geocodeResult := &service.GeocodeResult{
			Latitude:    coords.Latitude,
			Longitude:   coords.Longitude,
			Name:        coords.Name,
			Country:     coords.Country,
			CountryCode: coords.CountryCode,
			Admin1:      coords.Admin1,
			Admin2:      coords.Admin2,
			Timezone:    coords.Timezone,
			Population:  coords.Population,
		}
		enhanced, _ = h.locationEnhancer.EnhanceLocationData(geocodeResult)
	}

	// Determine units
	units := "imperial"
	if unitsParam != "" {
		units = unitsParam
	} else if enhanced.CountryCode != "US" {
		units = "metric"
	}

	// Get current weather
	current, err := h.weatherService.GetCurrentWeatherContext(r.Context(), enhanced.Latitude, enhanced.Longitude, units)
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "WEATHER_ERROR", "fetch weather", err)
		return
	}

	// Get today's forecast
	forecast, err := h.weatherService.GetForecastContext(r.Context(), enhanced.Latitude, enhanced.Longitude, 1, units)
	if err != nil {
		forecast = &service.Forecast{Days: []service.ForecastDay{}}
	}
	airQuality, _ := h.weatherService.GetAirQualityContext(r.Context(), enhanced.Latitude, enhanced.Longitude)

	RespondNegotiatedData(w, r, http.StatusOK, weatherCurrentResponse(h, enhanced, current, forecast, airQuality, units, false))
}

// GetWeatherByLocation returns weather for specific location (GET /api/v1/weather/{location})
func (h *APIHandler) GetWeatherByLocation(w http.ResponseWriter, r *http.Request) {
	// AI.md: Strip leading/trailing whitespace from all user inputs
	location := strings.TrimSpace(chi.URLParam(r, "location"))
	unitsParam := strings.TrimSpace(r.URL.Query().Get("units"))

	clientIP := util.TrustedGetClientIP(r)
	coords, err := h.weatherService.ParseAndResolveLocation(location, clientIP, r.Context())
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, "WEATHER_ERROR", "Could not find weather for the requested location.")
		return
	}

	// Enhance location
	enhanced := apiEnhancedLocation(h, h.locationEnhancer.EnhanceLocation(coords))

	// Determine units
	units := "imperial"
	if unitsParam != "" {
		units = unitsParam
	} else if enhanced.CountryCode != "US" {
		units = "metric"
	}

	// Get current weather
	current, err := h.weatherService.GetCurrentWeatherContext(r.Context(), enhanced.Latitude, enhanced.Longitude, units)
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "WEATHER_ERROR", "fetch weather details", err)
		return
	}
	forecast, forecastErr := h.weatherService.GetForecastContext(r.Context(), enhanced.Latitude, enhanced.Longitude, 1, units)
	if forecastErr != nil {
		forecast = &service.Forecast{Days: []service.ForecastDay{}}
	}
	airQuality, _ := h.weatherService.GetAirQualityContext(r.Context(), enhanced.Latitude, enhanced.Longitude)

	RespondNegotiatedData(w, r, http.StatusOK, weatherCurrentResponse(h, enhanced, current, forecast, airQuality, units, true))
}

// GetForecast returns multi-day forecast (GET /api/v1/forecast)
// @Summary Get weather forecast
// @Description Get multi-day weather forecast for a location (up to 16 days)
// @Tags Weather
// @Accept json
// @Produce json
// @Param location query string false "Location name (city, address, or place)"
// @Param lat query number false "Latitude coordinate"
// @Param lon query number false "Longitude coordinate"
// @Param days query integer false "Number of forecast days (1-16, default: 7)" minimum(1) maximum(16)
// @Param units query string false "Units system: metric, imperial, or standard (default: metric)" Enums(metric, imperial, standard)
// @Success 200 {object} map[string]interface{} "Forecast data with daily predictions"
// @Failure 400 {object} map[string]interface{} "Invalid request parameters"
// @Failure 404 {object} map[string]interface{} "Location not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/forecast [get]
func (h *APIHandler) GetForecast(w http.ResponseWriter, r *http.Request) {
	// AI.md: Strip leading/trailing whitespace from all user inputs
	location := strings.TrimSpace(r.URL.Query().Get("location"))
	lat := strings.TrimSpace(r.URL.Query().Get("lat"))
	lon := strings.TrimSpace(r.URL.Query().Get("lon"))
	daysParam := strings.TrimSpace(r.URL.Query().Get("days"))
	unitsParam := strings.TrimSpace(r.URL.Query().Get("units"))

	// Parse days
	days := 7
	if daysParam != "" {
		if d, err := strconv.Atoi(daysParam); err == nil && d > 0 && d <= 16 {
			days = d
		}
	}

	var coords *service.Coordinates
	var err error

	// Parse coordinates or location
	if lat != "" || lon != "" {
		// Validate that both lat and lon are provided
		if lat == "" || lon == "" {
			InvalidInput(w, r, "Both 'lat' and 'lon' parameters are required")
			return
		}

		latitude, latErr := strconv.ParseFloat(lat, 64)
		longitude, lonErr := strconv.ParseFloat(lon, 64)

		// Validate coordinate parsing
		if latErr != nil {
			InvalidInput(w, r, "Invalid latitude format")
			return
		}
		if lonErr != nil {
			InvalidInput(w, r, "Invalid longitude format")
			return
		}

		// Validate coordinate ranges
		if latitude < -90 || latitude > 90 {
			InvalidInput(w, r, "Latitude must be between -90 and 90")
			return
		}
		if longitude < -180 || longitude > 180 {
			InvalidInput(w, r, "Longitude must be between -180 and 180")
			return
		}

		coords, err = h.weatherService.GetCoordinates(fmt.Sprintf("%f,%f", latitude, longitude), "", r.Context())
	} else if location != "" {
		clientIP := util.TrustedGetClientIP(r)
		coords, err = h.weatherService.ParseAndResolveLocation(location, clientIP, r.Context())
	} else {
		clientIP := util.TrustedGetClientIP(r)
		coords, err = h.weatherService.GetCoordinatesFromIP(clientIP, r.Context())
	}

	if err != nil {
		RespondError(w, r, http.StatusBadRequest, "FORECAST_ERROR", "Could not resolve the requested location.")
		return
	}

	// Enhance location
	enhanced := apiEnhancedLocation(h, h.locationEnhancer.EnhanceLocation(coords))

	// Determine units
	units := "imperial"
	if unitsParam != "" {
		units = unitsParam
	} else if enhanced.CountryCode != "US" {
		units = "metric"
	}

	// Get forecast
	forecast, err := h.weatherService.GetForecastContext(r.Context(), enhanced.Latitude, enhanced.Longitude, days, units)
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "FORECAST_ERROR", "fetch forecast", err)
		return
	}
	airQuality, _ := h.weatherService.GetAirQualityContext(r.Context(), enhanced.Latitude, enhanced.Longitude)

	RespondNegotiatedData(w, r, http.StatusOK, forecastWeatherResponse(h, enhanced, forecast, airQuality, units))
}

// GetForecastByLocation returns forecast for specific location (GET /api/v1/forecast/{location})
func (h *APIHandler) GetForecastByLocation(w http.ResponseWriter, r *http.Request) {
	// AI.md: Strip leading/trailing whitespace from all user inputs
	location := strings.TrimSpace(chi.URLParam(r, "location"))
	daysParam := strings.TrimSpace(r.URL.Query().Get("days"))
	unitsParam := strings.TrimSpace(r.URL.Query().Get("units"))

	// Parse days
	days := 7
	if daysParam != "" {
		if d, err := strconv.Atoi(daysParam); err == nil && d > 0 && d <= 16 {
			days = d
		}
	}

	clientIP := util.TrustedGetClientIP(r)
	coords, err := h.weatherService.ParseAndResolveLocation(location, clientIP, r.Context())
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, "FORECAST_ERROR", "Could not resolve the requested location.")
		return
	}

	// Enhance location
	enhanced := apiEnhancedLocation(h, h.locationEnhancer.EnhanceLocation(coords))

	// Determine units
	units := "imperial"
	if unitsParam != "" {
		units = unitsParam
	} else if enhanced.CountryCode != "US" {
		units = "metric"
	}

	// Get forecast
	forecast, err := h.weatherService.GetForecastContext(r.Context(), enhanced.Latitude, enhanced.Longitude, days, units)
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "FORECAST_ERROR", "fetch forecast details", err)
		return
	}
	airQuality, _ := h.weatherService.GetAirQualityContext(r.Context(), enhanced.Latitude, enhanced.Longitude)

	RespondNegotiatedData(w, r, http.StatusOK, forecastWeatherResponse(h, enhanced, forecast, airQuality, units))
}

// SearchLocations searches for locations (GET /api/v1/search)
// @Summary Search locations
// @Description Search for cities and places by name
// @Tags Locations
// @Accept json
// @Produce json
// @Param q query string true "Search query (city name or place)"
// @Success 200 {object} map[string]interface{} "List of matching locations"
// @Failure 400 {object} map[string]interface{} "Missing or invalid search query"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/search [get]
func (h *APIHandler) SearchLocations(w http.ResponseWriter, r *http.Request) {
	// AI.md: Strip leading/trailing whitespace from all user inputs
	query := strings.TrimSpace(r.URL.Query().Get("q"))

	if query == "" {
		InvalidInput(w, r, "Query parameter 'q' is required")
		return
	}

	// Get limit from query parameter (default 50, max 100)
	limit := 50
	if limitStr := strings.TrimSpace(r.URL.Query().Get("limit")); limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 {
			if l > 100 {
				// Cap at 100
				l = 100
			}
			limit = l
		}
	}

	// Search for locations
	results, err := h.weatherService.SearchLocations(query, limit, r.Context())
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "SEARCH_ERROR", "search locations", err)
		return
	}

	response := route.LocationsSearchResponse{
		Query:   query,
		Results: make([]route.LocationSearchResult, 0, len(results)),
		Meta:    route.WeatherMeta{Source: "Open-Meteo Geocoding", Timestamp: util.Now(), APIVersion: "1.0"},
	}
	for _, result := range results {
		response.Results = append(response.Results, locationSearchResult(result))
	}
	RespondNegotiatedData(w, r, http.StatusOK, response)
}

// GetIP returns client IP information (GET /api/v1/ip)
// @Summary Get client IP address
// @Description Get the client's IP address and request headers
// @Tags Utility
// @Accept json
// @Produce json
// @Success 200 {object} map[string]interface{} "Client IP information and headers"
// @Router /api/v1/ip [get]
func (h *APIHandler) GetIP(w http.ResponseWriter, r *http.Request) {
	clientIP := util.TrustedGetClientIP(r)

	RespondNegotiatedData(w, r, http.StatusOK, route.IPResponse{
		IP: clientIP, Timestamp: util.Now(),
		Headers: route.IPHeaders{
			XForwardedFor:  r.Header.Get("X-Forwarded-For"),
			XRealIP:        r.Header.Get("X-Real-IP"),
			CFConnectingIP: r.Header.Get("CF-Connecting-IP"),
		},
	})
}

// GetLocation returns detected location from IP (GET /api/v1/location)
// @Summary Detect location from IP
// @Description Automatically detect user's location based on their IP address using GeoIP
// @Tags Locations
// @Accept json
// @Produce json
// @Success 200 {object} map[string]interface{} "Detected location with coordinates and place information"
// @Failure 500 {object} map[string]interface{} "Unable to detect location"
// @Router /api/v1/location [get]
func (h *APIHandler) GetLocation(w http.ResponseWriter, r *http.Request) {
	clientIP := util.TrustedGetClientIP(r)

	coords, err := h.weatherService.GetCoordinatesFromIP(clientIP, r.Context())
	if err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "LOCATION_ERROR", "resolve location", err)
		return
	}

	// Enhance location
	enhanced := apiEnhancedLocation(h, h.locationEnhancer.EnhanceLocation(coords))

	// Determine units based on country
	units := "metric"
	if enhanced.CountryCode == "US" {
		units = "imperial"
	}

	RespondNegotiatedData(w, r, http.StatusOK, route.LocationFromIPResponse{
		IP: clientIP,
		Location: route.DetectedLocation{
			City: enhanced.Name, ShortName: enhanced.ShortName, FullName: enhanced.FullName,
			Country: enhanced.Country, CountryCode: enhanced.CountryCode, State: enhanced.Admin1,
			Units: units, Coordinates: route.DetectedCoordinates{Latitude: enhanced.Latitude, Longitude: enhanced.Longitude},
			Population: enhanced.Population, Timezone: enhanced.Timezone,
		},
		Timestamp: util.Now(), Source: "IP Geolocation with Coordinates",
	})
}

// GetDocsJSON returns API documentation in JSON format (GET /api/{api_version}/docs)
func (h *APIHandler) GetDocsJSON(w http.ResponseWriter, r *http.Request) {
	hostInfo := util.GetHostInfo(r)

	// AI.md requirements: never hardcode the API version, resolve it from config
	apiBase := config.GetGlobalConfig().GetAPIPath()

	RespondNegotiatedData(w, r, http.StatusOK, route.APIDocsResponse{
		Service: "Weather API", Version: config.GetGlobalConfig().GetAPIVersion(),
		Description: "Free weather API with no API key required", BaseURL: hostInfo.FullHost,
		Endpoints: route.APIEndpointDocs{
			Weather: map[string]string{
				"GET " + apiBase + "/weather":            "Get weather for current location (IP-based)",
				"GET " + apiBase + "/weather/{location}": "Get weather for specific location",
			},
			Forecasts: map[string]string{
				"GET " + apiBase + "/forecasts":            "Get forecast for current location (IP-based)",
				"GET " + apiBase + "/forecasts/{location}": "Get forecast for specific location",
			},
			Locations: map[string]string{
				"GET " + apiBase + "/weather/locations": "Get current location from IP",
			},
			Utility: map[string]string{
				"GET " + apiBase + "/ip":   "Get client IP address",
				"GET " + apiBase + "/docs": "API documentation (JSON)",
			},
		},
		Parameters: map[string]string{
			"location": "City name, coordinates (lat,lon), or zipcode",
			"units":    "imperial (°F, mph) or metric (°C, km/h). Default: imperial",
			"days":     "Number of forecast days (1-7). Default: 7",
			"q":        "Search query for location search",
		},
		Examples: []string{
			hostInfo.FullHost + apiBase + "/weather?location=London",
			hostInfo.FullHost + apiBase + "/forecasts?location=Paris&days=5",
			hostInfo.FullHost + apiBase + "/locations/search?q=New+York",
			hostInfo.FullHost + apiBase + "/ip",
		},
	})
}

// GetHistoricalWeather returns historical weather data for a specific day across multiple years (GET /api/v1/history)
func (h *APIHandler) GetHistoricalWeather(w http.ResponseWriter, r *http.Request) {
	// AI.md: Strip leading/trailing whitespace from all user inputs
	location := strings.TrimSpace(r.URL.Query().Get("location"))
	lat := strings.TrimSpace(r.URL.Query().Get("lat"))
	lon := strings.TrimSpace(r.URL.Query().Get("lon"))
	dateStr := strings.TrimSpace(r.URL.Query().Get("date"))
	yearsStr := strings.TrimSpace(r.URL.Query().Get("years"))

	// Parse coordinates
	var coords *service.Coordinates
	var err error

	if lat != "" || lon != "" {
		// Validate that both lat and lon are provided
		if lat == "" || lon == "" {
			InvalidInput(w, r, "Both 'lat' and 'lon' parameters are required")
			return
		}

		// Use provided coordinates
		latitude, latErr := strconv.ParseFloat(lat, 64)
		longitude, lonErr := strconv.ParseFloat(lon, 64)

		// Validate coordinate parsing
		if latErr != nil {
			InvalidInput(w, r, "Invalid latitude format")
			return
		}
		if lonErr != nil {
			InvalidInput(w, r, "Invalid longitude format")
			return
		}

		// Validate coordinate ranges per AI.md
		if latitude < -90 || latitude > 90 {
			InvalidInput(w, r, "Latitude must be between -90 and 90")
			return
		}
		if longitude < -180 || longitude > 180 {
			InvalidInput(w, r, "Longitude must be between -180 and 180")
			return
		}

		coords = &service.Coordinates{
			Latitude:  latitude,
			Longitude: longitude,
		}
	} else if location != "" {
		// Geocode location
		coords, err = h.weatherService.GetCoordinates(location, "", r.Context())
		if err != nil {
			NotFound(w, r, fmt.Sprintf("Could not find location: %s", location))
			return
		}
	} else {
		InvalidInput(w, r, "Please provide either 'location' or 'lat' and 'lon' parameters")
		return
	}

	// Parse date
	month, day, startYear, err := parseHistoricalDateAPI(dateStr)
	if err != nil {
		InvalidInput(w, r, fmt.Sprintf("Invalid date format: %v", err))
		return
	}

	// Parse number of years (default: 10)
	numberOfYears := 10
	if yearsStr != "" {
		years, err := strconv.Atoi(yearsStr)
		if err != nil || years < 1 || years > 100 {
			InvalidInput(w, r, "Number of years must be between 1 and 100")
			return
		}
		numberOfYears = years
	}

	// Fetch historical weather data
	historical, err := h.weatherService.GetHistoricalWeather(
		coords.Latitude,
		coords.Longitude,
		month,
		day,
		startYear,
		numberOfYears,
		r.Context(),
	)
	if err != nil {
		InternalErrorCause(w, r, "fetch historical weather", err)
		return
	}

	RespondNegotiatedData(w, r, http.StatusOK, historicalWeatherResponse(historical, coords))
}

// parseHistoricalDateAPI parses a date string for the API
// Supported formats: MM/DD, MM/DD/YYYY, YYYY-MM-DD
func parseHistoricalDateAPI(dateStr string) (month, day, year int, err error) {
	if dateStr == "" {
		// Default to today
		now := time.Now()
		return int(now.Month()), now.Day(), now.Year(), nil
	}

	// Try ISO format: YYYY-MM-DD
	parsedDate, err := time.Parse("2006-01-02", dateStr)
	if err == nil {
		return int(parsedDate.Month()), parsedDate.Day(), parsedDate.Year(), nil
	}

	// Try MM/DD/YYYY
	parsedDate, err = time.Parse("01/02/2006", dateStr)
	if err == nil {
		return int(parsedDate.Month()), parsedDate.Day(), parsedDate.Year(), nil
	}

	// Try MM/DD (no year - use current year)
	parsedDate, err = time.Parse("01/02", dateStr)
	if err == nil {
		currentYear := time.Now().Year()
		return int(parsedDate.Month()), parsedDate.Day(), currentYear, nil
	}

	return 0, 0, 0, fmt.Errorf("unsupported date format: %s (use MM/DD, MM/DD/YYYY, or YYYY-MM-DD)", dateStr)
}

func weatherLocationResponse(location *service.EnhancedLocation) route.WeatherLocation {
	return route.WeatherLocation{
		Name: location.Name, ShortName: location.ShortName, FullName: location.FullName,
		Country: location.Country, CountryCode: location.CountryCode,
		Latitude: location.Latitude, Longitude: location.Longitude,
		Timezone: location.Timezone,
	}
}

func apiEnhancedLocation(_ *APIHandler, location *service.Coordinates) *service.EnhancedLocation {
	if location == nil {
		return nil
	}
	return &service.EnhancedLocation{
		Latitude: location.Latitude, Longitude: location.Longitude, Name: location.Name,
		Country: location.Country, CountryCode: location.CountryCode, Timezone: location.Timezone,
		Admin1: location.Admin1, Admin2: location.Admin2, Population: location.Population,
		FullName: location.FullName, ShortName: location.ShortName,
	}
}

func weatherCurrentResponse(handler *APIHandler, location *service.EnhancedLocation, current *service.CurrentWeather, forecast *service.Forecast, airQuality *service.AirQuality, units string, includePrecipitationHours bool) route.WeatherResponse {
	response := route.WeatherResponse{
		Location: weatherLocationResponse(location),
		Current: route.CurrentConditions{
			Temperature: current.Temperature, FeelsLike: current.FeelsLike,
			Humidity: current.Humidity, Pressure: current.Pressure,
			WindSpeed: current.WindSpeed, WindDirection: current.WindDirection,
			WindGusts: current.WindGusts, Precipitation: current.Precipitation,
			CloudCover: current.CloudCover, WeatherCode: current.WeatherCode,
			Description: handler.weatherService.GetWeatherDescription(current.WeatherCode),
			Icon:        handler.weatherService.GetWeatherIcon(current.WeatherCode, current.IsDay == 1),
			IsDay:       current.IsDay, Time: current.Time, Timezone: current.Timezone,
		},
		Meta: route.WeatherMeta{Source: "Open-Meteo", Timestamp: util.Now(), APIVersion: "1.0", Units: units},
	}
	if airQuality != nil {
		converted := airQualityResponse(airQuality)
		response.AirQuality = &converted
	}
	if forecast != nil && len(forecast.Days) > 0 {
		today := weatherForecastDay(handler, forecast.Days[0], includePrecipitationHours)
		response.Today = &today
	}
	return response
}

func forecastWeatherResponse(handler *APIHandler, location *service.EnhancedLocation, forecast *service.Forecast, airQuality *service.AirQuality, units string) route.ForecastResponse {
	days := make([]route.WeatherForecastDay, 0, len(forecast.Days))
	for _, day := range forecast.Days {
		days = append(days, weatherForecastDay(handler, day, true))
	}
	response := route.ForecastResponse{
		Location: weatherLocationResponse(location),
		Forecast: route.ForecastDays{Days: days},
		Meta:     route.WeatherMeta{Source: "Open-Meteo", Timestamp: util.Now(), APIVersion: "1.0", Units: units},
	}
	if airQuality != nil {
		converted := airQualityResponse(airQuality)
		response.AirQuality = &converted
	}
	return response
}

func weatherForecastDay(handler *APIHandler, day service.ForecastDay, includePrecipitationHours bool) route.WeatherForecastDay {
	precipitation := route.PrecipitationSummary{Sum: day.Precipitation, Probability: day.PrecipitationProbability}
	if includePrecipitationHours {
		hours := day.PrecipitationHours
		precipitation.Hours = &hours
	}
	hourly := make([]route.WeatherForecastHour, 0, len(day.Hourly))
	for _, hour := range day.Hourly {
		hourly = append(hourly, route.WeatherForecastHour{
			Time: hour.Time, Temperature: hour.Temperature, FeelsLike: hour.FeelsLike,
			Humidity: hour.Humidity, Precipitation: hour.Precipitation,
			PrecipitationProbability: hour.PrecipitationProbability,
			WeatherCode:              hour.WeatherCode, CloudCover: hour.CloudCover,
			WindSpeed: hour.WindSpeed, WindDirection: hour.WindDirection,
			WindGusts: hour.WindGusts, Visibility: hour.Visibility, UVIndex: hour.UVIndex,
			Description: hour.Description, Icon: hour.Icon,
		})
	}
	return route.WeatherForecastDay{
		Date: day.Date, WeatherCode: day.WeatherCode,
		Description:    handler.weatherService.GetWeatherDescription(day.WeatherCode),
		Icon:           handler.weatherService.GetWeatherIcon(day.WeatherCode, true),
		Temperature:    route.TemperatureRange{Min: day.TempMin, Max: day.TempMax},
		FeelsLike:      route.TemperatureRange{Min: day.FeelsLikeMin, Max: day.FeelsLikeMax},
		Precipitation:  precipitation,
		Wind:           route.WindSummary{SpeedMax: day.WindSpeedMax, GustsMax: day.WindGustsMax, Direction: day.WindDirection},
		SolarRadiation: day.SolarRadiation, Hourly: hourly,
	}
}

func airQualityResponse(value *service.AirQuality) route.AirQuality {
	hourly := make([]route.AirQualityHour, 0, len(value.Hourly))
	for _, hour := range value.Hourly {
		hourly = append(hourly, route.AirQualityHour{
			Time: hour.Time, AQI: hour.AQI, PM2_5: hour.PM2_5, PM10: hour.PM10,
			Ozone: hour.Ozone, NO2: hour.NO2, SO2: hour.SO2, CO: hour.CO,
		})
	}
	return route.AirQuality{
		Time: value.Time, AQI: value.AQI, Category: value.Category,
		PM2_5: value.PM2_5, PM10: value.PM10, Ozone: value.Ozone,
		NO2: value.NO2, SO2: value.SO2, CO: value.CO, Hourly: hourly,
		Timezone: value.Timezone,
	}
}

func locationSearchResult(value service.Coordinates) route.LocationSearchResult {
	return route.LocationSearchResult{
		Latitude: value.Latitude, Longitude: value.Longitude, Name: value.Name,
		Country: value.Country, CountryCode: value.CountryCode, Timezone: value.Timezone,
		Admin1: value.Admin1, Admin2: value.Admin2, Population: value.Population,
		FullName: value.FullName, ShortName: value.ShortName,
	}
}

func historicalWeatherResponse(value *service.HistoricalWeather, location *service.Coordinates) route.HistoricalResponse {
	response := route.HistoricalResponse{
		Historical: route.HistoricalWeather{
			Date: value.Date, Month: value.Month, Day: value.Day, StartYear: value.StartYear,
			Years:    make([]route.HistoricalDay, 0, len(value.Years)),
			Location: locationSearchResult(value.Location),
			Stats: route.HistoricalStats{
				WarmestYear: value.Stats.WarmestYear, ColdestYear: value.Stats.ColdestYear,
				WettestYear: value.Stats.WettestYear, DriestYear: value.Stats.DriestYear,
				AvgTempMax: value.Stats.AvgTempMax, AvgTempMin: value.Stats.AvgTempMin,
				AvgPrecipitation: value.Stats.AvgPrecipitation, MaxTempEver: value.Stats.MaxTempEver,
				MinTempEver: value.Stats.MinTempEver, MaxPrecipitation: value.Stats.MaxPrecipitation,
				TotalYears: value.Stats.TotalYears,
			},
		},
	}
	response.Location.Latitude = location.Latitude
	response.Location.Longitude = location.Longitude
	for _, day := range value.Years {
		response.Historical.Years = append(response.Historical.Years, route.HistoricalDay{
			Date: day.Date, Year: day.Year, Month: day.Month, Day: day.Day,
			WeatherCode: day.WeatherCode, TempMax: day.TempMax, TempMin: day.TempMin,
			TempAvg: day.TempAvg, ApparentTempMax: day.ApparentTempMax,
			ApparentTempMin: day.ApparentTempMin, Precipitation: day.Precipitation,
			Rain: day.Rain, Snowfall: day.Snowfall, SnowDepth: day.SnowDepth,
			PrecipitationHours: day.PrecipitationHours, WindSpeedMax: day.WindSpeedMax,
			WindGustsMax: day.WindGustsMax, WindDirection: day.WindDirection,
			SunshineDuration: day.SunshineDuration, DaylightDuration: day.DaylightDuration,
			PressureMean: day.PressureMean, HumidityMean: day.HumidityMean,
			CloudCoverMean: day.CloudCoverMean, SolarRadiation: day.SolarRadiation,
			ET0Evapotranspiration: day.ET0Evapotranspiration,
		})
	}
	return response
}

// GetDocsHTML returns API documentation as HTML page (GET /docs)
func (h *APIHandler) GetDocsHTML(w http.ResponseWriter, r *http.Request) {
	hostInfo := util.GetHostInfo(r)

	NegotiateResponse(w, r, "page/api_docs.tmpl", map[string]interface{}{
		"Title":      Translate(r, "api.docs_title"),
		"HostInfo":   hostInfo,
		"HideFooter": false,
	})
}
