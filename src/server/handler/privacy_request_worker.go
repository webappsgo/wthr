package handler

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/util"
)

// ProcessPrivacyRequests claims queued export and deletion jobs and runs their
// state transitions. The scheduler calls it with a stable node identifier.
func (h *PrivacyRequestHandler) ProcessPrivacyRequests(ctx context.Context, workerID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if workerID == "" {
		return errors.New("privacy request worker identity is required")
	}
	if err := h.ensurePrivacySchema(ctx); err != nil {
		return err
	}
	now := time.Now().UTC()
	if err := h.recoverPrivacyLeases(ctx, now); err != nil {
		return err
	}
	ids, err := h.pendingPrivacyRequests(ctx, now, 20)
	if err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		job, claimed, err := h.claimPrivacyRequest(ctx, id, workerID, time.Now().UTC())
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if !claimed {
			continue
		}
		if err := h.runPrivacyRequest(ctx, job); err != nil {
			if updateErr := h.failOrRetryPrivacyRequest(ctx, job, "processing_failed", time.Now().UTC()); updateErr != nil {
				failures = append(failures, updateErr)
			}
		}
	}
	return errors.Join(failures...)
}

// CleanupPrivacyRequests expires downloads and removes terminal request
// metadata on the dedicated daily scheduler task.
func (h *PrivacyRequestHandler) CleanupPrivacyRequests(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := h.ensurePrivacySchema(ctx); err != nil {
		return err
	}
	return h.cleanupPrivacyRequests(ctx, time.Now().UTC())
}

func (h *PrivacyRequestHandler) recoverPrivacyLeases(ctx context.Context, now time.Time) error {
	stale := now.Add(-privacyJobLease)
	_, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`UPDATE privacy_data_requests SET status='queued',claimed_at=NULL,claimed_by=''
		 WHERE status='processing' AND claimed_at < ? AND attempts < ?`, stale, privacyMaxAttempts)
	if err != nil {
		return err
	}
	_, err = database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`UPDATE privacy_data_requests SET status='failed',error_code='worker_lost',terminal_at=?,status_capability_expires_at=?
		 WHERE status='processing' AND claimed_at < ? AND attempts >= ?`, now, now.Add(privacyMetadataKeep), stale, privacyMaxAttempts)
	return err
}

func (h *PrivacyRequestHandler) pendingPrivacyRequests(ctx context.Context, now time.Time, limit int) ([]string, error) {
	query := `SELECT id FROM privacy_data_requests WHERE status='queued' AND available_at <= ? ORDER BY queued_at LIMIT ?`
	if privacyIsMSSQL(h.Users.Dialect()) {
		query = `SELECT id FROM privacy_data_requests WHERE status='queued' AND available_at <= ? ORDER BY queued_at OFFSET 0 ROWS FETCH NEXT ? ROWS ONLY`
	}
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect,
		query, now, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (h *PrivacyRequestHandler) claimPrivacyRequest(ctx context.Context, id, workerID string, now time.Time) (privacyRequest, bool, error) {
	var item privacyRequest
	err := database.WithTransaction(ctx, h.Users, func(tx *sql.Tx) error {
		var userID int64
		var kind, status string
		if err := tx.QueryRowContext(ctx, `SELECT user_id,kind,status,subject_id,queued_at,available_at,attempts FROM privacy_data_requests WHERE id=?`, id).
			Scan(&userID, &kind, &status, &item.SubjectID, &item.QueuedAt, &item.AvailableAt, &item.Attempts); err != nil {
			return err
		}
		if status != "queued" || item.AvailableAt.After(now) {
			return sql.ErrNoRows
		}
		result, err := tx.ExecContext(ctx, `UPDATE privacy_data_requests SET status='processing',claimed_at=?,claimed_by=?,attempts=attempts+1 WHERE id=? AND status='queued' AND available_at<=?`, now, workerID, id, now)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count != 1 {
			return sql.ErrNoRows
		}
		item.ID, item.Kind, item.Status, item.UserID, item.Attempts, item.ClaimedBy = id, kind, "processing", userID, item.Attempts+1, workerID
		item.QueuedAt = item.QueuedAt.UTC()
		item.AvailableAt = item.AvailableAt.UTC()
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return privacyRequest{}, false, nil
	}
	if err != nil {
		return privacyRequest{}, false, err
	}
	return item, true, nil
}

func (h *PrivacyRequestHandler) runPrivacyRequest(ctx context.Context, request privacyRequest) error {
	switch request.Kind {
	case "export":
		return h.processPrivacyExport(ctx, request)
	case "delete":
		return h.processPrivacyDeletion(ctx, request)
	default:
		return errors.New("unknown privacy request type")
	}
}

func (h *PrivacyRequestHandler) failOrRetryPrivacyRequest(ctx context.Context, request privacyRequest, code string, now time.Time) error {
	if request.Attempts < privacyMaxAttempts {
		_, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
			`UPDATE privacy_data_requests SET status='queued',available_at=?,claimed_at=NULL,claimed_by='',error_code=? WHERE id=? AND status='processing' AND claimed_by=?`,
			now.Add(privacyRetryDelay(request.Attempts)), code, request.ID, request.ClaimedBy)
		return err
	}
	_, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`UPDATE privacy_data_requests SET status='failed',error_code=?,terminal_at=?,status_capability_expires_at=?,claimed_at=NULL,claimed_by='' WHERE id=? AND status='processing' AND claimed_by=?`,
		code, now, now.Add(privacyMetadataKeep), request.ID, request.ClaimedBy)
	if err == nil {
		logPrivacyEvent(nil, request.SubjectID, "compliance.data_request_failed", request.ID, "failed", 0)
	}
	return err
}

func privacyRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := time.Minute
	for index := 1; index < attempt && delay < privacyRetryMaxDelay; index++ {
		if delay > privacyRetryMaxDelay/2 {
			return privacyRetryMaxDelay
		}
		delay *= 2
	}
	if delay > privacyRetryMaxDelay {
		return privacyRetryMaxDelay
	}
	return delay
}

func (h *PrivacyRequestHandler) processPrivacyDeletion(ctx context.Context, request privacyRequest) error {
	now := time.Now().UTC()
	var deletedCount int64
	var deletedUserID int64
	err := database.WithTransaction(ctx, h.Users, func(tx *sql.Tx) error {
		var userID int64
		if err := tx.QueryRowContext(ctx, `SELECT user_id FROM privacy_data_requests WHERE id=? AND kind='delete' AND status='processing' AND claimed_by=?`, request.ID, request.ClaimedBy).Scan(&userID); err != nil {
			return err
		}
		deletedUserID = userID
		queries := []struct {
			query string
			args  []interface{}
		}{
			{`UPDATE user_invites SET invited_by=NULL WHERE invited_by=?`, []interface{}{userID}},
			{`UPDATE user_invites SET used_by=NULL WHERE used_by=?`, []interface{}{userID}},
			{`DELETE FROM user_saml_sessions WHERE session_id IN (SELECT id FROM user_sessions WHERE user_id=?)`, []interface{}{userID}},
			{`DELETE FROM user_sessions WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_weather_alert_history WHERE user_id=? OR location_id IN (SELECT id FROM user_saved_locations WHERE user_id=?)`, []interface{}{userID, userID}},
			{`DELETE FROM user_weather_alerts WHERE location_id IN (SELECT id FROM user_saved_locations WHERE user_id=?)`, []interface{}{userID}},
			{`DELETE FROM user_saved_locations WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_notifications WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_notification_preferences WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_notification_channel_preferences WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM notification_subscriptions WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM recovery_keys WHERE user_type='user' AND user_id=?`, []interface{}{userID}},
			{`DELETE FROM recovery_acknowledgements WHERE user_type='user' AND user_id=?`, []interface{}{userID}},
			{`DELETE FROM totp_secrets WHERE user_type='user' AND user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_consents WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_preferences WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_oidc_mappings WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_ldap_mappings WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_saml_mappings WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM email_verifications WHERE user_type='user' AND user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_activations WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM password_resets WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM user_activity_log WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM privacy_reauth_proofs WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM privacy_reauth_challenges WHERE user_id=?`, []interface{}{userID}},
			{`DELETE FROM passkey_public_ids WHERE passkey_id IN (SELECT id FROM passkeys WHERE user_type='user' AND user_id=?)`, []interface{}{userID}},
			{`DELETE FROM passkeys WHERE user_type='user' AND user_id=?`, []interface{}{userID}},
			{`DELETE FROM tokens WHERE owner_type='user' AND owner_id=?`, []interface{}{userID}},
			{`DELETE FROM users WHERE id=?`, []interface{}{userID}},
		}
		for _, item := range queries {
			result, err := tx.ExecContext(ctx, item.query, item.args...)
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			deletedCount += count
		}
		if _, err := tx.ExecContext(ctx, `UPDATE privacy_data_requests SET user_id=0 WHERE user_id=? AND id<>?`, userID, request.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE privacy_data_requests SET user_id=0,status='completed',terminal_at=?,status_capability_expires_at=?,claimed_at=NULL,claimed_by='',error_code='' WHERE id=? AND status='processing' AND claimed_by=?`,
			now, now.Add(privacyMetadataKeep), request.ID, request.ClaimedBy)
		if err != nil {
			return err
		}
		return nil
	})
	if err == nil {
		if cleanupErr := removeUserAvatarAssets(h.avatarStorageDirectory(), deletedUserID); cleanupErr != nil {
			log.Printf("WARNING: failed to remove avatar assets after privacy deletion request %s: %v", request.ID, cleanupErr)
		}
		logPrivacyEvent(nil, request.SubjectID, "compliance.data_deletion_completed", request.ID, "completed", deletedCount)
	}
	return err
}

func (h *PrivacyRequestHandler) cleanupPrivacyRequests(ctx context.Context, now time.Time) error {
	return h.cleanupPrivacyRequestsAt(ctx, now, filepath.Join(paths.GetDataDir(), "privacy-exports"))
}

func (h *PrivacyRequestHandler) cleanupPrivacyRequestsAt(ctx context.Context, now time.Time, root string) error {
	cutoff := now.Add(-privacyExportRetention)
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect,
		`SELECT id,file_path FROM privacy_data_requests WHERE kind='export' AND status='ready' AND ready_at <= ?`, cutoff)
	if err != nil {
		return err
	}
	type expiredFile struct{ id, path string }
	var expired []expiredFile
	for rows.Next() {
		var file expiredFile
		if err := rows.Scan(&file.id, &file.path); err != nil {
			_ = rows.Close()
			return err
		}
		expired = append(expired, file)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, file := range expired {
		if file.path != "" && privacyPathWithin(root, file.path) {
			if err := os.Remove(file.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if _, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
			`UPDATE privacy_data_requests SET status='expired',file_path='',terminal_at=?,status_capability_expires_at=? WHERE id=? AND status='ready'`, now, now.Add(privacyMetadataKeep), file.id); err != nil {
			return err
		}
	}
	if _, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`DELETE FROM privacy_data_requests WHERE terminal_at IS NOT NULL AND terminal_at <= ?`, now.Add(-privacyMetadataKeep)); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`DELETE FROM privacy_reauth_proofs WHERE expires_at <= ? OR used_at IS NOT NULL`, now); err != nil {
		return err
	}
	_, err = database.ExecContext(ctx, h.Users, database.TimeoutWrite, `DELETE FROM privacy_reauth_challenges WHERE expires_at <= ?`, now)
	return err
}

type privacyExportDocument struct {
	Format        int                                 `json:"format"`
	GeneratedAt   time.Time                           `json:"generated_at"`
	Account       map[string]interface{}              `json:"account"`
	ProfileAssets []map[string]interface{}            `json:"profile_assets"`
	Consent       []map[string]interface{}            `json:"consent_history"`
	Preferences   []map[string]interface{}            `json:"account_preferences"`
	Resources     map[string][]map[string]interface{} `json:"resources"`
}

func (h *PrivacyRequestHandler) processPrivacyExport(ctx context.Context, request privacyRequest) error {
	document, err := h.collectPrivacyExport(ctx, request.UserID)
	if err != nil {
		return err
	}
	document.Format = 1
	document.GeneratedAt = time.Now().UTC()
	plaintext, err := json.Marshal(document)
	if err != nil {
		return err
	}
	ciphertext, err := encryptPrivacyExport(privacyEncryptionKey(), string(plaintext))
	if err != nil {
		return err
	}
	directory := filepath.Join(paths.GetDataDir(), "privacy-exports")
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	if err := os.Chmod(directory, 0700); err != nil {
		return err
	}
	path := filepath.Join(directory, request.ID+".json.enc")
	if err := os.WriteFile(path, []byte(ciphertext), 0600); err != nil {
		return err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = os.Remove(path)
		return err
	}
	now := time.Now().UTC()
	if _, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`UPDATE privacy_data_requests SET status='ready',file_path=?,export_bytes=?,ready_at=?,claimed_at=NULL,claimed_by='',error_code='' WHERE id=? AND status='processing' AND claimed_by=?`,
		path, len(plaintext), now, now, request.ID, request.ClaimedBy); err != nil {
		_ = os.Remove(path)
		return err
	}
	logPrivacyEvent(nil, request.SubjectID, "compliance.data_export_ready", request.ID, "ready", int64(len(plaintext)))
	return nil
}

func encryptPrivacyExport(key, plaintext string) (string, error) {
	return util.EncryptAtRest(key, plaintext)
}

func (h *PrivacyRequestHandler) collectPrivacyExport(ctx context.Context, userID int64) (privacyExportDocument, error) {
	account, err := h.readPrivacyAccount(ctx, userID)
	if err != nil {
		return privacyExportDocument{}, err
	}
	doc := privacyExportDocument{Account: account, ProfileAssets: make([]map[string]interface{}, 0), Consent: make([]map[string]interface{}, 0), Preferences: make([]map[string]interface{}, 0), Resources: make(map[string][]map[string]interface{})}
	var avatarType, avatarURL sql.NullString
	if err := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect, `SELECT avatar_type,avatar_url FROM users WHERE id=?`, userID).Scan(&avatarType, &avatarURL); err != nil {
		return privacyExportDocument{}, err
	}
	if avatarType.Valid && avatarType.String == "upload" {
		expectedURL := fmt.Sprintf("/uploads/avatars/user_%d_original.png", userID)
		if !avatarURL.Valid || avatarURL.String != expectedURL {
			return privacyExportDocument{}, errors.New("stored user avatar path is invalid")
		}
		asset, err := readUserAvatarOriginal(h.avatarStorageDirectory(), userID)
		if err != nil {
			return privacyExportDocument{}, fmt.Errorf("read uploaded profile avatar: %w", err)
		}
		doc.ProfileAssets = append(doc.ProfileAssets, map[string]interface{}{"name": "avatar_original.png", "content_type": "image/png", "encoding": "base64", "data": base64.StdEncoding.EncodeToString(asset)})
	}
	tables, err := h.privacyOwnedTables(ctx)
	if err != nil {
		return privacyExportDocument{}, err
	}
	for _, owned := range tables {
		rows, err := h.readOwnedRows(ctx, owned, userID)
		if err != nil {
			return privacyExportDocument{}, err
		}
		switch h.privacyLogicalTable(owned.Table) {
		case "user_consents":
			doc.Consent = rows
		case "user_preferences":
			doc.Preferences = rows
		default:
			doc.Resources[h.privacyLogicalTable(owned.Table)] = rows
		}
	}
	return doc, nil
}

type privacyOwnedTable struct {
	Table        string
	OwnerColumns []string
}

func (h *PrivacyRequestHandler) readPrivacyAccount(ctx context.Context, userID int64) (map[string]interface{}, error) {
	columns, err := h.privacyColumns(ctx, "users")
	if err != nil {
		return nil, err
	}
	selectColumns := privacySafeColumns(columns)
	quoted := make([]string, len(selectColumns))
	for index, column := range selectColumns {
		quoted[index] = h.quotePrivacyIdentifier(column)
	}
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutComplexSelect, `SELECT `+strings.Join(quoted, ",")+` FROM users WHERE id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, sql.ErrNoRows
	}
	return privacyRowMap(rows, selectColumns)
}

func privacySafeColumns(columns []string) []string {
	allowed := make([]string, 0, len(columns))
	for _, column := range columns {
		lower := strings.ToLower(column)
		if strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "hash") || strings.Contains(lower, "credential") || strings.Contains(lower, "recovery") || strings.Contains(lower, "private_key") {
			continue
		}
		allowed = append(allowed, column)
	}
	sort.Strings(allowed)
	return allowed
}

func (h *PrivacyRequestHandler) privacyOwnedTables(ctx context.Context) ([]privacyOwnedTable, error) {
	tableNames, err := h.privacyTableNames(ctx)
	if err != nil {
		return nil, err
	}
	owned := make([]privacyOwnedTable, 0)
	for _, table := range tableNames {
		logicalTable := h.privacyLogicalTable(table)
		if logicalTable == "users" || strings.Contains(strings.ToLower(logicalTable), "security_report") || strings.Contains(strings.ToLower(logicalTable), "abuse_report") || logicalTable == "audit_log" || strings.HasPrefix(logicalTable, "privacy_") {
			continue
		}
		columns, err := h.privacyColumns(ctx, table)
		if err != nil {
			return nil, err
		}
		ownerColumns, err := h.privacyOwnerColumns(ctx, table, columns)
		if err != nil {
			return nil, err
		}
		if len(ownerColumns) > 0 {
			owned = append(owned, privacyOwnedTable{Table: table, OwnerColumns: ownerColumns})
		}
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].Table < owned[j].Table })
	return owned, nil
}

func (h *PrivacyRequestHandler) privacyLogicalTable(table string) string {
	prefix := database.RemoteDatabaseTablePrefix(h.Users.DB())
	if prefix != "" && strings.HasPrefix(strings.ToLower(table), prefix) {
		return table[len(prefix):]
	}
	return table
}

func privacyIsMSSQL(dialect string) bool {
	dialect = strings.ToLower(dialect)
	return dialect == "mssql" || dialect == "sqlserver"
}

func (h *PrivacyRequestHandler) privacyTableNames(ctx context.Context) ([]string, error) {
	query := ""
	switch strings.ToLower(h.Users.Dialect()) {
	case "sqlite", "sqlite3":
		query = `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`
	case "mysql", "mariadb":
		query = `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE()`
	case "postgres", "postgresql":
		query = `SELECT table_name FROM information_schema.tables WHERE table_schema=current_schema()`
	case "mssql", "sqlserver":
		query = `SELECT table_name FROM information_schema.tables WHERE table_schema=SCHEMA_NAME()`
	default:
		return nil, fmt.Errorf("unsupported database dialect for personal data export")
	}
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return nil, err
		}
		tables = append(tables, table)
	}
	return tables, rows.Err()
}

func (h *PrivacyRequestHandler) privacyColumns(ctx context.Context, table string) ([]string, error) {
	var query string
	dialect := strings.ToLower(h.Users.Dialect())
	physicalTable := h.privacyPhysicalTable(table)
	switch dialect {
	case "sqlite", "sqlite3":
		query = `PRAGMA table_info(` + h.quotePrivacyIdentifier(physicalTable) + `)`
	case "mysql", "mariadb":
		query = `SELECT column_name FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? ORDER BY ordinal_position`
	case "postgres", "postgresql":
		query = `SELECT column_name FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=? ORDER BY ordinal_position`
	case "mssql", "sqlserver":
		query = `SELECT column_name FROM information_schema.columns WHERE table_schema=SCHEMA_NAME() AND table_name=? ORDER BY ordinal_position`
	default:
		return nil, errors.New("unsupported database dialect for personal data export")
	}
	var rows *sql.Rows
	var err error
	if strings.HasPrefix(strings.ToLower(h.Users.Dialect()), "sqlite") {
		rows, err = database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect, query)
	} else {
		rows, err = database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect, query, physicalTable)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns := make([]string, 0)
	for rows.Next() {
		if strings.HasPrefix(strings.ToLower(h.Users.Dialect()), "sqlite") {
			var cid int
			var name, dataType string
			var notNull, primary int
			var defaultValue interface{}
			if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primary); err != nil {
				return nil, err
			}
			columns = append(columns, name)
		} else {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			columns = append(columns, name)
		}
	}
	return columns, rows.Err()
}

func (h *PrivacyRequestHandler) privacyOwnerColumns(ctx context.Context, table string, columns []string) ([]string, error) {
	if strings.HasPrefix(strings.ToLower(h.Users.Dialect()), "sqlite") {
		rows, err := database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect, `PRAGMA foreign_key_list(`+h.quotePrivacyIdentifier(table)+`)`)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		var owners []string
		for rows.Next() {
			var id, sequence int
			var referenced, from, to, onUpdate, onDelete, match string
			if err := rows.Scan(&id, &sequence, &referenced, &from, &to, &onUpdate, &onDelete, &match); err != nil {
				return nil, err
			}
			if referenced == "users" && to == "id" {
				owners = append(owners, from)
			}
		}
		return owners, rows.Err()
	}
	// Explicit owner columns are included only when the database catalog confirms
	// an actual foreign key back to users.id.
	dialect := strings.ToLower(h.Users.Dialect())
	query, err := privacyOwnerColumnsQuery(dialect)
	if err != nil {
		return nil, err
	}
	userTable := h.privacyPhysicalTable("users")
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutComplexSelect, query, h.privacyPhysicalTable(table), userTable)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var owners []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		owners = append(owners, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return owners, nil
}

func privacyOwnerColumnsQuery(dialect string) (string, error) {
	switch dialect {
	case "mysql", "mariadb":
		return `SELECT kcu.column_name FROM information_schema.key_column_usage kcu WHERE kcu.table_schema=DATABASE() AND kcu.table_name=? AND kcu.referenced_table_name=? AND kcu.referenced_column_name='id'`, nil
	case "postgres", "postgresql":
		return `SELECT child_column.attname
			FROM pg_constraint constraint_row
			JOIN pg_class child_table ON child_table.oid=constraint_row.conrelid
			JOIN pg_namespace child_schema ON child_schema.oid=child_table.relnamespace
			JOIN pg_class parent_table ON parent_table.oid=constraint_row.confrelid
			JOIN pg_namespace parent_schema ON parent_schema.oid=parent_table.relnamespace
			JOIN LATERAL generate_subscripts(constraint_row.conkey,1) key_position(position) ON TRUE
			JOIN pg_attribute child_column ON child_column.attrelid=child_table.oid AND child_column.attnum=constraint_row.conkey[key_position.position]
			JOIN pg_attribute parent_column ON parent_column.attrelid=parent_table.oid AND parent_column.attnum=constraint_row.confkey[key_position.position]
			WHERE constraint_row.contype='f' AND child_schema.nspname=current_schema() AND parent_schema.nspname=current_schema()
			AND child_table.relname=? AND parent_table.relname=? AND parent_column.attname='id'`, nil
	case "mssql", "sqlserver":
		return `SELECT child_column.name
			FROM sys.foreign_key_columns foreign_key_column
			JOIN sys.foreign_keys foreign_key ON foreign_key.object_id=foreign_key_column.constraint_object_id
			JOIN sys.tables child_table ON child_table.object_id=foreign_key.parent_object_id
			JOIN sys.schemas child_schema ON child_schema.schema_id=child_table.schema_id
			JOIN sys.columns child_column ON child_column.object_id=child_table.object_id AND child_column.column_id=foreign_key_column.parent_column_id
			JOIN sys.tables parent_table ON parent_table.object_id=foreign_key.referenced_object_id
			JOIN sys.schemas parent_schema ON parent_schema.schema_id=parent_table.schema_id
			JOIN sys.columns parent_column ON parent_column.object_id=parent_table.object_id AND parent_column.column_id=foreign_key_column.referenced_column_id
			WHERE child_schema.name=SCHEMA_NAME() AND parent_schema.name=SCHEMA_NAME() AND child_table.name=? AND parent_table.name=? AND parent_column.name='id'`, nil
	default:
		return "", errors.New("unsupported database dialect for personal data export")
	}
}

func (h *PrivacyRequestHandler) privacyPhysicalTable(logical string) string {
	prefix := database.RemoteDatabaseTablePrefix(h.Users.DB())
	if prefix == "" || strings.HasPrefix(strings.ToLower(logical), prefix) {
		return logical
	}
	return prefix + logical
}

func (h *PrivacyRequestHandler) quotePrivacyIdentifier(identifier string) string {
	identifier = strings.ReplaceAll(identifier, `"`, `""`)
	switch strings.ToLower(h.Users.Dialect()) {
	case "mysql", "mariadb":
		return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
	case "mssql", "sqlserver":
		return "[" + strings.ReplaceAll(identifier, "]", "]]") + "]"
	default:
		return `"` + identifier + `"`
	}
}

func (h *PrivacyRequestHandler) readOwnedRows(ctx context.Context, owned privacyOwnedTable, userID int64) ([]map[string]interface{}, error) {
	columns, err := h.privacyColumns(ctx, owned.Table)
	if err != nil {
		return nil, err
	}
	columns = privacySafeColumns(columns)
	if len(columns) == 0 {
		return []map[string]interface{}{}, nil
	}
	selectColumns := make([]string, len(columns))
	for index, column := range columns {
		selectColumns[index] = h.quotePrivacyIdentifier(column)
	}
	conditions := make([]string, len(owned.OwnerColumns))
	args := make([]interface{}, len(owned.OwnerColumns))
	for index, column := range owned.OwnerColumns {
		conditions[index] = h.quotePrivacyIdentifier(column) + "=?"
		args[index] = userID
	}
	query := `SELECT ` + strings.Join(selectColumns, ",") + ` FROM ` + h.quotePrivacyIdentifier(owned.Table) + ` WHERE ` + strings.Join(conditions, " OR ")
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutComplexSelect, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]map[string]interface{}, 0)
	for rows.Next() {
		item, err := privacyRowMap(rows, columns)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func privacyRowMap(rows *sql.Rows, columns []string) (map[string]interface{}, error) {
	values := make([]interface{}, len(columns))
	valuePointers := make([]interface{}, len(columns))
	for index := range values {
		valuePointers[index] = &values[index]
	}
	if err := rows.Scan(valuePointers...); err != nil {
		return nil, err
	}
	item := make(map[string]interface{}, len(columns))
	for index, column := range columns {
		if bytes, ok := values[index].([]byte); ok {
			item[column] = string(bytes)
		} else {
			item[column] = values[index]
		}
	}
	return item, nil
}
