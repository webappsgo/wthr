package route

import "time"

// BackupSettingsResponse is the documented backup settings resource. Values
// retain their configuration types because invalid on-disk configuration is
// reported to the operator for correction.
type BackupSettingsResponse struct {
	Settings BackupSettings `json:"settings"`
}

// BackupSettings contains the non-secret settings exposed by the backup API.
type BackupSettings struct {
	Backup BackupSettingsValues `json:"backup"`
}

// BackupSettingsValues describes editable backup settings and derived status.
type BackupSettingsValues struct {
	Enabled       bool                     `json:"enabled"`
	HourlyEnabled bool                     `json:"hourly_enabled"`
	Schedule      string                   `json:"schedule"`
	Retention     BackupRetentionSettings  `json:"retention"`
	Encryption    BackupEncryptionSettings `json:"encryption"`
}

// BackupRetentionSettings contains the configured archive retention limits.
type BackupRetentionSettings struct {
	MaxBackups   int    `json:"max_backups"`
	KeepWeekly   int    `json:"keep_weekly"`
	KeepMonthly  int    `json:"keep_monthly"`
	KeepYearly   int    `json:"keep_yearly"`
	MaxTotalSize string `json:"max_total_size"`
}

// BackupEncryptionSettings exposes only the derived enabled state.
type BackupEncryptionSettings struct {
	Enabled bool `json:"enabled"`
}

// BackupCreateRequest selects optional archive encryption and contents.
type BackupCreateRequest struct {
	Password    string `json:"password"`
	IncludeSSL  bool   `json:"include_ssl,omitempty"`
	IncludeData bool   `json:"include_data,omitempty"`
}

// BackupCreateResponse reports the new archive without exposing credentials.
type BackupCreateResponse struct {
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	Created   time.Time `json:"created"`
	Encrypted bool      `json:"encrypted"`
	Message   string    `json:"message"`
}

// BackupRestoreRequest names the archive and supplies the one-time typed
// confirmation plus archive and replacement scheduled-backup credentials.
type BackupRestoreRequest struct {
	BackupFile              string `json:"backup_file"`
	Password                string `json:"password"`
	ScheduledBackupPassword string `json:"scheduled_backup_password"`
	Confirm                 string `json:"confirm"`
}

// BackupRestoreResponse confirms a completed restore without including secrets.
type BackupRestoreResponse struct {
	Filename string `json:"filename"`
	Message  string `json:"message"`
}

// BackupDeleteResponse confirms deletion of one archive.
type BackupDeleteResponse struct {
	Message string `json:"message"`
}

// BackupSettingsPatch is the partial writable backup settings API body.
// Import limits are omitted because IDEA.md does not declare archive import.
type BackupSettingsPatch struct {
	Backup *BackupSettingsPatchValues `json:"backup"`
}

// BackupSettingsPatchValues contains writable settings under backup.
type BackupSettingsPatchValues struct {
	Enabled       *bool                          `json:"enabled"`
	HourlyEnabled *bool                          `json:"hourly_enabled"`
	Schedule      *string                        `json:"schedule"`
	Retention     *BackupRetentionSettingsPatch  `json:"retention"`
	Encryption    *BackupEncryptionSettingsPatch `json:"encryption"`
}

// BackupRetentionSettingsPatch contains independently optional retention keys.
type BackupRetentionSettingsPatch struct {
	MaxBackups   *int    `json:"max_backups"`
	KeepWeekly   *int    `json:"keep_weekly"`
	KeepMonthly  *int    `json:"keep_monthly"`
	KeepYearly   *int    `json:"keep_yearly"`
	MaxTotalSize *string `json:"max_total_size"`
}

// BackupEncryptionSettingsPatch contains the derived, read-only indicator so
// the handler can return the documented 400 response when it is submitted.
type BackupEncryptionSettingsPatch struct {
	Enabled *bool `json:"enabled"`
}

// BackupTestRequest selects one archive or the default restore set. Password
// is accepted only in the request body and must never be serialized back.
type BackupTestRequest struct {
	BackupFile string `json:"backup_file"`
	Password   string `json:"password"`
}

// BackupTestResult reports verification without exposing archive contents.
type BackupTestResult struct {
	BackupFile string `json:"backup_file"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
}

// BackupTestResponse contains the per-archive verification outcomes.
type BackupTestResponse struct {
	Results []BackupTestResult `json:"results"`
}

// BackupDetails contains safe metadata for a single archive.
type BackupDetails struct {
	ID        string    `json:"id"`
	Filename  string    `json:"filename"`
	Size      int64     `json:"size"`
	Created   time.Time `json:"created"`
	Encrypted bool      `json:"encrypted"`
}

// BackupDetailsResponse wraps the documented backup details resource.
type BackupDetailsResponse struct {
	Backup BackupDetails `json:"backup"`
}
