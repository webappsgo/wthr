package handler

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

// AdminBrandingHandler manages the branding and SEO area file.
type AdminBrandingHandler struct{}

// NewAdminBrandingHandler creates the server branding handler.
func NewAdminBrandingHandler() *AdminBrandingHandler {
	return &AdminBrandingHandler{}
}

// Show renders the server branding and SEO settings page.
func (h *AdminBrandingHandler) Show(w http.ResponseWriter, r *http.Request) {
	branding, seo, accent := currentBrandingSettings()
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_branding.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":          Translate(r, "admin.branding.title"),
		"page":           "branding",
		"breadcrumb":     Translate(r, "admin.branding.title"),
		"Branding":       branding,
		"HeaderContent":  operatorBodyForDisplay(branding.Content.Header.Body),
		"AboutContent":   operatorBodyForDisplay(branding.Content.About.Body),
		"PrivacyContent": operatorBodyForDisplay(branding.Content.Privacy.Body),
		"FooterContent":  operatorBodyForDisplay(branding.Content.Footer.Body),
		"TermsContent":   operatorBodyForDisplay(branding.Content.Terms.Body),
		"SEO":            seo,
		"Accent":         accent,
		"MetaTagsText":   formatMetaTags(seo.MetaTags),
		"flash":          TakeFlash(w, r),
	}))
}

// Get returns the current branding and SEO configuration.
func (h *AdminBrandingHandler) Get(w http.ResponseWriter, r *http.Request) {
	branding, seo, accent := currentBrandingSettings()
	ui := config.UIConfig{Theme: "dark", Accent: accent}
	if cfg := config.GetGlobalConfig(); cfg != nil {
		ui = cfg.Web.UI
	}
	settings, err := brandingSettingsResponse(branding, seo, ui)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}
	RespondData(w, r, settings)
}

// Update accepts a no-JavaScript admin form submission or an API patch and
// persists the settings to server.d/branding.yml.
func (h *AdminBrandingHandler) Update(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		respondBrandingUpdateError(w, r, fmt.Errorf("global config is not initialized"))
		return
	}

	if wantsFormSubmission(r) {
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		var parseErr error
		if strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") {
			parseErr = r.ParseMultipartForm(1 << 20)
			if r.MultipartForm != nil {
				defer func() { _ = r.MultipartForm.RemoveAll() }()
			}
		} else {
			parseErr = r.ParseForm()
		}
		if parseErr != nil {
			respondBrandingUpdateError(w, r, fmt.Errorf("parse branding form: %w", parseErr))
			return
		}
		if err := updateBrandingFromForm(cfg, r); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/branding"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		if err := saveBrandingUploads(cfg, r); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/branding"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
	} else if err := updateBrandingFromJSON(cfg, w, r); err != nil {
		respondBrandingUpdateError(w, r, err)
		return
	}

	config.ValidateBrandingConfig(cfg)
	if err := config.SaveBrandingArea(cfg); err != nil {
		respondBrandingUpdateError(w, r, &brandingAPIError{status: http.StatusInternalServerError, err: fmt.Errorf("save branding settings: %w", err)})
		return
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/branding"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	settings, err := brandingSettingsResponse(cfg.Server.Branding, cfg.Server.SEO, cfg.Web.UI)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.failed_to_load_settings"))
		return
	}
	RespondSuccessData(w, r, route.AdminBrandingUpdateResponse{
		Message: Translate(r, "admin.web.branding_updated_message"), Branding: settings.Branding,
		SEO: settings.SEO, Web: settings.Web,
	})
}

func brandingSettingsResponse(branding config.BrandingConfig, seo config.SEOConfig, ui config.UIConfig) (route.AdminBrandingResponse, error) {
	content := func(value config.OperatorPageContentConfig) (route.AdminOperatorContent, error) {
		body, err := json.Marshal(value.Body)
		if err != nil {
			return route.AdminOperatorContent{}, err
		}
		return route.AdminOperatorContent{Format: value.Format, Body: body}, nil
	}
	header, err := content(branding.Content.Header)
	if err != nil {
		return route.AdminBrandingResponse{}, fmt.Errorf("encode branding header: %w", err)
	}
	about, err := content(branding.Content.About)
	if err != nil {
		return route.AdminBrandingResponse{}, fmt.Errorf("encode branding about: %w", err)
	}
	privacy, err := content(branding.Content.Privacy)
	if err != nil {
		return route.AdminBrandingResponse{}, fmt.Errorf("encode branding privacy: %w", err)
	}
	footer, err := content(branding.Content.Footer)
	if err != nil {
		return route.AdminBrandingResponse{}, fmt.Errorf("encode branding footer: %w", err)
	}
	terms, err := content(branding.Content.Terms)
	if err != nil {
		return route.AdminBrandingResponse{}, fmt.Errorf("encode branding terms: %w", err)
	}
	custom := make([]route.AdminVerificationMeta, 0, len(seo.Verification.Custom))
	for _, value := range seo.Verification.Custom {
		custom = append(custom, route.AdminVerificationMeta{Name: value.Name, Property: value.Property, Content: value.Content})
	}
	return route.AdminBrandingResponse{
		Branding: route.AdminBrandingValues{
			Title: branding.Title, Tagline: branding.Tagline, Description: branding.Description,
			Favicon: branding.Favicon, Logo: branding.Logo,
			Content: route.AdminBrandingContent{Header: header, About: about, Privacy: privacy, Footer: footer, Terms: terms},
		},
		SEO: route.AdminSEOValues{
			Keywords: seo.Keywords, Author: seo.Author, OGImage: seo.OGImage, TwitterHandle: seo.TwitterHandle,
			TitleSeparator: seo.TitleSeparator, MetaTags: seo.MetaTags, Canonical: seo.Canonical, Noindex: seo.Noindex,
			OpenGraph:    route.AdminOpenGraph{Enabled: seo.OpenGraph.Enabled, Type: seo.OpenGraph.Type, SiteName: seo.OpenGraph.SiteName},
			Twitter:      route.AdminTwitterCard{Enabled: seo.Twitter.Enabled, Card: seo.Twitter.Card, Creator: seo.Twitter.Creator},
			Verification: route.AdminVerification{Google: seo.Verification.Google, Bing: seo.Verification.Bing, Yandex: seo.Verification.Yandex, Baidu: seo.Verification.Baidu, Pinterest: seo.Verification.Pinterest, Facebook: seo.Verification.Facebook, Custom: custom},
			Sitemap:      route.AdminSitemap{MaxURLs: seo.Sitemap.MaxURLs, IncludeImages: seo.Sitemap.IncludeImages},
			Feed:         route.AdminFeed{MaxItems: seo.Feed.MaxItems, Title: seo.Feed.Title},
		},
		Web: route.AdminBrandingWeb{UI: route.AdminBrandingUI{Theme: ui.Theme, Accent: ui.Accent}},
	}, nil
}

func saveBrandingUploads(cfg *config.AppConfig, r *http.Request) error {
	if r.MultipartForm == nil {
		return nil
	}
	for _, upload := range []struct {
		field  string
		target *string
	}{
		{field: "logo_file", target: &cfg.Server.Branding.Logo},
		{field: "favicon_file", target: &cfg.Server.Branding.Favicon},
		{field: "og_image_file", target: &cfg.Server.SEO.OGImage},
	} {
		files := r.MultipartForm.File[upload.field]
		if len(files) == 0 {
			continue
		}
		file, err := files[0].Open()
		if err != nil {
			return fmt.Errorf("open uploaded branding image: %w", err)
		}
		data, readErr := io.ReadAll(io.LimitReader(file, config.BrandingAssetMaxSize()+1))
		closeErr := file.Close()
		if readErr != nil {
			return fmt.Errorf("read uploaded branding image: %w", readErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close uploaded branding image: %w", closeErr)
		}
		if int64(len(data)) > config.BrandingAssetMaxSize() {
			return fmt.Errorf("uploaded branding image exceeds the 256 KiB limit")
		}
		extension := strings.ToLower(filepath.Ext(files[0].Filename))
		digest := sha256.Sum256(data)
		name := hex.EncodeToString(digest[:12]) + extension
		if err := config.SaveBrandingAsset(name, data); err != nil {
			return fmt.Errorf("save uploaded branding image: %w", err)
		}
		contentType := map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".webp": "image/webp", ".ico": "image/x-icon", ".svg": "image/svg+xml"}[extension]
		if err := middleware.SaveBrandingImageVariants(strings.TrimSuffix(name, extension), data, contentType); err != nil {
			return fmt.Errorf("generate uploaded branding image variants: %w", err)
		}
		*upload.target = name
	}
	return nil
}

func currentBrandingSettings() (config.BrandingConfig, config.SEOConfig, string) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return config.BrandingConfig{Title: "wthr"}, config.SEOConfig{TitleSeparator: " - ", OpenGraph: config.OpenGraphConfig{Enabled: true, Type: "website"}, Twitter: config.TwitterCardConfig{Enabled: true, Card: "summary_large_image"}}, ""
	}
	return cfg.Server.Branding, cfg.Server.SEO, cfg.Web.UI.Accent
}

func updateBrandingFromForm(cfg *config.AppConfig, r *http.Request) error {
	form := r.PostForm
	cfg.Server.Branding.Title = strings.TrimSpace(form.Get("title"))
	cfg.Server.Branding.Tagline = strings.TrimSpace(form.Get("tagline"))
	cfg.Server.Branding.Description = strings.TrimSpace(form.Get("description"))
	cfg.Server.Branding.Logo = strings.TrimSpace(form.Get("logo"))
	cfg.Server.Branding.Favicon = strings.TrimSpace(form.Get("favicon"))
	cfg.Server.Branding.Content.Header = operatorContentFromForm(form, "header_content", "html")
	cfg.Server.Branding.Content.About = operatorContentFromForm(form, "about_content", "md")
	cfg.Server.Branding.Content.Privacy = operatorContentFromForm(form, "privacy_content", "md")
	cfg.Server.Branding.Content.Footer = operatorContentFromForm(form, "footer_content", "html")
	cfg.Server.Branding.Content.Terms = operatorContentFromForm(form, "terms_content", "md")
	cfg.Web.UI.Accent = strings.TrimSpace(form.Get("accent"))

	seo := &cfg.Server.SEO
	seo.Keywords = splitBrandingKeywords(form.Get("keywords"))
	seo.Author = strings.TrimSpace(form.Get("author"))
	seo.OGImage = strings.TrimSpace(form.Get("og_image"))
	seo.TwitterHandle = normalizeTwitterHandle(form.Get("twitter_handle"))
	seo.TitleSeparator = form.Get("title_separator")
	seo.Canonical = strings.TrimSpace(form.Get("canonical"))
	seo.Noindex = config.IsTruthy(form.Get("noindex"))
	seo.OpenGraph.Enabled = config.IsTruthy(form.Get("opengraph_enabled"))
	seo.OpenGraph.Type = strings.TrimSpace(form.Get("opengraph_type"))
	seo.OpenGraph.SiteName = strings.TrimSpace(form.Get("opengraph_site_name"))
	seo.Twitter.Enabled = config.IsTruthy(form.Get("twitter_enabled"))
	seo.Twitter.Card = strings.TrimSpace(form.Get("twitter_card"))
	seo.Twitter.Creator = normalizeTwitterHandle(form.Get("twitter_creator"))
	metaTags, err := parseMetaTags(form.Get("meta_tags"))
	if err != nil {
		return err
	}
	seo.MetaTags = metaTags
	return nil
}

func operatorContentFromForm(form interface{ Get(string) string }, key, format string) config.OperatorPageContentConfig {
	body := strings.TrimSpace(form.Get(key))
	if body == "" {
		return config.OperatorPageContentConfig{}
	}
	return config.OperatorPageContentConfig{Format: format, Body: body}
}

func operatorBodyForDisplay(body interface{}) string {
	switch value := body.(type) {
	case string:
		return value
	case map[string]string:
		if text := value["default"]; text != "" {
			return text
		}
		for _, text := range value {
			return text
		}
	case map[string]interface{}:
		if text, ok := value["default"].(string); ok {
			return text
		}
		for _, item := range value {
			if text, ok := item.(string); ok {
				return text
			}
		}
	}
	return ""
}

func updateBrandingFromJSON(cfg *config.AppConfig, w http.ResponseWriter, r *http.Request) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	var patch map[string]json.RawMessage
	if err := decoder.Decode(&patch); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			return &brandingAPIError{status: http.StatusRequestEntityTooLarge, err: err}
		}
		return &brandingAPIError{status: http.StatusBadRequest, err: fmt.Errorf("decode branding JSON request: %w", err)}
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return &brandingAPIError{status: http.StatusBadRequest, err: fmt.Errorf("decode branding JSON request: trailing data")}
	}
	if len(patch) == 0 {
		return &brandingAPIError{status: http.StatusBadRequest, err: fmt.Errorf("branding update contains no supported fields")}
	}
	candidate := *cfg
	updated := false
	for key, raw := range patch {
		switch key {
		case "branding":
			fields, err := patchObject(raw)
			if err != nil {
				return &brandingAPIError{status: http.StatusUnprocessableEntity, err: err}
			}
			if err := validateImagePatchFields(fields, "favicon", "logo"); err != nil {
				return err
			}
			applied, err := applyYAMLFieldPatch(fields, reflect.ValueOf(&candidate.Server.Branding).Elem())
			if err != nil {
				return err
			}
			updated = updated || applied
		case "seo":
			fields, err := patchObject(raw)
			if err != nil {
				return &brandingAPIError{status: http.StatusUnprocessableEntity, err: err}
			}
			if err := validateImagePatchFields(fields, "og_image"); err != nil {
				return err
			}
			applied, err := applyYAMLFieldPatch(fields, reflect.ValueOf(&candidate.Server.SEO).Elem())
			if err != nil {
				return err
			}
			updated = updated || applied
		case "web":
			fields, err := patchObject(raw)
			if err != nil {
				return &brandingAPIError{status: http.StatusUnprocessableEntity, err: err}
			}
			for field, value := range fields {
				if field != "ui" {
					return &brandingAPIError{status: http.StatusBadRequest, err: fmt.Errorf("unknown branding field web.%s", field)}
				}
				uiFields, err := patchObject(value)
				if err != nil {
					return &brandingAPIError{status: http.StatusUnprocessableEntity, err: err}
				}
				applied, err := applyYAMLFieldPatch(uiFields, reflect.ValueOf(&candidate.Web.UI).Elem())
				if err != nil {
					return err
				}
				updated = updated || applied
			}
		default:
			return &brandingAPIError{status: http.StatusBadRequest, err: fmt.Errorf("unknown branding field %s", key)}
		}
	}
	if !updated {
		return &brandingAPIError{status: http.StatusBadRequest, err: fmt.Errorf("branding update contains no supported fields")}
	}
	if err := validateAdminBrandingValues(&candidate); err != nil {
		return &brandingAPIError{status: http.StatusUnprocessableEntity, err: err}
	}
	beforeBranding := candidate.Server.Branding
	beforeSEO := candidate.Server.SEO
	beforeSEO.Verification.Custom = append([]config.VerificationMetaTag(nil), candidate.Server.SEO.Verification.Custom...)
	beforeUI := candidate.Web.UI
	config.ValidateBrandingConfig(&candidate)
	if !reflect.DeepEqual(beforeBranding, candidate.Server.Branding) || !reflect.DeepEqual(beforeSEO, candidate.Server.SEO) || !reflect.DeepEqual(beforeUI, candidate.Web.UI) {
		return &brandingAPIError{status: http.StatusUnprocessableEntity, err: fmt.Errorf("branding settings contain an invalid value")}
	}
	*cfg = candidate
	return nil
}

type brandingAPIError struct {
	status int
	err    error
}

func (e *brandingAPIError) Error() string { return e.err.Error() }

func patchObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("branding patch values must be objects")
	}
	return fields, nil
}

func applyYAMLFieldPatch(fields map[string]json.RawMessage, target reflect.Value) (bool, error) {
	updated := false
	typeOf := target.Type()
	for name, raw := range fields {
		fieldIndex := -1
		for i := 0; i < typeOf.NumField(); i++ {
			tag := strings.Split(typeOf.Field(i).Tag.Get("yaml"), ",")[0]
			if tag == name {
				fieldIndex = i
				break
			}
		}
		if fieldIndex < 0 {
			return false, &brandingAPIError{status: http.StatusBadRequest, err: fmt.Errorf("unknown branding field %s", name)}
		}
		field := target.Field(fieldIndex)
		if field.Kind() == reflect.Struct {
			nested, err := patchObject(raw)
			if err != nil {
				return false, &brandingAPIError{status: http.StatusUnprocessableEntity, err: err}
			}
			applied, err := applyYAMLFieldPatch(nested, field)
			if err != nil {
				return false, err
			}
			updated = updated || applied
			continue
		}
		if err := json.Unmarshal(raw, field.Addr().Interface()); err != nil {
			return false, &brandingAPIError{status: http.StatusUnprocessableEntity, err: fmt.Errorf("invalid branding field %s", name)}
		}
		updated = true
	}
	return updated, nil
}

func validateImagePatchFields(fields map[string]json.RawMessage, names ...string) error {
	for _, name := range names {
		raw, ok := fields[name]
		if !ok {
			continue
		}
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return &brandingAPIError{status: http.StatusUnprocessableEntity, err: fmt.Errorf("invalid branding image field %s", name)}
		}
		if !strings.HasPrefix(value, "data:") {
			continue
		}
		_, payload, found := strings.Cut(value, ",")
		if !found {
			continue
		}
		var data []byte
		var err error
		if strings.HasSuffix(strings.SplitN(value, ",", 2)[0], ";base64") {
			data, err = base64.StdEncoding.DecodeString(payload)
		} else {
			var decoded string
			decoded, err = url.PathUnescape(payload)
			data = []byte(decoded)
		}
		if err == nil && int64(len(data)) > config.BrandingAssetMaxSize() {
			return &brandingAPIError{status: http.StatusRequestEntityTooLarge, err: fmt.Errorf("branding image exceeds the 256 KiB limit")}
		}
	}
	return nil
}

func validateAdminBrandingValues(cfg *config.AppConfig) error {
	if cfg.Web.UI.Accent != "" && !config.IsValidAccentColor(cfg.Web.UI.Accent) {
		return fmt.Errorf("web.ui.accent must be a six-digit hex color")
	}
	if utf8.RuneCountInString(cfg.Server.SEO.TitleSeparator) > 8 {
		return fmt.Errorf("seo.title_separator must be at most 8 characters")
	}
	if cfg.Server.SEO.Canonical != "" {
		parsed, err := url.Parse(cfg.Server.SEO.Canonical)
		if err != nil || !parsed.IsAbs() || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return fmt.Errorf("seo.canonical must be an https base URL without credentials, query or fragment")
		}
	}
	for name, handle := range map[string]string{"twitter_handle": cfg.Server.SEO.TwitterHandle, "twitter.creator": cfg.Server.SEO.Twitter.Creator} {
		if handle != "" && !regexp.MustCompile(`^@[A-Za-z0-9_]{1,15}$`).MatchString(handle) {
			return fmt.Errorf("seo.%s is invalid", name)
		}
	}
	if card := cfg.Server.SEO.Twitter.Card; card != "" && card != "summary" && card != "summary_large_image" {
		return fmt.Errorf("seo.twitter.card is invalid")
	}
	for name := range cfg.Server.SEO.MetaTags {
		if !regexp.MustCompile(`^[a-z0-9:_.-]+$`).MatchString(name) {
			return fmt.Errorf("seo.meta_tags contains an invalid name")
		}
	}
	if len(cfg.Server.SEO.MetaTags) > 20 {
		return fmt.Errorf("seo.meta_tags may contain at most 20 entries")
	}
	return nil
}

func splitBrandingKeywords(value string) []string {
	items := strings.FieldsFunc(value, func(char rune) bool { return char == ',' || char == '\n' || char == '\r' })
	keywords := make([]string, 0, len(items))
	for _, item := range items {
		if keyword := strings.TrimSpace(item); keyword != "" {
			keywords = append(keywords, keyword)
		}
	}
	return keywords
}

func normalizeTwitterHandle(value string) string {
	value = strings.TrimSpace(value)
	if value != "" && !strings.HasPrefix(value, "@") {
		return "@" + value
	}
	return value
}

func parseMetaTags(value string) (map[string]string, error) {
	metaTags := make(map[string]string)
	for lineNumber, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, content, found := strings.Cut(line, "=")
		name = strings.TrimSpace(name)
		if !found || name == "" || strings.TrimSpace(content) == "" {
			return nil, fmt.Errorf("meta tag line %d must use name=content format", lineNumber+1)
		}
		metaTags[name] = strings.TrimSpace(content)
	}
	return metaTags, nil
}

func formatMetaTags(metaTags map[string]string) string {
	keys := make([]string, 0, len(metaTags))
	for key := range metaTags {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		lines = append(lines, key+"="+metaTags[key])
	}
	return strings.Join(lines, "\n")
}

func respondBrandingUpdateError(w http.ResponseWriter, r *http.Request, err error) {
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/branding"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	status := http.StatusBadRequest
	code := ErrBadRequest
	var apiError *brandingAPIError
	if errors.As(err, &apiError) {
		status = apiError.status
		if status == http.StatusUnprocessableEntity {
			code = ErrValidationFailed
		} else if status == http.StatusRequestEntityTooLarge {
			code = "PAYLOAD_TOO_LARGE"
		} else if status >= http.StatusInternalServerError {
			code = ErrInternal
		}
	}
	RespondError(w, r, status, code, Translate(r, "errors.invalid_request"))
}
