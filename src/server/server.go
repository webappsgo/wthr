package server

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/buildstamp"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Embed all templates and static files into the binary
// Following TEMPLATE.md specification lines 802-816

//go:embed all:template
var templatesFS embed.FS

//go:embed static/*
var staticFS embed.FS

// GetTemplatesFS returns the embedded templates filesystem
func GetTemplatesFS() embed.FS {
	return templatesFS
}

// GetStaticFS returns the embedded static files filesystem
func GetStaticFS() embed.FS {
	return staticFS
}

// GetStaticSubFS returns the static files as a sub-filesystem for http.FileServer
func GetStaticSubFS() (fs.FS, error) {
	return fs.Sub(staticFS, "static")
}

// RuntimeCSSAsset returns a URL keyed by the build and runtime CSS inputs.
func RuntimeCSSAsset() string {
	duration, warningDuration := 3, 5
	accent := ""
	if cfg := config.GetGlobalConfig(); cfg != nil {
		duration = cfg.Server.Notifications.WebUI.Duration
		warningDuration = cfg.Server.Notifications.WebUI.WarningDuration
		accent = cfg.Web.UI.Accent
	}
	stamp := fmt.Sprintf("%s:%d:%d:%s", buildstamp.Stamp(), duration, warningDuration, accent)
	digest := sha256.Sum256([]byte(stamp))
	return "/static/css/runtime.css?v=" + hex.EncodeToString(digest[:12])
}

// LoadTemplates loads all templates from the embedded filesystem
//
// The templates reference a shared set of helper functions (upper, lower,
// title, add, sub, t, tf). Placeholder implementations are registered here
// so parsing succeeds standalone; callers that need real i18n translation
// output should call Funcs() on the returned template to override "t"/"tf"
// with a translation-service-backed implementation before Execute.
// WeatherAQICategoryKey returns the localized message key for an API AQI category.
func WeatherAQICategoryKey(category string) string {
	switch category {
	case "Good":
		return "weather.aqi_category.good"
	case "Moderate":
		return "weather.aqi_category.moderate"
	case "Unhealthy for Sensitive Groups":
		return "weather.aqi_category.sensitive_groups"
	case "Unhealthy":
		return "weather.aqi_category.unhealthy"
	case "Very Unhealthy":
		return "weather.aqi_category.very_unhealthy"
	case "Hazardous":
		return "weather.aqi_category.hazardous"
	default:
		return "weather.aqi_category.unknown"
	}
}

func LoadTemplates() (*template.Template, error) {
	funcMap := template.FuncMap{
		"upper":     strings.ToUpper,
		"lower":     strings.ToLower,
		"nextTheme": NextTheme,
		"dict":      TemplateDict,
		// Placeholder: main registers the real {baseurl}-aware path helper
		"path":                  func(p string) string { return p },
		"asset":                 buildstamp.Asset,
		"runtimeCSSAsset":       RuntimeCSSAsset,
		"timestampRFC3339":      func(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) },
		"weatherAQICategoryKey": WeatherAQICategoryKey,
		"formatTimestamp":       func(value time.Time, _ string) string { return value.UTC().Format(time.RFC3339) },
		"title":                 func(s string) string { return cases.Title(language.English).String(s) },
		"add": func(a, b int) int {
			return a + b
		},
		"sub": func(a, b int) int {
			return a - b
		},
		"t": func(_, key string) string {
			return key
		},
		"tp": func(_, key string, _ int) string {
			return key
		},
		"tf": func(_, key string, _ ...string) string {
			return key
		},
	}
	tmpl := template.New("").Funcs(funcMap)
	err := fs.WalkDir(templatesFS, "template", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || !strings.HasSuffix(name, ".tmpl") {
			return walkErr
		}
		content, err := fs.ReadFile(templatesFS, name)
		if err != nil {
			return err
		}
		templateName := strings.TrimPrefix(name, "template/")
		text := string(content)
		if !strings.Contains(text, "{{define ") {
			text = fmt.Sprintf("{{define %q}}%s{{end}}", templateName, text)
		}
		_, err = tmpl.Parse(text)
		return err
	})
	if err != nil {
		return nil, err
	}
	return tmpl, nil
}
