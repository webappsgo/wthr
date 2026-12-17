package route

// AboutDataSource describes one project's public data provider.
type AboutDataSource struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

// AboutAttribution contains required third-party attribution copy.
type AboutAttribution struct {
	Heading string `json:"heading"`
	Link    string `json:"link"`
	Text    string `json:"text"`
}

// AboutLinks contains stable public documentation links.
type AboutLinks struct {
	GitHub  string `json:"github"`
	Docs    string `json:"docs"`
	GraphQL string `json:"graphql"`
}

// AboutOverlay reports safe, operator-configured overlay status.
type AboutOverlay struct {
	Enabled      bool   `json:"enabled"`
	Running      bool   `json:"running"`
	Expose       bool   `json:"expose"`
	OnionAddress string `json:"onion_address,omitempty"`
	Address      string `json:"address,omitempty"`
}

// AboutResponse is the public project information document.
type AboutResponse struct {
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Version     string            `json:"version"`
	BuildDate   string            `json:"build_date"`
	Features    []string          `json:"features"`
	DataSources []AboutDataSource `json:"data_sources"`
	Attribution AboutAttribution  `json:"attribution"`
	Links       AboutLinks        `json:"links"`
	Tor         AboutOverlay      `json:"tor"`
	I2P         AboutOverlay      `json:"i2p"`
	Content     string            `json:"content"`
	Format      string            `json:"format"`
}

// TermsSection contains one localized terms-of-service section.
type TermsSection struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

// TermsResponse is the public terms-of-service document.
type TermsResponse struct {
	Title       string         `json:"title"`
	LastUpdated string         `json:"last_updated"`
	Content     string         `json:"content"`
	Format      string         `json:"format"`
	Sections    []TermsSection `json:"sections"`
}

// PrivacyCookieCategory describes one disclosed cookie category.
type PrivacyCookieCategory struct {
	Enabled     bool   `json:"enabled"`
	Description string `json:"description"`
}

// PrivacyCookieAnalytics is the sold-data-sensitive analytics disclosure.
type PrivacyCookieAnalytics struct {
	Enabled     bool   `json:"enabled"`
	Description string `json:"description"`
}

// PrivacyDataSharing describes one disclosed recipient and purpose.
type PrivacyDataSharing struct {
	Condition string `json:"condition"`
	When      string `json:"when"`
	Data      string `json:"data"`
}

// PrivacyThirdPartyService describes one configured third-party data recipient.
type PrivacyThirdPartyService struct {
	Name      string `json:"name"`
	Purpose   string `json:"purpose"`
	DataSent  string `json:"data_sent"`
	PolicyURL string `json:"policy_url"`
}

// PrivacyCCPA contains the conditional California opt-out state.
type PrivacyCCPA struct {
	Applicable   bool   `json:"applicable"`
	OptOutURL    string `json:"opt_out_url"`
	UserOptedOut bool   `json:"user_opted_out"`
}

// PrivacyResponse reports the current public privacy and consent policy.
type PrivacyResponse struct {
	Title           string            `json:"title"`
	LastUpdated     string            `json:"last_updated"`
	Summary         PrivacySummary    `json:"summary"`
	Cookies         PrivacyCookies    `json:"cookies"`
	Data            PrivacyData       `json:"data"`
	Tracking        PrivacyTracking   `json:"tracking"`
	Retention       PrivacyRetention  `json:"retention"`
	ThirdParty      PrivacyThirdParty `json:"third_party"`
	Content         PrivacyContent    `json:"content"`
	Contact         string            `json:"contact"`
	OperatorContent string            `json:"operator_content"`
	OperatorFormat  string            `json:"operator_format"`
	CCPA            *PrivacyCCPA      `json:"ccpa,omitempty"`
}

// PrivacySummary summarizes the main data handling facts.
type PrivacySummary struct {
	DataStoredOnServer bool `json:"data_stored_on_server"`
	DataSold           bool `json:"data_sold"`
	UserControl        bool `json:"user_control"`
}

// PrivacyCookies contains the public cookie disclosures.
type PrivacyCookies struct {
	Essential   PrivacyCookieCategory  `json:"essential"`
	Preferences PrivacyCookieCategory  `json:"preferences"`
	Analytics   PrivacyCookieAnalytics `json:"analytics"`
}

// PrivacyData describes stored data and sharing disclosures.
type PrivacyData struct {
	Sold           bool                 `json:"sold"`
	StoredOnServer bool                 `json:"stored_on_server"`
	Sharing        []PrivacyDataSharing `json:"sharing"`
}

// PrivacyTracking describes the active tracking provider.
type PrivacyTracking struct {
	Enabled  bool   `json:"enabled"`
	Type     string `json:"type"`
	TypeName string `json:"type_name"`
}

// PrivacyRetention describes export, deletion and retention settings.
type PrivacyRetention struct {
	Period            string `json:"period"`
	ExportAvailable   bool   `json:"export_available"`
	DeletionAvailable bool   `json:"deletion_available"`
}

// PrivacyThirdParty contains configured recipient disclosures.
type PrivacyThirdParty struct {
	Services []PrivacyThirdPartyService `json:"services"`
}

// PrivacyContent contains the policy's data-use statements.
type PrivacyContent struct {
	DataCollection string `json:"data_collection"`
	DataUsage      string `json:"data_usage"`
	DataSecurity   string `json:"data_security"`
	ConsentMessage string `json:"consent_message"`
}

// HelpGettingStarted contains the localized quick-start content.
type HelpGettingStarted struct {
	Description string   `json:"description"`
	Examples    []string `json:"examples"`
}

// HelpAPIDocumentation contains public API documentation links.
type HelpAPIDocumentation struct {
	Swagger string `json:"swagger"`
	GraphQL string `json:"graphql"`
}

// HelpRateLimits describes the anonymous and authenticated request policies.
type HelpRateLimits struct {
	Anonymous     string `json:"anonymous"`
	Authenticated string `json:"authenticated"`
}

// HelpFAQEntry contains one localized FAQ answer.
type HelpFAQEntry struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// HelpOverlayAccess contains a publicly exposed overlay endpoint.
type HelpOverlayAccess struct {
	Enabled      bool   `json:"enabled"`
	OnionAddress string `json:"onion_address,omitempty"`
	Address      string `json:"address,omitempty"`
}

// HelpResponse is the public server help document.
type HelpResponse struct {
	Title            string               `json:"title"`
	GettingStarted   HelpGettingStarted   `json:"getting_started"`
	Features         []string             `json:"features"`
	Pages            []HelpPageLink       `json:"pages"`
	APIDocumentation HelpAPIDocumentation `json:"api_documentation"`
	RateLimits       HelpRateLimits       `json:"rate_limits"`
	FAQ              []HelpFAQEntry       `json:"faq"`
	Content          string               `json:"content"`
	Format           string               `json:"format"`
	TorAccess        *HelpOverlayAccess   `json:"tor_access,omitempty"`
	I2PAccess        *HelpOverlayAccess   `json:"i2p_access,omitempty"`
}

// HelpPageLink is a registered child page exposed by the help hub.
type HelpPageLink struct {
	Path        string `json:"path"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// SecurityContact is a public coordinated-disclosure contact channel.
type SecurityContact struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// SecurityPGPInfo describes the public project's PGP key availability.
type SecurityPGPInfo struct {
	Available   bool    `json:"available"`
	URL         *string `json:"url"`
	Fingerprint *string `json:"fingerprint"`
}

// SecurityOverviewResponse contains the public disclosure contact information.
type SecurityOverviewResponse struct {
	Contacts  []SecurityContact `json:"contacts"`
	Expires   string            `json:"expires"`
	PGP       SecurityPGPInfo   `json:"pgp"`
	PolicyURL *string           `json:"policy_url"`
	ThanksURL *string           `json:"thanks_url"`
	ReportURL **string          `json:"report_url,omitempty"`
}

// DPOResponse is the public data protection contact information.
type DPOResponse struct {
	Name       string  `json:"name"`
	Email      string  `json:"email"`
	PrivacyURL *string `json:"privacy_url"`
}

// PublicSecurityPolicyResponse contains the coordinated-disclosure policy Markdown.
type PublicSecurityPolicyResponse struct {
	Policy string `json:"policy"`
}

// SecurityThanksEntry is a public security researcher acknowledgment.
type SecurityThanksEntry struct {
	Credit   string `json:"credit"`
	Date     string `json:"date"`
	Severity string `json:"severity"`
}

// SecurityThanksResponse lists public acknowledgments.
type SecurityThanksResponse struct {
	Entries []SecurityThanksEntry `json:"entries"`
}
