package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

type AutomatedBreachInput struct {
	Trigger            string
	ActorType          string
	Severity           string
	Type               string
	Summary            string
	Description        string
	SourceIP           string
	AffectedData       []string
	AffectedCount      int
	AffectedScope      string
	AutoActions        string
	SuppressAdminAlert bool
}

// RecordAutomatedBreach writes the breach and its administrator alerts before
// returning to the detector that observed the event.
func RecordAutomatedBreach(ctx context.Context, usersDB, serverDB *database.Store, input AutomatedBreachInput) (*model.Breach, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if usersDB == nil || serverDB == nil {
		return nil, fmt.Errorf("compliance databases unavailable")
	}
	if !validBreachTrigger(input.Trigger) {
		return nil, fmt.Errorf("unsupported breach trigger")
	}
	if input.Trigger == "config_tampering" {
		return nil, nil
	}
	if input.Severity != "critical" && input.Severity != "high" && input.Severity != "medium" && input.Severity != "low" {
		return nil, fmt.Errorf("invalid breach severity")
	}
	if strings.TrimSpace(input.Summary) == "" {
		return nil, fmt.Errorf("breach summary required")
	}
	if input.Type == "" {
		input.Type = input.Trigger
	}
	if input.AffectedData == nil {
		input.AffectedData = []string{}
	}
	if input.AffectedScope == "" {
		input.AffectedScope = "system-wide"
	}
	now := time.Now().UTC()
	standards := []string{}
	if cfg := config.GetGlobalConfig(); cfg != nil {
		for _, item := range []struct {
			id      string
			enabled bool
		}{
			{"gdpr", cfg.Server.Compliance.GDPR}, {"ccpa", cfg.Server.Compliance.CCPA}, {"hipaa", cfg.Server.Compliance.HIPAA}, {"soc2", cfg.Server.Compliance.SOC2}, {"pci_dss", cfg.Server.Compliance.PCIDSS}, {"iso27001", cfg.Server.Compliance.ISO27001}, {"fedramp", cfg.Server.Compliance.FedRAMP}, {"lgpd", cfg.Server.Compliance.LGPD}, {"pipeda", cfg.Server.Compliance.PIPEDA}, {"appi", cfg.Server.Compliance.APPI}, {"pdpa", cfg.Server.Compliance.PDPA},
		} {
			if item.enabled {
				standards = append(standards, item.id)
			}
		}
	}
	breach := &model.Breach{Status: model.BreachDetected, Severity: input.Severity, Type: input.Type, Summary: strings.TrimSpace(input.Summary), Description: strings.TrimSpace(input.Description), OccurredAt: now, DiscoveredAt: now, DetectedBy: "system", DetectionMethod: "automated", AffectedData: input.AffectedData, AffectedCount: input.AffectedCount, Compliance: standards, NotifyDeadline: computeBreachDeadline(now, input.Severity, standards)}
	if err := (&model.BreachModel{Store: serverDB}).Create(breach); err != nil {
		return nil, err
	}
	if err := logDetectedBreach(ctx, serverDB, breach, input); err != nil {
		return breach, err
	}
	if !input.SuppressAdminAlert {
		if err := queueDetectedBreachAdminAlerts(ctx, usersDB, serverDB, breach, input); err != nil {
			util.LogError("breach admin alert delivery failed: %v", err)
		}
	}
	return breach, nil
}

// RecordLoginFailure counts a failed credential check without retaining the
// submitted identifier. Thresholds are keyed by the trusted client IP.
func RecordLoginFailure(ctx context.Context, usersDB, serverDB *database.Store, ip, identifier string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if usersDB == nil || serverDB == nil || strings.TrimSpace(ip) == "" || strings.TrimSpace(identifier) == "" {
		return nil
	}
	cfg := config.GetGlobalConfig()
	detection := config.DefaultBreachDetectionConfig()
	if cfg != nil {
		detection = cfg.Server.Security.BreachDetection
	}
	if detection.BruteForce.Attempts <= 0 {
		detection.BruteForce.Attempts = 10
	}
	bruteWindow, err := time.ParseDuration(detection.BruteForce.Window)
	if err != nil || bruteWindow <= 0 {
		bruteWindow = 5 * time.Minute
	}
	if detection.CredentialStuffing.Attempts <= 0 {
		detection.CredentialStuffing.Attempts = 50
	}
	stuffWindow, err := time.ParseDuration(detection.CredentialStuffing.Window)
	if err != nil || stuffWindow <= 0 {
		stuffWindow = 10 * time.Minute
	}
	key := []byte("wthr")
	if cfg != nil && cfg.Server.Security.EncryptionKey != "" {
		key = []byte(cfg.Server.Security.EncryptionKey)
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(strings.ToLower(strings.TrimSpace(identifier))))
	fingerprint := hex.EncodeToString(mac.Sum(nil))
	now := time.Now().UTC()
	stamp := now.Format(time.RFC3339Nano)
	if _, err := serverDB.ExecContext(ctx, `DELETE FROM security_login_attempts WHERE occurred_at<?`, now.Add(-24*time.Hour).Format(time.RFC3339Nano)); err != nil {
		return err
	}
	if _, err := serverDB.ExecContext(ctx, `INSERT INTO security_login_attempts (ip_address,account_fingerprint,occurred_at) VALUES (?,?,?)`, ip, fingerprint, stamp); err != nil {
		return err
	}
	var bruteCount, stuffCount, distinctAccounts int
	if err := serverDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM security_login_attempts WHERE ip_address=? AND occurred_at>=?`, ip, now.Add(-bruteWindow).Format(time.RFC3339Nano)).Scan(&bruteCount); err != nil {
		return err
	}
	if err := serverDB.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(DISTINCT account_fingerprint) FROM security_login_attempts WHERE occurred_at>=?`, now.Add(-stuffWindow).Format(time.RFC3339Nano)).Scan(&stuffCount, &distinctAccounts); err != nil {
		return err
	}
	if stuffCount >= detection.CredentialStuffing.Attempts && distinctAccounts > 1 {
		if err := recordLoginThreatOnce(ctx, usersDB, serverDB, ip, "credential_stuffing", "high", stuffWindow); err != nil {
			return err
		}
	}
	if bruteCount >= detection.BruteForce.Attempts {
		if err := recordLoginThreatOnce(ctx, usersDB, serverDB, ip, "brute_force", "medium", bruteWindow); err != nil {
			return err
		}
	}
	return nil
}

func RecordMassExportRequest(ctx context.Context, usersDB, serverDB *database.Store, userID int64, ip string) error {
	if usersDB == nil || serverDB == nil || userID <= 0 {
		return nil
	}
	cfg := config.GetGlobalConfig()
	detection := config.DefaultBreachDetectionConfig()
	if cfg != nil {
		detection = cfg.Server.Security.BreachDetection
	}
	if detection.MassExport.Threshold <= 0 {
		detection.MassExport.Threshold = 10
	}
	window, err := time.ParseDuration(detection.MassExport.Window)
	if err != nil || window <= 0 {
		window = time.Hour
	}
	var count int
	if err := usersDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM privacy_data_requests WHERE user_id=? AND kind='export' AND queued_at>=?`, userID, time.Now().UTC().Add(-window).Format(time.RFC3339Nano)).Scan(&count); err != nil {
		return err
	}
	if count < detection.MassExport.Threshold {
		return nil
	}
	var existing int
	err = serverDB.QueryRowContext(ctx, `SELECT 1 FROM compliance_breaches WHERE type='mass_export' AND detection_method='automated' AND discovered_at>=? LIMIT 1`, time.Now().UTC().Add(-window).Format(time.RFC3339Nano)).Scan(&existing)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = RecordAutomatedBreach(ctx, usersDB, serverDB, AutomatedBreachInput{Trigger: "mass_export", Severity: "high", Type: "mass_export", Summary: "Unusually frequent personal data exports detected", Description: "A single account exceeded the configured personal data export request threshold. The account identity is not included in this incident.", SourceIP: ip, AffectedData: []string{"personal_data"}, AffectedCount: 1, AffectedScope: "single user", AutoActions: "Export requests queued for administrator review; no request was blocked."})
	return err
}

func RecordAPIAbuse(ctx context.Context, usersDB, serverDB *database.Store, tokenHash, ip, path string, limit, multiplier int) error {
	if usersDB == nil || serverDB == nil || tokenHash == "" || limit <= 0 || multiplier <= 0 {
		return nil
	}
	var existing int
	err := serverDB.QueryRowContext(ctx, `SELECT 1 FROM compliance_breaches WHERE type='api_abuse' AND detection_method='automated' AND discovered_at>=? AND affected_data LIKE ? LIMIT 1`, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano), "%api_token_hash:"+tokenHash+"%").Scan(&existing)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = RecordAutomatedBreach(ctx, usersDB, serverDB, AutomatedBreachInput{Trigger: "api_abuse", Severity: "medium", Type: "api_abuse", Summary: "API request rate exceeded the configured abuse threshold", Description: fmt.Sprintf("An API token exceeded %d times its endpoint-class limit within 60 seconds. The token is throttled for 15 minutes.", multiplier), SourceIP: ip, AffectedData: []string{"api_token_hash:" + tokenHash}, AffectedScope: "API token", AutoActions: "Requests using the token were throttled for 15 minutes."})
	return err
}

func RecordAnonymousAdminAction(ctx context.Context, usersDB, serverDB *database.Store, ip string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if usersDB == nil || serverDB == nil {
		return errors.New("compliance databases unavailable")
	}
	var existing string
	err := serverDB.QueryRowContext(ctx, `SELECT id FROM compliance_breaches WHERE type='anonymous_admin_attempt' AND detection_method='automated' AND discovered_at>=? LIMIT 1`, time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)).Scan(&existing)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = RecordAutomatedBreach(ctx, usersDB, serverDB, AutomatedBreachInput{Trigger: "privilege_escalation", ActorType: "anonymous", Severity: "critical", Type: "anonymous_admin_attempt", Summary: "An unauthenticated request attempted to access an administrator action", Description: "An administrator-only route rejected a request without a valid administrator session or token. No account identity or submitted credentials were retained.", SourceIP: ip, AffectedData: []string{}, AffectedCount: 0, AffectedScope: "unauthenticated request", AutoActions: "Request rejected; no authenticated session was available to invalidate."})
	return err
}

func RecordFileAccessAnomaly(ctx context.Context, usersDB, serverDB *database.Store, ip string) error {
	if usersDB == nil || serverDB == nil {
		return nil
	}
	var existing int
	err := serverDB.QueryRowContext(ctx, `SELECT 1 FROM compliance_breaches WHERE type='file_access_anomaly' AND detection_method='automated' AND discovered_at>=? LIMIT 1`, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)).Scan(&existing)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	autoAction := "Unauthorized file request rejected."
	if cfg := config.GetGlobalConfig(); cfg == nil || cfg.Server.Security.BreachDetection.AutoBlockIP {
		duration := "1h"
		if cfg != nil && cfg.Server.Security.BreachDetection.BruteForce.BlockDuration != "" {
			duration = cfg.Server.Security.BreachDetection.BruteForce.BlockDuration
		}
		if err := autoBlockLoginIP(ctx, serverDB, ip, duration); err != nil {
			return err
		}
		autoAction = "Unauthorized file request rejected and source IP temporarily blocked."
	}
	_, err = RecordAutomatedBreach(ctx, usersDB, serverDB, AutomatedBreachInput{Trigger: "file_access_anomaly", Severity: "critical", Type: "file_access_anomaly", Summary: "An export file was requested without an authorized request", Description: "A request attempted to access a data export that does not belong to the authenticated account or does not exist. No file contents were disclosed.", SourceIP: ip, AffectedData: []string{"personal_data"}, AffectedCount: 0, AffectedScope: "single request", AutoActions: autoAction})
	return err
}

func CheckSessionAnomaly(ctx context.Context, usersDB, serverDB *database.Store, session *model.Session, currentIP string) (bool, error) {
	if session == nil || session.ID == "" || currentIP == "" || usersDB == nil || serverDB == nil {
		return false, nil
	}
	var priorIP sql.NullString
	err := usersDB.QueryRowContext(ctx, `SELECT ip_address FROM user_sessions WHERE token_hash=?`, model.HashAPIToken(session.ID)).Scan(&priorIP)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !priorIP.Valid || strings.TrimSpace(priorIP.String) == "" {
		_, err = usersDB.ExecContext(ctx, `UPDATE user_sessions SET ip_address=? WHERE token_hash=?`, currentIP, model.HashAPIToken(session.ID))
		return false, err
	}
	if priorIP.String == currentIP {
		return false, nil
	}
	var existing string
	lookupErr := serverDB.QueryRowContext(ctx, `SELECT id FROM compliance_breaches WHERE type='session_anomaly' AND detection_method='automated' AND discovered_at>=? LIMIT 1`, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)).Scan(&existing)
	if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
		return true, lookupErr
	}
	if errors.Is(lookupErr, sql.ErrNoRows) {
		_, err = RecordAutomatedBreach(ctx, usersDB, serverDB, AutomatedBreachInput{Trigger: "session_anomaly", Severity: "high", Type: "session_anomaly", Summary: "An authenticated session was used from a different network address", Description: "The same active session was presented from a different trusted client address. The account identity is not included in this incident.", SourceIP: currentIP, AffectedData: []string{}, AffectedCount: 1, AffectedScope: "single session", AutoActions: "Current session invalidated when automatic session invalidation is enabled."})
	}
	if err != nil {
		return true, err
	}
	if cfg := config.GetGlobalConfig(); cfg == nil || cfg.Server.Security.BreachDetection.AutoAlertUser {
		_, _ = (&model.UserNotificationModel{Store: usersDB}).CreateUserNotification(session.UserID, model.NotificationTypeSecurity, model.NotificationDisplayBanner, "Unusual account access detected", "A signed-in session was used from a different network. Sign in again and review your account security.", nil)
	}
	if cfg := config.GetGlobalConfig(); cfg == nil || cfg.Server.Security.BreachDetection.AutoInvalidateSessions {
		_ = (&model.SessionModel{Store: usersDB}).DeleteSession(session.ID)
	}
	_, err = usersDB.ExecContext(ctx, `UPDATE user_sessions SET ip_address=? WHERE token_hash=?`, currentIP, model.HashAPIToken(session.ID))
	return true, err
}

func CheckUnusualCountryAccess(ctx context.Context, usersDB, serverDB *database.Store, userID int64, country, sourceIP string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	country = strings.ToUpper(strings.TrimSpace(country))
	if userID <= 0 || len(country) != 2 || usersDB == nil || serverDB == nil {
		return false, nil
	}
	var previous string
	err := usersDB.QueryRowContext(ctx, `SELECT country FROM user_security_locations WHERE user_id=?`, userID).Scan(&previous)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = usersDB.ExecContext(ctx, `INSERT INTO user_security_locations (user_id,country) VALUES (?,?)`, userID, country)
		return false, err
	}
	if err != nil {
		return false, err
	}
	if strings.EqualFold(previous, country) {
		return false, nil
	}
	cfg := config.GetGlobalConfig()
	alertUser := cfg == nil || cfg.Server.Security.BreachDetection.UnusualAccess.NewCountryAlert
	_, err = RecordAutomatedBreach(ctx, usersDB, serverDB, AutomatedBreachInput{Trigger: "unusual_access", Severity: "medium", Type: "New-country sensitive access", Summary: "A sensitive account action was requested from a new country", Description: "A personal-data request came from a country not previously recorded for this account. The account identity and action details are not included.", SourceIP: sourceIP, AffectedData: []string{}, AffectedScope: "single account", AutoActions: "Fresh password and enrolled second-factor verification is required by the sensitive data request flow.", SuppressAdminAlert: true})
	if err != nil {
		return true, err
	}
	if _, err = usersDB.ExecContext(ctx, `UPDATE user_security_locations SET country=? WHERE user_id=?`, country, userID); err != nil {
		return true, err
	}
	if alertUser {
		_, _ = (&model.UserNotificationModel{Store: usersDB}).CreateUserNotification(int(userID), model.NotificationTypeSecurity, model.NotificationDisplayBanner, "New-country account activity", "A sensitive account action was requested from a new country. Review your account security.", nil)
	}
	return true, nil
}

func recordLoginThreatOnce(ctx context.Context, usersDB, serverDB *database.Store, ip, trigger, severity string, window time.Duration) error {
	var existing int
	err := serverDB.QueryRowContext(ctx, `SELECT 1 FROM compliance_breaches WHERE type=? AND detection_method='automated' AND discovered_at>=? LIMIT 1`, trigger, time.Now().UTC().Add(-window).Format(time.RFC3339Nano)).Scan(&existing)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	autoAction := "Authentication traffic remains subject to the configured login rate limits."
	if trigger == "brute_force" {
		autoAction = "No automatic action was taken."
		blockIP, blockDuration := true, "1h"
		if cfg := config.GetGlobalConfig(); cfg != nil {
			blockIP = cfg.Server.Security.BreachDetection.AutoBlockIP
			if cfg.Server.Security.BreachDetection.BruteForce.BlockDuration != "" {
				blockDuration = cfg.Server.Security.BreachDetection.BruteForce.BlockDuration
			}
		}
		if blockIP {
			if err := autoBlockLoginIP(ctx, serverDB, ip, blockDuration); err != nil {
				return err
			}
			autoAction = "Source IP temporarily blocked for repeated authentication failures."
		}
	}
	breach, err := RecordAutomatedBreach(ctx, usersDB, serverDB, AutomatedBreachInput{Trigger: trigger, Severity: severity, Type: trigger, Summary: "Repeated authentication failures detected", Description: "Automated detection observed repeated failed credential checks. Submitted account identifiers are not included.", SourceIP: ip, AffectedData: []string{}, AffectedScope: "source IP", AutoActions: autoAction})
	if err != nil {
		return err
	}
	_ = breach
	return nil
}

func autoBlockLoginIP(ctx context.Context, db *database.Store, ip, duration string) error {
	address, err := netip.ParseAddr(ip)
	if err != nil || !address.IsValid() {
		return nil
	}
	if !address.IsGlobalUnicast() || address.IsLoopback() || address.IsPrivate() || address.IsLinkLocalUnicast() {
		return nil
	}
	d, err := time.ParseDuration(duration)
	if err != nil || d <= 0 {
		d = time.Hour
	}
	now := time.Now().UTC()
	expires := now.Add(d).Format(time.RFC3339Nano)
	return db.Write(ctx, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM server_blocklists WHERE type='ip' AND value=?`, address.String()).Scan(&id)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE server_blocklists SET reason=?,source='automated',expires_at=?,block_type='temporary',offense_count=offense_count+1,auto_blocked=1,blocked_by='security_detector' WHERE id=?`, "Repeated failed login attempts", expires, id)
			return err
		}
		if err != sql.ErrNoRows {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO server_blocklists (type,value,reason,source,added_by,expires_at,block_type,offense_count,auto_blocked,blocked_by) VALUES ('ip',?,?,'automated','security_detector',?,'temporary',1,1,'security_detector')`, address.String(), "Repeated failed login attempts", expires)
		return err
	})
}

func validBreachTrigger(trigger string) bool {
	switch trigger {
	case "brute_force", "credential_stuffing", "unusual_access", "mass_export", "privilege_escalation", "api_abuse", "session_anomaly", "database_anomaly", "file_access_anomaly", "config_tampering":
		return true
	default:
		return false
	}
}

func logDetectedBreach(ctx context.Context, db *database.Store, breach *model.Breach, input AutomatedBreachInput) error {
	actorType := input.ActorType
	if actorType == "" {
		actorType = "system"
	}
	var actorID interface{}
	details := fmt.Sprintf(`{"breach_id":%q,"trigger":%q,"severity":%q,"detection_method":"automated"}`, breach.ID, input.Trigger, breach.Severity)
	for _, action := range []string{"compliance.breach_reported", "security.breach_detected"} {
		if _, err := database.ExecContext(ctx, db, database.TimeoutWrite, `INSERT INTO audit_log (ulid,timestamp,actor_type,actor_id,action,resource_type,resource_id,ip_address,source,status,details) VALUES (?,?,?,?,?,?,?,?,?,?,?)`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now().UTC()), actorType, actorID, action, "compliance", breach.ID, input.SourceIP, "detector", "success", details); err != nil {
			return err
		}
	}
	autoAction := strings.TrimSpace(input.AutoActions)
	if autoAction != "" && autoAction != "No automatic action was taken." {
		actionDetails := fmt.Sprintf(`{"breach_id":%q,"action":%q,"reason":%q}`, breach.ID, autoAction, breach.Type)
		if _, err := database.ExecContext(ctx, db, database.TimeoutWrite, `INSERT INTO audit_log (ulid,timestamp,actor_type,actor_id,action,resource_type,resource_id,ip_address,source,status,details) VALUES (?,?,?,?,?,?,?,?,?,?,?)`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now().UTC()), "system", nil, "security.breach_auto_action", "compliance", breach.ID, input.SourceIP, "detector", "success", actionDetails); err != nil {
			return err
		}
		if strings.Contains(strings.ToLower(autoAction), "blocked") {
			blockedDetails := fmt.Sprintf(`{"trigger":%q,"source_ip":%q,"target":%q}`, input.Trigger, input.SourceIP, "source IP")
			if _, err := database.ExecContext(ctx, db, database.TimeoutWrite, `INSERT INTO audit_log (ulid,timestamp,actor_type,actor_id,action,resource_type,resource_id,ip_address,source,status,details) VALUES (?,?,?,?,?,?,?,?,?,?,?)`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now().UTC()), "system", nil, "security.threat_blocked", "security", input.Trigger, input.SourceIP, "detector", "success", blockedDetails); err != nil {
				return err
			}
		}
	}
	return nil
}

func NotifyBreachAdmins(ctx context.Context, usersDB, serverDB *database.Store, breach *model.Breach, input AutomatedBreachInput) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return queueDetectedBreachAdminAlerts(ctx, usersDB, serverDB, breach, input)
}

func computeBreachDeadline(discovered time.Time, severity string, standards []string) time.Time {
	deadlines := map[string]time.Duration{"critical": 0, "high": 24 * time.Hour, "medium": 72 * time.Hour, "low": 7 * 24 * time.Hour}
	limit := deadlines[severity]
	if limit == 0 {
		return discovered
	}
	for _, standard := range standards {
		var d time.Duration
		switch standard {
		case "gdpr", "pdpa":
			d = 72 * time.Hour
		case "hipaa":
			d = 60 * 24 * time.Hour
		}
		if d > 0 && d < limit {
			limit = d
		}
	}
	return discovered.Add(limit)
}

func queueDetectedBreachAdminAlerts(ctx context.Context, usersDB, serverDB *database.Store, breach *model.Breach, input AutomatedBreachInput) error {
	if input.Trigger != "manual" && input.Trigger != "external" {
		if cfg := config.GetGlobalConfig(); cfg != nil && !cfg.Server.Security.BreachDetection.AutoAlertAdmin {
			return nil
		}
	}
	admins, err := (&model.AdminModel{Store: usersDB}).GetAll()
	if err != nil {
		return err
	}
	notifications := &model.AdminNotificationModel{Store: usersDB}
	cfg := config.GetGlobalConfig()
	adminPath := "/server/administration"
	appName := util.ProjectName
	fqdn := ""
	appURL := breachNotificationOrigin()
	if parsed, parseErr := url.Parse(appURL); parseErr == nil {
		fqdn = parsed.Hostname()
	}
	if cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
	}
	adminURL := util.OriginRelativePath(cfg, adminPath)
	for _, admin := range admins {
		if !admin.IsActive {
			continue
		}
		_, err = notifications.CreateAdminNotification(int(admin.ID), model.NotificationTypeSecurity, model.NotificationDisplayBanner, "Security incident detected", fmt.Sprintf("%s: %s (incident %s)", strings.ToUpper(breach.Severity), breach.Type, breach.ID), &model.NotificationAction{Label: "Review incident", URL: util.OriginRelativePath(cfg, adminURL+"/compliance/breaches/"+breach.ID)})
		if err != nil {
			return err
		}
	}
	if cfg == nil {
		return nil
	}
	smtp := SharedSMTPService(serverDB)
	if !smtp.IsEnabled() {
		return nil
	}
	if appURL == "" {
		log.Printf("WARN: skipped breach alert email because no safe startup origin resolves")
		return nil
	}
	standards := strings.Join(breach.Compliance, ", ")
	if standards == "" {
		standards = "None enabled"
	}
	detectionMethod := breach.DetectionMethod
	emailAdminURL := strings.TrimRight(appURL, "/") + "/server/" + cfg.GetAdminPath()
	data := map[string]any{"app_name": appName, "app_url": appURL, "fqdn": fqdn, "timestamp": breach.DiscoveredAt.Format(time.RFC3339), "breach_id": breach.ID, "severity": strings.ToUpper(breach.Severity), "breach_type": breach.Type, "detection_method": detectionMethod, "breach_summary": breach.Summary, "trigger": input.Trigger, "source_ip": input.SourceIP, "affected_scope": input.AffectedScope, "affected_users": breach.AffectedCount, "affected_data": strings.Join(breach.AffectedData, ", "), "auto_actions": input.AutoActions, "compliance_requirements": standards, "notify_deadline": breach.NotifyDeadline.Format(time.RFC3339), "admin_url": emailAdminURL}
	subject, body, err := RenderEmailTemplate("breach_admin_alert", "en", data)
	if err != nil {
		return err
	}
	for _, admin := range admins {
		if !admin.IsActive || strings.TrimSpace(admin.Email) == "" {
			continue
		}
		if err := smtp.SendEmail(admin.Email, subject, body); err != nil {
			return fmt.Errorf("breach alert delivery failed")
		}
	}
	return nil
}
