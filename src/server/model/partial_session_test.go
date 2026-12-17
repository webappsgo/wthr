package model

import (
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

func TestPartialSessionModelCreateGetAndConsume(t *testing.T) {
	db := newTokenV2UsersDB(t)
	store := database.NewStore(db)
	model := &PartialSessionModel{Store: store}
	created, err := model.Create(OwnerTypeUser, 42, 5*time.Minute, "local")
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if len(created.Token) != 43 {
		t.Fatalf("token length = %d, want 43 base64url characters", len(created.Token))
	}
	var storedHash string
	if err := db.QueryRow(`SELECT token_hash FROM partial_sessions WHERE id = ?`, created.ID).Scan(&storedHash); err != nil {
		t.Fatalf("read stored partial session: %v", err)
	}
	if storedHash != HashToken(created.Token) || storedHash == created.Token {
		t.Fatalf("stored hash = %q, want SHA-256 token hash", storedHash)
	}
	loaded, err := model.Get(created.Token)
	if err != nil || loaded.OwnerType != OwnerTypeUser || loaded.OwnerID != 42 {
		t.Fatalf("Get() = %+v, %v", loaded, err)
	}
	consumed, err := model.Consume(created.Token)
	if err != nil || consumed.ID != created.ID {
		t.Fatalf("Consume() = %+v, %v", consumed, err)
	}
	if _, err := model.Consume(created.Token); err != ErrPartialSessionInvalid {
		t.Fatalf("second Consume() error = %v, want ErrPartialSessionInvalid", err)
	}
}

func TestPartialSessionModelRejectsExpiredAndInvalidValues(t *testing.T) {
	db := newTokenV2UsersDB(t)
	model := &PartialSessionModel{Store: database.NewStore(db)}
	if _, err := model.Create("org", 1, 5*time.Minute, "local"); err == nil {
		t.Fatal("Create() accepted unsupported owner type")
	}
	created, err := model.Create(OwnerTypeAdmin, 7, 5*time.Minute, "local")
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := db.Exec(`UPDATE partial_sessions SET expires_at = ? WHERE id = ?`, sqlTimestamp(time.Now().UTC().Add(-time.Second)), created.ID); err != nil {
		t.Fatalf("expire partial session: %v", err)
	}
	if _, err := model.Get(created.Token); err != ErrPartialSessionInvalid {
		t.Fatalf("Get() error = %v, want ErrPartialSessionInvalid", err)
	}
	if _, err := model.Consume("unknown"); err != ErrPartialSessionInvalid {
		t.Fatalf("Consume() error = %v, want ErrPartialSessionInvalid", err)
	}
}
