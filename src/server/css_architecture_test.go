package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
	"github.com/webappsgo/wthr/src/common/theme"
)

func TestSharedThemePaletteMatchesEmbeddedCSS(t *testing.T) {
	data, err := staticFS.ReadFile("static/css/common.css")
	if err != nil {
		t.Fatal(err)
	}
	stylesheet := string(data)
	sections := map[string]string{
		"dark":  cssThemeSection(t, stylesheet, `:root\s*`),
		"light": cssThemeSection(t, stylesheet, `html\.theme-light,\s*\[data-theme="light"\]\s*`),
	}
	roles := map[string]string{
		"--color-bg":           "Background",
		"--color-text":         "Foreground",
		"--color-primary":      "Primary",
		"--color-secondary":    "Secondary",
		"--color-accent":       "Accent",
		"--color-success":      "Success",
		"--color-warning":      "Warning",
		"--color-error":        "Error",
		"--color-info":         "Info",
		"--color-bg-card":      "Surface",
		"--color-bg-secondary": "SurfaceAlt",
		"--color-border":       "Border",
		"--color-muted":        "Muted",
	}
	for _, item := range []struct {
		name    string
		palette theme.ThemePalette
	}{
		{name: "dark", palette: theme.ThemePaletteDark},
		{name: "light", palette: theme.ThemePaletteLight},
	} {
		values := make(map[string]string, len(roles))
		for _, role := range roles {
			field := reflect.ValueOf(item.palette).FieldByName(role)
			values[role] = field.String()
		}
		for cssRole, paletteRole := range roles {
			pattern := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(cssRole) + `:\s*(#[0-9a-fA-F]{6})\s*;`)
			match := pattern.FindStringSubmatch(sections[item.name])
			if len(match) != 2 {
				t.Errorf("%s theme CSS does not define %s", item.name, cssRole)
				continue
			}
			if !strings.EqualFold(match[1], values[paletteRole]) {
				t.Errorf("%s theme %s = %s, Go palette %s = %s", item.name, cssRole, match[1], paletteRole, values[paletteRole])
			}
		}
	}
}

func cssThemeSection(t *testing.T, stylesheet, selector string) string {
	t.Helper()
	pattern := regexp.MustCompile(`(?s)` + selector + `([^{}]*)\{([^{}]*)\}`)
	match := pattern.FindStringSubmatch(stylesheet)
	if len(match) != 3 {
		t.Fatalf("common.css has no declaration block for %s", selector)
	}
	return match[2]
}

func TestEmbeddedStylesheetsUseCascadeLayers(t *testing.T) {
	files := 0
	err := fs.WalkDir(staticFS, "static/css", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Ext(name) != ".css" {
			return nil
		}
		files++
		data, err := staticFS.ReadFile(name)
		if err != nil {
			return err
		}
		want := map[string]string{
			"common.css":     "@layer reset, tokens, base, components, pages, utilities;",
			"components.css": "@layer components {",
			"public.css":     "@layer pages {",
			"admin.css":      "@layer pages {",
		}[path.Base(name)]
		if want == "" {
			return fmt.Errorf("unexpected project stylesheet %s; add it to the documented four-file CSS system", name)
		}
		if !strings.HasPrefix(strings.TrimSpace(string(data)), want) {
			t.Errorf("%s must begin with %s", name, want)
		}
		allowedLayers := map[string]map[string]bool{
			"common.css":     {"reset": true, "tokens": true, "base": true, "utilities": true},
			"components.css": {"components": true},
			"public.css":     {"pages": true},
			"admin.css":      {"pages": true},
		}[path.Base(name)]

		parser := css.NewParser(parse.NewInput(bytes.NewReader(data)), false)
		currentLayer := ""
		layerStack := make([]string, 0, 8)
		blockStack := make([]bool, 0, 8)
		for {
			grammar, _, value := parser.Next()
			if grammar == css.ErrorGrammar {
				if !errors.Is(parser.Err(), io.EOF) {
					t.Errorf("%s CSS parse error at byte %d: %v", name, parser.Offset(), parser.Err())
				}
				break
			}
			switch grammar {
			case css.BeginAtRuleGrammar:
				blockStack = append(blockStack, true)
				layerStack = append(layerStack, currentLayer)
				if strings.EqualFold(string(value), "@layer") {
					var layerName strings.Builder
					for _, token := range parser.Values() {
						layerName.Write(token.Data)
					}
					currentLayer = strings.TrimSpace(layerName.String())
					if !allowedLayers[currentLayer] {
						t.Errorf("%s uses unexpected cascade layer %q", name, currentLayer)
					}
				}
			case css.EndAtRuleGrammar:
				if len(blockStack) == 0 {
					t.Errorf("%s has an unmatched at-rule block at byte %d", name, parser.Offset())
					continue
				}
				currentLayer = layerStack[len(layerStack)-1]
				layerStack = layerStack[:len(layerStack)-1]
				blockStack = blockStack[:len(blockStack)-1]
			case css.BeginRulesetGrammar, css.DeclarationGrammar:
				if currentLayer == "" {
					t.Errorf("%s has an unlayered rule at byte %d", name, parser.Offset())
				} else if !allowedLayers[currentLayer] {
					t.Errorf("%s has a rule in unexpected cascade layer %q at byte %d", name, currentLayer, parser.Offset())
				}
			}
		}
		if len(blockStack) != 0 {
			t.Errorf("%s has %d unclosed at-rule blocks", name, len(blockStack))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatal("embedded CSS directory contains no stylesheets")
	}
}

func TestEmbeddedStylesheetsEnforceSelectorAndImportantRules(t *testing.T) {
	commentPattern := regexp.MustCompile(`(?s)/\*.*?\*/`)
	selectorPattern := regexp.MustCompile(`([^{}]+)\{`)
	idPattern := regexp.MustCompile(`(^|[^A-Za-z0-9_-])#[A-Za-z_][\w-]*`)
	classPattern := regexp.MustCompile(`\.[A-Za-z_][\w-]*`)
	attributePattern := regexp.MustCompile(`\[[^\]]+\]`)
	pseudoClassPattern := regexp.MustCompile(`:[A-Za-z_][\w-]*(\([^)]*\))?`)
	bareElementSubjectPattern := regexp.MustCompile(`(^|[\s>+~])([A-Za-z][A-Za-z0-9-]*)(:[A-Za-z-]+(\([^)]*\))?)*$`)
	importantPattern := regexp.MustCompile(`!\s*important\b`)
	physicalPropertyPattern := regexp.MustCompile(`(?m)^\s*(margin-(left|right|top|bottom)|padding-(left|right|top|bottom)|border-(left|right|top|bottom)(-(color|style|width))?|inset-(left|right|top|bottom)|(left|right|top|bottom)|text-align\s*:\s*(left|right)|float\s*:\s*(left|right)|clear\s*:\s*(left|right))\s*:`)
	ownedElements := map[string]map[string]bool{
		".info-list":    {"dt": true, "dd": true},
		".data-table":   {"th": true, "td": true},
		".code-block":   {"pre": true},
		".site-footer":  {"p": true, "a": true},
		".footer-onion": {"a": true, "button": true, "code": true},
		".footer-i2p":   {"a": true, "button": true, "code": true},
		".toggle":       {"input": true, "label": true},
		".feature-list": {"li": true},
	}

	err := fs.WalkDir(staticFS, "static/css", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Ext(name) != ".css" {
			return nil
		}
		data, err := staticFS.ReadFile(name)
		if err != nil {
			return err
		}
		clean := commentPattern.ReplaceAll(data, nil)
		if physical := physicalPropertyPattern.FindAll(clean, -1); len(physical) != 0 {
			for _, property := range physical {
				t.Errorf("%s uses a physical directional property %q", name, strings.TrimSpace(string(property)))
			}
		}
		for _, match := range selectorPattern.FindAllSubmatchIndex(clean, -1) {
			selector := strings.TrimSpace(string(clean[match[2]:match[3]]))
			if strings.HasPrefix(selector, "@") {
				continue
			}
			if idPattern.MatchString(selector) {
				t.Errorf("%s has an ID selector %q", name, selector)
			}
			if path.Base(name) != "components.css" {
				continue
			}
			for _, part := range strings.Split(selector, ",") {
				classes := len(classPattern.FindAllString(part, -1))
				attributes := len(attributePattern.FindAllString(part, -1))
				pseudoClasses := len(pseudoClassPattern.FindAllString(part, -1))
				if classes+attributes+pseudoClasses > 4 {
					t.Errorf("%s component selector exceeds specificity (0,4,1): %q", name, strings.TrimSpace(part))
				}
				part = strings.TrimSpace(part)
				if subject := bareElementSubjectPattern.FindStringSubmatchIndex(part); subject != nil {
					element := part[subject[4]:subject[5]]
					ancestors := part[:subject[0]]
					parentClasses := classPattern.FindAllString(ancestors, -1)
					if len(parentClasses) != 0 {
						parent := parentClasses[len(parentClasses)-1]
						if !ownedElements[parent][element] {
							t.Errorf("%s styles bare <%s> under non-owning component %s: %q", name, element, parent, part)
						}
					}
				}
			}
		}
		for _, match := range importantPattern.FindAllIndex(clean, -1) {
			if !cssImportantAllowed(clean, match[0]) {
				t.Errorf("%s uses !important outside print or reduced-motion rules at byte %d", name, match[0])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEmbeddedTemplateClassesHaveProjectStyles(t *testing.T) {
	commentPattern := regexp.MustCompile(`(?s)<!--.*?-->`)
	actionPattern := regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	tagPattern := regexp.MustCompile(`(?s)<[A-Za-z][^>]*>`)
	classAttributePattern := regexp.MustCompile(`(?i)\bclass\s*=\s*["']([^"']*)["']`)
	classNamePattern := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
	styleSelectorPattern := regexp.MustCompile(`(?s)([^{}]+)\{`)
	styleClassPattern := regexp.MustCompile(`\.([A-Za-z_][A-Za-z0-9_-]*)`)
	hookPattern := regexp.MustCompile(`(?i)\bdata-js-[A-Za-z0-9_-]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+))?`)
	stateClass := func(name string) bool {
		return strings.HasPrefix(name, "is-") || strings.HasPrefix(name, "has-") || strings.HasPrefix(name, "js-") ||
			name == "active" || name == "open" || name == "selected" || name == "disabled" || name == "loading" || name == "copied"
	}
	allowed := cataloguedStyleClasses(t)

	styled := make(map[string]bool)
	if err := fs.WalkDir(staticFS, "static/css", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Ext(name) != ".css" {
			return nil
		}
		data, err := staticFS.ReadFile(name)
		if err != nil {
			return err
		}
		clean := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAll(data, nil)
		for _, match := range styleSelectorPattern.FindAllSubmatch(clean, -1) {
			selector := strings.TrimSpace(string(match[1]))
			if strings.HasPrefix(selector, "@") {
				continue
			}
			for _, class := range styleClassPattern.FindAllStringSubmatch(selector, -1) {
				styled[class[1]] = true
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	violations := make(map[string]bool)
	if err := fs.WalkDir(templatesFS, "template", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Ext(name) != ".tmpl" {
			return nil
		}
		data, err := templatesFS.ReadFile(name)
		if err != nil {
			return err
		}
		markup := commentPattern.ReplaceAll(data, nil)
		for _, tag := range tagPattern.FindAll(markup, -1) {
			hasTemplateAction := actionPattern.Match(tag)
			cleanTag := actionPattern.ReplaceAll(tag, []byte(" "))
			attribute := classAttributePattern.FindSubmatch(cleanTag)
			if len(attribute) != 2 {
				continue
			}
			classes := strings.Fields(string(attribute[1]))
			styledOnTag := false
			for _, class := range classes {
				if classNamePattern.MatchString(class) && styled[class] {
					styledOnTag = true
					break
				}
			}
			hasJSHook := hookPattern.Match(tag)
			for _, class := range classes {
				if !classNamePattern.MatchString(class) || styled[class] || strings.HasPrefix(class, "page-") {
					continue
				}
				if strings.HasSuffix(class, "-") && hasTemplateAction {
					continue
				}
				if styledOnTag && (hasJSHook || stateClass(class)) {
					continue
				}
				label := name + ": ." + class
				if !allowed[class] {
					label += " (uncatalogued)"
				}
				violations[label] = true
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		unresolved := make([]string, 0, len(violations))
		for violation := range violations {
			unresolved = append(unresolved, violation)
		}
		sort.Strings(unresolved)
		t.Errorf("embedded templates use classes that no project stylesheet styles:\n%s", strings.Join(unresolved, "\n"))
	}
}

func TestTemplatesDoNotUseLegacyCardClasses(t *testing.T) {
	commentPattern := regexp.MustCompile(`(?s)<!--.*?-->`)
	tagPattern := regexp.MustCompile(`(?s)<[A-Za-z][^>]*>`)
	classAttributePattern := regexp.MustCompile(`(?i)\bclass\s*=\s*["']([^"']*)["']`)
	legacy := map[string]bool{
		"card": true, "card-body": true, "card-header": true,
		"card-footer": true, "card-title": true, "admin-card": true,
		"content-header": true, "admin-page-container": true,
		"admin-page-intro": true, "page-header-subtitle": true,
		"admin-header":  true,
		"admin-section": true, "admin-section-card": true,
		"admin-section-title": true, "admin-page-card": true,
		"admin-page-card-title": true, "support-card": true,
		"feature-card": true,
	}
	if err := fs.WalkDir(templatesFS, "template", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Ext(name) != ".tmpl" {
			return nil
		}
		data, err := templatesFS.ReadFile(name)
		if err != nil {
			return err
		}
		markup := commentPattern.ReplaceAll(data, nil)
		for _, tag := range tagPattern.FindAll(markup, -1) {
			cleanTag := regexp.MustCompile(`(?s)\{\{.*?\}\}`).ReplaceAll(tag, []byte(" "))
			attribute := classAttributePattern.FindSubmatch(cleanTag)
			if len(attribute) != 2 {
				continue
			}
			for _, class := range strings.Fields(string(attribute[1])) {
				if legacy[class] {
					t.Errorf("%s uses legacy .%s; use .section-card", name, class)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAdminInviteAndUserCreationTemplateContracts(t *testing.T) {
	inviteTemplate, err := templatesFS.ReadFile("template/admin/admin_user_invites.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	inviteMarkup := string(inviteTemplate)
	tableStart := strings.Index(inviteMarkup, "<tbody>")
	tableEnd := strings.Index(inviteMarkup, "</tbody>")
	if tableStart < 0 || tableEnd <= tableStart {
		t.Fatal("user invite list must have a table body")
	}
	inviteRows := inviteMarkup[tableStart:tableEnd]
	for _, secretField := range []string{"invite_url", ".code", ".token", ".hash"} {
		if strings.Contains(inviteRows, secretField) {
			t.Errorf("user invite rows must not expose %q", secretField)
		}
	}
	if !strings.Contains(inviteMarkup[:tableStart], `{{if .invite_url}}`) {
		t.Error("the one-time invite URL must be shown only in the page-level result")
	}
	for _, contract := range []string{`class="copy-value" id="user-invite-link"`, `data-js-copy`, `settings.tokens_shown_once`} {
		if !strings.Contains(inviteMarkup[:tableStart], contract) {
			t.Errorf("page-level invite result is missing the copy contract %q", contract)
		}
	}

	usersTemplate, err := templatesFS.ReadFile("template/admin/admin_users.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	usersMarkup := string(usersTemplate)
	createGuard := strings.Index(usersMarkup, `{{if eq .page "users"}}`)
	createSection := strings.Index(usersMarkup, `aria-labelledby="create-user-heading"`)
	createAction := strings.Index(usersMarkup, `path (printf "%s/users" .admin_path)`)
	settingsGuard := strings.Index(usersMarkup, `{{if .settings}}`)
	settingsAction := strings.Index(usersMarkup, `path (printf "%s/users/settings" .admin_path)`)
	if createGuard < 0 || createSection <= createGuard || createAction <= createGuard {
		t.Error("direct user creation must be scoped to the /users management page")
	}
	if settingsGuard < 0 || settingsAction <= settingsGuard {
		t.Error("user settings controls must be scoped to settings-page data")
	}
	for _, contract := range []string{`class="copy-value" id="user-activation-link"`, `data-js-copy`, `settings.tokens_shown_once`} {
		if !strings.Contains(usersMarkup, contract) {
			t.Errorf("direct-create activation result is missing the copy contract %q", contract)
		}
	}
	for _, role := range []string{`value="admin"`, `value="moderator"`, `value="user"`} {
		if !strings.Contains(usersMarkup, role) {
			t.Errorf("direct-create role choices are missing the built-in role %q", role)
		}
	}
	if strings.Contains(usersMarkup, `range .roles`) {
		t.Error("direct-create role choices must not include custom roles")
	}
}

func TestEmbeddedCopyButtonsFollowDocumentedContract(t *testing.T) {
	tagPattern := regexp.MustCompile(`(?is)<button\b[^>]*>`)
	classPattern := regexp.MustCompile(`(?i)\bclass\s*=\s*["']([^"']*)["']`)
	checks := []struct {
		name    string
		pattern *regexp.Regexp
	}{
		{name: "type=button", pattern: regexp.MustCompile(`(?i)\btype\s*=\s*["']button["']`)},
		{name: "data-js-copy", pattern: regexp.MustCompile(`\bdata-js-copy(?:\s|=|>)`)},
		{name: "data-copy or data-copy-target", pattern: regexp.MustCompile(`\bdata-copy(?:-target)?\s*=`)},
		{name: "translated copied label", pattern: regexp.MustCompile(`\bdata-copied-label\s*=`)},
		{name: "aria-live=polite", pattern: regexp.MustCompile(`(?i)\baria-live\s*=\s*["']polite["']`)},
	}
	if err := fs.WalkDir(templatesFS, "template", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Ext(name) != ".tmpl" {
			return nil
		}
		data, err := templatesFS.ReadFile(name)
		if err != nil {
			return err
		}
		for _, tag := range tagPattern.FindAll(data, -1) {
			class := classPattern.FindSubmatch(tag)
			hasCopyClass := false
			if len(class) == 2 {
				for _, className := range strings.Fields(string(class[1])) {
					if className == "copy-btn" {
						hasCopyClass = true
						break
					}
				}
			}
			if !hasCopyClass {
				continue
			}
			for _, check := range checks {
				if !check.pattern.Match(tag) {
					t.Errorf("%s copy button is missing %s: %s", name, check.name, tag)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialCopyButtonsReadVisibleCopyValues(t *testing.T) {
	credentialCopies := []struct {
		file string
		id   string
	}{
		{file: "template/page/setup_api_token.tmpl", id: "api-token"},
		{file: "template/admin/admin_profile.tmpl", id: "admin-profile-token"},
		{file: "template/partial/account/token_created.tmpl", id: "created-token"},
		{file: "template/page/user/security.tmpl", id: "user-recovery-keys-list"},
	}
	elementPattern := regexp.MustCompile(`(?is)<[a-z][^>]*>`)
	classPattern := regexp.MustCompile(`(?i)\bclass\s*=\s*["']([^"']*)["']`)
	for _, credential := range credentialCopies {
		data, err := templatesFS.ReadFile(credential.file)
		if err != nil {
			t.Fatalf("read %s: %v", credential.file, err)
		}
		idPattern := regexp.MustCompile(`(?i)\bid\s*=\s*["']` + regexp.QuoteMeta(credential.id) + `["']`)
		var visibleValue bool
		for _, tag := range elementPattern.FindAll(data, -1) {
			if !idPattern.Match(tag) {
				continue
			}
			class := classPattern.FindSubmatch(tag)
			visibleValue = len(class) == 2 && strings.Contains(" "+string(class[1])+" ", " copy-value ")
			break
		}
		if !visibleValue {
			t.Errorf("%s credential %q must be rendered in a .copy-value element", credential.file, credential.id)
		}
		buttonPattern := regexp.MustCompile(`(?is)<button\b[^>]*data-copy-target\s*=\s*["']` + regexp.QuoteMeta(credential.id) + `["'][^>]*>`)
		buttons := buttonPattern.FindAll(data, -1)
		if len(buttons) == 0 {
			t.Errorf("%s has no copy button targeting visible credential %q", credential.file, credential.id)
			continue
		}
		for _, button := range buttons {
			if regexp.MustCompile(`(?i)\bdata-copy\s*=`).Match(button) {
				t.Errorf("%s credential copy button must not place secret text in data-copy", credential.file)
			}
		}
	}
}

func cssImportantAllowed(css []byte, offset int) bool {
	for _, marker := range []string{"@media print", "@media (prefers-reduced-motion: reduce)"} {
		start := strings.Index(string(css), marker)
		if start < 0 {
			continue
		}
		opening := strings.IndexByte(string(css[start:]), '{')
		if opening < 0 {
			continue
		}
		opening += start
		depth := 0
	block:
		for i := opening; i < len(css); i++ {
			switch css[i] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					if offset >= start && offset <= i {
						return true
					}
					break block
				}
			}
		}
	}
	return false
}

func TestEmbeddedStylesheetClassesAreCataloged(t *testing.T) {
	allowed := cataloguedStyleClasses(t)
	commentPattern := regexp.MustCompile(`(?s)/\*.*?\*/`)
	selectorPattern := regexp.MustCompile(`([^{}]+)\{`)
	classPattern := regexp.MustCompile(`\.([A-Za-z_][A-Za-z0-9_-]*)`)
	unlisted := make(map[string]bool)
	err := fs.WalkDir(staticFS, "static/css", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path.Ext(name) != ".css" {
			return nil
		}
		data, err := staticFS.ReadFile(name)
		if err != nil {
			return err
		}
		clean := commentPattern.ReplaceAll(data, nil)
		for _, match := range selectorPattern.FindAllSubmatchIndex(clean, -1) {
			selector := strings.TrimSpace(string(clean[match[2]:match[3]]))
			if strings.HasPrefix(selector, "@") {
				continue
			}
			for _, match := range classPattern.FindAllStringSubmatch(selector, -1) {
				className := match[1]
				if allowed[className] || strings.HasPrefix(className, "page-") || cataloguedUtilityClass(className) {
					continue
				}
				unlisted[name+": ."+className] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(unlisted) != 0 {
		violations := make([]string, 0, len(unlisted))
		for violation := range unlisted {
			violations = append(violations, violation)
		}
		sort.Strings(violations)
		t.Errorf("stylesheet selectors use classes outside the AI.md/IDEA.md catalogs:\n%s", strings.Join(violations, "\n"))
	}
}

func cataloguedStyleClasses(t *testing.T) map[string]bool {
	t.Helper()
	ai, err := os.ReadFile("../../AI.md")
	if err != nil {
		t.Fatalf("read authoritative CSS class catalog: %v", err)
	}
	idea, err := os.ReadFile("../../IDEA.md")
	if err != nil {
		t.Fatalf("read project UI component catalog: %v", err)
	}
	allowed := make(map[string]bool)
	for _, className := range []string{"theme-dark", "theme-light", "theme-auto"} {
		allowed[className] = true
	}
	for _, document := range [][]byte{ai, idea} {
		for _, heading := range []string{
			"### Layout primitives", "### Utilities", "### Component catalog", "### Size Scale (sm, md, lg, xl)", "### Feature components and exempt CSS", "### UI components", "### Shared Theme Classes",
			"### Icons and SVG (every SVG has a size)", "### Long Strings (IPv6, Tor, Tokens, Hashes)",
		} {
			for _, className := range markdownTableClasses(string(document), heading) {
				allowed[className] = true
			}
			if heading == "### Size Scale (sm, md, lg, xl)" {
				for _, className := range markdownSectionClasses(string(document), heading) {
					allowed[className] = true
				}
			}
			if heading == "### Component catalog" {
				for _, className := range markdownComponentVariants(string(document)) {
					allowed[className] = true
				}
				for _, className := range markdownComponentSizes(string(document)) {
					allowed[className] = true
				}
			}
		}
	}
	if len(allowed) == 0 {
		t.Fatal("AI.md and IDEA.md did not provide any component or utility class names")
	}
	return allowed
}

func markdownTableClasses(document, heading string) []string {
	start := strings.LastIndex(document, heading)
	if start < 0 {
		return nil
	}
	start += len(heading)
	if next := strings.Index(document[start:], "\n### "); next >= 0 {
		document = document[start : start+next]
	} else {
		document = document[start:]
	}
	classPattern := regexp.MustCompile(`\.([A-Za-z_][A-Za-z0-9_-]*)`)
	var names []string
	for _, line := range strings.Split(document, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") {
			if len(names) != 0 {
				break
			}
			continue
		}
		for _, match := range classPattern.FindAllStringSubmatch(line, -1) {
			names = append(names, match[1])
		}
	}
	return names
}

func markdownSectionClasses(document, heading string) []string {
	start := strings.LastIndex(document, heading)
	if start < 0 {
		return nil
	}
	start += len(heading)
	if next := strings.Index(document[start:], "\n### "); next >= 0 {
		document = document[start : start+next]
	} else {
		document = document[start:]
	}
	classPattern := regexp.MustCompile(`\.([A-Za-z_][A-Za-z0-9_-]*)`)
	matches := classPattern.FindAllStringSubmatch(document, -1)
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, match[1])
	}
	return names
}

func markdownComponentVariants(document string) []string {
	const heading = "### Component catalog"
	start := strings.LastIndex(document, heading)
	if start < 0 {
		return nil
	}
	start += len(heading)
	if next := strings.Index(document[start:], "\n### "); next >= 0 {
		document = document[start : start+next]
	} else {
		document = document[start:]
	}
	variantPattern := regexp.MustCompile("`(--?[A-Za-z][A-Za-z0-9-]*)`")
	variantBases := map[string]string{
		"Button": "btn", "Form group": "form-group", "Toggle": "toggle", "Check and radio": "check",
		"Tile (picker)": "tile", "Badge": "badge", "Alert": "alert", "Toast": "toast",
		"Site banner": "site-banner", "Result list": "result-list",
	}
	var variants []string
	for _, line := range strings.Split(document, "\n") {
		cells := strings.Split(strings.TrimSpace(line), "|")
		if len(cells) < 5 || !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		base, exists := variantBases[strings.TrimSpace(cells[1])]
		if !exists || !strings.Contains(cells[2], "."+base) {
			continue
		}
		for _, match := range variantPattern.FindAllStringSubmatch(cells[3], -1) {
			suffix := match[1]
			if strings.HasPrefix(suffix, "--") {
				variants = append(variants, base+suffix)
			} else if strings.HasPrefix(suffix, "-") {
				variants = append(variants, base+suffix)
			}
		}
	}
	return variants
}

func TestCatalogParserReadsCSSUtilityTable(t *testing.T) {
	ai, err := os.ReadFile("../../AI.md")
	if err != nil {
		t.Fatal(err)
	}
	allowed := make(map[string]bool)
	for _, className := range markdownTableClasses(string(ai), "### Utilities") {
		allowed[className] = true
	}
	for _, className := range []string{"visually-hidden", "text-start", "text-center", "text-end", "text-muted", "text-mono", "nowrap", "break-anywhere", "truncate"} {
		if !allowed[className] {
			t.Errorf("CSS utility table did not catalog .%s", className)
		}
	}
	components := make(map[string]bool)
	for _, className := range markdownComponentVariants(string(ai)) {
		components[className] = true
	}
	for _, className := range []string{"btn-primary", "btn--block", "form-group--error", "toast-success"} {
		if !components[className] {
			t.Errorf("component catalog did not expand documented variant %s", className)
		}
	}
	for _, className := range markdownSectionClasses(string(ai), "### Size Scale (sm, md, lg, xl)") {
		components[className] = true
	}
	for _, className := range markdownComponentSizes(string(ai)) {
		components[className] = true
	}
	for _, className := range []string{"btn-sm", "input-lg", "tile-xl", "icon-lg"} {
		if !components[className] {
			t.Errorf("size scale did not catalog documented component size %s", className)
		}
	}
}

func markdownComponentSizes(document string) []string {
	const heading = "### Component catalog"
	start := strings.LastIndex(document, heading)
	if start < 0 {
		return nil
	}
	start += len(heading)
	if next := strings.Index(document[start:], "\n### "); next >= 0 {
		document = document[start : start+next]
	} else {
		document = document[start:]
	}
	bases := map[string]string{
		"Button": "btn", "Input, select, textarea": "input", "Toggle": "toggle",
		"Tile (picker)": "tile", "Badge": "badge", "Empty state": "empty-state", "Icon": "icon",
	}
	sizePattern := regexp.MustCompile(`\b(sm|lg|xl)\b`)
	var names []string
	for _, line := range strings.Split(document, "\n") {
		cells := strings.Split(strings.TrimSpace(line), "|")
		if len(cells) < 5 || !strings.HasPrefix(strings.TrimSpace(line), "|") {
			continue
		}
		base := bases[strings.TrimSpace(cells[1])]
		if base == "" || !strings.Contains(cells[2], "."+base) {
			continue
		}
		for _, match := range sizePattern.FindAllStringSubmatch(cells[4], -1) {
			names = append(names, base+"-"+match[1])
		}
	}
	return names
}

func cataloguedUtilityClass(className string) bool {
	for _, allowed := range []string{
		"mt-0", "mt-1", "mt-2", "mt-3", "mt-4", "mt-6", "mt-8",
		"mb-0", "mb-1", "mb-2", "mb-3", "mb-4", "mb-6", "mb-8",
		"gap-1", "gap-2", "gap-3", "gap-4", "gap-6",
	} {
		if className == allowed {
			return true
		}
	}
	return false
}
