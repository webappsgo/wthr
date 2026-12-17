package route

import (
	"encoding/json"
	"testing"
)

func TestAdminPasskeyVerifyRequestMatchesFlattenedAssertionJSON(t *testing.T) {
	input := []byte(`{"ceremony_token":"opaque","id":"credential-id","type":"public-key","rawId":"AQ","response":{"clientDataJSON":"Y2xpZW50","authenticatorData":"YXV0aA","signature":"c2ln","userHandle":"dXNlcg"}}`)
	var request AdminPasskeyVerifyRequest
	if err := json.Unmarshal(input, &request); err != nil {
		t.Fatalf("decode flattened assertion: %v", err)
	}
	if request.CeremonyToken != "opaque" || request.ID != "credential-id" || request.Type != "public-key" {
		t.Fatalf("request identity = %#v", request)
	}
	if len(request.RawID) == 0 || len(request.Response.ClientDataJSON) == 0 || len(request.Response.Signature) == 0 {
		t.Fatalf("request assertion fields were not decoded: %#v", request)
	}
}
