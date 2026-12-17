package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/service"
)

func newSevereWeatherTestContext(target string) (*http.Request, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	return req, w
}

func TestSevereWeatherAlertResponseKeepsTypedGeoJSONAndParameters(t *testing.T) {
	alert := service.Alert{
		Parameters: map[string]interface{}{
			"VTEC":      []interface{}{"/O.NEW.KOKX.TO.W.0001.240101T1200Z/"},
			"certainty": "Observed",
		},
		Geometry: map[string]interface{}{
			"type":        "Polygon",
			"coordinates": []interface{}{[]interface{}{[]interface{}{-74.0, 40.0}, []interface{}{-73.0, 41.0}}},
		},
	}

	response := severeWeatherAlertResponse(alert)
	if got := response.Parameters["VTEC"]; len(got) != 1 || got[0] != "/O.NEW.KOKX.TO.W.0001.240101T1200Z/" {
		t.Fatalf("VTEC parameters = %#v", got)
	}
	if got := response.Parameters["certainty"]; len(got) != 1 || got[0] != "Observed" {
		t.Fatalf("certainty parameters = %#v", got)
	}
	if response.Geometry == nil || response.Geometry.Type != "Polygon" {
		t.Fatalf("geometry = %#v, want typed Polygon", response.Geometry)
	}

	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal typed alert: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode typed alert: %v", err)
	}
	geometry := decoded["geometry"].(map[string]interface{})
	coordinates := geometry["coordinates"].([]interface{})
	polygon := coordinates[0].([]interface{})
	point := polygon[0].([]interface{})
	if point[0] != -74.0 || point[1] != 40.0 {
		t.Fatalf("GeoJSON coordinates = %#v, want numeric coordinate arrays", coordinates)
	}
	var _ = response
}

// GetSevereWeatherData short-circuits with an error when the handler or its
// severe weather service is nil, before ever calling a live service.
func TestSevereWeatherHandler_GetSevereWeatherData_NilHandler(t *testing.T) {
	var h *SevereWeatherHandler
	data, err := h.GetSevereWeatherData("New York")
	if err == nil {
		t.Fatal("expected an error for nil handler")
	}
	if data != nil {
		t.Fatalf("expected nil data, got %v", data)
	}
}

func TestSevereWeatherHandler_GetSevereWeatherData_NilService(t *testing.T) {
	h := NewSevereWeatherHandler(nil, nil, nil)
	data, err := h.GetSevereWeatherData("New York")
	if err == nil {
		t.Fatal("expected an error for nil severe weather service")
	}
	if data != nil {
		t.Fatalf("expected nil data, got %v", data)
	}
}

// When a location is supplied but the weather service is nil, GetSevereWeatherData
// must fail before dereferencing the nil weatherService.
func TestSevereWeatherHandler_GetSevereWeatherData_NilWeatherService(t *testing.T) {
	h := NewSevereWeatherHandler(service.NewSevereWeatherService(), nil, nil)
	data, err := h.GetSevereWeatherData("Chicago")
	if err == nil {
		t.Fatal("expected an error for nil weather service when a location is given")
	}
	if data != nil {
		t.Fatalf("expected nil data, got %v", data)
	}
}

func TestSevereWeatherHandler_RequestRendersNegotiatedLocationResults(t *testing.T) {
	for _, filter := range []string{"", "hurricanes", "tornadoes", "storms", "winter", "floods", "invalid"} {
		t.Run(filter, func(t *testing.T) {
			target := "/severe-weather?location=40,-74&distance=25"
			if filter != "" {
				target += "&type=" + filter
			}
			r, w := newSevereWeatherTestContext(target)
			r.Header.Set("Accept", "application/json")
			ctx, cancel := context.WithCancel(r.Context())
			cancel()
			r = r.WithContext(ctx)
			h := NewSevereWeatherHandler(service.NewSevereWeatherService(), service.NewLocationEnhancer(nil), nil)
			h.HandleSevereWeatherRequest(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Header().Get("Content-Type"), "application/json") || !strings.Contains(w.Body.String(), "40.0000") {
				t.Fatalf("response headers/body = %v %s; want JSON with resolved coordinates", w.Header(), w.Body.String())
			}
		})
	}
}

// HandleAlertByIDAPI validates the id path param before touching the (here
// nil) severeWeatherService.
func TestSevereWeatherHandler_HandleAlertByIDAPI_MissingID(t *testing.T) {
	h := NewSevereWeatherHandler(nil, nil, nil)
	r, w := newSevereWeatherTestContext("/api/v1/severe-weather/")

	h.HandleAlertByIDAPI(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusBadRequest, w.Body.String())
	}
}

func TestSevereWeatherHandler_HandleSevereWeatherByType(t *testing.T) {
	types := []string{"hurricanes", "tornadoes", "storms", "winter", "floods"}
	for _, alertType := range types {
		t.Run(alertType, func(t *testing.T) {
			r, w := newSevereWeatherTestContext("/severe-weather/" + alertType + "/40,-74")
			r.Header.Set("Accept", "application/json")
			ctx, cancel := context.WithCancel(r.Context())
			cancel()
			r = r.WithContext(ctx)
			routeContext := chi.NewRouteContext()
			routeContext.URLParams.Add("type", alertType)
			routeContext.URLParams.Add("location", "40,-74")
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, routeContext))

			h := NewSevereWeatherHandler(service.NewSevereWeatherService(), nil, nil)
			h.HandleSevereWeatherByType(w, r)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusOK, w.Body.String())
			}
			if got := w.Header().Get("Content-Type"); !strings.Contains(got, "application/json") {
				t.Errorf("Content-Type = %q, want JSON", got)
			}
		})
	}

	t.Run("unknown type", func(t *testing.T) {
		r, w := newSevereWeatherTestContext("/severe-weather/unknown/40,-74")
		ctx, cancel := context.WithCancel(r.Context())
		cancel()
		r = r.WithContext(ctx)
		routeContext := chi.NewRouteContext()
		routeContext.URLParams.Add("type", "unknown")
		routeContext.URLParams.Add("location", "40,-74")
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, routeContext))
		h := NewSevereWeatherHandler(service.NewSevereWeatherService(), nil, nil)

		h.HandleSevereWeatherByType(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d; body=%s", w.Code, http.StatusBadRequest, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "Invalid alert type") {
			t.Errorf("body = %q, want invalid alert type message", w.Body.String())
		}
	})
}

func TestSevereWeatherHandler_renderConsoleOutput(t *testing.T) {
	h := NewSevereWeatherHandler(service.NewSevereWeatherService(), nil, nil)

	t.Run("no active alerts", func(t *testing.T) {
		data := &service.SevereWeatherData{}
		out := h.renderConsoleOutput(data, "")
		if !strings.Contains(out, "No active severe weather alerts") {
			t.Errorf("output = %q, want it to mention no active alerts", out)
		}
	})

	t.Run("with location and mixed alert types", func(t *testing.T) {
		data := &service.SevereWeatherData{
			Hurricanes: []service.Storm{
				{
					Name:           "Hurricane Test",
					Classification: "Hurricane",
					WindSpeed:      120,
					Pressure:       950,
					Latitude:       25.0,
					Longitude:      -80.0,
					DistanceMiles:  150,
					MovementSpeed:  10,
					MovementDir:    "NW",
				},
			},
			TornadoWarnings: []service.Alert{
				{ID: "t1", Event: "Tornado Warning", AreaDesc: "Test County", Severity: "Extreme", Urgency: "Immediate", Headline: "Take shelter now", Expires: "2026-01-15T18:00:00Z"},
			},
			SevereStorms: []service.Alert{
				{ID: "s1", Event: "Severe Thunderstorm Warning", AreaDesc: "Test County", Severity: "Severe", Urgency: "Expected"},
			},
			WinterStorms: []service.Alert{
				{ID: "w1", Event: "Winter Storm Warning", AreaDesc: "Test County", Severity: "Moderate", Urgency: "Expected"},
			},
			FloodWarnings: []service.Alert{
				{ID: "f1", Event: "Flood Warning", AreaDesc: "Test County", Severity: "Moderate", Urgency: "Expected"},
			},
			OtherAlerts: []service.Alert{
				{ID: "o1", Event: "Special Weather Statement", AreaDesc: "Test County", Severity: "Minor", Urgency: "Future"},
			},
		}
		out := h.renderConsoleOutput(data, "Testville")
		for _, want := range []string{
			"Location: Testville",
			"HURRICANES",
			"Hurricane Test",
			"TORNADO WARNINGS",
			"Tornado Warning",
			"SEVERE THUNDERSTORM WARNINGS",
			"WINTER STORM WARNINGS",
			"FLOOD WARNINGS",
			"OTHER ALERTS",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("output missing %q", want)
			}
		}
	})
}

func TestSevereWeatherHandler_formatAlert(t *testing.T) {
	h := NewSevereWeatherHandler(service.NewSevereWeatherService(), nil, nil)

	t.Run("short headline is kept as-is", func(t *testing.T) {
		alert := service.Alert{
			Event:    "Tornado Warning",
			AreaDesc: "Test County",
			Severity: "Extreme",
			Urgency:  "Immediate",
			Headline: "Short headline",
			Expires:  "2026-01-15T18:00:00Z",
		}
		out := h.formatAlert(alert)
		if !strings.Contains(out, "Tornado Warning") {
			t.Errorf("output missing event: %q", out)
		}
		if !strings.Contains(out, "Short headline") {
			t.Errorf("output missing headline: %q", out)
		}
		if !strings.Contains(out, "Expires: 2026-01-15T18:00:00Z") {
			t.Errorf("output missing expires: %q", out)
		}
	})

	t.Run("long headline is truncated", func(t *testing.T) {
		longHeadline := strings.Repeat("a", 100)
		alert := service.Alert{
			Event:    "Severe Thunderstorm Warning",
			AreaDesc: "Test County",
			Severity: "Severe",
			Urgency:  "Expected",
			Headline: longHeadline,
		}
		out := h.formatAlert(alert)
		if strings.Contains(out, longHeadline) {
			t.Errorf("expected long headline to be truncated, got full headline in output")
		}
		if !strings.Contains(out, "...") {
			t.Errorf("expected truncation ellipsis in output: %q", out)
		}
	})

	t.Run("no expires omits the expires line", func(t *testing.T) {
		alert := service.Alert{
			Event:    "Flood Warning",
			AreaDesc: "Test County",
			Severity: "Moderate",
			Urgency:  "Expected",
		}
		out := h.formatAlert(alert)
		if strings.Contains(out, "Expires:") {
			t.Errorf("did not expect an Expires line when Expires is empty: %q", out)
		}
	})
}
