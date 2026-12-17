package handler

import (
	"encoding/json"
	"testing"
)

func decodeAdminAPIData(t *testing.T, body []byte, target any) {
	t.Helper()
	var envelope struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode API envelope: %v", err)
	}
	if !envelope.OK || len(envelope.Data) == 0 {
		t.Fatalf("response is not a successful API envelope: %s", body)
	}
	if err := json.Unmarshal(envelope.Data, target); err != nil {
		t.Fatalf("decode API data: %v", err)
	}
}
