package handler

import (
	"encoding/xml"
	"net/http"
	"time"

	"github.com/webappsgo/wthr/src/config"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

type sitemapURL struct {
	Loc        string `xml:"loc"`
	LastMod    string `xml:"lastmod,omitempty"`
	ChangeFreq string `xml:"changefreq"`
	Priority   string `xml:"priority"`
}

type sitemapURLSet struct {
	XMLName xml.Name     `xml:"urlset"`
	XMLNS   string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

// buildSitemap lists the public pages that robots.txt allows, as absolute URLs
// built for the request host, capped at max_urls (AI.md requirements "Scope").
func buildSitemap(r *http.Request, registry *serverroute.PageRegistry) (sitemapURLSet, error) {
	robots := config.DefaultRobotsConfig()
	adminPath := config.DefaultAdminPath
	maxURLs := config.DefaultSitemapMaxURLs
	if cfg := config.GetGlobalConfig(); cfg != nil {
		robots = cfg.Web.Robots
		adminPath = cfg.GetAdminPath()
		if cfg.Server.SEO.Sitemap.MaxURLs > 0 {
			maxURLs = cfg.Server.SEO.Sitemap.MaxURLs
		}
	}

	pages, err := registry.Pages()
	if err != nil {
		return sitemapURLSet{}, err
	}
	today := time.Now().UTC().Format("2006-01-02")
	set := sitemapURLSet{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	for _, page := range pages {
		if len(set.URLs) >= maxURLs {
			break
		}
		if !page.Metadata.Sitemap || !robots.Allows(page.Path, adminPath) {
			continue
		}
		entry := sitemapURL{Loc: util.BuildURL(r, page.Path), ChangeFreq: page.Metadata.ChangeFreq, Priority: page.Metadata.Priority}
		if page.Metadata.Dynamic {
			entry.LastMod = today
		}
		set.URLs = append(set.URLs, entry)
	}
	return set, nil
}

// ServeSitemap serves /sitemap.xml. It is always served; there is no setting
// that turns it off (AI.md requirements). It is a fixed-format file: no content
// negotiation, GET and HEAD only.
func (h *AdminWebHandler) ServeSitemap(w http.ResponseWriter, r *http.Request) {
	sitemap, err := buildSitemap(r, h.pageRegistry)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	body, err := xml.MarshalIndent(sitemap, "", "  ")
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(xml.Header))
	_, _ = w.Write(body)
	_, _ = w.Write([]byte("\n"))
}
