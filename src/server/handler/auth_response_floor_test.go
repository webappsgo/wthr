package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAuthResponseFloorPadsFastResponse(t *testing.T) {
	destination := httptest.NewRecorder()
	started := time.Now()
	w, finish := NewAuthResponseFloor(destination)
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte("invalid credentials"))
	finish()
	if elapsed := time.Since(started); elapsed < authResponseFloor {
		t.Fatalf("response floor elapsed %s, want at least %s", elapsed, authResponseFloor)
	}
	if destination.Code != http.StatusUnauthorized || destination.Body.String() != "invalid credentials" {
		t.Fatalf("flushed response = (%d, %q), want original status and body", destination.Code, destination.Body.String())
	}
}
