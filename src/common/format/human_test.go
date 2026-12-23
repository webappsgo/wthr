package format

import (
	"testing"
	"time"
)

func TestNumberAndCountUseLocaleSeparators(t *testing.T) {
	if got, want := Number(1234.56, "de", 2), "1.234,56"; got != want {
		t.Errorf("Number() = %q, want %q", got, want)
	}
	if got, want := Count(12847, "en"), "12,847"; got != want {
		t.Errorf("Count() = %q, want %q", got, want)
	}
}

func TestDurationUsesTranslatedLargestUnits(t *testing.T) {
	for _, tc := range []struct {
		value any
		lang  string
		want  string
	}{
		{time.Second, "en", "1 second"},
		{45 * time.Second, "en", "45 seconds"},
		{2*time.Hour + 5*time.Minute, "en", "2 hours 5 minutes"},
		{"2h5m", "en", "2 hours 5 minutes"},
		{time.Minute, "de", "1 Minute"},
		{0, "en", "0 seconds"},
	} {
		if got := Duration(tc.value, tc.lang); got != tc.want {
			t.Errorf("Duration(%v, %q) = %q, want %q", tc.value, tc.lang, got, tc.want)
		}
	}
}

func TestSizeUsesBinaryUnitsAndTranslatedNames(t *testing.T) {
	for _, tc := range []struct {
		bytes int64
		lang  string
		want  string
	}{
		{1, "en", "1 byte"},
		{512, "en", "512 bytes"},
		{2560, "en", "2.5 kilobytes"},
		{1 << 30, "en", "1 gigabyte"},
	} {
		if got := Size(tc.bytes, tc.lang); got != tc.want {
			t.Errorf("Size(%d, %q) = %q, want %q", tc.bytes, tc.lang, got, tc.want)
		}
	}
}

func TestPercentUsesArabicDigitsAndSymbol(t *testing.T) {
	if got, want := Percent(45.5, "ar", 1), "٤٥٫٥٪\u061c"; got != want {
		t.Errorf("Percent() = %q, want %q", got, want)
	}
}
