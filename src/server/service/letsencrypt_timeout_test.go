package service

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

type renewalBlockingTransport struct {
	started chan struct{}
}

func (t renewalBlockingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	close(t.started)
	<-request.Context().Done()
	return nil, request.Context().Err()
}

func TestRenewalDeadlineTransportBoundsInFlightRequest(t *testing.T) {
	started := make(chan struct{})
	transport := newRenewalDeadlineTransport(renewalBlockingTransport{started: started})
	deadline := transport.begin(25 * time.Millisecond)
	defer transport.end(deadline)

	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://acme.example.test/renew", nil)
	if err != nil {
		t.Fatal(err)
	}
	startedAt := time.Now()
	_, err = transport.RoundTrip(request)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RoundTrip error = %v, want context deadline exceeded", err)
	}
	if elapsed := time.Since(startedAt); elapsed > 250*time.Millisecond {
		t.Fatalf("RoundTrip took %s, expected the active renewal deadline to bound it", elapsed)
	}
}
