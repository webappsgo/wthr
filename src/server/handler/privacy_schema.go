package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/database"
)

var privacySubjectSchemaMutex sync.Mutex

func nullStringValue(value string) interface{} {
	if value == "" {
		return nil
	}
	return value
}

func (h *PrivacyRequestHandler) ensurePrivacySubjectTx(ctx context.Context, tx *sql.Tx, userID int64, now time.Time) (string, error) {
	var subjectRef string
	err := tx.QueryRowContext(ctx, `SELECT subject_ref FROM privacy_subjects WHERE user_id=?`, userID).Scan(&subjectRef)
	if err == nil {
		return subjectRef, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read privacy subject mapping: %w", err)
	}
	subjectRef = uuid.NewString()
	if _, err := tx.ExecContext(ctx, `INSERT INTO privacy_subjects (subject_ref,user_id,created_at) VALUES (?,?,?)`, subjectRef, userID, now.UTC().Unix()); err != nil {
		return "", fmt.Errorf("create privacy subject mapping: %w", err)
	}
	return subjectRef, nil
}

func (h *PrivacyRequestHandler) ensurePrivacySubjectSchema(ctx context.Context) error {
	privacySubjectSchemaMutex.Lock()
	defer privacySubjectSchemaMutex.Unlock()
	columns, err := h.privacyColumns(ctx, "privacy_subjects")
	if err != nil {
		return fmt.Errorf("inspect privacy subject schema: %w", err)
	}
	hasSubjectRef := false
	for _, column := range columns {
		if strings.EqualFold(column, "subject_ref") {
			hasSubjectRef = true
			break
		}
	}
	physicalTable := h.quotePrivacyIdentifier(h.privacyPhysicalTable("privacy_subjects"))
	if !hasSubjectRef {
		if _, err := databaseExec(ctx, h, `ALTER TABLE `+physicalTable+` ADD COLUMN subject_ref TEXT`); err != nil {
			columns, readErr := h.privacyColumns(ctx, "privacy_subjects")
			if readErr != nil || !containsPrivacyColumn(columns, "subject_ref") {
				return fmt.Errorf("add privacy subject reference column: %w", err)
			}
		}
	}
	if err := database.WithTransaction(ctx, h.Users, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT user_id FROM `+physicalTable+` WHERE subject_ref IS NULL OR subject_ref=''`)
		if err != nil {
			return fmt.Errorf("read privacy subject mappings: %w", err)
		}
		var userIDs []int64
		for rows.Next() {
			var userID int64
			if err := rows.Scan(&userID); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan privacy subject mapping: %w", err)
			}
			userIDs = append(userIDs, userID)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read privacy subject mappings: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close privacy subject mappings: %w", err)
		}
		for _, userID := range userIDs {
			if _, err := tx.ExecContext(ctx, `UPDATE `+physicalTable+` SET subject_ref=? WHERE user_id=? AND (subject_ref IS NULL OR subject_ref='')`, uuid.NewString(), userID); err != nil {
				return fmt.Errorf("backfill privacy subject mapping: %w", err)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return h.ensurePrivacySubjectUniqueIndex(ctx)
}

func containsPrivacyColumn(columns []string, expected string) bool {
	for _, column := range columns {
		if strings.EqualFold(column, expected) {
			return true
		}
	}
	return false
}

func (h *PrivacyRequestHandler) ensurePrivacySubjectUniqueIndex(ctx context.Context) error {
	table := h.privacyPhysicalTable("privacy_subjects")
	switch strings.ToLower(h.Users.Dialect()) {
	case "sqlite", "sqlite3", "postgres", "postgresql":
		_, err := databaseExec(ctx, h, `CREATE UNIQUE INDEX IF NOT EXISTS idx_privacy_subjects_ref ON `+h.quotePrivacyIdentifier(table)+`(subject_ref)`)
		return err
	case "mysql", "mariadb":
		var count int
		if err := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name=? AND index_name=?`, table, "idx_privacy_subjects_ref").Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
	case "mssql", "sqlserver":
		var count int
		if err := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM sys.indexes WHERE object_id=OBJECT_ID(?) AND name=?`, table, "idx_privacy_subjects_ref").Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
	default:
		return errors.New("unsupported database dialect for privacy subject index")
	}
	_, err := databaseExec(ctx, h, `CREATE UNIQUE INDEX idx_privacy_subjects_ref ON `+h.quotePrivacyIdentifier(table)+`(subject_ref)`)
	if err == nil {
		return nil
	}
	var count int
	switch strings.ToLower(h.Users.Dialect()) {
	case "mysql", "mariadb":
		if readErr := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name=? AND index_name=?`, table, "idx_privacy_subjects_ref").Scan(&count); readErr == nil && count > 0 {
			return nil
		}
	case "mssql", "sqlserver":
		if readErr := database.QueryRowContext(ctx, h.Users, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM sys.indexes WHERE object_id=OBJECT_ID(?) AND name=?`, table, "idx_privacy_subjects_ref").Scan(&count); readErr == nil && count > 0 {
			return nil
		}
	}
	return err
}

func databaseExec(ctx context.Context, h *PrivacyRequestHandler, query string, args ...interface{}) (sql.Result, error) {
	return database.ExecContext(ctx, h.Users, database.TimeoutWrite, query, args...)
}
