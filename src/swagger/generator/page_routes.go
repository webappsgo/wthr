package generator

import (
	"sort"

	serverroute "github.com/webappsgo/wthr/src/server/route"
)

// ExtractRegisteredAPIRoutes returns API and internal route values from the canonical route catalog.
func ExtractRegisteredAPIRoutes(_ string) ([]Route, error) {
	var routes []Route
	for _, definition := range serverroute.Catalog() {
		if definition.Route.Kind != serverroute.KindAPI && definition.Route.Kind != serverroute.KindInternal {
			continue
		}
		routes = append(routes, definition.Route)
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path == routes[j].Path {
			return routes[i].Method < routes[j].Method
		}
		return routes[i].Path < routes[j].Path
	})
	return routes, nil
}

// ExtractRegisteredPageRoutes returns PAGE route values from the canonical route catalog.
func ExtractRegisteredPageRoutes(_ string) ([]Route, error) {
	var routes []Route
	for _, definition := range serverroute.Catalog() {
		if definition.Route.Kind != serverroute.KindPage {
			continue
		}
		routes = append(routes, definition.Route)
		if definition.Route.Method == "GET" {
			head := definition.Route
			head.Method = "HEAD"
			routes = append(routes, head)
		}
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Path == routes[j].Path {
			return routes[i].Method < routes[j].Method
		}
		return routes[i].Path < routes[j].Path
	})
	return routes, nil
}
