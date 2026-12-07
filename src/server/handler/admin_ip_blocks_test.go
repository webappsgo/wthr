package handler

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
)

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

	listRequest, listResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/security/blocked-ips")
	listRequest.Header.Set("Accept", "application/json")
	ListIPBlocks(listResponse, listRequest)
	var listed []ipBlockRecord
	if listResponse.Code != http.StatusOK || json.Unmarshal(listResponse.Body.Bytes(), &listed) != nil || len(listed) != 2 {
		t.Fatalf("list status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}

	lookupRequest, lookupResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/security/blocked-ips/203.0.113.0_24")
	lookupRequest.Header.Set("Accept", "application/json")
	lookupRequest = setURLParam(lookupRequest, "ip", "203.0.113.0_24")
	GetIPBlock(lookupResponse, lookupRequest)
	var lookup ipBlockRecord
	if lookupResponse.Code != http.StatusOK || json.Unmarshal(lookupResponse.Body.Bytes(), &lookup) != nil || lookup.CIDR != "203.0.113.0/24" {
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
	var updated ipBlockRecord
	if err := json.Unmarshal(updateResponse.Body.Bytes(), &updated); err != nil || updated.Type != "extended" || updated.ExpiresAt == nil {
		t.Fatalf("updated block=%#v err=%v", updated, err)
	}

	bulkRequest, bulkResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/security/blocked-ips/bulk", map[string]interface{}{"action": "unblock", "ips": []string{"203.0.113.0/24", "203.0.113.99"}})
	bulkRequest.Header.Set("Accept", "application/json")
	BulkUnblockIPBlocks(bulkResponse, bulkRequest)
	if bulkResponse.Code != http.StatusOK {
		t.Fatalf("bulk unblock status=%d body=%s", bulkResponse.Code, bulkResponse.Body.String())
	}

	purgeRequest, purgeResponse := newTestContext(http.MethodPost, "/api/v1/server/administration/security/blocked-ips/purge-expired")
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
