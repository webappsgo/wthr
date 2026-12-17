package route

import "time"

// AdminSettingResponse is one persisted administrative setting as returned by
// the list and single-setting APIs.
type AdminSettingResponse struct {
	ID          int64     `json:"id"`
	Key         string    `json:"key"`
	Value       string    `json:"value"`
	Type        string    `json:"type"`
	Description string    `json:"description"`
	Category    string    `json:"category"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AdminSettingUpdateRequest updates one string-valued setting.
type AdminSettingUpdateRequest struct {
	Value string `json:"value"`
}

// AdminSettingUpdateResponse confirms a single-setting update.
type AdminSettingUpdateResponse struct {
	Message string `json:"message"`
}

// AdminSettingsSearchResult is one global settings search hit.
type AdminSettingsSearchResult struct {
	Category string `json:"category"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	URL      string `json:"url"`
}

// AdminSettingsSearchResponse contains the query and matching global results.
type AdminSettingsSearchResponse struct {
	Query   string                      `json:"query"`
	Results []AdminSettingsSearchResult `json:"results"`
	Count   int                         `json:"count"`
}

// AdminSettingsSearchEnvelope is the success envelope for settings search.
type AdminSettingsSearchEnvelope struct {
	OK   bool                        `json:"ok"`
	Data AdminSettingsSearchResponse `json:"data"`
}

// AdminSettingsCategoryItem describes one setting in its category.
type AdminSettingsCategoryItem struct {
	Key         string `json:"key"`
	Value       any    `json:"value"`
	Type        string `json:"type"`
	Description string `json:"description"`
}

// AdminSettingsAllResponse contains the setting values and their categories.
type AdminSettingsAllResponse struct {
	Settings   map[string]any                         `json:"settings"`
	Categories map[string][]AdminSettingsCategoryItem `json:"categories"`
}

// AdminSettingsBulkRequest submits setting values keyed by canonical setting
// name. Individual values retain their JSON scalar or compound type.
type AdminSettingsBulkRequest struct {
	Settings map[string]any `json:"settings"`
}

// AdminSettingsBulkResponse reports which settings were applied or rejected.
type AdminSettingsBulkResponse struct {
	Message         string            `json:"message"`
	Applied         []string          `json:"applied"`
	Failed          map[string]string `json:"failed"`
	RequiresRestart []string          `json:"requires_restart"`
}

// AdminSettingsExportResponse is the portable settings export document.
type AdminSettingsExportResponse struct {
	Version    string         `json:"version"`
	ExportedAt string         `json:"exported_at"`
	Settings   map[string]any `json:"settings"`
}

// AdminSettingsImportRequest supplies a settings export for import.
type AdminSettingsImportRequest struct {
	Settings map[string]any `json:"settings"`
}

// AdminSettingsImportResponse reports import counts.
type AdminSettingsImportResponse struct {
	Message  string `json:"message"`
	Imported int    `json:"imported"`
	Total    int    `json:"total"`
}

// AdminSettingsReloadResponse confirms a successful configuration reload.
type AdminSettingsReloadResponse struct {
	Message string `json:"message"`
	Note    string `json:"note"`
}

// AdminSettingsResetResponse confirms a reset to default settings.
type AdminSettingsResetResponse struct {
	Message string `json:"message"`
}
