package handler

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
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
		`UPDATE privacy_requests SET status='queued',claimed_at=NULL,claimed_by=''
		 WHERE status='processing' AND claimed_at < ? AND attempts < ?`, stale.Unix(), privacyMaxAttempts)
	if err != nil {
		return err
	}
	_, err = database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`UPDATE privacy_requests SET status='failed',error_code='worker_lost',finished_at=?,status_expires_at=?,updated_at=?
		 WHERE status='processing' AND claimed_at < ? AND attempts >= ?`, now.Unix(), now.Add(privacyMetadataKeep).Unix(), now.Unix(), stale.Unix(), privacyMaxAttempts)
	return err
}

func (h *PrivacyRequestHandler) pendingPrivacyRequests(ctx context.Context, now time.Time, limit int) ([]string, error) {
	query := `SELECT id FROM privacy_requests WHERE status='queued' AND run_after <= ? ORDER BY created_at LIMIT ?`
	if privacyIsMSSQL(h.Users.Dialect()) {
		query = `SELECT id FROM privacy_requests WHERE status='queued' AND run_after <= ? ORDER BY created_at OFFSET 0 ROWS FETCH NEXT ? ROWS ONLY`
	}
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect,
		query, now.Unix(), limit)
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
		var userID sql.NullInt64
		var kind, status string
		var createdAt, runAfter int64
		if err := tx.QueryRowContext(ctx, `SELECT user_id,kind,status,subject_ref,created_at,run_after,attempts FROM privacy_requests WHERE id=?`, id).
			Scan(&userID, &kind, &status, &item.SubjectID, &createdAt, &runAfter, &item.Attempts); err != nil {
			return err
		}
		item.QueuedAt = time.Unix(createdAt, 0).UTC()
		item.AvailableAt = time.Unix(runAfter, 0).UTC()
		if status != "queued" || item.AvailableAt.After(now) {
			return sql.ErrNoRows
		}
		result, err := tx.ExecContext(ctx, `UPDATE privacy_requests SET status='processing',claimed_at=?,claimed_by=?,attempts=attempts+1,updated_at=? WHERE id=? AND status='queued' AND run_after<=?`, now.Unix(), workerID, now.Unix(), id, now.Unix())
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count != 1 {
			return sql.ErrNoRows
		}
		item.ID, item.Kind, item.Status, item.Attempts, item.ClaimedBy = id, kind, "processing", item.Attempts+1, workerID
		if userID.Valid {
			item.UserID = userID.Int64
		}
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
			`UPDATE privacy_requests SET status='queued',run_after=?,claimed_at=NULL,claimed_by='',error_code=?,updated_at=? WHERE id=? AND status='processing' AND claimed_by=?`,
			now.Add(privacyRetryDelay(request.Attempts)).Unix(), code, now.Unix(), request.ID, request.ClaimedBy)
		return err
	}
	_, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`UPDATE privacy_requests SET status='failed',error_code=?,finished_at=?,status_expires_at=?,claimed_at=NULL,claimed_by='',updated_at=? WHERE id=? AND status='processing' AND claimed_by=?`,
		code, now.Unix(), now.Add(privacyMetadataKeep).Unix(), now.Unix(), request.ID, request.ClaimedBy)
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
	err := database.WithTransaction(ctx, h.Users, func(tx *sql.Tx) error {
		var userID sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT user_id FROM privacy_requests WHERE id=? AND kind='delete' AND status='processing' AND claimed_by=?`, request.ID, request.ClaimedBy).Scan(&userID); err != nil {
			return err
		}
		if userID.Valid {
			var err error
			deletedCount, err = h.deleteRegisteredUserRows(ctx, tx, userID.Int64, request)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE privacy_requests SET user_id=NULL WHERE user_id=? AND id<>?`, userID.Int64, request.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE privacy_requests SET user_id=NULL,active_key=?,updated_at=? WHERE user_id=? AND id=?`, request.SubjectID+":delete:"+request.ID, now.Unix(), userID.Int64, request.ID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM privacy_subjects WHERE user_id=? AND subject_ref=?`, userID.Int64, request.SubjectID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := h.drainPrivacyOutbox(ctx, request.ID); err != nil {
		return err
	}
	finished := time.Now().UTC()
	result, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`UPDATE privacy_requests SET status='completed',finished_at=?,status_expires_at=?,updated_at=?,claimed_at=NULL,claimed_by=NULL,error_code=NULL WHERE id=? AND status='processing' AND claimed_by=? AND NOT EXISTS (SELECT 1 FROM privacy_request_outbox WHERE request_id=?)`,
		finished.Unix(), finished.Add(privacyMetadataKeep).Unix(), finished.Unix(), request.ID, request.ClaimedBy, request.ID)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return errors.New("privacy deletion request state changed before completion")
	}
	logPrivacyEvent(nil, request.SubjectID, "compliance.data_deletion_completed", request.ID, "completed", deletedCount)
	return nil
}

type privacyOutboxPayload struct {
	UserID int64  `json:"user_id"`
	Table  string `json:"table,omitempty"`
}

func (h *PrivacyRequestHandler) deleteRegisteredUserRows(ctx context.Context, tx *sql.Tx, userID int64, request privacyRequest) (int64, error) {
	var deleted int64
	for _, item := range privacyOwnershipRegistry {
		switch item.DeletionOperation {
		case "delete":
			if item.Database != "users" || item.Table == "privacy_requests" || item.Table == "privacy_subjects" {
				continue
			}
			table := h.quotePrivacyIdentifier(h.privacyPhysicalTable(item.Table))
			owner := h.quotePrivacyIdentifier(item.OwnerColumn)
			query := `DELETE FROM ` + table + ` WHERE ` + owner + `=?`
			args := []interface{}{userID}
			if item.OwnerTypeColumn != "" && item.OwnerTypeColumn != "passkeys.user_type" {
				query += ` AND ` + h.quotePrivacyIdentifier(item.OwnerTypeColumn) + `=?`
				args = append(args, item.OwnerType)
			}
			result, err := tx.ExecContext(ctx, query, args...)
			if err != nil {
				return deleted, fmt.Errorf("delete registered user data %s: %w", item.Table, err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return deleted, fmt.Errorf("count deleted user data %s: %w", item.Table, err)
			}
			deleted += count
		case "clear_owner":
			query := `UPDATE ` + h.quotePrivacyIdentifier(h.privacyPhysicalTable(item.Table)) + ` SET ` + h.quotePrivacyIdentifier(item.OwnerColumn) + `=NULL WHERE ` + h.quotePrivacyIdentifier(item.OwnerColumn) + `=?`
			result, err := tx.ExecContext(ctx, query, userID)
			if err != nil {
				return deleted, fmt.Errorf("clear user ownership in %s: %w", item.Table, err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return deleted, fmt.Errorf("count cleared ownership in %s: %w", item.Table, err)
			}
			deleted += count
		case "delete_by_saved_location":
			query := `DELETE FROM ` + h.quotePrivacyIdentifier(h.privacyPhysicalTable(item.Table)) + ` WHERE location_id IN (SELECT id FROM ` + h.quotePrivacyIdentifier(h.privacyPhysicalTable("user_saved_locations")) + ` WHERE user_id=?)`
			result, err := tx.ExecContext(ctx, query, userID)
			if err != nil {
				return deleted, fmt.Errorf("delete registered user data %s: %w", item.Table, err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return deleted, fmt.Errorf("count deleted user data %s: %w", item.Table, err)
			}
			deleted += count
		case "delete_by_passkey":
			query := `DELETE FROM ` + h.quotePrivacyIdentifier(h.privacyPhysicalTable(item.Table)) + ` WHERE passkey_id IN (SELECT id FROM ` + h.quotePrivacyIdentifier(h.privacyPhysicalTable("passkeys")) + ` WHERE user_type='user' AND user_id=?)`
			result, err := tx.ExecContext(ctx, query, userID)
			if err != nil {
				return deleted, fmt.Errorf("delete passkey identifiers: %w", err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return deleted, fmt.Errorf("count deleted passkey identifiers: %w", err)
			}
			deleted += count
		case "delete_by_user_session":
			query := `DELETE FROM ` + h.quotePrivacyIdentifier(h.privacyPhysicalTable(item.Table)) + ` WHERE session_id IN (SELECT id FROM ` + h.quotePrivacyIdentifier(h.privacyPhysicalTable("user_sessions")) + ` WHERE user_id=?)`
			result, err := tx.ExecContext(ctx, query, userID)
			if err != nil {
				return deleted, fmt.Errorf("delete SAML session state: %w", err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return deleted, fmt.Errorf("count deleted SAML session state: %w", err)
			}
			deleted += count
		case "outbox_delete":
			payload := privacyOutboxPayload{UserID: userID, Table: item.Table}
			action := ""
			switch item.Database {
			case "server":
				action = "delete_server_user_rows"
			case "filesystem":
				action = "remove_user_avatars"
			default:
				return deleted, fmt.Errorf("registered cleanup store %q has no outbox action", item.Database)
			}
			if err := h.enqueuePrivacyOutboxTx(ctx, tx, request, action, payload, time.Now().UTC()); err != nil {
				return deleted, err
			}
		case "delete_account":
			result, err := tx.ExecContext(ctx, `DELETE FROM `+h.quotePrivacyIdentifier(h.privacyPhysicalTable("users"))+` WHERE id=?`, userID)
			if err != nil {
				return deleted, fmt.Errorf("delete user account: %w", err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return deleted, fmt.Errorf("count deleted user account: %w", err)
			}
			deleted += count
		}
	}
	return deleted, nil
}

func (h *PrivacyRequestHandler) enqueuePrivacyOutboxTx(ctx context.Context, tx *sql.Tx, request privacyRequest, action string, value interface{}, now time.Time) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode privacy cleanup action: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO privacy_request_outbox (id,request_id,subject_ref,action,payload,status,attempts,run_after,created_at) VALUES (?,?,?,?,?,'queued',0,?,?)`,
		uuid.NewString(), request.ID, request.SubjectID, action, string(payload), now.Unix(), now.Unix())
	if err != nil {
		return fmt.Errorf("queue privacy cleanup action: %w", err)
	}
	return nil
}

func (h *PrivacyRequestHandler) drainPrivacyOutbox(ctx context.Context, requestID string) error {
	for {
		var id, action, raw string
		var attempts int
		err := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect,
			`SELECT id,action,payload,attempts FROM privacy_request_outbox WHERE request_id=? AND status='queued' ORDER BY created_at LIMIT 1`, requestID).
			Scan(&id, &action, &raw, &attempts)
		if errors.Is(err, sql.ErrNoRows) {
			var remaining int
			if err := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect,
				`SELECT COUNT(*) FROM privacy_request_outbox WHERE request_id=?`, requestID).Scan(&remaining); err != nil {
				return fmt.Errorf("verify privacy cleanup queue is drained: %w", err)
			}
			if remaining != 0 {
				return errors.New("privacy cleanup remains after bounded retries")
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("read privacy cleanup queue: %w", err)
		}
		payload := privacyOutboxPayload{}
		if err := json.Unmarshal([]byte(raw), &payload); err != nil {
			return fmt.Errorf("decode privacy cleanup action: %w", err)
		}
		if _, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
			`UPDATE privacy_request_outbox SET status='processing',claimed_at=?,claimed_by=? WHERE id=? AND status='queued'`, time.Now().UTC().Unix(), requestID, id); err != nil {
			return fmt.Errorf("claim privacy cleanup action: %w", err)
		}
		var actionErr error
		switch action {
		case "remove_user_avatars":
			if payload.UserID <= 0 {
				actionErr = errors.New("privacy avatar cleanup has no user id")
			} else {
				actionErr = removeUserAvatarAssets(h.avatarStorageDirectory(), payload.UserID)
			}
		case "delete_server_user_rows":
			if payload.Table != "notification_queue" && payload.Table != "notification_history" {
				actionErr = errors.New("privacy cleanup table is not registered")
			} else if server := database.GetServerStore(); server == nil {
				actionErr = errors.New("server database is unavailable for privacy cleanup")
			} else {
				physical := privacyPhysicalTableForStore(server, payload.Table)
				query := `DELETE FROM ` + privacyQuoteIdentifier(server.Dialect(), physical) + ` WHERE user_id=?`
				_, actionErr = database.ExecContext(ctx, server, database.TimeoutWrite, query, payload.UserID)
			}
		default:
			actionErr = errors.New("privacy cleanup action is not registered")
		}
		if actionErr != nil {
			code := "cleanup_failed"
			state := "queued"
			if attempts+1 >= privacyMaxAttempts {
				state = "failed"
			}
			if _, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
				`UPDATE privacy_request_outbox SET status=?,attempts=attempts+1,run_after=?,error_code=?,claimed_at=NULL,claimed_by=NULL WHERE id=?`,
				state, time.Now().UTC().Add(privacyRetryDelay(attempts+1)).Unix(), code, id); err != nil {
				return fmt.Errorf("record privacy cleanup failure: %w", err)
			}
			return fmt.Errorf("privacy cleanup action failed: %w", actionErr)
		}
		if _, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite, `DELETE FROM privacy_request_outbox WHERE id=? AND status='processing'`, id); err != nil {
			return fmt.Errorf("finish privacy cleanup action: %w", err)
		}
	}
}

func (h *PrivacyRequestHandler) cleanupPrivacyRequests(ctx context.Context, now time.Time) error {
	return h.cleanupPrivacyRequestsAt(ctx, now, filepath.Join(paths.GetDataDir(), "privacy-exports"))
}

func (h *PrivacyRequestHandler) cleanupPrivacyRequestsAt(ctx context.Context, now time.Time, root string) error {
	cutoff := now.Add(-privacyExportRetention)
	rows, err := database.QueryContext(ctx, h.Users, database.TimeoutSimpleSelect,
		`SELECT id,file_path FROM privacy_requests WHERE kind='export' AND status='ready' AND finished_at <= ?`, cutoff.Unix())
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
			`UPDATE privacy_requests SET status='expired',file_path='',finished_at=?,status_expires_at=?,updated_at=? WHERE id=? AND status='ready'`, now.Unix(), now.Add(privacyMetadataKeep).Unix(), now.Unix(), file.id); err != nil {
			return err
		}
	}
	if _, err := database.ExecContext(ctx, h.Users, database.TimeoutWrite,
		`DELETE FROM privacy_requests WHERE finished_at IS NOT NULL AND finished_at <= ?`, now.Add(-privacyMetadataKeep).Unix()); err != nil {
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
		`UPDATE privacy_requests SET status='ready',file_path=?,file_size=?,finished_at=?,updated_at=?,claimed_at=NULL,claimed_by='',error_code=NULL WHERE id=? AND status='processing' AND claimed_by=?`,
		path, len(plaintext), now.Unix(), now.Unix(), request.ID, request.ClaimedBy); err != nil {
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
	if privacyOwnershipExportRegistered("filesystem", "user_avatars") && avatarType.Valid && avatarType.String == "upload" {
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

func privacyOwnershipExportRegistered(databaseName, table string) bool {
	for _, item := range privacyOwnershipRegistry {
		if item.Database == databaseName && item.Table == table && item.Exportable {
			return true
		}
	}
	return false
}

type privacyOwnedTable struct {
	Table         string
	OwnerColumns  []string
	OwnerRelation string
	Store         *database.Store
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
	owned := make([]privacyOwnedTable, 0)
	for _, item := range privacyOwnershipRegistry {
		if !item.Exportable || item.Table == "users" || item.OwnerColumn == "" {
			continue
		}
		store := h.Users
		switch item.Database {
		case "users":
		case "server":
			store = database.GetServerStore()
			if store == nil {
				return nil, errors.New("server database unavailable for registered privacy export")
			}
		default:
			continue
		}
		if item.OwnerRelation != "" {
			owned = append(owned, privacyOwnedTable{Table: item.Table, OwnerColumns: []string{item.OwnerColumn}, OwnerRelation: item.OwnerRelation, Store: store})
		} else {
			owned = append(owned, privacyOwnedTable{Table: item.Table, OwnerColumns: []string{item.OwnerColumn}, Store: store})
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

func privacyPhysicalTableForStore(store *database.Store, logical string) string {
	prefix := database.RemoteDatabaseTablePrefix(store.DB())
	if prefix == "" || strings.HasPrefix(strings.ToLower(logical), prefix) {
		return logical
	}
	return prefix + logical
}

func privacyQuoteIdentifier(dialect, identifier string) string {
	identifier = strings.ReplaceAll(identifier, `"`, `""`)
	switch strings.ToLower(dialect) {
	case "mysql", "mariadb":
		return "`" + strings.ReplaceAll(identifier, "`", "``") + "`"
	case "mssql", "sqlserver":
		return "[" + strings.ReplaceAll(identifier, "]", "]]") + "]"
	default:
		return `"` + identifier + `"`
	}
}

func privacyColumnsForStore(ctx context.Context, store *database.Store, logical string) ([]string, error) {
	physical := privacyPhysicalTableForStore(store, logical)
	dialect := strings.ToLower(store.Dialect())
	query := ""
	switch dialect {
	case "sqlite", "sqlite3":
		query = `PRAGMA table_info(` + privacyQuoteIdentifier(dialect, physical) + `)`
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
	if dialect == "sqlite" || dialect == "sqlite3" {
		rows, err = database.QueryContext(ctx, store, database.TimeoutSimpleSelect, query)
	} else {
		rows, err = database.QueryContext(ctx, store, database.TimeoutSimpleSelect, query, physical)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns := make([]string, 0)
	for rows.Next() {
		if dialect == "sqlite" || dialect == "sqlite3" {
			var cid, notNull, primary int
			var name, dataType string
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

func privacyIsMSSQL(dialect string) bool {
	dialect = strings.ToLower(dialect)
	return dialect == "mssql" || dialect == "sqlserver"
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
	columns, err := privacyColumnsForStore(ctx, owned.Store, owned.Table)
	if err != nil {
		return nil, err
	}
	columns = privacySafeColumns(columns)
	if len(columns) == 0 {
		return []map[string]interface{}{}, nil
	}
	selectColumns := make([]string, len(columns))
	for index, column := range columns {
		selectColumns[index] = privacyQuoteIdentifier(owned.Store.Dialect(), column)
	}
	conditions := make([]string, len(owned.OwnerColumns))
	args := make([]interface{}, len(owned.OwnerColumns))
	for index, column := range owned.OwnerColumns {
		conditions[index] = privacyQuoteIdentifier(owned.Store.Dialect(), column) + "=?"
		args[index] = userID
	}
	from := privacyQuoteIdentifier(owned.Store.Dialect(), privacyPhysicalTableForStore(owned.Store, owned.Table))
	where := strings.Join(conditions, " OR ")
	if owned.OwnerRelation != "" {
		relation := strings.SplitN(owned.OwnerRelation, ".", 2)
		if len(relation) != 2 || len(owned.OwnerColumns) != 1 {
			return nil, errors.New("registered privacy owner relation is invalid")
		}
		parent := privacyQuoteIdentifier(owned.Store.Dialect(), privacyPhysicalTableForStore(owned.Store, relation[0]))
		where = privacyQuoteIdentifier(owned.Store.Dialect(), owned.OwnerColumns[0]) + " IN (SELECT " + privacyQuoteIdentifier(owned.Store.Dialect(), relation[1]) + " FROM " + parent + " WHERE user_id=?)"
		args = []interface{}{userID}
	}
	query := `SELECT ` + strings.Join(selectColumns, ",") + ` FROM ` + from + ` WHERE ` + where
	rows, err := database.QueryContext(ctx, owned.Store, database.TimeoutComplexSelect, query, args...)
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
