package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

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
