package database

import (
	"context"
	"database/sql"
	"fmt"
)

// migrateLegacyPasskeyState adds the canonical pending-acknowledgement fields
// and carries forward admin state stored in the legacy side table.
func migrateLegacyPasskeyState(db *sql.DB, prefix string) error {
	if db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	table := prefix + "passkeys"
	columns, err := migrationTableColumns(ctx, db, prefix, table)
	if err != nil || len(columns) == 0 {
		return err
	}
	if !columns["state"] {
		if _, err := db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN state TEXT NOT NULL DEFAULT 'active'"); err != nil {
			return fmt.Errorf("add passkeys.state: %w", err)
		}
	}
	if !columns["pending_expires_at"] {
		if _, err := db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN pending_expires_at INTEGER"); err != nil {
			return fmt.Errorf("add passkeys.pending_expires_at: %w", err)
		}
	}
	metadataTable := prefix + "admin_passkey_metadata"
	metadataColumns, err := migrationTableColumns(ctx, db, prefix, metadataTable)
	if err != nil || len(metadataColumns) == 0 {
		return err
	}
	if !metadataColumns["passkey_id"] || !metadataColumns["state"] {
		return nil
	}
	query := "SELECT passkey_id, state FROM " + metadataTable
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("read legacy admin passkey states: %w", err)
	}
	type legacyState struct{ id, state string }
	values := make([]legacyState, 0)
	for rows.Next() {
		var value legacyState
		if err := rows.Scan(&value.id, &value.state); err != nil {
			_ = rows.Close()
			return err
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, value := range values {
		if value.state != "pending_ack" && value.state != "active" {
			return fmt.Errorf("legacy admin passkey %s has invalid state %q", value.id, value.state)
		}
		if _, err := db.ExecContext(ctx, "UPDATE "+table+" SET state = ? WHERE id = ? AND user_type = 'admin' AND state = 'active'", value.state, value.id); err != nil {
			return fmt.Errorf("migrate legacy admin passkey %s state: %w", value.id, err)
		}
	}
	return nil
}
