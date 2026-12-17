package route

type DebugRouteItem struct {
	Method  string `json:"method"`
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Handler string `json:"handler"`
}

type DebugRoutesResponse struct {
	Routes []DebugRouteItem `json:"routes"`
	Count  int              `json:"count"`
}
