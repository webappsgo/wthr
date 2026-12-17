package route

// AdminURLDetectionPatchRequest contains the editable URL settings.
type AdminURLDetectionPatchRequest struct {
	Server AdminURLServerPatch `json:"server"`
}

// AdminURLServerPatch contains URL detection and public-origin changes.
type AdminURLServerPatch struct {
	URLDetection AdminURLDetectionPatch `json:"url_detection"`
	PublicOrigin *string                `json:"public_origin,omitempty"`
}

// AdminURLDetectionPatch applies only supplied detection settings.
type AdminURLDetectionPatch struct {
	Learning     *bool   `json:"learning,omitempty"`
	MinSamples   *int    `json:"min_samples,omitempty"`
	SampleWindow *string `json:"sample_window,omitempty"`
	LogChanges   *bool   `json:"log_changes,omitempty"`
	LiveReload   *bool   `json:"live_reload,omitempty"`
}

// AdminURLDetectionResponse returns the current URL configuration and learned hosts.
type AdminURLDetectionResponse struct {
	Message  string           `json:"message,omitempty"`
	Settings AdminURLSettings `json:"settings"`
}

// AdminURLSettings contains the server URL settings object.
type AdminURLSettings struct {
	Server           AdminURLServerSettings `json:"server"`
	DetectedDomains  []string               `json:"detected_domains"`
	InferredWildcard string                 `json:"inferred_wildcard"`
}

// AdminURLServerSettings contains the editable URL settings.
type AdminURLServerSettings struct {
	URLDetection AdminURLDetectionSettings `json:"url_detection"`
	PublicOrigin string                    `json:"public_origin"`
}

// AdminURLDetectionSettings reports live URL detection behavior.
type AdminURLDetectionSettings struct {
	Learning     bool   `json:"learning"`
	MinSamples   int    `json:"min_samples"`
	SampleWindow string `json:"sample_window"`
	LogChanges   bool   `json:"log_changes"`
	LiveReload   bool   `json:"live_reload"`
}
