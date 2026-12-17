package route

import "time"

type BackupScheduleSettings struct {
	Enabled       *bool   `json:"enabled,omitempty"`
	HourlyEnabled *bool   `json:"hourly_enabled,omitempty"`
	Schedule      *string `json:"schedule,omitempty"`
}

type BackupScheduleRequest struct {
	Backup *BackupScheduleSettings `json:"backup"`
}

type BackupScheduleResponse struct {
	Backup BackupScheduleValues `json:"backup"`
}

type BackupScheduleValues struct {
	Enabled       bool   `json:"enabled"`
	HourlyEnabled bool   `json:"hourly_enabled"`
	Schedule      string `json:"schedule"`
}

type BackupStatsResponse struct {
	Count        int        `json:"count"`
	TotalSize    int64      `json:"total_size"`
	Directory    string     `json:"directory"`
	LastBackup   *time.Time `json:"last_backup,omitempty"`
	LastFilename string     `json:"last_filename,omitempty"`
	NextBackup   string     `json:"next_backup,omitempty"`
}
