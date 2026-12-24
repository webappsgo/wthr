package urlutil

import (
	"net/url"
	"testing"
)

func TestBuildAPIURLEncodesPathAndQueryParameters(t *testing.T) {
	got := BuildAPIURL("https://example.test/base/", "/api/{api_version}/users/{username}/pastes", map[string]string{
		"api_version": "v2", "username": "alice/bob?x",
	}, map[string]string{"q": "rain & snow", "limit": "10"})
	want := "https://example.test/base/api/v2/users/alice%2Fbob%3Fx/pastes?limit=10&q=rain+%26+snow"
	if got != want {
		t.Fatalf("BuildAPIURL() = %q, want %q", got, want)
	}
}

func TestBuildAPIURLRejectsInvalidBaseURL(t *testing.T) {
	if got := BuildAPIURL(":", "/api", nil, nil); got != "" {
		t.Fatalf("BuildAPIURL() = %q, want empty string", got)
	}
}

func TestBuildQueryString(t *testing.T) {
	got := BuildQueryString(map[string]string{"b": "two words", "a": "x&y"})
	values, err := url.ParseQuery(got)
	if err != nil || values.Get("a") != "x&y" || values.Get("b") != "two words" {
		t.Fatalf("BuildQueryString() = %q, parsed values %v, err %v", got, values, err)
	}
}
