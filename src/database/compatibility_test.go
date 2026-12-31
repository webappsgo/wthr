package database

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
)

func TestDatabaseCompatibilityManual(t *testing.T) {
	if os.Getenv("WTHR_DATABASE_COMPATIBILITY") != "1" {
		t.Skip("run ./tests/database_compatibility.sh for live driver compatibility")
	}

	drivers := []struct {
		name string
		env  string
	}{
		{name: "sqlite"},
		{name: "postgres", env: "WTHR_COMPAT_POSTGRES_URL"},
		{name: "mysql", env: "WTHR_COMPAT_MYSQL_URL"},
		{name: "mariadb", env: "WTHR_COMPAT_MARIADB_URL"},
		{name: "mssql", env: "WTHR_COMPAT_MSSQL_URL"},
		{name: "libsql", env: "WTHR_COMPAT_LIBSQL_URL"},
	}
	for _, driver := range drivers {
		driver := driver
		t.Run(driver.name, func(t *testing.T) {
			connectionURL := ":memory:"
			if driver.env != "" {
				connectionURL = strings.TrimSpace(os.Getenv(driver.env))
				if connectionURL == "" {
					t.Fatalf("%s is required for the manual database compatibility test", driver.env)
				}
			}

			var db *sql.DB
			var err error
			switch driver.name {
			case "sqlite":
				db, err = sql.Open("sqlite", ":memory:")
			case "libsql":
				db, err = openLibSQLScoped(connectionURL, os.Getenv("WTHR_COMPAT_LIBSQL_TOKEN"), "")
			default:
				db, err = OpenConfigured(driver.name, connectionURL, "", 0, "", "", "", "")
			}
			if err != nil {
				t.Fatalf("open %s database: %v", driver.name, err)
			}
			db.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = db.Close() })

			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			if err := db.PingContext(ctx); err != nil {
				t.Fatalf("ping %s database: %v", driver.name, err)
			}

			table := fmt.Sprintf("wthr_date_compat_%d", time.Now().UnixNano())
			ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (\n id INTEGER PRIMARY KEY,\n epoch_seconds INTEGER NOT NULL,\n event_at DATETIME NOT NULL,\n text_timestamp TEXT NOT NULL\n);", table)
			if driver.name != "sqlite" {
				ddl = rewriteRemoteSchemaDDL(ddl, driver.name, "")
			}
			if driver.name == "mssql" {
				ddl += " END"
			}
			if _, err := db.ExecContext(ctx, ddl); err != nil {
				t.Fatalf("create %s compatibility table: %v", driver.name, err)
			}
			t.Cleanup(func() {
				_, _ = db.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table)
			})

			columnTypes, err := databaseCompatibilityColumnTypes(ctx, db, driver.name, table)
			if err != nil {
				t.Fatalf("read %s compatibility column types: %v", driver.name, err)
			}
			wantTypes := databaseCompatibilityTypes(driver.name)
			for column, want := range wantTypes {
				if got := strings.ToLower(columnTypes[column]); got != want {
					t.Errorf("%s.%s type = %q, want %q", driver.name, column, got, want)
				}
			}

			epochs := []int64{2147483647, 2147483648, 2208988800, 253402207200}
			for index, epoch := range epochs {
				want := time.Unix(epoch, 0).UTC()
				textTimestamp := want.Format(time.RFC3339)
				if _, err := db.ExecContext(ctx,
					"INSERT INTO "+table+" (id, epoch_seconds, event_at, text_timestamp) VALUES (?, ?, ?, ?)",
					index+1, epoch, want, textTimestamp,
				); err != nil {
					t.Fatalf("%s bind values for epoch %d: %v", driver.name, epoch, err)
				}

				var gotEpoch int64
				var gotTimestamp, gotTextTimestamp any
				if err := db.QueryRowContext(ctx,
					"SELECT epoch_seconds, event_at, text_timestamp FROM "+table+" WHERE id = ?", index+1,
				).Scan(&gotEpoch, &gotTimestamp, &gotTextTimestamp); err != nil {
					t.Fatalf("%s read values for epoch %d: %v", driver.name, epoch, err)
				}
				if gotEpoch != epoch {
					t.Errorf("%s epoch round trip = %d, want %d", driver.name, gotEpoch, epoch)
				}
				if got, ok := dbtime.ParseStoredTimestamp(gotTimestamp); !ok || !got.Equal(want) {
					t.Errorf("%s date/time round trip for %d = (%s, %v), want (%s, true)", driver.name, epoch, got, ok, want)
				}
				text, ok := gotTextTimestamp.(string)
				if bytes, isBytes := gotTextTimestamp.([]byte); isBytes {
					text, ok = string(bytes), true
				}
				if !ok {
					t.Errorf("%s text timestamp type = %T, want textual value", driver.name, gotTextTimestamp)
					continue
				}
				if got, parsed := dbtime.ParseStoredTimestampText(text); !parsed || !got.Equal(want) {
					t.Errorf("%s text timestamp round trip for %d = (%s, %v), want (%s, true)", driver.name, epoch, got, parsed, want)
				}
			}
		})
	}
}

func databaseCompatibilityTypes(driver string) map[string]string {
	switch normalizeRemoteDriver(driver) {
	case "postgres":
		return map[string]string{"epoch_seconds": "bigint", "event_at": "timestamp with time zone", "text_timestamp": "text"}
	case "mysql":
		return map[string]string{"epoch_seconds": "bigint", "event_at": "datetime", "text_timestamp": "longtext"}
	case "mssql":
		return map[string]string{"epoch_seconds": "bigint", "event_at": "datetime2", "text_timestamp": "nvarchar"}
	default:
		return map[string]string{"epoch_seconds": "integer", "event_at": "datetime", "text_timestamp": "text"}
	}
}

func databaseCompatibilityColumnTypes(ctx context.Context, db *sql.DB, driver, table string) (map[string]string, error) {
	types := make(map[string]string)
	if driver == "sqlite" || driver == "libsql" {
		rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var index, notNull, primaryKey int
			var name, columnType string
			var defaultValue any
			if err := rows.Scan(&index, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
				return nil, err
			}
			types[name] = strings.ToLower(columnType)
		}
		return types, rows.Err()
	}
	rows, err := db.QueryContext(ctx,
		"SELECT column_name, data_type FROM information_schema.columns WHERE table_name = ?", table,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name, columnType string
		if err := rows.Scan(&name, &columnType); err != nil {
			return nil, err
		}
		types[name] = strings.ToLower(columnType)
	}
	return types, rows.Err()
}
