package server

import (
	"path"
	"regexp"
	"strings"
	"testing"
)

func TestAdminPagesUseOneShellContainerAndPlaceDrawerAfterFooter(t *testing.T) {
	pageNames, err := TemplatePageNames()
	if err != nil {
		t.Fatal(err)
	}
	classAttribute := regexp.MustCompile(`\bclass="([^"]*)"`)
	for _, pageName := range pageNames {
		if !IsAdminPageTemplate(pageName) || pageName == "admin/maintenance_shell.tmpl" {
			continue
		}
		source, err := templatesFS.ReadFile(path.Join("template", pageName))
		if err != nil {
			t.Fatalf("read %s: %v", pageName, err)
		}
		for _, attribute := range classAttribute.FindAllStringSubmatch(string(source), -1) {
			for _, className := range strings.Fields(attribute[1]) {
				if className == "container" || strings.HasPrefix(className, "container-") {
					t.Errorf("%s defines %q inside the shared admin container", pageName, className)
				}
			}
		}
	}

	header, err := templatesFS.ReadFile("template/partial/admin/header.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	headerSource := string(header)
	checkboxStart := strings.Index(headerSource, `<input class="admin-drawer-state"`)
	shellStart := strings.Index(headerSource, `<div class="admin-shell">`)
	if checkboxStart < 0 || shellStart < 0 || checkboxStart > shellStart {
		t.Fatal("admin drawer checkbox must be a body sibling before the admin shell")
	}
	if strings.Count(headerSource, `class="admin-content container"`) != 1 {
		t.Fatal("admin shell must provide exactly one container for every page")
	}

	footer, err := templatesFS.ReadFile("template/partial/admin/footer.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	footerSource := string(footer)
	footerEnd := strings.Index(footerSource, "</footer>")
	shellEnd := strings.LastIndex(footerSource, "</div>")
	navigation := strings.Index(footerSource, `{{template "admin_navigation" .}}`)
	scrim := strings.Index(footerSource, `<label class="admin-drawer-scrim"`)
	if footerEnd < 0 || shellEnd < footerEnd || navigation < shellEnd || scrim < navigation {
		t.Fatal("admin drawer and scrim must be body siblings after the footer and shell")
	}
}
