package route

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// PageMetadata records the sitemap data already maintained by the current
// page contract. A false Sitemap value excludes the page.
type PageMetadata struct {
	Sitemap    bool
	Priority   string
	ChangeFreq string
	Dynamic    bool
	TitleKey   string
	DescKey    string
	Order      int
}

// Page is a rendered GET route and the metadata associated with that page.
type Page struct {
	Path     string
	Metadata PageMetadata
}

// PageRegistry records rendered pages independently from state-changing
// routes. Child registries can be composed into a global page registry.
type PageRegistry struct {
	mu       sync.RWMutex
	pages    map[string]Page
	children []*PageRegistry
}

func NewPageRegistry() *PageRegistry {
	return &PageRegistry{pages: make(map[string]Page)}
}

// Add records one rendered PAGE route. Actions and API/INTERNAL routes are
// rejected because they do not represent rendered pages.
func (r *PageRegistry) Add(route Route, metadata PageMetadata) error {
	if r == nil {
		return fmt.Errorf("page registry is nil")
	}
	if route.ContractIncomplete {
		return nil
	}
	if route.Kind != KindPage || route.Method != http.MethodGet {
		return fmt.Errorf("%s %s is not a rendered PAGE route", route.Method, route.Path)
	}
	if route.Handler == nil {
		return fmt.Errorf("page %s has no handler", route.Path)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pages == nil {
		r.pages = make(map[string]Page)
	}
	if _, exists := r.pages[route.Path]; exists {
		return fmt.Errorf("duplicate rendered page %s", route.Path)
	}
	r.pages[route.Path] = Page{Path: route.Path, Metadata: metadata}
	return nil
}

// Compose adds a child page registry, such as Help or Preferences, to this
// registry. Duplicate paths are reported when Pages is read.
func (r *PageRegistry) Compose(child *PageRegistry) error {
	if r == nil || child == nil || r == child {
		return fmt.Errorf("invalid page registry composition")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.children {
		if existing == child {
			return fmt.Errorf("page registry is already composed")
		}
	}
	r.children = append(r.children, child)
	return nil
}

// Pages returns all local and composed pages, failing if any path is
// registered more than once in the composed tree.
func (r *PageRegistry) Pages() ([]Page, error) {
	if r == nil {
		return nil, nil
	}
	r.mu.RLock()
	local := make([]Page, 0, len(r.pages))
	for _, page := range r.pages {
		local = append(local, page)
	}
	children := append([]*PageRegistry(nil), r.children...)
	r.mu.RUnlock()
	pages := make(map[string]Page, len(local))
	for _, page := range local {
		pages[page.Path] = page
	}
	for _, child := range children {
		childPages, err := child.Pages()
		if err != nil {
			return nil, err
		}
		for _, page := range childPages {
			if _, exists := pages[page.Path]; exists {
				return nil, fmt.Errorf("duplicate rendered page %s", page.Path)
			}
			pages[page.Path] = page
		}
	}
	result := make([]Page, 0, len(pages))
	for _, page := range pages {
		result = append(result, page)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result, nil
}

// DirectChildren returns registered pages exactly one path segment below hub.
func (r *PageRegistry) DirectChildren(hub string) ([]Page, error) {
	pages, err := r.Pages()
	if err != nil {
		return nil, err
	}
	prefix := hub + "/"
	result := make([]Page, 0)
	for _, page := range pages {
		if !strings.HasPrefix(page.Path, prefix) || strings.Contains(strings.TrimPrefix(page.Path, prefix), "/") {
			continue
		}
		if page.Metadata.TitleKey == "" || page.Metadata.DescKey == "" || page.Metadata.Order < 1 {
			return nil, fmt.Errorf("hub page %s has incomplete metadata", page.Path)
		}
		result = append(result, page)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Metadata.Order == result[j].Metadata.Order {
			return result[i].Path < result[j].Path
		}
		return result[i].Metadata.Order < result[j].Metadata.Order
	})
	return result, nil
}
