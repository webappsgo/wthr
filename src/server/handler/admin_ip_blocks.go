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
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

type ipBlockRecord = route.IPBlock

type blockedIPPageRecord struct {
	Block  ipBlockRecord
	Path   string
	Active bool
}

// ShowAdminBlockedIPsPage renders active runtime IP blocks and their actions.
func ShowAdminBlockedIPsPage(w http.ResponseWriter, r *http.Request) {
	records, err := readIPBlocks(r.Context(), database.GetServerStore(), false)
	if err != nil {
		InternalErrorCause(w, r, "load blocked IPs page", err)
		return
	}
	blocks := make([]blockedIPPageRecord, 0, len(records))
	history := make([]blockedIPPageRecord, 0, len(records))
	var selected *blockedIPPageRecord
	wanted := strings.ReplaceAll(chi.URLParam(r, "ip"), "_", "/")
	for _, record := range records {
		value := record.IP
		if value == "" {
			value = record.CIDR
		}
		active := !record.History
		if record.ExpiresAt != nil {
			if expiry, parseErr := time.Parse(time.RFC3339, *record.ExpiresAt); parseErr == nil && !expiry.After(time.Now()) {
				active = false
			}
		}
		pageRecord := blockedIPPageRecord{Block: record, Path: strings.ReplaceAll(value, "/", "_"), Active: active}
		if active {
			blocks = append(blocks, pageRecord)
		} else {
			history = append(history, pageRecord)
		}
		if wanted != "" && (record.IP == wanted || record.CIDR == wanted) {
			selected = &pageRecord
		}
	}
	if wanted != "" && selected == nil {
		http.NotFound(w, r)
		return
	}
	title := Translate(r, "admin.firewall.blocklist_heading")
	var relatedEvents []service.AuditEvent
	auditURL := ""
	if selected != nil {
		value := selected.Block.IP
		if value == "" {
			value = selected.Block.CIDR
		}
		relatedEvents = readIPBlockAuditEvents(value)
		auditURL = adminPagePath(r, "/logs/audit") + "?q=" + url.QueryEscape(value)
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_blocked_ips.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title": title, "Blocks": blocks, "History": history, "Block": selected, "RelatedEvents": relatedEvents, "AuditURL": auditURL, "flash": TakeFlash(w, r),
	}))
}

func readIPBlockAuditEvents(value string) []service.AuditEvent {
	if value == "" {
		return nil
	}
	handler := NewLogsHandler(paths.GetLogDir())
	events, _, err := handler.readAuditLogs(filepath.Join(handler.logsDir, handler.auditFile), -1, 0, "", "", "", "")
	if err != nil {
		return nil
	}
	related := make([]service.AuditEvent, 0)
	for _, event := range events {
		if event.Target == nil || event.Target.ID != value {
			continue
		}
		switch event.Event {
		case "security.ip_blocked", "security.ip_unblocked", "security.ip_block_extended":
			related = append(related, event)
		}
	}
	return related
}

// ListIPBlocks returns active and expired IP/CIDR block records for admins.
func ListIPBlocks(w http.ResponseWriter, r *http.Request) {
	records, err := readIPBlocks(r.Context(), database.GetServerStore(), false)
	if err != nil {
		InternalErrorCause(w, r, "process admin IP block request", err)
		return
	}
	current := make([]ipBlockRecord, 0, len(records))
	for _, record := range records {
		if !record.History {
			current = append(current, record)
		}
	}
	RespondData(w, r, current)
}

// GetIPBlock returns one block record matching an IP address or CIDR.
func GetIPBlock(w http.ResponseWriter, r *http.Request) {
	value := strings.ReplaceAll(chi.URLParam(r, "ip"), "_", "/")
	records, err := readIPBlocks(r.Context(), database.GetServerStore(), false)
	if err != nil {
		InternalErrorCause(w, r, "process admin IP block request", err)
		return
	}
	for _, record := range records {
		if !record.History && (record.IP == value || record.CIDR == value) {
			RespondData(w, r, record)
			return
		}
	}
	RespondError(w, r, http.StatusNotFound, "IP_BLOCK_NOT_FOUND", Translate(r, "errors.not_found"))
}

// CreateIPBlock adds a manual IP or CIDR block from a browser form or JSON API.
func CreateIPBlock(w http.ResponseWriter, r *http.Request) {
	var input route.IPBlockCreateRequest
	blockType := "permanent"
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		input = route.IPBlockCreateRequest{IP: r.PostForm.Get("ip"), Reason: r.PostForm.Get("reason"), Duration: r.PostForm.Get("duration")}
	} else if !DecodeAndValidate(w, r, &input) {
		return
	}
	value := strings.TrimSpace(input.IP)
	kind, err := classifyIPBlockValue(value)
	reason := strings.TrimSpace(input.Reason)
	if reason == "" {
		reason = "manual"
	}
	if err == nil && len(reason) > 500 {
		err = fmt.Errorf("reason must be 500 characters or fewer")
	}
	var expiresAt interface{}
	if err == nil {
		if input.Duration != "" {
			blockType = "temporary"
			duration, durationErr := parseBlockDuration(input.Duration)
			if durationErr != nil {
				err = durationErr
			} else {
				expiresAt = dbtime.FormatSQLTimestamp(time.Now().Add(duration))
			}
		} else {
			blockType = "permanent"
		}
	}
	db := database.GetServerStore()
	internalFailure := false
	if err == nil && db == nil {
		err = fmt.Errorf("server database is not available")
		internalFailure = true
	}
	if err == nil {
		var exists int
		checkErr := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect,
			`SELECT COUNT(*) FROM server_blocklists WHERE type = ? AND value = ? AND source != 'released' AND (expires_at IS NULL OR expires_at > CURRENT_TIMESTAMP)`, kind, value).Scan(&exists)
		if checkErr != nil {
			err = checkErr
			internalFailure = true
		} else if exists > 0 {
			err = fmt.Errorf("an active block already exists for this address")
		}
	}
	if err == nil {
		adminName := reqctxString(r, "admin_username")
		_, err = database.ExecContext(r.Context(), db, database.TimeoutWrite,
			`INSERT INTO server_blocklists (type, value, reason, source, added_by, expires_at, block_type, offense_count, auto_blocked, blocked_by)
			 VALUES (?, ?, ?, 'manual', ?, ?, ?, 0, 0, ?)`,
			kind, value, reason, adminName, expiresAt, blockType, adminName)
		if err == nil {
			logSecurityAudit(r, "security.ip_blocked", value, "")
		} else {
			internalFailure = true
		}
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	if err != nil {
		if internalFailure {
			InternalErrorCause(w, r, "create admin IP block", err)
			return
		}
		status := http.StatusUnprocessableEntity
		message := Translate(r, "errors.validation_failed")
		if strings.Contains(err.Error(), "active block already exists") {
			status = http.StatusConflict
			message = Translate(r, "errors.invalid_request")
		}
		RespondError(w, r, status, "IP_BLOCK_INVALID", message)
		return
	}
	for _, record := range mustReadIPBlocks(r, database.GetServerStore()) {
		if record.IP == value || record.CIDR == value {
			RespondCreatedData(w, r, route.IPBlockCreatedResponse{
				ID: value, Message: "IP block added", IP: record.IP, CIDR: record.CIDR,
				Type: record.Type, Reason: record.Reason, BlockedAt: record.BlockedAt,
				ExpiresAt: record.ExpiresAt, OffenseCount: record.OffenseCount,
				AutoBlocked: record.AutoBlocked, BlockedBy: record.BlockedBy,
			})
			return
		}
	}
	InternalError(w, r, Translate(r, "errors.common.internal_error"))
}

// DeleteIPBlock removes a block by its IP/CIDR value or numeric database ID.
func DeleteIPBlock(w http.ResponseWriter, r *http.Request) {
	db := database.GetServerStore()
	value := strings.ReplaceAll(chi.URLParam(r, "ip"), "_", "/")
	var removed int64
	var err error
	internalFailure := false
	if db == nil {
		err = fmt.Errorf("server database is not available")
		internalFailure = true
	} else {
		selector := value
		if id, parseErr := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64); parseErr == nil {
			selector = strconv.FormatInt(id, 10)
		}
		var archived int
		archived, err = archiveIPBlocks(r.Context(), db, value, chi.URLParam(r, "id"), AdminUsername(r))
		if err == nil {
			removed = int64(archived)
		}
		value = selector
	}
	if err != nil && db != nil {
		internalFailure = true
	}
	if err == nil {
		if removed == 0 {
			err = fmt.Errorf("blocked IP address was not found")
		} else {
			logSecurityAudit(r, "security.ip_unblocked", value, "unblocked_by=admin")
		}
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	if err != nil {
		if internalFailure {
			InternalErrorCause(w, r, "delete admin IP block", err)
			return
		}
		RespondError(w, r, http.StatusNotFound, "IP_BLOCK_NOT_FOUND", Translate(r, "errors.not_found"))
		return
	}
	RespondSuccess(w, r, "IP block removed")
}

// UpdateIPBlock extends a temporary block or makes it permanent.
func UpdateIPBlock(w http.ResponseWriter, r *http.Request) {
	var input route.IPBlockUpdateRequest
	formSubmission := wantsFormSubmission(r)
	if formSubmission {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/permanent") {
			permanent := true
			input.Permanent = &permanent
		} else {
			input.Extend = r.PostForm.Get("duration")
		}
	} else if !DecodeAndValidate(w, r, &input) {
		return
	}
	if (input.Extend == "") == (input.Permanent == nil || !*input.Permanent) {
		if formSubmission {
			redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips/"+chi.URLParam(r, "ip")), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("provide exactly one block update action"))
			return
		}
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	value := strings.ReplaceAll(chi.URLParam(r, "ip"), "_", "/")
	kind, err := classifyIPBlockValue(value)
	if err != nil {
		if formSubmission {
			redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips/"+chi.URLParam(r, "ip")), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	db := database.GetServerStore()
	if db == nil {
		if formSubmission {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
			return
		}
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	var expiry interface{}
	blockType := "permanent"
	if input.Extend != "" {
		duration, parseErr := parseBlockDuration(input.Extend)
		if parseErr != nil {
			if formSubmission {
				redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips/"+chi.URLParam(r, "ip")), "flash.settings_saved", "flash.settings_save_failed", parseErr)
				return
			}
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
		var current sql.NullString
		if err = database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT expires_at FROM server_blocklists WHERE type = ? AND value = ? AND source != 'released' ORDER BY id DESC LIMIT 1`, kind, value).Scan(&current); err != nil {
			if formSubmission {
				redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", err)
				return
			}
			RespondError(w, r, http.StatusNotFound, "IP_BLOCK_NOT_FOUND", Translate(r, "errors.not_found"))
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
		if formSubmission {
			InternalErrorCause(w, r, "process admin IP block request", err)
			return
		}
		InternalErrorCause(w, r, "process admin IP block request", err)
		return
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		if formSubmission {
			redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("blocked IP address was not found"))
			return
		}
		RespondError(w, r, http.StatusNotFound, "IP_BLOCK_NOT_FOUND", Translate(r, "errors.not_found"))
		return
	}
	newExpiry := "never"
	if expiry != nil {
		newExpiry = fmt.Sprint(expiry)
	}
	logSecurityAudit(r, "security.ip_block_extended", value, "new_expiry="+newExpiry)
	if formSubmission {
		redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips/"+chi.URLParam(r, "ip")), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	for _, record := range mustReadIPBlocks(r, db) {
		if record.IP == value || record.CIDR == value {
			RespondData(w, r, record)
			return
		}
	}
	InternalError(w, r, Translate(r, "errors.common.internal_error"))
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
	var input route.IPBlockBulkRequest
	formSubmission := wantsFormSubmission(r)
	if formSubmission {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		input.Action = r.PostForm.Get("action")
		input.IPs = r.PostForm["ip"]
	} else if !DecodeAndValidate(w, r, &input) {
		return
	}
	if input.Action != "unblock" || len(input.IPs) < 1 || len(input.IPs) > 500 {
		if formSubmission {
			redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("action must be unblock and include 1 to 500 IP values"))
			return
		}
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	db := database.GetServerStore()
	if db == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	notFound := make([]string, 0)
	removed := 0
	for _, raw := range input.IPs {
		value := strings.ReplaceAll(strings.TrimSpace(raw), "_", "/")
		_, err := classifyIPBlockValue(value)
		if err != nil {
			if formSubmission {
				redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("each entry must be a valid IP or CIDR"))
				return
			}
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
		archived, err := archiveIPBlocks(r.Context(), db, value, "", AdminUsername(r))
		if err != nil {
			if formSubmission {
				InternalErrorCause(w, r, "process admin IP block request", err)
				return
			}
			InternalErrorCause(w, r, "process admin IP block request", err)
			return
		}
		if archived == 0 {
			notFound = append(notFound, value)
		} else {
			removed += archived
			logSecurityAudit(r, "security.ip_unblocked", value, "unblocked_by=admin")
		}
	}
	if formSubmission {
		redirectAdminForm(w, r, adminPagePath(r, "/security/blocked-ips"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	RespondData(w, r, route.IPBlockBulkResponse{Unblocked: removed, NotFound: notFound})
}

// ExportIPBlocks downloads block records as CSV or JSON.
func ExportIPBlocks(w http.ResponseWriter, r *http.Request) {
	rows, err := readIPBlocks(r.Context(), database.GetServerStore(), true)
	if err != nil {
		InternalErrorCause(w, r, "process admin IP block request", err)
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		RespondError(w, r, http.StatusBadRequest, "INVALID_FORMAT", Translate(r, "errors.validation_failed"))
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

func archiveIPBlocks(ctx context.Context, db *database.Store, value, idParam, releasedBy string) (int, error) {
	query := `SELECT id FROM server_blocklists WHERE type IN ('ip', 'cidr') AND value = ?`
	args := []interface{}{value}
	if id, err := strconv.ParseInt(idParam, 10, 64); err == nil {
		query = `SELECT id FROM server_blocklists WHERE type IN ('ip', 'cidr') AND id = ?`
		args = []interface{}{id}
	}
	rows, err := database.QueryContext(ctx, db, database.TimeoutSimpleSelect, query, args...)
	if err != nil {
		return 0, err
	}
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	archived := 0
	for _, id := range ids {
		moved, err := service.ArchiveIPBlock(ctx, db, id, releasedBy, time.Now().UTC())
		if err != nil {
			return archived, err
		}
		if moved {
			archived++
		}
	}
	return archived, nil
}

// PurgeExpiredIPBlocks removes expired block records from the audit table.
func PurgeExpiredIPBlocks(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err != nil || r.PostForm.Get("confirm") != "true" {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, adminPagePath(r, "/security/blocked-ips"), http.StatusSeeOther)
			return
		}
	}
	db := database.GetServerStore()
	if db == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	expiredIDs, err := expiredIPBlockIDs(r.Context(), db, time.Now())
	if err != nil {
		InternalErrorCause(w, r, "process admin IP block request", err)
		return
	}
	var removed int64
	for _, id := range expiredIDs {
		result, err := database.ExecContext(r.Context(), db, database.TimeoutWrite, `DELETE FROM server_blocklists WHERE id = ?`, id)
		if err != nil {
			InternalErrorCause(w, r, "process admin IP block request", err)
			return
		}
		count, _ := result.RowsAffected()
		removed += count
	}
	logSecurityAudit(r, "security.expired_ip_blocks_purged", "", fmt.Sprintf("count=%d", removed))
	RespondSuccess(w, r, "Expired IP blocks purged", route.IPBlockPurgeResponse{Removed: removed})
}

func readIPBlocks(ctx context.Context, db *database.Store, activeOnly bool) ([]ipBlockRecord, error) {
	if db == nil {
		return nil, fmt.Errorf("server database is not available")
	}
	rows, err := database.QueryContext(ctx, db, database.TimeoutSimpleSelect,
		`SELECT id, type, value, reason, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by, history
		 FROM (
			SELECT id, type, value, reason, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by, 0 AS history
			FROM server_blocklists WHERE type IN ('ip', 'cidr')
			UNION ALL
			SELECT id, type, value, reason, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by, 1 AS history
			FROM server_blocklist_history WHERE type IN ('ip', 'cidr')
		 ) ORDER BY added_at DESC, id DESC`)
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
		if err := rows.Scan(&record.ID, &kind, &value, &reason, &blockedAt, &expiresAt, &record.Type, &record.OffenseCount, &record.AutoBlocked, &blockedBy, &record.History); err != nil {
			return nil, err
		}
		if activeOnly && record.History {
			continue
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
	rows, err := database.QueryContext(ctx, db, database.TimeoutSimpleSelect, `SELECT id, expires_at FROM server_blocklists WHERE type IN ('ip', 'cidr') AND block_type != 'permanent' AND expires_at IS NOT NULL`)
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

func reqctxString(r *http.Request, key string) string {
	value, _ := reqctx.GetValue(r.Context(), key)
	username, _ := value.(string)
	return username
}
