package middleware

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestContentNegotiation(t *testing.T) {
	jsonHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ok":true,"data":{"ok":true}}`))
	})
	errHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false}`))
	})
	htmlHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<p>hi</p>`))
	})
	badJSON := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{nope`))
	})
	binaryHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte{0x00, 0x01, 0x02})
	})

	tests := []struct {
		name     string
		h        http.Handler
		path     string
		accept   string
		wantCT   string
		wantBody string
		wantCode int
	}{
		{"accept text/plain uses text serializer", jsonHandler, "/api/v1/x", "text/plain", "text/plain; charset=utf-8", "OK: Retrieved successfully\nok: true\n", 200},
		{"txt extension uses text serializer", jsonHandler, "/api/v1/x.txt", "", "text/plain; charset=utf-8", "OK: Retrieved successfully\nok: true\n", 200},
		{"json accept untouched", jsonHandler, "/api/v1/x", "application/json", "application/json; charset=utf-8", `{"ok":true,"data":{"ok":true}}`, 200},
		{"non-api path untouched", jsonHandler, "/server/x", "text/plain", "application/json; charset=utf-8", `{"ok":true,"data":{"ok":true}}`, 200},
		{"error status uses error text mapping", errHandler, "/api/v1/x", "text/plain", "text/plain; charset=utf-8", "ERROR: INTERNAL_ERROR: Request failed\n", 404},
		{"html passes through", htmlHandler, "/api/v1/x", "text/plain", "text/html; charset=utf-8", `<p>hi</p>`, 200},
		{"invalid json verbatim", badJSON, "/api/v1/x", "text/plain", "application/json", `{nope`, 200},
		{"json beats text", jsonHandler, "/api/v1/x", "application/json, text/plain", "application/json; charset=utf-8", `{"ok":true,"data":{"ok":true}}`, 200},
		{"q zero is not explicit text", jsonHandler, "/api/v1/x", "text/plain;q=0", "application/json; charset=utf-8", `{"ok":true,"data":{"ok":true}}`, 200},
		{"jsonp is not json", jsonHandler, "/api/v1/x", "application/jsonp", "application/json; charset=utf-8", `{"ok":true,"data":{"ok":true}}`, 200},
		{"binary response stays binary", binaryHandler, "/api/v1/binary", "text/plain", "application/octet-stream", string([]byte{0x00, 0x01, 0x02}), 200},
	}
	for index, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			router := chi.NewRouter()
			registry := serverroute.NewRegistry(router, nil)
			responseShape := struct {
				OK   bool `json:"ok"`
				Data struct {
					OK bool `json:"ok"`
				} `json:"data"`
			}{}
			route := serverroute.Route{Method: http.MethodGet, Path: tt.path, Auth: "none", Handler: http.HandlerFunc(tt.h.ServeHTTP), Response: responseShape}
			if strings.HasPrefix(tt.path, "/api/") {
				route.Kind = serverroute.KindAPI
				route.OperationID = "testContentNegotiation" + strconv.Itoa(index)
				route.Summary = "Test content negotiation"
				route.Listed = true
			} else {
				route.Kind = serverroute.KindPage
			}
			if err := registry.Add(route); err != nil {
				t.Fatalf("register test route: %v", err)
			}
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.accept != "" {
				req.Header.Set("Accept", tt.accept)
			}
			w := httptest.NewRecorder()
			ContentNegotiation(router).ServeHTTP(w, req)
			if w.Code != tt.wantCode {
				t.Errorf("status = %d, want %d", w.Code, tt.wantCode)
			}
			if ct := w.Header().Get("Content-Type"); ct != tt.wantCT {
				t.Errorf("Content-Type = %q, want %q", ct, tt.wantCT)
			}
			if w.Body.String() != tt.wantBody {
				t.Errorf("body = %q, want %q", w.Body.String(), tt.wantBody)
			}
		})
	}
}

func TestContentNegotiationUsesRouteTextContractAndSafeRedaction(t *testing.T) {
	type stats struct {
		Requests int `json:"requests"`
	}
	type response struct {
		Name  string `json:"name"`
		Stats stats  `json:"stats"`
		URL   string `json:"url"`
	}
	router := chi.NewRouter()
	registry := serverroute.NewRegistry(router, nil)
	err := registry.Add(serverroute.Route{
		Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/v1/status",
		OperationID: "getStatus", Summary: "Get status", Auth: "none", Listed: true,
		Response: response{}, Message: "Status retrieved",
		Handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Request-ID", "request-123")
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(`{"ok":true,"data":{"url":"https://example.test/status?token=secret&safe=ok","stats":{"requests":12},"name":"operational"}}`))
		},
	})
	if err != nil {
		t.Fatalf("register status route: %v", err)
	}
	handler := PublicOutputSanitizer()(ContentNegotiation(router))
	request := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	request.Header.Set("Accept", "text/plain")
	responseRecorder := httptest.NewRecorder()
	handler.ServeHTTP(responseRecorder, request)
	want := "OK: Status retrieved\nname: operational\nstats.requests: 12\nurl: https://example.test/status?safe=ok\n"
	if responseRecorder.Code != http.StatusOK || responseRecorder.Body.String() != want {
		t.Fatalf("response = %d %q, want 200 %q", responseRecorder.Code, responseRecorder.Body.String(), want)
	}
	if responseRecorder.Header().Get("X-Request-ID") != "request-123" {
		t.Errorf("request ID header = %q, want preserved request-123", responseRecorder.Header().Get("X-Request-ID"))
	}
	if strings.Contains(responseRecorder.Body.String(), "token=secret") {
		t.Fatal("text response exposed a secret query value")
	}
	err = registry.Add(serverroute.Route{
		Method: http.MethodGet, Kind: serverroute.KindAPI, Path: "/api/v1/primary",
		OperationID: "getPrimary", Summary: "Get primary", Auth: "none", Listed: true,
		Response: response{}, Primary: "name",
		Handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(`{"ok":true,"data":{"name":"operational","stats":{"requests":12},"url":"https://example.test/"}}`))
		},
	})
	if err != nil {
		t.Fatalf("register primary route: %v", err)
	}
	primary := httptest.NewRecorder()
	primaryRequest := httptest.NewRequest(http.MethodGet, "/api/v1/primary", nil)
	primaryRequest.Header.Set("Accept", "text/plain")
	handler.ServeHTTP(primary, primaryRequest)
	if primary.Body.String() != "operational\n" {
		t.Fatalf("primary text = %q, want bare primary value", primary.Body.String())
	}
}

func TestContentNegotiationFlushCommits(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"a":1}`))
		w.(http.Flusher).Flush()
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/x", nil)
	req.Header.Set("Accept", "text/plain")
	w := httptest.NewRecorder()
	ContentNegotiation(h).ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), `"a"`) {
		t.Errorf("body lost after flush: %q", w.Body.String())
	}
}
