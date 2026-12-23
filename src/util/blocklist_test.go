package util

import (
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

// TestIsUsernameBlocked tests the username blocklist per AI.md requirements
func TestIsUsernameBlocked(t *testing.T) {
	tests := []struct {
		name        string
		email       string
		wantBlocked bool
	}{
		// Exact matches from blocklist
		{"admin", "admin@example.com", true},
		{"root", "root@example.com", true},
		{"system", "system@example.com", true},
		{"moderator", "moderator@example.com", true},
		{"healthz_route", "healthz@example.com", true},
		{"metrics_route", "metrics@example.com", true},
		{"swagger_route", "swagger@example.com", true},
		{"official", "official@example.com", true},
		{"verified", "verified@example.com", true},

		// Critical terms as substrings (should be blocked per AI.md requirements)
		{"contains_admin", "myadmin@example.com", true},
		{"contains_admin_middle", "myadminuser@example.com", true},
		{"contains_root", "rootuser@example.com", true},
		{"contains_root_end", "userroot@example.com", true},
		{"contains_system", "mysystem@example.com", true},
		{"contains_mod", "mymod@example.com", true},
		{"contains_official", "unofficialname@example.com", true},
		{"contains_verified", "verifieduser@example.com", true},

		// Variations with simple suffixes (should be blocked)
		{"test_with_numbers", "test123@example.com", true},
		{"user_with_underscore", "user_1@example.com", true},
		{"guest_with_hyphen", "guest-1@example.com", true},
		{"api_with_numbers", "api123@example.com", true},

		// Complex suffixes (should NOT be blocked)
		{"testing", "testing@example.com", false},
		{"username", "username@example.com", false},

		// Valid usernames (not on blocklist)
		{"valid_john", "john@example.com", false},
		{"valid_jane", "jane@example.com", false},
		{"valid_player", "player@example.com", false},
		{"valid_gamer", "gamer@example.com", false},

		// Edge cases
		{"empty_username", "@example.com", true},
		{"no_at_sign", "username", true},

		// Case insensitivity
		{"admin_uppercase", "ADMIN@example.com", true},
		{"admin_mixed", "AdMiN@example.com", true},

		// Project-specific
		{"wthr", "wthr@example.com", true},
		{"webappsgo", "webappsgo@example.com", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsUsernameBlocked(tt.email)
			if got != tt.wantBlocked {
				t.Errorf("IsUsernameBlocked(%q) = %v, want %v", tt.email, got, tt.wantBlocked)
			}
		})
	}
}

// TestBlocklistSize verifies the blocklist has entries
func TestBlocklistSize(t *testing.T) {
	size := GetBlocklistSize()
	if size == 0 {
		t.Error("UsernameBlocklist should not be empty")
	}
	if size < 100 {
		t.Errorf("UsernameBlocklist size = %d, expected at least 100 entries per AI.md requirements", size)
	}
	t.Logf("Blocklist contains %d entries", size)
}

func TestValidateUsernameWithExtra(t *testing.T) {
	for _, username := range []string{"custom-name", "foo"} {
		if err := ValidateUsernameWithExtra(username, []string{" @Custom-Name ", "Ｆｏｏ", "custom-name"}); err == nil {
			t.Errorf("ValidateUsernameWithExtra(%q) accepted a normalized custom blocklist entry", username)
		}
	}
	if err := ValidateUsernameWithExtra("ordinary-user", []string{"custom-name"}); err != nil {
		t.Errorf("ValidateUsernameWithExtra(ordinary-user) = %v, want nil", err)
	}
	if err := ValidateUsernameWithExtra("admin", nil); err == nil {
		t.Error("built-in username blocklist was not applied")
	}
}

func TestNormalizeUsernameBlocklistExtra(t *testing.T) {
	got := NormalizeUsernameBlocklistExtra([]string{" @Custom ", "custom", "  ", "Ｆｏｏ"})
	want := []string{"custom", "foo"}
	if len(got) != len(want) {
		t.Fatalf("normalized list = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("normalized list = %#v, want %#v", got, want)
			break
		}
	}
}

func TestValidateUsernameUsesConfiguredExtra(t *testing.T) {
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{UsernameBlocklistExtra: []string{"custom-name"}}})
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	if err := ValidateUsername("custom-name"); err == nil {
		t.Fatal("ValidateUsername accepted a configured extra blocklist entry")
	}
}
