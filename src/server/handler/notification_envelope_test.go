package handler

import (
	"encoding/json"
	"testing"
)

func decodeNotificationResponseData(t *testing.T, body []byte, target any) {
	t.Helper()

	var response struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		t.Fatalf("decode notification response envelope: %v (body=%s)", err, body)
	}
	if !response.OK || len(response.Data) == 0 || string(response.Data) == "null" {
		t.Fatalf("notification response has no success data: %s", body)
	}
	if err := json.Unmarshal(response.Data, target); err != nil {
		t.Fatalf("decode notification response data: %v (data=%s)", err, response.Data)
	}
}
