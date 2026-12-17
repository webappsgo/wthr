package generator

import "testing"

func TestExtractRegisteredPageRoutesUsesCanonicalCatalog(t *testing.T) {
	routes, err := ExtractRegisteredPageRoutes("ignored")
	if err != nil {
		t.Fatalf("ExtractRegisteredPageRoutes: %v", err)
	}
	if len(routes) == 0 {
		t.Fatal("canonical PAGE route catalog is empty")
	}
	for _, route := range routes {
		if route.Kind != "page" {
			t.Errorf("non-PAGE route returned: %+v", route)
		}
	}
}
