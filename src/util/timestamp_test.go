package util_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

type timestampMessages map[string]string

func (messages timestampMessages) T(lang, key string) string {
	if value := messages[lang+"/"+key]; value != "" {
		return value
	}
	return key
}

func TestFormatTimeInZoneUsesLocaleDateTimeAndDigits(t *testing.T) {
	messages := timestampMessages{
		"ar/format.date":     "02/01/2006",
		"ar/format.time":     "3:04 PM",
		"ar/format.datetime": "02/01/2006 في 3:04 PM",
		"ar/format.am":       "ص",
		"ar/format.pm":       "م",
		"ar/format.digits":   "٠١٢٣٤٥٦٧٨٩",
	}
	value := time.Date(2024, time.January, 2, 14, 30, 0, 0, time.UTC)
	got := util.FormatTimeInZone(value, "ar", time.UTC, "datetime", "", "12h", messages)
	if want := "٠٢/٠١/٢٠٢٤ في ٢:٣٠ م"; got != want {
		t.Fatalf("FormatTimeInZone() = %q, want %q", got, want)
	}
}

func TestFormatTimestampUsesRequestTimezoneAndPreferences(t *testing.T) {
	request := httptest.NewRequest("GET", "http://example.test/", nil)
	user := &model.User{Role: "user", Timezone: "Asia/Tokyo", DateFormat: "DD/MM/YYYY", TimeFormat: "24h"}
	request = request.WithContext(reqctx.SetValue(request.Context(), "user", user))
	request = request.WithContext(reqctx.SetValue(request.Context(), "lang", "de"))
	request = request.WithContext(reqctx.SetValue(request.Context(), "i18n", timestampMessages{
		"de/format.date":     "02.01.2006",
		"de/format.time":     "15:04",
		"de/format.datetime": "02.01.2006 um 15:04",
	}))
	value := time.Date(2024, time.January, 1, 15, 0, 0, 0, time.UTC)
	if got, want := util.FormatTimestamp(request, value, "datetime"), "02/01/2024 um 00:00"; got != want {
		t.Fatalf("FormatTimestamp() = %q, want %q", got, want)
	}
}

func TestFormatTimestampForcesUTCForOnionRequest(t *testing.T) {
	const activeAddress = "abcdefghij234567.onion"
	util.SetTorAddressProvider(func() (string, bool) { return activeAddress, true })
	t.Cleanup(func() { util.SetTorAddressProvider(nil) })
	request := httptest.NewRequest("GET", "http://"+activeAddress+"/", nil)
	user := &model.User{Role: "user", Timezone: "Asia/Tokyo"}
	request = request.WithContext(reqctx.SetValue(request.Context(), "user", user))
	value := time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)
	if got, want := util.FormatTimestamp(request, value, "datetime-zone"), "01/01/2024 at 12:00 AM UTC"; got != want {
		t.Fatalf("FormatTimestamp() = %q, want %q", got, want)
	}
}

func TestFormatTimestampUsesServerTimezoneByDefault(t *testing.T) {
	t.Setenv("TZ", "America/Los_Angeles")
	request := httptest.NewRequest("GET", "http://example.test/", nil)
	value := time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)
	if got, want := util.FormatTimestamp(request, value, "datetime-zone"), "12/31/2023 at 4:00 PM PST"; got != want {
		t.Fatalf("FormatTimestamp() = %q, want %q", got, want)
	}
}

func TestFormatTimestampIgnoresAdminTimezone(t *testing.T) {
	request := httptest.NewRequest("GET", "http://example.test/", nil)
	admin := &model.User{Role: "admin", Timezone: "Asia/Tokyo"}
	request = request.WithContext(reqctx.SetValue(request.Context(), "user", admin))
	t.Setenv("TZ", "UTC")
	value := time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)
	if got, want := util.FormatTimestamp(request, value, "datetime-zone"), "01/01/2024 at 12:00 AM UTC"; got != want {
		t.Fatalf("FormatTimestamp() = %q, want %q", got, want)
	}
}

func TestFormatTimestampValueParsesStringsAndHidesInvalidValues(t *testing.T) {
	request := httptest.NewRequest("GET", "http://example.test/", nil)
	t.Setenv("TZ", "UTC")
	value := "2024-01-02T14:30:00Z"
	if got, want := util.FormatTimestampValue(request, value, "datetime"), "01/02/2024 at 2:30 PM"; got != want {
		t.Fatalf("FormatTimestampValue() = %q, want %q", got, want)
	}
	if got := util.FormatTimestampValue(request, "not a timestamp", "datetime"); got != "" {
		t.Fatalf("FormatTimestampValue() for unknown text = %q", got)
	}
	if got := util.FormatTimestampValue(request, nil, "datetime"); got != "" {
		t.Fatalf("FormatTimestampValue() for nil = %q", got)
	}
}
