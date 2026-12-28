package handler

type privacyOwnershipRegistration struct {
	Database          string
	Table             string
	OwnerColumn       string
	OwnerTypeColumn   string
	OwnerType         string
	OwnerRelation     string
	Exportable        bool
	ExportExclusion   string
	DeletionOperation string
}

// privacyOwnershipRegistry is the single owner inventory used by export and
// deletion. Excluded records stay registered so credential and operational
// rows cannot silently fall outside account cleanup.
var privacyOwnershipRegistry = []privacyOwnershipRegistration{
	{Database: "users", Table: "user_sessions", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_security_locations", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_invites", OwnerColumn: "invited_by", Exportable: false, ExportExclusion: "invite credentials and invitations are not account export data", DeletionOperation: "clear_owner"},
	{Database: "users", Table: "user_invites", OwnerColumn: "used_by", Exportable: false, ExportExclusion: "invite credentials and invitations are not account export data", DeletionOperation: "clear_owner"},
	{Database: "users", Table: "user_saved_locations", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_weather_alerts", OwnerColumn: "location_id", OwnerRelation: "user_saved_locations.id", Exportable: true, DeletionOperation: "delete_by_saved_location"},
	{Database: "users", Table: "user_weather_alert_history", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_notifications", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_notification_preferences", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_notification_channel_preferences", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "notification_subscriptions", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "recovery_keys", OwnerColumn: "user_id", OwnerTypeColumn: "user_type", OwnerType: "user", ExportExclusion: "recovery-key hashes are credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "recovery_acknowledgements", OwnerColumn: "user_id", OwnerTypeColumn: "user_type", OwnerType: "user", ExportExclusion: "recovery acknowledgements are credential state", DeletionOperation: "delete"},
	{Database: "users", Table: "tokens", OwnerColumn: "owner_id", OwnerTypeColumn: "owner_type", OwnerType: "user", ExportExclusion: "API tokens are credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "partial_sessions", OwnerColumn: "owner_id", OwnerTypeColumn: "owner_type", OwnerType: "user", ExportExclusion: "partial sessions are credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "user_preferences", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_consents", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "totp_secrets", OwnerColumn: "user_id", OwnerTypeColumn: "user_type", OwnerType: "user", ExportExclusion: "TOTP secrets are credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "passkeys", OwnerColumn: "user_id", OwnerTypeColumn: "user_type", OwnerType: "user", ExportExclusion: "passkey credential material is excluded", DeletionOperation: "delete"},
	{Database: "users", Table: "webauthn_users", OwnerColumn: "user_id", OwnerTypeColumn: "user_type", OwnerType: "user", ExportExclusion: "stable WebAuthn user handles are credential metadata", DeletionOperation: "delete"},
	{Database: "users", Table: "passkey_public_ids", OwnerColumn: "passkey_id", OwnerRelation: "passkeys.id", OwnerTypeColumn: "passkeys.user_type", OwnerType: "user", ExportExclusion: "passkey credential identifiers are excluded", DeletionOperation: "delete_by_passkey"},
	{Database: "users", Table: "user_oidc_mappings", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_ldap_mappings", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_saml_mappings", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_saml_sessions", OwnerColumn: "session_id", OwnerRelation: "user_sessions.id", ExportExclusion: "SAML session state is credential metadata", DeletionOperation: "delete_by_user_session"},
	{Database: "users", Table: "email_verifications", OwnerColumn: "user_id", OwnerTypeColumn: "user_type", OwnerType: "user", ExportExclusion: "verification token hashes are credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "user_activations", OwnerColumn: "user_id", ExportExclusion: "activation token hashes are credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "password_resets", OwnerColumn: "user_id", ExportExclusion: "password-reset token hashes are credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "login_failures", OwnerColumn: "account_id", OwnerTypeColumn: "account_kind", OwnerType: "user", ExportExclusion: "login failure history is security metadata", DeletionOperation: "delete"},
	{Database: "users", Table: "account_locks", OwnerColumn: "account_id", OwnerTypeColumn: "account_kind", OwnerType: "user", ExportExclusion: "account lock state is security metadata", DeletionOperation: "delete"},
	{Database: "users", Table: "user_activity_log", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_activity", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_activity_daily", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "user_api_daily_counts", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "delete"},
	{Database: "users", Table: "privacy_data_requests", OwnerColumn: "user_id", ExportExclusion: "request metadata is not account export content", DeletionOperation: "preserve_request"},
	{Database: "users", Table: "privacy_subjects", OwnerColumn: "user_id", ExportExclusion: "subject mapping is deleted with the account", DeletionOperation: "delete"},
	{Database: "users", Table: "privacy_reauth_proofs", OwnerColumn: "user_id", ExportExclusion: "reauthentication proofs are security credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "privacy_reauth_challenges", OwnerColumn: "user_id", ExportExclusion: "reauthentication challenges are security credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "webAuthn_challenges", OwnerColumn: "user_id", OwnerTypeColumn: "user_type", OwnerType: "user", ExportExclusion: "WebAuthn challenges are security credentials", DeletionOperation: "delete"},
	{Database: "users", Table: "privacy_requests", OwnerColumn: "user_id", ExportExclusion: "request metadata is not account export content", DeletionOperation: "preserve_request"},
	{Database: "users", Table: "privacy_request_outbox", OwnerColumn: "subject_ref", ExportExclusion: "temporary deletion work metadata is not account export content", DeletionOperation: "preserve_outbox"},
	{Database: "server", Table: "notification_queue", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "outbox_delete"},
	{Database: "server", Table: "notification_history", OwnerColumn: "user_id", Exportable: true, DeletionOperation: "outbox_delete"},
	{Database: "server", Table: "breach_notifications", OwnerColumn: "user_id", ExportExclusion: "breach notification recipient and delivery state is internal security data", DeletionOperation: "outbox_delete"},
	{Database: "filesystem", Table: "user_avatars", OwnerColumn: "users.id", Exportable: true, DeletionOperation: "outbox_delete"},
	{Database: "users", Table: "users", OwnerColumn: "id", Exportable: true, ExportExclusion: "account row is exported as the profile document", DeletionOperation: "delete_account"},
}
