package format

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/message"
	"golang.org/x/text/number"

	"github.com/webappsgo/wthr/src/common/i18n"
)

// Number formats a decimal value with the requested locale.
func Number(raw any, lang string, decimals int) string {
	value, ok := numberValue(raw)
	if !ok {
		return fmt.Sprint(raw)
	}
	if decimals < 0 {
		decimals = 0
	}
	if decimals > 8 {
		decimals = 8
	}
	tag, err := language.Parse(lang)
	if err != nil {
		tag = language.English
	}
	return localizeDigits(message.NewPrinter(tag).Sprintf("%.*f", decimals, value), lang)
}

// Percent formats a percentage value with locale-specific decimal separators.
func Percent(value any, lang string, decimals int) string {
	numeric, ok := numberValue(value)
	if !ok {
		return fmt.Sprint(value)
	}
	if decimals < 0 {
		decimals = 0
	}
	if decimals > 8 {
		decimals = 8
	}
	tag, err := language.Parse(lang)
	if err != nil {
		tag = language.English
	}
	formatted := message.NewPrinter(tag).Sprintf("%v", number.Percent(numeric/100, number.MinFractionDigits(decimals), number.MaxFractionDigits(decimals)))
	return localizeDigits(formatted, lang)
}

// Count formats an integer with locale-specific grouping separators.
func Count(raw any, lang string) string {
	value, ok := numberValue(raw)
	if !ok {
		return fmt.Sprint(raw)
	}
	tag, err := language.Parse(lang)
	if err != nil {
		tag = language.English
	}
	return localizeDigits(message.NewPrinter(tag).Sprintf("%.0f", value), lang)
}

func numberValue(raw any) (float64, bool) {
	switch value := raw.(type) {
	case int:
		return float64(value), true
	case int8:
		return float64(value), true
	case int16:
		return float64(value), true
	case int32:
		return float64(value), true
	case int64:
		return float64(value), true
	case uint:
		return float64(value), true
	case uint8:
		return float64(value), true
	case uint16:
		return float64(value), true
	case uint32:
		return float64(value), true
	case uint64:
		return float64(value), true
	case float32:
		return float64(value), true
	case float64:
		return value, true
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func localizeDigits(value, lang string) string {
	translations := i18n.GetGlobalI18n()
	if translations == nil {
		return value
	}
	digits := []rune(translations.T(lang, "format.digits"))
	if len(digits) != 10 {
		return value
	}
	return strings.Map(func(char rune) rune {
		if char >= '0' && char <= '9' {
			return digits[char-'0']
		}
		return char
	}, value)
}

// Duration renders a duration with at most its two largest nonzero units.
func Duration(raw any, lang string) string {
	value, ok := raw.(time.Duration)
	if !ok {
		if seconds, numeric := numberValue(raw); numeric {
			value = time.Duration(seconds * float64(time.Second))
		} else {
			compact, valid := raw.(string)
			if !valid {
				return fmt.Sprint(raw)
			}
			parsed, err := time.ParseDuration(compact)
			if err != nil {
				return compact
			}
			value = parsed
		}
	}
	seconds := int64(value / time.Second)
	if seconds < 0 {
		seconds = -seconds
	}
	units := []struct {
		seconds int64
		key     string
	}{{86400, "duration.days"}, {3600, "duration.hours"}, {60, "duration.minutes"}, {1, "duration.seconds"}}
	parts := make([]string, 0, 2)
	for _, unit := range units {
		count := seconds / unit.seconds
		seconds %= unit.seconds
		if count == 0 && len(parts) > 0 {
			continue
		}
		if count == 0 && unit.seconds != 1 {
			continue
		}
		parts = append(parts, durationPart(lang, unit.key, count))
		if len(parts) == 2 {
			break
		}
	}
	if len(parts) == 0 {
		return durationPart(lang, "duration.seconds", 0)
	}
	return strings.Join(parts, " ")
}

func durationPart(lang, key string, count int64) string {
	unit := fmt.Sprintf("%d", count)
	if translations := i18n.GetGlobalI18n(); translations != nil {
		unit = translations.TPlural(lang, key, int(count))
	}
	return strings.ReplaceAll(unit, "{count}", Count(int(count), lang))
}

// Size renders bytes using binary boundaries and translated full unit names.
func Size(raw any, lang string) string {
	bytes, ok := numberValue(raw)
	if !ok {
		return fmt.Sprint(raw)
	}
	value := bytes
	key := "size.bytes"
	for _, candidate := range []struct {
		base float64
		key  string
	}{{1024, "size.kilobytes"}, {1024 * 1024, "size.megabytes"}, {1024 * 1024 * 1024, "size.gigabytes"}, {1024 * 1024 * 1024 * 1024, "size.terabytes"}} {
		if bytes >= candidate.base {
			value, key = bytes/candidate.base, candidate.key
		}
	}
	decimals := 0
	if math.Mod(value, 1) != 0 {
		decimals = 1
	}
	count := 3
	if value == 1 {
		count = 1
	}
	unit := key
	if translations := i18n.GetGlobalI18n(); translations != nil {
		unit = translations.TPlural(lang, key, int(count))
	}
	unit = strings.TrimSpace(strings.ReplaceAll(unit, "{count}", ""))
	return Number(value, lang, decimals) + " " + unit
}
