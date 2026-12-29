package database

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMigrateNotificationPublicIDsPreservesLegacyKeysAndIsIdempotent(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open SQLite: %v", err)
	}
	defer db.Close()
	for _, table := range []string{"admin_notifications", "user_notifications"} {
		if _, err := db.Exec("CREATE TABLE " + table + " (id INTEGER PRIMARY KEY, owner_id INTEGER NOT NULL)"); err != nil {
			t.Fatalf("create %s: %v", table, err)
		}
		if _, err := db.Exec("INSERT INTO " + table + " (id, owner_id) VALUES (7, 1), (8, 2)"); err != nil {
			t.Fatalf("seed %s: %v", table, err)
		}
	}
	if err := MigrateNotificationPublicIDs(db, "sqlite", ""); err != nil {
		t.Fatalf("first migration: %v", err)
	}
	if err := MigrateNotificationPublicIDs(db, "sqlite", ""); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	for _, table := range []string{"admin_notifications", "user_notifications"} {
		rows, err := db.Query("SELECT id, public_id FROM " + table + " ORDER BY id")
		if err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		var ids []int64
		for rows.Next() {
			var id int64
			var publicID string
			if err := rows.Scan(&id, &publicID); err != nil {
				_ = rows.Close()
				t.Fatalf("scan %s: %v", table, err)
			}
			if !strings.HasPrefix(publicID, "notif_") {
				t.Errorf("%s public ID = %q, want notif_ prefix", table, publicID)
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			t.Fatalf("iterate %s: %v", table, err)
		}
		_ = rows.Close()
		if len(ids) != 2 || ids[0] != 7 || ids[1] != 8 {
			t.Errorf("%s internal IDs = %v, want [7 8]", table, ids)
		}
	}
}

func TestRewriteRemoteSQLiteExpressions(t *testing.T) {
	schema := `window_start INTEGER DEFAULT (strftime('%s', 'now')), updated_at INTEGER DEFAULT (strftime('%s', 'now'))`
	tests := []struct {
		driver string
		want   string
	}{
		{"postgres", "CAST(EXTRACT(EPOCH FROM CURRENT_TIMESTAMP) AS BIGINT)"},
		{"mysql", "UNIX_TIMESTAMP(CURRENT_TIMESTAMP)"},
		{"mariadb", "UNIX_TIMESTAMP(CURRENT_TIMESTAMP)"},
	}
	for _, tt := range tests {
		t.Run(tt.driver, func(t *testing.T) {
			got := rewriteRemoteSQLiteExpressions(schema, tt.driver)
			if strings.Contains(got, "strftime") || strings.Count(got, tt.want) != 2 {
				t.Fatalf("rewritten schema = %q, want two %q defaults and no strftime", got, tt.want)
			}
		})
	}
}

func TestMySQLSchemaUsesDateTimeForTimestampColumns(t *testing.T) {
	tests := []struct {
		driver string
		want   string
	}{
		{driver: "mysql", want: "updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP"},
		{driver: "mariadb", want: "updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP"},
	}
	for _, tt := range tests {
		t.Run(tt.driver, func(t *testing.T) {
			schema := "CREATE TABLE IF NOT EXISTS config (updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP);"
			rewritten := rewriteRemoteSchemaDDL(schema, tt.driver, "srv_")
			if strings.Contains(rewritten, "updated_at TIMESTAMP") {
				t.Fatalf("schema retains TIMESTAMP type: %s", rewritten)
			}
			if !strings.Contains(rewritten, tt.want) {
				t.Fatalf("schema does not map the timestamp column to DATETIME: %s", rewritten)
			}
		})
	}
}

func TestRemoteSchemaTimestampTypeMappings(t *testing.T) {
	tests := []struct {
		driver string
		want   string
	}{
		{driver: "postgres", want: "event_at TIMESTAMPTZ NOT NULL"},
		{driver: "mysql", want: "event_at DATETIME NOT NULL"},
		{driver: "mariadb", want: "event_at DATETIME NOT NULL"},
		{driver: "mssql", want: "event_at DATETIME2 NOT NULL"},
		{driver: "libsql", want: "event_at DATETIME NOT NULL"},
	}
	for _, tt := range tests {
		t.Run(tt.driver, func(t *testing.T) {
			schema := "CREATE TABLE IF NOT EXISTS sample (\n epoch_seconds INTEGER NOT NULL,\n event_at DATETIME NOT NULL\n);"
			rewritten := rewriteRemoteSchemaDDL(schema, tt.driver, "srv_")
			if !strings.Contains(rewritten, tt.want) {
				t.Fatalf("schema mapping %q missing from %s", tt.want, rewritten)
			}
			if tt.driver != "libsql" && !strings.Contains(rewritten, "epoch_seconds BIGINT NOT NULL") {
				t.Fatalf("schema mapping for signed 64-bit epochs missing from %s", rewritten)
			}
		})
	}
}

func TestResolveSQLiteDatabaseURL(t *testing.T) {
	databaseDir := t.TempDir()
	t.Setenv("DATABASE_DIR", databaseDir)

	t.Run("relative path stays under database directory", func(t *testing.T) {
		got, err := ResolveSQLiteDatabaseURL("nested/server.db")
		if err != nil {
			t.Fatalf("ResolveSQLiteDatabaseURL() error = %v", err)
		}
		want := filepath.Join(databaseDir, "nested", "server.db")
		if got != want {
			t.Fatalf("ResolveSQLiteDatabaseURL() = %q, want %q", got, want)
		}
	})

	t.Run("file URL decodes to absolute path", func(t *testing.T) {
		path := filepath.Join(databaseDir, "space name.db")
		fileURL := (&url.URL{Scheme: "file", Path: path}).String()
		got, err := ResolveSQLiteDatabaseURL(fileURL)
		if err != nil {
			t.Fatalf("ResolveSQLiteDatabaseURL() error = %v", err)
		}
		if got != path {
			t.Fatalf("ResolveSQLiteDatabaseURL() = %q, want %q", got, path)
		}
	})

	for _, raw := range []string{"../outside.db", "nested/../../outside.db", "server.db?mode=ro", "file:///tmp/server.db?mode=ro", ":memory:"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := ResolveSQLiteDatabaseURL(raw); err == nil {
				t.Fatalf("ResolveSQLiteDatabaseURL(%q) succeeded, want rejection", raw)
			}
		})
	}
}

func TestParseConnectionString(t *testing.T) {
	tests := []struct {
		name       string
		connString string
		wantType   string
		wantDB     string
		wantErr    bool
		wantErrSub string
	}{
		{"sqlite double-slash prefix", "sqlite:///var/lib/webappsgo/wthr/server.db", "sqlite", "/var/lib/webappsgo/wthr/server.db", false, ""},
		{"sqlite short prefix", "sqlite:/var/lib/webappsgo/wthr/server.db", "sqlite", "/var/lib/webappsgo/wthr/server.db", false, ""},
		{"sqlite relative path prefix", "sqlite://./data/server.db", "sqlite", "./data/server.db", false, ""},
		{"postgres", "postgres://user:pass@localhost:5432/wthr", "postgres", "wthr", false, ""},
		{"postgresql alt scheme", "postgresql://user:pass@localhost:5432/wthr", "postgres", "wthr", false, ""},
		{"mysql", "mysql://user:pass@localhost:3306/wthr", "mysql", "wthr", false, ""},
		{"mariadb", "mariadb://user:pass@localhost:3306/wthr", "mysql", "wthr", false, ""},
		{"sqlserver", "sqlserver://user:pass@localhost:1433/wthr", "mssql", "wthr", false, ""},
		{"mssql alt scheme", "mssql://user:pass@localhost:1433?database=wthr", "mssql", "wthr", false, ""},
		{"libSQL scheme", "libsql://db.example.test", "libsql", "libsql://db.example.test", false, ""},
		{"libSQL HTTPS URL", "https://db.example.test", "libsql", "https://db.example.test", false, ""},
		{"libSQL private HTTP URL", "http://127.0.0.1:8080", "libsql", "http://127.0.0.1:8080", false, ""},
		{"libSQL public HTTP rejected", "http://8.8.8.8:8080", "", "", true, "private-network"},
		{"libSQL URL token rejected", "libsql://db.example.test?authToken=secret", "", "", true, "forbidden query parameter"},
		{"libSQL TLS query rejected", "libsql://db.example.test?tls=1", "", "", true, "forbidden query parameter"},
		{"mongodb", "mongodb://localhost:27017/wthr", "", "", true, "MongoDB is not supported"},
		{"mongo alt scheme", "mongo://localhost:27017/wthr", "", "", true, "MongoDB is not supported"},
		{"raw path fallback", "/var/lib/webappsgo/wthr/server.db", "sqlite", "/var/lib/webappsgo/wthr/server.db", false, ""},
		{"empty string fallback to sqlite", "", "sqlite", "", false, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := ParseConnectionString(tt.connString)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseConnectionString(%q) = nil error, want error", tt.connString)
				}
				if !contains(err.Error(), tt.wantErrSub) {
					t.Errorf("error = %q, want substring %q", err.Error(), tt.wantErrSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseConnectionString(%q): %v", tt.connString, err)
			}
			if cfg.Type != tt.wantType {
				t.Errorf("Type = %q, want %q", cfg.Type, tt.wantType)
			}
			if cfg.Database != tt.wantDB {
				t.Errorf("Database = %q, want %q", cfg.Database, tt.wantDB)
			}
		})
	}
}

func TestMSSQLRemoteQueryRewrites(t *testing.T) {
	query := rewriteRemoteQuery(`INSERT INTO admin_sessions (id, created_at) VALUES (?, datetime('now'))`, "mssql")
	for _, expected := range []string{"srv_admin_sessions", "@p1", "SYSUTCDATETIME()"} {
		if !strings.Contains(query, expected) {
			t.Errorf("query %q does not contain %q", query, expected)
		}
	}
	if got := rewriteRemoteQuery(`SELECT '?' AS value, [name] FROM users WHERE id = ?`, "mssql"); !strings.Contains(got, "'?' AS value") || !strings.Contains(got, "[name]") || !strings.Contains(got, "@p1") {
		t.Errorf("quoted MSSQL query rewrite = %q", got)
	}
}

func TestLibSQLRemoteQueryKeepsSQLitePlaceholdersAndTablePrefix(t *testing.T) {
	query := rewriteRemoteQueryForPrefix(`UPDATE users SET display_name = ? WHERE id = ?`, "libsql", "usr_")
	if query != `UPDATE usr_users SET display_name = ? WHERE id = ?` {
		t.Fatalf("libSQL query rewrite = %q", query)
	}
	ddl := rewriteRemoteSQLiteExpressions(`created_at INTEGER DEFAULT (strftime('%s', 'now'))`, "libsql")
	if ddl != `created_at INTEGER DEFAULT (strftime('%s', 'now'))` {
		t.Fatalf("libSQL SQLite expression rewrite = %q", ddl)
	}
}

func TestOpenLibSQLScopedRegistersRemoteDialectAndPrefix(t *testing.T) {
	db, err := openLibSQLScoped("libsql://db.example.test", "test-token", "usr_")
	if err != nil {
		t.Fatalf("open libSQL handle: %v", err)
	}
	if !IsRemoteDatabase(db) {
		t.Error("libSQL handle is not registered as remote")
	}
	if got := RemoteDatabaseDialect(db); got != "libsql" {
		t.Errorf("dialect = %q, want libsql", got)
	}
	if got := RemoteDatabaseTablePrefix(db); got != "usr_" {
		t.Errorf("table prefix = %q, want usr_", got)
	}
	if err := db.Close(); err != nil {
		t.Errorf("close libSQL handle: %v", err)
	}
}

func TestMSSQLConnectionTLSDefaultsAndOverrides(t *testing.T) {
	tests := []struct {
		name                       string
		options                    map[string]string
		wantEncrypt                string
		wantTrustServerCertificate string
	}{
		{name: "TLS disabled by default", wantEncrypt: "disable"},
		{name: "explicit TLS trusts the server certificate", options: map[string]string{"encrypt": "true"}, wantEncrypt: "true", wantTrustServerCertificate: "true"},
		{name: "explicit verification is preserved", options: map[string]string{"ENCRYPT": "true", "trustservercertificate": "false"}, wantEncrypt: "true", wantTrustServerCertificate: "false"},
		{name: "explicit TLS disable is preserved", options: map[string]string{"encrypt": "disable"}, wantEncrypt: "disable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			connectionURL := mssqlConnectionURL("db.example.test", 0, "weather", "user", "password", tt.options)
			query, err := url.ParseQuery(connectionURL.RawQuery)
			if err != nil {
				t.Fatalf("parse MSSQL query: %v", err)
			}
			if got := query.Get("encrypt"); got != tt.wantEncrypt {
				t.Errorf("encrypt = %q, want %q", got, tt.wantEncrypt)
			}
			if got := query.Get("TrustServerCertificate"); got != tt.wantTrustServerCertificate {
				t.Errorf("TrustServerCertificate = %q, want %q", got, tt.wantTrustServerCertificate)
			}
			if connectionURL.Port() != "1433" {
				t.Errorf("port = %q, want 1433", connectionURL.Port())
			}
		})
	}
}

func TestResolveDatabaseTLSFileUsesConfigSSLDirectory(t *testing.T) {
	configDir := t.TempDir()
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.Mkdir(sslDir, 0o700); err != nil {
		t.Fatalf("create SSL directory: %v", err)
	}
	caPath := filepath.Join(sslDir, "database-ca.pem")
	if err := os.WriteFile(caPath, []byte("certificate"), 0o600); err != nil {
		t.Fatalf("write CA file: %v", err)
	}

	for _, configuredPath := range []string{"database-ca.pem", caPath} {
		got, err := resolveDatabaseTLSFile(configDir, configuredPath)
		if err != nil {
			t.Fatalf("resolve %q: %v", configuredPath, err)
		}
		if got != caPath {
			t.Errorf("resolve %q = %q, want %q", configuredPath, got, caPath)
		}
	}

	outsidePath := filepath.Join(configDir, "outside.pem")
	if err := os.WriteFile(outsidePath, []byte("certificate"), 0o600); err != nil {
		t.Fatalf("write outside CA file: %v", err)
	}
	if _, err := resolveDatabaseTLSFile(configDir, outsidePath); err == nil {
		t.Fatal("resolve outside certificate path: expected an error")
	}
	if _, err := resolveDatabaseTLSFile(configDir, "../outside.pem"); err == nil {
		t.Fatal("resolve traversal certificate path: expected an error")
	}
}

func TestMSSQLTLSOptionsUseConfiguredCAAndClientCertificate(t *testing.T) {
	files := databaseTLSFiles{CA: "/config/ssl/ca.pem", Cert: "/config/ssl/client.pem", Key: "/config/ssl/client-key.pem"}
	options, err := mssqlTLSOptions("", nil, files)
	if err != nil {
		t.Fatalf("build MSSQL TLS options: %v", err)
	}
	if options["encrypt"] != "true" || options["TrustServerCertificate"] != "false" || options["certificate"] != files.CA {
		t.Errorf("MSSQL TLS options = %#v, want verified TLS with configured CA and client certificate paths", options)
	}
	if _, err := mssqlTLSOptions("disable", nil, files); err == nil {
		t.Fatal("disabled TLS with certificate files: expected an error")
	}
}

func TestLoadMSSQLClientCertificateFromConfigSSLDirectory(t *testing.T) {
	configDir := t.TempDir()
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.Mkdir(sslDir, 0o700); err != nil {
		t.Fatalf("create SSL directory: %v", err)
	}
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test client key: %v", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "wthr test client"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatalf("create test client certificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatalf("encode test client key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(filepath.Join(sslDir, "client.pem"), certPEM, 0o600); err != nil {
		t.Fatalf("write test client certificate: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sslDir, "client-key.pem"), keyPEM, 0o600); err != nil {
		t.Fatalf("write test client key: %v", err)
	}
	certPath, err := resolveDatabaseTLSFile(configDir, "client.pem")
	if err != nil {
		t.Fatalf("resolve client certificate: %v", err)
	}
	keyPath, err := resolveDatabaseTLSFile(configDir, "client-key.pem")
	if err != nil {
		t.Fatalf("resolve client key: %v", err)
	}
	certificate, err := loadMSSQLClientCertificate(databaseTLSFiles{Cert: certPath, Key: keyPath})
	if err != nil {
		t.Fatalf("load client certificate pair: %v", err)
	}
	if len(certificate.Certificate) != 1 {
		t.Fatalf("loaded certificate chain has %d entries, want 1", len(certificate.Certificate))
	}
}

func TestSQLLineCommentsAreRemovedBeforeSchemaStatementSplit(t *testing.T) {
	schema := "-- Admin panel; admin_id refers to users.db\nCREATE TABLE IF NOT EXISTS admin_sessions (id TEXT PRIMARY KEY);\n-- Keep this index; it is required\nCREATE INDEX IF NOT EXISTS idx_admin_sessions_expiry ON admin_sessions(id);"
	statements := strings.Split(stripSQLLineComments(schema), ";")
	if len(statements) != 3 {
		t.Fatalf("schema statement count = %d, want 2 statements and a trailing empty item", len(statements))
	}
	if !strings.HasPrefix(strings.TrimSpace(statements[0]), "CREATE TABLE") || !strings.HasPrefix(strings.TrimSpace(statements[1]), "CREATE INDEX") {
		t.Fatalf("schema statements include comment fragments: %#v", statements)
	}
}

func TestMSSQLSchemaRewrites(t *testing.T) {
	schema := "CREATE TABLE IF NOT EXISTS users (\n id INTEGER PRIMARY KEY AUTOINCREMENT,\n key TEXT PRIMARY KEY,\n timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,\n read BOOLEAN DEFAULT 0,\n name TEXT NOT NULL,\n body BLOB,\n a TEXT,\n b TEXT,\n c TEXT,\n enabled BOOLEAN NOT NULL DEFAULT 0,\n created_at DATETIME NOT NULL DEFAULT (strftime('%s', 'now')),\n updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,\n FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL,\n FOREIGN KEY (other_id) REFERENCES users(id) ON DELETE CASCADE,\n UNIQUE(a, b, c)\n);\nCREATE UNIQUE INDEX IF NOT EXISTS idx_users_phone_unique ON users(phone);\nCREATE UNIQUE INDEX IF NOT EXISTS idx_users_name ON users(name);\nCREATE INDEX IF NOT EXISTS idx_users_timestamp ON users(timestamp);\nCREATE INDEX IF NOT EXISTS idx_users_read ON users(read);"
	rewritten := strings.ReplaceAll(schema, "INTEGER PRIMARY KEY AUTOINCREMENT", "BIGSERIAL PRIMARY KEY")
	rewritten = strings.ReplaceAll(rewritten, "DATETIME", "TIMESTAMP")
	rewritten = rewriteRemoteSQLiteExpressions(rewritten, "mssql")
	rewritten = rewriteMSSQLSchema(rewritten)
	for _, expected := range []string{"IDENTITY(1,1)", "[key] NVARCHAR(450)", "[timestamp] DATETIME2", "[read] BIT", "body VARBINARY(MAX)", "a NVARCHAR(255)", "b NVARCHAR(255)", "c NVARCHAR(255)", "FOREIGN KEY (user_id) REFERENCES users(id)", "NVARCHAR(450)", "BIT NOT NULL", "DATEDIFF_BIG", "sys.indexes", "CREATE UNIQUE INDEX idx_users_name", "CREATE UNIQUE INDEX idx_users_phone_unique ON users(phone) WHERE phone IS NOT NULL", "ON users([timestamp])", "ON users([read])"} {
		if !strings.Contains(rewritten, expected) {
			t.Errorf("rewritten schema %q does not contain %q", rewritten, expected)
		}
	}
	if strings.Contains(rewritten, "ON DELETE CASCADE") || strings.Contains(rewritten, "ON DELETE SET NULL") {
		t.Errorf("SQL Server referential actions were not normalized for outbox-driven replication: %q", rewritten)
	}
	if strings.Contains(rewritten, "CURRENT_DATETIME2") || !strings.Contains(rewritten, "DEFAULT SYSUTCDATETIME()") {
		t.Errorf("SQL Server timestamp defaults were not rewritten to UTC: %q", rewritten)
	}
}
