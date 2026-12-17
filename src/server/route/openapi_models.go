package route

import "encoding/json"

// OpenAPIDocumentResponse describes the generated public OpenAPI JSON document.
type OpenAPIDocumentResponse struct {
	OpenAPI    string                     `json:"openapi"`
	Info       OpenAPIInfo                `json:"info"`
	Servers    []OpenAPIServer            `json:"servers,omitempty"`
	Paths      map[string]json.RawMessage `json:"paths"`
	Components OpenAPIComponents          `json:"components,omitempty"`
	Tags       []json.RawMessage          `json:"tags,omitempty"`
}

type OpenAPIInfo struct {
	Title       string `json:"title"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

type OpenAPIServer struct {
	URL         string `json:"url"`
	Description string `json:"description,omitempty"`
}

type OpenAPIComponents struct {
	Schemas         map[string]json.RawMessage `json:"schemas,omitempty"`
	SecuritySchemes map[string]json.RawMessage `json:"securitySchemes,omitempty"`
}
