package config

import (
	"bytes"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type plainServerConfig ServerConfig

var canonicalSectionNames = map[string]string{
	"database":      "db",
	"logs":          "log",
	"rate_limit":    "limit",
	"notifications": "notify",
	"pages":         "page",
	"limits":        "limit",
}

var internalSectionNames = map[string]string{
	"db":     "database",
	"log":    "logs",
	"notify": "notifications",
	"page":   "pages",
	"limit":  "limits",
	"proxy":  "trusted_proxies",
	"org":    "orgs",
	"token":  "tokens",
}

var rootConfigSections = map[string]struct{}{
	"auth": {}, "web": {}, "user": {}, "weather": {},
}

var serverIdentityKeys = map[string]struct{}{
	"address": {}, "admin_path": {}, "api_version": {}, "baseurl": {},
	"daemonize": {}, "fqdn": {}, "group": {}, "mode": {}, "output": {},
	"pid": {}, "port": {}, "public_origin": {}, "token": {}, "user": {},
}

var legacyServerSectionNames = map[string]string{
	"database": "db", "logs": "log", "logging": "log", "rate_limit": "limit",
	"limits": "limit", "notifications": "notify", "users": "user", "orgs": "org",
	"pages": "page", "tokens": "token", "trusted_proxies": "proxy",
}

// UnmarshalYAML accepts the canonical top-level configuration sections while
// keeping the existing in-memory server settings structure available to callers.
func (cfg *ServerConfig) UnmarshalYAML(node *yaml.Node) error {
	root := cloneYAMLNode(node)
	if root == nil || root.Kind != yaml.MappingNode {
		return node.Decode((*plainServerConfig)(cfg))
	}
	migrateLegacyServerSections(root)
	removeLegacyLimitConflictValues(root)
	server, ok := mappingValue(root, "server")
	if !ok || server.Kind != yaml.MappingNode {
		server = newMappingNode()
		appendMapping(root, scalarNode("server"), server)
	}
	for index := 0; index+1 < len(root.Content); {
		key, value := root.Content[index], root.Content[index+1]
		if key.Value == "server" {
			index += 2
			continue
		}
		if _, isRoot := rootConfigSections[key.Value]; isRoot {
			index += 2
			continue
		}
		internal := key.Value
		if renamed := internalSectionNames[key.Value]; renamed != "" {
			internal = renamed
		}
		if existing, found := mappingValue(server, internal); found && existing.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
			mergeMappingNodes(existing, value)
		} else {
			setMappingNode(server, internal, cloneYAMLNode(value))
		}
		root.Content = append(root.Content[:index], root.Content[index+2:]...)
	}
	splitCanonicalLimitSection(server)
	return root.Decode((*plainServerConfig)(cfg))
}

func splitCanonicalLimitSection(server *yaml.Node) {
	combined, ok := mappingValue(server, "limits")
	if !ok || combined.Kind != yaml.MappingNode {
		return
	}
	rateLimit := newMappingNode()
	requestLimits := newMappingNode()
	rateKeys := map[string]struct{}{
		"read": {}, "write": {}, "health": {}, "strict": {},
		"auth_failures": {}, "file_upload": {}, "global_burst": {},
	}
	for index := 0; index+1 < len(combined.Content); index += 2 {
		key, value := combined.Content[index], combined.Content[index+1]
		target := requestLimits
		if _, isRateLimit := rateKeys[key.Value]; isRateLimit {
			target = rateLimit
		}
		appendMapping(target, cloneYAMLNode(key), cloneYAMLNode(value))
	}
	if len(rateLimit.Content) > 0 {
		setMappingNode(server, "rate_limit", rateLimit)
	}
	if len(requestLimits.Content) > 0 {
		setMappingNode(server, "limits", requestLimits)
	} else {
		removeMappingKey(server, "limits")
	}
}

func migrateLegacyServerSections(root *yaml.Node) bool {
	changed := migrateLegacyClusterFields(root)
	changed = migrateLegacyPageContent(root) || changed
	changed = migrateLegacyLimitAliases(root) || changed
	changed = migrateLegacySMTPPaths(root) || changed
	server, ok := mappingValue(root, "server")
	conflictingAliases := conflictingLegacyAliases(root, server, ok)
	for index := 0; ok && server.Kind == yaml.MappingNode && index+1 < len(server.Content); {
		key, value := server.Content[index], server.Content[index+1]
		if conflictingAliases[key.Value] {
			index += 2
			continue
		}
		if _, keep := serverIdentityKeys[key.Value]; keep {
			index += 2
			continue
		}
		if key.Value == "pidfile" {
			if _, exists := mappingValue(server, "pid"); !exists {
				setMappingNode(server, "pid", cloneYAMLNode(value))
			}
			server.Content = append(server.Content[:index], server.Content[index+2:]...)
			changed = true
			continue
		}
		section := key.Value
		if renamed := legacyServerSectionNames[section]; renamed != "" {
			section = renamed
		}
		if section == "cors" || section == "csrf" {
			web, exists := mappingValue(root, "web")
			if !exists || web.Kind != yaml.MappingNode {
				web = newMappingNode()
				setMappingNode(root, "web", web)
			}
			setMappingNode(web, section, cloneYAMLNode(value))
		} else {
			canonical := section
			if renamed := canonicalSectionNames[section]; renamed != "" {
				canonical = renamed
			}
			if existing, exists := mappingValue(root, canonical); exists && existing.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
				mergeLegacyUnderCanonical(existing, value)
			} else if _, exists := mappingValue(root, canonical); !exists {
				setMappingNode(root, canonical, cloneYAMLNode(value))
			}
		}
		server.Content = append(server.Content[:index], server.Content[index+2:]...)
		changed = true
	}
	if ok && server.Kind == yaml.MappingNode && len(server.Content) == 0 {
		removeMappingKey(root, "server")
	}
	changed = migrateLegacyCredentialPaths(root) || changed
	changed = migrateLegacyDNSProviderAliases(root) || changed
	changed = migrateAuditFilenameKey(root) || changed
	changed = migrateLegacySchedulerLogRotation(root) || changed
	return changed
}

func migrateLegacyPageContent(root *yaml.Node) bool {
	changed := false
	for _, page := range []string{"about", "privacy", "terms"} {
		legacyPath := []string{"server", "pages", page, "content"}
		legacy := nodeAtPath(root, legacyPath)
		if legacy == nil {
			continue
		}
		bodyPath := []string{"branding", "content", page, "body"}
		if nodeAtPath(root, bodyPath) == nil {
			if err := setNodePath(root, bodyPath, cloneYAMLNode(legacy)); err != nil {
				continue
			}
		}
		formatPath := []string{"branding", "content", page, "format"}
		if nodeAtPath(root, formatPath) == nil {
			if err := setNodePath(root, formatPath, scalarNode("md")); err != nil {
				continue
			}
		}
		removeNodePath(root, legacyPath)
		changed = true
	}
	return changed
}

func migrateLegacySMTPPaths(root *yaml.Node) bool {
	legacyEmailPaths := [][]string{
		{"server", "email"},
		{"server", "notifications", "email"},
	}
	legacySettings := []struct {
		path []string
		key  string
	}{
		{path: []string{"smtp", "host"}, key: "smtp_host"},
		{path: []string{"smtp", "port"}, key: "smtp_port"},
		{path: []string{"smtp", "username"}, key: "smtp_username"},
		{path: []string{"smtp", "password"}, key: "smtp_password"},
		{path: []string{"smtp", "tls"}, key: "smtp_tls"},
		{path: []string{"from_name"}, key: "from_name"},
		{path: []string{"from_email"}, key: "from_email"},
	}
	changed := false
	for _, emailPath := range legacyEmailPaths {
		for _, setting := range legacySettings {
			legacyPath := append(append([]string(nil), emailPath...), setting.path...)
			legacyValue := nodeAtPath(root, legacyPath)
			if legacyValue == nil {
				continue
			}
			canonicalPath := []string{"notify", "email", setting.key}
			if nodeAtPath(root, canonicalPath) == nil {
				if err := setNodePath(root, canonicalPath, cloneYAMLNode(legacyValue)); err != nil {
					continue
				}
			}
			removeNodePath(root, legacyPath)
			changed = true
		}
		for _, emptyPath := range [][]string{
			append(append([]string(nil), emailPath...), "smtp"),
			emailPath,
		} {
			if node := nodeAtPath(root, emptyPath); node != nil && node.Kind == yaml.MappingNode && len(node.Content) == 0 {
				removeNodePath(root, emptyPath)
				changed = true
			}
		}
	}
	return changed
}

func migrateLegacySchedulerLogRotation(root *yaml.Node) bool {
	scheduler, ok := mappingValue(root, "scheduler")
	if !ok || scheduler.Kind != yaml.MappingNode {
		return false
	}
	logRotation, ok := mappingValue(scheduler, "log_rotation")
	if !ok || logRotation.Kind != yaml.MappingNode {
		return false
	}
	logSection, exists := mappingValue(root, "log")
	if !exists || logSection.Kind != yaml.MappingNode {
		logSection = newMappingNode()
		setMappingNode(root, "log", logSection)
	}
	targets := []struct {
		legacy string
		path   []string
	}{
		{legacy: "max_age", path: []string{"keep"}},
		{legacy: "max_size", path: []string{"rotate"}},
	}
	changed := false
	for _, target := range targets {
		value, found := mappingValue(logRotation, target.legacy)
		if !found {
			continue
		}
		if nodeAtPath(logSection, target.path) == nil {
			_ = setNodePath(logSection, target.path, cloneYAMLNode(value))
		}
		removeMappingKey(logRotation, target.legacy)
		changed = true
	}
	if value, found := mappingValue(logRotation, "compress"); found {
		_, globalSet := mappingValue(logSection, "compress")
		auditSection, auditExists := mappingValue(logSection, "audit")
		_, auditSet := mappingValue(auditSection, "compress")
		if !globalSet && (!auditExists || !auditSet) {
			_ = setNodePath(logSection, []string{"compress"}, cloneYAMLNode(value))
		}
		removeMappingKey(logRotation, "compress")
		changed = true
	}
	return changed
}

func migrateLegacyClusterFields(root *yaml.Node) bool {
	changed := false
	for _, path := range [][]string{{"cluster"}, {"server", "cluster"}} {
		section := nodeAtPath(root, path)
		if section == nil || section.Kind != yaml.MappingNode {
			continue
		}
		for _, key := range []string{"enabled"} {
			if _, exists := mappingValue(section, key); exists {
				removeMappingKey(section, key)
				changed = true
			}
		}
	}
	return changed
}

func migrateAuditFilenameKey(root *yaml.Node) bool {
	logSection, ok := mappingValue(root, "log")
	if !ok || logSection.Kind != yaml.MappingNode {
		return false
	}
	auditSection, ok := mappingValue(logSection, "audit")
	if !ok || auditSection.Kind != yaml.MappingNode {
		return false
	}
	fileValue, ok := mappingValue(auditSection, "file")
	if !ok {
		return false
	}
	setMappingNode(auditSection, "filename", cloneYAMLNode(fileValue))
	removeMappingKey(auditSection, "file")
	return true
}

func conflictingLegacyAliases(root, server *yaml.Node, hasServer bool) map[string]bool {
	conflicts := make(map[string]bool)
	if hasServer && server != nil && server.Kind == yaml.MappingNode {
		rateLimit, hasRateLimit := mappingValue(server, "rate_limit")
		limits, hasLimits := mappingValue(server, "limits")
		if hasRateLimit && hasLimits && len(legacyLimitConflictPaths(root, rateLimit, limits)) > 0 {
			conflicts["rate_limit"] = true
			conflicts["limits"] = true
		}
	}
	if conflictingLegacyDNSProviderAliases(root) {
		conflicts["dns01.provider"] = true
		conflicts["letsencrypt.provider"] = true
	}
	return conflicts
}

func migrateLegacyLimitAliases(root *yaml.Node) bool {
	server, ok := mappingValue(root, "server")
	if !ok || server.Kind != yaml.MappingNode {
		return false
	}
	rateLimit, hasRateLimit := mappingValue(server, "rate_limit")
	limits, hasLimits := mappingValue(server, "limits")
	if !hasRateLimit && !hasLimits {
		return false
	}
	canonical, hasCanonical := mappingValue(root, "limit")
	if !hasCanonical {
		canonical = newMappingNode()
		setMappingNode(root, "limit", canonical)
	} else if canonical.Kind != yaml.MappingNode {
		return false
	}
	conflicts := legacyLimitConflictPaths(root, rateLimit, limits)
	changed := false
	for _, section := range []struct {
		alias  string
		source *yaml.Node
	}{{alias: "rate_limit", source: rateLimit}, {alias: "limits", source: limits}} {
		alias, source := section.alias, section.source
		if source == nil || source.Kind != yaml.MappingNode {
			continue
		}
		leaves := make(map[string]*yaml.Node)
		collectLimitLeaves(source, "", leaves)
		keys := make([]string, 0, len(leaves))
		for key := range leaves {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		preserved := newMappingNode()
		for _, key := range keys {
			parts := strings.Split(key, ".")
			if isRemovedLegacyLimitKey(parts) {
				continue
			}
			if conflicts[key] {
				_ = setNodePath(preserved, parts, cloneYAMLNode(leaves[key]))
				continue
			}
			if nodeAtPath(root, append([]string{"limit"}, parts...)) != nil {
				continue
			}
			if err := setNodePath(canonical, parts, cloneYAMLNode(leaves[key])); err == nil {
				changed = true
			}
		}
		if len(preserved.Content) > 0 {
			if !yamlConfigValuesEqual(source, preserved) {
				setMappingNode(server, alias, preserved)
				changed = true
			}
		} else {
			removeMappingKey(server, alias)
			changed = true
		}
	}
	if len(canonical.Content) == 0 {
		removeMappingKey(root, "limit")
	}
	if len(server.Content) == 0 {
		removeMappingKey(root, "server")
	}
	return changed
}

func collectLimitLeaves(node *yaml.Node, prefix string, leaves map[string]*yaml.Node) {
	if node == nil {
		return
	}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		if prefix != "" {
			leaves[prefix] = node
		}
		return
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		key := node.Content[index].Value
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		collectLimitLeaves(node.Content[index+1], path, leaves)
	}
}

func legacyLimitConflictPaths(root, rateLimit, limits *yaml.Node) map[string]bool {
	conflicts := make(map[string]bool)
	if rateLimit == nil || limits == nil {
		return conflicts
	}
	rateLeaves := make(map[string]*yaml.Node)
	limitLeaves := make(map[string]*yaml.Node)
	collectLimitLeaves(rateLimit, "", rateLeaves)
	collectLimitLeaves(limits, "", limitLeaves)
	for path, rateValue := range rateLeaves {
		limitValue := limitLeaves[path]
		if limitValue == nil || yamlConfigValuesEqual(rateValue, limitValue) || isRemovedLegacyLimitKey(strings.Split(path, ".")) {
			continue
		}
		if nodeAtPath(root, append([]string{"limit"}, strings.Split(path, ".")...)) == nil {
			conflicts[path] = true
		}
	}
	return conflicts
}

func isRemovedLegacyLimitKey(parts []string) bool {
	if len(parts) == 0 {
		return false
	}
	switch parts[0] {
	case "enabled", "requests", "window", "auth":
		return true
	default:
		return false
	}
}

func removeLegacyLimitConflictValues(root *yaml.Node) {
	server, ok := mappingValue(root, "server")
	if !ok || server.Kind != yaml.MappingNode {
		return
	}
	rateLimit, hasRateLimit := mappingValue(server, "rate_limit")
	limits, hasLimits := mappingValue(server, "limits")
	if !hasRateLimit || !hasLimits {
		return
	}
	for path := range legacyLimitConflictPaths(root, rateLimit, limits) {
		parts := strings.Split(path, ".")
		removeNodePath(rateLimit, parts)
		removeNodePath(limits, parts)
	}
	if len(rateLimit.Content) == 0 {
		removeMappingKey(server, "rate_limit")
	}
	if len(limits.Content) == 0 {
		removeMappingKey(server, "limits")
	}
}

func conflictingLegacyDNSProviderAliases(root *yaml.Node) bool {
	canonical := nodeAtPath(root, []string{"ssl", "letsencrypt", "dns_provider"})
	if canonical == nil {
		canonical = nodeAtPath(root, []string{"server", "ssl", "letsencrypt", "dns_provider"})
	}
	if canonical != nil {
		return false
	}
	server := nodeAtPath(root, []string{"server", "ssl"})
	ssl := nodeAtPath(root, []string{"ssl"})
	first := nodeAtPath(ssl, []string{"dns01", "provider"})
	if first == nil {
		first = nodeAtPath(server, []string{"dns01", "provider"})
	}
	second := nodeAtPath(ssl, []string{"letsencrypt", "provider"})
	if second == nil {
		second = nodeAtPath(server, []string{"letsencrypt", "provider"})
	}
	return first != nil && second != nil && !yamlConfigValuesEqual(first, second)
}

func migrateLegacyDNSProviderAliases(root *yaml.Node) bool {
	firstPath := []string{"ssl", "dns01", "provider"}
	secondPath := []string{"ssl", "letsencrypt", "provider"}
	canonicalPath := []string{"ssl", "letsencrypt", "dns_provider"}
	first := nodeAtPath(root, firstPath)
	second := nodeAtPath(root, secondPath)
	canonical := nodeAtPath(root, canonicalPath)
	if canonical == nil && first != nil && second != nil && !yamlConfigValuesEqual(first, second) {
		return false
	}
	changed := false
	if canonical == nil {
		value := second
		if value == nil {
			value = first
		}
		if value != nil {
			if err := setNodePath(root, canonicalPath, cloneYAMLNode(value)); err != nil {
				return false
			}
			canonical = nodeAtPath(root, canonicalPath)
			changed = true
		}
	}
	if canonical == nil {
		return false
	}
	if first != nil {
		removeNodePath(root, firstPath)
		changed = true
	}
	if second != nil {
		removeNodePath(root, secondPath)
		changed = true
	}
	return changed
}

func yamlConfigValuesEqual(left, right *yaml.Node) bool {
	var leftValue, rightValue any
	return left != nil && right != nil && left.Decode(&leftValue) == nil && right.Decode(&rightValue) == nil && reflect.DeepEqual(leftValue, rightValue)
}

func migrateLegacyCredentialPaths(root *yaml.Node) bool {
	changed := false
	if legacyToken := nodeAtPath(root, []string{"metrics", "loki", "token"}); legacyToken != nil && legacyToken.Kind != yaml.MappingNode {
		removeNodePath(root, []string{"metrics", "loki", "token"})
		if err := setNodePath(root, []string{"metrics", "loki", "token", "push"}, cloneYAMLNode(legacyToken)); err == nil {
			changed = true
		}
	}
	for _, path := range [][2]string{
		{"backup.encryption_password", "backup.encryption.password"},
		{"server.auth.email_verify_ttl", "user.registration.email_verify_ttl"},
		{"auth.email_verify_ttl", "user.registration.email_verify_ttl"},
		{"server.auth.password_reset_ttl", "user.password_reset_ttl"},
		{"auth.password_reset_ttl", "user.password_reset_ttl"},
	} {
		changed = renameLegacyConfigPath(root, path[0], path[1]) || changed
	}
	for _, service := range []string{"prometheus", "grafana", "loki"} {
		oldKey := "metrics.auth.tokens." + service
		newKey := "metrics." + service + ".token"
		if service == "loki" {
			newKey = "metrics.loki.token.pull"
		}
		changed = renameLegacyConfigPath(root, oldKey, newKey) || changed
	}
	return changed
}

func renameLegacyConfigPath(root *yaml.Node, oldPath, newPath string) bool {
	oldParts := splitConfigPath(oldPath)
	newParts := splitConfigPath(newPath)
	value := nodeAtPath(root, oldParts)
	if value == nil {
		return false
	}
	if nodeAtPath(root, newParts) == nil {
		if err := setNodePath(root, newParts, cloneYAMLNode(value)); err != nil {
			return false
		}
	}
	removeNodePath(root, oldParts)
	return true
}

func splitConfigPath(path string) []string {
	if path == "" {
		return nil
	}
	return strings.Split(path, ".")
}

// MarshalYAML writes the canonical root-level key sections required by PART 5.
func (cfg ServerConfig) MarshalYAML() (any, error) {
	data, err := yaml.Marshal(plainServerConfig(cfg))
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	root, err := rootMapping(&doc)
	if err != nil || root == nil {
		return nil, err
	}
	server, ok := mappingValue(root, "server")
	if !ok || server.Kind != yaml.MappingNode {
		var value any
		if err := root.Decode(&value); err != nil {
			return nil, err
		}
		return value, nil
	}
	for index := 0; index+1 < len(server.Content); {
		key, value := server.Content[index], server.Content[index+1]
		if _, keep := serverIdentityKeys[key.Value]; keep {
			index += 2
			continue
		}
		canonical := key.Value
		if renamed := canonicalSectionNames[key.Value]; renamed != "" {
			canonical = renamed
		}
		if existing, found := mappingValue(root, canonical); found && existing.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
			mergeMappingNodes(existing, value)
		} else {
			setMappingNode(root, canonical, cloneYAMLNode(value))
		}
		server.Content = append(server.Content[:index], server.Content[index+2:]...)
	}
	if len(server.Content) == 0 {
		removeMappingKey(root, "server")
	}
	var value any
	if err := root.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func marshalYAMLNode(node *yaml.Node) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := yaml.NewEncoder(&buffer)
	encoder.SetIndent(2)
	if err := encoder.Encode(node); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func setMappingNode(mapping *yaml.Node, key string, value *yaml.Node) {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1] = value
			return
		}
	}
	appendMapping(mapping, scalarNode(key), value)
}

func mergeMappingNodes(destination, source *yaml.Node) {
	for i := 0; i+1 < len(source.Content); i += 2 {
		key, value := source.Content[i], source.Content[i+1]
		if existing, ok := mappingValue(destination, key.Value); ok && existing.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
			mergeMappingNodes(existing, value)
			continue
		}
		setMappingNode(destination, key.Value, cloneYAMLNode(value))
	}
}

func mergeLegacyUnderCanonical(destination, legacy *yaml.Node) {
	for i := 0; i+1 < len(legacy.Content); i += 2 {
		key, value := legacy.Content[i], legacy.Content[i+1]
		if existing, ok := mappingValue(destination, key.Value); ok {
			if existing.Kind == yaml.MappingNode && value.Kind == yaml.MappingNode {
				mergeLegacyUnderCanonical(existing, value)
			}
			continue
		}
		setMappingNode(destination, key.Value, cloneYAMLNode(value))
	}
}
