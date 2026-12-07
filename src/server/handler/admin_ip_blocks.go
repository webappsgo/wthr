package handler

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

type ipBlockRecord struct {
	ID           int64   `json:"id"`
	IP           string  `json:"ip,omitempty"`
	CIDR         string  `json:"cidr,omitempty"`
	Type         string  `json:"type"`
	Reason       string  `json:"reason"`
	BlockedAt    string  `json:"blocked_at"`
	ExpiresAt    *string `json:"expires_at,omitempty"`
	OffenseCount int     `json:"offense_count"`
	AutoBlocked  bool    `json:"auto_blocked"`
	BlockedBy    string  `json:"blocked_by,omitempty"`
}

type ipBlockInput struct {
	IP        string `json:"ip"`
	CIDR      string `json:"cidr"`
	Type      string `json:"type"`
	Reason    string `json:"reason"`
	ExpiresAt string `json:"expires_at"`
}

// ListIPBlocks returns active and expired IP/CIDR block records for admins.
func ListIPBlocks(w http.ResponseWriter, r *http.Request) {
	records, err := readIPBlocks(r.Context(), database.GetServerStore(), false)
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}
	RespondData(w, r, records)
}

// GetIPBlock returns one block record matching an IP address or CIDR.
func GetIPBlock(w http.ResponseWriter, r *http.Request) {
	value := strings.ReplaceAll(chi.URLParam(r, "ip"), "_", "/")
	records, err := readIPBlocks(r.Context(), database.GetServerStore(), true)
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}
	for _, record := range records {
		if record.IP == value || record.CIDR == value {
			RespondData(w, r, record)
			return
		}
	}
	RespondError(w, r, http.StatusNotFound, "IP_BLOCK_NOT_FOUND", "Blocked IP address was not found")
}

// CreateIPBlock adds a manual IP or CIDR block from a browser form or JSON API.
func CreateIPBlock(w http.ResponseWriter, r *http.Request) {
	var input ipBlockInput
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/security/firewall"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		input = ipBlockInput{IP: r.PostForm.Get("ip"), CIDR: r.PostForm.Get("cidr"), Type: r.PostForm.Get("block_type"), Reason: r.PostForm.Get("reason"), ExpiresAt: r.PostForm.Get("expires_at")}
	} else if !DecodeAndValidate(w, r, &input) {
		return
	}
	value := strings.TrimSpace(input.CIDR)
	if value == "" {
		value = strings.TrimSpace(input.IP)
	}
	kind, err := classifyIPBlockValue(value)
	blockType := strings.TrimSpace(input.Type)
	if err == nil && blockType == "" {
		blockType = "permanent"
	}
	if err == nil && blockType != "temporary" && blockType != "extended" && blockType != "permanent" {
		err = fmt.Errorf("block type must be temporary, extended, or permanent")
	}
	reason := strings.TrimSpace(input.Reason)
	if err == nil && (reason == "" || len(reason) > 500) {
		err = fmt.Errorf("reason is required and must be 500 characters or fewer")
	}
	var expiresAt interface{}
	if err == nil {
		expiresAt, err = parseBlockExpiry(input.ExpiresAt, blockType)
	}
	db := database.GetServerStore()
	if err == nil && db == nil {
		err = fmt.Errorf("server database is not available")
	}
	if err == nil {
		adminName := reqctxString(r, "admin_username")
		_, err = database.ExecContext(r.Context(), db, database.TimeoutWrite,
			`INSERT INTO server_blocklists (type, value, reason, source, added_by, expires_at, block_type, offense_count, auto_blocked, blocked_by)
			 VALUES (?, ?, ?, 'manual', ?, ?, ?, 0, 0, ?)`,
			kind, value, reason, adminName, expiresAt, blockType, adminName)
		if err == nil {
			logSecurityAudit(r, "security.ip_block_added", value, "")
		}
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/security/firewall"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	if err != nil {
		RespondError(w, r, http.StatusBadRequest, "IP_BLOCK_INVALID", err.Error())
		return
	}
	RespondCreated(w, r, "IP block added", value)
}

// DeleteIPBlock removes a block by its IP/CIDR value or numeric database ID.
func DeleteIPBlock(w http.ResponseWriter, r *http.Request) {
	db := database.GetServerStore()
	value := strings.ReplaceAll(chi.URLParam(r, "ip"), "_", "/")
	var result sql.Result
	var err error
	if db == nil {
		err = fmt.Errorf("server database is not available")
	} else if id, parseErr := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64); parseErr == nil {
		result, err = database.ExecContext(r.Context(), db, database.TimeoutWrite, `DELETE FROM server_blocklists WHERE id = ?`, id)
		value = strconv.FormatInt(id, 10)
	} else {
		result, err = database.ExecContext(r.Context(), db, database.TimeoutWrite, `DELETE FROM server_blocklists WHERE type IN ('ip', 'cidr') AND value = ?`, value)
	}
	if err == nil {
		count, _ := result.RowsAffected()
		if count == 0 {
			err = fmt.Errorf("blocked IP address was not found")
		} else {
			logSecurityAudit(r, "security.ip_block_removed", value, "")
		}
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/security/firewall"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "IP_BLOCK_NOT_FOUND", err.Error())
		return
	}
	RespondSuccess(w, r, "IP block removed")
}

// UpdateIPBlock extends a temporary block or makes it permanent.
func UpdateIPBlock(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Extend    string `json:"extend"`
		Permanent *bool  `json:"permanent"`
	}
	if !DecodeAndValidate(w, r, &input) {
		return
	}
	if (input.Extend == "") == (input.Permanent == nil || !*input.Permanent) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "provide exactly one of extend or permanent=true")
		return
	}
	value := strings.ReplaceAll(chi.URLParam(r, "ip"), "_", "/")
	kind, err := classifyIPBlockValue(value)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", err.Error())
		return
	}
	db := database.GetServerStore()
	if db == nil {
		InternalError(w, r, "server database is not available")
		return
	}
	var expiry interface{}
	blockType := "permanent"
	if input.Extend != "" {
		duration, parseErr := parseBlockDuration(input.Extend)
		if parseErr != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", parseErr.Error())
			return
		}
		var current sql.NullString
		if err = database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT expires_at FROM server_blocklists WHERE type = ? AND value = ? AND source != 'released' ORDER BY id DESC LIMIT 1`, kind, value).Scan(&current); err != nil {
			RespondError(w, r, http.StatusNotFound, "IP_BLOCK_NOT_FOUND", "Blocked IP address was not found")
			return
		}
		base := time.Now()
		if current.Valid {
			if parsed, ok := dbtime.ParseStoredTimestamp(current.String); ok && parsed.After(base) {
				base = parsed
			}
		}
		expiry = dbtime.FormatSQLTimestamp(base.Add(duration))
		blockType = "extended"
	}
	result, err := database.ExecContext(r.Context(), db, database.TimeoutWrite, `UPDATE server_blocklists SET expires_at = ?, block_type = ? WHERE id = (SELECT id FROM server_blocklists WHERE type = ? AND value = ? AND source != 'released' ORDER BY id DESC LIMIT 1)`, expiry, blockType, kind, value)
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		RespondError(w, r, http.StatusNotFound, "IP_BLOCK_NOT_FOUND", "Blocked IP address was not found")
		return
	}
	logSecurityAudit(r, "security.ip_block_extended", value, "")
	for _, record := range mustReadIPBlocks(r, db) {
		if record.IP == value || record.CIDR == value {
			RespondData(w, r, record)
			return
		}
	}
	InternalError(w, r, "updated block could not be read")
}

func parseBlockDuration(raw string) (time.Duration, error) {
	if len(raw) < 2 {
		return 0, fmt.Errorf("duration must use m, h, or d")
	}
	unit := raw[len(raw)-1:]
	amount, err := strconv.Atoi(raw[:len(raw)-1])
	if err != nil || amount <= 0 {
		return 0, fmt.Errorf("duration must be positive")
	}
	var d time.Duration
	switch unit {
	case "m":
		d = time.Duration(amount) * time.Minute
	case "h":
		d = time.Duration(amount) * time.Hour
	case "d":
		d = time.Duration(amount) * 24 * time.Hour
	default:
		return 0, fmt.Errorf("duration must use m, h, or d")
	}
	if d < time.Minute || d > 365*24*time.Hour {
		return 0, fmt.Errorf("duration must be between 1 minute and 365 days")
	}
	return d, nil
}

func mustReadIPBlocks(r *http.Request, db *database.Store) []ipBlockRecord {
	rows, _ := readIPBlocks(r.Context(), db, false)
	return rows
}

// BulkUnblockIPBlocks removes each requested normalized address independently.
func BulkUnblockIPBlocks(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action string   `json:"action"`
		IPs    []string `json:"ips"`
	}
	if !DecodeAndValidate(w, r, &input) {
		return
	}
	if input.Action != "unblock" || len(input.IPs) < 1 || len(input.IPs) > 500 {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "action must be unblock and ips must contain 1 to 500 values")
		return
	}
	db := database.GetServerStore()
	if db == nil {
		InternalError(w, r, "server database is not available")
		return
	}
	notFound := make([]string, 0)
	removed := 0
	for _, raw := range input.IPs {
		value := strings.ReplaceAll(strings.TrimSpace(raw), "_", "/")
		kind, err := classifyIPBlockValue(value)
		if err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "each entry must be a valid IP or CIDR")
			return
		}
		res, err := database.ExecContext(r.Context(), db, database.TimeoutWrite, `DELETE FROM server_blocklists WHERE type = ? AND value = ? AND source != 'released'`, kind, value)
		if err != nil {
			InternalError(w, r, err.Error())
			return
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			notFound = append(notFound, value)
		} else {
			removed += int(n)
			logSecurityAudit(r, "security.ip_unblocked", value, "")
		}
	}
	RespondData(w, r, map[string]interface{}{"unblocked": removed, "not_found": notFound})
}

// ExportIPBlocks downloads block records as CSV or JSON.
func ExportIPBlocks(w http.ResponseWriter, r *http.Request) {
	rows, err := readIPBlocks(r.Context(), database.GetServerStore(), false)
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		RespondError(w, r, http.StatusBadRequest, "INVALID_FORMAT", "format must be csv or json")
		return
	}
	if format == "json" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="blocked-ips.json"`)
		_ = json.NewEncoder(w).Encode(rows)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="blocked-ips.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"ip", "cidr", "type", "reason", "blocked_at", "expires_at", "offense_count", "auto_blocked", "blocked_by"})
	for _, row := range rows {
		expiry := ""
		if row.ExpiresAt != nil {
			expiry = *row.ExpiresAt
		}
		_ = cw.Write([]string{row.IP, row.CIDR, row.Type, row.Reason, row.BlockedAt, expiry, strconv.Itoa(row.OffenseCount), strconv.FormatBool(row.AutoBlocked), row.BlockedBy})
	}
	cw.Flush()
}

// PurgeExpiredIPBlocks removes expired block records from the audit table.
func PurgeExpiredIPBlocks(w http.ResponseWriter, r *http.Request) {
	db := database.GetServerStore()
	if db == nil {
		InternalError(w, r, "server database is not available")
		return
	}
	expiredIDs, err := expiredIPBlockIDs(r.Context(), db, time.Now())
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}
	var removed int64
	for _, id := range expiredIDs {
		result, err := database.ExecContext(r.Context(), db, database.TimeoutWrite, `DELETE FROM server_blocklists WHERE id = ?`, id)
		if err != nil {
			InternalError(w, r, err.Error())
			return
		}
		count, _ := result.RowsAffected()
		removed += count
	}
	logSecurityAudit(r, "security.expired_ip_blocks_purged", "", fmt.Sprintf("count=%d", removed))
	RespondSuccess(w, r, "Expired IP blocks purged", map[string]interface{}{"removed": removed})
}

func readIPBlocks(ctx context.Context, db *database.Store, activeOnly bool) ([]ipBlockRecord, error) {
	if db == nil {
		return nil, fmt.Errorf("server database is not available")
	}
	rows, err := database.QueryContext(ctx, db, database.TimeoutSimpleSelect,
		`SELECT id, type, value, reason, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by
		 FROM server_blocklists WHERE type IN ('ip', 'cidr') ORDER BY added_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close IP block rows: %v", err)
		}
	}()
	var records []ipBlockRecord
	now := time.Now()
	for rows.Next() {
		var record ipBlockRecord
		var kind, value string
		var reason, blockedBy sql.NullString
		var blockedAt, expiresAt sql.NullString
		if err := rows.Scan(&record.ID, &kind, &value, &reason, &blockedAt, &expiresAt, &record.Type, &record.OffenseCount, &record.AutoBlocked, &blockedBy); err != nil {
			return nil, err
		}
		if kind == "cidr" {
			record.CIDR = value
		} else {
			record.IP = value
		}
		record.Reason = reason.String
		record.BlockedBy = blockedBy.String
		if parsed, ok := dbtime.ParseStoredTimestamp(blockedAt.String); ok {
			record.BlockedAt = parsed.UTC().Format(time.RFC3339)
		} else {
			record.BlockedAt = blockedAt.String
		}
		if expiresAt.Valid {
			if parsed, ok := dbtime.ParseStoredTimestamp(expiresAt.String); ok {
				formatted := parsed.UTC().Format(time.RFC3339)
				record.ExpiresAt = &formatted
				if activeOnly && !parsed.After(now) {
					continue
				}
			}
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}

func expiredIPBlockIDs(ctx context.Context, db *database.Store, now time.Time) ([]int64, error) {
	rows, err := database.QueryContext(ctx, db, database.TimeoutSimpleSelect, `SELECT id, expires_at FROM server_blocklists WHERE expires_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close expired IP block rows: %v", err)
		}
	}()
	var ids []int64
	for rows.Next() {
		var id int64
		var expiresAt string
		if err := rows.Scan(&id, &expiresAt); err != nil {
			return nil, err
		}
		if expiry, ok := dbtime.ParseStoredTimestamp(expiresAt); ok && !expiry.After(now) {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

func classifyIPBlockValue(value string) (string, error) {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		if prefix != prefix.Masked() {
			return "", fmt.Errorf("CIDR must have host bits cleared")
		}
		return "cidr", nil
	}
	if _, err := netip.ParseAddr(value); err != nil {
		return "", fmt.Errorf("a valid IP address or CIDR is required")
	}
	return "ip", nil
}

func parseBlockExpiry(value, blockType string) (interface{}, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		switch blockType {
		case "temporary":
			return dbtime.FormatSQLTimestamp(time.Now().Add(time.Hour)), nil
		case "extended":
			return dbtime.FormatSQLTimestamp(time.Now().Add(24 * time.Hour)), nil
		default:
			return nil, nil
		}
	}
	var expires time.Time
	var err error
	if expires, err = time.Parse(time.RFC3339, value); err != nil {
		expires, err = time.ParseInLocation("2006-01-02T15:04", value, time.Local)
	}
	if err != nil || !expires.After(time.Now()) {
		return nil, fmt.Errorf("expiry must be a future RFC 3339 timestamp or local date and time")
	}
	if blockType == "permanent" {
		return nil, fmt.Errorf("permanent blocks cannot have an expiry")
	}
	return dbtime.FormatSQLTimestamp(expires), nil
}

func reqctxString(r *http.Request, key string) string {
	value, _ := reqctx.GetValue(r.Context(), key)
	username, _ := value.(string)
	return username
}
