package handler

import (
	"bytes"
	"context"
	"fmt"
	htmltemplate "html/template"
	"net/http"
	"net/mail"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/microcosm-cc/bluemonday"
	"github.com/russross/blackfriday/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Build info variables - set from main via SetBuildInfo()
var (
	Version   = "dev"
	BuildDate = "unknown"
	CommitID  = "unknown"
)

// SetBuildInfo sets the build information from main package
func SetBuildInfo(version, buildDate, commitID string) {
	Version = version
	BuildDate = buildDate
	CommitID = commitID
}

func renderOperatorPageContent(content config.OperatorPageContentConfig, r *http.Request) htmltemplate.HTML {
	body := operatorSource(content.Body, r)
	if strings.TrimSpace(body) == "" {
		return ""
	}
	var rendered []byte
	switch strings.ToLower(content.Format) {
	case "html":
		rendered = []byte(body)
	case "md", "markdown":
		rendered = blackfriday.Run([]byte(body))
	case "txt":
		rendered = []byte("<pre>" + htmltemplate.HTMLEscapeString(body) + "</pre>")
	default:
		return ""
	}
	releveled, err := relevelOperatorHeadings(rendered)
	if err != nil {
		return ""
	}
	return htmltemplate.HTML(operatorPagePolicy().SanitizeBytes(releveled))
}

func operatorPagePolicy() *bluemonday.Policy {
	policy := bluemonday.UGCPolicy()
	policy.AllowElements("table", "thead", "tbody", "tr", "th", "td", "pre", "code", "blockquote", "hr", "dl", "dt", "dd", "sup", "sub")
	return policy
}

func renderPrivacyMarkdown(content string) htmltemplate.HTML {
	if strings.TrimSpace(content) == "" {
		return ""
	}
	rendered := blackfriday.Run([]byte(content))
	leveled, err := relevelOperatorHeadings(rendered)
	if err != nil {
		return ""
	}
	return htmltemplate.HTML(operatorPagePolicy().SanitizeBytes(leveled))
}

func relevelOperatorHeadings(fragment []byte) ([]byte, error) {
	contextNode := &xhtml.Node{Type: xhtml.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := xhtml.ParseFragment(bytes.NewReader(fragment), contextNode)
	if err != nil {
		return nil, err
	}
	var headings []*xhtml.Node
	var collect func(*xhtml.Node)
	collect = func(node *xhtml.Node) {
		if node.Type == xhtml.ElementNode && len(node.Data) == 2 && node.Data[0] == 'h' && node.Data[1] >= '1' && node.Data[1] <= '6' {
			headings = append(headings, node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			collect(child)
		}
	}
	for _, node := range nodes {
		collect(node)
	}
	if len(headings) == 0 {
		return fragment, nil
	}
	minimum := 6
	for _, heading := range headings {
		if level := int(heading.Data[1] - '0'); level < minimum {
			minimum = level
		}
	}
	previous := 0
	for _, heading := range headings {
		level := int(heading.Data[1]-'0') + 3 - minimum
		if level > 6 {
			level = 6
		}
		if previous != 0 && level > previous+1 {
			level = previous + 1
		}
		heading.Data = "h" + string(rune('0'+level))
		heading.DataAtom = 0
		previous = level
	}
	var output bytes.Buffer
	for _, node := range nodes {
		if err := xhtml.Render(&output, node); err != nil {
			return nil, err
		}
	}
	return output.Bytes(), nil
}

func operatorSource(body interface{}, r *http.Request) string {
	switch value := body.(type) {
	case string:
		return value
	case map[string]string:
		language := reqctx.GetString(r.Context(), "lang")
		if text := value[language]; text != "" {
			return text
		}
		if cfg := config.GetGlobalConfig(); cfg != nil {
			if text := value[cfg.Server.I18n.DefaultLanguage]; text != "" {
				return text
			}
		}
		if text := value["default"]; text != "" {
			return text
		}
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			return value[keys[0]]
		}
	case map[string]interface{}:
		language := reqctx.GetString(r.Context(), "lang")
		if text, ok := value[language].(string); ok {
			return text
		}
		if cfg := config.GetGlobalConfig(); cfg != nil {
			if text, ok := value[cfg.Server.I18n.DefaultLanguage].(string); ok {
				return text
			}
		}
		if text, ok := value["default"].(string); ok {
			return text
		}
		keys := make([]string, 0, len(value))
		for key := range value {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			if text, ok := value[keys[0]].(string); ok {
				return text
			}
		}
	}
	return ""
}

func pageContentFormat(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "html":
		return "html"
	case "txt", "text":
		return "text"
	default:
		return "markdown"
	}
}

func helpContent(cfg *config.AppConfig, r *http.Request) string {
	if cfg != nil && strings.TrimSpace(cfg.Server.Pages.Help.Content) != "" {
		return cfg.Server.Pages.Help.Content
	}
	return "# " + Translate(r, "help.heading") + "\n\n" + Translate(r, "help.quick_start_intro")
}

// pageServerData builds the template "server" map for pages that add their own fields.
// util.TemplateData lets caller keys win outright, so a page-supplied map would drop
// the shared chrome context (language, theme, SEO) unless it starts from the
// middleware ServerContext and overrides only page-specific keys (AI.md requirements).
func pageServerData(r *http.Request, extra map[string]interface{}) map[string]interface{} {
	ctx, _ := middleware.GetServerContext(r.Context())
	apiPath := ""
	if cfg := config.GetGlobalConfig(); cfg != nil {
		apiPath = cfg.GetAPIPath()
	}
	data := map[string]interface{}{
		"Title":                  ctx.Title,
		"Tagline":                ctx.Tagline,
		"Description":            ctx.Description,
		"Version":                ctx.Version,
		"BuildDate":              ctx.BuildDate,
		"Tor":                    ctx.Tor,
		"I2P":                    ctx.I2P,
		"GitOrg":                 ctx.GitOrg,
		"GitRepo":                ctx.GitRepo,
		"Lang":                   ctx.Lang,
		"ThemeClass":             ctx.ThemeClass,
		"AccentCSS":              ctx.AccentCSS,
		"Theme":                  ctx.Theme,
		"Keywords":               ctx.Keywords,
		"Author":                 ctx.Author,
		"OGImage":                ctx.OGImage,
		"TwitterHandle":          ctx.TwitterHandle,
		"Logo":                   ctx.Logo,
		"Favicon":                ctx.Favicon,
		"TitleSeparator":         ctx.TitleSeparator,
		"Canonical":              ctx.Canonical,
		"Noindex":                ctx.Noindex,
		"OGEnabled":              ctx.OGEnabled,
		"OGType":                 ctx.OGType,
		"OGSiteName":             ctx.OGSiteName,
		"TwitterEnabled":         ctx.TwitterEnabled,
		"TwitterCard":            ctx.TwitterCard,
		"TwitterCreator":         ctx.TwitterCreator,
		"MetaTags":               ctx.MetaTags,
		"VerifyGoogle":           ctx.VerifyGoogle,
		"VerifyBing":             ctx.VerifyBing,
		"VerifyYandex":           ctx.VerifyYandex,
		"VerifyBaidu":            ctx.VerifyBaidu,
		"VerifyPinterest":        ctx.VerifyPinterest,
		"VerifyFacebook":         ctx.VerifyFacebook,
		"TrackingHTML":           ctx.TrackingHTML,
		"TrackingNoscript":       ctx.TrackingNoscript,
		"HasConsentCookie":       ctx.HasConsentCookie,
		"ConsentRequired":        r.URL.Query().Get("consent_required") == "1",
		"ConsentMessage":         ctx.ConsentMessage,
		"ConsentPolicyURL":       ctx.ConsentPolicyURL,
		"ConsentPolicyText":      ctx.ConsentPolicyText,
		"ConsentDeclineText":     ctx.ConsentDeclineText,
		"ConsentAcceptText":      ctx.ConsentAcceptText,
		"ConsentShowPreferences": ctx.ConsentShowPreferences,
		"ConsentPreferencesText": ctx.ConsentPreferencesText,
		"ConsentDataSold":        ctx.ConsentDataSold,
		"APIPath":                apiPath,
	}
	for key, value := range extra {
		data[key] = value
	}
	return data
}

func addUserNotificationPreview(r *http.Request, data map[string]interface{}) {
	if signedIn, _ := data["SignedInRegularUser"].(bool); !signedIn {
		return
	}
	data["user_notifications_available"] = true
	data["user_notifications"] = []Notification{}
	data["user_unread_notification_count"] = 0

	userIDValue, ok := reqctx.GetValue(r.Context(), "user_id")
	if !ok {
		return
	}
	var userID int
	switch id := userIDValue.(type) {
	case int:
		userID = id
	case int64:
		userID = int(id)
	default:
		return
	}
	if userID <= 0 {
		return
	}
	usersStore := database.GetUsersStore()
	if usersStore == nil {
		return
	}
	notifications := service.NewNotificationService(usersStore, database.GetServerStore(), nil)
	items, listErr := notifications.GetUserUnreadNotifications(userID)
	count, countErr := notifications.GetUserUnreadCount(userID)
	if listErr != nil || countErr != nil {
		return
	}
	if len(items) > 5 {
		items = items[:5]
	}
	preview := make([]Notification, 0, len(items))
	for _, item := range items {
		userID := 0
		if item.UserID != nil {
			userID = *item.UserID
		}
		view := Notification{
			ID: item.ID, UserID: userID, Type: string(item.Type), Display: string(item.Display),
			Title: item.Title, Message: item.Message, Read: item.Read, Dismissed: item.Dismissed,
			CreatedAt: item.CreatedAt,
		}
		if item.Action != nil {
			view.Link = util.SafeRedirectPath(safeNotificationLink(item.Action.URL))
		}
		preview = append(preview, view)
	}
	data["user_notifications"] = preview
	data["user_unread_notification_count"] = count
}

// buildI2PPageData exposes the opt-in eepsite state to public templates
// (AI.md requirements). Every field is zero-valued while I2P is disabled.
func buildI2PPageData(cfg *config.AppConfig) map[string]interface{} {
	return util.I2PTemplateInfo(cfg)
}

// ShowAboutPage renders the about page with content negotiation (AI.md requirements)
func ShowAboutPage(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := map[string]interface{}{
			"page":           "about",
			"operator_about": renderOperatorPageContent(cfg.Server.Branding.Content.About, r),
			"server": pageServerData(r, map[string]interface{}{
				"Title":       cfg.Server.Branding.Title,
				"Description": cfg.Server.Branding.Description,
				"Version":     Version,
				"BuildDate":   BuildDate,
				"Mode":        cfg.Server.Mode,
			}),
			"HostInfo": util.GetHostInfo(r),
		}

		// AI.md requirements: Content negotiation - JSON or HTML
		NegotiateResponse(w, r, "page/about.tmpl", data)
	}
}

// ShowPrivacyPage renders the privacy policy page with content negotiation (AI.md requirements)
func ShowPrivacyPage(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		privacy := config.DefaultPrivacyConfig()
		var tracking config.TrackingConfig
		var contact config.ContactConfig
		brandTitle := ""
		if cfg != nil {
			privacy = cfg.Server.Privacy
			tracking = cfg.Server.Tracking
			contact = cfg.Server.Contact
			brandTitle = cfg.Server.Branding.Title
		}
		dataUsage := privacy.Content.DataUsage
		if privacy.Data.Sold {
			dataUsage = privacy.Content.DataUsageIfSold
		}
		analyticsDescription := privacy.Cookies.Analytics.Description + privacy.Cookies.Analytics.DescriptionSuffixNotSold
		if privacy.Data.Sold {
			analyticsDescription = privacy.Cookies.Analytics.Description + privacy.Cookies.Analytics.DescriptionSuffixSold
		}
		ccpaOptedOut := false
		if cookie, err := r.Cookie("ccpa_opt_out"); err == nil && cookie.Value == "true" {
			ccpaOptedOut = true
		}
		data := map[string]interface{}{
			"page":             "privacy",
			"operator_privacy": renderOperatorPageContent(cfg.Server.Branding.Content.Privacy, r),
			"server": pageServerData(r, map[string]interface{}{
				"Title":     brandTitle,
				"BuildDate": BuildDate,
			}),
			"HostInfo":             util.GetHostInfo(r),
			"Privacy":              privacy,
			"DataUsage":            dataUsage,
			"DataCollectionHTML":   renderPrivacyMarkdown(privacy.Content.DataCollection),
			"DataUsageHTML":        renderPrivacyMarkdown(dataUsage),
			"DataSecurityHTML":     renderPrivacyMarkdown(privacy.Content.DataSecurity),
			"AnalyticsDescription": analyticsDescription,
			"Tracking":             tracking,
			"TrackingEnabled":      tracking.Type != "",
			"CCPAOptedOut":         ccpaOptedOut,
			"DPOEmail":             contact.ResolveDPOEmail(),
			"DPOName":              contact.DPO.Name,
			"GPCReceived":          middleware.GPCOptOut(r),
			"ConsentPreferences":   guestConsent(r).Preferences,
			"ConsentAnalytics":     guestConsent(r).Analytics,
		}

		// AI.md requirements: Content negotiation - JSON or HTML
		NegotiateResponse(w, r, "page/privacy.tmpl", data)
	}
}

// ShowContactPage renders the contact form page with content negotiation (AI.md requirements)
func ShowContactPage(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if cfg == nil {
			cfg = config.GetGlobalConfig()
		}
		if cfg == nil || !cfg.Server.Pages.Contact.Enabled {
			http.NotFound(w, r)
			return
		}
		contactType := r.URL.Query().Get("type")
		securityID := securityIDFromRequest(r, r.URL.Query().Get("security_id"))
		isSecurity := securityID != ""
		if !isSecurity && !validReportType(contactType) {
			contactType = ""
		}
		captcha := map[string]interface{}{}
		formToken := ""
		mode := "chooser"
		if contactType != "" || isSecurity {
			antispam, err := getContactAntispam(db, cfg)
			if err != nil {
				http.Error(w, Translate(r, "errors.contact.unavailable"), http.StatusServiceUnavailable)
				return
			}
			token, tokenErr := antispam.NewContactFormToken(time.Now())
			if tokenErr != nil {
				http.Error(w, Translate(r, "errors.contact.unavailable"), http.StatusInternalServerError)
				return
			}
			formToken = token
			mode = "form"
			provider := cfg.Server.Pages.Contact.EffectiveCaptcha(util.OverlayHostFromRequest(r) != "")
			captcha = map[string]interface{}{"Provider": provider}
			if provider == config.CaptchaSimple {
				id, a, b := contactCaptcha.New()
				captcha["ID"], captcha["A"], captcha["B"] = id, a, b
			} else {
				captcha["SiteKey"] = cfg.Server.Pages.Contact.CaptchaSiteKey
				id, a, b := contactCaptcha.New()
				captcha["Fallback"] = map[string]interface{}{"Provider": config.CaptchaSimple, "ID": id, "A": a, "B": b}
			}
		}
		if isSecurity {
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Cache-Control", "no-store")
			data := securityReportFormData(w, r, cfg, securityID, captcha)
			data["Mode"] = "form"
			data["Type"] = "security"
			data["FormToken"] = formToken
			data["HoneypotEnabled"] = cfg.Server.Pages.Contact.EffectiveAntispam().Honeypot == nil || *cfg.Server.Pages.Contact.EffectiveAntispam().Honeypot
			data["Values"] = map[string]string{}
			data["SnapshotFields"] = []map[string]string{}
			NegotiateResponse(w, r, "page/security_report.tmpl", data)
			return
		}
		data := map[string]interface{}{
			"page": "contact",
			"server": pageServerData(r, map[string]interface{}{
				"Title": cfg.Server.Branding.Title,
			}),
			"HostInfo":           util.GetHostInfo(r),
			"flash":              TakeFlash(w, r),
			"Captcha":            captcha,
			"FormToken":          formToken,
			"Mode":               mode,
			"Type":               contactType,
			"Values":             map[string]string{},
			"SnapshotFields":     []map[string]string{},
			"FQDN":               cfg.Server.FQDN,
			"AbuseEmail":         cfg.Server.Contact.Abuse.Email,
			"ReasonOptions":      contactReasonOptions(),
			"RequestKindOptions": contactRequestKindOptions(),
			"HoneypotEnabled":    cfg.Server.Pages.Contact.EffectiveAntispam().Honeypot == nil || *cfg.Server.Pages.Contact.EffectiveAntispam().Honeypot,
		}

		// AI.md requirements: Content negotiation - JSON or HTML
		NegotiateResponse(w, r, "page/contact.tmpl", data)
	}
}

// ShowHelpPage renders the help & documentation page with content negotiation (AI.md requirements)
func ShowHelpPage(db *database.Store, cfg *config.AppConfig, registries ...*route.PageRegistry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var helpPages []map[string]string
		if len(registries) > 0 && registries[0] != nil {
			pages, err := registries[0].DirectChildren("/server/help")
			if err != nil {
				RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.help.unavailable"))
				return
			}
			for _, page := range pages {
				helpPages = append(helpPages, map[string]string{"Path": page.Path, "TitleKey": page.Metadata.TitleKey, "DescKey": page.Metadata.DescKey})
			}
		}
		data := map[string]interface{}{
			"page":          "help",
			"operator_help": renderOperatorPageContent(config.OperatorPageContentConfig{Format: "md", Body: cfg.Server.Pages.Help.Content}, r),
			"server": pageServerData(r, map[string]interface{}{
				"Title": cfg.Server.Branding.Title,
				"I2P":   buildI2PPageData(cfg),
			}),
			"HostInfo":   util.GetHostInfo(r),
			"MCPEnabled": mcpEnabled(cfg),
			"help_pages": helpPages,
		}

		// AI.md requirements: Content negotiation - JSON or HTML
		NegotiateResponse(w, r, "page/help.tmpl", data)
	}
}

// ShowTermsPage renders the terms of service page with content negotiation (AI.md requirements)
func ShowTermsPage(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := map[string]interface{}{
			"page":           "terms",
			"operator_terms": renderOperatorPageContent(cfg.Server.Branding.Content.Terms, r),
			"server": pageServerData(r, map[string]interface{}{
				"Title":     cfg.Server.Branding.Title,
				"BuildDate": BuildDate,
			}),
			"HostInfo": util.GetHostInfo(r),
		}

		NegotiateResponse(w, r, "page/terms.tmpl", data)
	}
}

// ShowExamplesPage renders the API usage examples page with content negotiation
// (AI.md requirements frontend chain, AI.md requirements page conventions). Every example
// URL is built from the live host info and the configured API path, so the page
// stays correct across hostnames and API versions.
func ShowExamplesPage(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host := util.GetHostInfo(r).FullHost
		apiPath := cfg.GetAPIPath()

		consoleExamples := []string{
			host + "/",
			host + "/London",
			host + "/Paris?format=1",
			host + "/Tokyo?units=metric",
		}
		jsonExamples := []string{
			host + apiPath + "/weather?location=London",
			host + apiPath + "/forecasts?location=Paris&days=5",
			host + apiPath + "/locations/search?q=New+York",
			host + apiPath + "/ip",
		}

		data := map[string]interface{}{
			"page": "examples",
			"server": pageServerData(r, map[string]interface{}{
				"Title":     cfg.Server.Branding.Title,
				"BuildDate": BuildDate,
			}),
			"HostInfo":        util.GetHostInfo(r),
			"ConsoleExamples": consoleExamples,
			"JSONExamples":    jsonExamples,
		}

		NegotiateResponse(w, r, "page/examples.tmpl", data)
	}
}

// dataSourceAttribution returns the data-source list the About page and the
// About API share, with the PART 20 GeoIP attribution included verbatim as
// translated copy (AI.md requirements: attribution is a license condition).
func dataSourceAttribution(r *http.Request) []route.AboutDataSource {
	return []route.AboutDataSource{
		{
			Title:       Translate(r, "about.datasource_weather_title"),
			Description: Translate(r, "about.datasource_weather_desc"),
		},
		{
			Title:       Translate(r, "about.datasource_severe_title"),
			Description: Translate(r, "about.datasource_severe_desc"),
		},
		{
			Title:       Translate(r, "about.datasource_hurricane_title"),
			Description: Translate(r, "about.datasource_hurricane_desc"),
		},
		{
			Title:       Translate(r, "about.datasource_earthquake_title"),
			Description: Translate(r, "about.datasource_earthquake_desc"),
		},
		{
			Title:       Translate(r, "about.datasource_moon_title"),
			Description: Translate(r, "about.datasource_moon_desc"),
		},
		{
			Title:       Translate(r, "about.datasource_geo_title"),
			Description: Translate(r, "about.datasource_geo_desc"),
		},
	}
}

// geoipAttribution returns the PART 20 DB-IP notice with its required English
// link text and a localized heading.
func geoipAttribution(r *http.Request) route.AboutAttribution {
	return route.AboutAttribution{Heading: Translate(r, "about.attribution_heading"), Link: "https://db-ip.com/", Text: "IP Geolocation by DB-IP"}
}

// GetAboutAPI returns about information as JSON (AI.md requirements: /api/v1/server/about)
func GetAboutAPI(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		torInfo := util.TorTemplateInfo(cfg)
		i2pInfo := util.I2PTemplateInfo(cfg)
		content := operatorSource(cfg.Server.Branding.Content.About.Body, r)
		format := pageContentFormat(cfg.Server.Branding.Content.About.Format)
		if strings.TrimSpace(content) == "" {
			format = "markdown"
			content = "# " + cfg.Server.Branding.Title + "\n\n" + strings.TrimSpace(cfg.Server.Branding.Tagline+"\n\n"+cfg.Server.Branding.Description)
		}

		RespondNegotiatedData(w, r, http.StatusOK, route.AboutResponse{
			Title:       cfg.Server.Branding.Title,
			Description: cfg.Server.Branding.Description,
			Version:     Version,
			BuildDate:   BuildDate,
			Features: []string{
				Translate(r, "about.api_feature_weather"),
				Translate(r, "about.api_feature_geocoding"),
				Translate(r, "about.api_feature_moon"),
				Translate(r, "about.api_feature_alerts"),
				Translate(r, "about.api_feature_earthquakes"),
				Translate(r, "about.api_feature_hurricanes"),
				Translate(r, "about.api_feature_forecasts"),
				Translate(r, "about.api_feature_api"),
				Translate(r, "about.api_feature_websocket"),
				Translate(r, "about.api_feature_passkey"),
			},
			DataSources: dataSourceAttribution(r),
			Attribution: geoipAttribution(r),
			Links: route.AboutLinks{
				GitHub:  "https://github.com/webappsgo/wthr",
				Docs:    util.BuildURL(r, "/server/docs/swagger"),
				GraphQL: util.BuildURL(r, "/server/docs/graphql"),
			},
			Tor: route.AboutOverlay{
				Enabled:      torInfo["Enabled"].(bool),
				Running:      torInfo["Running"].(bool),
				Expose:       torInfo["Expose"].(bool),
				OnionAddress: torInfo["OnionAddress"].(string),
			},
			I2P: route.AboutOverlay{
				Enabled: i2pInfo["Enabled"].(bool),
				Running: i2pInfo["Running"].(bool),
				Expose:  i2pInfo["Expose"].(bool),
				Address: i2pInfo["Address"].(string),
			},
			Content: content,
			Format:  format,
		})
	}
}

// GetPrivacyAPI returns the privacy policy as JSON (AI.md requirements: /api/v1/server/privacy)
func GetPrivacyAPI(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		privacy := config.DefaultPrivacyConfig()
		var tracking config.TrackingConfig
		if cfg != nil {
			privacy = cfg.Server.Privacy
			tracking = cfg.Server.Tracking
		}
		analyticsDescription := privacy.Cookies.Analytics.Description + privacy.Cookies.Analytics.DescriptionSuffixNotSold
		if privacy.Data.Sold {
			analyticsDescription = privacy.Cookies.Analytics.Description + privacy.Cookies.Analytics.DescriptionSuffixSold
		}
		dataUsage := privacy.Content.DataUsage
		if privacy.Data.Sold {
			dataUsage = privacy.Content.DataUsageIfSold
		}
		consentMessage := privacy.Consent.Message
		if privacy.Data.Sold && strings.TrimSpace(privacy.Consent.MessageIfSold) != "" {
			consentMessage = privacy.Consent.MessageIfSold
		}
		if strings.TrimSpace(consentMessage) == "" {
			key := "privacy.consent.message"
			if privacy.Data.Sold {
				key = "privacy.consent.message_sold"
			}
			consentMessage = Translate(r, key)
			if consentMessage == key {
				defaultConsent := config.DefaultPrivacyConfig().Consent
				consentMessage = defaultConsent.Message
				if privacy.Data.Sold {
					consentMessage = defaultConsent.MessageIfSold
				}
			}
		}
		services := make([]route.PrivacyThirdPartyService, 0, len(privacy.ThirdParty.Services))
		for _, service := range privacy.ThirdParty.Services {
			services = append(services, route.PrivacyThirdPartyService{Name: service.Name, Purpose: service.Purpose, DataSent: service.Data, PolicyURL: service.URL})
		}
		sharing := make([]route.PrivacyDataSharing, 0, len(privacy.Data.Sharing))
		for _, item := range privacy.Data.Sharing {
			sharing = append(sharing, route.PrivacyDataSharing{Condition: item.Condition, When: item.When, Data: item.Data})
		}
		cookieCategory := func(category config.PrivacyCookieCategory) route.PrivacyCookieCategory {
			return route.PrivacyCookieCategory{Enabled: category.Enabled, Description: category.Description}
		}
		data := route.PrivacyResponse{
			Title: Translate(r, "privacy.page_heading"), LastUpdated: BuildDate,
			Summary: route.PrivacySummary{
				DataStoredOnServer: privacy.Data.StoredOnServer,
				DataSold:           privacy.Data.Sold,
				UserControl:        privacy.Retention.ExportAvailable || privacy.Retention.DeletionAvailable,
			},
			Cookies: route.PrivacyCookies{
				Essential: route.PrivacyCookieCategory{Enabled: true, Description: Translate(r, "privacy.cookies.essential")}, Preferences: cookieCategory(privacy.Cookies.Preferences),
				Analytics: route.PrivacyCookieAnalytics{Enabled: privacy.Cookies.Analytics.Enabled, Description: analyticsDescription},
			},
			Data:            route.PrivacyData{Sold: privacy.Data.Sold, StoredOnServer: privacy.Data.StoredOnServer, Sharing: sharing},
			Tracking:        route.PrivacyTracking{Enabled: tracking.Type != "", Type: tracking.Type, TypeName: tracking.Type},
			Retention:       route.PrivacyRetention{Period: privacy.Retention.Period, ExportAvailable: privacy.Retention.ExportAvailable, DeletionAvailable: privacy.Retention.DeletionAvailable},
			ThirdParty:      route.PrivacyThirdParty{Services: services},
			Content:         route.PrivacyContent{DataCollection: privacy.Content.DataCollection, DataUsage: dataUsage, DataSecurity: privacy.Content.DataSecurity, ConsentMessage: consentMessage},
			Contact:         util.BuildURL(r, "/server/security"),
			OperatorContent: operatorSource(cfg.Server.Branding.Content.Privacy.Body, r),
			OperatorFormat:  pageContentFormat(cfg.Server.Branding.Content.Privacy.Format),
		}
		if privacy.Data.Sold {
			ccpaOptedOut := false
			if cookie, err := r.Cookie("ccpa_opt_out"); err == nil && cookie.Value == "true" {
				ccpaOptedOut = true
			}
			data.CCPA = &route.PrivacyCCPA{Applicable: true, OptOutURL: "/server/privacy#ccpa-opt-out", UserOptedOut: ccpaOptedOut}
		}
		RespondNegotiatedData(w, r, http.StatusOK, data)
	}
}

// GetHelpAPI returns help content as JSON (AI.md requirements: /api/v1/server/help).
// Every human-readable string comes from the locale files, like the HTML page.
func GetHelpAPI(db *database.Store, cfg *config.AppConfig, registries ...*route.PageRegistry) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var registeredPages []route.HelpPageLink
		if len(registries) > 0 && registries[0] != nil {
			pages, err := registries[0].DirectChildren("/server/help")
			if err != nil {
				RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.help.unavailable"))
				return
			}
			for _, page := range pages {
				registeredPages = append(registeredPages, route.HelpPageLink{Path: page.Path, Title: Translate(r, page.Metadata.TitleKey), Description: Translate(r, page.Metadata.DescKey)})
			}
		}
		torInfo := util.TorTemplateInfo(cfg)
		i2pInfo := util.I2PTemplateInfo(cfg)
		hostInfo := util.GetHostInfo(r)
		baseURL := hostInfo.ExampleURL

		// AI.md requirements: never hardcode the API version, resolve it from config
		apiBase := config.GetGlobalConfig().GetAPIPath()

		help := route.HelpResponse{
			Title: Translate(r, "help.heading"),
			GettingStarted: route.HelpGettingStarted{
				Description: Translate(r, "help.quick_start_intro"),
				Examples: []string{
					"curl " + baseURL + "/London",
					"curl " + baseURL + apiBase + "/weather?location=London",
					"curl " + baseURL + apiBase + "/forecasts?location=Paris&days=5",
				},
			},
			Features: []string{
				Translate(r, "about.api_feature_weather"),
				Translate(r, "about.api_feature_alerts"),
				Translate(r, "about.api_feature_earthquakes"),
				Translate(r, "about.api_feature_hurricanes"),
				Translate(r, "about.api_feature_moon"),
				Translate(r, "about.api_feature_api"),
			},
			Pages:            registeredPages,
			APIDocumentation: route.HelpAPIDocumentation{Swagger: util.BuildURL(r, "/server/docs/swagger"), GraphQL: util.BuildURL(r, "/server/docs/graphql")},
			RateLimits: route.HelpRateLimits{
				Anonymous:     Translate(r, "help.rate_limits_anonymous_value"),
				Authenticated: Translate(r, "help.rate_limits_authenticated_value"),
			},
			FAQ: []route.HelpFAQEntry{
				{Question: Translate(r, "help.faq_account_question"), Answer: Translate(r, "help.faq_account_answer")},
				{Question: Translate(r, "help.faq_alerts_question"), Answer: Translate(r, "help.faq_alerts_answer")},
				{Question: Translate(r, "help.faq_location_question"), Answer: Translate(r, "help.faq_location_answer1")},
			},
			Content: helpContent(cfg, r),
			Format:  "markdown",
		}

		if torInfo["Enabled"] == true && torInfo["Running"] == true && torInfo["Expose"] == true && torInfo["OnionAddress"] != "" {
			help.TorAccess = &route.HelpOverlayAccess{Enabled: true, OnionAddress: torInfo["OnionAddress"].(string)}
		}
		if i2pInfo["Enabled"] == true && i2pInfo["Running"] == true && i2pInfo["Expose"] == true && i2pInfo["Address"] != "" {
			help.I2PAccess = &route.HelpOverlayAccess{Enabled: true, Address: i2pInfo["Address"].(string)}
		}

		RespondNegotiatedData(w, r, http.StatusOK, help)
	}
}

// GetTermsAPI returns terms of service as JSON (AI.md requirements: /api/v1/server/terms).
// The sections mirror the HTML page and come from the locale files.
func GetTermsAPI(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		content := operatorSource(cfg.Server.Branding.Content.Terms.Body, r)
		format := pageContentFormat(cfg.Server.Branding.Content.Terms.Format)
		if strings.TrimSpace(content) == "" {
			format = "markdown"
			content = "# " + Translate(r, "terms.page_title") + "\n\n" + Translate(r, "terms.acceptance_text")
		}
		RespondNegotiatedData(w, r, http.StatusOK, route.TermsResponse{
			Title:       Translate(r, "terms.page_title"),
			LastUpdated: BuildDate,
			Content:     content,
			Format:      format,
			Sections: []route.TermsSection{
				{Title: Translate(r, "terms.acceptance_title"), Content: Translate(r, "terms.acceptance_text")},
				{Title: Translate(r, "terms.description_title"), Content: Translate(r, "terms.description_text")},
				{Title: Translate(r, "terms.acceptable_use_title"), Content: Translate(r, "terms.acceptable_use_intro") + " " + strings.Join([]string{
					Translate(r, "terms.acceptable_use_disrupt"),
					Translate(r, "terms.acceptable_use_circumvent"),
					Translate(r, "terms.acceptable_use_harm"),
					Translate(r, "terms.acceptable_use_scrape"),
					Translate(r, "terms.acceptable_use_misrepresent"),
				}, "; ")},
				{Title: Translate(r, "terms.api_usage_title"), Content: strings.Join([]string{
					Translate(r, "terms.api_usage_intro"),
					Translate(r, "terms.api_rate_limits_text"),
					Translate(r, "terms.api_fair_use_text"),
					Translate(r, "terms.api_attribution_text"),
				}, " ")},
				{Title: Translate(r, "terms.data_accuracy_title"), Content: Translate(r, "terms.data_accuracy_text") + " " + Translate(r, "terms.data_accuracy_advice")},
				{Title: Translate(r, "terms.liability_title"), Content: Translate(r, "terms.liability_intro") + " " + strings.Join([]string{
					Translate(r, "terms.liability_use"),
					Translate(r, "terms.liability_inaccurate"),
					Translate(r, "terms.liability_interruptions"),
					Translate(r, "terms.liability_decisions"),
				}, "; ")},
				{Title: Translate(r, "terms.changes_title"), Content: Translate(r, "terms.changes_text")},
			},
		})
	}
}

// contactCaptcha is the built-in captcha challenge store shared by the contact page and the contact API.
var contactCaptcha = service.NewSimpleCaptcha()

// contactForm is one contact submission after trimming.
type contactForm struct {
	Type            string
	Name            string
	Email           string
	Subject         string
	Message         string
	ReportedURL     string
	Reason          string
	CopyrightedWork string
	GoodFaith       bool
	Accuracy        bool
	Signature       string
	RequestKind     string
	Website         string
	FormToken       string
	ReviewToken     string
	Step            string
	Confirmed       bool
	// Built-in captcha answer and challenge id
	CaptchaID     string
	CaptchaAnswer string
	// recaptcha / hcaptcha response token
	CaptchaToken string
}

// Contact form length limits in Unicode characters (AI.md requirements "/server/contact").
const (
	contactNameMax    = 100
	contactEmailMax   = 254
	contactSubjectMax = 200
	contactMessageMax = 5000
)

// Result keys of a contact submission; the API and the web form map them to responses.
const (
	contactSent           = "sent"
	contactSaved          = "saved"
	contactFailed         = "failed"
	contactInvalid        = "invalid"
	contactCaptchaFailed  = "captcha_failed"
	contactCaptchaOffline = "captcha_unavailable"
)

// invalidContactField trims every field and returns the name of the first field
// that is missing, too long or malformed, or "" when the form is valid.
func invalidContactField(f *contactForm) string {
	f.Name, f.Email = strings.TrimSpace(f.Name), strings.TrimSpace(f.Email)
	f.Subject, f.Message = strings.TrimSpace(f.Subject), strings.TrimSpace(f.Message)
	if field := invalidContactIdentity(f); field != "" {
		return field
	}
	if !validReportType(f.Type) {
		return "type"
	}
	switch f.Type {
	case "abuse":
		if f.ReportedURL == "" || utf8.RuneCountInString(f.ReportedURL) > 2048 {
			return "reported_url"
		}
		if !containsContactString([]string{"illegal_content", "terms_violation", "harassment", "malware_phishing", "other"}, f.Reason) {
			return "reason"
		}
	case "dmca":
		if f.ReportedURL == "" || utf8.RuneCountInString(f.ReportedURL) > 2048 {
			return "reported_url"
		}
		if f.CopyrightedWork == "" || utf8.RuneCountInString(f.CopyrightedWork) > 2000 {
			return "copyrighted_work"
		}
		if !f.GoodFaith {
			return "good_faith"
		}
		if !f.Accuracy {
			return "accuracy"
		}
		if f.Signature == "" || utf8.RuneCountInString(f.Signature) > 100 {
			return "signature"
		}
	case "privacy":
		if !containsContactString([]string{"access", "export", "deletion", "correction", "opt_out", "other"}, f.RequestKind) {
			return "request_kind"
		}
	}
	return ""
}

func invalidContactIdentity(f *contactForm) string {
	f.Name, f.Email = strings.TrimSpace(f.Name), strings.TrimSpace(f.Email)
	f.Subject, f.Message = strings.TrimSpace(f.Subject), strings.TrimSpace(f.Message)
	// AI.md requirements "/server/contact": required fields, and limits that count
	// Unicode characters after trimming
	switch {
	case f.Name == "" || utf8.RuneCountInString(f.Name) > contactNameMax || strings.ContainsAny(f.Name, "\r\n"):
		return "name"
	case f.Email == "" || utf8.RuneCountInString(f.Email) > contactEmailMax || strings.ContainsAny(f.Email, "\r\n"):
		return "email"
	case f.Subject == "" || utf8.RuneCountInString(f.Subject) > contactSubjectMax || strings.ContainsAny(f.Subject, "\r\n"):
		return "subject"
	case f.Message == "" || utf8.RuneCountInString(f.Message) > contactMessageMax:
		return "message"
	}
	if addr, err := mail.ParseAddress(f.Email); err != nil || addr.Address != f.Email {
		return "email"
	}
	return ""
}

// validateContactForm reports whether every required field is present and well formed.
func validateContactForm(f *contactForm) bool {
	return invalidContactField(f) == ""
}

// checkContactCaptcha verifies the captcha for this request: every submission, no failed-attempt
// state (AI.md requirements "/server/contact"). Overlay requests always use the built-in challenge.
func checkContactCaptcha(r *http.Request, cfg *config.AppConfig, f contactForm) string {
	pages := config.PagesContactConfig{}
	if cfg != nil {
		pages = cfg.Server.Pages.Contact
	}
	provider := pages.EffectiveCaptcha(util.OverlayHostFromRequest(r) != "")
	if provider == config.CaptchaSimple {
		if !contactCaptcha.Verify(f.CaptchaID, f.CaptchaAnswer) {
			return contactCaptchaFailed
		}
		return ""
	}
	switch err := service.VerifyProvider(r.Context(), nil, provider, pages.CaptchaSecretKey, f.CaptchaToken, util.TrustedGetClientIP(r)); err {
	case nil:
		return ""
	case service.ErrCaptchaUnavailable:
		return contactCaptchaOffline
	default:
		return contactCaptchaFailed
	}
}

// deliverContact validates, captcha-checks and delivers one submission. It returns one of the contact* result keys.
func deliverContact(r *http.Request, cfg *config.AppConfig, f contactForm) string {
	if !validateContactForm(&f) {
		return contactInvalid
	}
	var contact config.ContactConfig
	if cfg != nil {
		contact = cfg.Server.Contact
	} else if global := config.GetGlobalConfig(); global != nil {
		contact = global.Server.Contact
	}
	role := "general"
	if f.Type == "abuse" || f.Type == "dmca" {
		role = "abuse"
	}
	webhookBody := fmt.Sprintf("Type: %s\n%s: %s <%s>\n%s: %s\n\n%s:\n%s\nReported URL: %s\nReason: %s\nCopyrighted work: %s\nGood-faith statement: %t\nAccuracy statement: %t\nSignature: %s\nRequest kind: %s",
		f.Type,
		Translate(r, "email.contact_notification.label_from"), f.Name, f.Email,
		Translate(r, "email.contact_notification.label_subject"), f.Subject,
		Translate(r, "email.contact_notification.label_message"), f.Message,
		f.ReportedURL, f.Reason, f.CopyrightedWork, f.GoodFaith, f.Accuracy, f.Signature, f.RequestKind)
	webhookMessage := service.ContactWebhookMessage{
		Event: role + ".contact_received", Subject: f.Subject, Body: webhookBody, Severity: "info",
		ProjectName: "wthr", ProjectVersion: Version, AppURL: util.BuildURL(r, "/"),
		FailureRateKey: util.TrustedGetClientIP(r),
	}
	webhookSent, _ := service.DispatchContactWebhooksWithRetry(r.Context(), contact, role, webhookMessage)

	smtpService := GetSMTPService(r)
	recipient := ""
	recipient = contact.ResolveContactEmail(role)
	if smtpService == nil || recipient == "" {
		if err := saveContactToDB(r, f.Name, f.Email, f.Subject, f.Message); err != nil {
			if webhookSent > 0 {
				return contactSent
			}
			return contactFailed
		}
		if webhookSent > 0 {
			return contactSent
		}
		return contactSaved
	}

	emailBody := fmt.Sprintf("%s\n\n%s: %s <%s>\n%s: %s\n\n%s:\n%s\n\n---\n%s: %s\n%s: %s\n%s: %s",
		Translate(r, "email.contact_notification.title"),
		Translate(r, "email.contact_notification.label_from"), f.Name, f.Email,
		Translate(r, "email.contact_notification.label_subject"), f.Subject,
		Translate(r, "email.contact_notification.label_message"), f.Message,
		Translate(r, "email.contact_notification.label_ip"), util.TrustedGetClientIP(r),
		Translate(r, "email.contact_notification.label_user_agent"), r.UserAgent(),
		Translate(r, "email.contact_notification.label_time"), time.Now().Format("2006-01-02 15:04:05"))
	emailBody += fmt.Sprintf("\n\nType: %s\nReported URL: %s\nReason: %s\nCopyrighted work: %s\nGood-faith statement: %t\nAccuracy statement: %t\nSignature: %s\nRequest kind: %s",
		f.Type, f.ReportedURL, f.Reason, f.CopyrightedWork, f.GoodFaith, f.Accuracy, f.Signature, f.RequestKind)
	if err := smtpService.SendEmail(recipient, Translate(r, "email.contact_notification.subject_prefix")+f.Subject, emailBody); err != nil {
		if err := saveContactToDB(r, f.Name, f.Email, f.Subject, f.Message); err != nil {
			if webhookSent > 0 {
				return contactSent
			}
			return contactFailed
		}
		if webhookSent > 0 {
			return contactSent
		}
		return contactSaved
	}
	return contactSent
}

// HandleContactFormSubmission handles the contact form POST request (API endpoint).
// POST /api/{api_version}/server/contact
func HandleContactFormSubmission(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := contactRawFromRequest(w, r, true)
		if err != nil {
			writeContactFlowError(w, r, cfg, db, contactFlowResult{Kind: "shape"})
			return
		}
		if rawID := raw["security_id"]; rawID != "" {
			if securityID := securityIDFromRequest(r, rawID); securityID != "" {
				handleSecurityContactFlowAPI(w, r, db, cfg, securityID, raw)
				return
			}
		}
		flow := processContactFlow(r, db, cfg, raw, false)
		if flow.FormToken == "" {
			if manager, err := getContactAntispam(db, cfg); err == nil {
				flow.FormToken, _ = manager.NewContactFormToken(time.Now())
			}
		}
		if flow.Kind == "review" {
			writeJSON(w, http.StatusOK, contactAPISuccess[route.ContactReviewResponse]{OK: true, Data: route.ContactReviewResponse{
				Status: "review", ReviewToken: flow.ReviewToken, FormToken: flow.FormToken,
				ConfirmAfterSeconds: cfg.Server.Pages.Contact.EffectiveAntispam().ReviewMinSeconds,
				Review:              route.ContactReview{Type: flow.Form.Type, Email: flow.Form.Email, Subject: flow.Form.Subject},
			}})
			return
		}
		if flow.Kind == "dropped" || flow.Kind == "delivered" {
			if flow.Kind == "dropped" || flow.DeliverResult == contactSent {
				writeJSON(w, http.StatusOK, contactAPISuccess[route.ContactReceivedResponse]{OK: true, Data: route.ContactReceivedResponse{
					Message: Translate(r, "success.contact.message_sent"), FormToken: flow.FormToken,
				}})
				return
			}
			if flow.DeliverResult == contactSaved {
				writeJSON(w, http.StatusOK, contactAPISuccess[route.ContactReceivedResponse]{OK: true, Data: route.ContactReceivedResponse{
					Message: Translate(r, "success.contact.message_saved"), FormToken: flow.FormToken,
				}})
				return
			}
			flow.Kind = "delivery_failed"
		}
		writeContactFlowError(w, r, cfg, db, flow)
	}
}

// HandleContactFormWeb is the no-JavaScript form handler: POST, then redirect back with a flash message.
// POST /server/contact
func HandleContactFormWeb(db *database.Store, cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := contactRawFromRequest(w, r, false)
		if err != nil {
			if maxErr, ok := err.(*http.MaxBytesError); ok {
				_ = maxErr
				http.Error(w, Translate(r, "errors.contact.submission_too_large"), http.StatusRequestEntityTooLarge)
				return
			}
			SetFlash(w, r, "error", "flash.contact_invalid")
			http.Redirect(w, r, "/server/contact", http.StatusSeeOther)
			return
		}
		if securityID := securityIDFromRequest(r, raw["security_id"]); securityID != "" {
			handleSecurityContactFlowWeb(w, r, db, cfg, securityID, raw)
			return
		}
		flow := processContactFlow(r, db, cfg, raw, true)
		if flow.Kind == "review" || flow.Kind == "edit" {
			mode := "form"
			if flow.Kind == "review" {
				mode = "review"
			}
			data := contactPageData(w, r, cfg, flow.Form.Type, mode, flow.Values, flow.FormToken, flow.ReviewToken)
			NegotiateResponse(w, r, "page/contact.tmpl", data)
			return
		}
		kind, key := "success", "flash.contact_sent"
		if flow.Kind == "delivered" && flow.DeliverResult != contactSent && flow.DeliverResult != contactSaved {
			flow.Kind = "delivery_failed"
		}
		if flow.Kind == "delivered" && flow.DeliverResult == contactSaved {
			key = "flash.contact_saved"
		}
		if flow.Kind != "delivered" && flow.Kind != "dropped" {
			renderContactFlowFailure(w, r, cfg, db, flow, "")
			return
		}
		SetFlash(w, r, kind, key)
		redirect := "/server/contact"
		if flow.Form.Type != "" {
			redirect += "?type=" + url.QueryEscape(flow.Form.Type)
		}
		http.Redirect(w, r, redirect, http.StatusSeeOther)
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// saveContactToDB saves contact form submission to database when SMTP unavailable
// Per AI.md requirements: Graceful degradation when SMTP not configured
func saveContactToDB(r *http.Request, name, email, subject, message string) error {
	dbInterface, exists := reqctx.GetValue(r.Context(), "db")
	if !exists {
		return fmt.Errorf("database not available")
	}
	db, ok := dbInterface.(*database.Store)
	if !ok || db == nil {
		return fmt.Errorf("database not available")
	}

	// contact_submissions is declared once in database.ServerSchema, which
	// database.InitDualDB executes on every startup, so no DDL runs at request
	// time any more. The CREATE TABLE that used to live here declared created_at
	// as "INTEGER NOT NULL DEFAULT (strftime('%s','now'))" - a SQLite-only
	// expression, and an epoch integer where the real schema declares DATETIME
	// holding canonical UTC text. Wherever this statement won the race the column
	// held a type no reader in this project parses. This presence check remains so
	// a database missing the schema fails with a clear error rather than a bare
	// "no such table" on the insert below.
	var present int
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		"SELECT COUNT(*) FROM contact_submissions WHERE 1 = 0",
	).Scan(&present); err != nil {
		return fmt.Errorf("contact_submissions is missing from the server database schema: %w", err)
	}

	// Insert contact submission. created_at is bound explicitly rather than left
	// to the column's default: a column default is a third implicit producer of
	// the value that no application-side discipline reaches, and on PostgreSQL and
	// MySQL it renders in the server's own zone and type instead of the canonical
	// UTC text every reader in this project parses.
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `
		INSERT INTO contact_submissions (name, email, subject, message, ip_address, user_agent, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, name, email, subject, message, util.TrustedGetClientIP(r), r.UserAgent(), dbtime.FormatSQLTimestamp(time.Now()))

	return err
}

// GetSMTPService returns the SMTP service from context if available
func GetSMTPService(r *http.Request) *service.SMTPService {
	if smtp, exists := reqctx.GetValue(r.Context(), "smtp"); exists {
		if smtpService, ok := smtp.(*service.SMTPService); ok {
			return smtpService
		}
	}
	return nil
}

// mcpEnabled reports whether the always-on MCP endpoint is available.
func mcpEnabled(cfg *config.AppConfig) bool {
	return true
}
