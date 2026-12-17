package app

import (
	"strings"
	"testing"

	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// TestAdminRoutesUseOnlyValidAdminRootPaths checks every operator route in the
// canonical catalog against the closed admin section list from AI.md PART 17.
func TestAdminRoutesUseOnlyValidAdminRootPaths(t *testing.T) {
	count := 0
	for _, definition := range serverroute.Catalog() {
		route := definition.Route
		if route.Auth != "operator" || !strings.Contains(route.Path, "{admin_path}") {
			continue
		}
		count++
		_, tail, ok := strings.Cut(route.Path, "{admin_path}/")
		if !ok || tail == "" {
			continue
		}
		section, _, _ := strings.Cut(tail, "/")
		if section == "{admin_username}" {
			continue
		}
		if !util.IsValidAdminRootPath(section) {
			t.Errorf("operator route %q starts with %q, which is not in validAdminRootPaths", route.Path, section)
		}
	}
	if count < 50 {
		t.Fatalf("catalog contains %d operator routes under {admin_path}, expected at least 50", count)
	}
}
