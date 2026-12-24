package urlutil

import (
	"net/url"
	"strings"
)

// BuildAPIURL constructs an API URL with encoded path and query parameters.
func BuildAPIURL(baseURL, path string, pathParams map[string]string, queryParams map[string]string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	encodedPath := path
	for key, value := range pathParams {
		encodedPath = strings.ReplaceAll(encodedPath, "{"+key+"}", url.PathEscape(value))
	}
	basePath := strings.TrimSuffix(u.EscapedPath(), "/")
	encodedPath = basePath + encodedPath
	decodedPath, err := url.PathUnescape(encodedPath)
	if err != nil {
		return ""
	}
	u.Path = decodedPath
	u.RawPath = encodedPath
	if len(queryParams) > 0 {
		query := u.Query()
		for key, value := range queryParams {
			query.Set(key, value)
		}
		u.RawQuery = query.Encode()
	}
	return u.String()
}

// EncodePathSegment encodes one path segment.
func EncodePathSegment(segment string) string { return url.PathEscape(segment) }

// EncodeQueryValue encodes one query value.
func EncodeQueryValue(value string) string { return url.QueryEscape(value) }

// BuildQueryString encodes query parameters in deterministic key order.
func BuildQueryString(params map[string]string) string {
	query := url.Values{}
	for key, value := range params {
		query.Set(key, value)
	}
	return query.Encode()
}
