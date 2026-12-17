package route

// Contact form descriptors are shared by the HTML form definition and its
// public API mirror.
type ContactField struct {
	Name          string                 `json:"name"`
	Type          string                 `json:"type"`
	Required      bool                   `json:"required"`
	MaxLength     *int                   `json:"max_length"`
	RequiredWhen  *ContactRequiredWhen   `json:"required_when"`
	MaxLengthWhen []ContactMaxLengthWhen `json:"max_length_when"`
}

type ContactRequiredWhen struct {
	Field  string   `json:"field"`
	Equals string   `json:"equals,omitempty"`
	In     []string `json:"in,omitempty"`
}

type ContactMaxLengthWhen struct {
	Prefix    string `json:"prefix"`
	MaxLength int    `json:"max_length"`
}

type ContactCaptchaFallback struct {
	Provider  string `json:"provider"`
	CaptchaID string `json:"captcha_id"`
	Question  string `json:"question"`
}

type ContactCaptcha struct {
	Provider  string                  `json:"provider"`
	CaptchaID string                  `json:"captcha_id,omitempty"`
	Question  string                  `json:"question,omitempty"`
	SiteKey   string                  `json:"site_key,omitempty"`
	Fallback  *ContactCaptchaFallback `json:"fallback,omitempty"`
}

type ContactFormResponse struct {
	Fields      []ContactField `json:"fields"`
	Types       []string       `json:"types"`
	Captcha     ContactCaptcha `json:"captcha"`
	FormToken   string         `json:"form_token"`
	SecurityURL string         `json:"security_url"`
	AbuseEmail  string         `json:"abuse_email"`
}

// ContactSubmissionRequest is the JSON API's two-step submission shape.
// The honeypot is intentionally absent because the API never accepts it.
type ContactSubmissionRequest struct {
	Type            string `json:"type"`
	Name            string `json:"name"`
	Email           string `json:"email"`
	Subject         string `json:"subject"`
	Message         string `json:"message"`
	ReportedURL     string `json:"reported_url,omitempty"`
	Reason          string `json:"reason,omitempty"`
	CopyrightedWork string `json:"copyrighted_work,omitempty"`
	GoodFaith       bool   `json:"good_faith,omitempty"`
	Accuracy        bool   `json:"accuracy,omitempty"`
	Signature       string `json:"signature,omitempty"`
	RequestKind     string `json:"request_kind,omitempty"`
	FormToken       string `json:"form_token"`
	Step            string `json:"step,omitempty"`
	ReviewToken     string `json:"review_token,omitempty"`
	Confirmed       bool   `json:"confirmed,omitempty"`
	CaptchaID       string `json:"captcha_id,omitempty"`
	CaptchaAnswer   string `json:"captcha_answer,omitempty"`
	CaptchaResponse string `json:"captcha_response,omitempty"`
	SecurityID      string `json:"security_id,omitempty"`
}

type ContactReview struct {
	Type    string `json:"type"`
	Email   string `json:"email"`
	Subject string `json:"subject"`
}

type ContactReviewResponse struct {
	Status              string        `json:"status"`
	ReviewToken         string        `json:"review_token"`
	FormToken           string        `json:"form_token"`
	ConfirmAfterSeconds int           `json:"confirm_after_seconds"`
	Review              ContactReview `json:"review"`
}

type ContactReceivedResponse struct {
	Status     string `json:"status,omitempty"`
	Message    string `json:"message,omitempty"`
	TrackingID string `json:"tracking_id,omitempty"`
	FormToken  string `json:"form_token"`
}

type ContactFlowData struct {
	Status              string          `json:"status,omitempty"`
	Message             string          `json:"message,omitempty"`
	ReviewToken         string          `json:"review_token,omitempty"`
	FormToken           string          `json:"form_token,omitempty"`
	ConfirmAfterSeconds int             `json:"confirm_after_seconds,omitempty"`
	Review              *ContactReview  `json:"review,omitempty"`
	TrackingID          string          `json:"tracking_id,omitempty"`
	Captcha             *ContactCaptcha `json:"captcha,omitempty"`
}

type ContactFlowErrorDetails struct {
	Field string `json:"field"`
	Rule  string `json:"rule"`
}

type ContactFlowErrorResponse struct {
	OK      bool                    `json:"ok"`
	Error   string                  `json:"error"`
	Message string                  `json:"message"`
	Details ContactFlowErrorDetails `json:"details"`
	Data    ContactFlowData         `json:"data"`
}
