package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestContactFieldsMatchValidationLimits(t *testing.T) {
	limits := map[string]int{
		"name": contactNameMax, "email": contactEmailMax, "subject": contactSubjectMax, "message": contactMessageMax,
		"reported_url": 2048, "copyrighted_work": 2000, "signature": 100,
	}
	for _, field := range contactFields() {
		want, limited := limits[field.Name]
		if !limited {
			if field.MaxLength != nil {
				t.Errorf("%s max_length = %d, want null", field.Name, *field.MaxLength)
			}
			continue
		}
		if field.MaxLength == nil || *field.MaxLength != want {
			t.Errorf("%s max_length = %v, want %d", field.Name, field.MaxLength, want)
		}
	}
}

func TestValidateContactFormCountsCharactersNotBytes(t *testing.T) {
	valid := contactForm{Type: "privacy", RequestKind: "access", Name: strings.Repeat("é", contactNameMax), Email: "a@example.com", Subject: "s", Message: "m"}
	if !validateContactForm(&valid) {
		t.Error("100 two-byte characters must fit a 100-character name limit")
	}
	tooLong := contactForm{Type: "privacy", RequestKind: "access", Name: strings.Repeat("é", contactNameMax+1), Email: "a@example.com", Subject: "s", Message: "m"}
	if validateContactForm(&tooLong) {
		t.Error("101 characters must exceed the name limit")
	}
	longEmail := contactForm{Type: "privacy", RequestKind: "access", Name: "n", Email: strings.Repeat("a", 250) + "@example.com", Subject: "s", Message: "m"}
	if validateContactForm(&longEmail) {
		t.Error("an email longer than 254 characters must be rejected")
	}
}

func TestGetContactFormAPIDescribesTheForm(t *testing.T) {
	t.Setenv("DOMAIN", "wthr.example.com")
	db := newServerPagesTestDB(t)
	cfg := newServerPagesTestConfig()
	cfg.Server.Pages = config.DefaultPagesConfig()
	cfg.Server.Contact.Abuse.Email = "abuse@example.com"
	cfg.Server.Contact.Admin.Email = "private-admin@example.com"

	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/contact", nil)
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	GetContactFormAPI(storeForDB(db), cfg)(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "private-admin@example.com") {
		t.Fatal("the contact API must not expose any recipient other than the abuse address")
	}

	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, w.Body.String())
	}
	var body struct {
		Fields []struct {
			Name      string   `json:"name"`
			Required  bool     `json:"required"`
			MaxLength *int     `json:"max_length"`
			Options   []string `json:"options"`
		} `json:"fields"`
		Types       []string               `json:"types"`
		Captcha     map[string]interface{} `json:"captcha"`
		SecurityURL string                 `json:"security_url"`
		AbuseEmail  string                 `json:"abuse_email"`
		FormToken   string                 `json:"form_token"`
	}
	if err := json.Unmarshal(envelope.Data, &body); err != nil {
		t.Fatalf("decode: %v\n%s", err, w.Body.String())
	}
	if len(body.Fields) != 13 || body.Fields[0].Name != "name" || body.Fields[3].MaxLength == nil || *body.Fields[3].MaxLength != 5000 {
		t.Errorf("fields = %+v", body.Fields)
	}
	for _, field := range body.Fields {
		if len(field.Options) > 0 {
			t.Errorf("contact field %q exposed options outside the documented descriptor: %v", field.Name, field.Options)
		}
	}
	if strings.Join(body.Types, ",") != "abuse,dmca,privacy" {
		t.Errorf("types = %v", body.Types)
	}
	if body.Captcha["provider"] != "simple" || body.Captcha["captcha_id"] == "" || body.Captcha["question"] == "" {
		t.Errorf("captcha = %v, want the simple provider with challenge_id and question", body.Captcha)
	}
	if body.FormToken == "" {
		t.Error("form_token is required")
	}
	if body.AbuseEmail != "abuse@example.com" || !strings.HasPrefix(body.SecurityURL, "http://wthr.example.com") || !strings.HasSuffix(body.SecurityURL, "/server/security") {
		t.Errorf("security_url=%q abuse_email=%q", body.SecurityURL, body.AbuseEmail)
	}
}

func TestGetContactFormAPIHeadDoesNotIssueCaptchaChallenge(t *testing.T) {
	db := newServerPagesTestDB(t)
	cfg := newServerPagesTestConfig()
	cfg.Server.Pages = config.DefaultPagesConfig()
	r := httptest.NewRequest(http.MethodHead, "/api/v1/server/contact", nil)
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	GetContactFormAPI(storeForDB(db), cfg)(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var envelope struct {
		Data struct {
			Captcha map[string]interface{} `json:"captcha"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode HEAD response: %v\n%s", err, w.Body.String())
	}
	if _, exists := envelope.Data.Captcha["captcha_id"]; exists {
		t.Fatalf("HEAD issued a CAPTCHA challenge: %#v", envelope.Data.Captcha)
	}
}

func TestHandleAuthCheck(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.Token = "operator-secret-value"
	handler := HandleAuthCheck(nil, nil, cfg)

	t.Run("missing token is 401 without invalid_token", func(t *testing.T) {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", w.Code)
		}
		challenge := w.Header().Get("WWW-Authenticate")
		if !strings.HasPrefix(challenge, "Bearer realm=") || strings.Contains(challenge, "invalid_token") {
			t.Errorf("WWW-Authenticate = %q", challenge)
		}
	})

	t.Run("operator token is kind operator and never echoed", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Authorization", "Bearer operator-secret-value")
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"operator"`) {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "operator-secret-value") {
			t.Error("the response must never echo the token")
		}
	})

	t.Run("wrong token is 401 invalid_token", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
		r.Header.Set("Authorization", "Bearer something-else")
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("WWW-Authenticate"), `error="invalid_token"`) {
			t.Fatalf("status=%d challenge=%q", w.Code, w.Header().Get("WWW-Authenticate"))
		}
	})

	t.Run("non-bearer schemes are ignored", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/check", nil)
		r.Header.Set("Authorization", "Basic b3BlcmF0b3Itc2VjcmV0LXZhbHVl")
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", w.Code)
		}
	})
}

func TestInvalidContactFieldNamesTheFirstOffender(t *testing.T) {
	cases := map[string]contactForm{
		"name":    {Name: "", Email: "a@example.com", Subject: "s", Message: "m"},
		"email":   {Name: "n", Email: "not-an-email", Subject: "s", Message: "m"},
		"subject": {Name: "n", Email: "a@example.com", Subject: strings.Repeat("s", contactSubjectMax+1), Message: "m"},
		"message": {Name: "n", Email: "a@example.com", Subject: "s", Message: strings.Repeat("m", contactMessageMax+1)},
	}
	for want, form := range cases {
		form := form
		if got := invalidContactField(&form); got != want {
			t.Errorf("invalidContactField() = %q, want %q", got, want)
		}
	}
	ok := contactForm{Type: "privacy", RequestKind: "access", Name: " n ", Email: "a@example.com", Subject: "s", Message: "m"}
	if got := invalidContactField(&ok); got != "" || ok.Name != "n" {
		t.Errorf("valid form: field=%q trimmed name=%q", got, ok.Name)
	}
}

func TestContactFieldDescriptorsAlwaysCarryAllKeys(t *testing.T) {
	raw, err := json.Marshal(contactFields())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var fields []map[string]interface{}
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, f := range fields {
		for _, key := range []string{"name", "type", "required", "max_length", "required_when", "max_length_when"} {
			if _, ok := f[key]; !ok {
				t.Errorf("field %v is missing descriptor key %q", f["name"], key)
			}
		}
	}
}
