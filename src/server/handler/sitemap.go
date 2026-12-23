package handler

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

type sitemapURL struct {
	Loc        string         `xml:"loc"`
	LastMod    string         `xml:"lastmod,omitempty"`
	ChangeFreq string         `xml:"changefreq"`
	Priority   string         `xml:"priority"`
	Images     []sitemapImage `xml:"image:image,omitempty"`
}

type sitemapImage struct {
	Loc string `xml:"image:loc"`
}

type sitemapURLSet struct {
	XMLName xml.Name     `xml:"urlset"`
	XMLNS   string       `xml:"xmlns,attr"`
	ImageNS string       `xml:"xmlns:image,attr,omitempty"`
	URLs    []sitemapURL `xml:"url"`
}

type sitemapIndex struct {
	XMLName xml.Name     `xml:"sitemapindex"`
	XMLNS   string       `xml:"xmlns,attr"`
	Entries []sitemapRef `xml:"sitemap"`
}

type sitemapRef struct {
	Loc string `xml:"loc"`
}

// buildSitemap lists the public pages that robots.txt allows, as absolute URLs
// built for the request host, capped at max_urls (AI.md requirements "Scope").
func buildSitemap(r *http.Request, registry *serverroute.PageRegistry) (sitemapURLSet, error) {
	robots := config.DefaultRobotsConfig()
	adminPath := config.DefaultAdminPath
	if cfg := config.GetGlobalConfig(); cfg != nil {
		robots = cfg.Web.Robots
		adminPath = cfg.GetAdminPath()
	}

	pages, err := registry.Pages()
	if err != nil {
		return sitemapURLSet{}, err
	}
	today := time.Now().UTC().Format("2006-01-02")
	set := sitemapURLSet{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	imageURL := ""
	includeImages := false
	if cfg := config.GetGlobalConfig(); cfg != nil {
		includeImages = cfg.Server.SEO.Sitemap.IncludeImages
		if includeImages && cfg.Server.SEO.OpenGraph.Enabled {
			imageURL = sitemapImageURL(r, cfg.Server.SEO.OGImage)
		}
	}
	if includeImages {
		set.ImageNS = "http://www.google.com/schemas/sitemap-image/1.1"
	}
	for _, page := range pages {
		if !page.Metadata.Sitemap || !robots.Allows(page.Path, adminPath) {
			continue
		}
		entry := sitemapURL{Loc: util.BuildURL(r, page.Path), ChangeFreq: page.Metadata.ChangeFreq, Priority: page.Metadata.Priority}
		if page.Metadata.Dynamic {
			entry.LastMod = today
		}
		if imageURL != "" {
			entry.Images = []sitemapImage{{Loc: imageURL}}
		}
		set.URLs = append(set.URLs, entry)
	}
	return set, nil
}

func sitemapImageURL(r *http.Request, configured string) string {
	configured = strings.TrimSpace(configured)
	if configured == "" || strings.HasPrefix(strings.ToLower(configured), "data:image/") {
		return ""
	}
	if parsed, err := url.Parse(configured); err == nil && parsed.IsAbs() {
		if parsed.Scheme == "https" && parsed.Host != "" {
			return configured
		}
		return ""
	}
	if filepath.Base(configured) != configured {
		return ""
	}
	return util.BuildURL(r, "/assets/"+url.PathEscape(configured))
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
	maxURLs := config.DefaultSitemapMaxURLs
	if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.SEO.Sitemap.MaxURLs > 0 {
		maxURLs = cfg.Server.SEO.Sitemap.MaxURLs
	}
	if len(sitemap.URLs) > maxURLs {
		index := sitemapIndex{XMLNS: sitemap.XMLNS}
		for shard := 1; shard*maxURLs <= len(sitemap.URLs); shard++ {
			index.Entries = append(index.Entries, sitemapRef{Loc: util.BuildURL(r, "/sitemap-"+strconv.Itoa(shard)+".xml")})
		}
		if len(sitemap.URLs)%maxURLs != 0 {
			index.Entries = append(index.Entries, sitemapRef{Loc: util.BuildURL(r, "/sitemap-"+strconv.Itoa(len(sitemap.URLs)/maxURLs+1)+".xml")})
		}
		writeSitemapXML(w, r, index)
		return
	}
	writeSitemapXML(w, r, sitemap)
}

func writeSitemapXML(w http.ResponseWriter, r *http.Request, value any) {
	body, err := xml.MarshalIndent(value, "", "  ")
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

func (h *AdminWebHandler) ServeSitemapShard(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(chi.URLParam(r, "*"), "sitemap-")
	path = strings.TrimSuffix(path, ".xml")
	shard, err := strconv.Atoi(path)
	if err != nil || shard < 1 {
		http.NotFound(w, r)
		return
	}
	sitemap, err := buildSitemap(r, h.pageRegistry)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	maxURLs := config.DefaultSitemapMaxURLs
	if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.SEO.Sitemap.MaxURLs > 0 {
		maxURLs = cfg.Server.SEO.Sitemap.MaxURLs
	}
	start := (shard - 1) * maxURLs
	if len(sitemap.URLs) <= maxURLs || start >= len(sitemap.URLs) {
		http.NotFound(w, r)
		return
	}
	end := start + maxURLs
	if end > len(sitemap.URLs) {
		end = len(sitemap.URLs)
	}
	sitemap.URLs = sitemap.URLs[start:end]
	writeSitemapXML(w, r, sitemap)
}
