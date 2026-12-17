package route

import "time"

type AccountUnlockResponse struct {
	Message string `json:"message"`
}

type EncryptionKeyState struct {
	Configured     bool   `json:"configured"`
	Version        int    `json:"version"`
	GraceActive    bool   `json:"grace_active"`
	GraceUntil     string `json:"grace_until,omitempty"`
	PendingRows    int    `json:"pending_rows"`
	GraceDaysTotal int    `json:"grace_days"`
}

type SecurityPolicyData struct {
	Policy    string `json:"policy"`
	IsDefault bool   `json:"is_default"`
}

type SecurityPolicyResponse struct {
	OK   bool               `json:"ok"`
	Data SecurityPolicyData `json:"data"`
}

type SecurityPolicyRequest struct {
	Policy *string `json:"policy"`
}

type SecurityReport struct {
	TrackingID        string     `json:"tracking_id"`
	Severity          string     `json:"severity"`
	Component         string     `json:"component"`
	Status            string     `json:"status"`
	ResearcherComment string     `json:"researcher_comment"`
	DisclosureDate    string     `json:"disclosure_date"`
	CVERequested      bool       `json:"cve_requested"`
	CVEID             string     `json:"cve_id"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	ClosedAt          *time.Time `json:"closed_at"`
	BodyAlg           string     `json:"body_alg"`
}

type SecurityReportPagination struct {
	Page       int `json:"page"`
	Limit      int `json:"limit"`
	Total      int `json:"total"`
	TotalPages int `json:"total_pages"`
}

type SecurityReportsResponse struct {
	OK         bool                     `json:"ok"`
	Data       []SecurityReport         `json:"data"`
	Pagination SecurityReportPagination `json:"pagination"`
}

type SecurityReportContact struct {
	Name   string `json:"name"`
	Email  string `json:"email"`
	PGPKey string `json:"pgp_key,omitempty"`
}

type SecurityReportDetailResponse struct {
	Report  SecurityReport         `json:"report"`
	Body    SecurityReportBody     `json:"body"`
	Contact *SecurityReportContact `json:"contact"`
}

type SecurityReportBody struct {
	ResearcherName   string `json:"researcher_name"`
	Component        string `json:"component"`
	Endpoint         string `json:"endpoint"`
	Severity         string `json:"severity"`
	Summary          string `json:"summary"`
	Steps            string `json:"steps"`
	Impact           string `json:"impact"`
	SuggestedFix     string `json:"suggested_fix"`
	CVERequested     bool   `json:"cve_requested"`
	DisclosureDays   int    `json:"disclosure_days"`
	CreditPreference string `json:"credit_preference"`
	CreditHandle     string `json:"credit_handle"`
	AppVersion       string `json:"app_version"`
	CommitHash       string `json:"commit_hash"`
	RequestUserAgent string `json:"request_user_agent"`
	SubmittedAt      string `json:"timestamp"`
}

type SecurityReportUpdateRequest struct {
	Status            string `json:"status"`
	Severity          string `json:"severity"`
	ResearcherComment string `json:"researcher_comment"`
	DisclosureDate    string `json:"disclosure_date"`
	CVEID             string `json:"cve_id"`
}
