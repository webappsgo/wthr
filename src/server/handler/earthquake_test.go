package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func newEarthquakeTestContext(target string) (*http.Request, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	return req, w
}

func TestEarthquakeMapJSONContainsSafeMarkerData(t *testing.T) {
	earthquake := newTestEarthquake()
	earthquake.Tsunami = 1
	data := earthquakeMapJSON(40, -74, true, []service.Earthquake{earthquake})
	var decoded struct {
		CenterLat   float64 `json:"centerLat"`
		CenterLon   float64 `json:"centerLon"`
		HasLocation bool    `json:"hasLocation"`
		Earthquakes []struct {
			Magnitude float64 `json:"mag"`
			Tsunami   bool    `json:"tsunami"`
			Place     string  `json:"place"`
		} `json:"earthquakes"`
	}
	if err := json.Unmarshal([]byte(data), &decoded); err != nil {
		t.Fatalf("earthquakeMapJSON() is invalid JSON: %v", err)
	}
	if decoded.CenterLat != 40 || decoded.CenterLon != -74 || !decoded.HasLocation || len(decoded.Earthquakes) != 1 {
		t.Fatalf("earthquake map data = %+v", decoded)
	}
	marker := decoded.Earthquakes[0]
	if marker.Magnitude != earthquake.Magnitude || !marker.Tsunami || marker.Place != earthquake.Place {
		t.Fatalf("earthquake marker = %+v, want source earthquake values", marker)
	}
}

// ListEarthquakes short-circuits with an error when the handler or its
// earthquake service is nil, so this is reachable without a live service.
func TestEarthquakeHandler_ListEarthquakes_NilService(t *testing.T) {
	h := NewEarthquakeHandler(nil, nil, nil)
	got, err := h.ListEarthquakes("all_day", nil, nil)
	if err == nil {
		t.Fatal("expected an error for nil earthquake service")
	}
	if got != nil {
		t.Fatalf("expected nil result, got %v", got)
	}
}

func TestEarthquakeHandler_ListEarthquakes_NilHandler(t *testing.T) {
	var h *EarthquakeHandler
	got, err := h.ListEarthquakes("all_day", nil, nil)
	if err == nil {
		t.Fatal("expected an error for nil handler")
	}
	if got != nil {
		t.Fatalf("expected nil result, got %v", got)
	}
}

// HandleEarthquakeByIDAPI validates the id path param before touching the
// (here nil) earthquakeService.
func TestEarthquakeHandler_HandleEarthquakeByIDAPI_MissingID(t *testing.T) {
	h := NewEarthquakeHandler(nil, nil, nil)
	r, w := newEarthquakeTestContext("/api/v1/earthquakes/")

	h.HandleEarthquakeByIDAPI(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusBadRequest, w.Body.String())
	}
}

// HandleEarthquakeDetail validates the id path param before touching the
// (here nil) earthquakeService.
func TestEarthquakeHandler_HandleEarthquakeDetail_MissingID(t *testing.T) {
	h := NewEarthquakeHandler(nil, nil, nil)
	r, w := newEarthquakeTestContext("/earthquake/detail/")

	h.HandleEarthquakeDetail(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusBadRequest, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Earthquake ID required") {
		t.Errorf("body = %q, want it to mention the missing ID", w.Body.String())
	}
}

func TestEarthquakeHandler_HandleEarthquakeDetail_RendersBrowserPage(t *testing.T) {
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/all_week.geojson":
			_, _ = w.Write([]byte(`{"type":"FeatureCollection","metadata":{"status":200,"count":0},"features":[]}`))
		case "/all_day.geojson":
			_, _ = w.Write([]byte(`{"type":"FeatureCollection","metadata":{"status":200,"count":1},"features":[{"id":"event-1","properties":{"mag":4.5,"place":"Test earthquake","time":1700000001000,"updated":1700000002000,"url":"https://example.test/event-1","status":"reviewed","tsunami":0,"magType":"mb","type":"earthquake"},"geometry":{"coordinates":[-122,37,10.5]}}]}`))
		default:
			t.Errorf("unexpected earthquake feed path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(feed.Close)

	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{}) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		var page bytes.Buffer
		templates, err := server.LoadTemplateSet(name)
		if err != nil {
			t.Errorf("load template %s: %v", name, err)
			return
		}
		if err := templates.ExecuteTemplate(&page, "base", util.TemplateData(r, data)); err != nil {
			t.Errorf("render %s: %v", name, err)
			return
		}
		_, _ = w.Write(page.Bytes())
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	h := NewEarthquakeHandler(service.NewEarthquakeServiceWithClient(feed.Client(), feed.URL), nil, nil)
	router := chi.NewRouter()
	router.Get("/earthquakes/detail/{id}", h.HandleEarthquakeDetail)
	request := httptest.NewRequest(http.MethodGet, "/earthquakes/detail/event-1?feed=invalid-feed", nil)
	request.Header.Set("Accept", "text/html")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "Test earthquake") || strings.Contains(response.Body.String(), "Internal Server Error") {
		t.Fatalf("detail page did not render the earthquake successfully: %s", response.Body.String())
	}
}

func TestEarthquakeHandlersHideUpstreamErrors(t *testing.T) {
	handler := NewEarthquakeHandler(service.NewEarthquakeServiceWithClient(http.DefaultClient, "http://127.0.0.1"), nil, nil)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, data["error"])
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	router := chi.NewRouter()
	router.Get("/earthquakes/detail/{id}", handler.HandleEarthquakeDetail)
	request := httptest.NewRequest(http.MethodGet, "/earthquakes/detail/event-1?feed=invalid-upstream-detail", nil)
	request.Header.Set("Accept", "text/html")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("detail status = %d, want 503", response.Code)
	}
	if !strings.Contains(response.Body.String(), "earthquake feed") {
		t.Fatalf("detail response did not explain the upstream failure: %q", response.Body.String())
	}
	if response.Header().Get("Retry-After") != "60" {
		t.Fatalf("detail Retry-After = %q, want 60", response.Header().Get("Retry-After"))
	}
	if strings.Contains(response.Body.String(), "invalid-upstream-detail") {
		t.Fatalf("detail response leaked upstream error: %q", response.Body.String())
	}

	apiRequest := httptest.NewRequest(http.MethodGet, "/api/v1/earthquakes?feed=invalid-upstream-detail", nil)
	apiResponse := httptest.NewRecorder()
	handler.HandleEarthquakeAPI(apiResponse, apiRequest)
	if apiResponse.Code != http.StatusServiceUnavailable {
		t.Fatalf("API status = %d, want 503", apiResponse.Code)
	}
	if !strings.Contains(apiResponse.Body.String(), "earthquake feed") {
		t.Fatalf("API response did not explain the upstream failure: %q", apiResponse.Body.String())
	}
	if strings.Contains(apiResponse.Body.String(), "invalid-upstream-detail") {
		t.Fatalf("API response leaked upstream error: %q", apiResponse.Body.String())
	}
}

func TestEarthquakeHandlersEnforceGeoIPContentRestrictions(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP.ContentRestrictions = map[string][]string{"US": {"earthquake:event-1"}}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	handler := NewEarthquakeHandler(nil, nil, nil)
	router := chi.NewRouter()
	router.With(middleware.GeoIPCountryBlocker(func(string) (string, error) { return "US", nil })).Get("/earthquakes/{id}", handler.HandleEarthquakeByIDAPI)
	router.With(middleware.GeoIPCountryBlocker(func(string) (string, error) { return "US", nil })).Get("/earthquakes/detail/{id}", handler.HandleEarthquakeDetail)
	previousRenderer := middleware.RenderHTML
	renderedTemplate := ""
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		renderedTemplate = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	for _, target := range []string{"/earthquakes/event-1", "/earthquakes/detail/event-1"} {
		t.Run(target, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, target, nil)
			request.RemoteAddr = "8.8.8.8:4567"
			request.Header.Set("Accept", "application/json")
			if strings.Contains(target, "/detail/") {
				request.Header.Set("Accept", "text/html")
			}
			router.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want %d; body=%s", recorder.Code, http.StatusForbidden, recorder.Body.String())
			}
			if strings.Contains(target, "/detail/") {
				if renderedTemplate != "page/error.tmpl" {
					t.Fatalf("rendered template = %q, want page/error.tmpl", renderedTemplate)
				}
			} else if !strings.Contains(recorder.Body.String(), ErrForbidden) {
				t.Fatalf("body = %q, want a location policy error", recorder.Body.String())
			}
		})
	}
}

func TestHaversineDistanceCalc(t *testing.T) {
	tests := []struct {
		name                   string
		lat1, lon1, lat2, lon2 float64
		want                   float64
		tolerance              float64
	}{
		{"same point", 40.0, -74.0, 40.0, -74.0, 0, 0.001},
		// New York (40.7128, -74.0060) to Los Angeles (34.0522, -118.2437)
		// is approximately 3936 km great-circle distance.
		{"NY to LA", 40.7128, -74.0060, 34.0522, -118.2437, 3936, 20},
		// One degree of longitude at the equator is ~111.19 km.
		{"one degree longitude at equator", 0, 0, 0, 1, 111.19, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := haversineDistanceCalc(tt.lat1, tt.lon1, tt.lat2, tt.lon2)
			if math.Abs(got-tt.want) > tt.tolerance {
				t.Errorf("haversineDistanceCalc(%v,%v,%v,%v) = %v, want ~%v (tolerance %v)",
					tt.lat1, tt.lon1, tt.lat2, tt.lon2, got, tt.want, tt.tolerance)
			}
		})
	}
}

func TestFormatEarthquakeDistance(t *testing.T) {
	tests := []struct {
		name string
		km   float64
		want string
	}{
		{"sub-kilometer in meters", 0.5, "500 m"},
		{"under ten km with decimal", 5.4, "5.4 km"},
		{"under hundred km rounded", 42.6, "43 km"},
		{"hundred plus km rounded", 3936.2, "3936 km"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatEarthquakeDistance(tt.km)
			if got != tt.want {
				t.Errorf("formatEarthquakeDistance(%v) = %q, want %q", tt.km, got, tt.want)
			}
		})
	}
}

func TestTruncateString(t *testing.T) {
	tests := []struct {
		name   string
		s      string
		maxLen int
		want   string
	}{
		{"shorter than max is unchanged", "short", 10, "short"},
		{"exact length is unchanged", "exact", 5, "exact"},
		{"longer is truncated with ellipsis", "this is a long place name", 10, "this is..."},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateString(tt.s, tt.maxLen)
			if got != tt.want {
				t.Errorf("truncateString(%q, %d) = %q, want %q", tt.s, tt.maxLen, got, tt.want)
			}
		})
	}
}

func newTestEarthquake() service.Earthquake {
	return service.Earthquake{
		ID:            "us7000abcd",
		Magnitude:     5.4,
		Place:         "10km SW of Testville, CA",
		Time:          time.Date(2026, 1, 15, 12, 30, 0, 0, time.UTC),
		Latitude:      34.05,
		Longitude:     -118.24,
		Depth:         10.5,
		Type:          "earthquake",
		URL:           "https://earthquake.usgs.gov/earthquakes/eventpage/us7000abcd",
		Tsunami:       0,
		Status:        "reviewed",
		MagnitudeType: "mb",
		Network:       "us",
		UpdatedTime:   time.Date(2026, 1, 15, 13, 0, 0, 0, time.UTC),
	}
}

// renderASCIIEarthquakes and renderASCIIEarthquakeDetail are pure string
// builders taking only service structs, so they're fully testable without
// a live earthquake service.
func TestEarthquakeHandler_renderASCIIEarthquakes(t *testing.T) {
	h := NewEarthquakeHandler(nil, nil, nil)

	t.Run("empty collection", func(t *testing.T) {
		collection := &service.EarthquakeCollection{
			Earthquakes: nil,
			Metadata:    service.Metadata{Title: "Test Feed", Count: 0, Generated: time.Now().UnixMilli()},
		}
		out := h.renderASCIIEarthquakes(collection, "", "all_day")
		if !strings.Contains(out, "No earthquakes found") {
			t.Errorf("output = %q, want it to mention no earthquakes found", out)
		}
	})

	t.Run("with earthquakes and location", func(t *testing.T) {
		eq := newTestEarthquake()
		eq.Tsunami = 1
		collection := &service.EarthquakeCollection{
			Earthquakes: []service.Earthquake{eq},
			Metadata:    service.Metadata{Title: "Test Feed", Count: 1, Generated: time.Now().UnixMilli()},
		}
		out := h.renderASCIIEarthquakes(collection, "Testville", "all_day")
		if !strings.Contains(out, "Testville") {
			t.Errorf("output missing location name: %q", out)
		}
		if !strings.Contains(out, "Total:") {
			t.Errorf("output missing total count: %q", out)
		}
		if !strings.Contains(out, "~ = Tsunami warning") {
			t.Errorf("output missing plain-text tsunami marker: %q", out)
		}
		if strings.Contains(out, "\x1b[") || strings.Contains(out, "🌊") {
			t.Errorf("plain-text output must not carry escapes or emoji: %q", out)
		}
	})

	t.Run("without location uses metadata title", func(t *testing.T) {
		eq := newTestEarthquake()
		collection := &service.EarthquakeCollection{
			Earthquakes: []service.Earthquake{eq},
			Metadata:    service.Metadata{Title: "M4.5+ Earthquakes, Past Day", Count: 1, Generated: time.Now().UnixMilli()},
		}
		out := h.renderASCIIEarthquakes(collection, "", "4.5_day")
		if !strings.Contains(out, "M4.5+ Earthquakes, Past Day") {
			t.Errorf("output missing metadata title: %q", out)
		}
	})
}

func TestEarthquakeHandler_renderASCIIEarthquakeDetail(t *testing.T) {
	h := NewEarthquakeHandler(nil, nil, nil)

	felt := 120
	cdi := 6.2
	mmi := 5.8
	eq := newTestEarthquake()
	eq.Tsunami = 1
	eq.Felt = &felt
	eq.CDI = &cdi
	eq.MMI = &mmi

	out := h.renderASCIIEarthquakeDetail(&eq)

	for _, want := range []string{
		"Earthquake Details",
		eq.Place,
		"TSUNAMI WARNING",
		eq.ID,
		eq.Network,
		"120 reports",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q; got %q", want, out)
		}
	}
}
