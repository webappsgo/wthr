package cluster

import (
	"context"
	"strings"
	"testing"
)

func TestNormalizeJoinHostname(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
		valid bool
	}{
		{input: " Node.Example.Test. ", want: "node.example.test", valid: true},
		{input: "node-1", want: "node-1", valid: true},
		{input: "", valid: false},
		{input: "127.0.0.1", valid: false},
		{input: "node.example.test:443", valid: false},
		{input: "-node.example.test", valid: false},
		{input: "node-.example.test", valid: false},
		{input: "node..example.test", valid: false},
		{input: strings.Repeat("a", 64) + ".example.test", valid: false},
	} {
		t.Run(test.input, func(t *testing.T) {
			got, err := NormalizeJoinHostname(test.input)
			if (err == nil) != test.valid {
				t.Fatalf("NormalizeJoinHostname(%q) error = %v, valid=%t", test.input, err, test.valid)
			}
			if test.valid && got != test.want {
				t.Fatalf("NormalizeJoinHostname(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestNodeIdentityDefaultsAndValidation(t *testing.T) {
	if got := DefaultNodeID("Node-1.Example.Test."); got != "node-1" {
		t.Fatalf("DefaultNodeID() = %q, want node-1", got)
	}
	if got := DefaultNodeID("invalid_label.example.test"); !IsValidNodeID(got) || !strings.HasPrefix(got, "node-") {
		t.Fatalf("DefaultNodeID() generated invalid fallback %q", got)
	}
	if got := DefaultNodePublicURL(" node.example.test "); got != "https://node.example.test" {
		t.Fatalf("DefaultNodePublicURL() = %q", got)
	}
	if got := DefaultNodePublicURL(" "); got != "" {
		t.Fatalf("DefaultNodePublicURL(empty) = %q, want empty", got)
	}
	for _, test := range []struct {
		value string
		valid bool
	}{
		{value: "node", valid: true},
		{value: "node-1", valid: true},
		{value: "1node", valid: true},
		{value: "Node", valid: false},
		{value: "-node", valid: false},
		{value: "node-", valid: false},
		{value: "two words", valid: false},
		{value: strings.Repeat("a", 64), valid: false},
	} {
		if got := IsValidNodeID(test.value); got != test.valid {
			t.Errorf("IsValidNodeID(%q) = %t, want %t", test.value, got, test.valid)
		}
	}
}

func TestPublicNodeURLRejectsUnsafeOrigins(t *testing.T) {
	for _, raw := range []string{
		"http://node.example.test",
		"https://user@node.example.test",
		"https://node.example.test/path",
		"https://node.example.test?query=1",
		"https://node.example.test#fragment",
		"https://node.example.test:8443",
		"https://127.0.0.1",
		"https://localhost",
		"https://node.local",
	} {
		t.Run(raw, func(t *testing.T) {
			if err := ValidateNodePublicURL(context.Background(), raw); err == nil {
				t.Fatalf("ValidateNodePublicURL(%q) accepted an unsafe origin", raw)
			}
			if err := ValidateNodePublicURLForJoin(context.Background(), raw); err == nil {
				t.Fatalf("ValidateNodePublicURLForJoin(%q) accepted an unsafe origin", raw)
			}
		})
	}
	if err := ValidateNodePublicURLForJoin(context.Background(), "https://node.example.test:443/path"); err == nil {
		t.Fatal("URL with a path passed enrollment validation")
	}
}
