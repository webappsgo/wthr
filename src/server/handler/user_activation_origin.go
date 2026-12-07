package handler

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/util"
)

func directActivationOrigin(r *http.Request) (string, error) {
	cfg := config.GetGlobalConfig()
	if r != nil {
		util.GetURLVars(r)
	}
	configured := ""
	if cfg != nil {
		configured = strings.TrimSpace(cfg.Server.PublicOrigin)
	}
	if configured != "" {
		return validateActivationOrigin(configured)
	}

	for _, host := range util.NormalizeDomainEntries(os.Getenv("DOMAIN")) {
		if host == "" || !util.IsValidHost(host, cfg != nil && cfg.Server.Mode == "development", "wthr") {
			continue
		}
		lowerHost := strings.ToLower(host)
		if strings.HasSuffix(lowerHost, ".onion") || strings.HasSuffix(lowerHost, ".i2p") {
			return "http://" + host, nil
		}
		scheme := util.StartupScheme(cfg)
		return scheme + "://" + host, nil
	}
	return "", fmt.Errorf("public origin is required")
}

func validateActivationOrigin(raw string) (string, error) {
	if !validPublicOrigin(raw) {
		return "", fmt.Errorf("public origin is invalid")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("public origin is invalid")
	}
	return strings.TrimSuffix(parsed.String(), "/"), nil
}
