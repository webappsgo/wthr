package database

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/oklog/ulid/v2"
)

var notificationIDTables = map[string]struct{}{
	"admin_notifications": {},
	"user_notifications":  {},
}

// MigrateNotificationPublicIDs upgrades notification tables whose id column
// is not textual. Existing keys remain untouched for internal references.
func MigrateNotificationPublicIDs(db *sql.DB, driver, prefix string) error {
	if db == nil {
		return fmt.Errorf("notification database is unavailable")
	}
	driver = normalizeRemoteDriver(driver)
	for logicalTable := range notificationIDTables {
		table := logicalTable
		if prefix != "" {
			table = remoteTableNameForPrefix(logicalTable, prefix)
		}
		dataType, err := notificationIDDataType(db, driver, table)
		if err != nil {
			return fmt.Errorf("inspect %s id type: %w", table, err)
		}
		if notificationTextType(dataType) {
			continue
		}
		if err := ensureNotificationPublicID(db, driver, table); err != nil {
			return fmt.Errorf("upgrade %s public IDs: %w", table, err)
		}
	}
	return nil
}

func notificationIDDataType(db *sql.DB, driver, table string) (string, error) {
	var dataType string
	switch driver {
	case "sqlite", "libsql", "":
		rows, err := db.Query("PRAGMA table_info(" + remoteSchedulerQuote(driver, table) + ")")
		if err != nil {
			return "", err
		}
		defer rows.Close()
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, declaredType string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &declaredType, &notNull, &defaultValue, &primaryKey); err != nil {
				return "", err
			}
			if strings.EqualFold(name, "id") {
				return declaredType, nil
			}
		}
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("id column is missing")
	case "postgres":
		err := db.QueryRow(`SELECT data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = 'id'`, table).Scan(&dataType)
		return dataType, err
	case "mysql":
		err := db.QueryRow(`SELECT data_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = 'id'`, table).Scan(&dataType)
		return dataType, err
	case "mssql":
		err := db.QueryRow(`SELECT ty.name FROM sys.columns c JOIN sys.types ty ON c.user_type_id = ty.user_type_id JOIN sys.tables t ON c.object_id = t.object_id WHERE t.name = ? AND c.name = 'id'`, table).Scan(&dataType)
		return dataType, err
	default:
		return "", fmt.Errorf("unsupported notification database dialect %q", driver)
	}
}

func notificationTextType(dataType string) bool {
	typeName := strings.ToLower(strings.TrimSpace(dataType))
	for _, prefix := range []string{"text", "varchar", "character varying", "char", "character", "nvarchar", "nchar", "citext", "clob"} {
		if strings.HasPrefix(typeName, prefix) {
			return true
		}
	}
	return false
}

func ensureNotificationPublicID(db *sql.DB, driver, table string) error {
	hasColumn, err := remoteColumnExists(db, driver, table, "public_id")
	if err != nil {
		return err
	}
	if !hasColumn {
		columnType := "TEXT"
		if driver == "mysql" {
			columnType = "VARCHAR(255)"
		} else if driver == "mssql" {
			columnType = "NVARCHAR(255)"
		}
		if _, err := db.Exec("ALTER TABLE " + remoteSchedulerQuote(driver, table) + " ADD public_id " + columnType); err != nil {
			return err
		}
	}

	rows, err := db.Query("SELECT id FROM " + remoteSchedulerQuote(driver, table) + " WHERE public_id IS NULL OR public_id = ''")
	if err != nil {
		return err
	}
	var keys []interface{}
	for rows.Next() {
		var key interface{}
		if err := rows.Scan(&key); err != nil {
			_ = rows.Close()
			return err
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, key := range keys {
		if _, err := db.Exec("UPDATE "+remoteSchedulerQuote(driver, table)+" SET public_id = ? WHERE id = ? AND (public_id IS NULL OR public_id = '')", "notif_"+ulid.Make().String(), key); err != nil {
			return err
		}
	}

	index := table + "_public_id_uq"
	switch driver {
	case "mssql":
		var exists int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sys.indexes WHERE name = ?`, index).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			_, err = db.Exec("CREATE UNIQUE INDEX [" + index + "] ON [" + table + "] ([public_id])")
		}
	case "mysql":
		var exists int
		if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?`, table, index).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			_, err = db.Exec("CREATE UNIQUE INDEX `" + index + "` ON `" + table + "` (`public_id`)")
		}
	default:
		_, err = db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS " + index + " ON " + remoteSchedulerQuote(driver, table) + " (public_id)")
	}
	return err
}

// NotificationUsesPublicID returns whether an upgraded table carries external
// notification IDs in public_id. The table is restricted to known names.
func NotificationUsesPublicID(store *Store, logicalTable string) (bool, error) {
	if _, ok := notificationIDTables[logicalTable]; !ok {
		return false, fmt.Errorf("invalid notification table")
	}
	if store == nil || store.DB() == nil {
		return false, fmt.Errorf("notification database is unavailable")
	}
	return ColumnExists(store, logicalTable, "public_id")
}

// NotificationIDColumn returns the column that stores external IDs for a
// notification table and whether it is the compatibility public_id column.
func NotificationIDColumn(store *Store, logicalTable string) (string, bool, error) {
	usesPublicID, err := NotificationUsesPublicID(store, logicalTable)
	if err != nil {
		return "", false, err
	}
	if usesPublicID {
		return "public_id", true, nil
	}
	return "id", false, nil
}

// CanonicalNotificationID adds the required prefix to old bare ULID values.
func CanonicalNotificationID(id string) string {
	if strings.HasPrefix(id, "notif_") {
		return id
	}
	if _, err := ulid.Parse(id); err == nil {
		return "notif_" + id
	}
	return id
}

// NotificationStorageIDs returns canonical and legacy textual lookup values
// for tables that still store bare ULIDs in their id column.
func NotificationStorageIDs(id string, usesPublicID bool) (string, string) {
	if usesPublicID || !strings.HasPrefix(id, "notif_") {
		return id, id
	}
	legacyID := strings.TrimPrefix(id, "notif_")
	if _, err := ulid.Parse(legacyID); err == nil {
		return id, legacyID
	}
	return id, id
}
