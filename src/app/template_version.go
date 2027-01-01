package app

import (
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

const Wthr_SPEC_VERSION = "202701010244"
const AppReset = true
const AppResetCutoff = "202701010422"

func requiredSpecVersion(now time.Time) string {
	version := Wthr_SPEC_VERSION
	if AppReset && now.UTC().Format("200601021504") >= AppResetCutoff && AppResetCutoff > version {
		return AppResetCutoff
	}
	return version
}

func writeSpecVersion(store *database.Store) error {
	if store == nil {
		return fmt.Errorf("server database store is unavailable")
	}
	_, err := store.Exec("INSERT INTO server_state (id, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at", "server.spec_version", requiredSpecVersion(time.Now()), time.Now().Unix())
	return err
}
