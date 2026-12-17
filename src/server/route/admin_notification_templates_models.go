package route

import (
	"encoding/json"
	"time"
)

// AdminNotificationTemplate describes one editable notification template.
type AdminNotificationTemplate struct {
	ID              int                        `json:"id"`
	ChannelType     string                     `json:"channel_type"`
	TemplateName    string                     `json:"template_name"`
	TemplateType    string                     `json:"template_type"`
	SubjectTemplate string                     `json:"subject_template"`
	BodyTemplate    string                     `json:"body_template"`
	Variables       map[string]json.RawMessage `json:"variables,omitempty"`
	IsDefault       bool                       `json:"is_default"`
	CreatedAt       *time.Time                 `json:"created_at"`
	UpdatedAt       *time.Time                 `json:"updated_at"`
}

// AdminNotificationTemplatesResponse lists templates and groups them by channel.
type AdminNotificationTemplatesResponse struct {
	Templates []AdminNotificationTemplate            `json:"templates"`
	Grouped   map[string][]AdminNotificationTemplate `json:"grouped"`
	Total     int                                    `json:"total"`
}

// AdminNotificationTemplateCreateRequest contains the fields for a new template.
type AdminNotificationTemplateCreateRequest struct {
	ChannelType     string                     `json:"channel_type"`
	TemplateName    string                     `json:"template_name"`
	TemplateType    string                     `json:"template_type"`
	SubjectTemplate string                     `json:"subject_template"`
	BodyTemplate    string                     `json:"body_template"`
	Variables       map[string]json.RawMessage `json:"variables"`
}

// AdminNotificationTemplateUpdateRequest contains editable template fields.
type AdminNotificationTemplateUpdateRequest struct {
	TemplateName    string                     `json:"template_name"`
	TemplateType    string                     `json:"template_type"`
	SubjectTemplate string                     `json:"subject_template"`
	BodyTemplate    string                     `json:"body_template"`
	Variables       map[string]json.RawMessage `json:"variables"`
}

// AdminNotificationTemplatePreviewRequest contains content and sample variables.
type AdminNotificationTemplatePreviewRequest struct {
	SubjectTemplate string                     `json:"subject_template"`
	BodyTemplate    string                     `json:"body_template"`
	Variables       map[string]json.RawMessage `json:"variables"`
}

// AdminNotificationTemplatePreviewResponse contains rendered sample content.
type AdminNotificationTemplatePreviewResponse struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// AdminNotificationTemplateMessageResponse is the data for a template action.
type AdminNotificationTemplateMessageResponse struct {
	Message string `json:"message"`
}

// AdminNotificationTemplateCreatedResponse is the data returned on creation.
type AdminNotificationTemplateCreatedResponse struct {
	ID      string `json:"id"`
	Message string `json:"message"`
}

// AdminNotificationTemplateCloneRequest names the new template.
type AdminNotificationTemplateCloneRequest struct {
	NewName string `json:"new_name"`
}

// AdminNotificationTemplateVariablesResponse describes a template variable.
type AdminNotificationTemplateVariablesResponse struct {
	Common    []AdminNotificationTemplateVariable `json:"common"`
	Weather   []AdminNotificationTemplateVariable `json:"weather"`
	System    []AdminNotificationTemplateVariable `json:"system"`
	Functions []AdminNotificationTemplateVariable `json:"functions"`
}

// AdminNotificationTemplateVariable documents one variable or helper function.
type AdminNotificationTemplateVariable struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Example     string `json:"example,omitempty"`
}
