package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

// ProcessBreachNotifications sends a bounded batch from the durable server database queue.
func ProcessBreachNotifications(ctx context.Context, usersDB, serverDB *database.Store, smtp *SMTPService, appName string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if usersDB == nil || serverDB == nil {
		return errors.New("breach notification databases unavailable")
	}
	if _, err := serverDB.ExecContext(ctx, `UPDATE breach_notifications SET status='queued',claimed_at=NULL WHERE status='sending' AND claimed_at<?`, time.Now().UTC().Add(-15*time.Minute).Format(time.RFC3339Nano)); err != nil {
		return err
	}
	if err := snapshotBreachRecipients(ctx, usersDB, serverDB); err != nil {
		return err
	}
	rows, err := serverDB.QueryContext(ctx, `SELECT id,breach_id,user_id FROM breach_notifications WHERE status='queued' ORDER BY queued_at,id LIMIT 50`)
	if err != nil {
		return err
	}
	type queued struct {
		id       int64
		breachID string
		userID   int64
	}
	batch := make([]queued, 0, 50)
	for rows.Next() {
		var item queued
		if err := rows.Scan(&item.id, &item.breachID, &item.userID); err != nil {
			_ = rows.Close()
			return err
		}
		batch = append(batch, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, item := range batch {
		result, err := serverDB.ExecContext(ctx, `UPDATE breach_notifications SET status='sending',claimed_at=? WHERE id=? AND status='queued'`, time.Now().UTC().Format(time.RFC3339Nano), item.id)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			continue
		}
		var notificationEmail, accountEmail sql.NullString
		var username string
		var notificationVerified, accountVerified int
		userErr := usersDB.QueryRowContext(ctx, `SELECT username,notification_email,notification_email_verified,email,email_verified FROM users WHERE id=? AND is_active=1 AND is_banned=0 AND account_status='active'`, item.userID).Scan(&username, &notificationEmail, &notificationVerified, &accountEmail, &accountVerified)
		to := ""
		if userErr == nil && notificationEmail.Valid && notificationVerified == 1 {
			to = notificationEmail.String
		} else if userErr == nil && accountEmail.Valid && accountVerified == 1 {
			to = accountEmail.String
		}
		if userErr != nil && !errors.Is(userErr, sql.ErrNoRows) {
			if err := setBreachNotificationResult(ctx, serverDB, item.id, "failed", "delivery_failed"); err != nil {
				return err
			}
			continue
		}
		if strings.TrimSpace(to) == "" {
			if err := setBreachNotificationResult(ctx, serverDB, item.id, "failed", "no_deliverable_address"); err != nil {
				return err
			}
			continue
		}
		breach, breachErr := (&model.BreachModel{Store: serverDB}).Get(item.breachID)
		if breachErr != nil {
			if err := setBreachNotificationResult(ctx, serverDB, item.id, "failed", "breach_unavailable"); err != nil {
				return err
			}
			continue
		}
		if smtp == nil {
			if err := setBreachNotificationResult(ctx, serverDB, item.id, "failed", "email_unavailable"); err != nil {
				return err
			}
			continue
		}
		cfg := config.GetGlobalConfig()
		lang := "en"
		fqdn := ""
		appURL := breachNotificationOrigin()
		if parsed, parseErr := url.Parse(appURL); parseErr == nil {
			fqdn = parsed.Hostname()
		}
		if appURL == "" {
			log.Printf("WARN: skipped breach notification %d because no safe startup origin resolves", item.id)
			if err := setBreachNotificationResult(ctx, serverDB, item.id, "failed", "origin_unavailable"); err != nil {
				return err
			}
			continue
		}
		contactEmail := ""
		dpoContact := ""
		if cfg != nil {
			if configured := strings.TrimSpace(cfg.Server.I18n.DefaultLanguage); configured != "" {
				lang = configured
			}
			contactEmail = cfg.Server.Contact.ResolveContactEmail("security")
			if hasComplianceStandard(breach.Compliance, "gdpr") || hasComplianceStandard(breach.Compliance, "lgpd") {
				dpoContact = cfg.Server.Contact.ResolveDPOEmail()
			}
		}
		if appName == "" && cfg != nil {
			appName = strings.TrimSpace(cfg.Server.Branding.Title)
		}
		if appName == "" {
			appName = "Weather"
		}
		notice := breachRegulatoryNotice(breach.Compliance)
		subject, body, renderErr := RenderEmailTemplate("breach_notification", lang, map[string]any{
			"app_name": appName, "app_url": appURL, "fqdn": fqdn, "timestamp": time.Now().UTC().Format(time.RFC1123),
			"recipient_email": to, "recipient_username": username, "breach_id": breach.ID, "breach_summary": breach.Summary,
			"breach_date": breach.DiscoveredAt.UTC().Format(time.RFC1123), "breach_type": breach.Type,
			"affected_data": strings.Join(breach.AffectedData, ", "), "actions_taken": localizedBreachActions(lang, breach.Timeline),
			"notification_deadline": localizedBreachDeadline(lang, breach.DiscoveredAt, breach.NotifyDeadline),
			"recommended_actions":   localizedBreachRecommendedActions(lang), "contact_email": contactEmail,
			"contact_phone": "", "dpo_contact": dpoContact, "regulatory_notice": notice,
		})
		if renderErr != nil {
			if err := setBreachNotificationResult(ctx, serverDB, item.id, "failed", "template_error"); err != nil {
				return err
			}
			continue
		}
		if err := smtp.SendEmail(to, subject, body); err != nil {
			if err := setBreachNotificationResult(ctx, serverDB, item.id, "failed", "delivery_failed"); err != nil {
				return err
			}
			continue
		}
		if err := setBreachNotificationResult(ctx, serverDB, item.id, "sent", ""); err != nil {
			return err
		}
	}
	return nil
}

func breachNotificationOrigin() string {
	origin, ok := util.BuildStartupURL("")
	if !ok {
		return ""
	}
	return origin
}

func hasComplianceStandard(standards []string, standard string) bool {
	for _, item := range standards {
		if strings.EqualFold(strings.ReplaceAll(strings.TrimSpace(item), "-", "_"), strings.ReplaceAll(standard, "-", "_")) {
			return true
		}
	}
	return false
}

func breachNotificationText(lang, key, fallback string) string {
	instance := i18n.GetGlobalI18n()
	if instance == nil {
		return fallback
	}
	value := instance.T(lang, key)
	if value == key || strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func localizedBreachActions(lang string, timeline []model.BreachEvent) string {
	seen := make(map[model.BreachStatus]bool)
	for _, event := range timeline {
		if event.Action == "created" {
			continue
		}
		switch event.Status {
		case model.BreachInvestigating, model.BreachContained, model.BreachRemediated:
			seen[event.Status] = true
		}
	}
	lines := make([]string, 0, len(seen))
	for _, state := range []model.BreachStatus{model.BreachInvestigating, model.BreachContained, model.BreachRemediated} {
		if !seen[state] {
			continue
		}
		key, fallback := "", ""
		switch state {
		case model.BreachInvestigating:
			key, fallback = "email.breach_notification.action_investigating", "Investigation started."
		case model.BreachContained:
			key, fallback = "email.breach_notification.action_contained", "The incident was contained."
		case model.BreachRemediated:
			key, fallback = "email.breach_notification.action_remediated", "The incident's root cause was remediated."
		}
		lines = append(lines, breachNotificationText(lang, key, fallback))
	}
	if len(lines) == 0 {
		return breachNotificationText(lang, "email.breach_notification.action_none", "We are looking into this incident.")
	}
	for index := range lines {
		lines[index] = "- " + lines[index]
	}
	return strings.Join(lines, "\n")
}

func localizedBreachDeadline(lang string, discoveredAt, deadline time.Time) string {
	total := deadline.Sub(discoveredAt)
	if total <= 0 {
		if time.Now().UTC().After(deadline) {
			return breachNotificationText(lang, "email.breach_notification.deadline_late_immediate", "This notice was sent after the immediate deadline.")
		}
		return breachNotificationText(lang, "email.breach_notification.deadline_immediate", "This notice must be sent immediately.")
	}
	hours := int(math.Ceil(total.Hours()))
	if time.Now().UTC().After(deadline) {
		text := breachNotificationText(lang, "email.breach_notification.deadline_late", "This notice was sent after the {hours}-hour deadline.")
		return strings.ReplaceAll(text, "{hours}", fmt.Sprint(hours))
	}
	remaining := time.Until(deadline)
	remainingHours := int(math.Ceil(remaining.Hours()))
	text := breachNotificationText(lang, "email.breach_notification.deadline_within", "Please send this notice within {hours} hours.")
	return strings.ReplaceAll(text, "{hours}", fmt.Sprint(remainingHours))
}

func localizedBreachRecommendedActions(lang string) string {
	return breachNotificationText(lang, "email.breach_notification.recommended_actions", "Review your account activity and contact security support if anything looks unfamiliar.")
}

func breachRegulatoryNotice(standards []string) string {
	notices := []struct {
		standard string
		text     string
	}{
		{"gdpr", "This notification is provided in accordance with Article 34 of the General Data Protection Regulation (GDPR). You have the right to lodge a complaint with your local data protection authority."},
		{"hipaa", "This notification is provided in accordance with the HIPAA Breach Notification Rule (45 CFR §§ 164.400-414). For questions about your health information rights, contact the HHS Office for Civil Rights."},
		{"ccpa", "Under the California Consumer Privacy Act, you have the right to know what personal information was collected and to request deletion. Visit our privacy page for more information."},
		{"lgpd", "Esta notificação é fornecida de acordo com a Lei Geral de Proteção de Dados (LGPD). Você tem o direito de apresentar reclamação à ANPD (Autoridade Nacional de Proteção de Dados)."},
		{"pipeda", "This notification is provided in accordance with Canada's Personal Information Protection and Electronic Documents Act (PIPEDA). You may contact the Office of the Privacy Commissioner of Canada."},
		{"appi", "This notification is provided in accordance with Japan's Act on the Protection of Personal Information. You may contact the Personal Information Protection Commission."},
		{"pdpa", "This notification is provided in accordance with Singapore's Personal Data Protection Act. You may contact the Personal Data Protection Commission."},
	}
	result := make([]string, 0, len(notices))
	for _, item := range notices {
		if hasComplianceStandard(standards, item.standard) {
			result = append(result, item.text)
		}
	}
	return strings.Join(result, "\n\n")
}

func snapshotBreachRecipients(ctx context.Context, usersDB, serverDB *database.Store) error {
	rows, err := serverDB.QueryContext(ctx, `SELECT breach_id,status,last_user_id,max_user_id FROM breach_notification_jobs WHERE status IN ('queued','snapshotting') ORDER BY queued_at LIMIT 10`)
	if err != nil {
		return err
	}
	type job struct {
		breachID, status string
		lastID, maxID    int64
	}
	jobs := []job{}
	for rows.Next() {
		var item job
		if err := rows.Scan(&item.breachID, &item.status, &item.lastID, &item.maxID); err != nil {
			_ = rows.Close()
			return err
		}
		jobs = append(jobs, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	for _, item := range jobs {
		if item.status == "queued" {
			var maxID sql.NullInt64
			if err := usersDB.QueryRowContext(ctx, `SELECT MAX(id) FROM users`).Scan(&maxID); err != nil {
				return err
			}
			if !maxID.Valid {
				maxID.Int64 = 0
			}
			result, err := serverDB.ExecContext(ctx, `UPDATE breach_notification_jobs SET status='snapshotting',max_user_id=? WHERE breach_id=? AND status='queued'`, maxID.Int64, item.breachID)
			if err != nil {
				return err
			}
			affected, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if affected == 0 {
				continue
			}
			item.maxID = maxID.Int64
		}
		userRows, err := usersDB.QueryContext(ctx, `SELECT id FROM users WHERE id>? AND id<=? AND is_active=1 AND is_banned=0 AND account_status='active' AND ((notification_email<>'' AND notification_email_verified=1) OR (email<>'' AND email_verified=1)) ORDER BY id LIMIT 500`, item.lastID, item.maxID)
		if err != nil {
			return err
		}
		ids := make([]int64, 0, 500)
		for userRows.Next() {
			var id int64
			if err := userRows.Scan(&id); err != nil {
				_ = userRows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := userRows.Err(); err != nil {
			_ = userRows.Close()
			return err
		}
		_ = userRows.Close()
		if len(ids) == 0 {
			result, err := serverDB.ExecContext(ctx, `UPDATE breach_notification_jobs SET status='complete',completed_at=? WHERE breach_id=? AND status='snapshotting'`, time.Now().UTC().Format(time.RFC3339Nano), item.breachID)
			if err != nil {
				return err
			}
			affected, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if affected == 1 {
				var count int
				_ = serverDB.QueryRowContext(ctx, `SELECT recipient_count FROM breach_notification_jobs WHERE breach_id=?`, item.breachID).Scan(&count)
				writeBreachSnapshotAudit(ctx, serverDB, item.breachID, count)
			}
			continue
		}
		queuedAt := time.Now().UTC().Format(time.RFC3339Nano)
		err = serverDB.Write(ctx, func(tx *sql.Tx) error {
			var state string
			if err := tx.QueryRowContext(ctx, `SELECT status FROM breach_notification_jobs WHERE breach_id=?`, item.breachID).Scan(&state); err != nil {
				return err
			}
			if state != "snapshotting" {
				return nil
			}
			var cursor int64
			if err := tx.QueryRowContext(ctx, `SELECT last_user_id FROM breach_notification_jobs WHERE breach_id=?`, item.breachID).Scan(&cursor); err != nil {
				return err
			}
			inserted := 0
			for _, userID := range ids {
				if userID <= cursor {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO breach_notifications (breach_id,user_id,status,queued_at) VALUES (?,?,'queued',?)`, item.breachID, userID, queuedAt); err != nil {
					return err
				}
				cursor = userID
				inserted++
			}
			_, err := tx.ExecContext(ctx, `UPDATE breach_notification_jobs SET last_user_id=?,recipient_count=recipient_count+? WHERE breach_id=? AND status='snapshotting'`, cursor, inserted, item.breachID)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func setBreachNotificationResult(ctx context.Context, db *database.Store, id int64, status, code string) error {
	var sent any
	if status == "sent" {
		sent = time.Now().UTC().Format(time.RFC3339Nano)
	}
	_, err := db.ExecContext(ctx, `UPDATE breach_notifications SET status=?,sent_at=?,claimed_at=NULL,error=? WHERE id=? AND status='sending'`, status, sent, code, id)
	return err
}

func writeBreachSnapshotAudit(ctx context.Context, db *database.Store, breachID string, queued int) {
	counts := map[string]int{"queued": queued, "sent": 0, "failed": 0}
	rows, err := db.QueryContext(ctx, `SELECT status,COUNT(*) FROM breach_notifications WHERE breach_id=? GROUP BY status`, breachID)
	if err == nil {
		for rows.Next() {
			var status string
			var count int
			if rows.Scan(&status, &count) == nil {
				if _, ok := counts[status]; ok {
					counts[status] = count
				}
			}
		}
		_ = rows.Close()
	}
	details, err := json.Marshal(map[string]interface{}{"breach_id": breachID, "snapshot_size": queued, "notifications": counts})
	if err != nil {
		return
	}
	now := time.Now().UTC()
	id, err := ulid.New(ulid.Timestamp(now), rand.Reader)
	if err != nil {
		return
	}
	_, err = database.ExecContext(ctx, db, database.TimeoutWrite, `INSERT INTO audit_log (ulid,timestamp,actor_type,actor_id,action,resource_type,resource_id,source,status,details) VALUES (?,?,?,?,?,?,?,?,?,?)`, id.String(), dbtime.FormatSQLTimestamp(now), "system", "", "compliance.breach_notifications_snapshot", "compliance", breachID, "scheduler", "success", string(details))
	if err != nil {
		util.LogError("compliance notification snapshot audit failed: %v", err)
	}
}
