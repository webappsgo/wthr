package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var serverFileComments = map[string]string{
	"server":                                 "Server identity, process, and listener settings.",
	"server.port":                            "HTTP port, or a comma-separated HTTP and HTTPS port pair.",
	"server.address":                         "Network interface address used by the listener.",
	"server.fqdn":                            "Public fully qualified domain name for this node.",
	"server.mode":                            "Runtime mode: production or development.",
	"server.api_version":                     "Default API version prefix.",
	"server.baseurl":                         "URL prefix when this server is mounted below the origin root.",
	"server.pid":                             "Create a process ID file for this server.",
	"server.daemonize":                       "Detach from the terminal when started directly.",
	"db":                                     "Database connection used by this node.",
	"db.driver":                              "Database driver selected for this node.",
	"db.host":                                "Remote database host, when the selected driver uses one.",
	"db.port":                                "Remote database port, when the selected driver uses one.",
	"db.name":                                "Database name or file name for this node.",
	"db.user":                                "Remote database user, when required.",
	"db.password":                            "Remote database credential; stored separately in secrets.yml.",
	"db.tls.mode":                            "Database TLS mode: disable, prefer, require, verify-ca, or verify-full.",
	"db.tls.ca":                              "CA file for verifying the database server certificate.",
	"db.tls.cert":                            "Client certificate for database mutual TLS.",
	"db.tls.key":                             "Client key for database mutual TLS.",
	"db.replicas":                            "Node-local downstream databases synchronized from the primary.",
	"db.replicas.name":                       "Unique local name for this downstream database.",
	"db.replicas.driver":                     "Database driver used by this downstream database.",
	"db.replicas.url":                        "Connection URL for this downstream database.",
	"db.replicas.read_only":                  "Marks the downstream database as read-only to application features.",
	"db.replicas.sync":                       "Whether primary changes are synchronized to this downstream database.",
	"db.sync":                                "Primary-to-replica synchronization settings.",
	"db.sync.enabled":                        "Enable primary-to-replica synchronization.",
	"db.sync.interval":                       "Polling interval for synchronization work.",
	"db.cache":                               "Cache connection used by this node.",
	"db.cache.type":                          "Cache backend: memory, valkey, or redis.",
	"db.cache.url":                           "Cache URL; when set it takes precedence over discrete connection fields.",
	"db.cache.host":                          "Cache server host for discrete connections.",
	"db.cache.port":                          "Cache server port for discrete connections.",
	"db.cache.user":                          "Cache ACL user for discrete connections.",
	"db.cache.password":                      "Cache credential; stored separately in secrets.yml.",
	"db.cache.db":                            "Cache database number.",
	"db.cache.tls.mode":                      "Cache TLS mode: off, require, verify-ca, or verify-full.",
	"db.cache.tls.ca":                        "CA file for verifying the cache server certificate.",
	"db.cache.tls.cert":                      "Client certificate for cache mutual TLS.",
	"db.cache.tls.key":                       "Client key for cache mutual TLS.",
	"db.cache.pool_size":                     "Maximum cache connection pool size.",
	"db.cache.timeout":                       "Cache connection timeout.",
	"db.cache.key_prefix":                    "Unique key prefix for this application.",
	"db.cache.cluster_nodes":                 "Nodes used by native Redis or Valkey cluster mode.",
	"server.ssl":                             "TLS listener and certificate settings for this node.",
	"server.ssl.enabled":                     "Enable HTTPS on the configured listener.",
	"server.ssl.cert":                        "Path to the TLS certificate file.",
	"server.ssl.key":                         "Path to the TLS private key file.",
	"server.ssl.min_version":                 "Minimum TLS protocol version.",
	"server.ssl.letsencrypt":                 "Automatic certificate issuance settings for this node.",
	"server.ssl.letsencrypt.enabled":         "Enable automatic certificate issuance.",
	"server.ssl.letsencrypt.email":           "Contact address for certificate registration.",
	"server.ssl.letsencrypt.domains":         "Certificate host names; empty uses the resolved FQDN and every DOMAIN value.",
	"server.ssl.letsencrypt.challenge":       "ACME challenge type used to prove domain control.",
	"server.ssl.letsencrypt.staging":         "Use the ACME staging environment for testing.",
	"server.ssl.letsencrypt.dns.provider":    "Provider used for DNS-01 challenges.",
	"server.ssl.letsencrypt.dns.credentials": "DNS provider credentials are stored separately in secrets.yml.",
	"server.trusted_proxies":                 "Proxy settings used to accept forwarded request headers.",
	"server.trusted_proxies.additional":      "Additional trusted proxy IP addresses or CIDR ranges.",
	"server.trusted_proxies.client_ip_header": "Forwarded client IP header selection, or auto detection.",
	"server.cluster":              "Cluster membership settings for this node.",
	"server.cluster.node_id":      "This node's unique cluster identity; defaults to the hostname.",
	"server.cluster.display_name": "This node's name in the cluster admin page; defaults to the hostname.",
	"server.cluster.public_url":   "Public HTTPS URL published for this node in the cluster.",
}

// GenerateDefaultServerYML creates a node-local server.yml from typed defaults.
// Shared settings and credentials are written to their canonical files by the
// config loader and are not duplicated here.
func GenerateDefaultServerYML(configDir, port string) error {
	if strings.TrimSpace(configDir) == "" {
		return fmt.Errorf("configuration directory is required")
	}
	if err := secureConfigDirectory(configDir); err != nil {
		return fmt.Errorf("secure config directory: %w", err)
	}
	configPath := filepath.Join(configDir, "server.yml")
	if _, err := os.Stat(configPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check server.yml: %w", err)
	}

	defaults := DefaultAppConfig()
	if strings.TrimSpace(port) != "" {
		if number, err := strconv.Atoi(port); err == nil {
			defaults.Server.Port = number
		} else {
			defaults.Server.Port = port
		}
	}
	data, err := yaml.Marshal(defaults)
	if err != nil {
		return fmt.Errorf("encode typed configuration defaults: %w", err)
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return fmt.Errorf("parse typed configuration defaults: %w", err)
	}
	fullRoot, err := rootMapping(&document)
	if err != nil {
		return err
	}
	serverRoot := newMappingNode()
	var writeErr error
	walkConfigLeaves(fullRoot, "", func(key string, value *yaml.Node) {
		if writeErr != nil || !IsNodeLocalConfigKey(key) {
			return
		}
		selected := cloneYAMLNode(value)
		if selected.Kind == yaml.ScalarNode && (key == "server.address" || key == "server.port" && selected.Tag == "!!str" && strings.Contains(selected.Value, ",")) {
			selected.Style = yaml.DoubleQuotedStyle
		}
		if err := setNodePath(serverRoot, strings.Split(key, "."), selected); err != nil {
			writeErr = fmt.Errorf("select node setting %s: %w", key, err)
		}
	})
	if writeErr != nil {
		return writeErr
	}
	removeGeneratedSecrets(serverRoot, "")
	annotateServerDefaults(serverRoot, "")
	encoded, err := marshalYAMLNode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{serverRoot}})
	if err != nil {
		return fmt.Errorf("encode server.yml: %w", err)
	}
	encoded = append([]byte(canonicalServerConfigHeader), encoded...)
	if err := writeConfigAtomic(configPath, encoded, 0o600); err != nil {
		return fmt.Errorf("write server.yml: %w", err)
	}
	return nil
}

func removeGeneratedSecrets(node *yaml.Node, prefix string) {
	if node == nil {
		return
	}
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); {
			keyNode, valueNode := node.Content[i], node.Content[i+1]
			key := keyNode.Value
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			if CanonicalConfigOwner(path) == "secrets.yml" {
				node.Content = append(node.Content[:i], node.Content[i+2:]...)
				continue
			}
			removeGeneratedSecrets(valueNode, path)
			i += 2
		}
	case yaml.SequenceNode:
		for i, child := range node.Content {
			removeGeneratedSecrets(child, fmt.Sprintf("%s.%d", prefix, i))
		}
	}
}

func annotateServerDefaults(node *yaml.Node, prefix string) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := node.Content[i]
		path := keyNode.Value
		if prefix != "" {
			path = prefix + "." + path
		}
		if comment := serverFileComment(path); comment != "" {
			keyNode.HeadComment = comment
		}
		annotateServerDefaults(node.Content[i+1], path)
	}
}

func serverFileComment(path string) string {
	if comment := serverFileComments[path]; comment != "" {
		return comment
	}
	if internal := internalSectionNames[path]; internal != "" {
		return serverFileComments["server."+internal]
	}
	if path == "db" {
		return serverFileComments["db"]
	}
	if path == "ssl" || path == "cluster" {
		return serverFileComments["server."+path]
	}
	if path == "proxy" {
		return serverFileComments["server.trusted_proxies"]
	}
	parts := strings.SplitN(path, ".", 2)
	if len(parts) != 2 {
		return ""
	}
	internal := internalSectionNames[parts[0]]
	if internal != "" {
		if comment := serverFileComments["server."+internal+"."+parts[1]]; comment != "" {
			return comment
		}
	}
	legacyRoot := map[string]string{"ssl": "ssl", "proxy": "trusted_proxies", "cluster": "cluster"}
	if internal = legacyRoot[parts[0]]; internal != "" {
		return serverFileComments["server."+internal+"."+parts[1]]
	}
	return ""
}
