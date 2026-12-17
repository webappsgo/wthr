package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// EarthquakeHandler handles earthquake-related routes
type EarthquakeHandler struct {
	earthquakeService *service.EarthquakeService
	weatherService    *service.WeatherService
	locationEnhancer  *service.LocationEnhancer
}

// NewEarthquakeHandler creates a new earthquake handler
func NewEarthquakeHandler(es *service.EarthquakeService, ws *service.WeatherService, le *service.LocationEnhancer) *EarthquakeHandler {
	return &EarthquakeHandler{
		earthquakeService: es,
		weatherService:    ws,
		locationEnhancer:  le,
	}
}

// ListEarthquakes returns earthquake data for non-HTTP callers such as GraphQL.
func (h *EarthquakeHandler) ListEarthquakes(feedType string, minMagnitude *float64, limit *int) ([]service.Earthquake, error) {
	if h == nil || h.earthquakeService == nil {
		return nil, fmt.Errorf("earthquake service not initialized")
	}

	if feedType == "" {
		feedType = "all_day"
	}

	collection, err := h.earthquakeService.GetEarthquakes(feedType)
	if err != nil {
		return nil, err
	}

	earthquakes := make([]service.Earthquake, 0, len(collection.Earthquakes))
	for _, eq := range collection.Earthquakes {
		if minMagnitude != nil && eq.Magnitude < *minMagnitude {
			continue
		}
		earthquakes = append(earthquakes, eq)
	}

	if limit != nil && *limit > 0 && len(earthquakes) > *limit {
		earthquakes = earthquakes[:*limit]
	}

	return earthquakes, nil
}

// HandleEarthquakes serves the earthquake interface
func (h *EarthquakeHandler) HandleEarthquakes(w http.ResponseWriter, r *http.Request) {
	// Check if services are initialized
	if !IsInitialized() {
		ServeLoadingPage(w, r)
		return
	}

	// The search form submits as a plain GET, so JavaScript is optional: a
	// location in the query string moves to the canonical path form.
	if location := strings.TrimSpace(r.URL.Query().Get("location")); location != "" {
		query := r.URL.Query()
		query.Del("location")
		target := "/earthquakes/" + url.PathEscape(location)
		if encoded := query.Encode(); encoded != "" {
			target += "?" + encoded
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	// Get query parameters
	feedType := r.URL.Query().Get("feed")
	if feedType == "" {
		feedType = "all_day"
	}
	sortBy := r.URL.Query().Get("sort")
	if sortBy == "" {
		sortBy = "newest"
	}
	numberStr := r.URL.Query().Get("number")
	if numberStr == "" {
		numberStr = "0"
	}
	number, _ := strconv.Atoi(numberStr)

	// Validate feed type
	validFeeds := map[string]bool{
		"all_hour": true, "all_day": true, "all_week": true, "all_month": true,
		"1.0_hour": true, "1.0_day": true, "1.0_week": true, "1.0_month": true,
		"2.5_hour": true, "2.5_day": true, "2.5_week": true, "2.5_month": true,
		"4.5_hour": true, "4.5_day": true, "4.5_week": true, "4.5_month": true,
		"significant_hour": true, "significant_day": true, "significant_week": true, "significant_month": true,
	}

	if !validFeeds[feedType] {
		feedType = "all_day"
	}

	// Get client location for map centering and distance calculation
	// Priority: 1. Saved cookies, 2. IP geolocation
	clientIP := util.TrustedGetClientIP(r)
	var centerLat, centerLon = 0.0, 0.0
	hasUserLocation := false

	// Check cookies first
	if latCookie, err := r.Cookie("user_lat"); err == nil {
		if lonCookie, err := r.Cookie("user_lon"); err == nil {
			if lat, err1 := strconv.ParseFloat(latCookie.Value, 64); err1 == nil {
				if lon, err2 := strconv.ParseFloat(lonCookie.Value, 64); err2 == nil {
					centerLat = lat
					centerLon = lon
					hasUserLocation = true
				}
			}
		}
	}

	// If no cookies, use IP geolocation as fallback
	if !hasUserLocation {
		coords, err := h.weatherService.GetCoordinatesFromIP(clientIP, r.Context())
		if err == nil {
			centerLat = coords.Latitude
			centerLon = coords.Longitude
			hasUserLocation = true
		}
	}

	// Fetch earthquake data
	earthquakes, err := h.earthquakeService.GetEarthquakesContext(r.Context(), feedType)
	if err != nil {
		logEarthquakeServiceError("load feed", err)
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{
			"error": Translate(r, "errors.internal_error"),
		}))
		return
	}

	// Calculate distance from user for each earthquake
	if hasUserLocation {
		for i := range earthquakes.Earthquakes {
			eq := &earthquakes.Earthquakes[i]
			eq.Distance = haversineDistanceCalc(centerLat, centerLon, eq.Latitude, eq.Longitude)
			eq.DistanceFmt = formatEarthquakeDistance(eq.Distance)
		}
	}

	// Sort and limit results
	earthquakes.SortAndLimit(sortBy, number)

	// Get host info for console commands
	hostInfo := util.GetHostInfo(r)

	// Render earthquake page
	middleware.RenderHTML(w, r, http.StatusOK, "page/earthquake.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Earthquakes":     earthquakes.Earthquakes,
		"Metadata":        earthquakes.Metadata,
		"FeedType":        feedType,
		"SortBy":          sortBy,
		"CenterLat":       centerLat,
		"CenterLon":       centerLon,
		"MapData":         earthquakeMapJSON(centerLat, centerLon, false, earthquakes.Earthquakes),
		"HasUserLocation": hasUserLocation,
		"HostInfo":        hostInfo,
	}))
}

// HandleEarthquakesByLocation serves earthquakes near a specific location
func (h *EarthquakeHandler) HandleEarthquakesByLocation(w http.ResponseWriter, r *http.Request) {
	// Check if services are initialized
	if !IsInitialized() {
		ServeLoadingPage(w, r)
		return
	}

	locationInput := chi.URLParam(r, "location")
	if locationInput == "" {
		http.Redirect(w, r, "/earthquakes", http.StatusFound)
		return
	}

	// Get query parameters
	feedType := r.URL.Query().Get("feed")
	if !validEarthquakeFeed(feedType) {
		feedType = "all_week"
	}
	radiusStr := r.URL.Query().Get("radius")
	if radiusStr == "" {
		radiusStr = "500"
	}
	sortBy := r.URL.Query().Get("sort")
	if sortBy == "" {
		sortBy = "newest"
	}
	numberStr := r.URL.Query().Get("number")
	if numberStr == "" {
		numberStr = "0"
	}
	number, _ := strconv.Atoi(numberStr)

	radius, err := strconv.ParseFloat(radiusStr, 64)
	if err != nil || radius <= 0 {
		// Default 500km
		radius = 500
	}

	// Parse location
	clientIP := util.TrustedGetClientIP(r)
	coords, err := h.weatherService.ParseAndResolveLocation(locationInput, clientIP, r.Context())
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{
			"error": Translate(r, "errors.server.location_not_found") + locationInput,
		}))
		return
	}

	// Enhance location
	enhanced := h.locationEnhancer.EnhanceLocation(coords)

	// Save location to cookies for persistence across navigation
	middleware.SaveLocationCookies(w, r, enhanced.Latitude, enhanced.Longitude, enhanced.ShortName)

	// Get earthquakes near location
	earthquakes, err := h.earthquakeService.GetEarthquakesByLocationContext(
		r.Context(),
		enhanced.Latitude,
		enhanced.Longitude,
		radius,
		feedType,
	)
	if err != nil {
		logEarthquakeServiceError("load location feed", err)
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{
			"error": Translate(r, "errors.internal_error"),
		}))
		return
	}

	// Sort and limit results
	earthquakes.SortAndLimit(sortBy, number)

	// Get host info for console commands
	hostInfo := util.GetHostInfo(r)

	// Create LocationData for uniform display
	// Format population with commas
	popFormatted := ""
	if enhanced.Population > 0 {
		popFormatted = formatPopulation(enhanced.Population)
	}

	locationData := map[string]interface{}{
		"Location": map[string]interface{}{
			"Name":                enhanced.FullName,
			"ShortName":           enhanced.ShortName,
			"Country":             enhanced.Country,
			"Latitude":            enhanced.Latitude,
			"Longitude":           enhanced.Longitude,
			"Timezone":            enhanced.Timezone,
			"Population":          enhanced.Population,
			"PopulationFormatted": popFormatted,
		},
	}

	// Render earthquake page
	middleware.RenderHTML(w, r, http.StatusOK, "page/earthquake.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Earthquakes":     earthquakes.Earthquakes,
		"Metadata":        earthquakes.Metadata,
		"FeedType":        feedType,
		"SortBy":          sortBy,
		"Location":        enhanced.ShortName,
		"LocationData":    locationData,
		"Radius":          radius,
		"CenterLat":       enhanced.Latitude,
		"CenterLon":       enhanced.Longitude,
		"MapData":         earthquakeMapJSON(enhanced.Latitude, enhanced.Longitude, true, earthquakes.Earthquakes),
		"HasUserLocation": true,
		"HostInfo":        hostInfo,
	}))
}

func earthquakeMapJSON(centerLat, centerLon float64, hasLocation bool, earthquakes []service.Earthquake) string {
	type mapEarthquake struct {
		Latitude  float64 `json:"lat"`
		Longitude float64 `json:"lng"`
		Magnitude float64 `json:"mag"`
		Place     string  `json:"place"`
		Time      string  `json:"time"`
		Depth     float64 `json:"depth"`
		Tsunami   bool    `json:"tsunami"`
		URL       string  `json:"url"`
	}
	markers := make([]mapEarthquake, 0, len(earthquakes))
	for _, earthquake := range earthquakes {
		markers = append(markers, mapEarthquake{
			Latitude: earthquake.Latitude, Longitude: earthquake.Longitude,
			Magnitude: earthquake.Magnitude, Place: earthquake.Place,
			Time:  earthquake.Time.UTC().Format(time.RFC3339Nano),
			Depth: earthquake.Depth, Tsunami: earthquake.Tsunami != 0, URL: earthquake.URL,
		})
	}
	data, _ := json.Marshal(struct {
		CenterLat   float64         `json:"centerLat"`
		CenterLon   float64         `json:"centerLon"`
		HasLocation bool            `json:"hasLocation"`
		Earthquakes []mapEarthquake `json:"earthquakes"`
	}{centerLat, centerLon, hasLocation, markers})
	return string(data)
}

func validEarthquakeFeed(feedType string) bool {
	switch feedType {
	case "all_hour", "all_day", "all_week", "all_month",
		"1.0_hour", "1.0_day", "1.0_week", "1.0_month",
		"2.5_hour", "2.5_day", "2.5_week", "2.5_month",
		"4.5_hour", "4.5_day", "4.5_week", "4.5_month",
		"significant_hour", "significant_day", "significant_week", "significant_month":
		return true
	default:
		return false
	}
}

// HandleEarthquakeAPI serves JSON earthquake data
// @Summary Get earthquake data
// @Description Get recent earthquake data from USGS
// @Tags earthquakes
// @Accept json
// @Produce json
// @Param feed query string false "Feed type (all_hour, all_day, all_week, all_month, 1.0_day, 2.5_day, 4.5_day, significant_day)" default(all_day)
// @Success 200 {object} map[string]interface{} "Earthquake collection with metadata"
// @Failure 503 {object} map[string]interface{} "Earthquake feed is temporarily unavailable"
// @Router /api/v1/earthquakes [get]
func (h *EarthquakeHandler) HandleEarthquakeAPI(w http.ResponseWriter, r *http.Request) {
	feedType := r.URL.Query().Get("feed")
	if feedType == "" {
		feedType = "all_day"
	}

	earthquakes, err := h.earthquakeService.GetEarthquakesContext(r.Context(), feedType)
	if err != nil {
		logEarthquakeServiceError("load API feed", err)
		w.Header().Set("Retry-After", "60")
		RespondError(w, r, http.StatusServiceUnavailable, ErrExternalService, Translate(r, "errors.earthquake_feed_unavailable"))
		return
	}

	RespondNegotiatedData(w, r, http.StatusOK, earthquakeCollectionResponse(earthquakes))
}

// HandleEarthquakeByIDAPI serves JSON data for a specific earthquake by ID
// @Summary Get earthquake by ID
// @Description Get detailed information for a specific earthquake by its USGS ID
// @Tags earthquakes
// @Accept json
// @Produce json
// @Param id path string true "Earthquake ID from USGS"
// @Success 200 {object} map[string]interface{} "Earthquake details"
// @Failure 400 {object} map[string]interface{} "Bad request - ID required"
// @Failure 404 {object} map[string]interface{} "Earthquake not found"
// @Router /api/v1/earthquakes/{id} [get]
func (h *EarthquakeHandler) HandleEarthquakeByIDAPI(w http.ResponseWriter, r *http.Request) {
	earthquakeID := chi.URLParam(r, "id")
	if earthquakeID == "" {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Earthquake ID required")
		return
	}
	if denyGeoIPRestrictedEarthquake(w, r, earthquakeID) {
		return
	}

	// Search through available feeds to find the earthquake
	feeds := []string{"all_day", "all_week", "all_month"}
	var earthquake *service.Earthquake

	for _, feedType := range feeds {
		earthquakes, err := h.earthquakeService.GetEarthquakesContext(r.Context(), feedType)
		if err != nil {
			continue
		}

		for i := range earthquakes.Earthquakes {
			if earthquakes.Earthquakes[i].ID == earthquakeID {
				earthquake = &earthquakes.Earthquakes[i]
				break
			}
		}

		if earthquake != nil {
			break
		}
	}

	if earthquake == nil {
		NotFound(w, r, "Earthquake not found")
		return
	}

	RespondNegotiatedData(w, r, http.StatusOK, route.EarthquakeResponse{
		OK:         true,
		Earthquake: earthquakeResponse(*earthquake),
	})
}

func earthquakeCollectionResponse(collection *service.EarthquakeCollection) route.EarthquakeCollection {
	response := route.EarthquakeCollection{
		Earthquakes: make([]route.Earthquake, 0, len(collection.Earthquakes)),
		Metadata: route.EarthquakeMetadata{
			Generated: collection.Metadata.Generated,
			URL:       collection.Metadata.URL,
			Title:     collection.Metadata.Title,
			Count:     collection.Metadata.Count,
			Status:    collection.Metadata.Status,
			API:       collection.Metadata.API,
		},
	}
	for _, earthquake := range collection.Earthquakes {
		response.Earthquakes = append(response.Earthquakes, earthquakeResponse(earthquake))
	}
	return response
}

func earthquakeResponse(earthquake service.Earthquake) route.Earthquake {
	return route.Earthquake{
		ID: earthquake.ID, Magnitude: earthquake.Magnitude, Place: earthquake.Place,
		Time: earthquake.Time, Latitude: earthquake.Latitude, Longitude: earthquake.Longitude,
		Depth: earthquake.Depth, Type: earthquake.Type, URL: earthquake.URL,
		Tsunami: earthquake.Tsunami, Status: earthquake.Status, Alert: earthquake.Alert,
		Felt: earthquake.Felt, CDI: earthquake.CDI, MMI: earthquake.MMI,
		MagnitudeType: earthquake.MagnitudeType, Network: earthquake.Network,
		UpdatedTime: earthquake.UpdatedTime, Distance: earthquake.Distance,
		DistanceFmt: earthquake.DistanceFmt,
	}
}

// HandleEarthquakeDetail serves detailed information for a specific earthquake
func (h *EarthquakeHandler) HandleEarthquakeDetail(w http.ResponseWriter, r *http.Request) {
	earthquakeID := chi.URLParam(r, "id")
	if earthquakeID == "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, "Earthquake ID required\n")
		return
	}
	if denyGeoIPRestrictedEarthquake(w, r, earthquakeID) {
		return
	}

	// Search the selected feed first, then the general daily, weekly, and monthly
	// feeds so detail links remain valid when a feed window changes.
	feedType := r.URL.Query().Get("feed")
	if !validEarthquakeFeed(feedType) {
		feedType = "all_week"
	}
	var earthquake *service.Earthquake
	feedTypes := []string{feedType}
	for _, fallback := range []string{"all_day", "all_week", "all_month"} {
		if fallback != feedType {
			feedTypes = append(feedTypes, fallback)
		}
	}
	var lastErr error
	loadedAnyFeed := false
	for _, candidate := range feedTypes {
		collection, err := h.earthquakeService.GetEarthquakesContext(r.Context(), candidate)
		if err != nil {
			lastErr = err
			continue
		}
		loadedAnyFeed = true
		for i := range collection.Earthquakes {
			if collection.Earthquakes[i].ID == earthquakeID {
				earthquake = &collection.Earthquakes[i]
				break
			}
		}
		if earthquake != nil {
			break
		}
	}
	if earthquake == nil && !loadedAnyFeed && lastErr != nil {
		logEarthquakeServiceError("load detail feeds", lastErr)
		w.Header().Set("Retry-After", "60")
		message := Translate(r, "errors.earthquake_feed_unavailable")
		NegotiateErrorResponse(w, r, http.StatusServiceUnavailable, "page/error.tmpl", ErrExternalService, message, map[string]interface{}{"error": message})
		return
	}

	if earthquake == nil {
		if util.IsBrowser(r) {
			middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{
				"error": Translate(r, "errors.server.earthquake_not_found"),
			}))
		} else {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, "Earthquake not found\n")
		}
		return
	}

	// Check format parameter
	format := r.URL.Query().Get("format")
	isBrowser := util.IsBrowser(r)

	if !isBrowser || format != "" {
		// Console output
		output := h.renderASCIIEarthquakeDetail(earthquake)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, output)
	} else {
		// Browser output
		hostInfo := util.GetHostInfo(r)
		title := fmt.Sprintf("Earthquake Detail · %s", earthquake.Place)
		middleware.RenderHTML(w, r, http.StatusOK, "page/earthquake_detail.tmpl", PublicTemplateData(r, map[string]interface{}{
			"Earthquake": earthquake,
			"HostInfo":   hostInfo,
			"title":      title,
			"page":       "earthquake",
		}))
	}
}

func denyGeoIPRestrictedEarthquake(w http.ResponseWriter, r *http.Request, earthquakeID string) bool {
	if !middleware.GeoIPContentRestricted(r, "earthquake", earthquakeID) {
		return false
	}
	message := Translate(r, "errors.geoip.policy_blocked")
	NegotiateErrorResponse(w, r, http.StatusForbidden, "page/error.tmpl", ErrForbidden, message, map[string]interface{}{"error": message})
	return true
}

// HandleEarthquakeRequest routes earthquake requests (console vs browser)
func (h *EarthquakeHandler) HandleEarthquakeRequest(w http.ResponseWriter, r *http.Request) {
	// Check if services are initialized
	if !IsInitialized() {
		ServeLoadingPage(w, r)
		return
	}

	// Extract location from path
	location := chi.URLParam(r, "location")
	if location != "" {
		location = strings.TrimPrefix(location, "/")
	}

	isBrowser := util.IsBrowser(r)

	if isBrowser {
		// Browser users get HTML interface
		if location == "" {
			h.HandleEarthquakes(w, r)
		} else {
			// Set the param for HandleEarthquakesByLocation
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("location", location)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
			h.HandleEarthquakesByLocation(w, r)
		}
	} else {
		// Console users get ASCII text
		h.serveASCIIEarthquakes(w, r, location)
	}
}

// serveASCIIEarthquakes serves earthquake data as ASCII text for console
func (h *EarthquakeHandler) serveASCIIEarthquakes(w http.ResponseWriter, r *http.Request, locationPath string) {
	feedType := r.URL.Query().Get("feed")
	if feedType == "" {
		feedType = "all_day"
	}
	sortBy := r.URL.Query().Get("sort")
	if sortBy == "" {
		sortBy = "newest"
	}
	numberStr := r.URL.Query().Get("number")
	if numberStr == "" {
		numberStr = "0"
	}
	number, _ := strconv.Atoi(numberStr)

	var earthquakes *service.EarthquakeCollection
	var err error
	var locationName string

	if locationPath != "" {
		// Get earthquakes near location
		radius := 500.0
		if rad := r.URL.Query().Get("radius"); rad != "" {
			if parsed, err := strconv.ParseFloat(rad, 64); err == nil {
				radius = parsed
			}
		}

		clientIP := util.TrustedGetClientIP(r)
		coords, err := h.weatherService.ParseAndResolveLocation(locationPath, clientIP, r.Context())
		if err != nil {
			writeText(w, http.StatusBadRequest, "Location not found: %s\n", locationPath)
			return
		}

		enhanced := h.locationEnhancer.EnhanceLocation(coords)
		locationName = enhanced.ShortName

		earthquakes, err = h.earthquakeService.GetEarthquakesByLocationContext(
			r.Context(),
			enhanced.Latitude,
			enhanced.Longitude,
			radius,
			feedType,
		)
		if err != nil {
			logEarthquakeServiceError("load location feed", err)
			writeText(w, http.StatusInternalServerError, "%s\n", Translate(r, "errors.internal_error"))
			return
		}
	} else {
		earthquakes, err = h.earthquakeService.GetEarthquakesContext(r.Context(), feedType)
	}

	if err != nil {
		logEarthquakeServiceError("load feed", err)
		writeText(w, http.StatusInternalServerError, "%s\n", Translate(r, "errors.internal_error"))
		return
	}

	// Sort and limit results
	earthquakes.SortAndLimit(sortBy, number)

	// Render ASCII output
	output := h.renderASCIIEarthquakes(earthquakes, locationName, feedType)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, output)
}

func logEarthquakeServiceError(operation string, err error) {
	util.LogError("earthquake: %s failed: %v", operation, err)
}

// renderASCIIEarthquakes formats earthquake data as ASCII text
func (h *EarthquakeHandler) renderASCIIEarthquakes(earthquakes *service.EarthquakeCollection, location, feedType string) string {
	var sb strings.Builder

	// ANSI color codes (Dracula theme), gated for plain-text clients.
	cyan, green, yellow, orange, pink, purple, red, comment, bold, reset := "", "", "", "", "", "", "", "", "", ""
	globe, wave := "", "~"
	if display.ColorEnabled() {
		cyan, green, yellow = "\x1b[38;2;139;233;253m", "\x1b[38;2;80;250;123m", "\x1b[38;2;241;250;140m"
		orange, pink, purple = "\x1b[38;2;255;184;108m", "\x1b[38;2;255;121;198m", "\x1b[38;2;189;147;249m"
		red, comment, bold, reset = "\x1b[38;2;255;85;85m", "\x1b[38;2;98;114;164m", "\x1b[1m", "\x1b[0m"
		globe, wave = "🌍", "🌊"
	}

	// Header
	if location != "" {
		fmt.Fprintf(&sb, "%s%s%s Earthquakes near %s%s\n\n", bold, yellow, globe, location, reset)
	} else {
		fmt.Fprintf(&sb, "%s%s%s %s%s\n\n", bold, yellow, globe, earthquakes.Metadata.Title, reset)
	}

	fmt.Fprintf(&sb, "%sTotal: %s%d%s earthquakes\n", comment, cyan, earthquakes.Metadata.Count, reset)
	fmt.Fprintf(&sb, "%sUpdated: %s%s\n\n", comment, time.UnixMilli(earthquakes.Metadata.Generated).Format(time.RFC1123), reset)

	if len(earthquakes.Earthquakes) == 0 {
		fmt.Fprintf(&sb, "%sNo earthquakes found.%s\n", comment, reset)
		return sb.String()
	}

	// Table header with box drawing
	fmt.Fprintf(&sb, "%s┌─────────┬────────────────────────────────────────────────────┬──────────────────────┬─────────────┐%s\n",
		purple, reset)
	fmt.Fprintf(&sb, "%s│%s %s%-7s%s %s│%s %s%-50s%s %s│%s %s%-20s%s %s│%s %s%-11s%s %s│%s\n",
		purple, reset, orange, "MAG", reset,
		purple, reset, orange, "LOCATION", reset,
		purple, reset, orange, "TIME", reset,
		purple, reset, orange, "DEPTH", reset,
		purple, reset)
	fmt.Fprintf(&sb, "%s├─────────┼────────────────────────────────────────────────────┼──────────────────────┼─────────────┤%s\n",
		purple, reset)

	// Earthquake list
	for i, eq := range earthquakes.Earthquakes {
		tsunamiWarning := ""
		if eq.Tsunami == 1 {
			tsunamiWarning = " " + wave
		}

		// Color code by magnitude
		var magColor string
		if eq.Magnitude < 2.0 {
			magColor = green
		} else if eq.Magnitude < 4.0 {
			magColor = yellow
		} else if eq.Magnitude < 5.0 {
			magColor = orange
		} else if eq.Magnitude < 6.0 {
			magColor = pink
		} else {
			magColor = red
		}

		fmt.Fprintf(&sb, "%s│%s %s%-7.1f%s %s│%s %-50s %s│%s %s%-20s%s %s│%s %s%-7.1fkm%s%s %s│%s\n",
			purple, reset,
			magColor, eq.Magnitude, reset,
			purple, reset, truncateString(eq.Place, 50),
			purple, reset,
			cyan, eq.Time.Format("2006-01-02 15:04:05"), reset,
			purple, reset,
			comment, eq.Depth, reset, tsunamiWarning,
			purple, reset)

		// Don't add separator after last item
		if i < len(earthquakes.Earthquakes)-1 {
			fmt.Fprintf(&sb, "%s├─────────┼────────────────────────────────────────────────────┼──────────────────────┼─────────────┤%s\n",
				purple, reset)
		}
	}

	fmt.Fprintf(&sb, "%s└─────────┴────────────────────────────────────────────────────┴──────────────────────┴─────────────┘%s\n",
		purple, reset)

	fmt.Fprintf(&sb, "\n%s%s = Tsunami warning%s\n", cyan, wave, reset)
	fmt.Fprintf(&sb, "\n%sView details: https://earthquake.usgs.gov/earthquakes/map/%s\n", comment, reset)

	return sb.String()
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

// renderASCIIEarthquakeDetail renders detailed information for a single earthquake
func (h *EarthquakeHandler) renderASCIIEarthquakeDetail(eq *service.Earthquake) string {
	var sb strings.Builder

	// ANSI color codes (Dracula theme), gated for plain-text clients.
	cyan, green, yellow, orange, pink, purple, red, comment, bold, reset := "", "", "", "", "", "", "", "", "", ""
	globe, wave := "", "~"
	if display.ColorEnabled() {
		cyan, green, yellow = "\x1b[38;2;139;233;253m", "\x1b[38;2;80;250;123m", "\x1b[38;2;241;250;140m"
		orange, pink, purple = "\x1b[38;2;255;184;108m", "\x1b[38;2;255;121;198m", "\x1b[38;2;189;147;249m"
		red, comment, bold, reset = "\x1b[38;2;255;85;85m", "\x1b[38;2;98;114;164m", "\x1b[1m", "\x1b[0m"
		globe, wave = "🌍", "🌊"
	}

	// Magnitude color
	var magColor string
	if eq.Magnitude < 2.0 {
		magColor = green
	} else if eq.Magnitude < 4.0 {
		magColor = yellow
	} else if eq.Magnitude < 5.0 {
		magColor = orange
	} else if eq.Magnitude < 6.0 {
		magColor = pink
	} else {
		magColor = red
	}

	// Header
	fmt.Fprintf(&sb, "%s%s%s Earthquake Details%s\n\n", bold, yellow, globe, reset)

	// Main info box
	fmt.Fprintf(&sb, "%s┌─────────────────────────────────────────────────────────────────────┐%s\n", purple, reset)
	fmt.Fprintf(&sb, "%s│%s %s%-67s%s %s│%s\n",
		purple, reset, bold, eq.Place, reset, purple, reset)
	fmt.Fprintf(&sb, "%s├─────────────────────────────────────────────────────────────────────┤%s\n", purple, reset)

	// Magnitude and tsunami
	tsunamiIndicator := ""
	if eq.Tsunami == 1 {
		tsunamiIndicator = fmt.Sprintf("  %s%s TSUNAMI WARNING%s", cyan, wave, reset)
	}
	fmt.Fprintf(&sb, "%s│%s %sMagnitude:%s %s%.1f%s %s(%s)%s%s %s│%s\n",
		purple, reset,
		orange, reset,
		magColor, eq.Magnitude, reset,
		comment, eq.MagnitudeType, reset,
		tsunamiIndicator,
		purple, reset)

	// Time
	fmt.Fprintf(&sb, "%s│%s %sTime:%s     %s%s%s %s│%s\n",
		purple, reset,
		orange, reset,
		cyan, eq.Time.Format("2006-01-02 15:04:05 MST"), reset,
		purple, reset)

	// Location
	fmt.Fprintf(&sb, "%s│%s %sLocation:%s  %sLat %.4f°, Lon %.4f°%s %s│%s\n",
		purple, reset,
		orange, reset,
		cyan, eq.Latitude, eq.Longitude, reset,
		purple, reset)

	// Depth
	fmt.Fprintf(&sb, "%s│%s %sDepth:%s     %s%.1f km%s %s│%s\n",
		purple, reset,
		orange, reset,
		cyan, eq.Depth, reset,
		purple, reset)

	// Status
	fmt.Fprintf(&sb, "%s│%s %sStatus:%s    %s%s%s %s│%s\n",
		purple, reset,
		orange, reset,
		green, eq.Status, reset,
		purple, reset)

	// Optional fields
	if eq.Felt != nil && *eq.Felt > 0 {
		fmt.Fprintf(&sb, "%s│%s %sFelt:%s      %s%d reports%s %s│%s\n",
			purple, reset,
			orange, reset,
			pink, *eq.Felt, reset,
			purple, reset)
	}

	if eq.CDI != nil {
		fmt.Fprintf(&sb, "%s│%s %sCDI:%s       %s%.1f%s %s│%s\n",
			purple, reset,
			orange, reset,
			pink, *eq.CDI, reset,
			purple, reset)
	}

	if eq.MMI != nil {
		fmt.Fprintf(&sb, "%s│%s %sMMI:%s       %s%.1f%s %s│%s\n",
			purple, reset,
			orange, reset,
			pink, *eq.MMI, reset,
			purple, reset)
	}

	// Network and ID
	fmt.Fprintf(&sb, "%s│%s %sNetwork:%s   %s%s%s %s│%s\n",
		purple, reset,
		orange, reset,
		comment, eq.Network, reset,
		purple, reset)

	fmt.Fprintf(&sb, "%s│%s %sID:%s        %s%s%s %s│%s\n",
		purple, reset,
		orange, reset,
		comment, eq.ID, reset,
		purple, reset)

	fmt.Fprintf(&sb, "%s└─────────────────────────────────────────────────────────────────────┘%s\n", purple, reset)

	// External link
	fmt.Fprintf(&sb, "\n%sUSGS Details: %s%s%s\n", comment, cyan, eq.URL, reset)

	return sb.String()
}

// haversineDistanceCalc calculates distance between two points in km
func haversineDistanceCalc(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusKm = 6371.0

	// Convert to radians
	lat1Rad := lat1 * math.Pi / 180.0
	lat2Rad := lat2 * math.Pi / 180.0
	deltaLat := (lat2 - lat1) * math.Pi / 180.0
	deltaLon := (lon2 - lon1) * math.Pi / 180.0

	// Haversine formula
	sinDeltaLat := math.Sin(deltaLat / 2)
	sinDeltaLon := math.Sin(deltaLon / 2)
	a := sinDeltaLat*sinDeltaLat + math.Cos(lat1Rad)*math.Cos(lat2Rad)*sinDeltaLon*sinDeltaLon
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))

	return earthRadiusKm * c
}

// formatEarthquakeDistance formats distance in a human-readable way
func formatEarthquakeDistance(km float64) string {
	if km < 1 {
		return fmt.Sprintf("%.0f m", km*1000)
	} else if km < 10 {
		return fmt.Sprintf("%.1f km", km)
	} else if km < 100 {
		return fmt.Sprintf("%.0f km", km)
	}
	return fmt.Sprintf("%.0f km", km)
}
