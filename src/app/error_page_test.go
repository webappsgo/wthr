package app

import (
	"net/http"
	"testing"
)

func TestErrorPageTemplateDataIncludesRequiredFields(t *testing.T) {
	input := map[string]interface{}{"error": "The requested page was not found."}
	got := errorPageTemplateData(http.StatusNotFound, input)
	if got["StatusCode"] != http.StatusNotFound {
		t.Fatalf("StatusCode = %#v, want %d", got["StatusCode"], http.StatusNotFound)
	}
	if got["StatusText"] != http.StatusText(http.StatusNotFound) {
		t.Fatalf("StatusText = %#v, want %q", got["StatusText"], http.StatusText(http.StatusNotFound))
	}
	if got["Message"] != input["error"] {
		t.Fatalf("Message = %#v, want %q", got["Message"], input["error"])
	}
	if _, exists := input["StatusCode"]; exists {
		t.Fatal("error page data helper mutated its input")
	}
}
