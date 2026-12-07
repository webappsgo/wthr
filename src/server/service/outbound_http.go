package service

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

var outboundTorService atomic.Pointer[TorService]

// ConfigureOutboundTorService publishes the active app-owned Tor client to
// server services that fetch fixed, application-selected remote endpoints.
func ConfigureOutboundTorService(tor *TorService) {
	outboundTorService.Store(tor)
}

// NewOutboundHTTPClient applies Tor policy to application-owned destinations.
// Caller-supplied URL fetchers must keep their own clearnet safety policy.
func NewOutboundHTTPClient(ctx context.Context, timeout time.Duration) *http.Client {
	return outboundHTTPClient(ctx, timeout, nil)
}

// NewOutboundHTTPClientWithFallback preserves an app-owned transport's TLS and
// redirect rules while applying the current server Tor routing policy.
func NewOutboundHTTPClientWithFallback(ctx context.Context, timeout time.Duration, fallback *http.Client) *http.Client {
	return outboundHTTPClient(ctx, timeout, fallback)
}

func outboundDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	tor := outboundTorService.Load()
	if tor != nil {
		preference := outboundUserPreference(ctx)
		if dial, enabled := tor.outboundDialer(preference); enabled {
			return dial(ctx, network, address)
		}
	}
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func outboundUserPreference(ctx context.Context) *bool {
	if value, exists := reqctx.GetValue(ctx, "tor_user_preference"); exists {
		preference, _ := value.(*bool)
		return preference
	}
	return nil
}

// ContextForUserOutboundRequest adds the nullable Tor preference for work the
// application performs on behalf of a specific user, such as scheduled alerts.
func ContextForUserOutboundRequest(ctx context.Context, store *database.Store, userID int64) context.Context {
	var preference *bool
	if userID > 0 {
		var value sql.NullBool
		if err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect,
			`SELECT use_tor_network FROM user_preferences WHERE user_id = ?`, userID).Scan(&value); err == nil && value.Valid {
			preference = &value.Bool
		}
	}
	return reqctx.SetValue(ctx, "tor_user_preference", preference)
}

func outboundHTTPClient(ctx context.Context, timeout time.Duration, fallback *http.Client) *http.Client {
	tor := outboundTorService.Load()
	if tor == nil {
		if fallback != nil {
			return fallback
		}
		return &http.Client{Timeout: timeout}
	}
	var preference *bool
	if value, exists := reqctx.GetValue(ctx, "tor_user_preference"); exists {
		preference, _ = value.(*bool)
	}
	if !tor.ShouldUseTor(preference) {
		if fallback != nil {
			return fallback
		}
		client := tor.GetHTTPClient(false)
		if timeout > 0 {
			client.Timeout = timeout
		}
		return client
	}
	torClient := tor.GetHTTPClient(true)
	if timeout > 0 {
		torClient.Timeout = timeout
	}
	if _, unavailable := torClient.Transport.(unavailableTorTransport); unavailable || fallback == nil {
		return torClient
	}
	client := *fallback
	if timeout > 0 {
		client.Timeout = timeout
	}
	var transport *http.Transport
	if fallbackTransport, ok := fallback.Transport.(*http.Transport); ok {
		transport = fallbackTransport.Clone()
	} else if fallback.Transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	} else {
		return torClient
	}
	torTransport, ok := torClient.Transport.(*http.Transport)
	if !ok {
		return torClient
	}
	transport.Proxy = nil
	transport.DialContext = torTransport.DialContext
	transport.DialTLSContext = nil
	client.Transport = transport
	return &client
}
