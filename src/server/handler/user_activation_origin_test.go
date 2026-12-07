package handler

import (
	"net/http"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/util"
)

func TestDirectActivationOrigin(t *testing.T) {
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	util.SetLearnedURLHosts(nil)
	t.Cleanup(func() { util.SetLearnedURLHosts(nil) })
	tests := []struct {
		name        string
		public      string
		domain      string
		port        interface{}
		ssl         bool
		requestHost string
		want        string
		wantErr     bool
	}{
		{name: "configured public origin", public: "https://accounts.example.com", domain: "wrong.example.com", want: "https://accounts.example.com"},
		{name: "domain with HTTP default", domain: "weather.example.com", want: "http://weather.example.com"},
		{name: "domain with HTTPS listener", domain: "weather.example.com", port: 443, want: "https://weather.example.com"},
		{name: "overlay domain uses HTTP", domain: "weather.onion", ssl: true, want: "http://weather.onion"},
		{name: "request host is ignored", domain: "weather.example.com", requestHost: "attacker.example", want: "http://weather.example.com"},
		{name: "missing origin", requestHost: "weather.example.test", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("DOMAIN", test.domain)
			cfg := &config.AppConfig{}
			cfg.Server.PublicOrigin = test.public
			cfg.Server.Port = test.port
			cfg.Server.SSL.Enabled = test.ssl
			config.SetGlobalConfig(cfg)
			var request *http.Request
			if test.requestHost != "" {
				request = &http.Request{Header: make(http.Header), Host: test.requestHost}
			}

			got, err := directActivationOrigin(request)
			if test.wantErr {
				if err == nil {
					t.Fatalf("directActivationOrigin() = %q, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("directActivationOrigin() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("directActivationOrigin() = %q, want %q", got, test.want)
			}
		})
	}
}
