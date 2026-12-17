package route

import "encoding/json"

type AdminBrandingResponse struct {
	Branding AdminBrandingValues `json:"branding"`
	SEO      AdminSEOValues      `json:"seo"`
	Web      AdminBrandingWeb    `json:"web"`
}

type AdminBrandingValues struct {
	Title       string               `json:"title"`
	Tagline     string               `json:"tagline"`
	Description string               `json:"description"`
	Favicon     string               `json:"favicon"`
	Logo        string               `json:"logo"`
	Content     AdminBrandingContent `json:"content"`
}

type AdminBrandingContent struct {
	Header  AdminOperatorContent `json:"header"`
	About   AdminOperatorContent `json:"about"`
	Privacy AdminOperatorContent `json:"privacy"`
	Footer  AdminOperatorContent `json:"footer"`
	Terms   AdminOperatorContent `json:"terms"`
}

type AdminOperatorContent struct {
	Format string          `json:"format"`
	Body   json.RawMessage `json:"body"`
}

type AdminSEOValues struct {
	Keywords       []string          `json:"keywords"`
	Author         string            `json:"author"`
	OGImage        string            `json:"og_image"`
	TwitterHandle  string            `json:"twitter_handle"`
	TitleSeparator string            `json:"title_separator"`
	MetaTags       map[string]string `json:"meta_tags"`
	Canonical      string            `json:"canonical"`
	Noindex        bool              `json:"noindex"`
	OpenGraph      AdminOpenGraph    `json:"opengraph"`
	Twitter        AdminTwitterCard  `json:"twitter"`
	Verification   AdminVerification `json:"verification"`
	Sitemap        AdminSitemap      `json:"sitemap"`
	Feed           AdminFeed         `json:"feed"`
}

type AdminOpenGraph struct {
	Enabled  bool   `json:"enabled"`
	Type     string `json:"type"`
	SiteName string `json:"site_name"`
}

type AdminTwitterCard struct {
	Enabled bool   `json:"enabled"`
	Card    string `json:"card"`
	Creator string `json:"creator"`
}

type AdminVerification struct {
	Google    string                  `json:"google"`
	Bing      string                  `json:"bing"`
	Yandex    string                  `json:"yandex"`
	Baidu     string                  `json:"baidu"`
	Pinterest string                  `json:"pinterest"`
	Facebook  string                  `json:"facebook"`
	Custom    []AdminVerificationMeta `json:"custom"`
}

type AdminVerificationMeta struct {
	Name     string `json:"name"`
	Property string `json:"property"`
	Content  string `json:"content"`
}

type AdminSitemap struct {
	MaxURLs       int  `json:"max_urls"`
	IncludeImages bool `json:"include_images"`
}

type AdminFeed struct {
	MaxItems int    `json:"max_items"`
	Title    string `json:"title"`
}

type AdminBrandingWeb struct {
	UI AdminBrandingUI `json:"ui"`
}

type AdminBrandingUI struct {
	Theme  string `json:"theme"`
	Accent string `json:"accent"`
}

type AdminBrandingPatchRequest struct {
	Branding map[string]json.RawMessage `json:"branding,omitempty"`
	SEO      map[string]json.RawMessage `json:"seo,omitempty"`
	Web      *AdminBrandingWebPatch     `json:"web,omitempty"`
}

type AdminBrandingWebPatch struct {
	UI map[string]json.RawMessage `json:"ui,omitempty"`
}

type AdminBrandingUpdateResponse struct {
	Message  string              `json:"message"`
	Branding AdminBrandingValues `json:"branding"`
	SEO      AdminSEOValues      `json:"seo"`
	Web      AdminBrandingWeb    `json:"web"`
}
