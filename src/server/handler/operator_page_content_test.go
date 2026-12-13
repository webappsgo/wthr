package handler

import (
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestRelevelOperatorHeadingsPreservesOrderAndAvoidsSkippedLevels(t *testing.T) {
	got, err := relevelOperatorHeadings([]byte("<h1>Policy</h1><h3>Scope</h3><h6>Details</h6>"))
	if err != nil {
		t.Fatalf("relevelOperatorHeadings() error: %v", err)
	}
	output := string(got)
	for _, heading := range []string{"<h3>Policy</h3>", "<h4>Scope</h4>", "<h5>Details</h5>"} {
		if !strings.Contains(output, heading) {
			t.Errorf("releveled fragment %q does not contain %q", output, heading)
		}
	}
}

func TestRenderOperatorPageContentRelevelsAndSanitizesDocumentMarkup(t *testing.T) {
	got := string(renderOperatorPageContent(config.OperatorPageContentConfig{
		Format: "html",
		Body:   "<h1>Privacy details</h1><table><tbody><tr><td>Retention</td></tr></tbody></table><script>alert(1)</script>",
	}, nil))
	if !strings.Contains(got, "<h3>Privacy details</h3>") || !strings.Contains(got, "<table>") {
		t.Fatalf("rendered operator page content = %q, want relevelled heading and retained table", got)
	}
	if strings.Contains(got, "<script") || strings.Contains(got, "alert(1)") {
		t.Fatalf("rendered operator page content contains executable script: %q", got)
	}
}
