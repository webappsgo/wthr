package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestAdminSecurityReportPagesAndAPIs(t *testing.T) {
	_, securityID := securityTestEnv(t)
	store := newSecurityStore()
	trackingID, _, err := store.Create(securityID, service.SecurityReport{
		ResearcherName: "Test Researcher", Component: "API", Severity: "high", Summary: "A report summary",
		CreditPreference: "real_name", DisclosureDays: 90,
	}, service.ReportContact{Email: "researcher@example.test"})
	if err != nil {
		t.Fatalf("create security report: %v", err)
	}

	previousRenderer := middleware.RenderHTML
	var pageTemplate string
	var pageData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		pageTemplate, pageData = name, data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	ShowSecurityReports(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/server/administration/security/reports?status=invalid", nil))
	if pageTemplate != "admin/admin_security_reports.tmpl" || pageData["Filter"] != "" {
		t.Fatalf("report list page template=%q data=%#v", pageTemplate, pageData)
	}

	listRequest := httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/security/reports?page=1&limit=5&status=received", nil)
	listResponse := httptest.NewRecorder()
	ListSecurityReportsAPI(listResponse, listRequest)
	var listBody struct {
		OK         bool `json:"ok"`
		Pagination struct {
			Page  int `json:"page"`
			Limit int `json:"limit"`
			Total int `json:"total"`
			Pages int `json:"pages"`
		} `json:"pagination"`
	}
	if listResponse.Code != http.StatusOK || json.Unmarshal(listResponse.Body.Bytes(), &listBody) != nil {
		t.Fatalf("list API status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}
	if !listBody.OK || listBody.Pagination.Page != 1 || listBody.Pagination.Limit != 5 || listBody.Pagination.Total != 1 || listBody.Pagination.Pages != 1 || strings.Contains(listResponse.Body.String(), "total_pages") {
		t.Fatalf("list API pagination=%+v body=%s", listBody.Pagination, listResponse.Body.String())
	}
	for _, target := range []string{"/api/v1/server/administration/security/reports?page=0", "/api/v1/server/administration/security/reports?limit=251", "/api/v1/server/administration/security/reports?status=invalid"} {
		response := httptest.NewRecorder()
		ListSecurityReportsAPI(response, httptest.NewRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusUnprocessableEntity {
			t.Errorf("list %s status=%d body=%s", target, response.Code, response.Body.String())
		}
	}

	getRequest := withSecurityReportID(httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/security/reports/"+trackingID, nil), trackingID)
	getResponse := httptest.NewRecorder()
	GetSecurityReportAPI(getResponse, getRequest)
	if getResponse.Code != http.StatusOK || !strings.Contains(getResponse.Body.String(), "A report summary") {
		t.Fatalf("report API status=%d body=%s", getResponse.Code, getResponse.Body.String())
	}

	updateRequest, updateResponse := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/security/reports/"+trackingID, map[string]string{
		"status": "disclosed", "severity": "high", "researcher_comment": "Fixed", "cve_id": "CVE-2025-12345",
	})
	updateRequest.Header.Set("Accept", "application/json")
	updateRequest = withSecurityReportID(updateRequest, trackingID)
	UpdateSecurityReportAPI(updateResponse, updateRequest)
	if updateResponse.Code != http.StatusOK || !strings.Contains(updateResponse.Body.String(), "disclosed") {
		t.Fatalf("update report status=%d body=%s", updateResponse.Code, updateResponse.Body.String())
	}

	showRequest := withSecurityReportID(httptest.NewRequest(http.MethodGet, "/server/administration/security/reports/"+trackingID, nil), trackingID)
	ShowSecurityReport(httptest.NewRecorder(), showRequest)
	if pageTemplate != "admin/admin_security_report.tmpl" || pageData["BodyUnreadable"] != false {
		t.Fatalf("report detail template=%q data=%#v", pageTemplate, pageData)
	}
	ShowSecurityThanksEditor(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/server/administration/security/thanks", nil))
	entries, ok := pageData["Entries"].([]service.ThanksEntry)
	if pageTemplate != "admin/admin_security_thanks.tmpl" || !ok || len(entries) != 1 || entries[0].Credit != "Test Researcher" {
		t.Fatalf("thanks page template=%q data=%#v", pageTemplate, pageData)
	}
	ShowSecurityPolicyEditor(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/server/administration/security/policy", nil))
	if pageTemplate != "admin/admin_security_policy.tmpl" {
		t.Fatalf("policy page template=%q", pageTemplate)
	}
	ShowSecurityKeypair(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/server/administration/security/keypair", nil))
	if pageTemplate != "admin/admin_security_keypair.tmpl" {
		t.Fatalf("keypair page template=%q", pageTemplate)
	}

	policyRequest := httptest.NewRequest(http.MethodPost, "/server/administration/security/policy", strings.NewReader(url.Values{"policy": {"Updated disclosure policy"}}.Encode()))
	policyRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	policyResponse := httptest.NewRecorder()
	UpdateSecurityPolicy(policyResponse, policyRequest)
	if policyResponse.Code != http.StatusSeeOther || !strings.Contains(policyResponse.Header().Get("Location"), "/security/policy") {
		t.Fatalf("policy update status=%d location=%q", policyResponse.Code, policyResponse.Header().Get("Location"))
	}
}

func TestAdminSecurityPolicyAPI(t *testing.T) {
	securityTestEnv(t)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/security/policy", nil)
	response := httptest.NewRecorder()
	GetAdminSecurityPolicyAPI(response, request)
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			Policy    string `json:"policy"`
			IsDefault bool   `json:"is_default"`
		} `json:"data"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil || !body.OK || !body.Data.IsDefault || body.Data.Policy == "" {
		t.Fatalf("default policy response status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPut, "/api/v1/server/administration/security/policy", strings.NewReader(`{"policy":"# Disclosure\n"}`))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	PutAdminSecurityPolicyAPI(response, request)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil || body.Data.Policy != "# Disclosure\n" || body.Data.IsDefault {
		t.Fatalf("policy update status=%d body=%s", response.Code, response.Body.String())
	}

	request = httptest.NewRequest(http.MethodPut, "/api/v1/server/administration/security/policy", strings.NewReader(`{"policy":"`+strings.Repeat("a", 65537)+`"}`))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	PutAdminSecurityPolicyAPI(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("oversized policy status=%d body=%s", response.Code, response.Body.String())
	}

	for _, body := range []string{`{`, `{"policy":"value","unexpected":true}`} {
		request = httptest.NewRequest(http.MethodPut, "/api/v1/server/administration/security/policy", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response = httptest.NewRecorder()
		PutAdminSecurityPolicyAPI(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid policy request %q status=%d body=%s", body, response.Code, response.Body.String())
		}
	}

	request = httptest.NewRequest(http.MethodDelete, "/api/v1/server/administration/security/policy", nil)
	response = httptest.NewRecorder()
	DeleteAdminSecurityPolicyAPI(response, request)
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &body) != nil || !body.Data.IsDefault || body.Data.Policy == "" {
		t.Fatalf("policy reset status=%d body=%s", response.Code, response.Body.String())
	}
}

func withSecurityReportID(r *http.Request, id string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("tracking_id", id)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}
