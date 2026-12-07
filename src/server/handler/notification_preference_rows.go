package handler

import (
	"net/http"

	"github.com/webappsgo/wthr/src/server/model"
)

type notificationPreferenceRow struct {
	Key          string
	Label        string
	Category     string
	CategoryName string
	Required     bool
	HasEmail     bool
	WebUI        bool
	Email        bool
	WebPush      bool
	FirstInGroup bool
}

func notificationPreferenceRows(r *http.Request, prefs *model.NotificationEventPreferences, admin bool) []notificationPreferenceRow {
	if prefs == nil {
		prefs = model.NormalizeNotificationEventPreferences(admin, nil)
	}
	events := model.NotificationPreferenceEvents(admin)
	rows := make([]notificationPreferenceRow, 0, len(events))
	lastCategory := ""
	for _, event := range events {
		category := Translate(r, "notifications.preferences.category."+event.Category)
		rows = append(rows, notificationPreferenceRow{
			Key: event.Key, Label: Translate(r, "notifications.preferences.event."+event.Key),
			Category: event.Category, CategoryName: category, Required: event.Required,
			HasEmail: event.HasEmail, WebUI: prefs.WebUI[event.Key], Email: prefs.Email[event.Key],
			WebPush: prefs.WebPush[event.Key], FirstInGroup: event.Category != lastCategory,
		})
		lastCategory = event.Category
	}
	return rows
}

func notificationEmailAvailable() bool {
	return (&model.SettingsModel{}).GetBool("smtp.enabled", false)
}

func notificationPreferenceForm(r *http.Request, admin bool) *model.NotificationEventPreferences {
	prefs := model.DefaultNotificationEventPreferences(admin)
	for _, event := range model.NotificationPreferenceEvents(admin) {
		if event.Required {
			continue
		}
		prefs.WebUI[event.Key] = r.PostForm.Get("webui_"+event.Key) == "true"
		if event.HasEmail {
			prefs.Email[event.Key] = r.PostForm.Get("email_"+event.Key) == "true"
		}
		if !admin {
			prefs.WebPush[event.Key] = r.PostForm.Get("webpush_"+event.Key) == "true"
		}
	}
	return prefs
}
