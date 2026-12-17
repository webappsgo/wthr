package route

import "encoding/json"

// GraphQLRequest carries one POST query transport request.
type GraphQLRequest struct {
	Query         string                 `json:"query"`
	Variables     map[string]interface{} `json:"variables,omitempty"`
	OperationName string                 `json:"operationName,omitempty"`
}

// GraphQLResponse is the raw response returned by the GraphQL transport.
type GraphQLResponse struct {
	Data   map[string]interface{} `json:"data"`
	Errors []GraphQLError         `json:"errors,omitempty"`
}

// GraphQLError describes one GraphQL execution error.
type GraphQLError struct {
	Message    string                 `json:"message"`
	Locations  []GraphQLLocation      `json:"locations,omitempty"`
	Path       []interface{}          `json:"path,omitempty"`
	Extensions map[string]interface{} `json:"extensions,omitempty"`
}

// GraphQLLocation identifies a source position for an execution error.
type GraphQLLocation struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// MCPRequest is a JSON-RPC request sent to the MCP transport.
type MCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Meta    json.RawMessage `json:"_meta"`
}

// MCPResponse is one JSON-RPC response envelope.
type MCPResponse struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      interface{} `json:"id"`
	Result  interface{} `json:"result,omitempty"`
	Error   *MCPError   `json:"error,omitempty"`
}

type MCPHelpTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type MCPHelpAuth struct {
	Scheme string `json:"scheme"`
}

type MCPHelpResponse struct {
	Enabled bool          `json:"enabled"`
	URL     string        `json:"url"`
	Aliases []string      `json:"aliases"`
	Auth    MCPHelpAuth   `json:"auth"`
	Tools   []MCPHelpTool `json:"tools"`
	Project string        `json:"project"`
}

// MCPError describes one JSON-RPC protocol error.
type MCPError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}
