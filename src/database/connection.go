package database

import (
	"context"
	"crypto/tls"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	mssqldb "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/tursodatabase/libsql-client-go/libsql"
	appconfig "github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/paths"
	moderncsqlite "modernc.org/sqlite"
)

// IsDatabaseAnomalyError recognizes only typed engine codes named by AI.md.
// It never inspects an error message or SQL parameter value.
func IsDatabaseAnomalyError(err error, dialect string) bool {
	if err == nil {
		return false
	}
	switch strings.ToLower(dialect) {
	case "sqlite":
		var engineErr *moderncsqlite.Error
		if !errors.As(err, &engineErr) {
			return false
		}
		switch engineErr.Code() & 0xff {
		case 3, 8, 10, 11, 13, 14, 26:
			return true
		}
	case "postgres", "postgresql", "pgsql", "pgx":
		var engineErr *pgconn.PgError
		if !errors.As(err, &engineErr) || len(engineErr.Code) < 2 {
			return false
		}
		return strings.HasPrefix(engineErr.Code, "XX") || strings.HasPrefix(engineErr.Code, "58")
	case "mysql", "mariadb":
		var engineErr *mysql.MySQLError
		if !errors.As(err, &engineErr) {
			return false
		}
		switch engineErr.Number {
		case 1030, 1194, 1195:
			return true
		}
	case "mssql":
		var engineErr *mssqldb.Error
		if !errors.As(err, &engineErr) {
			return false
		}
		switch engineErr.Number {
		case 823, 824, 825:
			return true
		}
	}
	return false
}

func IsDatabaseCriticalFailure(err error, dialect string) bool {
	return IsDatabaseAnomalyError(err, dialect) || errors.Is(err, sql.ErrConnDone) || errors.Is(err, driver.ErrBadConn)
}

// DatabaseConfig holds database connection configuration
// AI.md requirements: Connection pooling required
type DatabaseConfig struct {
	// sqlite, libsql, postgres, mysql, mssql
	Type     string
	Host     string
	Port     int
	Database string
	Username string
	Password string
	// For PostgreSQL
	SSLMode string
	Options map[string]string
	// Connection pool settings per AI.md requirements
	Pool PoolConfig
}

func initializeRemoteSchema(db *sql.DB, driver string) error {
	driver = normalizeRemoteDriver(driver)
	schemas := []struct{ name, prefix, ddl string }{
		{"server", "srv_", ServerSchema},
		{"users", "usr_", UsersSchema},
	}
	if driver != "libsql" {
		schemas = append(schemas, struct{ name, prefix, ddl string }{"cluster", "srv_", ClusterSchema})
	}
	for _, schema := range schemas {
		rewritten := rewriteRemoteSchemaDDL(schema.ddl, driver, schema.prefix)
		var deferredIndexes []string
		for _, statement := range strings.Split(stripSQLLineComments(rewritten), ";") {
			statement = strings.TrimSpace(statement)
			if statement == "" || strings.HasPrefix(strings.ToUpper(statement), "--") && !strings.Contains(strings.ToUpper(statement), "CREATE TABLE") && !strings.Contains(strings.ToUpper(statement), "CREATE INDEX") {
				continue
			}
			if strings.Contains(strings.ToUpper(statement), "CREATE INDEX") {
				deferredIndexes = append(deferredIndexes, statement)
				continue
			}
			if driver == "mssql" && strings.Contains(strings.ToUpper(statement), "IF OBJECT_ID(") {
				statement += " END"
			}
			if _, err := db.Exec(statement); err != nil {
				return fmt.Errorf("create remote %s schema with statement %q: %w", schema.name, statement, err)
			}
		}
		if schema.name == "server" {
			if err := migrateRemoteSchedulerSchema(db, driver); err != nil {
				return fmt.Errorf("migrate remote scheduler schema: %w", err)
			}
		}
		if schema.name != "cluster" {
			if err := applyRemoteSchemaUpdates(db, driver, schema.name); err != nil {
				return err
			}
		}
		if schema.name == "users" {
			if err := MigrateNotificationPublicIDs(db, driver, "usr_"); err != nil {
				return fmt.Errorf("migrate remote notification public IDs: %w", err)
			}
		}
		if driver == "mssql" && schema.name == "users" {
			if err := migrateMSSQLNullablePhoneUniqueness(db); err != nil {
				return err
			}
		}
		if schema.name == "users" {
			if err := migrateAdminExternalIdentityIndex(db, driver, "usr_admins"); err != nil {
				return fmt.Errorf("migrate remote external admin identity index: %w", err)
			}
			if err := migrateUserExternalIdentityIndex(db, driver, "usr_users"); err != nil {
				return fmt.Errorf("migrate remote external user identity index: %w", err)
			}
		}
		if schema.name == "users" {
			if err := migrateRemoteNullablePasswordHash(db, driver); err != nil {
				return fmt.Errorf("migrate nullable user password hash: %w", err)
			}
			if err := migrateCanonicalAccountColumns(db, driver, schema.prefix); err != nil {
				return fmt.Errorf("migrate canonical remote account columns: %w", err)
			}
		}
		for _, statement := range deferredIndexes {
			if driver == "mysql" || driver == "mariadb" {
				indexName := regexp.MustCompile(`(?i)CREATE\s+(?:UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindStringSubmatch(statement)
				if len(indexName) != 2 {
					return fmt.Errorf("cannot identify remote %s index in %q", driver, statement)
				}
				if schema.name == "server" && strings.EqualFold(indexName[1], "idx_join_tokens_hash") {
					if _, err := db.Exec(`ALTER TABLE srv_server_join_tokens MODIFY token_hash VARCHAR(64)`); err != nil {
						return fmt.Errorf("size remote join-token hash column: %w", err)
					}
				}
				var found int
				if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema = DATABASE() AND index_name = ?`, indexName[1]).Scan(&found); err != nil {
					return fmt.Errorf("check remote index %s: %w", indexName[1], err)
				}
				if found > 0 {
					continue
				}
				statement = regexp.MustCompile(`(?i)\s+IF\s+NOT\s+EXISTS`).ReplaceAllString(statement, "")
			}
			if _, err := db.Exec(statement); err != nil {
				return fmt.Errorf("create remote %s schema index %q: %w", schema.name, statement, err)
			}
		}
	}
	if driver != "libsql" {
		if err := migrateRemoteLegacyClusterState(db, driver); err != nil {
			return fmt.Errorf("migrate remote legacy cluster state: %w", err)
		}
	}
	return nil
}

func rewriteRemoteSchemaDDL(ddl, driver, prefix string) string {
	driver = normalizeRemoteDriver(driver)
	tables := regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(ddl, -1)
	for _, match := range tables {
		name := match[1]
		identifier := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`)
		ddl = identifier.ReplaceAllString(ddl, prefix+name)
	}
	if driver != "libsql" {
		ddl = strings.ReplaceAll(ddl, "INTEGER PRIMARY KEY AUTOINCREMENT", "BIGSERIAL PRIMARY KEY")
		ddl = regexp.MustCompile(`(?i)\bINTEGER\b`).ReplaceAllString(ddl, "BIGINT")
		ddl = strings.ReplaceAll(ddl, "DATETIME", "TIMESTAMP")
		ddl = rewriteRemoteSQLiteExpressions(ddl, driver)
		ddl = regexp.MustCompile(`(?i)BOOLEAN(\s+NOT NULL)?\s+DEFAULT\s+1\b`).ReplaceAllString(ddl, "BOOLEAN${1} DEFAULT TRUE")
		ddl = regexp.MustCompile(`(?i)BOOLEAN(\s+NOT NULL)?\s+DEFAULT\s+0\b`).ReplaceAllString(ddl, "BOOLEAN${1} DEFAULT FALSE")
	}
	switch driver {
	case "postgres":
		ddl = regexp.MustCompile(`(?i)\bTIMESTAMP\b`).ReplaceAllString(ddl, "TIMESTAMPTZ")
	case "mssql":
		ddl = rewriteMSSQLSchema(ddl)
	case "mysql":
		ddl = strings.ReplaceAll(ddl, "BIGSERIAL PRIMARY KEY", "BIGINT PRIMARY KEY AUTO_INCREMENT")
		ddl = rewriteMySQLSchemaTextTypes(ddl)
	default:
		ddl = regexp.MustCompile(`(?i)CREATE\s+(UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).ReplaceAllString(ddl, "CREATE ${1}INDEX IF NOT EXISTS "+prefix+"$2")
	}
	return ddl
}

func migrateRemoteNullablePasswordHash(db *sql.DB, driver string) error {
	table := "usr_users"
	hasLegacyPassword, err := remoteColumnExists(db, driver, table, "password_hash")
	if err != nil {
		return err
	}
	if !hasLegacyPassword {
		return nil
	}
	switch driver {
	case "libsql":
		needsRebuild, err := libSQLNullablePasswordHashNeedsRebuild(db, table)
		if err != nil {
			return err
		}
		if needsRebuild {
			if err := createLibSQLPreMigrationSnapshot(db, table, time.Now().UTC()); err != nil {
				return fmt.Errorf("snapshot remote users table before rebuild: %w", err)
			}
		}
		return migrateSQLiteNullablePasswordHashForTable(db, table)
	case "postgres":
		_, err := db.Exec(`ALTER TABLE ` + table + ` ALTER COLUMN password_hash DROP NOT NULL`)
		return err
	case "mysql", "mariadb":
		var dataType string
		if err := db.QueryRow(`SELECT DATA_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'password_hash'`, table).Scan(&dataType); err != nil {
			return err
		}
		if _, err := db.Exec(`ALTER TABLE ` + table + ` MODIFY password_hash ` + strings.ToUpper(dataType) + ` NULL`); err != nil {
			return err
		}
	case "mssql":
		_, err := db.Exec(`ALTER TABLE ` + table + ` ALTER COLUMN password_hash NVARCHAR(MAX) NULL`)
		return err
	default:
		return fmt.Errorf("unsupported remote database driver %q", driver)
	}
	return nil
}

func migrateRemoteLegacyClusterState(db *sql.DB, driver string) error {
	const legacyTable = "srv_server_cluster_state"
	var columnQuery string
	switch driver {
	case "postgres":
		columnQuery = `SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'srv_server_cluster_state'`
	case "mysql":
		columnQuery = `SELECT column_name FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'srv_server_cluster_state'`
	case "mssql":
		columnQuery = `SELECT c.name FROM sys.columns c JOIN sys.tables t ON c.object_id = t.object_id WHERE t.name = 'srv_server_cluster_state'`
	case "libsql":
		columnQuery = `PRAGMA table_info(srv_server_cluster_state)`
	default:
		return fmt.Errorf("unsupported remote database driver %q", driver)
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	rows, err := db.QueryContext(ctx, columnQuery)
	if err != nil {
		return fmt.Errorf("inspect %s columns: %w", legacyTable, err)
	}
	columns := make(map[string]bool)
	for rows.Next() {
		var name string
		if driver == "libsql" {
			var cid, notNull, primaryKey int
			var dataType string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
				_ = rows.Close()
				return fmt.Errorf("read %s column: %w", legacyTable, err)
			}
		} else if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read %s column: %w", legacyTable, err)
		}
		columns[strings.ToLower(name)] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("read %s columns: %w", legacyTable, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close %s column results: %w", legacyTable, err)
	}
	if len(columns) == 0 {
		return nil
	}
	if !columns["key"] || !columns["value"] {
		return fmt.Errorf("legacy %s is missing key or value columns", legacyTable)
	}
	quote := `"`
	switch driver {
	case "mysql":
		quote = "`"
	case "mssql":
		quote = "["
	}
	quoted := func(name string) string {
		if driver == "mssql" {
			return "[" + name + "]"
		}
		return quote + name + quote
	}
	nodeID := "''"
	updatedAt := "CURRENT_TIMESTAMP"
	if columns["node_id"] {
		nodeID = "COALESCE(" + quoted("node_id") + ", '')"
	}
	if columns["updated_at"] {
		updatedAt = "COALESCE(" + quoted("updated_at") + ", CURRENT_TIMESTAMP)"
	}
	value := "COALESCE(" + quoted("value") + ", 'null')"
	if driver == "mssql" {
		query := "MERGE " + legacyTargetTable() + " AS target USING (SELECT " + quoted("key") + " AS [key], " + nodeID + " AS node_id, " + value + " AS value, " + updatedAt + " AS updated_at FROM " + legacyTable + ") AS source ON target.[key] = source.[key] AND target.node_id = source.node_id WHEN NOT MATCHED THEN INSERT ([key], node_id, value, updated_at) VALUES (source.[key], source.node_id, source.value, source.updated_at);"
		if _, err := db.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("copy rows from %s: %w", legacyTable, err)
		}
		return nil
	}
	verb, conflict := "INSERT", ""
	if driver == "mysql" {
		verb = "INSERT IGNORE"
	} else {
		conflict = ` ON CONFLICT ("key", node_id) DO NOTHING`
	}
	query := verb + " INTO " + legacyTargetTable() + " (" + quoted("key") + ", node_id, value, updated_at) SELECT " + quoted("key") + ", " + nodeID + ", " + value + ", " + updatedAt + " FROM " + legacyTable + conflict
	if _, err := db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("copy rows from %s: %w", legacyTable, err)
	}
	return nil
}

func legacyTargetTable() string {
	return "srv_cluster_state"
}

func stripSQLLineComments(statement string) string {
	lines := strings.Split(statement, "\n")
	clean := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		clean = append(clean, line)
	}
	return strings.Join(clean, "\n")
}

func rewriteMSSQLSchema(ddl string) string {
	ddl = rewriteMSSQLSchemaTextTypes(ddl)
	ddl = regexp.MustCompile(`(?im)^(\s*)(key|timestamp|read)(\s+)`).ReplaceAllString(ddl, `${1}[${2}]${3}`)
	ddl = strings.ReplaceAll(ddl, "BIGSERIAL PRIMARY KEY", "INT IDENTITY(1,1) PRIMARY KEY")
	ddl = regexp.MustCompile(`(?i)\bBLOB\b`).ReplaceAllString(ddl, "VARBINARY(MAX)")
	ddl = regexp.MustCompile(`(?i)\s+ON\s+DELETE\s+(?:SET\s+NULL|CASCADE)\b`).ReplaceAllString(ddl, "")
	ddl = regexp.MustCompile(`(?i)\bCURRENT_TIMESTAMP\b`).ReplaceAllString(ddl, "SYSUTCDATETIME()")
	ddl = regexp.MustCompile(`(?im)^(\s*(?:\[[a-zA-Z_][a-zA-Z0-9_]*\]|[a-zA-Z_][a-zA-Z0-9_]*)\s+)TIMESTAMP(\s|[,;)])`).ReplaceAllString(ddl, `${1}DATETIME2${2}`)
	ddl = regexp.MustCompile(`(?i)\bBOOLEAN\b`).ReplaceAllString(ddl, "BIT")
	ddl = regexp.MustCompile(`(?i)\bDEFAULT\s+TRUE\b`).ReplaceAllString(ddl, "DEFAULT 1")
	ddl = regexp.MustCompile(`(?i)\bDEFAULT\s+FALSE\b`).ReplaceAllString(ddl, "DEFAULT 0")
	ddl = regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).ReplaceAllString(ddl, "IF OBJECT_ID(N'$1', N'U') IS NULL BEGIN CREATE TABLE $1")
	ddl = regexp.MustCompile(`(?im)(ON\s+[a-zA-Z_][a-zA-Z0-9_]*\s*\()([^)]*)`).ReplaceAllStringFunc(ddl, func(match string) string {
		parts := regexp.MustCompile(`(?im)^(ON\s+[a-zA-Z_][a-zA-Z0-9_]*\s*\()([^)]*)`).FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		columns := regexp.MustCompile(`(?i)\b(key|timestamp|read)\b`).ReplaceAllString(parts[2], `[$1]`)
		return parts[1] + columns
	})
	ddl = regexp.MustCompile(`(?i)(CREATE\s+UNIQUE\s+INDEX\s+IF\s+NOT\s+EXISTS\s+idx_users_phone_unique\s+ON\s+(?:usr_)?users\s*\(\s*phone\s*\))`).ReplaceAllString(ddl, "$1 WHERE phone IS NOT NULL")
	return regexp.MustCompile(`(?i)CREATE\s+(UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)\s+ON\s+([^;]+)`).ReplaceAllString(ddl, "IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = '$2') CREATE ${1}INDEX $2 ON $3")
}

func migrateMSSQLNullablePhoneUniqueness(db *sql.DB) error {
	query := `DECLARE @constraint_name sysname;
SELECT TOP (1) @constraint_name = kc.name
FROM sys.key_constraints kc
JOIN sys.index_columns ic ON ic.object_id = kc.parent_object_id AND ic.index_id = kc.unique_index_id
JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
JOIN sys.tables t ON t.object_id = kc.parent_object_id
WHERE kc.type = 'UQ' AND t.name = 'usr_users' AND c.name = 'phone'
GROUP BY kc.name
HAVING COUNT(*) = 1;
IF @constraint_name IS NOT NULL
BEGIN
  DECLARE @drop_sql NVARCHAR(512) = N'ALTER TABLE [usr_users] DROP CONSTRAINT ' + QUOTENAME(@constraint_name);
  EXEC(@drop_sql);
END;`
	if _, err := db.Exec(query); err != nil {
		return fmt.Errorf("migrate nullable users.phone uniqueness: %w", err)
	}
	return nil
}

func rewriteRemoteSQLiteExpressions(schema, driver string) string {
	var unixSeconds string
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "postgres", "postgresql", "pgsql", "pgx":
		unixSeconds = "CAST(EXTRACT(EPOCH FROM CURRENT_TIMESTAMP) AS BIGINT)"
	case "mysql", "mariadb":
		unixSeconds = "UNIX_TIMESTAMP(CURRENT_TIMESTAMP)"
	case "mssql":
		unixSeconds = "DATEDIFF_BIG(SECOND, '1970-01-01', SYSUTCDATETIME())"
	default:
		return schema
	}
	return strings.ReplaceAll(schema, "strftime('%s', 'now')", unixSeconds)
}

func rewriteMySQLSchemaTextTypes(ddl string) string {
	ddl = regexp.MustCompile(`(?i)\bTIMESTAMP\b`).ReplaceAllString(ddl, "DATETIME")
	indexed := make(map[string]map[string]struct{})
	for _, match := range regexp.MustCompile(`(?i)CREATE\s+(?:UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+[a-zA-Z_][a-zA-Z0-9_]*\s+ON\s+([a-zA-Z_][a-zA-Z0-9_]*)\s*\(([^)]*)\)`).FindAllStringSubmatch(ddl, -1) {
		columns := indexed[strings.ToLower(match[1])]
		if columns == nil {
			columns = make(map[string]struct{})
			indexed[strings.ToLower(match[1])] = columns
		}
		for _, item := range strings.Split(match[2], ",") {
			name := strings.Fields(strings.TrimSpace(item))[0]
			columns[strings.ToLower(name)] = struct{}{}
		}
	}
	lines := strings.Split(ddl, "\n")
	table := ""
	tableStart := regexp.MustCompile(`(?i)^\s*CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)\s*\(`)
	textColumn := regexp.MustCompile(`(?i)^(\s*[a-zA-Z_][a-zA-Z0-9_]*\s+)TEXT\b`)
	for i, line := range lines {
		if match := tableStart.FindStringSubmatch(line); len(match) == 2 {
			table = strings.ToLower(match[1])
		}
		if table != "" {
			if match := textColumn.FindStringSubmatch(line); len(match) == 2 {
				columnName := strings.ToLower(strings.Fields(strings.TrimSpace(match[1]))[0])
				_, indexedColumn := indexed[table][columnName]
				if indexedColumn || regexp.MustCompile(`(?i)\b(?:UNIQUE|PRIMARY\s+KEY)\b`).MatchString(line) {
					lines[i] = textColumn.ReplaceAllString(line, `${1}VARCHAR(191)`)
				} else {
					lines[i] = textColumn.ReplaceAllString(line, `${1}LONGTEXT`)
					lines[i] = regexp.MustCompile(`(?i)DEFAULT\s+'([^']*)'`).ReplaceAllString(lines[i], "DEFAULT ('$1')")
				}
			}
			if strings.Contains(line, ");") {
				table = ""
			}
		}
	}
	return strings.Join(lines, "\n")
}

func rewriteMSSQLSchemaTextTypes(ddl string) string {
	indexed := make(map[string]map[string]struct{})
	compositeUnique := make(map[string]map[string]struct{})
	for _, match := range regexp.MustCompile(`(?i)CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF\s+NOT\s+EXISTS\s+)?[a-zA-Z_][a-zA-Z0-9_]*\s+ON\s+([a-zA-Z_][a-zA-Z0-9_]*)\s*\(([^)]*)\)`).FindAllStringSubmatch(ddl, -1) {
		columns := indexed[strings.ToLower(match[1])]
		if columns == nil {
			columns = make(map[string]struct{})
			indexed[strings.ToLower(match[1])] = columns
		}
		for _, item := range strings.Split(match[2], ",") {
			fields := strings.Fields(strings.TrimSpace(item))
			if len(fields) > 0 {
				columns[strings.ToLower(fields[0])] = struct{}{}
			}
		}
	}
	lines := strings.Split(ddl, "\n")
	table := ""
	tableStart := regexp.MustCompile(`(?i)^\s*CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)\s*\(`)
	textColumn := regexp.MustCompile(`(?i)^(\s*[a-zA-Z_][a-zA-Z0-9_]*\s+)TEXT\b`)
	for _, line := range lines {
		if match := tableStart.FindStringSubmatch(line); len(match) == 2 {
			table = strings.ToLower(match[1])
		}
		if table != "" {
			if match := regexp.MustCompile(`(?i)\b(?:UNIQUE|PRIMARY\s+KEY)\s*\(([^)]*)\)`).FindStringSubmatch(line); len(match) == 2 {
				if compositeUnique[table] == nil {
					compositeUnique[table] = make(map[string]struct{})
				}
				for _, item := range strings.Split(match[1], ",") {
					fields := strings.Fields(strings.TrimSpace(item))
					if len(fields) > 0 {
						compositeUnique[table][strings.ToLower(fields[0])] = struct{}{}
					}
				}
			}
			if strings.Contains(line, ");") {
				table = ""
			}
		}
	}
	table = ""
	for i, line := range lines {
		if match := tableStart.FindStringSubmatch(line); len(match) == 2 {
			table = strings.ToLower(match[1])
		}
		if table != "" {
			if match := textColumn.FindStringSubmatch(line); len(match) == 2 {
				column := strings.ToLower(strings.Fields(strings.TrimSpace(match[1]))[0])
				if _, exists := compositeUnique[table][column]; exists {
					lines[i] = textColumn.ReplaceAllString(line, `${1}NVARCHAR(255)`)
				} else if _, exists := indexed[table][column]; exists || regexp.MustCompile(`(?i)\b(?:UNIQUE|PRIMARY\s+KEY)\b`).MatchString(line) {
					lines[i] = textColumn.ReplaceAllString(line, `${1}NVARCHAR(450)`)
				} else {
					lines[i] = textColumn.ReplaceAllString(line, `${1}NVARCHAR(MAX)`)
				}
			}
			if strings.Contains(line, ");") {
				table = ""
			}
		}
	}
	return strings.Join(lines, "\n")
}

func normalizeRemoteDriver(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "turso":
		return "libsql"
	case "postgresql", "pgsql":
		return "postgres"
	case "mariadb":
		return "mysql"
	case "sqlserver":
		return "mssql"
	default:
		return strings.ToLower(strings.TrimSpace(driver))
	}
}

func remoteColumnExists(db *sql.DB, driver, table, column string) (bool, error) {
	var count int
	switch normalizeRemoteDriver(driver) {
	case "postgres":
		err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`, table, column).Scan(&count)
		return count > 0, err
	case "mysql", "mariadb":
		err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`, table, column).Scan(&count)
		return count > 0, err
	case "mssql":
		err := db.QueryRow(`SELECT COUNT(*) FROM sys.columns c JOIN sys.tables t ON c.object_id = t.object_id WHERE t.name = ? AND c.name = ?`, table, column).Scan(&count)
		return count > 0, err
	default:
		rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			return false, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, dataType string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
				return false, err
			}
			if name == column {
				return true, nil
			}
		}
		return false, rows.Err()
	}
}

func applyRemoteSchemaUpdates(db *sql.DB, driver, schemaName string) error {
	updates := serverSchemaUpdates
	tablePrefix := "srv_"
	if schemaName == "users" {
		updates = usersSchemaUpdates
		tablePrefix = "usr_"
	}
	phases := [4][]string{}
	for _, update := range updates {
		normalized := strings.ToUpper(strings.TrimSpace(update))
		switch {
		case strings.HasPrefix(normalized, "CREATE TABLE"):
			phases[0] = append(phases[0], update)
		case strings.HasPrefix(normalized, "ALTER TABLE") && strings.Contains(normalized, " ADD COLUMN "):
			phases[1] = append(phases[1], update)
		case strings.HasPrefix(normalized, "CREATE INDEX"), strings.HasPrefix(normalized, "CREATE UNIQUE INDEX"), strings.HasPrefix(normalized, "CREATE VIEW"), strings.HasPrefix(normalized, "CREATE TRIGGER"):
			phases[3] = append(phases[3], update)
		default:
			phases[2] = append(phases[2], update)
		}
	}
	updates = make([]string, 0)
	for _, phase := range phases {
		updates = append(updates, phase...)
	}
	for _, update := range updates {
		query := rewriteRemoteTableNamesForPrefix(update, tablePrefix)
		if driver == "mssql" {
			if index := regexp.MustCompile(`(?i)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindStringSubmatch(query); len(index) == 2 {
				var exists int
				if err := db.QueryRow(`SELECT COUNT(*) FROM sys.indexes WHERE name = ?`, index[1]).Scan(&exists); err != nil {
					return fmt.Errorf("check %s schema index %s: %w", schemaName, index[1], err)
				}
				if exists != 0 {
					continue
				}
				query = regexp.MustCompile(`(?i)\s+IF\s+NOT\s+EXISTS`).ReplaceAllString(query, "")
			}
			if alter := regexp.MustCompile(`(?i)^\s*ALTER\s+TABLE\s+([a-zA-Z_][a-zA-Z0-9_]*)\s+ADD\s+(?:COLUMN\s+)?([a-zA-Z_][a-zA-Z0-9_]*)`).FindStringSubmatch(query); len(alter) == 3 {
				var exists int
				if err := db.QueryRow(`SELECT COUNT(*) FROM sys.columns c JOIN sys.tables t ON c.object_id = t.object_id WHERE t.name = ? AND c.name = ?`, alter[1], alter[2]).Scan(&exists); err != nil {
					return fmt.Errorf("check %s schema column %s.%s: %w", schemaName, alter[1], alter[2], err)
				}
				if exists != 0 {
					if strings.EqualFold(alter[2], "token_hash") {
						var dataType string
						var maxLength int
						if err := db.QueryRow(`SELECT ty.name, c.max_length FROM sys.columns c JOIN sys.types ty ON c.user_type_id = ty.user_type_id JOIN sys.tables t ON c.object_id = t.object_id WHERE t.name = ? AND c.name = ?`, alter[1], alter[2]).Scan(&dataType, &maxLength); err != nil {
							return fmt.Errorf("inspect remote %s token hash column %s.%s: %w", schemaName, alter[1], alter[2], err)
						}
						if strings.EqualFold(dataType, "nvarchar") && maxLength < 0 {
							if _, err := db.Exec("ALTER TABLE [" + alter[1] + "] ALTER COLUMN [token_hash] VARCHAR(64) NULL"); err != nil {
								return fmt.Errorf("size remote %s token hash column %s.%s: %w", schemaName, alter[1], alter[2], err)
							}
						}
					}
					continue
				}
				query = regexp.MustCompile(`(?i)\bBOOLEAN\b`).ReplaceAllString(query, "BIT")
				query = regexp.MustCompile(`(?i)\bDEFAULT\s+TRUE\b`).ReplaceAllString(query, "DEFAULT 1")
				query = regexp.MustCompile(`(?i)\bDEFAULT\s+FALSE\b`).ReplaceAllString(query, "DEFAULT 0")
				query = regexp.MustCompile(`(?i)\bDATETIME\b`).ReplaceAllString(query, "DATETIME2")
				query = regexp.MustCompile(`(?i)(ADD\s+token_hash\s+)TEXT\b`).ReplaceAllString(query, `${1}VARCHAR(64)`)
				query = regexp.MustCompile(`(?i)\bADD\s+COLUMN\b`).ReplaceAllString(query, "ADD")
			}
			if strings.Contains(strings.ToUpper(query), "CREATE TABLE IF NOT EXISTS") {
				query = strings.ReplaceAll(query, "INTEGER PRIMARY KEY AUTOINCREMENT", "INT IDENTITY(1,1) PRIMARY KEY")
				query = rewriteMSSQLSchemaTextTypes(query)
				query = regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).ReplaceAllString(query, "IF OBJECT_ID(N'$1', N'U') IS NULL BEGIN CREATE TABLE $1") + " END"
				query = strings.ReplaceAll(query, "DATETIME", "DATETIME2")
				query = regexp.MustCompile(`(?i)\bBOOLEAN\b`).ReplaceAllString(query, "BIT")
				query = regexp.MustCompile(`(?i)\bDEFAULT\s+TRUE\b`).ReplaceAllString(query, "DEFAULT 1")
				query = regexp.MustCompile(`(?i)\bDEFAULT\s+FALSE\b`).ReplaceAllString(query, "DEFAULT 0")
			}
		}
		if driver == "mysql" || driver == "mariadb" {
			index := regexp.MustCompile(`(?i)^\s*CREATE\s+(?:UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindStringSubmatch(query)
			if len(index) == 2 {
				if schemaName == "server" && strings.EqualFold(index[1], "idx_join_tokens_hash") {
					if _, err := db.Exec(`ALTER TABLE srv_server_join_tokens MODIFY token_hash VARCHAR(64)`); err != nil {
						return fmt.Errorf("size remote join-token hash column: %w", err)
					}
				}
				var exists int
				if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema = DATABASE() AND index_name = ?`, index[1]).Scan(&exists); err != nil {
					return fmt.Errorf("check %s schema index %s: %w", schemaName, index[1], err)
				}
				if exists != 0 {
					continue
				}
				query = regexp.MustCompile(`(?i)\s+IF\s+NOT\s+EXISTS`).ReplaceAllString(query, "")
			}
		}
		if _, err := db.Exec(query); err != nil && !isColumnExistsError(err) {
			return fmt.Errorf("update remote %s schema with statement %q: %w", schemaName, query, err)
		}
	}
	if schemaName == "users" {
		tableName := remoteTableNameForPrefix("email_verifications", tablePrefix)
		if err := migrateRemoteEmailVerificationOwners(db, driver, tableName); err != nil {
			return fmt.Errorf("migrate remote email verification owners: %w", err)
		}
	}
	return nil
}

// ParseConnectionString parses a database connection string and returns config
func ParseConnectionString(connString string) (*DatabaseConfig, error) {
	config := &DatabaseConfig{
		Options: make(map[string]string),
	}

	if strings.HasPrefix(connString, "sqlite://") || strings.HasPrefix(connString, "sqlite:") {
		config.Type = "sqlite"
		config.Database = strings.TrimPrefix(connString, "sqlite://")
		config.Database = strings.TrimPrefix(config.Database, "sqlite:")
		config.Database = strings.TrimPrefix(config.Database, "//")
		return config, nil
	}
	if strings.HasPrefix(strings.ToLower(connString), "libsql://") || strings.HasPrefix(strings.ToLower(connString), "https://") || strings.HasPrefix(strings.ToLower(connString), "http://") {
		if _, err := validateLibSQLURL(connString); err != nil {
			return nil, err
		}
		config.Type = "libsql"
		config.Database = connString
		return config, nil
	}

	if strings.HasPrefix(connString, "postgres://") || strings.HasPrefix(connString, "postgresql://") || strings.HasPrefix(connString, "mysql://") || strings.HasPrefix(connString, "mariadb://") {
		parsed, err := url.Parse(connString)
		if err != nil || parsed.Hostname() == "" {
			return nil, fmt.Errorf("invalid database connection URL; use the URL form")
		}
		switch parsed.Scheme {
		case "postgres", "postgresql":
			config.Type = "postgres"
		case "mysql", "mariadb":
			config.Type = "mysql"
		}
		config.Host = parsed.Hostname()
		if parsed.Port() != "" {
			config.Port, _ = strconv.Atoi(parsed.Port())
		}
		config.Database = strings.TrimPrefix(parsed.Path, "/")
		if parsed.User != nil {
			config.Username = parsed.User.Username()
			config.Password, _ = parsed.User.Password()
		}
		for key, values := range parsed.Query() {
			if len(values) > 0 {
				config.Options[key] = values[len(values)-1]
			}
		}
		config.SSLMode = parsed.Query().Get("sslmode")
		return config, nil
	}

	if strings.HasPrefix(connString, "sqlserver://") || strings.HasPrefix(connString, "mssql://") {
		config.Type = "mssql"
		parsed, err := url.Parse(connString)
		if err != nil || parsed.Hostname() == "" {
			return nil, fmt.Errorf("invalid MSSQL connection URL; use sqlserver://user:password@host:1433?database=name")
		}
		config.Host = parsed.Hostname()
		if parsed.Port() != "" {
			config.Port, _ = strconv.Atoi(parsed.Port())
		}
		if parsed.User != nil {
			config.Username = parsed.User.Username()
			config.Password, _ = parsed.User.Password()
		}
		config.Database = parsed.Query().Get("database")
		if config.Database == "" {
			config.Database = strings.TrimPrefix(parsed.Path, "/")
		}
		for key, values := range parsed.Query() {
			if len(values) > 0 {
				config.Options[key] = values[len(values)-1]
			}
		}
		return config, nil
	}

	if strings.HasPrefix(connString, "mongodb://") || strings.HasPrefix(connString, "mongo://") {
		return nil, fmt.Errorf("MongoDB is not supported: weather service requires SQL database for relational queries")
	}

	// Assume raw SQLite path
	config.Type = "sqlite"
	config.Database = connString
	return config, nil
}

// OpenConfigured opens the configured PostgreSQL or MySQL database using its
// connection URL or individual connection fields.
func OpenConfigured(driver, connectionURL, host string, port int, name, username, password, sslmode string) (*sql.DB, error) {
	return openConfiguredScoped(driver, connectionURL, host, port, name, username, password, sslmode, "")
}

// OpenConfiguredServer opens the configured remote server database with its canonical table prefix.
func OpenConfiguredServer(driver, connectionURL, host string, port int, name, username, password, sslmode string) (*sql.DB, error) {
	return openConfiguredScoped(driver, connectionURL, host, port, name, username, password, sslmode, "srv_")
}

// OpenConfiguredServerWithToken opens a server database using credentials
// supplied by a caller without persisting them to application configuration.
func OpenConfiguredServerWithToken(driver, connectionURL, host string, port int, name, username, password, token, sslmode string) (*sql.DB, error) {
	return openConfiguredScopedWithToken(driver, connectionURL, host, port, name, username, password, &token, sslmode, "srv_")
}

// ResolveSQLiteDatabaseURL converts a SQLite file path or file URL to one
// absolute file path under the configured database directory when relative.
func ResolveSQLiteDatabaseURL(databaseURL string) (string, error) {
	raw := strings.TrimSpace(databaseURL)
	if raw == "" || raw == ":memory:" {
		return "", fmt.Errorf("SQLite database path is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid SQLite database path")
	}
	path := raw
	switch strings.ToLower(parsed.Scheme) {
	case "file":
		if parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Host != "" && parsed.Host != "localhost") {
			return "", fmt.Errorf("invalid SQLite file URL")
		}
		path = parsed.Path
	case "sqlite":
		if parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Host != "" && parsed.Host != "localhost" {
			return "", fmt.Errorf("invalid SQLite URL")
		}
		path = strings.TrimPrefix(raw, "sqlite:")
		path = strings.TrimPrefix(path, "//")
	default:
		if parsed.Scheme != "" {
			return "", fmt.Errorf("unsupported SQLite URL scheme")
		}
		if strings.Contains(raw, "?") || strings.Contains(raw, "#") {
			return "", fmt.Errorf("SQLite paths must not include query or fragment values")
		}
	}
	if path == "" {
		return "", fmt.Errorf("SQLite database path is required")
	}
	relativeRoot := ""
	if !filepath.IsAbs(path) {
		directories, err := paths.GetAppDirectories()
		if err != nil {
			return "", fmt.Errorf("resolve SQLite database directory")
		}
		relativeRoot, err = filepath.Abs(paths.GetDatabaseDir(directories))
		if err != nil {
			return "", fmt.Errorf("resolve SQLite database directory")
		}
		path = filepath.Join(relativeRoot, path)
	}
	absolute, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", fmt.Errorf("resolve SQLite database path")
	}
	if relativeRoot != "" {
		relative, err := filepath.Rel(relativeRoot, absolute)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("relative SQLite database path escapes the database directory")
		}
	}
	return absolute, nil
}

func openSQLiteConnectionTest(databaseURL string) (*sql.DB, error) {
	path, err := ResolveSQLiteDatabaseURL(databaseURL)
	if err != nil {
		return nil, err
	}
	dsn, err := sqliteStoreDSN(path)
	if err != nil {
		return nil, err
	}
	return sql.Open("sqlite", dsn)
}

func openConfiguredScoped(driver, connectionURL, host string, port int, name, username, password, sslmode, tablePrefix string) (*sql.DB, error) {
	return openConfiguredScopedWithToken(driver, connectionURL, host, port, name, username, password, nil, sslmode, tablePrefix)
}

func openConfiguredScopedWithToken(driver, connectionURL, host string, port int, name, username, password string, tokenOverride *string, sslmode, tablePrefix string) (*sql.DB, error) {
	driver = strings.ToLower(strings.TrimSpace(driver))
	if driver == "sqlite" && strings.TrimSpace(connectionURL) != "" {
		return openSQLiteConnectionTest(connectionURL)
	}
	if strings.TrimSpace(connectionURL) != "" {
		parsed, err := ParseConnectionString(connectionURL)
		if err != nil {
			return nil, err
		}
		driver = parsed.Type
		if driver == "libsql" {
			token := ""
			if tokenOverride != nil {
				token = *tokenOverride
			} else {
				configuredToken, _, err := appconfig.ReadSetting("server.database.token")
				if err != nil {
					return nil, fmt.Errorf("read libSQL authentication token: %w", err)
				}
				token = settingText(configuredToken)
			}
			return openLibSQLScoped(connectionURL, token, tablePrefix)
		}
		if driver == "postgres" {
			db, err := openRemoteSQLDriverScoped("postgres", connectionURL, tablePrefix)
			if err != nil {
				return nil, fmt.Errorf("open PostgreSQL database: %w", err)
			}
			return db, nil
		}
		if parsed.Type == "mssql" {
			return openMSSQLFromParts(parsed.Host, parsed.Port, parsed.Database, parsed.Username, parsed.Password, parsed.Options, tablePrefix)
		}
		return openMySQLFromParts(parsed.Host, parsed.Port, parsed.Database, parsed.Username, parsed.Password, parsed.Options, tablePrefix)
	}
	switch driver {
	case "libsql", "turso":
		token := ""
		if tokenOverride != nil {
			token = *tokenOverride
		} else {
			configuredToken, _, err := appconfig.ReadSetting("server.database.token")
			if err != nil {
				return nil, fmt.Errorf("read libSQL authentication token: %w", err)
			}
			token = settingText(configuredToken)
		}
		libsqlURL := strings.TrimSpace(host)
		if libsqlURL != "" && !strings.Contains(libsqlURL, "://") {
			libsqlURL = "libsql://" + libsqlURL
		}
		return openLibSQLScoped(libsqlURL, token, tablePrefix)
	case "postgres", "postgresql", "pgsql":
		if port == 0 {
			port = 5432
		}
		query := url.Values{}
		if sslmode != "" {
			query.Set("sslmode", sslmode)
		}
		u := &url.URL{Scheme: "postgres", Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/" + name}
		if strings.HasPrefix(host, "unix://") {
			socketURL, parseErr := url.Parse(host)
			if parseErr != nil || !filepath.IsAbs(socketURL.Path) {
				return nil, fmt.Errorf("invalid PostgreSQL Unix socket directory")
			}
			u.Host = ""
			query.Set("host", socketURL.Path)
			query.Set("port", strconv.Itoa(port))
		}
		if username != "" {
			u.User = url.UserPassword(username, password)
		}
		u.RawQuery = query.Encode()
		connectionString := u.String()
		if strings.HasPrefix(host, "unix://") {
			userinfo := ""
			if username != "" {
				userinfo = url.UserPassword(username, password).String() + "@"
			}
			connectionString = "postgres://" + userinfo + "/" + url.PathEscape(name) + "?" + query.Encode()
		}
		db, err := openRemoteSQLDriverScoped("postgres", connectionString, tablePrefix)
		if err != nil {
			return nil, fmt.Errorf("open PostgreSQL database: %w", err)
		}
		return db, nil
	case "mysql", "mariadb":
		return openMySQLFromParts(host, port, name, username, password, map[string]string{"parseTime": "true"}, tablePrefix)
	case "mssql", "sqlserver":
		tlsFiles, err := readDatabaseTLSFiles()
		if err != nil {
			return nil, err
		}
		options, err := mssqlTLSOptions(sslmode, nil, tlsFiles)
		if err != nil {
			return nil, err
		}
		return openMSSQLFromParts(host, port, name, username, password, options, tablePrefix, tlsFiles)
	default:
		return nil, fmt.Errorf("unsupported remote database driver %q", driver)
	}
}

func openLibSQLScoped(connectionURL, token, tablePrefix string) (*sql.DB, error) {
	if strings.TrimSpace(connectionURL) == "" {
		return nil, fmt.Errorf("libSQL requires a remote server URL")
	}
	if tablePrefix != "" && tablePrefix != "srv_" && tablePrefix != "usr_" {
		return nil, fmt.Errorf("invalid remote database table prefix")
	}
	if _, err := validateLibSQLURL(connectionURL); err != nil {
		return nil, err
	}
	options := make([]libsql.Option, 0, 1)
	if token != "" {
		options = append(options, libsql.WithAuthToken(token))
	}
	connector, err := libsql.NewConnector(connectionURL, options...)
	if err != nil {
		return nil, fmt.Errorf("open libSQL connector: %w", err)
	}
	db := sql.OpenDB(&rewritingSQLConnector{base: connector, dialect: "libsql", tablePrefix: tablePrefix})
	remoteDBHandles.Store(db, "libsql")
	if tablePrefix != "" {
		remoteDBTablePrefixes.Store(db, tablePrefix)
	}
	return db, nil
}

func validateLibSQLURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("invalid libSQL server URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "libsql" && scheme != "https" && scheme != "http" {
		return nil, fmt.Errorf("libSQL server URL must use libsql://, https://, or private-network http://")
	}
	for key := range u.Query() {
		if strings.EqualFold(key, "authtoken") || strings.EqualFold(key, "auth_token") || strings.EqualFold(key, "jwt") || strings.EqualFold(key, "tls") {
			return nil, fmt.Errorf("libSQL server URL contains forbidden query parameter %q", key)
		}
	}
	if scheme == "http" && !isPrivateLibSQLHost(u.Hostname()) {
		return nil, fmt.Errorf("libSQL HTTP URLs are allowed only for loopback or private-network hosts")
	}
	return u, nil
}

func isPrivateLibSQLHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addresses) == 0 {
		return false
	}
	for _, address := range addresses {
		if address.IP == nil || (!address.IP.IsPrivate() && !address.IP.IsLoopback()) {
			return false
		}
	}
	return true
}

type databaseTLSFiles struct {
	CA   string
	Cert string
	Key  string
}

func readDatabaseTLSFiles() (databaseTLSFiles, error) {
	var files databaseTLSFiles
	for key, destination := range map[string]*string{
		"server.database.ssl_ca":   &files.CA,
		"server.database.ssl_cert": &files.Cert,
		"server.database.ssl_key":  &files.Key,
	} {
		value, _, err := appconfig.ReadSetting(key)
		if err != nil {
			return databaseTLSFiles{}, fmt.Errorf("read database TLS setting %s: %w", key, err)
		}
		path, err := resolveDatabaseTLSFile(appconfig.CurrentConfigDir(), settingText(value))
		if err != nil {
			return databaseTLSFiles{}, fmt.Errorf("resolve database TLS setting %s: %w", key, err)
		}
		*destination = path
	}
	if (files.Cert == "") != (files.Key == "") {
		return databaseTLSFiles{}, fmt.Errorf("server.database.ssl_cert and server.database.ssl_key must be configured together")
	}
	if files.Key != "" {
		info, err := os.Stat(files.Key)
		if err != nil {
			return databaseTLSFiles{}, fmt.Errorf("inspect database TLS private key: %w", err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			return databaseTLSFiles{}, fmt.Errorf("database TLS private key permissions must exclude group and other access")
		}
	}
	return files, nil
}

func resolveDatabaseTLSFile(configDir, configuredPath string) (string, error) {
	configuredPath = strings.TrimSpace(configuredPath)
	if configuredPath == "" {
		return "", nil
	}
	if strings.TrimSpace(configDir) == "" {
		return "", fmt.Errorf("configuration directory is unavailable")
	}
	sslDir, err := filepath.Abs(filepath.Join(configDir, "ssl"))
	if err != nil {
		return "", fmt.Errorf("resolve SSL directory: %w", err)
	}
	path := configuredPath
	if !filepath.IsAbs(path) {
		path = filepath.Join(sslDir, path)
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve certificate path: %w", err)
	}
	relative, err := filepath.Rel(sslDir, path)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("certificate path must be inside the configuration SSL directory")
	}
	sslReal, err := filepath.EvalSymlinks(sslDir)
	if err != nil {
		return "", fmt.Errorf("resolve configuration SSL directory: %w", err)
	}
	pathReal, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve certificate file: %w", err)
	}
	resolvedRelative, err := filepath.Rel(sslReal, pathReal)
	if err != nil || resolvedRelative == ".." || strings.HasPrefix(resolvedRelative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("certificate path must resolve inside the configuration SSL directory")
	}
	info, err := os.Stat(pathReal)
	if err != nil {
		return "", fmt.Errorf("inspect certificate file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("certificate path must be a regular file")
	}
	return pathReal, nil
}

func mssqlTLSOptions(sslmode string, options map[string]string, files databaseTLSFiles) (map[string]string, error) {
	result := make(map[string]string, len(options)+2)
	for key, value := range options {
		result[key] = value
	}
	mode := strings.ToLower(strings.TrimSpace(sslmode))
	if mode != "" {
		switch mode {
		case "disable":
			result["encrypt"] = "disable"
		case "require":
			result["encrypt"] = "true"
			result["TrustServerCertificate"] = "true"
		case "verify-full":
			result["encrypt"] = "true"
			result["TrustServerCertificate"] = "false"
		default:
			return nil, fmt.Errorf("unsupported SQL Server TLS mode")
		}
	}
	if files.CA != "" {
		if mode == "disable" {
			return nil, fmt.Errorf("server.database.ssl_ca cannot be used with disabled database TLS")
		}
		if _, exists := findMapKeyFold(result, "certificate"); !exists {
			result["certificate"] = files.CA
		}
		if mode == "" {
			result["encrypt"] = "true"
			result["TrustServerCertificate"] = "false"
		}
	}
	if files.Cert != "" {
		if mode == "disable" {
			return nil, fmt.Errorf("client certificates cannot be used with disabled database TLS")
		}
		if mode == "" {
			result["encrypt"] = "true"
		}
	}
	return result, nil
}

func findMapKeyFold(values map[string]string, key string) (string, bool) {
	for existing := range values {
		if strings.EqualFold(existing, key) {
			return existing, true
		}
	}
	return "", false
}

func ColumnExists(handle interface{}, table, column string) (bool, error) {
	var db *sql.DB
	switch value := handle.(type) {
	case *sql.DB:
		db = value
	case *Store:
		db = value.DB()
	}
	if db == nil || !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(table) || !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(column) {
		return false, fmt.Errorf("invalid database table or column")
	}
	if IsRemoteDatabase(db) {
		table = remoteTableNameForPrefix(table, RemoteDatabaseTablePrefix(db))
		if RemoteDatabaseDialect(db) == "libsql" {
			var count int
			if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&count); err != nil {
				return false, err
			}
			return count > 0, nil
		}
		query := `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`
		if RemoteDatabaseDialect(db) == "mysql" || RemoteDatabaseDialect(db) == "mariadb" {
			query = `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`
		}
		var count int
		if err := db.QueryRow(query, table, column).Scan(&count); err != nil {
			return false, err
		}
		return count > 0, nil
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, table, column).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// ColumnExistsTx checks a column inside the caller's write transaction so
// schema inspection and migration changes share one transaction.
func ColumnExistsTx(tx *sql.Tx, store *Store, table, column string) (bool, error) {
	if tx == nil || store == nil || !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(table) || !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(column) {
		return false, fmt.Errorf("invalid database table or column")
	}
	db := store.DB()
	if db == nil {
		return false, fmt.Errorf("database store is unavailable")
	}
	query := `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`
	args := []interface{}{table, column}
	if IsRemoteDatabase(db) {
		table = remoteTableNameForPrefix(table, RemoteDatabaseTablePrefix(db))
		dialect := RemoteDatabaseDialect(db)
		if dialect == "libsql" {
			query = `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`
		} else {
			query = `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`
		}
		if dialect == "mysql" || dialect == "mariadb" {
			query = `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`
		}
		args = []interface{}{table, column}
	}
	var count int
	if err := tx.QueryRow(query, args...).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func openMySQLFromParts(host string, port int, name, username, password string, options map[string]string, tablePrefix string) (*sql.DB, error) {
	if port == 0 {
		port = 3306
	}
	cfg := mysql.NewConfig()
	network, address := "tcp", net.JoinHostPort(host, strconv.Itoa(port))
	if strings.HasPrefix(host, "unix://") {
		socketURL, parseErr := url.Parse(host)
		if parseErr != nil || !filepath.IsAbs(socketURL.Path) {
			return nil, fmt.Errorf("invalid MySQL Unix socket path")
		}
		network, address = "unix", socketURL.Path
	}
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr, cfg.DBName, cfg.ParseTime = username, password, network, address, name, true
	if cfg.Params == nil {
		cfg.Params = make(map[string]string)
	}
	for key, value := range options {
		cfg.Params[key] = value
	}
	db, err := openRemoteSQLDriverScoped("mysql", cfg.FormatDSN(), tablePrefix)
	if err != nil {
		return nil, fmt.Errorf("open MySQL database: %w", err)
	}
	return db, nil
}

func openMSSQLFromParts(host string, port int, name, username, password string, options map[string]string, tablePrefix string, tlsFiles ...databaseTLSFiles) (*sql.DB, error) {
	if port == 0 {
		port = 1433
	}
	u := mssqlConnectionURL(host, port, name, username, password, options)
	if len(tlsFiles) > 0 && tlsFiles[0].Cert != "" {
		pair, err := loadMSSQLClientCertificate(tlsFiles[0])
		if err != nil {
			return nil, fmt.Errorf("load SQL Server client certificate: %w", err)
		}
		dsnConfig, err := msdsn.Parse(u.String())
		if err != nil {
			return nil, fmt.Errorf("parse SQL Server TLS configuration: %w", err)
		}
		if dsnConfig.TLSConfig == nil {
			return nil, fmt.Errorf("SQL Server TLS configuration is unavailable for the client certificate")
		}
		dsnConfig.TLSConfig.Certificates = []tls.Certificate{pair}
		connector := mssqldb.NewConnectorConfig(dsnConfig)
		db := sql.OpenDB(&rewritingSQLConnector{base: connector, dialect: "mssql", tablePrefix: tablePrefix})
		remoteDBHandles.Store(db, "mssql")
		if tablePrefix != "" {
			remoteDBTablePrefixes.Store(db, tablePrefix)
		}
		return db, nil
	}
	db, err := openRemoteSQLDriverScoped("mssql", u.String(), tablePrefix)
	if err != nil {
		return nil, fmt.Errorf("open MSSQL database: %w", err)
	}
	return db, nil
}

func loadMSSQLClientCertificate(files databaseTLSFiles) (tls.Certificate, error) {
	if files.Cert == "" || files.Key == "" {
		return tls.Certificate{}, fmt.Errorf("SQL Server client certificate and key are both required")
	}
	return tls.LoadX509KeyPair(files.Cert, files.Key)
}

type rewritingSQLConnector struct {
	base        driver.Connector
	dialect     string
	tablePrefix string
}

func (c *rewritingSQLConnector) Connect(ctx context.Context) (driver.Conn, error) {
	connection, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &rewritingConn{base: connection, dialect: c.dialect, tablePrefix: c.tablePrefix}, nil
}

func (c *rewritingSQLConnector) Driver() driver.Driver {
	return &rewritingDriver{base: c.base.Driver(), dialect: c.dialect, tablePrefix: c.tablePrefix}
}

func mssqlConnectionURL(host string, port int, name, username, password string, options map[string]string) *url.URL {
	if port == 0 {
		port = 1433
	}
	query := url.Values{}
	query.Set("database", name)
	query.Set("encrypt", "disable")
	for key, value := range options {
		switch strings.ToLower(key) {
		case "encrypt":
			query.Set("encrypt", value)
		case "trustservercertificate":
			query.Set("TrustServerCertificate", value)
		default:
			query.Set(key, value)
		}
	}
	if strings.EqualFold(query.Get("encrypt"), "true") && query.Get("TrustServerCertificate") == "" {
		query.Set("TrustServerCertificate", "true")
	}
	u := &url.URL{Scheme: "sqlserver", Host: net.JoinHostPort(host, strconv.Itoa(port)), RawQuery: query.Encode()}
	if username != "" {
		u.User = url.UserPassword(username, password)
	}
	return u
}
