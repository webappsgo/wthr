package app

import (
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

const currentTemplateVersion = "202612310719"

func writeTemplateVersion(store *database.Store) error {
	if store == nil {
		return fmt.Errorf("server database store is unavailable")
	}
	_, err := store.Exec("INSERT INTO server_state (id, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at", "template_version", currentTemplateVersion, time.Now().Unix())
	return err
}
