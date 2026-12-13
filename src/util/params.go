package util

import (
	"fmt"
	"net/http"
	"strings"
)

const (
	// MaxForecastDays is the maximum number of forecast days available
	MaxForecastDays = 16
)

// ParseQueryParams parses query parameters for weather display formatting
func ParseQueryParams(r *http.Request) *RenderParams {
	params := &RenderParams{
		Format:   0,
		Units:    "auto",
		Language: "en",
		// Default: show 3 days (adaptive based on terminal width)
		Days: 3,
		// 0 = auto-detect based on content
		Width: 0,
	}

	query := r.URL.Query()

	// Parse wttr-compatible short flags, including combinations such as ?2mA.
	for key := range query {
		if query.Get(key) == "" {
			for _, char := range key {
				switch char {
				case '0':
					params.Days = 0
				case '1':
					params.Days = 1
				case '2':
					params.Days = 2
				case 'T':
					params.NoColors = true
				case 'F':
					params.NoFooter = true
				case 'm':
					params.Units = "metric"
				case 'u':
					params.Units = "imperial"
				case 'M':
					params.Units = "M"
				case 'q':
					params.Quiet = true
				case 'Q':
					params.SuperQuiet = true
				case 'n':
					params.Narrow = true
				case 'A':
					params.ForceANSI = true
				case 'd':
					params.StandardFont = true
				}
			}
		}
	}

	// Format parameters (0-4)
	if format := query.Get("format"); format != "" {
		switch format {
		case "0":
			params.Format = 0
		case "1":
			params.Format = 1
			// Format 1-4 always output plain text only
			params.NoColors = true
		case "2":
			params.Format = 2
			// Format 1-4 always output plain text only
			params.NoColors = true
		case "3":
			params.Format = 3
			// Format 1-4 always output plain text only
			params.NoColors = true
		case "4":
			params.Format = 4
			// Format 1-4 always output plain text only
			params.NoColors = true
		}
	}

	// Unit parameters - check if parameter exists
	if _, exists := query["u"]; exists {
		// USCS/Imperial
		params.Units = "imperial"
	} else if _, exists := query["m"]; exists {
		// Metric
		params.Units = "metric"
	} else if _, exists := query["M"]; exists {
		// SI (metric with m/s for wind)
		params.Units = "M"
	} else if units := query.Get("units"); units != "" {
		params.Units = units
	}

	// Days parameter with max capping
	if days := query.Get("days"); days != "" {
		requestedDays := parseIntSafe(days)
		if requestedDays < 0 {
			// Negative values become 0 (current only)
			requestedDays = 0
		}
		if requestedDays > MaxForecastDays {
			// Cap at max available days
			requestedDays = MaxForecastDays
		}
		params.Days = requestedDays
	}

	// Style options - check if parameter exists
	if _, exists := query["F"]; exists {
		// Hide footer
		params.NoFooter = true
	}
	if _, exists := query["n"]; exists {
		// Narrow format
		params.Narrow = true
	}
	if _, exists := query["q"]; exists {
		// Quiet mode
		params.Quiet = true
	}
	if _, exists := query["Q"]; exists {
		// Super quiet mode
		params.SuperQuiet = true
	}
	if _, exists := query["T"]; exists {
		// No terminal colors
		params.NoColors = true
	}
	if _, exists := query["A"]; exists {
		// Force ANSI/terminal output
		params.ForceANSI = true
	}

	// Check Accept header for text/plain (also disable colors)
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "text/plain") {
		params.NoColors = true
	}

	// Language
	if lang := query.Get("lang"); lang != "" {
		params.Language = lang
	}

	// Terminal width detection (for adaptive layout)
	// Priority: query param > User-Agent header > default
	if width := query.Get("width"); width != "" {
		// Manual width specification
		if w := parseIntSafe(width); w > 0 {
			params.Width = w
		}
	} else if width := query.Get("cols"); width != "" {
		// Alternative: cols parameter
		if w := parseIntSafe(width); w > 0 {
			params.Width = w
		}
	} else {
		// Try to parse from User-Agent (some terminal tools include columns info)
		// Example: curl/<version> (COLUMNS=120)
		userAgent := r.Header.Get("User-Agent")
		if strings.Contains(userAgent, "COLUMNS=") {
			parts := strings.Split(userAgent, "COLUMNS=")
			if len(parts) > 1 {
				colPart := strings.Split(parts[1], ")")[0]
				colPart = strings.Split(colPart, " ")[0]
				if w := parseIntSafe(colPart); w > 0 {
					params.Width = w
				}
			}
		}
	}

	return params
}

// parseIntSafe safely parses an integer, returning 0 on error
func parseIntSafe(s string) int {
	var i int
	_, _ = fmt.Sscanf(s, "%d", &i)
	return i
}

// GetUnits returns the appropriate units based on parameters and location
func GetUnits(params *RenderParams, countryCode string) string {
	// If units explicitly set, use them
	if params.Units != "auto" {
		return params.Units
	}

	// Auto-detect based on country
	// US uses imperial, rest of world uses metric
	if countryCode == "US" {
		return "imperial"
	}

	return "metric"
}
