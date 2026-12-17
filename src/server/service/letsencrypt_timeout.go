package service

import (
	"context"
	"net/http"
	"sync"
	"time"
)

type renewalDeadlineTransport struct {
	mu       sync.RWMutex
	base     http.RoundTripper
	deadline time.Time
}

func newRenewalDeadlineTransport(base http.RoundTripper) *renewalDeadlineTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &renewalDeadlineTransport{base: base}
}

func (t *renewalDeadlineTransport) begin(timeout time.Duration) time.Time {
	deadline := time.Now().Add(timeout)
	t.mu.Lock()
	t.deadline = deadline
	t.mu.Unlock()
	return deadline
}

func (t *renewalDeadlineTransport) end(deadline time.Time) {
	t.mu.Lock()
	if t.deadline.Equal(deadline) {
		t.deadline = time.Time{}
	}
	t.mu.Unlock()
}

func (t *renewalDeadlineTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.mu.RLock()
	deadline := t.deadline
	t.mu.RUnlock()
	if deadline.IsZero() {
		return t.base.RoundTrip(request)
	}
	ctx, cancel := context.WithDeadline(request.Context(), deadline)
	defer cancel()
	return t.base.RoundTrip(request.Clone(ctx))
}
