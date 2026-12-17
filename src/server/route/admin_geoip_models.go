package route

// GeoIPDatabaseState is safe metadata about one locally available GeoIP
// database. It never includes the database contents or source configuration.
type GeoIPDatabaseState struct {
	File         string `json:"file"`
	DatabaseType string `json:"database_type"`
	BuildEpoch   uint64 `json:"build_epoch"`
	Size         int64  `json:"size"`
}

// GeoIPSettings is the complete documented GeoIP policy resource.
type GeoIPSettings struct {
	DenyCountries       []string             `json:"deny_countries"`
	AllowCountries      []string             `json:"allow_countries"`
	UnknownBehavior     string               `json:"unknown_behavior"`
	TorBehavior         string               `json:"tor_behavior"`
	ContentRestrictions map[string][]string  `json:"content_restrictions"`
	Presets             map[string][]string  `json:"presets"`
	Databases           []GeoIPDatabaseState `json:"databases,omitempty"`
}

// GeoIPPolicyPatch is a partial update body; nil fields remain unchanged.
type GeoIPPolicyPatch struct {
	DenyCountries       *[]string            `json:"deny_countries"`
	AllowCountries      *[]string            `json:"allow_countries"`
	UnknownBehavior     *string              `json:"unknown_behavior"`
	TorBehavior         *string              `json:"tor_behavior"`
	ContentRestrictions *map[string][]string `json:"content_restrictions"`
	Presets             *map[string][]string `json:"presets"`
}
