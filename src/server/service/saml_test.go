package service

import (
	"bytes"
	"compress/flate"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	secureSAML "github.com/supatype/saml"
	"github.com/webappsgo/wthr/src/config"
)

func TestSAMLParseResponseRejectsNilInputs(t *testing.T) {
	service := &SAMLService{}
	if _, err := service.ParseResponse(nil, nil, nil, nil); err == nil {
		t.Fatal("ParseResponse accepted nil parser inputs")
	}
}

func TestResolveSAMLSPPathUsesSSLDirectoryForRelativePaths(t *testing.T) {
	if got, want := resolveSAMLSPPathUnder("provider/key.pem", "/config/ssl"), filepath.Join("/config/ssl", "provider/key.pem"); got != want {
		t.Fatalf("relative SAML path = %q, want %q", got, want)
	}
	if got, want := resolveSAMLSPPathUnder("/etc/saml/key.pem", "/config/ssl"), filepath.Clean("/etc/saml/key.pem"); got != want {
		t.Fatalf("absolute SAML path = %q, want %q", got, want)
	}
}

func TestReadSAMLSPPrivateKeyRepairsPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sp-key.pem")
	if err := os.WriteFile(path, []byte("key material"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := readSAMLSPFile(path, true); err != nil {
		t.Fatalf("readSAMLSPFile() error = %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Fatalf("private-key mode = %o, want 600", got)
	}
}

func TestReadSAMLSPPrivateKeySecretIgnoresOldName(t *testing.T) {
	t.Setenv("CONFIG_DIR", t.TempDir())
	legacyPath := "server.auth.saml.providers.example.sp_private_key"
	canonicalPath := "server.auth.saml.providers.example.sp_private_key_pem"
	if err := config.WriteSecret(legacyPath, "enc:v1:stored-key"); err != nil {
		t.Fatal(err)
	}
	key, err := ReadSAMLSPPrivateKeySecret("example")
	if err != nil || key != "" {
		t.Fatalf("canonical key=%q err=%v, want no value", key, err)
	}
	canonical, err := config.ReadSecret(canonicalPath)
	if err != nil || canonical != "" {
		t.Fatalf("canonical key=%q err=%v, want no value", canonical, err)
	}
	legacy, err := config.ReadSecret(legacyPath)
	if err != nil || legacy != "enc:v1:stored-key" {
		t.Fatalf("old key=%q err=%v, want unchanged", legacy, err)
	}
}

func TestEnsureSAMLSPKeyPairReusesStoredPair(t *testing.T) {
	t.Setenv("CONFIG_DIR", t.TempDir())
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	if err := EnsureSAMLSPKeyPair("example", 365); err != nil {
		t.Fatalf("first EnsureSAMLSPKeyPair() error = %v", err)
	}
	firstKey, err := ReadSAMLSPPrivateKeySecret("example")
	if err != nil {
		t.Fatal(err)
	}
	firstCert, err := config.ReadSecret("server.auth.saml.providers.example.sp_certificate")
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureSAMLSPKeyPair("example", 365); err != nil {
		t.Fatalf("second EnsureSAMLSPKeyPair() error = %v", err)
	}
	secondKey, err := ReadSAMLSPPrivateKeySecret("example")
	if err != nil {
		t.Fatal(err)
	}
	secondCert, err := config.ReadSecret("server.auth.saml.providers.example.sp_certificate")
	if err != nil {
		t.Fatal(err)
	}
	if firstKey == "" || firstCert == "" || secondKey != firstKey || secondCert != firstCert {
		t.Fatal("repeated SAML keypair initialization did not preserve the stored pair")
	}
}

func TestAppendPreviousSAMLSPCertificatePublishesOverlapCertificate(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "previous"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificatePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	metadata := []byte(`<EntityDescriptor xmlns:ds="http://www.w3.org/2000/09/xmldsig#"><SPSSODescriptor><KeyDescriptor use="signing"><ds:KeyInfo><ds:X509Data/></ds:KeyInfo></KeyDescriptor></SPSSODescriptor></EntityDescriptor>`)
	updated, err := appendPreviousSAMLSPCertificate(metadata, string(certificatePEM))
	if err != nil {
		t.Fatalf("appendPreviousSAMLSPCertificate() error = %v", err)
	}
	decoder := xml.NewDecoder(bytes.NewReader(updated))
	var found []byte
	for {
		token, decodeErr := decoder.Token()
		if decodeErr == io.EOF {
			break
		}
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "X509Certificate" {
			var encoded string
			if err := decoder.DecodeElement(&encoded, &start); err != nil {
				t.Fatal(err)
			}
			var err error
			found, err = base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if !bytes.Equal(found, der) {
		t.Fatal("metadata does not include the previous certificate")
	}
}

func TestActivePreviousSPCertificateHonorsOverlapDeadline(t *testing.T) {
	now := time.Now().UTC()
	provider := SAMLProviderConfig{PreviousSPCertificate: "certificate", PreviousSPCertificateUntil: now.Add(time.Minute).Format(time.RFC3339)}
	if got := provider.ActivePreviousSPCertificate(now); got != "certificate" {
		t.Fatalf("active previous certificate = %q, want certificate", got)
	}
	if got := provider.ActivePreviousSPCertificate(now.Add(2 * time.Minute)); got != "" {
		t.Fatalf("expired previous certificate = %q, want empty", got)
	}
}

func TestParseSAMLResponseSafelyContainsParserPanic(t *testing.T) {
	assertion, err := parseSAMLResponseSafely(nil, nil, nil, time.Minute)
	if err == nil || assertion != nil {
		t.Fatalf("parseSAMLResponseSafely() = (%v, %v), want nil assertion and an error", assertion, err)
	}
}

func TestNormalizeSAMLAssertionMapsOnlyValidatedClaims(t *testing.T) {
	assertion := &secureSAML.Assertion{
		Signature: etree.NewElement("Signature"),
		Subject:   &secureSAML.Subject{NameID: &secureSAML.NameID{Format: "persistent", Value: "subject-1"}},
		AttributeStatements: []secureSAML.AttributeStatement{{Attributes: []secureSAML.Attribute{{
			Name:   "groups",
			Values: []secureSAML.AttributeValue{{Value: "admins"}, {Value: "operators"}},
		}}}},
		AuthnStatements: []secureSAML.AuthnStatement{{SessionIndex: "session-1"}},
	}
	got := normalizeSAMLAssertion(assertion)
	if got == nil || got.Subject == nil || got.Subject.NameID == nil {
		t.Fatal("normalized assertion is missing subject NameID")
	}
	if got.Subject.NameID.Value != "subject-1" || got.Subject.NameID.Format != "persistent" || !got.SignaturePresent {
		t.Fatalf("normalized identity = %#v, signature present = %v", got.Subject.NameID, got.SignaturePresent)
	}
	if len(got.AttributeStatements) != 1 || len(got.AttributeStatements[0].Attributes) != 1 {
		t.Fatalf("normalized attribute statements = %#v", got.AttributeStatements)
	}
	if values := got.AttributeStatements[0].Attributes[0].Values; len(values) != 2 || values[0] != "admins" || values[1] != "operators" {
		t.Fatalf("normalized attribute values = %#v", values)
	}
	if len(got.AuthnStatements) != 1 || got.AuthnStatements[0].SessionIndex != "session-1" {
		t.Fatalf("normalized authentication statements = %#v", got.AuthnStatements)
	}
}

func TestSecureSAMLAssertionParserRejectsForeignNameID(t *testing.T) {
	const input = `<saml:Assertion xmlns:saml="urn:oasis:names:tc:SAML:2.0:assertion"><saml:Subject><x:NameID xmlns:x="urn:example:foreign">attacker@example.com</x:NameID></saml:Subject></saml:Assertion>`
	var assertion secureSAML.Assertion
	if err := xml.Unmarshal([]byte(input), &assertion); err != nil {
		t.Fatalf("unmarshal assertion: %v", err)
	}
	if assertion.Subject == nil {
		t.Fatal("subject was not parsed")
	}
	if assertion.Subject.NameID != nil {
		t.Fatalf("foreign-namespace NameID was accepted: %#v", assertion.Subject.NameID)
	}
}

func TestParseSAMLLogoutRequestIdentity(t *testing.T) {
	const valid = `<samlp:LogoutRequest xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" xmlns:saml="urn:oasis:names:tc:SAML:2.0:assertion" ID="request-1"><saml:NameID>user-1</saml:NameID></samlp:LogoutRequest>`
	const foreign = `<samlp:LogoutRequest xmlns:samlp="urn:oasis:names:tc:SAML:2.0:protocol" xmlns:x="urn:example:foreign" ID="request-1"><x:NameID>attacker</x:NameID></samlp:LogoutRequest>`
	t.Run("POST accepts a namespaced NameID", func(t *testing.T) {
		request := logoutRequestPOST(valid)
		identity, err := ParseSAMLLogoutRequestIdentity(request)
		if err != nil {
			t.Fatalf("ParseSAMLLogoutRequestIdentity() error = %v", err)
		}
		if identity.ID != "request-1" || identity.NameID != "user-1" {
			t.Fatalf("identity = %#v, want request-1/user-1", identity)
		}
	})
	t.Run("POST rejects a foreign namespace NameID", func(t *testing.T) {
		if _, err := ParseSAMLLogoutRequestIdentity(logoutRequestPOST(foreign)); err == nil {
			t.Fatal("ParseSAMLLogoutRequestIdentity() accepted a foreign namespace NameID")
		}
	})
	t.Run("Redirect accepts a namespaced NameID", func(t *testing.T) {
		var compressed bytes.Buffer
		writer, err := flate.NewWriter(&compressed, flate.DefaultCompression)
		if err != nil {
			t.Fatalf("create deflate writer: %v", err)
		}
		if _, err := writer.Write([]byte(valid)); err != nil {
			t.Fatalf("compress logout request: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close deflate writer: %v", err)
		}
		query := url.Values{"SAMLRequest": {base64.StdEncoding.EncodeToString(compressed.Bytes())}}
		request := httptest.NewRequest(http.MethodGet, "/slo?"+query.Encode(), nil)
		identity, err := ParseSAMLLogoutRequestIdentity(request)
		if err != nil {
			t.Fatalf("ParseSAMLLogoutRequestIdentity() error = %v", err)
		}
		if identity.ID != "request-1" || identity.NameID != "user-1" {
			t.Fatalf("identity = %#v, want request-1/user-1", identity)
		}
	})
}

func logoutRequestPOST(message string) *http.Request {
	form := url.Values{"SAMLRequest": {base64.StdEncoding.EncodeToString([]byte(message))}}
	request := httptest.NewRequest(http.MethodPost, "/slo", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return request
}

func TestValidSAMLProviderName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: "okta", want: true},
		{name: "corp-idp_2", want: true},
		{name: "", want: false},
		{name: "Upper", want: false},
		{name: "2provider", want: false},
		{name: "provider.name", want: false},
		{name: "this-provider-name-is-far-too-long-for-the-provider-name-limit", want: false},
	}
	for _, test := range tests {
		if got := validSAMLProviderName(test.name); got != test.want {
			t.Errorf("validSAMLProviderName(%q) = %t, want %t", test.name, got, test.want)
		}
	}
}
