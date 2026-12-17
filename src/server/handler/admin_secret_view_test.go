package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminSecretViewIsBoundToAdminAndConsumedOnce(t *testing.T) {
	viewID, err := NewAdminSecretViewID()
	if err != nil {
		t.Fatalf("NewAdminSecretViewID: %v", err)
	}
	postRequest := httptest.NewRequest(http.MethodPost, "/server/administration/users", nil)
	postResponse := httptest.NewRecorder()
	StoreAdminSecretView(postResponse, postRequest, 41, "admin_secret_view_test", viewID, "https://example.test/one-time")
	cookies := postResponse.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value != viewID || cookies[0].Value == "https://example.test/one-time" {
		t.Fatalf("view cookie contains unexpected data: %+v", cookies)
	}
	if !cookies[0].HttpOnly || cookies[0].Path != postRequest.URL.Path {
		t.Fatalf("view cookie attributes are incomplete: %+v", cookies[0])
	}

	wrongAdminRequest := httptest.NewRequest(http.MethodGet, postRequest.URL.Path, nil)
	wrongAdminRequest.AddCookie(cookies[0])
	if got := TakeAdminSecretView(httptest.NewRecorder(), wrongAdminRequest, 42, cookies[0].Name); got != "" {
		t.Fatalf("different admin received the secret: %q", got)
	}

	getRequest := httptest.NewRequest(http.MethodGet, postRequest.URL.Path, nil)
	getRequest.AddCookie(cookies[0])
	if got := TakeAdminSecretView(httptest.NewRecorder(), getRequest, 41, cookies[0].Name); got != "https://example.test/one-time" {
		t.Fatalf("first reveal = %q", got)
	}
	if got := TakeAdminSecretView(httptest.NewRecorder(), getRequest, 41, cookies[0].Name); got != "" {
		t.Fatalf("replayed reveal = %q", got)
	}
}

func TestAdminSecretViewCookieIncludesTrustedProxyPrefix(t *testing.T) {
	viewID, err := NewAdminSecretViewID()
	if err != nil {
		t.Fatalf("NewAdminSecretViewID: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/server/administration/users", nil)
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("X-Forwarded-Prefix", "/proxy")
	response := httptest.NewRecorder()
	StoreAdminSecretView(response, request, 41, "admin_secret_view_prefix_test", viewID, "https://example.test/one-time")

	cookies := response.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Path != "/proxy/server/administration/users" {
		t.Fatalf("view cookie path = %+v, want trusted prefix", cookies)
	}

	request.Method = http.MethodGet
	request.AddCookie(cookies[0])
	clearResponse := httptest.NewRecorder()
	if got := TakeAdminSecretView(clearResponse, request, 41, cookies[0].Name); got != "https://example.test/one-time" {
		t.Fatalf("prefixed view = %q", got)
	}
	cleared := clearResponse.Result().Cookies()
	if len(cleared) != 1 || cleared[0].Path != cookies[0].Path {
		t.Fatalf("cleared cookie path = %+v, want %q", cleared, cookies[0].Path)
	}
}
