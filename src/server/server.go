package server

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	humanformat "github.com/webappsgo/wthr/src/common/format"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/buildstamp"
	"github.com/webappsgo/wthr/src/util"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Embed all templates and static files into the binary
// Following AI.md specification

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

func templateFuncMap() template.FuncMap {
	return template.FuncMap{
		"upper":     strings.ToUpper,
		"lower":     strings.ToLower,
		"nextTheme": NextTheme,
		"dict":      TemplateDict,
		// Placeholder: main registers the real {baseurl}-aware path helper
		"path":                  func(p string) string { return p },
		"destination":           func(value string) string { return value },
		"asset":                 buildstamp.Asset,
		"runtimeCSSAsset":       RuntimeCSSAsset,
		"timestampRFC3339":      func(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) },
		"weatherAQICategoryKey": WeatherAQICategoryKey,
		"formatTimestamp":       func(value interface{}, kind string) string { return util.FormatTimestampValue(nil, value, kind) },
		"formatNumber":          humanformat.Number,
		"formatPercent":         humanformat.Percent,
		"formatCount":           humanformat.Count,
		"formatSize":            humanformat.Size,
		"formatDuration":        humanformat.Duration,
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
}

// LoadTemplates returns one public page template set for lightweight callers
// that need the common helpers and components.
func LoadTemplates() (*template.Template, error) {
	return LoadTemplateSetWithFuncs("page/index.tmpl", nil)
}

// LoadTemplateSet loads the shared base, one selected layout, all partials and
// exactly one page template from the embedded filesystem.
func LoadTemplateSet(pageName string) (*template.Template, error) {
	return LoadTemplateSetWithFuncs(pageName, nil)
}

// LoadTemplateSetWithFuncs is LoadTemplateSet with caller-provided helpers.
func LoadTemplateSetWithFuncs(pageName string, overrides template.FuncMap) (*template.Template, error) {
	return LoadTemplateSetFromFS(templatesFS, "template", pageName, overrides)
}

// LoadTemplateSetFromFS parses one page from fsys, for debug-mode template
// reloads that read the source tree rather than the embedded copy.
func LoadTemplateSetFromFS(fsys fs.FS, rootDir, pageName string, overrides template.FuncMap) (*template.Template, error) {
	pageName = path.Clean(strings.TrimPrefix(pageName, "/"))
	if !isPageTemplateName(pageName) {
		return nil, fmt.Errorf("invalid page template name %q", pageName)
	}
	rootDir = path.Clean(rootDir)
	if rootDir == "." {
		rootDir = ""
	}
	joinRoot := func(name string) string {
		if rootDir == "" {
			return name
		}
		return path.Join(rootDir, name)
	}
	pagePath := joinRoot(pageName)
	if info, err := fs.Stat(fsys, pagePath); err != nil || info.IsDir() {
		return nil, fmt.Errorf("page template %q is unavailable", pageName)
	}
	layout := pageLayout(pageName)
	files := []string{
		joinRoot("layout/base.tmpl"),
		joinRoot("layout/" + layout + ".tmpl"),
	}
	for _, root := range []string{"partial", "component"} {
		if err := fs.WalkDir(fsys, joinRoot(root), func(name string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil || entry.IsDir() || !strings.HasSuffix(name, ".tmpl") {
				return walkErr
			}
			files = append(files, name)
			return nil
		}); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	files = append(files, pagePath)
	sort.Strings(files[2 : len(files)-1])
	funcs := templateFuncMap()
	for name, function := range overrides {
		funcs[name] = function
	}
	return template.New("base").Funcs(funcs).ParseFS(fsys, files...)
}

// TemplatePageNames enumerates the server-rendered page files in the embedded
// filesystem, excluding layouts, partials, components and email templates.
func TemplatePageNames() ([]string, error) {
	var names []string
	err := fs.WalkDir(templatesFS, "template", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || !strings.HasSuffix(name, ".tmpl") {
			return walkErr
		}
		pageName := strings.TrimPrefix(name, "template/")
		if isPageTemplateName(pageName) {
			names = append(names, pageName)
		}
		return nil
	})
	sort.Strings(names)
	return names, err
}

func isPageTemplateName(name string) bool {
	if !strings.HasSuffix(name, ".tmpl") || strings.HasPrefix(name, "../") {
		return false
	}
	return strings.HasPrefix(name, "page/") || strings.HasPrefix(name, "admin/") || name == "admin_channels.tmpl" || name == "template_editor.tmpl"
}

func pageLayout(name string) string {
	if name == "admin/maintenance_shell.tmpl" {
		return "maintenance_shell"
	}
	if name == "page/dashboard.tmpl" || strings.HasPrefix(name, "page/user/") {
		return "account"
	}
	if strings.HasPrefix(name, "admin/") && name != "admin/login.tmpl" && name != "admin/setup_token.tmpl" {
		return "admin"
	}
	if name == "admin_channels.tmpl" || name == "template_editor.tmpl" {
		return "admin"
	}
	return "public"
}

// IsAdminPageTemplate reports whether a page uses the admin shell.
func IsAdminPageTemplate(name string) bool {
	return pageLayout(name) == "admin" || pageLayout(name) == "maintenance_shell"
}
