package util

import (
	"net/http"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/server/reqctx"
)

const defaultTimestampTimezone = "America/New_York"

type timestampTranslator interface {
	T(lang, key string) string
}

// FormatTimestamp formats a user-facing date, time, datetime, or zone label
// using request language and display preferences. API and log timestamps are
// intentionally formatted by their own UTC serializers.
func FormatTimestamp(r *http.Request, value time.Time, kind string) string {
	lang := requestTimestampLanguage(r)
	zone := ResolveTimestampLocation(r)
	translator := requestTimestampTranslator(r)
	dateFormat, timeFormat := timestampPreferences(r)
	return FormatTimeInZone(value, lang, zone, kind, dateFormat, timeFormat, translator)
}

// FormatTimestampValue formats a template timestamp supplied as a time.Time or
// a supported timestamp string, preserving unknown strings for non-date data.
func FormatTimestampValue(r *http.Request, value interface{}, kind string) string {
	switch timestamp := value.(type) {
	case time.Time:
		return FormatTimestamp(r, timestamp, kind)
	case *time.Time:
		if timestamp != nil {
			return FormatTimestamp(r, *timestamp, kind)
		}
		return ""
	case *string:
		if timestamp != nil {
			return FormatTimestampValue(r, *timestamp, kind)
		}
		return ""
	case string:
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05 MST", "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02", "15:04:05", "15:04"} {
			var parsed time.Time
			var err error
			if layout != time.RFC3339Nano && layout != time.RFC3339 && layout != "2006-01-02 15:04:05 MST" {
				parsed, err = time.ParseInLocation(layout, strings.TrimSpace(timestamp), ResolveTimestampLocation(r))
			} else {
				parsed, err = time.Parse(layout, strings.TrimSpace(timestamp))
			}
			if err == nil {
				return FormatTimestamp(r, parsed, kind)
			}
		}
		return ""
	default:
		return ""
	}
}

// ResolveTimestampLocation selects an explicit IANA location for a request.
// Onion requests always use UTC; regular users may use their saved timezone;
// other requests use TZ or the documented server default.
func ResolveTimestampLocation(r *http.Request) *time.Location {
	if isActiveTorTimestampRequest(r) {
		return time.UTC
	}
	if r != nil {
		if user, ok := reqctx.GetValue(r.Context(), "user"); ok && !isAdminUser(user) {
			if timezone := stringField(user, "Timezone"); timezone != "" && !strings.EqualFold(timezone, "auto") {
				if location, err := time.LoadLocation(timezone); err == nil {
					return location
				}
			}
		}
	}
	zone := strings.TrimSpace(os.Getenv("TZ"))
	if zone == "" {
		zone = defaultTimestampTimezone
	}
	if location, err := time.LoadLocation(zone); err == nil {
		return location
	}
	return mustLoadTimestampLocation(defaultTimestampTimezone)
}

func isActiveTorTimestampRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	activeAddress, _, active := normalizeURLHost(ActiveTorAddress())
	if !active || activeAddress == "" {
		return false
	}
	requestHost, _, requestHostValid := normalizeURLHost(r.Host)
	if requestHostValid && requestHost == activeAddress {
		return true
	}
	resolvedHost, _, resolvedHostValid := normalizeURLHost(TrustedGetHostFromRequest(r))
	return resolvedHostValid && resolvedHost == activeAddress
}

// FormatTimeInZone formats a timestamp without consulting request or host
// globals. The caller supplies the location resolved for the current request.
func FormatTimeInZone(value time.Time, lang string, zone *time.Location, kind, dateFormat, timeFormat string, translator timestampTranslator) string {
	if zone == nil {
		zone = time.UTC
	}
	if strings.TrimSpace(lang) == "" {
		lang = "en"
	}
	dateLayout := localeLayout(translator, lang, "format.date", "01/02/2006")
	timeLayout := localeLayout(translator, lang, "format.time", "3:04 PM")
	datetimeLayout := localeLayout(translator, lang, "format.datetime", "01/02/2006 at 3:04 PM")
	dateLayout = preferredDateLayout(dateFormat, dateLayout)
	timeLayout = preferredTimeLayout(timeFormat, timeLayout, lang)
	if kind == "zone" {
		return value.In(zone).Format("MST")
	}
	layout := dateLayout
	switch kind {
	case "time":
		layout = timeLayout
	case "datetime", "datetime-zone":
		layout = replaceDateTimeLayouts(datetimeLayout, localeLayout(translator, lang, "format.date", "01/02/2006"), localeLayout(translator, lang, "format.time", "3:04 PM"), dateLayout, timeLayout)
	case "date", "":
	default:
		layout = kind
	}
	formatted := value.In(zone).Format(layout)
	formatted = replaceDayPeriods(formatted, translator, lang)
	formatted = replaceLocaleDigits(formatted, localeLayout(translator, lang, "format.digits", ""))
	if kind == "datetime-zone" {
		formatted += " " + value.In(zone).Format("MST")
	}
	return formatted
}

func localeLayout(translator timestampTranslator, lang, key, fallback string) string {
	if translator == nil {
		return fallback
	}
	value := translator.T(lang, key)
	if value == "" || value == key {
		return fallback
	}
	return value
}

func preferredDateLayout(preference, fallback string) string {
	switch strings.ToUpper(strings.TrimSpace(preference)) {
	case "YYYY-MM-DD":
		return "2006-01-02"
	case "MM/DD/YYYY":
		return "01/02/2006"
	case "DD/MM/YYYY":
		return "02/01/2006"
	default:
		return fallback
	}
}

func preferredTimeLayout(preference, fallback, lang string) string {
	switch strings.ToLower(strings.TrimSpace(preference)) {
	case "24h":
		return timeLayout24Hour(fallback)
	case "12h":
		return timeLayout12Hour(fallback, lang)
	default:
		return fallback
	}
}

func timeLayout24Hour(layout string) string {
	layout = strings.ReplaceAll(layout, "3:04:05 PM", "15:04:05")
	layout = strings.ReplaceAll(layout, "3:04 PM", "15:04")
	layout = strings.ReplaceAll(layout, "3:04:05 pm", "15:04:05")
	layout = strings.ReplaceAll(layout, "3:04 pm", "15:04")
	return layout
}

func timeLayout12Hour(layout, lang string) string {
	if strings.Contains(layout, "PM") || strings.Contains(layout, "pm") {
		return layout
	}
	periodAfter := "3:04 PM"
	if strings.HasPrefix(strings.ToLower(lang), "zh") || strings.HasPrefix(strings.ToLower(lang), "ja") {
		periodAfter = "PM 3:04"
	}
	periodAfterSeconds := strings.Replace(periodAfter, "3:04", "3:04:05", 1)
	layout = strings.ReplaceAll(layout, "15:04:05", periodAfterSeconds)
	layout = strings.ReplaceAll(layout, "15:04", periodAfter)
	return layout
}

func replaceDateTimeLayouts(datetimeLayout, oldDate, oldTime, newDate, newTime string) string {
	if strings.Contains(datetimeLayout, oldDate) && strings.Contains(datetimeLayout, oldTime) {
		return strings.ReplaceAll(strings.ReplaceAll(datetimeLayout, oldDate, newDate), oldTime, newTime)
	}
	return newDate + " " + newTime
}

func replaceDayPeriods(value string, translator timestampTranslator, lang string) string {
	am := localeLayout(translator, lang, "format.am", "AM")
	pm := localeLayout(translator, lang, "format.pm", "PM")
	value = strings.ReplaceAll(value, "AM", am)
	value = strings.ReplaceAll(value, "PM", pm)
	return value
}

func replaceLocaleDigits(value, digits string) string {
	runes := []rune(digits)
	if len(runes) != 10 {
		return value
	}
	var result strings.Builder
	result.Grow(len(value))
	for _, character := range value {
		if character >= '0' && character <= '9' {
			result.WriteRune(runes[character-'0'])
		} else {
			result.WriteRune(character)
		}
	}
	return result.String()
}

func requestTimestampLanguage(r *http.Request) string {
	if r == nil {
		return "en"
	}
	if value, ok := reqctx.GetValue(r.Context(), "lang"); ok {
		if lang, ok := value.(string); ok && strings.TrimSpace(lang) != "" {
			return lang
		}
	}
	return "en"
}

func requestTimestampTranslator(r *http.Request) timestampTranslator {
	if r == nil {
		return nil
	}
	if value, ok := reqctx.GetValue(r.Context(), "i18n"); ok {
		translator, _ := value.(timestampTranslator)
		return translator
	}
	return nil
}

func timestampPreferences(r *http.Request) (string, string) {
	if r == nil {
		return "", ""
	}
	if user, ok := reqctx.GetValue(r.Context(), "user"); ok {
		return stringField(user, "DateFormat"), stringField(user, "TimeFormat")
	}
	return "", ""
}

func isAdminUser(user interface{}) bool {
	role := strings.ToLower(strings.TrimSpace(stringField(user, "Role")))
	return role == "admin" || role == "administrator"
}

func stringField(value interface{}, name string) string {
	reflected := reflect.ValueOf(value)
	for reflected.IsValid() && (reflected.Kind() == reflect.Pointer || reflected.Kind() == reflect.Interface) {
		if reflected.IsNil() {
			return ""
		}
		reflected = reflected.Elem()
	}
	if !reflected.IsValid() || reflected.Kind() != reflect.Struct {
		return ""
	}
	field := reflected.FieldByName(name)
	if field.IsValid() && field.Kind() == reflect.String && field.CanInterface() {
		return strings.TrimSpace(field.String())
	}
	return ""
}

func mustLoadTimestampLocation(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return location
}
