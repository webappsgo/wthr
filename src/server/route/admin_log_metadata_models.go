package route

// AdminLogArchive is one archived log file visible to an operator.
type AdminLogArchive struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Date string `json:"date"`
}

// AdminLogArchivesResponse lists archived log files.
type AdminLogArchivesResponse struct {
	Archives []AdminLogArchive `json:"archives"`
}

// AdminLogStatsResponse summarizes the log entries by level and source.
type AdminLogStatsResponse struct {
	Total   int            `json:"total"`
	Debug   int            `json:"debug"`
	Info    int            `json:"info"`
	Warn    int            `json:"warn"`
	Error   int            `json:"error"`
	Fatal   int            `json:"fatal"`
	Sources map[string]int `json:"sources"`
}

// AdminLogRotationResponse reports the result of rotating the active log.
type AdminLogRotationResponse struct {
	Message string `json:"message"`
	Archive string `json:"archive"`
}

// AdminLogFormatResponse reports the current supported log format.
type AdminLogFormatResponse struct {
	OK      bool     `json:"ok"`
	Format  string   `json:"format"`
	Formats []string `json:"formats"`
}

// AdminLogFormatUpdateRequest selects one supported format.
type AdminLogFormatUpdateRequest struct {
	Format string `json:"format"`
}

// AdminLogFormatUpdateResponse confirms the selected log format.
type AdminLogFormatUpdateResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Format  string `json:"format"`
	Note    string `json:"note"`
}

// AdminLogFormatConfiguration contains each configured server log format.
type AdminLogFormatConfiguration struct {
	Access   string `json:"access"`
	Server   string `json:"server"`
	Error    string `json:"error"`
	Security string `json:"security"`
	Debug    string `json:"debug"`
	Audit    string `json:"audit"`
}

// AdminLogFormatOptions lists formats supported for each log kind.
type AdminLogFormatOptions struct {
	Access   []string `json:"access"`
	Server   []string `json:"server"`
	Error    []string `json:"error"`
	Security []string `json:"security"`
	Debug    []string `json:"debug"`
	Audit    []string `json:"audit"`
}

// AdminLogFormatsResponse returns active formats and the supported choices.
type AdminLogFormatsResponse struct {
	OK        bool                        `json:"ok"`
	Current   AdminLogFormatConfiguration `json:"current"`
	Supported AdminLogFormatOptions       `json:"supported"`
}

// AdminLogFormatsUpdateRequest fully replaces configurable log formats.
type AdminLogFormatsUpdateRequest struct {
	Access   string `json:"access"`
	Server   string `json:"server"`
	Error    string `json:"error"`
	Security string `json:"security"`
	Debug    string `json:"debug"`
}

// AdminLogFormatsUpdateResponse returns the saved current formats.
type AdminLogFormatsUpdateResponse struct {
	OK      bool                        `json:"ok"`
	Message string                      `json:"message"`
	Current AdminLogFormatConfiguration `json:"current"`
}

// AdminLogFormatPreviewSample contains the privacy-safe sample fields in a
// format preview response.
type AdminLogFormatPreviewSample struct {
	Timestamp   string  `json:"timestamp"`
	RemoteAddr  string  `json:"remote_addr"`
	Method      string  `json:"method"`
	Path        string  `json:"path"`
	StatusCode  int     `json:"status_code"`
	BytesSent   int64   `json:"bytes_sent"`
	RequestTime float64 `json:"request_time"`
	Username    string  `json:"username"`
}

// AdminLogFormatPreviewResponse contains rendered examples for supported
// formats and the sample fields used to build them.
type AdminLogFormatPreviewResponse struct {
	OK            bool                        `json:"ok"`
	CurrentFormat string                      `json:"current_format"`
	Previews      map[string]string           `json:"previews"`
	SampleData    AdminLogFormatPreviewSample `json:"sample_data"`
}
