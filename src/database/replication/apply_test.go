package replication

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

func newApplyTestStore(t *testing.T) *database.Store {
	t.Helper()
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "replica.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close replica store: %v", err)
		}
	})
	if _, err := store.DB().Exec(database.ServerSchema); err != nil {
		t.Fatalf("create server schema: %v", err)
	}
	return store
}

func applyTestEvent(t *testing.T, store *database.Store, event Event) error {
	t.Helper()
	return database.WithTransaction(context.Background(), store, func(tx *sql.Tx) error {
		return ApplyRowEvent(context.Background(), tx, store, ServerDatabase, event)
	})
}

func TestMySQLUpsertQueriesUseSupportedKeyScopedStatements(t *testing.T) {
	for _, dialect := range []string{"mysql", "mariadb"} {
		t.Run(dialect, func(t *testing.T) {
			update, exists, insert := mysqlUpsertQueries(dialect, "srv_settings", []string{"id", "value"}, []string{"id"})
			if update != "UPDATE `srv_settings` SET `value` = ? WHERE `id` = ?" {
				t.Errorf("update query = %q", update)
			}
			if exists != "SELECT 1 FROM `srv_settings` WHERE `id` = ?" {
				t.Errorf("existence query = %q", exists)
			}
			if insert != "INSERT INTO `srv_settings` (`id`, `value`) VALUES (?, ?)" {
				t.Errorf("insert query = %q", insert)
			}
			if strings.Contains(update+exists+insert, "ON CONFLICT") {
				t.Fatal("MySQL/MariaDB plan contains PostgreSQL conflict syntax")
			}
		})
	}
}

func TestApplyRowEventUpsertsAndDeletesWhitelistedRow(t *testing.T) {
	store := newApplyTestStore(t)
	key := `{"id":1}`
	insert := Event{
		EventID:    "event-insert",
		OriginNode: "primary",
		Table:      "security_thanks",
		Operation:  "insert",
		PrimaryKey: key,
		OccurredAt: time.Now().UTC(),
		Payload:    json.RawMessage(`{"id":1,"tracking_id":"thanks-1","credit":"A person","severity":"low","year":2026,"visible":true,"sort_order":1}`),
	}
	if err := applyTestEvent(t, store, insert); err != nil {
		t.Fatalf("apply insert: %v", err)
	}
	update := insert
	update.EventID = "event-update"
	update.Operation = "update"
	update.Payload = json.RawMessage(`{"id":1,"tracking_id":"thanks-1","credit":"Updated person","severity":"medium","year":2026,"visible":false,"sort_order":2}`)
	if err := applyTestEvent(t, store, update); err != nil {
		t.Fatalf("apply update: %v", err)
	}
	var credit, severity string
	var visible bool
	var sortOrder int
	if err := store.QueryRowContext(context.Background(), `SELECT credit, severity, visible, sort_order FROM security_thanks WHERE tracking_id = ?`, "thanks-1").Scan(&credit, &severity, &visible, &sortOrder); err != nil {
		t.Fatalf("read updated row: %v", err)
	}
	if credit != "Updated person" || severity != "medium" || visible || sortOrder != 2 {
		t.Fatalf("updated row = %q/%q/%v/%d", credit, severity, visible, sortOrder)
	}
	remove := update
	remove.EventID = "event-delete"
	remove.Operation = "delete"
	remove.Payload = json.RawMessage(`{"id":1}`)
	if err := applyTestEvent(t, store, remove); err != nil {
		t.Fatalf("apply delete: %v", err)
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM security_thanks WHERE tracking_id = ?`, "thanks-1").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("deleted row count = %d, want 0", count)
	}
}

func TestApplyRowEventSupportsCompositePrimaryKey(t *testing.T) {
	store := newApplyTestStore(t)
	event := Event{
		EventID:    "event-composite",
		OriginNode: "primary",
		Table:      "app_secret_revocations",
		Operation:  "insert",
		PrimaryKey: `{"name":"cookie_signing_key","version":2,"node_id":"node-2"}`,
		OccurredAt: time.Now().UTC(),
		Payload:    json.RawMessage(`{"name":"cookie_signing_key","version":2,"node_id":"node-2"}`),
	}
	if err := applyTestEvent(t, store, event); err != nil {
		t.Fatalf("apply composite-key insert: %v", err)
	}
	var count int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM app_secret_revocations WHERE name = ? AND version = ? AND node_id = ?`, "cookie_signing_key", 2, "node-2").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("composite-key row count = %d, want 1", count)
	}
}

func TestApplyRowEventRejectsUntrustedTableColumnsAndKeys(t *testing.T) {
	store := newApplyTestStore(t)
	base := Event{
		EventID:    "event-invalid",
		OriginNode: "primary",
		Table:      "security_thanks",
		Operation:  "insert",
		PrimaryKey: `{"tracking_id":"thanks-1"}`,
		OccurredAt: time.Now().UTC(),
		Payload:    json.RawMessage(`{"tracking_id":"thanks-1","credit":"Person","severity":"low","year":2026,"visible":true,"sort_order":1}`),
	}
	tests := []struct {
		name  string
		event Event
	}{
		{name: "table outside schema", event: func() Event { event := base; event.Table = "untrusted_table"; return event }()},
		{name: "unknown column", event: func() Event {
			event := base
			event.Payload = json.RawMessage(`{"tracking_id":"thanks-1","credit":"Person","severity":"low","year":2026,"visible":true,"sort_order":1,"x); DROP TABLE users;--":"bad"}`)
			return event
		}()},
		{name: "missing key", event: func() Event { event := base; event.PrimaryKey = `{}`; return event }()},
		{name: "payload key mismatch", event: func() Event {
			event := base
			event.Payload = json.RawMessage(`{"tracking_id":"different","credit":"Person"}`)
			return event
		}()},
		{name: "unsupported operation", event: func() Event { event := base; event.Operation = "replace"; return event }()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := applyTestEvent(t, store, test.event); err == nil {
				t.Fatal("ApplyRowEvent accepted an invalid event")
			}
		})
	}
}

func TestApplyRowEventRequiresSupportedKindAndDependencies(t *testing.T) {
	event := Event{Table: "security_thanks", Operation: "delete", PrimaryKey: `{"tracking_id":"x"}`, Payload: json.RawMessage(`{}`)}
	if err := ApplyRowEvent(context.Background(), nil, nil, ServerDatabase, event); err == nil {
		t.Fatal("ApplyRowEvent accepted missing dependencies")
	}
	store := newApplyTestStore(t)
	if err := database.WithTransaction(context.Background(), store, func(tx *sql.Tx) error {
		return ApplyRowEvent(context.Background(), tx, store, DatabaseKind("invalid"), event)
	}); err == nil {
		t.Fatal("ApplyRowEvent accepted an unsupported database kind")
	}
}

func TestDecodeRowPayloadRestoresBinaryColumns(t *testing.T) {
	metadata := tableMetadata{
		columns:     map[string]struct{}{"body_enc": {}, "description": {}},
		columnTypes: map[string]string{"body_enc": "BLOB", "description": "TEXT"},
	}
	row, err := decodeRowPayload(json.RawMessage(`{"body_enc":"hex:00ff10","description":"hex:00ff10"}`), metadata)
	if err != nil {
		t.Fatalf("decodeRowPayload: %v", err)
	}
	binaryValue, ok := row["body_enc"].([]byte)
	if !ok || string(binaryValue) != string([]byte{0x00, 0xff, 0x10}) {
		t.Fatalf("body_enc = %#v, want decoded bytes", row["body_enc"])
	}
	if textValue, ok := row["description"].(string); !ok || textValue != "hex:00ff10" {
		t.Fatalf("description = %#v, want unchanged text", row["description"])
	}
	if _, err := decodeRowPayload(json.RawMessage(`{"body_enc":"hex:xyz"}`), metadata); err == nil {
		t.Fatal("decodeRowPayload accepted malformed binary data")
	}
}
