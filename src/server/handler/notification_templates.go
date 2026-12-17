package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// NotificationTemplateHandler handles notification template management
type NotificationTemplateHandler struct {
	DB             *database.Store
	TemplateEngine *service.TemplateEngine
}

// NewNotificationTemplateHandler creates a new template handler
func NewNotificationTemplateHandler(db *database.Store) *NotificationTemplateHandler {
	return &NotificationTemplateHandler{
		DB:             db,
		TemplateEngine: service.NewTemplateEngine(db),
	}
}

func decodeTemplateVariables(raw map[string]json.RawMessage) (map[string]interface{}, error) {
	variables := make(map[string]interface{}, len(raw))
	for name, value := range raw {
		var decoded interface{}
		if err := json.Unmarshal(value, &decoded); err != nil {
			return nil, err
		}
		variables[name] = decoded
	}
	return variables, nil
}

// ListTemplates returns all templates
func (h *NotificationTemplateHandler) ListTemplates(w http.ResponseWriter, r *http.Request) {
	channelType := r.URL.Query().Get("channel_type")

	var query string
	var args []interface{}

	// server_notification_templates has no is_default column: the channel's
	// default template is the one named service.DefaultTemplateName, so the
	// CASE expression reproduces the old "default first" ordering.
	if channelType != "" {
		query = `
			SELECT id, channel_type, template_name, template_type,
			       subject, body, variables,
			       created_at, updated_at
			FROM server_notification_templates
			WHERE channel_type = ?
			ORDER BY CASE WHEN template_name = ? THEN 0 ELSE 1 END, template_name ASC
		`
		args = append(args, channelType, service.DefaultTemplateName)
	} else {
		query = `
			SELECT id, channel_type, template_name, template_type,
			       subject, body, variables,
			       created_at, updated_at
			FROM server_notification_templates
			ORDER BY channel_type, CASE WHEN template_name = ? THEN 0 ELSE 1 END, template_name ASC
		`
		args = append(args, service.DefaultTemplateName)
	}

	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutSimpleSelect, query, args...)
	if err != nil {
		log.Printf("ERROR: ListTemplates: failed to query templates: %v", err)
		RespondError(w, r, http.StatusInternalServerError, ErrDatabaseError, "Failed to fetch templates")
		return
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close notification template listing rows: %v", err)
		}
	}()

	var templates []serverroute.AdminNotificationTemplate
	for rows.Next() {
		var id int
		var channelType, templateName, templateType string
		var subjectTemplate sql.NullString
		var bodyTemplate string
		var variables sql.NullString
		var createdAt, updatedAt sql.NullString

		err := rows.Scan(&id, &channelType, &templateName, &templateType,
			&subjectTemplate, &bodyTemplate, &variables,
			&createdAt, &updatedAt)
		if err != nil {
			continue
		}

		tmpl := serverroute.AdminNotificationTemplate{ID: id, ChannelType: channelType, TemplateName: templateName,
			TemplateType: templateType, SubjectTemplate: subjectTemplate.String, BodyTemplate: bodyTemplate,
			IsDefault: templateName == service.DefaultTemplateName}

		if variables.Valid {
			var varsMap map[string]json.RawMessage
			if err := json.Unmarshal([]byte(variables.String), &varsMap); err != nil {
				log.Printf("WARNING: notification template %q has invalid variables JSON: %v", templateName, err)
				varsMap = map[string]json.RawMessage{}
			}
			tmpl.Variables = varsMap
		}

		if createdAt.Valid {
			if parsed, ok := dbtime.ParseStoredTimestamp(createdAt.String); ok {
				tmpl.CreatedAt = &parsed
			}
		}
		if updatedAt.Valid {
			if parsed, ok := dbtime.ParseStoredTimestamp(updatedAt.String); ok {
				tmpl.UpdatedAt = &parsed
			}
		}

		templates = append(templates, tmpl)
	}

	// Group by channel type
	grouped := make(map[string][]serverroute.AdminNotificationTemplate)
	for _, tmpl := range templates {
		ct := tmpl.ChannelType
		grouped[ct] = append(grouped[ct], tmpl)
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationTemplatesResponse{Templates: templates, Grouped: grouped, Total: len(templates)})
}

// GetTemplate returns a specific template
func (h *NotificationTemplateHandler) GetTemplate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(chi.URLParam(r, "id"))

	var channelType, templateName, templateType string
	var subjectTemplate sql.NullString
	var bodyTemplate string
	var variables sql.NullString
	var createdAt, updatedAt sql.NullString

	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT channel_type, template_name, template_type,
		       subject, body, variables,
		       created_at, updated_at
		FROM server_notification_templates
		WHERE id = ?
	`, id).Scan(&channelType, &templateName, &templateType,
		&subjectTemplate, &bodyTemplate, &variables,
		&createdAt, &updatedAt)

	if err != nil {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, "Template not found")
		return
	}

	tmpl := serverroute.AdminNotificationTemplate{ID: id, ChannelType: channelType, TemplateName: templateName,
		TemplateType: templateType, SubjectTemplate: subjectTemplate.String, BodyTemplate: bodyTemplate,
		IsDefault: templateName == service.DefaultTemplateName}

	if variables.Valid {
		var varsMap map[string]json.RawMessage
		if err := json.Unmarshal([]byte(variables.String), &varsMap); err != nil {
			log.Printf("WARNING: notification template %q has invalid variables JSON: %v", templateName, err)
			varsMap = map[string]json.RawMessage{}
		}
		tmpl.Variables = varsMap
	}

	if createdAt.Valid {
		if parsed, ok := dbtime.ParseStoredTimestamp(createdAt.String); ok {
			tmpl.CreatedAt = &parsed
		}
	}
	if updatedAt.Valid {
		if parsed, ok := dbtime.ParseStoredTimestamp(updatedAt.String); ok {
			tmpl.UpdatedAt = &parsed
		}
	}

	writeJSON(w, http.StatusOK, tmpl)
}

// CreateTemplate creates a new template
func (h *NotificationTemplateHandler) CreateTemplate(w http.ResponseWriter, r *http.Request) {
	var req serverroute.AdminNotificationTemplateCreateRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
		return
	}

	// binding:"required" equivalent
	if req.ChannelType == "" || req.TemplateName == "" || req.TemplateType == "" || req.BodyTemplate == "" {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
		return
	}

	// Validate template syntax
	if err := h.TemplateEngine.ValidateTemplate(req.BodyTemplate); err != nil {
		log.Printf("WARNING: CreateTemplate: invalid template syntax: %v", err)
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid template syntax")
		return
	}

	if req.SubjectTemplate != "" {
		if err := h.TemplateEngine.ValidateTemplate(req.SubjectTemplate); err != nil {
			log.Printf("WARNING: CreateTemplate: invalid subject template syntax: %v", err)
			RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid subject template syntax")
			return
		}
	}

	variablesJSON, _ := json.Marshal(req.Variables)
	now := dbtime.FormatSQLTimestamp(time.Now())

	// A channel's default template is the one named service.DefaultTemplateName
	// and the table's UNIQUE(channel_type, template_name, template_type) keeps
	// it singular, so there is no stored default flag to set or clear here.
	result, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		INSERT INTO server_notification_templates
		(channel_type, template_name, template_type, subject,
		 body, variables, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, req.ChannelType, req.TemplateName, req.TemplateType,
		req.SubjectTemplate, req.BodyTemplate, string(variablesJSON), now, now)

	if err != nil {
		log.Printf("ERROR: CreateTemplate: failed to insert template: %v", err)
		RespondError(w, r, http.StatusInternalServerError, ErrDatabaseError, "Failed to create template")
		return
	}

	id, _ := result.LastInsertId()
	RespondCreatedData(w, r, serverroute.AdminNotificationTemplateCreatedResponse{
		ID: strconv.FormatInt(id, 10), Message: "Template created successfully",
	})
}

// UpdateTemplate updates a template
func (h *NotificationTemplateHandler) UpdateTemplate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(chi.URLParam(r, "id"))

	var req serverroute.AdminNotificationTemplateUpdateRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
		return
	}

	// Validate template syntax
	if req.BodyTemplate != "" {
		if err := h.TemplateEngine.ValidateTemplate(req.BodyTemplate); err != nil {
			log.Printf("WARNING: UpdateTemplate: invalid template syntax: %v", err)
			RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid template syntax")
			return
		}
	}

	if req.SubjectTemplate != "" {
		if err := h.TemplateEngine.ValidateTemplate(req.SubjectTemplate); err != nil {
			log.Printf("WARNING: UpdateTemplate: invalid subject template syntax: %v", err)
			RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid subject template syntax")
			return
		}
	}

	// Confirm the template exists before updating it
	var channelType string
	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, "SELECT channel_type FROM server_notification_templates WHERE id = ?", id).Scan(&channelType)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, "Template not found")
		return
	}

	variablesJSON, _ := json.Marshal(req.Variables)

	_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE server_notification_templates
		SET template_name = ?,
		    template_type = ?,
		    subject = ?,
		    body = ?,
		    variables = ?,
		    updated_at = ?
		WHERE id = ?
	`, req.TemplateName, req.TemplateType, req.SubjectTemplate,
		req.BodyTemplate, string(variablesJSON), dbtime.FormatSQLTimestamp(time.Now()), id)

	if err != nil {
		log.Printf("ERROR: UpdateTemplate: failed to update template: %v", err)
		RespondError(w, r, http.StatusInternalServerError, ErrDatabaseError, "Failed to update template")
		return
	}

	RespondSuccessData(w, r, serverroute.AdminNotificationTemplateMessageResponse{Message: "Template updated successfully"})
}

// DeleteTemplate deletes a template
func (h *NotificationTemplateHandler) DeleteTemplate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(chi.URLParam(r, "id"))

	// A channel's default template is the one named service.DefaultTemplateName
	var templateName string
	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, "SELECT template_name FROM server_notification_templates WHERE id = ?", id).Scan(&templateName)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, "Template not found")
		return
	}

	if templateName == service.DefaultTemplateName {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Cannot delete default template")
		return
	}

	_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, "DELETE FROM server_notification_templates WHERE id = ?", id)
	if err != nil {
		log.Printf("ERROR: DeleteTemplate: failed to delete template: %v", err)
		RespondError(w, r, http.StatusInternalServerError, ErrDatabaseError, "Failed to delete template")
		return
	}

	RespondSuccessData(w, r, serverroute.AdminNotificationTemplateMessageResponse{Message: "Template deleted successfully"})
}

// PreviewTemplate renders a template with sample data
func (h *NotificationTemplateHandler) PreviewTemplate(w http.ResponseWriter, r *http.Request) {
	var req serverroute.AdminNotificationTemplatePreviewRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
		return
	}

	// binding:"required" equivalent
	if req.BodyTemplate == "" {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
		return
	}

	// Render subject
	var subject string
	var err error
	if req.SubjectTemplate != "" {
		variables, decodeErr := decodeTemplateVariables(req.Variables)
		if decodeErr != nil {
			RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
			return
		}
		subject, err = h.TemplateEngine.Render(req.SubjectTemplate, variables)
		if err != nil {
			log.Printf("WARNING: PreviewTemplate: failed to render subject: %v", err)
			RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Failed to render subject")
			return
		}
	}

	// Render body
	variables, decodeErr := decodeTemplateVariables(req.Variables)
	if decodeErr != nil {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
		return
	}
	body, err := h.TemplateEngine.Render(req.BodyTemplate, variables)
	if err != nil {
		log.Printf("WARNING: PreviewTemplate: failed to render body: %v", err)
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Failed to render body")
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AdminNotificationTemplatePreviewResponse{Subject: subject, Body: body})
}

// CloneTemplate creates a copy of a template
func (h *NotificationTemplateHandler) CloneTemplate(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(chi.URLParam(r, "id"))

	var req serverroute.AdminNotificationTemplateCloneRequest

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
		return
	}

	// binding:"required" equivalent
	if req.NewName == "" {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Invalid request")
		return
	}

	// Get original template
	var channelType, templateType, bodyTemplate string
	var subjectTemplate sql.NullString
	var variables sql.NullString

	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT channel_type, template_type, subject, body, variables
		FROM server_notification_templates
		WHERE id = ?
	`, id).Scan(&channelType, &templateType, &subjectTemplate, &bodyTemplate, &variables)

	if err != nil {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, "Template not found")
		return
	}

	// A clone is never the channel default: it is stored under the caller's new
	// name, and only service.DefaultTemplateName marks the default template.
	if req.NewName == service.DefaultTemplateName {
		RespondError(w, r, http.StatusBadRequest, ErrInvalidInput, "Cannot clone a template onto the reserved default name")
		return
	}

	now := dbtime.FormatSQLTimestamp(time.Now())

	result, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		INSERT INTO server_notification_templates
		(channel_type, template_name, template_type, subject,
		 body, variables, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, channelType, req.NewName, templateType, subjectTemplate.String, bodyTemplate,
		variables.String, now, now)

	if err != nil {
		log.Printf("ERROR: CloneTemplate: failed to clone template: %v", err)
		RespondError(w, r, http.StatusInternalServerError, ErrDatabaseError, "Failed to clone template")
		return
	}

	newID, _ := result.LastInsertId()
	RespondCreatedData(w, r, serverroute.AdminNotificationTemplateCreatedResponse{
		ID: strconv.FormatInt(newID, 10), Message: "Template cloned successfully",
	})
}

// InitializeDefaults initializes default templates
func (h *NotificationTemplateHandler) InitializeDefaults(w http.ResponseWriter, r *http.Request) {
	err := h.TemplateEngine.InitializeDefaultTemplates()
	if err != nil {
		log.Printf("ERROR: InitializeDefaults: failed to initialize default templates: %v", err)
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, "Failed to initialize default templates")
		return
	}

	RespondSuccessData(w, r, serverroute.AdminNotificationTemplateMessageResponse{Message: "Default templates initialized successfully"})
}

// GetTemplateVariables returns available template variables
func (h *NotificationTemplateHandler) GetTemplateVariables(w http.ResponseWriter, r *http.Request) {
	variables := serverroute.AdminNotificationTemplateVariablesResponse{
		Common: []serverroute.AdminNotificationTemplateVariable{
			{Name: "Title", Description: "Notification title"},
			{Name: "Subject", Description: "Notification subject"},
			{Name: "Body", Description: "Main notification body"},
			{Name: "Message", Description: "Message content"},
		},
		Weather: []serverroute.AdminNotificationTemplateVariable{
			{Name: "Location", Description: "Location name"},
			{Name: "Temperature", Description: "Current temperature"},
			{Name: "Condition", Description: "Weather condition"},
			{Name: "AlertType", Description: "Type of weather alert"},
			{Name: "Severity", Description: "Alert severity level"},
			{Name: "IssuedAt", Description: "Alert issue time"},
			{Name: "ExpiresAt", Description: "Alert expiration time"},
		},
		System: []serverroute.AdminNotificationTemplateVariable{
			{Name: "Priority", Description: "Notification priority (low, medium, high, critical)"},
			{Name: "Component", Description: "System component name"},
			{Name: "Details", Description: "Additional details"},
		},
		Functions: []serverroute.AdminNotificationTemplateVariable{
			{Name: "upper", Description: "Convert to uppercase", Example: "{{upper .Text}}"},
			{Name: "lower", Description: "Convert to lowercase", Example: "{{lower .Text}}"},
			{Name: "title", Description: "Convert to title case", Example: "{{title .Text}}"},
			{Name: "now", Description: "Current time", Example: "{{now}}"},
			{Name: "formatDate", Description: "Format date", Example: "{{formatDate .Date \"2006-01-02\"}}"},
			{Name: "default", Description: "Default value", Example: "{{default \"N/A\" .Value}}"},
		},
	}

	writeJSON(w, http.StatusOK, variables)
}
