package service

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/health"
	"golang.org/x/net/idna"
)

const (
	blocklistTransferLimit = 64 << 20
	blocklistOutputLimit   = 256 << 20
	blocklistMaxAge        = 72 * time.Hour
	blocklistMinUpdateGap  = time.Hour
	blocklistBuiltinID     = "firehol_level1"
	blocklistBuiltinURL    = "https://raw.githubusercontent.com/firehol/blocklist-ipsets/master/firehol_level1.netset"
)

type blocklistEntry struct {
	prefix netip.Prefix
	domain string
}

type BlocklistSourceState struct {
	ID          string     `json:"id"`
	Type        string     `json:"type"`
	URL         string     `json:"url"`
	Format      string     `json:"format"`
	Enabled     bool       `json:"enabled"`
	RuleCount   int        `json:"rule_count"`
	LastUpdated *time.Time `json:"last_updated"`
	LastError   string     `json:"last_error"`
	FileSize    int64      `json:"file_size"`
	Status      string     `json:"status,omitempty"`
}

type BlocklistCheckResult struct {
	IP           string   `json:"ip"`
	Blocked      bool     `json:"blocked"`
	MatchedLists []string `json:"matched_lists"`
	MatchedRange string   `json:"matched_range,omitempty"`
}

type BlocklistUpdateResult struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	ErrorCode string `json:"error_code,omitempty"`
	Message   string `json:"message,omitempty"`
}

type BlocklistCacheSourceSummary struct {
	ID        string     `json:"id"`
	RuleCount int        `json:"rule_count"`
	UpdatedAt *time.Time `json:"updated_at"`
}

type BlocklistCacheSummary struct {
	Sources    []BlocklistCacheSourceSummary `json:"sources"`
	TotalRules int                           `json:"total_rules"`
}

type BlocklistManager struct {
	mu             sync.RWMutex
	dataDir        string
	store          *database.Store
	config         config.BlocklistConfig
	entries        map[string][]blocklistEntry
	states         map[string]BlocklistSourceState
	blocked        int
	lastTry        map[string]time.Time
	lastCleanup    time.Time
	protected      []netip.Prefix
	listenAddress  string
	trustedProxies []string
	onChange       func()
}

func NewBlocklistManager(dataDir string, cfg config.BlocklistConfig) *BlocklistManager {
	manager := &BlocklistManager{dataDir: filepath.Join(dataDir, "security", "blocklists"), entries: make(map[string][]blocklistEntry), states: make(map[string]BlocklistSourceState), lastTry: make(map[string]time.Time)}
	manager.SetConfig(cfg)
	return manager
}

func (m *BlocklistManager) SetConfig(cfg config.BlocklistConfig) {
	if cfg.Action == "" {
		cfg.Action = "reject"
	}
	if cfg.ExtraSources == nil {
		cfg.ExtraSources = []config.BlocklistSourceConfig{}
	}
	for i := range cfg.ExtraSources {
		if cfg.ExtraSources[i].Format == "" {
			cfg.ExtraSources[i].Format = "auto"
		}
	}
	m.mu.Lock()
	m.config = cfg
	m.mu.Unlock()
	_ = m.Load()
	m.registerHealthChecks()
	m.notifyChanged()
}

func (m *BlocklistManager) registerHealthChecks() {
	cfg := m.Config()
	ids := []string{blocklistBuiltinID}
	for _, source := range cfg.ExtraSources {
		if validBlocklistID(source.ID) {
			ids = append(ids, source.ID)
		}
	}
	for _, id := range ids {
		sourceID := id
		health.Register("blocklist_"+sourceID, false, func() health.Status {
			m.mu.RLock()
			defer m.mu.RUnlock()
			if !m.config.Enabled {
				return health.StatusOmit
			}
			if sourceID != blocklistBuiltinID {
				configured := false
				for _, source := range m.config.ExtraSources {
					if source.ID == sourceID && source.Enabled {
						configured = true
						break
					}
				}
				if !configured {
					return health.StatusOmit
				}
			}
			state, exists := m.states[sourceID]
			if !exists || state.LastUpdated == nil || time.Since(*state.LastUpdated) > blocklistMaxAge {
				return health.StatusDegraded
			}
			return health.StatusOK
		})
	}
	health.Refresh()
}

func (m *BlocklistManager) BlockedToday() int {
	m.mu.RLock()
	store := m.store
	m.mu.RUnlock()
	if store != nil {
		var count int
		cutoff := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339Nano)
		if err := database.QueryRowContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM server_blocklist_hits WHERE blocked_at >= ?`, cutoff).Scan(&count); err == nil {
			return count
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.blocked
}

func (m *BlocklistManager) SetStore(store *database.Store) {
	m.mu.Lock()
	m.store = store
	m.mu.Unlock()
}

// SetOnChange installs a callback for successful blocklist data changes and
// invokes it once immediately so consumers can warm their initial summary.
func (m *BlocklistManager) SetOnChange(callback func()) {
	m.mu.Lock()
	m.onChange = callback
	m.mu.Unlock()
	if callback != nil {
		callback()
	}
}

func (m *BlocklistManager) notifyChanged() {
	m.mu.RLock()
	callback := m.onChange
	m.mu.RUnlock()
	if callback != nil {
		callback()
	}
}

// CacheSummary returns only the public-safe blocklist summary for the cache.
func (m *BlocklistManager) CacheSummary() BlocklistCacheSummary {
	sources := m.Sources()
	summary := BlocklistCacheSummary{Sources: make([]BlocklistCacheSourceSummary, 0, len(sources))}
	for _, source := range sources {
		updatedAt := source.LastUpdated
		if updatedAt != nil {
			value := updatedAt.UTC()
			updatedAt = &value
		}
		summary.Sources = append(summary.Sources, BlocklistCacheSourceSummary{
			ID: source.ID, RuleCount: source.RuleCount, UpdatedAt: updatedAt,
		})
		summary.TotalRules += source.RuleCount
	}
	return summary
}

func (m *BlocklistManager) SetProtectedRanges(listenAddress string, additional []string) {
	m.mu.Lock()
	m.listenAddress = listenAddress
	m.trustedProxies = append([]string(nil), additional...)
	m.mu.Unlock()
	m.RefreshProtectedRanges()
}

func (m *BlocklistManager) RefreshProtectedRanges() {
	m.mu.RLock()
	listenAddress := m.listenAddress
	additional := append([]string(nil), m.trustedProxies...)
	m.mu.RUnlock()
	prefixes := make([]netip.Prefix, 0, len(additional)+1)
	address := strings.Trim(strings.TrimSpace(listenAddress), "[]")
	if parsed, err := netip.ParseAddr(address); err == nil && !parsed.IsUnspecified() {
		bits := 64
		if parsed.Is4() {
			bits = 24
		}
		prefixes = append(prefixes, netip.PrefixFrom(parsed, bits).Masked())
	}
	for _, entry := range additional {
		entry = strings.TrimSpace(entry)
		if address, err := netip.ParseAddr(entry); err == nil {
			address = address.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(address, address.BitLen()))
			continue
		}
		if prefix, err := netip.ParsePrefix(entry); err == nil && prefix == prefix.Masked() {
			prefixes = append(prefixes, prefix)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", entry)
		cancel()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			address = address.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(address, address.BitLen()))
		}
	}
	m.mu.Lock()
	m.protected = prefixes
	m.mu.Unlock()
	_ = m.Load()
}

func (m *BlocklistManager) filterProtected(entries []blocklistEntry) []blocklistEntry {
	m.mu.RLock()
	ranges := append([]netip.Prefix(nil), m.protected...)
	m.mu.RUnlock()
	return m.filterProtectedEntries(entries, ranges)
}

func (m *BlocklistManager) filterProtectedEntries(entries []blocklistEntry, ranges []netip.Prefix) []blocklistEntry {
	filtered := make([]blocklistEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.prefix.IsValid() {
			filtered = append(filtered, entry)
			continue
		}
		drop := false
		for _, protected := range ranges {
			if protected.Addr().Is4() == entry.prefix.Addr().Is4() && (protected.Contains(entry.prefix.Addr()) || entry.prefix.Contains(protected.Addr())) {
				drop = true
				break
			}
		}
		if !drop {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

func (m *BlocklistManager) RecordBlocked(source string) {
	m.mu.Lock()
	m.blocked++
	store := m.store
	cleanup := time.Since(m.lastCleanup) >= time.Hour
	if cleanup {
		m.lastCleanup = time.Now()
	}
	m.mu.Unlock()
	if store == nil {
		return
	}
	_, err := database.ExecContext(context.Background(), store, database.TimeoutWrite,
		`INSERT INTO server_blocklist_hits (source_id, blocked_at) VALUES (?, ?)`, source, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		log.Printf("WARNING: failed to persist external blocklist hit count: %v", err)
	}
	if cleanup {
		cutoff := time.Now().UTC().Add(-48 * time.Hour).Format(time.RFC3339Nano)
		if _, err := database.ExecContext(context.Background(), store, database.TimeoutWrite, `DELETE FROM server_blocklist_hits WHERE blocked_at < ?`, cutoff); err != nil {
			log.Printf("WARNING: failed to prune external blocklist hit counts: %v", err)
		}
	}
}

func (m *BlocklistManager) ValidateExisting(source config.BlocklistSourceConfig) error {
	if !validBlocklistID(source.ID) {
		return fmt.Errorf("invalid source id")
	}
	path := filepath.Join(m.dataDir, source.ID+".txt")
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer func() { _ = file.Close() }()
	entries, err := ParseBlocklist(file, source.Type, source.Format)
	if err != nil {
		return err
	}
	if len(m.filterProtected(entries)) == 0 {
		return fmt.Errorf("source contains no permitted entries")
	}
	return nil
}

func (m *BlocklistManager) Config() config.BlocklistConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	copy := m.config
	copy.ExtraSources = append([]config.BlocklistSourceConfig(nil), m.config.ExtraSources...)
	return copy
}

func (m *BlocklistManager) HasDomainSources() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.config.Enabled {
		return false
	}
	for _, source := range m.config.ExtraSources {
		if source.Enabled && source.Type == "domain" {
			return true
		}
	}
	return false
}

func (m *BlocklistManager) Load() error {
	if err := os.MkdirAll(m.dataDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(m.dataDir, 0o700); err != nil {
		return err
	}
	cfg := m.Config()
	sources := append([]config.BlocklistSourceConfig{{ID: blocklistBuiltinID, Type: "ip", URL: blocklistBuiltinURL, Format: "auto", Enabled: true}}, cfg.ExtraSources...)
	for _, source := range sources {
		entries, err := m.readSource(source)
		if err != nil {
			m.mu.Lock()
			m.states[source.ID] = BlocklistSourceState{ID: source.ID, Type: source.Type, URL: source.URL, Format: source.Format, Enabled: source.Enabled, LastError: "unavailable", Status: "degraded"}
			m.mu.Unlock()
			continue
		}
		entries = m.filterProtected(entries)
		m.mu.Lock()
		m.entries[source.ID] = entries
		m.states[source.ID] = m.stateFromFile(source, len(entries), "")
		m.mu.Unlock()
	}
	return nil
}

func (m *BlocklistManager) readSource(source config.BlocklistSourceConfig) ([]blocklistEntry, error) {
	if !validBlocklistID(source.ID) {
		return nil, fmt.Errorf("invalid source id")
	}
	path := filepath.Join(m.dataDir, source.ID+".txt")
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return ParseBlocklist(file, source.Type, source.Format)
}

func (m *BlocklistManager) stateFromFile(source config.BlocklistSourceConfig, count int, lastError string) BlocklistSourceState {
	path := filepath.Join(m.dataDir, source.ID+".txt")
	state := BlocklistSourceState{ID: source.ID, Type: source.Type, URL: source.URL, Format: source.Format, Enabled: source.Enabled, RuleCount: count, LastError: lastError}
	if info, err := os.Stat(path); err == nil {
		state.FileSize = info.Size()
	}
	if raw, err := os.ReadFile(filepath.Join(m.dataDir, source.ID+".last_updated")); err == nil {
		if stamp, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw))); err == nil {
			stamp = stamp.UTC()
			state.LastUpdated = &stamp
			state.Status = "healthy"
			if time.Since(stamp) > blocklistMaxAge {
				state.Status = "degraded"
			}
		}
	}
	if state.Status == "" {
		state.Status = "degraded"
	}
	return state
}

func (m *BlocklistManager) Sources() []BlocklistSourceState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.states))
	for id := range m.states {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if _, ok := m.states[blocklistBuiltinID]; ok {
		for i, id := range ids {
			if id == blocklistBuiltinID {
				copy(ids[0:i+1], ids[0:i])
				ids[0] = blocklistBuiltinID
				break
			}
		}
	}
	states := make([]BlocklistSourceState, 0, len(ids))
	for _, id := range ids {
		states = append(states, m.states[id])
	}
	return states
}

func (m *BlocklistManager) CheckIP(value string) (BlocklistCheckResult, error) {
	address, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil {
		return BlocklistCheckResult{}, fmt.Errorf("invalid IP address")
	}
	address = address.Unmap()
	result := BlocklistCheckResult{IP: address.String(), MatchedLists: []string{}}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.config.Enabled {
		return result, nil
	}
	for id, entries := range m.entries {
		if id != blocklistBuiltinID {
			state, exists := m.states[id]
			if !exists || !state.Enabled {
				continue
			}
		}
		for _, entry := range entries {
			if entry.prefix.IsValid() && entry.prefix.Contains(address) {
				result.Blocked = true
				result.MatchedLists = append(result.MatchedLists, id)
				result.MatchedRange = entry.prefix.String()
				break
			}
		}
	}
	sort.Strings(result.MatchedLists)
	return result, nil
}

func (m *BlocklistManager) CheckDomain(value string) []string {
	domain, err := normalizeBlocklistDomain(value)
	if err != nil || strings.HasPrefix(domain, "*.") {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.config.Enabled {
		return nil
	}
	matches := []string{}
	for id, entries := range m.entries {
		if id != blocklistBuiltinID {
			state, exists := m.states[id]
			if !exists || !state.Enabled || state.Type != "domain" {
				continue
			}
		}
		for _, entry := range entries {
			if entry.domain == domain || (strings.HasPrefix(entry.domain, "*.") && strings.HasSuffix(domain, strings.TrimPrefix(entry.domain, "*")) && domain != strings.TrimPrefix(entry.domain, "*.")) {
				matches = append(matches, id)
				break
			}
		}
	}
	sort.Strings(matches)
	return matches
}

func (m *BlocklistManager) UpdateAll(ctx context.Context, force bool) []BlocklistUpdateResult {
	cfg := m.Config()
	if !cfg.Enabled {
		return []BlocklistUpdateResult{}
	}
	sources := append([]config.BlocklistSourceConfig{{ID: blocklistBuiltinID, Type: "ip", URL: blocklistBuiltinURL, Format: "auto", Enabled: true}}, cfg.ExtraSources...)
	results := make([]BlocklistUpdateResult, 0, len(sources))
	for _, source := range sources {
		if source.ID != blocklistBuiltinID && !source.Enabled {
			continue
		}
		results = append(results, m.Update(ctx, source.ID, force))
	}
	return results
}

func (m *BlocklistManager) UpdateMissing(ctx context.Context) []BlocklistUpdateResult {
	cfg := m.Config()
	if !cfg.Enabled {
		return []BlocklistUpdateResult{}
	}
	sources := append([]config.BlocklistSourceConfig{{ID: blocklistBuiltinID, Type: "ip", URL: blocklistBuiltinURL, Format: "auto", Enabled: true}}, cfg.ExtraSources...)
	results := []BlocklistUpdateResult{}
	for _, source := range sources {
		if source.ID != blocklistBuiltinID && !source.Enabled {
			continue
		}
		m.mu.RLock()
		loaded := len(m.entries[source.ID]) > 0
		m.mu.RUnlock()
		if !loaded {
			results = append(results, m.Update(ctx, source.ID, false))
		}
	}
	return results
}

func (m *BlocklistManager) Update(ctx context.Context, id string, force bool) BlocklistUpdateResult {
	if !validBlocklistID(id) {
		return BlocklistUpdateResult{ID: id, Status: "error", ErrorCode: "invalid_source", Message: "source id is invalid"}
	}
	cfg := m.Config()
	if !cfg.Enabled {
		return BlocklistUpdateResult{ID: id, Status: "error", ErrorCode: "disabled", Message: "blocklist enforcement is disabled"}
	}
	source, ok := findBlocklistSource(cfg, id)
	if id == blocklistBuiltinID {
		source = config.BlocklistSourceConfig{ID: blocklistBuiltinID, Type: "ip", URL: blocklistBuiltinURL, Format: "auto", Enabled: true}
		ok = true
	}
	if !ok {
		return BlocklistUpdateResult{ID: id, Status: "error", ErrorCode: "not_found", Message: "source was not found"}
	}
	if !force {
		m.mu.Lock()
		last := m.lastTry[id]
		if !last.IsZero() && time.Since(last) < blocklistMinUpdateGap {
			m.mu.Unlock()
			return BlocklistUpdateResult{ID: id, Status: "error", ErrorCode: "throttled", Message: "source update is limited to once per hour"}
		}
		m.lastTry[id] = time.Now()
		m.mu.Unlock()
	}
	body, size, err := downloadBlocklist(ctx, source.URL)
	if err == nil {
		var entries []blocklistEntry
		entries, err = ParseBlocklist(strings.NewReader(string(body)), source.Type, source.Format)
		if err == nil {
			entries = m.filterProtected(entries)
			if len(entries) == 0 {
				err = fmt.Errorf("download contains no permitted entries")
			}
		}
		if err == nil {
			err = m.replaceSource(source.ID, body, entries)
			if err == nil {
				m.mu.Lock()
				m.entries[id] = entries
				state := m.stateFromFile(source, len(entries), "")
				state.FileSize = size
				m.states[id] = state
				m.mu.Unlock()
				health.Refresh()
				m.notifyChanged()
				return BlocklistUpdateResult{ID: id, Status: "updated"}
			}
		}
	}
	code := "fetch_failed"
	message := "source update failed"
	if err != nil && strings.Contains(err.Error(), "too large") {
		code, message = "too_large", "source exceeded the configured download limit"
	}
	m.mu.Lock()
	state := m.states[id]
	state.LastError = code
	state.Status = "degraded"
	m.states[id] = state
	m.mu.Unlock()
	health.Refresh()
	return BlocklistUpdateResult{ID: id, Status: "error", ErrorCode: code, Message: message}
}

func (m *BlocklistManager) replaceSource(id string, body []byte, entries []blocklistEntry) error {
	if len(entries) == 0 {
		return fmt.Errorf("download contains no valid entries")
	}
	file, err := os.CreateTemp(m.dataDir, ".blocklist-*.tmp")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() { _ = os.Remove(temp) }()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(body); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp, filepath.Join(m.dataDir, id+".txt")); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(m.dataDir, id+".last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
}

func ParseBlocklist(reader io.Reader, sourceType, format string) ([]blocklistEntry, error) {
	if sourceType != "ip" && sourceType != "domain" {
		return nil, fmt.Errorf("type must be ip or domain")
	}
	if format == "" {
		format = "auto"
	}
	if format != "auto" && format != "plain" && format != "cidr" && format != "hosts" {
		return nil, fmt.Errorf("unsupported format")
	}
	if (format == "cidr" || format == "hosts") && sourceType != "ip" {
		return nil, fmt.Errorf("format requires IP sources")
	}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	entries := []blocklistEntry{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		value := strings.SplitN(fields[0], ";", 2)[0]
		if sourceType == "ip" {
			var prefix netip.Prefix
			if address, err := netip.ParseAddr(value); err == nil && format != "cidr" {
				address = address.Unmap()
				prefix = netip.PrefixFrom(address, address.BitLen())
			} else if parsed, err := netip.ParsePrefix(value); err == nil && format != "plain" && format != "hosts" {
				prefix = parsed.Masked()
			}
			if !prefix.IsValid() || unsafeBlocklistPrefix(prefix) {
				continue
			}
			entries = append(entries, blocklistEntry{prefix: prefix})
		} else if domain, err := normalizeBlocklistDomain(value); err == nil {
			entries = append(entries, blocklistEntry{domain: domain})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("download contains no valid entries")
	}
	return entries, nil
}

func unsafeBlocklistPrefix(prefix netip.Prefix) bool {
	blocked := []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
	}
	for _, reserved := range blocked {
		if prefix.Addr().Is4() == reserved.Addr().Is4() && (reserved.Contains(prefix.Addr()) || prefix.Contains(reserved.Addr())) {
			return true
		}
	}
	return false
}

func normalizeBlocklistDomain(value string) (string, error) {
	wildcard := strings.HasPrefix(value, "*.")
	value = strings.TrimPrefix(value, "*.")
	value = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
	domain, err := idna.Lookup.ToASCII(value)
	if err != nil || domain == "" || strings.Contains(domain, "/") || strings.Contains(domain, ":") {
		return "", fmt.Errorf("invalid hostname")
	}
	if wildcard {
		domain = "*." + domain
	}
	return domain, nil
}

func downloadBlocklist(ctx context.Context, rawURL string) ([]byte, int64, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, 0, fmt.Errorf("unsafe URL")
	}
	client := &http.Client{Timeout: 2 * time.Minute, Transport: safeBlocklistTransport(), CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		if err := ValidateBlocklistURL(req.Context(), req.URL.String()); err != nil {
			return fmt.Errorf("unsafe redirect destination")
		}
		return nil
	}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, 0, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("source returned HTTP %d", response.StatusCode)
	}
	if response.ContentLength > blocklistTransferLimit {
		return nil, 0, fmt.Errorf("too large")
	}
	compressed, err := io.ReadAll(io.LimitReader(response.Body, blocklistTransferLimit+1))
	if err != nil || int64(len(compressed)) > blocklistTransferLimit {
		return nil, 0, fmt.Errorf("too large or unreadable")
	}
	if strings.EqualFold(response.Header.Get("Content-Encoding"), "gzip") || strings.HasSuffix(strings.ToLower(u.Path), ".gz") {
		reader, err := gzip.NewReader(strings.NewReader(string(compressed)))
		if err != nil {
			return nil, 0, err
		}
		decompressed, err := io.ReadAll(io.LimitReader(reader, blocklistOutputLimit+1))
		_ = reader.Close()
		if err != nil || int64(len(decompressed)) > blocklistOutputLimit {
			return nil, 0, fmt.Errorf("too large or unreadable")
		}
		return decompressed, int64(len(compressed)), nil
	}
	return compressed, int64(len(compressed)), nil
}

// ValidateBlocklistURL rejects non-HTTPS and non-public destinations before persistence.
func ValidateBlocklistURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("URL must be HTTPS without credentials or a fragment")
	}
	host := u.Hostname()
	if address, err := netip.ParseAddr(host); err == nil {
		if !publicBlocklistIP(address) {
			return fmt.Errorf("URL destination must be public")
		}
		return nil
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addresses) == 0 {
		return fmt.Errorf("URL host did not resolve")
	}
	for _, address := range addresses {
		if !publicBlocklistIP(address) {
			return fmt.Errorf("URL destination must be public")
		}
	}
	return nil
}

func publicBlocklistIP(address netip.Addr) bool {
	address = address.Unmap()
	return address.IsGlobalUnicast() && !address.IsPrivate() && !address.IsLoopback() && !address.IsLinkLocalUnicast() && !address.IsLinkLocalMulticast()
}

func safeBlocklistTransport() *http.Transport {
	return &http.Transport{Proxy: nil, DisableCompression: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("DNS resolution failed")
		}
		var lastErr error
		for _, ip := range ips {
			addr, ok := netip.AddrFromSlice(ip.IP)
			if !ok || !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
				continue
			}
			if tor := outboundTorService.Load(); tor != nil && tor.ShouldUseTor(outboundUserPreference(ctx)) {
				return outboundDialContext(ctx, network, net.JoinHostPort(addr.String(), port))
			}
			conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("host has no public addresses")
		}
		return nil, lastErr
	}}
}

func findBlocklistSource(cfg config.BlocklistConfig, id string) (config.BlocklistSourceConfig, bool) {
	for _, source := range cfg.ExtraSources {
		if source.ID == id {
			return source, true
		}
	}
	return config.BlocklistSourceConfig{}, false
}

func validBlocklistID(id string) bool {
	if len(id) < 1 || len(id) > 64 {
		return false
	}
	for index, char := range id {
		valid := char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || (index > 0 && (char == '_' || char == '-'))
		if !valid {
			return false
		}
	}
	return true
}
