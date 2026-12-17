package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/text/feature/plural"
	"golang.org/x/text/language"

	"github.com/webappsgo/wthr/src/util"
)

// defaultLocalesFS embeds this package's own locale files so a default
// global instance (English) is always available — including in unit tests
// and any early CLI path that runs before app.Run loads the configured language.
//
//go:embed locales/*.json
var defaultLocalesFS embed.FS

// init installs a default (English) global i18n instance at package load
// time, per AI.md requirements's "Server CLI Output"/"Client CLI Output"
// requirement that help/version/status output be translatable before full
// server startup. app.Run replaces this default after loading server.yml.
func init() {
	instance, err := loadI18nFromFS(defaultLocalesFS, "locales", "en")
	if err != nil {
		// Embedded locales are compiled into the binary and validated by
		// make i18n-validate; a load failure here is a build defect, not a
		// runtime condition to recover from. Leave globalI18n nil so
		// existing nil-safe callers keep their own hardcoded fallback.
		return
	}
	SetGlobalI18n(instance)
}

// I18n provides internationalization support.
// AI.md requirements - NON-NEGOTIABLE
type I18n struct {
	mu            sync.RWMutex
	translations  map[string]map[string]string
	plurals       map[string]map[string]map[string]string
	defaultLang   string
	supportedLang []string
}

// NewI18n creates a new internationalization service
func NewI18n(fs embed.FS, defaultLang string) (*I18n, error) {
	return loadI18nFromFS(fs, "common/i18n/locales", defaultLang)
}

// NewEmbeddedI18n loads the locale files embedded by this package.
func NewEmbeddedI18n(defaultLang string) (*I18n, error) {
	return loadI18nFromFS(defaultLocalesFS, "locales", defaultLang)
}

// EmbeddedLocaleJSON returns one registered locale from the package embed.
func EmbeddedLocaleJSON(code string) ([]byte, error) {
	if !IsRegisteredCode(code) {
		return nil, fmt.Errorf("unsupported locale %q", code)
	}
	return defaultLocalesFS.ReadFile("locales/" + code + ".json")
}

// loadI18nFromFS loads locale files from dir within the given embedded FS.
// dir must match the path prefix the caller's //go:embed directive produced
// (embed paths are always relative to the declaring file's own directory).
func loadI18nFromFS(fs embed.FS, dir, defaultLang string) (*I18n, error) {
	i18n := &I18n{
		translations:  make(map[string]map[string]string),
		plurals:       make(map[string]map[string]map[string]string),
		defaultLang:   defaultLang,
		supportedLang: []string{},
	}

	// Load all locale files from embedded FS
	entries, err := fs.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to read locale directory: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		lang := strings.TrimSuffix(entry.Name(), ".json")
		data, err := fs.ReadFile(fmt.Sprintf("%s/%s", dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("failed to read locale file %s: %w", entry.Name(), err)
		}

		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, fmt.Errorf("failed to parse locale file %s: %w", entry.Name(), err)
		}
		translations := make(map[string]string, len(raw))
		pluralMessages := make(map[string]map[string]string)
		for key, value := range raw {
			if key == "plurals" {
				if err := json.Unmarshal(value, &pluralMessages); err != nil {
					return nil, fmt.Errorf("failed to parse plural messages in locale file %s: %w", entry.Name(), err)
				}
				continue
			}
			var message string
			if err := json.Unmarshal(value, &message); err != nil {
				return nil, fmt.Errorf("locale file %s message %s must be a string: %w", entry.Name(), key, err)
			}
			translations[key] = message
		}

		i18n.translations[lang] = translations
		i18n.plurals[lang] = pluralMessages
		i18n.supportedLang = append(i18n.supportedLang, lang)
	}

	return i18n, nil
}

// TPlural returns the CLDR category selected for count, falling back to the
// default language and then the message's other category.
func (i *I18n) TPlural(lang, key string, count int) string {
	i.mu.RLock()
	defer i.mu.RUnlock()
	category := pluralCategory(lang, count)
	if message := i.plurals[lang][key]; message != nil {
		if value := message[category]; value != "" {
			return value
		}
		if value := message["other"]; value != "" {
			return value
		}
	}
	defaultCategory := pluralCategory(i.defaultLang, count)
	if message := i.plurals[i.defaultLang][key]; message != nil {
		if value := message[defaultCategory]; value != "" {
			return value
		}
		if value := message["other"]; value != "" {
			return value
		}
	}
	return key
}

func pluralCategory(lang string, count int) string {
	tag, err := language.Parse(lang)
	if err != nil {
		tag = language.English
	}
	switch plural.Cardinal.MatchPlural(tag, count, 0, 0, 0, 0) {
	case plural.Zero:
		return "zero"
	case plural.One:
		return "one"
	case plural.Two:
		return "two"
	case plural.Few:
		return "few"
	case plural.Many:
		return "many"
	default:
		return "other"
	}
}

// T translates a key for the given language
// Falls back to default language if key not found
func (i *I18n) T(lang, key string) string {
	i.mu.RLock()
	defer i.mu.RUnlock()

	// Try requested language
	if translations, ok := i.translations[lang]; ok {
		if text, ok := translations[key]; ok {
			return text
		}
	}

	// Fall back to default language
	if translations, ok := i.translations[i.defaultLang]; ok {
		if text, ok := translations[key]; ok {
			return text
		}
	}

	// AI.md requirements: return the key itself as the last-resort fallback.
	return key
}

// IsTranslationValue reports whether value is an exact message in the
// requested locale or the configured fallback locale.
func (i *I18n) IsTranslationValue(lang, value string) bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	for _, messages := range []map[string]string{i.translations[lang], i.translations[i.defaultLang]} {
		for _, message := range messages {
			if message == value {
				return true
			}
		}
	}
	return false
}

// TranslateFormat translates a key and substitutes named {token} placeholders
// with the supplied values.
// AI.md requirements: interpolation is LITERAL string replacement — a translation is
// never used as a fmt format string, so %s/%d verbs and positional {0} tokens
// are not supported by design.
func (i *I18n) TranslateFormat(lang, key string, args map[string]string) string {
	text := i.T(lang, key)
	for name, value := range args {
		text = strings.ReplaceAll(text, "{"+name+"}", value)
	}
	return text
}

// ParseAcceptLanguage parses the Accept-Language header and returns the best match
// Header format: "en-US,en;q=0.9,es;q=0.8"
func (i *I18n) ParseAcceptLanguage(header string) string {
	if header == "" {
		return i.defaultLang
	}

	// Split by comma
	languages := strings.Split(header, ",")
	bestMatch := i.defaultLang
	highestQ := 0.0

	for _, lang := range languages {
		// Parse language and quality
		parts := strings.Split(strings.TrimSpace(lang), ";")
		langCode := strings.ToLower(strings.TrimSpace(parts[0]))

		// Extract base language (en-US -> en)
		if idx := strings.Index(langCode, "-"); idx > 0 {
			langCode = langCode[:idx]
		}

		// Parse quality factor (default 1.0)
		q := 1.0
		if len(parts) > 1 {
			if strings.HasPrefix(parts[1], "q=") {
				// A malformed q-value leaves q at its RFC 9110 default of 1.0.
				if _, err := fmt.Sscanf(parts[1], "q=%f", &q); err != nil {
					q = 1.0
				}
			}
		}

		// Check if we support this language
		if i.isSupported(langCode) && q > highestQ {
			bestMatch = langCode
			highestQ = q
		}
	}

	return bestMatch
}

// IsSupported returns true if the language code is supported.
func (i *I18n) IsSupported(lang string) bool {
	return i.isSupported(lang)
}

// isSupported checks if a language is supported. Callers must not already hold
// i.mu — this takes the read lock itself.
func (i *I18n) isSupported(lang string) bool {
	i.mu.RLock()
	defer i.mu.RUnlock()

	_, ok := i.translations[lang]
	return ok
}

// GetSupportedLanguages returns list of supported language codes.
func (i *I18n) GetSupportedLanguages() []string {
	i.mu.RLock()
	defer i.mu.RUnlock()

	langs := make([]string, len(i.supportedLang))
	copy(langs, i.supportedLang)
	return langs
}

// GetLanguageInfos returns metadata for all supported languages, sorted by code.
// Reads meta.name, meta.native_name, and meta.direction from each locale file.
func (i *I18n) GetLanguageInfos() []util.LanguageInfo {
	i.mu.RLock()
	defer i.mu.RUnlock()

	infos := make([]util.LanguageInfo, 0, len(i.supportedLang))
	for _, code := range i.supportedLang {
		t := i.translations[code]
		info := util.LanguageInfo{
			Code:       code,
			Name:       t["meta.name"],
			NativeName: t["meta.native_name"],
			Direction:  t["meta.direction"],
		}
		if info.Name == "" {
			info.Name = code
		}
		if info.NativeName == "" {
			info.NativeName = code
		}
		if info.Direction == "" {
			info.Direction = "ltr"
		}
		infos = append(infos, info)
	}
	return infos
}

// GetDefaultLanguage returns the default language code.
func (i *I18n) GetDefaultLanguage() string {
	return i.defaultLang
}

// Global i18n instance for access outside per-request handlers (services,
// scheduler tasks) that have no gin.Context to read the "i18n"/"lang" keys
// from. Mirrors config.SetGlobalConfig/GetGlobalConfig and
// database.SetGlobalDualDB/GetGlobalDualDB.
var globalI18n *I18n

// SetGlobalI18n sets the global i18n instance.
func SetGlobalI18n(i *I18n) {
	globalI18n = i
}

// GetGlobalI18n returns the global i18n instance, or nil if it has not been
// initialized yet (e.g. in unit tests that construct services directly).
// Callers must fall back to a hardcoded default when nil.
func GetGlobalI18n() *I18n {
	return globalI18n
}
