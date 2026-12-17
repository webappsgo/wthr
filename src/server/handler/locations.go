package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/database"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

type LocationHandler struct {
	DB               *database.Store
	WeatherService   *service.WeatherService
	LocationEnhancer *service.LocationEnhancer
}

func userLocationResponse(location *model.SavedLocation) route.UserLocationResponse {
	return route.UserLocationResponse{
		ID: location.ID, Name: location.Name, Latitude: location.Latitude,
		Longitude: location.Longitude, Timezone: location.Timezone,
		AlertsEnabled: location.AlertsEnabled, CreatedAt: location.CreatedAt,
		UpdatedAt: location.UpdatedAt,
	}
}

// ListLocations returns all saved locations for the current user
// @Summary List user's saved locations
// @Description Get all saved locations for the authenticated user
// @Tags Locations
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {array} route.UserLocationResponse "List of saved locations"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/users/locations [get]
func (h *LocationHandler) ListLocations(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	locationModel := &model.LocationModel{Store: h.DB}
	locations, err := locationModel.GetByUserID(int(user.ID))
	if err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_fetch_locations"))
		return
	}

	response := make(route.UserLocationListResponse, 0, len(locations))
	for _, location := range locations {
		response = append(response, userLocationResponse(location))
	}
	writeJSON(w, http.StatusOK, response)
}

// GetLocation returns a specific saved location
// @Summary Get a saved location
// @Description Get details of a specific saved location by ID
// @Tags Locations
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path integer true "Location ID"
// @Success 200 {object} route.UserLocationResponse "Location details"
// @Failure 400 {object} map[string]interface{} "Invalid location ID"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Failure 403 {object} map[string]interface{} "Access denied"
// @Failure 404 {object} map[string]interface{} "Location not found"
// @Router /api/v1/users/locations/{id} [get]
func (h *LocationHandler) GetLocation(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.locations.invalid_location_id"))
		return
	}

	locationModel := &model.LocationModel{Store: h.DB}
	location, err := locationModel.GetByID(id)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.locations.location_not_found"))
		return
	}

	// Verify ownership
	if int64(location.UserID) != user.ID {
		Forbidden(w, r, Translate(r, "errors.locations.access_denied"))
		return
	}

	writeJSON(w, http.StatusOK, userLocationResponse(location))
}

// CreateLocation creates a new saved location
// @Summary Create a saved location
// @Description Add a new location to the user's saved locations
// @Tags Locations
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param location body route.CreateUserLocationRequest true "Location data"
// @Success 201 {object} route.UserLocationResponse "Created location"
// @Failure 400 {object} map[string]interface{} "Invalid request data"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/users/locations [post]
func (h *LocationHandler) CreateLocation(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	var req route.CreateUserLocationRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	// Validate coordinates
	if req.Latitude < -90 || req.Latitude > 90 {
		BadRequest(w, r, Translate(r, "errors.locations.latitude_must_be_between_90_and_90"))
		return
	}
	if req.Longitude < -180 || req.Longitude > 180 {
		BadRequest(w, r, Translate(r, "errors.locations.longitude_must_be_between_180_and_180"))
		return
	}

	locationModel := &model.LocationModel{Store: h.DB}

	// Check location limit per IDEA.md: Save up to 10 locations per user
	count, err := locationModel.Count(int(user.ID))
	if err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_check_location_count"))
		return
	}
	if count >= 10 {
		BadRequest(w, r, Translate(r, "errors.locations.maximum_of_10_saved_locations_allowed_per_user"))
		return
	}

	location, err := locationModel.CreateSavedLocation(int(user.ID), req.Name, req.Latitude, req.Longitude, req.Timezone)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_create_location"))
		return
	}

	writeJSON(w, http.StatusCreated, userLocationResponse(location))
}

// UpdateLocation updates a saved location
// @Summary Update a saved location
// @Description Update details of an existing saved location
// @Tags Locations
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path integer true "Location ID"
// @Param location body route.ReplaceUserLocationRequest true "Updated location data"
// @Success 200 {object} route.UserLocationResponse "Updated location"
// @Failure 400 {object} map[string]interface{} "Invalid request data"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Failure 403 {object} map[string]interface{} "Access denied"
// @Failure 404 {object} map[string]interface{} "Location not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/users/locations/{id} [put]
func (h *LocationHandler) UpdateLocation(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.locations.invalid_location_id"))
		return
	}

	var req route.ReplaceUserLocationRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	if req.Latitude < -90 || req.Latitude > 90 {
		BadRequest(w, r, Translate(r, "errors.locations.latitude_must_be_between_90_and_90"))
		return
	}
	if req.Longitude < -180 || req.Longitude > 180 {
		BadRequest(w, r, Translate(r, "errors.locations.longitude_must_be_between_180_and_180"))
		return
	}

	locationModel := &model.LocationModel{Store: h.DB}

	// Verify ownership
	location, err := locationModel.GetByID(id)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.locations.location_not_found"))
		return
	}
	if int64(location.UserID) != user.ID {
		Forbidden(w, r, Translate(r, "errors.locations.access_denied"))
		return
	}

	// Update location
	if err := locationModel.UpdateSavedLocation(id, req.Name, req.Latitude, req.Longitude, req.Timezone, req.AlertsEnabled); err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_update_location"))
		return
	}

	updated, err := locationModel.GetByID(id)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_fetch_locations"))
		return
	}
	writeJSON(w, http.StatusOK, userLocationResponse(updated))
}

// DeleteLocation deletes a saved location
// @Summary Delete a saved location
// @Description Remove a location from the user's saved locations
// @Tags Locations
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path integer true "Location ID"
// @Success 200 {object} route.UserLocationMessageResponse "Location deleted successfully"
// @Failure 400 {object} map[string]interface{} "Invalid location ID"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Failure 403 {object} map[string]interface{} "Access denied"
// @Failure 404 {object} map[string]interface{} "Location not found"
// @Failure 500 {object} map[string]interface{} "Internal server error"
// @Router /api/v1/users/locations/{id} [delete]
func (h *LocationHandler) DeleteLocation(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.locations.invalid_location_id"))
		return
	}

	locationModel := &model.LocationModel{Store: h.DB}

	// Verify ownership
	location, err := locationModel.GetByID(id)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.locations.location_not_found"))
		return
	}
	if int64(location.UserID) != user.ID {
		Forbidden(w, r, Translate(r, "errors.locations.access_denied"))
		return
	}

	// Delete location
	if err := locationModel.DeleteSavedLocation(id); err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_delete_location"))
		return
	}

	writeJSON(w, http.StatusOK, route.UserLocationMessageResponse{Message: Translate(r, "success.locations.location_deleted_successfully")})
}

// ToggleAlerts toggles weather alerts for a location
func (h *LocationHandler) ToggleAlerts(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.locations.invalid_location_id"))
		return
	}

	var req route.UserLocationAlertsRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}

	locationModel := &model.LocationModel{Store: h.DB}

	// Verify ownership
	location, err := locationModel.GetByID(id)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.locations.location_not_found"))
		return
	}
	if int64(location.UserID) != user.ID {
		Forbidden(w, r, Translate(r, "errors.locations.access_denied"))
		return
	}

	// Toggle alerts
	if err := locationModel.ToggleAlerts(id, req.Enabled); err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_toggle_alerts"))
		return
	}

	writeJSON(w, http.StatusOK, route.UserLocationAlertsResponse{Message: Translate(r, "success.locations.alerts_updated_successfully"), Enabled: req.Enabled})
}

// ShowAddLocationPage renders the add location page
func (h *LocationHandler) ShowAddLocationPage(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	query := r.URL.Query()
	searchResults := []map[string]interface{}{}
	selectedLocation := map[string]interface{}{}
	lookupError := ""
	switch query.Get("error") {
	case "invalid":
		lookupError = Translate(r, "errors.invalid_request")
	case "limit":
		lookupError = Translate(r, "errors.locations.maximum_of_10_saved_locations_allowed_per_user")
	}
	search := strings.TrimSpace(query.Get("search"))
	if len(search) >= 2 {
		searchResults = h.searchCities(search, 10)
	}
	if query.Get("select") == "1" || query.Get("selected_name") != "" {
		selectedName := strings.TrimSpace(query.Get("selected_name"))
		if selectedName == "" {
			selectedName = strings.TrimSpace(query.Get("name"))
		}
		selectedLocation = map[string]interface{}{
			"name": selectedName, "display": selectedName,
			"latitude": query.Get("latitude"), "longitude": query.Get("longitude"), "timezone": strings.TrimSpace(query.Get("timezone")),
		}
	} else if zip := strings.TrimSpace(query.Get("zip")); zip != "" {
		if h.WeatherService == nil {
			lookupError = Translate(r, "errors.locations.zip_code_not_found")
		} else if coords, err := h.WeatherService.ParseAndResolveLocation(zip, "", r.Context()); err != nil {
			lookupError = Translate(r, "errors.locations.zip_code_not_found")
		} else if h.LocationEnhancer == nil {
			lookupError = Translate(r, "errors.locations.location_not_found")
		} else {
			enhanced := h.LocationEnhancer.EnhanceLocation(coords)
			selectedLocation = map[string]interface{}{
				"name": enhanced.Name, "display": enhanced.Name, "latitude": enhanced.Latitude,
				"longitude": enhanced.Longitude, "timezone": enhanced.Timezone,
			}
		}
	} else if query.Has("latitude") || query.Has("longitude") {
		lat, latErr := strconv.ParseFloat(query.Get("latitude"), 64)
		lon, lonErr := strconv.ParseFloat(query.Get("longitude"), 64)
		if latErr != nil || lonErr != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 || h.WeatherService == nil {
			lookupError = Translate(r, "errors.locations.location_not_found")
		} else if coords, err := h.WeatherService.ReverseGeocode(lat, lon); err != nil {
			lookupError = Translate(r, "errors.locations.location_not_found")
		} else if h.LocationEnhancer == nil {
			lookupError = Translate(r, "errors.locations.location_not_found")
		} else {
			enhanced := h.LocationEnhancer.EnhanceLocation(coords)
			selectedLocation = map[string]interface{}{
				"name": enhanced.Name, "display": enhanced.Name, "latitude": enhanced.Latitude,
				"longitude": enhanced.Longitude, "timezone": enhanced.Timezone,
			}
		}
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/add_location.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title":             Translate(r, "locations.add_location_page_title"),
		"user":              user,
		"page":              "locations",
		"search_query":      search,
		"search_results":    searchResults,
		"selected_location": selectedLocation,
		"lookup_error":      lookupError,
	}))
}

// CreateLocationForm saves a location from the no-JavaScript editor and uses
// post/redirect/get so refreshing the result cannot submit it a second time.
func (h *LocationHandler) CreateLocationForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	if err := r.ParseForm(); err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	latitude, latErr := strconv.ParseFloat(strings.TrimSpace(r.PostFormValue("latitude")), 64)
	longitude, lonErr := strconv.ParseFloat(strings.TrimSpace(r.PostFormValue("longitude")), 64)
	if name == "" || latErr != nil || lonErr != nil || latitude < -90 || latitude > 90 || longitude < -180 || longitude > 180 {
		http.Redirect(w, r, "/users/locations/new?error=invalid", http.StatusSeeOther)
		return
	}
	locationModel := &model.LocationModel{Store: h.DB}
	count, err := locationModel.Count(int(user.ID))
	if err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_check_location_count"))
		return
	}
	if count >= 10 {
		http.Redirect(w, r, "/users/locations/new?error=limit", http.StatusSeeOther)
		return
	}
	if _, err := locationModel.CreateSavedLocation(int(user.ID), name, latitude, longitude, strings.TrimSpace(r.PostFormValue("timezone"))); err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_create_location"))
		return
	}
	http.Redirect(w, r, "/users/dashboard", http.StatusSeeOther)
}

// UpdateLocationForm handles the edit and delete actions from the no-JavaScript
// saved-location form using post/redirect/get.
func (h *LocationHandler) UpdateLocationForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil || id < 1 {
		NotFound(w, r, Translate(r, "errors.locations.location_not_found"))
		return
	}
	if err := r.ParseForm(); err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
		return
	}
	locationModel := &model.LocationModel{Store: h.DB}
	location, err := locationModel.GetByID(id)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.locations.location_not_found"))
		return
	}
	if int64(location.UserID) != user.ID {
		Forbidden(w, r, Translate(r, "errors.locations.access_denied"))
		return
	}
	if r.PostFormValue("_action") == "delete" {
		if err := locationModel.DeleteSavedLocation(id); err != nil {
			InternalError(w, r, Translate(r, "errors.locations.failed_to_delete_location"))
			return
		}
		http.Redirect(w, r, "/users/dashboard", http.StatusSeeOther)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	latitude, latErr := strconv.ParseFloat(strings.TrimSpace(r.PostFormValue("latitude")), 64)
	longitude, lonErr := strconv.ParseFloat(strings.TrimSpace(r.PostFormValue("longitude")), 64)
	alertsEnabled, alertsErr := config.ParseBool(r.PostFormValue("alerts_enabled"), false)
	if name == "" || latErr != nil || lonErr != nil || alertsErr != nil || latitude < -90 || latitude > 90 || longitude < -180 || longitude > 180 {
		http.Redirect(w, r, "/users/locations/"+strconv.Itoa(id)+"/edit?error=invalid", http.StatusSeeOther)
		return
	}
	if err := locationModel.UpdateSavedLocation(id, name, latitude, longitude, strings.TrimSpace(r.PostFormValue("timezone")), alertsEnabled); err != nil {
		InternalError(w, r, Translate(r, "errors.locations.failed_to_update_location"))
		return
	}
	http.Redirect(w, r, "/users/locations/"+strconv.Itoa(id)+"/edit?status=saved", http.StatusSeeOther)
}

// ShowEditLocationPage renders the edit location page
func (h *LocationHandler) ShowEditLocationPage(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusFound)
		return
	}

	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{"error": Translate(r, "errors.locations.invalid_location_id")}))
		return
	}

	locationModel := &model.LocationModel{Store: h.DB}
	location, err := locationModel.GetByID(id)
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{"error": Translate(r, "errors.locations.location_not_found")}))
		return
	}

	if int64(location.UserID) != user.ID {
		middleware.RenderHTML(w, r, http.StatusForbidden, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{"error": Translate(r, "errors.locations.access_denied")}))
		return
	}

	middleware.RenderHTML(w, r, http.StatusOK, "page/edit_location.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title":    Translate(r, "locations.edit_location_page_title"),
		"user":     user,
		"location": location,
		"page":     "locations",
	}))
}

// SearchLocations searches for cities by name
func (h *LocationHandler) SearchLocations(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) < 2 {
		InvalidInput(w, r, Translate(r, "errors.locations.query_must_be_at_least_2_characters"))
		return
	}

	// Search in cities database
	results := h.searchCities(query, 10)
	response := make([]route.LocationResult, 0, len(results))
	for _, result := range results {
		response = append(response, route.LocationResult{
			Name: result["name"].(string), Latitude: result["latitude"].(float64),
			Longitude: result["longitude"].(float64), Country: result["country"].(string),
			Admin1: result["admin1"].(string), Timezone: result["timezone"].(string),
			Display: result["display"].(string),
		})
	}
	RespondNegotiatedData(w, r, http.StatusOK, response)
}

// LookupZipCode looks up a location by ZIP/postal code
func (h *LocationHandler) LookupZipCode(w http.ResponseWriter, r *http.Request) {
	zipCode := strings.TrimSpace(chi.URLParam(r, "code"))
	if zipCode == "" {
		InvalidInput(w, r, Translate(r, "errors.locations.zip_code_is_required"))
		return
	}

	// Use weather service to geocode the ZIP code
	coords, err := h.WeatherService.ParseAndResolveLocation(zipCode, "", r.Context())
	if err != nil {
		NotFound(w, r, Translate(r, "errors.locations.zip_code_not_found"))
		return
	}

	// Enhance the location with full details
	enhanced := h.LocationEnhancer.EnhanceLocation(coords)

	// Return location data
	result := route.LocationLookupResponse{
		Name: enhanced.Name, Latitude: enhanced.Latitude, Longitude: enhanced.Longitude,
		Timezone: enhanced.Timezone, Country: enhanced.Country, Admin1: enhanced.Admin1,
	}

	RespondNegotiatedData(w, r, http.StatusOK, result)
}

// LookupCoordinates reverse geocodes coordinates to get location info
func (h *LocationHandler) LookupCoordinates(w http.ResponseWriter, r *http.Request) {
	latStr := r.URL.Query().Get("lat")
	lonStr := r.URL.Query().Get("lon")

	lat, err := strconv.ParseFloat(latStr, 64)
	if err != nil {
		InvalidInput(w, r, Translate(r, "errors.locations.invalid_latitude"))
		return
	}

	lon, err := strconv.ParseFloat(lonStr, 64)
	if err != nil {
		InvalidInput(w, r, Translate(r, "errors.locations.invalid_longitude"))
		return
	}

	// Validate coordinate ranges
	if lat < -90 || lat > 90 {
		InvalidInput(w, r, Translate(r, "errors.locations.latitude_must_be_between_90_and_90"))
		return
	}
	if lon < -180 || lon > 180 {
		InvalidInput(w, r, Translate(r, "errors.locations.longitude_must_be_between_180_and_180"))
		return
	}

	// Use weather service to reverse geocode
	coords, err := h.WeatherService.ReverseGeocode(lat, lon)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.locations.location_not_found"))
		return
	}

	// Enhance the location with full details
	enhanced := h.LocationEnhancer.EnhanceLocation(coords)

	// Return location data
	result := route.LocationLookupResponse{
		Name: enhanced.Name, Latitude: enhanced.Latitude, Longitude: enhanced.Longitude,
		Timezone: enhanced.Timezone, Country: enhanced.Country, Admin1: enhanced.Admin1,
	}

	RespondNegotiatedData(w, r, http.StatusOK, result)
}

// searchCities searches the cities database for matching names
func (h *LocationHandler) searchCities(query string, limit int) []map[string]interface{} {
	if h.LocationEnhancer == nil {
		return []map[string]interface{}{}
	}

	queryLower := strings.ToLower(query)
	var results []map[string]interface{}

	// Search through cities data
	for _, city := range h.LocationEnhancer.GetCitiesData() {
		// Check if city name starts with query (higher priority)
		if strings.HasPrefix(strings.ToLower(city.Name), queryLower) {
			results = append(results, h.formatCityResult(city))
			if len(results) >= limit {
				break
			}
			continue
		}

		// Check if city name contains query
		if strings.Contains(strings.ToLower(city.Name), queryLower) {
			results = append(results, h.formatCityResult(city))
			if len(results) >= limit {
				break
			}
		}
	}

	return results
}

// formatCityResult formats a city for the search results
func (h *LocationHandler) formatCityResult(city service.City) map[string]interface{} {
	// Format the display name
	displayParts := []string{city.Name}
	if city.State != "" {
		displayParts = append(displayParts, city.State)
	}
	if city.Country != "" {
		displayParts = append(displayParts, city.Country)
	}

	return map[string]interface{}{
		"name":      city.Name,
		"latitude":  city.Coord.Lat,
		"longitude": city.Coord.Lon,
		"country":   city.Country,
		"admin1":    city.State,
		"timezone":  "",
		"display":   strings.Join(displayParts, ", "),
	}
}
