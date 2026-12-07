package handler

import (
	"fmt"

	"github.com/webappsgo/wthr/src/config"
)

func defaultSecurityPolicyText() string {
	appName := "Application"
	fqdn := "this deployment"
	if cfg := config.GetGlobalConfig(); cfg != nil {
		if value := cfg.Server.Branding.Title; value != "" {
			appName = value
		}
	}
	return fmt.Sprintf(`# %s Security Policy

## Scope

The application served at %s, including its API, is in scope. This includes the other hosts in DOMAIN and the Tor and I2P addresses when published.

## Out of scope

Denial of service and volumetric testing, social engineering of operators or users, physical attacks, findings in third-party services or dependencies without an exploitable path here, automated scanner output without demonstrated impact, and missing best-practice headers on non-sensitive pages are out of scope.

## Coordinated disclosure

Please report privately through /server/security and allow 90 days from the report to publish. The window ends early once a fix is released and may be extended by agreement.

## Safe harbor

Good-faith research that follows this policy, avoids privacy violations and service disruption, accesses only what is needed to show the issue, and stops when it has done so is authorized. No legal action will be taken for it.

## Reporting

Please report vulnerabilities through /server/security.
`, appName, fqdn)
}
