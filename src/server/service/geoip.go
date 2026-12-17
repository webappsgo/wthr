package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang"

	"github.com/webappsgo/wthr/src/server/health"
)

// countryRecord maps the ip-location-db country MMDB fields
type countryRecord struct {
	Country struct {
		// ISO 3166-1 alpha-2
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
}

// cityRecord maps the ip-location-db city MMDB fields; empty string when not populated
type cityRecord struct {
	City        string  `maxminddb:"city"`
	CountryCode string  `maxminddb:"country_code"`
	Latitude    float64 `maxminddb:"latitude"`
	Longitude   float64 `maxminddb:"longitude"`
	Postcode    string  `maxminddb:"postcode"`
	// region / province
	State1 string `maxminddb:"state1"`
	// sub-region
	State2   string `maxminddb:"state2"`
	Timezone string `maxminddb:"timezone"`
}

type asnRecord struct {
	AutonomousSystemNumber       uint   `maxminddb:"autonomous_system_number"`
	AutonomousSystemOrganization string `maxminddb:"autonomous_system_organization"`
}

// GeoIPData represents location data from GeoIP lookup
type GeoIPData struct {
	IP                           string
	City                         string
	Region                       string
	State2                       string
	Country                      string
	CountryCode                  string
	Postcode                     string
	Latitude                     float64
	Longitude                    float64
	Timezone                     string
	AutonomousSystemNumber       uint
	AutonomousSystemOrganization string
}

// GeoIPService handles IP-based geolocation using sapics/ip-location-db
type GeoIPService struct {
	mu                   sync.RWMutex
	ready                bool
	cityIPv4Path         string
	cityIPv6Path         string
	countryPath          string
	asnPath              string
	cache                map[string]*GeoIPData
	countryCache         map[string]string
	cacheTime            map[string]int64
	failedDatabaseUpdate map[string]bool
	onChange             func()
}

type GeoIPCacheDatabaseInfo struct {
	File         string `json:"file"`
	DatabaseType string `json:"database_type"`
	BuildEpoch   uint64 `json:"build_epoch"`
	Size         int64  `json:"size"`
}

// Database URLs from sapics/ip-location-db (AI.md requirements)
const (
	cityIPv4URL = "https://github.com/sapics/ip-location-db/releases/download/latest/dbip-city-ipv4.mmdb"
	cityIPv6URL = "https://github.com/sapics/ip-location-db/releases/download/latest/dbip-city-ipv6.mmdb"
	countryURL  = "https://github.com/sapics/ip-location-db/releases/download/latest/user-country.mmdb"
	asnURL      = "https://github.com/sapics/ip-location-db/releases/download/latest/origin-asn.mmdb"
)

// NewGeoIPService creates a new GeoIP service
// Downloads 4 databases from sapics/ip-location-db on first run, updates weekly
func NewGeoIPService(dataDir string) *GeoIPService {
	geoipDir := filepath.Join(dataDir, "security", "geoip")

	gs := &GeoIPService{
		cityIPv4Path:         filepath.Join(geoipDir, "dbip-city-ipv4.mmdb"),
		cityIPv6Path:         filepath.Join(geoipDir, "dbip-city-ipv6.mmdb"),
		countryPath:          filepath.Join(geoipDir, "user-country.mmdb"),
		asnPath:              filepath.Join(geoipDir, "origin-asn.mmdb"),
		cache:                make(map[string]*GeoIPData),
		countryCache:         make(map[string]string),
		cacheTime:            make(map[string]int64),
		failedDatabaseUpdate: make(map[string]bool),
	}

	registerGeoIPHealthChecks(gs)

	// Try to load databases in background
	go gs.loadDatabases()

	return gs
}

// SetOnChange installs a callback for successful GeoIP database updates and
// invokes it once immediately so consumers can warm their initial metadata.
func (gs *GeoIPService) SetOnChange(callback func()) {
	gs.mu.Lock()
	gs.onChange = callback
	gs.mu.Unlock()
	if callback != nil {
		callback()
	}
}

func (gs *GeoIPService) notifyChanged() {
	gs.mu.RLock()
	callback := gs.onChange
	gs.mu.RUnlock()
	if callback != nil {
		callback()
	}
}

// CacheInfo returns only database metadata required for the warm cache entry.
func (gs *GeoIPService) CacheInfo() ([]GeoIPCacheDatabaseInfo, error) {
	paths := []string{gs.cityIPv4Path, gs.cityIPv6Path, gs.countryPath, gs.asnPath}
	info := make([]GeoIPCacheDatabaseInfo, 0, len(paths))
	var errs []error
	for _, path := range paths {
		fileInfo, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("stat GeoIP database %s: %w", filepath.Base(path), err))
			continue
		}
		reader, err := maxminddb.Open(path)
		if err != nil {
			errs = append(errs, fmt.Errorf("read GeoIP metadata %s: %w", filepath.Base(path), err))
			continue
		}
		metadata := reader.Metadata
		closeErr := reader.Close()
		if closeErr != nil {
			errs = append(errs, fmt.Errorf("close GeoIP database %s: %w", filepath.Base(path), closeErr))
			continue
		}
		info = append(info, GeoIPCacheDatabaseInfo{
			File: filepath.Base(path), DatabaseType: metadata.DatabaseType,
			BuildEpoch: uint64(metadata.BuildEpoch), Size: fileInfo.Size(),
		})
	}
	return info, errors.Join(errs...)
}

// geoIPMaxAge is how old a GeoIP file may get before health reports degraded:
// the weekly update plus a day of slack.
const geoIPMaxAge = 21 * 24 * time.Hour

const geoIPMaxDatabaseSize = 256 << 20

// registerGeoIPHealthChecks registers one health check per GeoIP database
// AI.md requirements requires independent health checks for each database file.
func registerGeoIPHealthChecks(gs *GeoIPService) {
	country := gs.databaseHealthCheck(gs.countryPath)
	asn := gs.databaseHealthCheck(gs.asnPath)
	cityV4 := gs.databaseHealthCheck(gs.cityIPv4Path)
	cityV6 := gs.databaseHealthCheck(gs.cityIPv6Path)

	health.Register("geoip_country", false, country)
	health.Register("geoip_city_ipv4", false, cityV4)
	health.Register("geoip_city_ipv6", false, cityV6)
	health.Register("geoip_asn", false, asn)
}

func (gs *GeoIPService) databaseHealthCheck(path string) func() health.Status {
	check := geoIPDatabaseCheck(path)
	return func() health.Status {
		gs.mu.RLock()
		failed := gs.failedDatabaseUpdate[geoIPDatabaseID(path)]
		gs.mu.RUnlock()
		if failed {
			return health.StatusDegraded
		}
		return check()
	}
}

func (gs *GeoIPService) setDatabaseUpdateFailed(path string, failed bool) {
	gs.mu.Lock()
	if gs.failedDatabaseUpdate == nil {
		gs.failedDatabaseUpdate = make(map[string]bool)
	}
	gs.failedDatabaseUpdate[geoIPDatabaseID(path)] = failed
	gs.mu.Unlock()
}

func geoIPDatabaseCheck(path string) func() health.Status {
	return func() health.Status {
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() == 0 {
			return health.StatusDegraded
		}
		markerPath := filepath.Join(filepath.Dir(path), geoIPDatabaseID(path)+".last_updated")
		marker, err := os.ReadFile(markerPath)
		if err != nil {
			return health.StatusDegraded
		}
		updated, err := time.Parse(time.RFC3339, strings.TrimSpace(string(marker)))
		if err != nil || time.Since(updated) > geoIPMaxAge {
			return health.StatusDegraded
		}
		if err := validateGeoIPDatabase(path); err != nil {
			return health.StatusDegraded
		}
		return health.StatusOK
	}
}

func validateGeoIPDatabase(path string) error {
	return validateGeoIPDatabaseAs(path, path)
}

func validateGeoIPDatabaseAs(path, databasePath string) error {
	reader, err := maxminddb.Open(path)
	if err != nil {
		return fmt.Errorf("open MMDB: %w", err)
	}
	defer func() { _ = reader.Close() }()
	metadata := reader.Metadata
	if metadata.DatabaseType == "" || metadata.BuildEpoch == 0 || metadata.NodeCount == 0 ||
		(metadata.RecordSize != 24 && metadata.RecordSize != 28 && metadata.RecordSize != 32) {
		return fmt.Errorf("invalid MMDB metadata")
	}
	expectedType, knownIP := geoIPValidationInputs(databasePath)
	if expectedType != "" && metadata.DatabaseType != expectedType {
		return fmt.Errorf("database type %q does not match expected type %q", metadata.DatabaseType, expectedType)
	}
	var record map[string]any
	if err := reader.Lookup(knownIP, &record); err != nil {
		return fmt.Errorf("known-address lookup: %w", err)
	}
	return nil
}

func geoIPValidationInputs(databasePath string) (string, net.IP) {
	expectedType := map[string]string{
		"origin-asn.mmdb":     "ASN (compat=GeoLite2-ASN)",
		"user-country.mmdb":   "Country (compat=GeoLite2-Country)",
		"dbip-city-ipv4.mmdb": "city ipv4",
		"dbip-city-ipv6.mmdb": "city ipv6",
	}[filepath.Base(databasePath)]
	knownIP := net.ParseIP("8.8.8.8")
	if filepath.Base(databasePath) == "dbip-city-ipv6.mmdb" {
		knownIP = net.ParseIP("2001:4860:4860::8888")
	}
	return expectedType, knownIP
}

func geoIPDatabaseID(path string) string {
	switch filepath.Base(path) {
	case "dbip-city-ipv4.mmdb":
		return "city_ipv4"
	case "dbip-city-ipv6.mmdb":
		return "city_ipv6"
	case "user-country.mmdb":
		return "country"
	case "origin-asn.mmdb":
		return "asn"
	default:
		return ""
	}
}

func writeGeoIPUpdateMarker(path string) error {
	markerPath := filepath.Join(filepath.Dir(path), geoIPDatabaseID(path)+".last_updated")
	tempPath := markerPath + ".tmp"
	if err := os.WriteFile(tempPath, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0600); err != nil {
		return err
	}
	if err := os.Rename(tempPath, markerPath); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return nil
}

// loadDatabases downloads and prepares all 4 GeoIP databases from sapics/ip-location-db
func (gs *GeoIPService) loadDatabases() {
	defer health.Refresh()
	defer gs.notifyChanged()
	log.Print("Loading GeoIP databases (sapics/ip-location-db)")

	// Create directory if needed
	dir := filepath.Dir(gs.cityIPv4Path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Printf("Failed to create GeoIP database directory: %v", err)
		return
	}

	// Check if all 4 databases exist
	databases := map[string]string{
		"City IPv4": gs.cityIPv4Path,
		"City IPv6": gs.cityIPv6Path,
		"Country":   gs.countryPath,
		"ASN":       gs.asnPath,
	}

	allExist := true
	for name, path := range databases {
		if _, err := os.Stat(path); err != nil {
			allExist = false
			log.Printf("GeoIP %s database not found; will download", name)
		}
	}

	if allExist {
		gs.mu.Lock()
		gs.ready = true
		gs.mu.Unlock()
		log.Print("GeoIP databases loaded from cache (4 databases)")
		return
	}

	// Download all 4 databases
	downloads := map[string]string{
		gs.cityIPv4Path: cityIPv4URL,
		gs.cityIPv6Path: cityIPv6URL,
		gs.countryPath:  countryURL,
		gs.asnPath:      asnURL,
	}

	var downloadErrors []error
	for path, url := range downloads {
		if _, err := os.Stat(path); err == nil {
			// Already exists
			continue
		}

		filename := filepath.Base(path)
		log.Printf("Downloading GeoIP database %s", filename)

		if err := gs.updateSingleDatabase(url, path, filename); err != nil {
			log.Printf("Failed to download GeoIP database %s: %v", filename, err)
			downloadErrors = append(downloadErrors, err)
			continue
		}
		log.Printf("GeoIP database %s downloaded", filename)
	}

	gs.mu.Lock()
	gs.ready = true
	gs.mu.Unlock()

	if len(downloadErrors) > 0 {
		log.Print("GeoIP is partially available; failed downloads will be retried")
		return
	}
	log.Print("All 4 GeoIP databases ready (sapics/ip-location-db)")
}

// downloadDatabase downloads a database file
func (gs *GeoIPService) downloadDatabase(url, path string) error {
	resp, err := outboundHTTPClient(context.Background(), 0, downloadClient).Get(url)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned status %d", resp.StatusCode)
	}

	out, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-")
	if err != nil {
		return err
	}
	tempPath := out.Name()
	if err := out.Chmod(0600); err != nil {
		_ = out.Close()
		_ = os.Remove(tempPath)
		return err
	}
	defer func() { _ = os.Remove(tempPath) }()
	if _, err := copyGeoIPDatabase(out, resp.Body, geoIPMaxDatabaseSize); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := validateGeoIPDatabaseAs(tempPath, path); err != nil {
		return fmt.Errorf("downloaded database is invalid: %w", err)
	}
	return os.Rename(tempPath, path)
}

func copyGeoIPDatabase(dst io.Writer, src io.Reader, maxSize int64) (int64, error) {
	written, err := io.Copy(dst, io.LimitReader(src, maxSize+1))
	if err != nil {
		return written, err
	}
	if written > maxSize {
		return written, fmt.Errorf("database download exceeds %d bytes", maxSize)
	}
	return written, nil
}

// LookupIP performs IP geolocation lookup using DB-IP City databases
func (gs *GeoIPService) LookupIP(ip string) (*GeoIPData, error) {
	// Check if databases are loaded
	gs.mu.RLock()
	ready := gs.ready
	gs.mu.RUnlock()

	if !ready {
		return nil, fmt.Errorf("GeoIP databases not loaded yet")
	}

	// Check cache first
	gs.mu.RLock()
	if cached, ok := gs.cache[ip]; ok {
		gs.mu.RUnlock()
		return cached, nil
	}
	gs.mu.RUnlock()

	// Parse IP address
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		return nil, fmt.Errorf("invalid IP address: %s", ip)
	}

	// Check if local/private IP
	if parsedIP.IsLoopback() || parsedIP.IsPrivate() {
		return nil, fmt.Errorf("cannot geolocate private/local IP: %s", ip)
	}

	// Determine which city database to use (IPv4 or IPv6)
	cityDBPath := gs.cityIPv4Path
	if parsedIP.To4() == nil {
		// IPv6 address
		cityDBPath = gs.cityIPv6Path
	}

	// Try city database first
	cityReader, err := maxminddb.Open(cityDBPath)
	if err != nil {
		// Fallback to country database
		return gs.lookupCountry(ip)
	}
	defer func() { _ = cityReader.Close() }()

	// Lookup city data
	var record cityRecord
	if err := cityReader.Lookup(parsedIP, &record); err != nil {
		// Fallback to country database
		_ = cityReader.Close()
		return gs.lookupCountry(ip)
	}

	geoData := cityGeoIPData(ip, record)
	geoData.AutonomousSystemNumber, geoData.AutonomousSystemOrganization, _ = gs.LookupASN(ip)

	// Cache result
	gs.mu.Lock()
	gs.cache[ip] = geoData
	gs.mu.Unlock()

	return geoData, nil
}

func cityGeoIPData(ip string, record cityRecord) *GeoIPData {
	timezone := record.Timezone
	if timezone == "" {
		timezone = "UTC"
	}
	return &GeoIPData{
		IP:          ip,
		City:        record.City,
		Region:      record.State1,
		State2:      record.State2,
		Postcode:    record.Postcode,
		Country:     "",
		CountryCode: record.CountryCode,
		Latitude:    record.Latitude,
		Longitude:   record.Longitude,
		Timezone:    timezone,
	}
}

// lookupCountry performs country-level lookup (fallback when city lookup fails)
func (gs *GeoIPService) lookupCountry(ip string) (*GeoIPData, error) {
	countryCode, err := gs.LookupCountryCode(ip)
	if err != nil {
		return nil, err
	}
	geoData := &GeoIPData{
		IP:          ip,
		CountryCode: countryCode,
	}
	geoData.AutonomousSystemNumber, geoData.AutonomousSystemOrganization, _ = gs.LookupASN(ip)
	gs.mu.Lock()
	gs.cache[ip] = geoData
	gs.mu.Unlock()
	return geoData, nil
}

// LookupASN returns the registered autonomous system number and organization
// for a public IP address. The organization identifies an AS holder, not a
// WHOIS or RDAP registrant.
func (gs *GeoIPService) LookupASN(ip string) (uint, string, error) {
	gs.mu.RLock()
	ready := gs.ready
	gs.mu.RUnlock()
	if !ready {
		return 0, "", fmt.Errorf("GeoIP databases not loaded yet")
	}
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		return 0, "", fmt.Errorf("invalid IP address: %s", ip)
	}
	if parsedIP.IsLoopback() || parsedIP.IsPrivate() || parsedIP.IsLinkLocalUnicast() || parsedIP.IsUnspecified() {
		return 0, "", fmt.Errorf("cannot look up private/local IP: %s", ip)
	}
	reader, err := maxminddb.Open(gs.asnPath)
	if err != nil {
		return 0, "", fmt.Errorf("failed to open ASN database: %w", err)
	}
	defer func() { _ = reader.Close() }()
	var record asnRecord
	if err := reader.Lookup(parsedIP, &record); err != nil {
		return 0, "", fmt.Errorf("failed to look up ASN: %w", err)
	}
	return record.AutonomousSystemNumber, record.AutonomousSystemOrganization, nil
}

// LookupCountryCode uses only the canonical Country database. Country
// enforcement must fail open when this database is unavailable, even if City
// data can still provide a country code for display.
func (gs *GeoIPService) LookupCountryCode(ip string) (string, error) {
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		return "", fmt.Errorf("invalid IP address: %s", ip)
	}
	gs.mu.RLock()
	countryCode, cached := gs.countryCache[ip]
	gs.mu.RUnlock()
	if cached {
		return countryCode, nil
	}
	countryCode, err := gs.lookupCountryCode(parsedIP)
	if err != nil {
		return "", err
	}
	gs.mu.Lock()
	if gs.countryCache == nil {
		gs.countryCache = make(map[string]string)
	}
	gs.countryCache[ip] = countryCode
	gs.mu.Unlock()
	return countryCode, nil
}

func (gs *GeoIPService) lookupCountryCode(parsedIP net.IP) (string, error) {
	countryReader, err := maxminddb.Open(gs.countryPath)
	if err != nil {
		return "", fmt.Errorf("failed to open country database: %w", err)
	}
	defer func() { _ = countryReader.Close() }()

	// Lookup country data
	var record countryRecord
	if err := countryReader.Lookup(parsedIP, &record); err != nil {
		return "", fmt.Errorf("country lookup failed: %w", err)
	}
	return record.Country.ISOCode, nil
}

// IsReady reports whether GeoIP database initialization has completed.
func (gs *GeoIPService) IsReady() bool {
	gs.mu.RLock()
	defer gs.mu.RUnlock()
	return gs.ready
}

// UpdateDatabase downloads the latest GeoIP databases (all 4 from sapics)
func (gs *GeoIPService) UpdateDatabase() error {
	log.Print("Updating GeoIP databases (sapics/ip-location-db)")

	// Update all 4 databases
	updates := map[string]string{
		gs.cityIPv4Path: cityIPv4URL,
		gs.cityIPv6Path: cityIPv6URL,
		gs.countryPath:  countryURL,
		gs.asnPath:      asnURL,
	}

	var updateErrors []error
	updatedAny := false
	for path, url := range updates {
		filename := filepath.Base(path)
		if err := gs.updateSingleDatabase(url, path, filename); err != nil {
			updateErrors = append(updateErrors, fmt.Errorf("failed to update %s: %w", filename, err))
		} else {
			updatedAny = true
		}
	}

	// Clear cache to force fresh lookups
	if updatedAny {
		gs.mu.Lock()
		gs.cache = make(map[string]*GeoIPData)
		gs.countryCache = make(map[string]string)
		gs.cacheTime = make(map[string]int64)
		gs.mu.Unlock()
	}

	if len(updateErrors) > 0 {
		log.Print("Some GeoIP databases could not be updated")
		return errors.Join(updateErrors...)
	}
	log.Print("All 4 GeoIP databases updated successfully")
	return nil
}

// updateSingleDatabase updates a single database file
func (gs *GeoIPService) updateSingleDatabase(url, path, name string) error {
	log.Printf("Downloading GeoIP database %s", name)
	if err := gs.downloadDatabase(url, path); err != nil {
		gs.setDatabaseUpdateFailed(path, true)
		return err
	}
	// The database file is already live even if its freshness marker cannot be
	// written, so refresh metadata caches immediately after the replacement.
	gs.notifyChanged()
	if err := writeGeoIPUpdateMarker(path); err != nil {
		gs.setDatabaseUpdateFailed(path, true)
		return fmt.Errorf("write freshness marker: %w", err)
	}
	gs.setDatabaseUpdateFailed(path, false)

	log.Printf("GeoIP database %s updated", name)
	return nil
}

// Reload reloads the GeoIP databases
func (gs *GeoIPService) Reload() error {
	log.Print("Reloading GeoIP databases")

	gs.mu.Lock()
	gs.ready = false
	gs.cache = make(map[string]*GeoIPData)
	gs.countryCache = make(map[string]string)
	gs.cacheTime = make(map[string]int64)
	gs.mu.Unlock()

	// Load databases synchronously for reload
	gs.loadDatabases()

	gs.mu.RLock()
	ready := gs.ready
	gs.mu.RUnlock()

	if !ready {
		return fmt.Errorf("GeoIP reload failed - database initialization is incomplete")
	}

	log.Print("GeoIP databases reloaded")
	return nil
}
