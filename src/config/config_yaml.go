package config

import (
	"bytes"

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
	"address": {}, "admin_path": {}, "api_version": {}, "baseurl": {}, "spec_version": {},
	"daemonize": {}, "fqdn": {}, "group": {}, "mode": {}, "output": {},
	"pid": {}, "port": {}, "public_origin": {}, "token": {}, "user": {},
}

// UnmarshalYAML accepts the canonical top-level configuration sections while
// keeping the existing in-memory server settings structure available to callers.
func (cfg *ServerConfig) UnmarshalYAML(node *yaml.Node) error {
	root := cloneYAMLNode(node)
	if root == nil || root.Kind != yaml.MappingNode {
		return node.Decode((*plainServerConfig)(cfg))
	}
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
		if key.Value == "db" && value.Kind == yaml.MappingNode {
			if cache, found := mappingValue(value, "cache"); found {
				setMappingNode(server, "cache", cloneYAMLNode(cache))
				removeMappingKey(value, "cache")
			}
		}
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
	if cache, found := mappingValue(server, "cache"); found {
		database, ok := mappingValue(root, "db")
		if !ok || database.Kind != yaml.MappingNode {
			database = newMappingNode()
			setMappingNode(root, "db", database)
		}
		setMappingNode(database, "cache", cloneYAMLNode(cache))
		removeMappingKey(server, "cache")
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
