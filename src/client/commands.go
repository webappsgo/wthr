package main

import (
	"flag"
	"fmt"
	"net/url"

	"github.com/webappsgo/wthr/src/common/urlutil"
)

// handleCurrentCommand handles the current weather command
func handleCurrentCommand(config *CLIConfig, args []string) error {
	flagSet := flag.NewFlagSet("current", flag.ContinueOnError)
	lat := flagSet.Float64("lat", 0, "Latitude")
	lon := flagSet.Float64("lon", 0, "Longitude")
	zip := flagSet.String("zip", "", "ZIP code")
	location := flagSet.String("location", "", "Location name")

	if err := flagSet.Parse(args); err != nil {
		return NewUsageError(err.Error())
	}

	// Build query parameters
	apiPath := config.GetAPIPath()
	path := buildWeatherPath(apiPath, "/weather", *lat, *lon, *zip, *location, config)
	if path == "" {
		return NewUsageError("must specify --lat/--lon, --zip, or --location (or configure a default location)")
	}

	// Make API request
	client := NewHTTPClient(config)
	var result map[string]interface{}
	if err := client.GetJSON(path, &result); err != nil {
		return err
	}

	// Format and print output
	formatter := NewFormatter(config.Output.Format, config.Output.Color == "no")
	fmt.Println(formatter.FormatWeatherCurrent(result))

	return nil
}

// handleForecastCommand handles the forecast command
func handleForecastCommand(config *CLIConfig, args []string) error {
	flagSet := flag.NewFlagSet("forecast", flag.ContinueOnError)
	lat := flagSet.Float64("lat", 0, "Latitude")
	lon := flagSet.Float64("lon", 0, "Longitude")
	zip := flagSet.String("zip", "", "ZIP code")
	location := flagSet.String("location", "", "Location name")
	days := flagSet.Int("days", 7, "Number of days (default: 7)")

	if err := flagSet.Parse(args); err != nil {
		return NewUsageError(err.Error())
	}

	// Build query parameters
	// Use /forecasts endpoint (alias for /weather/forecast)
	apiPath := config.GetAPIPath()
	path := buildWeatherPath(apiPath, "/forecasts", *lat, *lon, *zip, *location, config)
	if path == "" {
		return NewUsageError("must specify --lat/--lon, --zip, or --location (or configure a default location)")
	}
	path = withQueryParameter(path, "days", fmt.Sprint(*days))

	// Make API request
	client := NewHTTPClient(config)
	var result map[string]interface{}
	if err := client.GetJSON(path, &result); err != nil {
		return err
	}

	// Format and print output
	formatter := NewFormatter(config.Output.Format, config.Output.Color == "no")
	fmt.Println(formatter.FormatForecast(result))

	return nil
}

// handleAlertsCommand handles the alerts command
func handleAlertsCommand(config *CLIConfig, args []string) error {
	flagSet := flag.NewFlagSet("alerts", flag.ContinueOnError)
	lat := flagSet.Float64("lat", 0, "Latitude")
	lon := flagSet.Float64("lon", 0, "Longitude")
	zip := flagSet.String("zip", "", "ZIP code")
	location := flagSet.String("location", "", "Location name")

	if err := flagSet.Parse(args); err != nil {
		return NewUsageError(err.Error())
	}

	// Build query parameters
	apiPath := config.GetAPIPath()
	path := buildWeatherPath(apiPath, "/weather/alerts", *lat, *lon, *zip, *location, config)
	if path == "" {
		return NewUsageError("must specify --lat/--lon, --zip, or --location (or configure a default location)")
	}

	// Make API request
	client := NewHTTPClient(config)
	var result map[string]interface{}
	if err := client.GetJSON(path, &result); err != nil {
		return err
	}

	// Format and print output
	formatter := NewFormatter(config.Output.Format, config.Output.Color == "no")
	fmt.Println(formatter.FormatAlerts(result))

	return nil
}

// handleMoonCommand handles the moon phase command
func handleMoonCommand(config *CLIConfig, args []string) error {
	flagSet := flag.NewFlagSet("moon", flag.ContinueOnError)
	date := flagSet.String("date", "", "Date (YYYY-MM-DD, default: today)")

	if err := flagSet.Parse(args); err != nil {
		return NewUsageError(err.Error())
	}

	// Build query parameters
	apiPath := config.GetAPIPath()
	path := urlutil.BuildAPIURL("", apiPath+"/weather/moon", nil, nil)
	if *date != "" {
		path = withQueryParameter(path, "date", *date)
	}

	// Make API request
	client := NewHTTPClient(config)
	var result map[string]interface{}
	if err := client.GetJSON(path, &result); err != nil {
		return err
	}

	// Format and print output
	formatter := NewFormatter(config.Output.Format, config.Output.Color == "no")
	fmt.Println(formatter.FormatMoon(result))

	return nil
}

// handleHistoryCommand handles the historical weather command
func handleHistoryCommand(config *CLIConfig, args []string) error {
	flagSet := flag.NewFlagSet("history", flag.ContinueOnError)
	lat := flagSet.Float64("lat", 0, "Latitude")
	lon := flagSet.Float64("lon", 0, "Longitude")
	zip := flagSet.String("zip", "", "ZIP code")
	location := flagSet.String("location", "", "Location name")
	date := flagSet.String("date", "", "Date (YYYY-MM-DD)")

	if err := flagSet.Parse(args); err != nil {
		return NewUsageError(err.Error())
	}

	if *date == "" {
		return NewUsageError("--date is required for history command")
	}

	// Build query parameters
	// Use /weather/history endpoint
	apiPath := config.GetAPIPath()
	path := buildWeatherPath(apiPath, "/weather/history", *lat, *lon, *zip, *location, config)
	if path == "" {
		return NewUsageError("must specify --lat/--lon, --zip, or --location (or configure a default location)")
	}
	path = withQueryParameter(path, "date", *date)

	// Make API request
	client := NewHTTPClient(config)
	var result map[string]interface{}
	if err := client.GetJSON(path, &result); err != nil {
		return err
	}

	// Format and print output (reuse current weather formatter for historical data)
	formatter := NewFormatter(config.Output.Format, config.Output.Color == "no")
	fmt.Println(formatter.FormatWeatherCurrent(result))

	return nil
}

// buildWeatherPath builds a URL path with proper URL encoding
// Priority: lat/lon > zip > location > city_id (from env) > location (from config/env)
func buildWeatherPath(apiPath, endpoint string, lat, lon float64, zip, location string, config *CLIConfig) string {
	query := make(map[string]string)
	if lat != 0 && lon != 0 {
		query["lat"], query["lon"] = fmt.Sprintf("%f", lat), fmt.Sprintf("%f", lon)
	} else if zip != "" {
		query["zip"] = zip
	} else if location != "" {
		query["location"] = location
	} else if configured := config.GetDefaultLocation(); configured != "" {
		query["location"] = configured
	} else {
		return ""
	}
	return urlutil.BuildAPIURL("", apiPath+endpoint, nil, query)
}

func withQueryParameter(rawPath, key, value string) string {
	parsed, err := url.Parse(rawPath)
	if err != nil {
		return ""
	}
	query := parsed.Query()
	query.Set(key, value)
	params := make(map[string]string, len(query))
	for name := range query {
		params[name] = query.Get(name)
	}
	return urlutil.BuildAPIURL("", parsed.Path, nil, params)
}
