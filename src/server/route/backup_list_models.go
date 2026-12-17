package route

import "time"

// BackupFileData contains the safe metadata returned for one archive.
type BackupFileData struct {
	Filename string    `json:"filename"`
	Size     int64     `json:"size"`
	Created  time.Time `json:"created"`
}
