package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

const consentPolicyVersion = "1"

type UserConsentHandler struct {
	DB *database.Store
}

type consentChoice struct {
	Essential   bool  `json:"essential"`
	Preferences bool  `json:"preferences"`
	Analytics   bool  `json:"analytics"`
	Timestamp   int64 `json:"timestamp"`
}

type consentHistoryEntry = serverroute.ConsentHistoryItem

func NewUserConsentHandler(db *database.Store) *UserConsentHandler {
	return &UserConsentHandler{DB: db}
}

func setConsentChoice(choices *serverroute.ConsentChoices, category string, granted bool) {
	switch category {
	case "essential":
		choices.Essential = granted
	case "preferences":
		choices.Preferences = granted
	case "analytics":
		choices.Analytics = granted
	}
}

func consentChoiceMap(choices serverroute.ConsentChoices) map[string]bool {
	return map[string]bool{"essential": choices.Essential, "preferences": choices.Preferences, "analytics": choices.Analytics}
}

func (h *UserConsentHandler) GetConsentHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, "authentication required")
		return
	}
	rows, err := database.QueryContext(r.Context(), h.DB, database.TimeoutSimpleSelect,
		`SELECT category, granted, policy_version, source, occurred_at
		 FROM user_consents WHERE user_id = ? ORDER BY occurred_at DESC, id DESC`, user.ID)
	if err != nil {
		InternalError(w, r, "failed to load consent history")
		return
	}
	defer func() { _ = rows.Close() }()
	history := make([]consentHistoryEntry, 0)
	latest := serverroute.ConsentChoices{Essential: true}
	seen := map[string]bool{}
	for rows.Next() {
		var item consentHistoryEntry
		var occurredAt string
		if err := rows.Scan(&item.Category, &item.Granted, &item.PolicyVersion, &item.Source, &occurredAt); err != nil {
			InternalError(w, r, "failed to read consent history")
			return
		}
		parsed, err := time.Parse(time.RFC3339Nano, occurredAt)
		if err != nil {
			parsed, err = time.Parse("2006-01-02 15:04:05.999999999-07:00", occurredAt)
		}
		if err == nil {
			item.OccurredAt = parsed.UTC()
		}
		history = append(history, item)
		if !seen[item.Category] {
			setConsentChoice(&latest, item.Category, item.Granted)
			seen[item.Category] = true
		}
	}
	if err := rows.Err(); err != nil {
		InternalError(w, r, "failed to read consent history")
		return
	}
	RespondSuccess(w, r, "", serverroute.UserConsentsResponse{Latest: latest, History: history})
}

func (h *UserConsentHandler) UpdateConsentHistory(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, "authentication required")
		return
	}
	var req serverroute.UpdateUserConsentsRequest
	if err := decodeConsentRequest(w, r, &req); err != nil || len(req.Consents) == 0 {
		BadRequest(w, r, "invalid consent request")
		return
	}
	choices := serverroute.ConsentChoices{Essential: true}
	for category, granted := range req.Consents {
		if category != "preferences" && category != "analytics" {
			BadRequest(w, r, "unknown or immutable consent category")
			return
		}
		setConsentChoice(&choices, category, granted)
	}
	if err := h.appendConsentChoices(r.Context(), user.ID, consentChoiceMap(choices), "account_update", time.Now().UTC()); err != nil {
		InternalError(w, r, "failed to save consent history")
		return
	}
	RespondSuccess(w, r, "consent preferences updated", serverroute.UserConsentsMutationResponse{Consents: choices})
}

func (h *UserConsentHandler) ImportCookieConsent(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, "authentication required")
		return
	}
	var req serverroute.ImportCookieConsentRequest
	if err := decodeConsentRequest(w, r, &req); err != nil || req.CookieConsent == "" {
		BadRequest(w, r, "invalid cookie consent")
		return
	}
	decoded, err := url.QueryUnescape(req.CookieConsent)
	if err != nil {
		BadRequest(w, r, "invalid cookie consent encoding")
		return
	}
	var choice consentChoice
	if err := decodeStrictJSON([]byte(decoded), &choice); err != nil || !choice.Essential || choice.Timestamp <= 0 {
		BadRequest(w, r, "invalid cookie consent")
		return
	}
	choices := serverroute.ConsentChoices{Essential: true, Preferences: choice.Preferences, Analytics: choice.Analytics}
	if err := h.appendConsentChoices(r.Context(), user.ID, consentChoiceMap(choices), "user_import", time.Now().UTC()); err != nil {
		InternalError(w, r, "failed to import consent history")
		return
	}
	RespondSuccess(w, r, "cookie consent imported", serverroute.UserConsentsMutationResponse{Consents: choices})
}

func (h *UserConsentHandler) ShowConsentPage(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	history, latest, err := h.readConsentHistory(r.Context(), user.ID)
	if err != nil {
		InternalError(w, r, "failed to load consent history")
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/user/consents.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.pages.privacy_consents"), "page": "consents", "user": user,
		"history": history, "latest": latest, "flash": TakeFlash(w, r),
	}))
}

func (h *UserConsentHandler) UpdateConsentForm(w http.ResponseWriter, r *http.Request) {
	if !middleware.ValidateCSRFRequest(r) {
		RespondError(w, r, http.StatusForbidden, ErrForbidden, "CSRF validation failed")
		return
	}
	choice := serverroute.ConsentChoices{Essential: true, Preferences: r.FormValue("preferences") == "on", Analytics: r.FormValue("analytics") == "on"}
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := h.appendConsentChoices(r.Context(), user.ID, consentChoiceMap(choice), "account_update", time.Now().UTC()); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, "/users/consents", http.StatusSeeOther)
}

func (h *UserConsentHandler) appendConsentChoices(ctx context.Context, userID int64, choices map[string]bool, source string, occurredAt time.Time) error {
	if h == nil || h.DB == nil || userID <= 0 {
		return errors.New("consent database and owner are required")
	}
	return database.WithTransaction(ctx, h.DB, func(tx *sql.Tx) error {
		for _, category := range []string{"essential", "preferences", "analytics"} {
			granted, exists := choices[category]
			if !exists {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO user_consents (id, user_id, category, granted, policy_version, source, occurred_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				uuid.NewString(), userID, category, granted, consentPolicyVersion, source, occurredAt.Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *UserConsentHandler) readConsentHistory(ctx context.Context, userID int64) ([]consentHistoryEntry, map[string]bool, error) {
	rows, err := database.QueryContext(ctx, h.DB, database.TimeoutSimpleSelect,
		`SELECT category, granted, policy_version, source, occurred_at
		 FROM user_consents WHERE user_id = ? ORDER BY occurred_at DESC, id DESC`, userID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	history := make([]consentHistoryEntry, 0)
	latest := map[string]bool{"essential": true}
	seen := map[string]bool{}
	for rows.Next() {
		var item consentHistoryEntry
		var occurredAt string
		if err := rows.Scan(&item.Category, &item.Granted, &item.PolicyVersion, &item.Source, &occurredAt); err != nil {
			return nil, nil, err
		}
		item.OccurredAt, err = time.Parse(time.RFC3339Nano, occurredAt)
		if err != nil {
			return nil, nil, err
		}
		history = append(history, item)
		if !seen[item.Category] {
			latest[item.Category] = item.Granted
			seen[item.Category] = true
		}
	}
	return history, latest, rows.Err()
}

func decodeConsentRequest(w http.ResponseWriter, r *http.Request, destination interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	return decodeStrictJSON(data, destination)
}

func decodeStrictJSON(data []byte, destination interface{}) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if err := decoder.Decode(new(interface{})); err != io.EOF {
		return errors.New("request has trailing JSON data")
	}
	return nil
}
