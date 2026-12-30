package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestBlockedIPsPageRendersListAndDetailRoutes(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	if _, err := db.Exec(`INSERT INTO server_blocklists (type, value, reason, source, added_by, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by)
		VALUES ('cidr', '203.0.113.0/24', 'manual test', 'manual', 'operator', ?, NULL, 'permanent', 0, 0, 'operator')`, dbtime.FormatSQLTimestamp(time.Now())); err != nil {
		t.Fatal(err)
	}
	previousRenderer := middleware.RenderHTML
	defer func() { middleware.RenderHTML = previousRenderer }()
	var renderedBlocks []blockedIPPageRecord
	var selected *blockedIPPageRecord
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		w.WriteHeader(status)
		if name != "admin/admin_blocked_ips.tmpl" {
			t.Errorf("template = %q, want blocked IP page", name)
		}
		renderedBlocks, _ = data["Blocks"].([]blockedIPPageRecord)
		selected, _ = data["Block"].(*blockedIPPageRecord)
	}

	listRequest, listResponse := newTestContext(http.MethodGet, "/server/administration/security/blocked-ips")
	ShowAdminBlockedIPsPage(listResponse, listRequest)
	if listResponse.Code != http.StatusOK || len(renderedBlocks) != 1 || renderedBlocks[0].Path != "203.0.113.0_24" {
		t.Fatalf("list status=%d blocks=%#v", listResponse.Code, renderedBlocks)
	}

	detailRequest, detailResponse := newTestContext(http.MethodGet, "/server/administration/security/blocked-ips/203.0.113.0_24")
	detailRequest = setURLParam(detailRequest, "ip", "203.0.113.0_24")
	ShowAdminBlockedIPsPage(detailResponse, detailRequest)
	if detailResponse.Code != http.StatusOK || selected == nil || selected.Block.CIDR != "203.0.113.0/24" {
		t.Fatalf("detail status=%d block=%#v", detailResponse.Code, selected)
	}
}

func TestCreateIPBlockFormUsesDocumentedDurationField(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	request, response := newTestContext(http.MethodPost, "/server/administration/security/blocked-ips")
	request = request.WithContext(reqctx.SetValue(request.Context(), "admin_username", "operator"))
	request.Body = io.NopCloser(strings.NewReader(url.Values{"ip": {"203.0.113.19"}, "reason": {"test"}, "duration": {"1h"}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	CreateIPBlock(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/server/administration/security/blocked-ips" {
		t.Fatalf("status=%d location=%q body=%s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	var blockType string
	if err := db.QueryRow(`SELECT block_type FROM server_blocklists WHERE value = ?`, "203.0.113.19").Scan(&blockType); err != nil || blockType != "temporary" {
		t.Fatalf("block type=%q err=%v, want temporary", blockType, err)
	}
}

func TestIPBlockListLookupExportUpdateAndPurge(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	now := time.Now()
	for _, row := range []struct {
		kind, value, expiry, blockType string
	}{
		{"ip", "203.0.113.18", dbtime.FormatSQLTimestamp(now.Add(-time.Hour)), "temporary"},
		{"cidr", "203.0.113.0/24", dbtime.FormatSQLTimestamp(now.Add(time.Hour)), "temporary"},
	} {
		if _, err := db.Exec(`INSERT INTO server_blocklists (type, value, reason, source, added_by, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by)
			VALUES (?, ?, 'test block', 'manual', 'operator', ?, ?, ?, 2, 0, 'operator')`, row.kind, row.value, dbtime.FormatSQLTimestamp(now), row.expiry, row.blockType); err != nil {
			t.Fatalf("insert block %s: %v", row.value, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO server_blocklist_history (type, value, reason, source, added_by, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by, released_at, released_by)
		VALUES ('cidr', '203.0.113.0/24', 'previous block', 'manual', 'operator', ?, NULL, 'permanent', 1, 0, 'operator', ?, 'operator')`,
		dbtime.FormatSQLTimestamp(now.Add(-48*time.Hour)), dbtime.FormatSQLTimestamp(now.Add(-24*time.Hour))); err != nil {
		t.Fatalf("insert retained history: %v", err)
	}

	listRequest, listResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/security/blocked-ips")
	listRequest.Header.Set("Accept", "application/json")
	ListIPBlocks(listResponse, listRequest)
	var listEnvelope struct {
		Data []ipBlockRecord `json:"data"`
	}
	if listResponse.Code != http.StatusOK || json.Unmarshal(listResponse.Body.Bytes(), &listEnvelope) != nil || len(listEnvelope.Data) != 2 {
		t.Fatalf("list status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}
	for _, record := range listEnvelope.Data {
		if record.History {
			t.Fatalf("API list exposed retained history as a current block: %#v", record)
		}
	}

	lookupRequest, lookupResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/security/blocked-ips/203.0.113.0_24")
	lookupRequest.Header.Set("Accept", "application/json")
	lookupRequest = setURLParam(lookupRequest, "ip", "203.0.113.0_24")
	GetIPBlock(lookupResponse, lookupRequest)
	var lookupEnvelope struct {
		Data ipBlockRecord `json:"data"`
	}
	if lookupResponse.Code != http.StatusOK || json.Unmarshal(lookupResponse.Body.Bytes(), &lookupEnvelope) != nil || lookupEnvelope.Data.CIDR != "203.0.113.0/24" || lookupEnvelope.Data.History {
		t.Fatalf("lookup status=%d body=%s", lookupResponse.Code, lookupResponse.Body.String())
	}

	for _, format := range []string{"json", "csv"} {
		exportRequest, exportResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/security/blocked-ips/export?format="+format)
		ExportIPBlocks(exportResponse, exportRequest)
		if exportResponse.Code != http.StatusOK || exportResponse.Body.Len() == 0 {
			t.Errorf("%s export status=%d body=%q", format, exportResponse.Code, exportResponse.Body.String())
		}
	}

	updateRequest, updateResponse := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/security/blocked-ips/203.0.113.0_24", map[string]string{"extend": "2h"})
	updateRequest.Header.Set("Accept", "application/json")
	updateRequest = setURLParam(updateRequest, "ip", "203.0.113.0_24")
	UpdateIPBlock(updateResponse, updateRequest)
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", updateResponse.Code, updateResponse.Body.String())
	}
	var updateEnvelope struct {
		Data ipBlockRecord `json:"data"`
	}
	if err := json.Unmarshal(updateResponse.Body.Bytes(), &updateEnvelope); err != nil || updateEnvelope.Data.Type != "extended" || updateEnvelope.Data.ExpiresAt == nil {
		t.Fatalf("updated block=%#v err=%v", updateEnvelope.Data, err)
	}

	bulkRequest, bulkResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/security/blocked-ips/bulk", map[string]interface{}{"action": "unblock", "ips": []string{"203.0.113.0/24", "203.0.113.99"}})
	bulkRequest.Header.Set("Accept", "application/json")
	BulkUnblockIPBlocks(bulkResponse, bulkRequest)
	if bulkResponse.Code != http.StatusOK {
		t.Fatalf("bulk unblock status=%d body=%s", bulkResponse.Code, bulkResponse.Body.String())
	}

	unconfirmedRequest, unconfirmedResponse := newTestContext(http.MethodPost, "/api/v1/server/administration/security/blocked-ips/purge-expired")
	if unconfirmedResponse == nil {
		t.Fatal("missing response recorder for unconfirmed purge")
	}
	PurgeExpiredIPBlocks(unconfirmedResponse, unconfirmedRequest)
	if unconfirmedResponse.Code != http.StatusSeeOther {
		t.Fatalf("unconfirmed purge status=%d, want redirect", unconfirmedResponse.Code)
	}

	purgeRequest, purgeResponse := newTestContext(http.MethodPost, "/api/v1/server/administration/security/blocked-ips/purge-expired")
	purgeRequest.Body = io.NopCloser(strings.NewReader("confirm=true"))
	purgeRequest.ContentLength = int64(len("confirm=true"))
	purgeRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	purgeRequest.Header.Set("Accept", "application/json")
	PurgeExpiredIPBlocks(purgeResponse, purgeRequest)
	if purgeResponse.Code != http.StatusOK {
		t.Fatalf("purge status=%d body=%s", purgeResponse.Code, purgeResponse.Body.String())
	}
	var remaining int
	if err := db.QueryRow(`SELECT COUNT(*) FROM server_blocklists WHERE value = '203.0.113.18'`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("expired block count=%d err=%v", remaining, err)
	}
}
