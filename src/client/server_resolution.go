package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/util"

	"gopkg.in/yaml.v3"
)

const serverDiscoveryTimeout = 5 * time.Second

func resolveServerAddress(config *CLIConfig, flagServer string) (bool, []string, error) {
	var tried []string
	check := func(value, source string, explicit bool) (string, autodiscoverResponse, bool, error) {
		candidate, err := normalizeServerAddress(value)
		if err != nil {
			if explicit {
				return "", autodiscoverResponse{}, false, NewUsageError(fmt.Sprintf("invalid server from %s; provide an http or https URL", source))
			}
			tried = append(tried, source+" (invalid URL)")
			return "", autodiscoverResponse{}, false, nil
		}
		discovery, err := checkServerAddress(candidate)
		if err != nil {
			if explicit {
				return "", autodiscoverResponse{}, false, NewUsageError(fmt.Sprintf("server from %s failed /api/autodiscover validation", source))
			}
			tried = append(tried, source+" ("+safeServerAddress(candidate)+")")
			return "", autodiscoverResponse{}, false, nil
		}
		return candidate, discovery, true, nil
	}
	selectServer := func(candidate string, discovery autodiscoverResponse) {
		config.resolvedServer = candidate
		if len(discovery.Cluster) > 0 {
			config.Server.Cluster = discovery.Cluster
		}
		if discovery.APIVersion != "" {
			config.Server.APIVersion = discovery.APIVersion
		}
		if discovery.Timeout > 0 {
			config.Server.Timeout = fmt.Sprintf("%ds", discovery.Timeout)
		}
		if discovery.Retry > 0 {
			config.Server.Retry = discovery.Retry
		}
		if discovery.RetryDelay > 0 {
			config.Server.RetryDelay = fmt.Sprintf("%ds", discovery.RetryDelay)
		}
	}
	try := func(value, source string, explicit bool) (bool, error) {
		candidate, discovery, ok, err := check(value, source, explicit)
		if err != nil || !ok {
			return false, err
		}
		selectServer(candidate, discovery)
		return true, nil
	}

	if flagServer != "" {
		selected, err := try(flagServer, "--server", true)
		if err != nil {
			return false, tried, err
		}
		if selected {
			if err := saveServerIfUnset(config, config.resolvedServer); err != nil {
				return false, tried, err
			}
			return true, tried, nil
		}
	}

	if value := strings.TrimSpace(os.Getenv("WTHR_SERVER_PRIMARY")); value != "" {
		selected, err := try(value, "WTHR_SERVER_PRIMARY", true)
		if err != nil {
			return false, tried, err
		}
		if selected {
			return true, tried, nil
		}
	}

	if configuredDomains := strings.TrimSpace(os.Getenv("DOMAIN")); configuredDomains != "" {
		domains := util.NormalizeDomainEntries(configuredDomains)
		if len(domains) == 0 {
			return false, tried, NewUsageError("invalid DOMAIN or PORT for server discovery")
		}
		value, err := domainServerAddress(domains[0], strings.TrimSpace(os.Getenv("PORT")))
		if err != nil {
			return false, tried, NewUsageError("invalid DOMAIN or PORT for server discovery")
		}
		selected, err := try(value, "DOMAIN/PORT", true)
		if err != nil {
			return false, tried, err
		}
		if selected {
			return true, tried, nil
		}
	}

	primary := strings.TrimSpace(config.Server.Primary)
	if primary != "" {
		selected, err := try(primary, "server.primary", false)
		if err != nil {
			return false, tried, err
		}
		if selected {
			return true, tried, nil
		}
	}
	for _, node := range config.Server.Cluster {
		selected, err := try(node, "server.cluster", false)
		if err != nil {
			return false, tried, err
		}
		if selected {
			return true, tried, nil
		}
	}
	if officialSite := strings.TrimSpace(OfficialSite); officialSite != "" {
		selected, err := try(officialSite, "OfficialSite", false)
		if err != nil {
			return false, tried, err
		}
		if selected {
			return true, tried, nil
		}
	}
	return false, tried, nil
}

func saveServerIfUnset(config *CLIConfig, candidate string) error {
	stored, err := readStoredServerPrimary(config.configProfile)
	if err != nil {
		return err
	}
	if strings.TrimSpace(stored) != "" {
		if _, err := checkServerAddress(stored); err == nil {
			return nil
		}
	}
	toWrite := *config
	toWrite.Server.Primary = candidate
	toWrite.resolvedServer = ""
	toWrite.serverPrimaryFromEnvironment = false
	return SaveConfigToProfile(&toWrite, config.configProfile)
}

func normalizeServerAddress(value string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("invalid server address")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func domainServerAddress(domain, port string) (string, error) {
	value := domain
	if !strings.Contains(value, "://") {
		scheme := "https"
		if port == "80" {
			scheme = "http"
		}
		value = scheme + "://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("invalid domain")
	}
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return "", fmt.Errorf("invalid port")
		}
		if parsed.Port() == "" {
			host := parsed.Hostname()
			if strings.Contains(host, ":") {
				host = net.JoinHostPort(host, port)
			} else {
				host = net.JoinHostPort(host, port)
			}
			parsed.Host = host
		}
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func safeServerAddress(value string) string {
	parsed, err := url.Parse(value)
	if err != nil {
		return "(invalid URL)"
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func checkServerAddress(server string) (autodiscoverResponse, error) {
	var discovered autodiscoverResponse
	client := &http.Client{Timeout: serverDiscoveryTimeout}
	request, err := http.NewRequest(http.MethodGet, strings.TrimRight(server, "/")+"/api/autodiscover", nil)
	if err != nil {
		return discovered, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", UserAgent())
	response, err := client.Do(request)
	if err != nil {
		return discovered, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return discovered, fmt.Errorf("discovery returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return discovered, err
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&discovered); err != nil {
		return discovered, err
	}
	if !discovered.OK || discovered.Name != projectName {
		return discovered, fmt.Errorf("discovery identity mismatch")
	}
	return discovered, nil
}

func readStoredServerPrimary(profile string) (string, error) {
	configPath, err := ConfigPath()
	if err != nil {
		return "", err
	}
	if profile != "" {
		configPath, err = configProfilePath(filepath.Dir(configPath), profile)
		if err != nil {
			return "", err
		}
	}
	data, err := os.ReadFile(configPath)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", NewConfigError("failed to read CLI configuration")
	}
	var stored CLIConfig
	if err := yaml.Unmarshal(data, &stored); err != nil {
		return "", NewConfigError("failed to parse CLI configuration")
	}
	return stored.Server.Primary, nil
}

func readStoredAuthToken(profile string) (string, error) {
	configPath, err := ConfigPath()
	if err != nil {
		return "", err
	}
	if profile != "" {
		configPath, err = configProfilePath(filepath.Dir(configPath), profile)
		if err != nil {
			return "", err
		}
	}
	data, err := os.ReadFile(configPath)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", NewConfigError("failed to read CLI configuration")
	}
	var stored CLIConfig
	if err := yaml.Unmarshal(data, &stored); err != nil {
		return "", NewConfigError("failed to parse CLI configuration")
	}
	return stored.Auth.Token, nil
}
