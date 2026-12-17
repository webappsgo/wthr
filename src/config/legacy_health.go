package config

import "sync/atomic"

var legacyConfigAliasConflict atomic.Bool
var legacyConfigMigrationDegraded atomic.Bool

// LegacyConfigAliasConflict reports conflicting legacy aliases in the effective config.
func LegacyConfigAliasConflict() bool {
	return legacyConfigAliasConflict.Load()
}

// LegacyConfigMigrationFailed reports whether a legacy value could not be migrated.
func LegacyConfigMigrationFailed() bool {
	return legacyConfigMigrationDegraded.Load()
}

func setLegacyConfigAliasConflict(conflict bool) {
	legacyConfigAliasConflict.Store(conflict)
}

func setLegacyConfigMigrationDegraded(degraded bool) {
	legacyConfigMigrationDegraded.Store(degraded)
}
