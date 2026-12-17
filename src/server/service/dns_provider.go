package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/challenge"
	"github.com/go-acme/lego/v4/providers/dns"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/dnsprovider"
	"github.com/webappsgo/wthr/src/util"
)

// dnsValidatedRow is the app_secrets row that holds when a certificate was last issued or renewed
// through the configured DNS provider (AI.md requirements "validated_at").
const dnsValidatedRow = "dns_validated_at"

// dnsEnvMutex serialises the process environment changes of one provider construction.
var dnsEnvMutex sync.Mutex

// dnsSavedEnvironment is one environment variable as it was before a provider construction.
type dnsSavedEnvironment struct {
	value string
	set   bool
}

// dnsVariableName is the shape of a lego credential variable.
var dnsVariableName = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$`)

// dnsErrorVariable finds variable names inside a lego error message.
var dnsErrorVariable = regexp.MustCompile(`[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+`)

// forbiddenDNSVariable reports an environment name a credential map must never set, because the
// process or a child process reads it for another purpose.
func forbiddenDNSVariable(name string) bool {
	for _, prefix := range []string{"LD_", "DYLD_", "SSL_CERT", "XDG_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return slices.Contains([]string{
		"PATH", "HOME", "USER", "SHELL", "TMPDIR", "TZ", "LANG", "TERM", "DOMAIN", "MODE", "DEBUG", "PORT", "LISTEN",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "GODEBUG", "GOFLAGS", "GOMAXPROCS", "GOGC", "GOMEMLIMIT", "GOROOT", "GOPATH", "GOPROXY",
	}, name)
}

// DNSProviderNames returns the lego DNS-01 providers the admin page offers, sorted.
func DNSProviderNames() []string {
	return dnsprovider.Names()
}

// IsDNSProviderName reports whether name is a provider the server accepts.
func IsDNSProviderName(name string) bool {
	return dnsprovider.IsName(name)
}

// DNSProviderError is a provider construction failure. It carries the credential variable NAMES
// lego complained about and never a value.
type DNSProviderError struct {
	Provider  string
	Variables []string
}

// Error names the provider and the variables to check.
func (e *DNSProviderError) Error() string {
	lang := "en"
	if translations := i18n.GetGlobalI18n(); translations != nil {
		lang = translations.GetDefaultLanguage()
	}
	provider := e.Provider
	variables := strings.Join(e.Variables, ", ")
	if translations := i18n.GetGlobalI18n(); translations != nil {
		if variables == "" {
			return translations.TranslateFormat(lang, "errors.admin.ssl.dns_provider_rejected", map[string]string{"provider": provider})
		}
		return translations.TranslateFormat(lang, "errors.admin.ssl.dns_provider_check_failed", map[string]string{
			"provider":  provider,
			"variables": variables,
		})
	}
	if len(e.Variables) == 0 {
		return fmt.Sprintf("DNS provider %s rejected the credentials", provider)
	}
	return fmt.Sprintf("DNS provider %s rejected the credentials; check these variables: %s", provider, variables)
}

// variablesNamedIn returns the credential variable names lego's message mentions, dropping any
// token that equals a supplied value so a secret can never be echoed back.
func variablesNamedIn(message string, credentials map[string]string) []string {
	values := make(map[string]bool, len(credentials))
	for _, value := range credentials {
		values[value] = true
	}
	seen := map[string]bool{}
	var found []string
	for _, token := range dnsErrorVariable.FindAllString(message, -1) {
		if values[token] || seen[token] {
			continue
		}
		seen[token] = true
		found = append(found, token)
	}
	sort.Strings(found)
	return found
}

// NewDNSProvider builds the lego DNS-01 solver for a provider from its credential map (plaintext).
// The map is the provider's environment for the one constructor call, under a mutex, and the
// previous environment is restored before returning, so nothing stays in the process environment
// (AI.md requirements "Field discovery" and "Passing to lego"). No DNS record is touched.
func NewDNSProvider(name string, credentials map[string]string) (challenge.Provider, error) {
	if !IsDNSProviderName(name) {
		return nil, fmt.Errorf("dns provider %q is not supported", name)
	}
	for variable := range credentials {
		if !dnsVariableName.MatchString(variable) || forbiddenDNSVariable(variable) {
			return nil, fmt.Errorf("dns credential name %q is not allowed", variable)
		}
	}

	dnsEnvMutex.Lock()
	defer dnsEnvMutex.Unlock()

	previous := make(map[string]dnsSavedEnvironment, len(credentials))
	for variable, value := range credentials {
		old, wasSet := os.LookupEnv(variable)
		previous[variable] = dnsSavedEnvironment{value: old, set: wasSet}
		if err := os.Setenv(variable, value); err != nil {
			restoreDNSEnvironment(previous)
			return nil, fmt.Errorf("dns credential %s could not be applied", variable)
		}
	}
	provider, err := dns.NewDNSChallengeProviderByName(name)
	restoreDNSEnvironment(previous)
	if err != nil {
		return nil, &DNSProviderError{Provider: name, Variables: variablesNamedIn(err.Error(), credentials)}
	}
	return provider, nil
}

// restoreDNSEnvironment puts back the environment values a construction replaced.
func restoreDNSEnvironment(previous map[string]dnsSavedEnvironment) {
	for variable, old := range previous {
		if old.set {
			_ = os.Setenv(variable, old.value)
		} else {
			_ = os.Unsetenv(variable)
		}
	}
}

// SetDNSSolver gives the ACME client the lego DNS provider for the dns-01 challenge. Without one
// the manual mode applies: the TXT records are listed for the operator to publish.
func (s *LetsEncryptService) SetDNSSolver(solver challenge.Provider) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dnsSolver = solver
}

// DNSValidatedAt returns when a certificate was last issued through the DNS provider, or false.
func DNSValidatedAt(db *database.Store) (time.Time, bool) {
	if db == nil {
		return time.Time{}, false
	}
	var text string
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT value FROM app_secrets WHERE name = ?`, dnsValidatedRow).Scan(&text)
	if err != nil {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}, false
	}
	return parsed, true
}

// MarkDNSValidated records a successful issuance or renewal through the DNS provider.
func MarkDNSValidated(db *database.Store) error {
	if db == nil {
		return errors.New("no database")
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite,
		`INSERT INTO app_secrets (name, value, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)
		 ON CONFLICT(name) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`,
		dnsValidatedRow, time.Now().UTC().Format(time.RFC3339))
	return err
}

// ClearDNSValidated forgets the validation after the provider or a credential changed.
func ClearDNSValidated(db *database.Store) error {
	if db == nil {
		return nil
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite,
		`DELETE FROM app_secrets WHERE name = ?`, dnsValidatedRow)
	return err
}

// ConfiguredDNSSolver builds the dns-01 solver from the configured provider and its stored
// credentials. It returns nil with no error when no provider is configured, which leaves the
// manual TXT-record mode in place. This is the check that runs at startup and before every
// certificate request; it touches no DNS record.
func ConfiguredDNSSolver(settings config.LetsEncryptConfig, encryptionKey string) (challenge.Provider, error) {
	name := strings.TrimSpace(settings.DNSProvider)
	if name == "" {
		return nil, nil
	}
	if encryptionKey == "" {
		return nil, errors.New("no encryption key is configured")
	}
	credentials, err := util.OpenDNSCredentials(encryptionKey, settings.DNSCredentials)
	if err != nil {
		return nil, err
	}
	if name == "rfc2136" || name == "dnsupdate" {
		credentials, err = canonicalRFC2136Credentials(credentials)
		if err != nil {
			return nil, err
		}
		if value := credentials["DNSUPDATE_TSIG_FILE"]; value != "" {
			path, resolveErr := resolveDNSUpdateTSIGFile(value)
			if resolveErr != nil {
				return nil, errors.New("dns credential DNSUPDATE_TSIG_FILE is invalid")
			}
			credentials["DNSUPDATE_TSIG_FILE"] = path
		}
	}
	return NewDNSProvider(name, credentials)
}

func canonicalRFC2136Credentials(credentials map[string]string) (map[string]string, error) {
	canonical := make(map[string]string, len(credentials))
	for name, value := range credentials {
		canonicalName := strings.TrimPrefix(name, "RFC2136_")
		if canonicalName != name {
			canonicalName = "DNSUPDATE_" + canonicalName
		}
		if previous, exists := canonical[canonicalName]; exists && previous != value {
			return nil, fmt.Errorf("conflicting DNS credential aliases for %s", canonicalName)
		}
		canonical[canonicalName] = value
	}
	return canonical, nil
}

func resolveDNSUpdateTSIGFile(name string) (string, error) {
	if filepath.Base(name) != name || name == "." || name == ".." || strings.ContainsAny(name, `/\\`) {
		return "", errors.New("invalid TSIG key filename")
	}
	path := filepath.Join(config.CurrentConfigDir(), "ssl", name)
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("TSIG key file must be a private regular file")
	}
	return path, nil
}
