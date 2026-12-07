package generator

import (
	"reflect"
	"testing"
)

func TestExtractRegisteredPageRoutes(t *testing.T) {
	root := t.TempDir()
	writeGeneratorSource(t, root, `package main
func setup(r, admin, api Router) {
	r.Mount("/server/{admin_path}", admin)
	r.Mount("/api/{api_version}", api)
	r.Get("/", handler)
	r.Get("/healthz", handler)
	r.Get("/locales/{lang}.json", handler)
	r.Get("/weather/{location}", handler)
	r.Post("/theme", handler)
	r.Handle("/static/*", handler)
	r.Get("/server/metrics", handler)
	r.Get("/debug/vars", handler)
	r.Get("/api/{api_version}/weather", handler)
	r.Route("/debug", func(debug Router) { debug.Get("/health", handler) })
	admin.Get("/settings/weather", handler)
	admin.Post("/settings/weather", handler)
}
func registerHealthRoutes(r Router) { r.Get("/server/healthz", handler) }
func inspectRequest(r *http.Request) {
  r.Header.Get("Authorization")
  r.URL.Query().Get("current_password")
}
`)

	routes, err := ExtractRegisteredPageRoutes(root)
	if err != nil {
		t.Fatalf("ExtractRegisteredPageRoutes: %v", err)
	}
	want := []Route{
		{Method: "GET", Path: "/"},
		{Method: "GET", Path: "/healthz"},
		{Method: "GET", Path: "/server/healthz"},
		{Method: "GET", Path: "/server/{admin_path}/settings/weather"},
		{Method: "POST", Path: "/server/{admin_path}/settings/weather"},
		{Method: "GET", Path: "/static/*"},
		{Method: "HEAD", Path: "/static/*"},
		{Method: "POST", Path: "/theme"},
		{Method: "GET", Path: "/weather/{location}"},
	}
	if !reflect.DeepEqual(routes, want) {
		t.Fatalf("routes = %#v, want %#v", routes, want)
	}
}
