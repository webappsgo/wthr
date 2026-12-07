package config

import (
	"net/url"
	"testing"
)

func TestIsValidPublicOrigin(t *testing.T) {
	production := &AppConfig{}
	production.Server.Mode = "production"
	development := &AppConfig{}
	development.Server.Mode = "development"
	userinfoOrigin := (&url.URL{Scheme: "https", User: url.UserPassword("user", "pass"), Host: "weather.example.com"}).String()
	tests := []struct {
		name  string
		value string
		cfg   *AppConfig
		want  bool
	}{
		{name: "public HTTPS hostname", value: "https://weather.example.com", cfg: production, want: true},
		{name: "public HTTP hostname", value: "http://weather.example.com", cfg: production},
		{name: "public HTTP IP", value: "http://8.8.8.8", cfg: production},
		{name: "private HTTP IP", value: "http://192.168.1.20:8080", cfg: production, want: true},
		{name: "loopback HTTP IP", value: "http://127.0.0.1:8080", cfg: production, want: true},
		{name: "onion HTTP hostname", value: "http://service.onion", cfg: production, want: true},
		{name: "development hostname still requires HTTPS", value: "http://weather.test", cfg: development},
		{name: "development HTTPS hostname", value: "https://weather.test", cfg: development, want: true},
		{name: "production development TLD", value: "https://weather.test", cfg: production},
		{name: "path is forbidden", value: "https://weather.example.com/", cfg: production},
		{name: "query is forbidden", value: "https://weather.example.com?x=1", cfg: production},
		{name: "userinfo is forbidden", value: userinfoOrigin, cfg: production},
		{name: "unsupported scheme", value: "ftp://weather.example.com", cfg: production},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := IsValidPublicOrigin(test.value, test.cfg); got != test.want {
				t.Fatalf("IsValidPublicOrigin(%q) = %v, want %v", test.value, got, test.want)
			}
		})
	}
}

func TestValidateServerPublicOriginTreatsInvalidValueAsUnset(t *testing.T) {
	cfg := &AppConfig{}
	cfg.Server.PublicOrigin = "http://weather.example.com"
	validateServerPublicOrigin(cfg)
	if cfg.Server.PublicOrigin != "" {
		t.Fatalf("invalid public origin = %q, want unset", cfg.Server.PublicOrigin)
	}
}
