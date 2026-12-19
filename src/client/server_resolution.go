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
		if discovery.Data.API.CurrentVersion != "" {
			config.Server.APIVersion = discovery.Data.API.CurrentVersion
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
	if !discovered.OK || discovered.Data.Name != projectName {
		return discovered, fmt.Errorf("discovery identity mismatch")
	}
	return discovered, nil
}

func validateAndPersistTokenFlag(config *CLIConfig, token string) error {
	valid, err := checkAPIToken(config, token)
	if err != nil {
		return err
	}
	if !valid {
		return NewAuthError("your API token was rejected (revoked, expired or no longer valid)")
	}
	persist := config.cachedConfigToken == ""
	if config.cachedConfigToken != "" {
		cachedValid, checkErr := checkAPIToken(config, config.cachedConfigToken)
		persist = checkErr == nil && !cachedValid
	}
	if !persist || config.configReadOnly {
		return nil
	}
	config.Auth.Token = token
	if err := SaveConfig(config); err != nil {
		return err
	}
	config.tokenOrigin = "config"
	config.cachedConfigToken = token
	return nil
}

func checkAPIToken(config *CLIConfig, token string) (bool, error) {
	server := config.GetPrimaryServer()
	if server == "" {
		return false, NewConnectionError("no server configured for token validation")
	}
	timeout := serverDiscoveryTimeout
	if configured, err := time.ParseDuration(config.Server.Timeout); err == nil && configured > 0 {
		timeout = configured
	}
	request, err := http.NewRequest(http.MethodGet, strings.TrimRight(server, "/")+config.GetAPIPath()+"/server/auth/check", nil)
	if err != nil {
		return false, NewConnectionError("failed to create token validation request")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("User-Agent", UserAgent())
	response, err := (&http.Client{Timeout: timeout}).Do(request)
	if err != nil {
		return false, NewConnectionError("failed to validate API token")
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return false, nil
	default:
		return false, NewAPIError(fmt.Sprintf("token validation returned HTTP %d", response.StatusCode))
	}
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
