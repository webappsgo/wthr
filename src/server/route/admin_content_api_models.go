package route

import "encoding/json"

// AdminAnnouncement is one time-bounded announcement managed by an operator.
type AdminAnnouncement struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Title       string `json:"title"`
	Message     string `json:"message"`
	Start       string `json:"start"`
	End         string `json:"end"`
	Dismissible bool   `json:"dismissible"`
}

// AdminAnnouncements is the complete announcements setting.
type AdminAnnouncements struct {
	Enabled  bool                `json:"enabled"`
	Messages []AdminAnnouncement `json:"messages"`
}

// AdminAnnouncementsResponse is the announcements API payload.
type AdminAnnouncementsResponse struct {
	Web struct {
		Announcements AdminAnnouncements `json:"announcements"`
	} `json:"web"`
}

// AdminAnnouncementsPatch replaces the complete announcements setting.
type AdminAnnouncementsPatch struct {
	Web struct {
		Announcements *AdminAnnouncements `json:"announcements"`
	} `json:"web"`
}

// AdminFooterResponse returns editable footer source and a sanitized preview.
type AdminFooterResponse struct {
	HTML    string `json:"html"`
	Preview string `json:"preview"`
}

// AdminFooterPatch updates or resets the custom footer.
type AdminFooterPatch struct {
	HTML json.RawMessage `json:"html"`
}

// AdminOperatorPage is a configurable public page with a text or language-map
// body. Body is decoded as JSON data because the contract permits both forms.
type AdminOperatorPage struct {
	Format string `json:"format"`
	Body   any    `json:"body"`
}

// AdminHelpPage is the operator-managed help content resource.
type AdminHelpPage struct {
	Content string `json:"content"`
	Format  string `json:"format"`
	MCP     string `json:"mcp"`
}

// AdminContactPage contains contact-page controls and the public recipient.
type AdminContactPage struct {
	Enabled        bool   `json:"enabled"`
	RecipientEmail string `json:"recipient_email"`
	Captcha        string `json:"captcha"`
	SuccessMessage string `json:"success_message"`
}

// AdminPagesResponse lists the five standard operator-managed pages.
type AdminPagesResponse struct {
	About   AdminOperatorPage `json:"about"`
	Privacy AdminOperatorPage `json:"privacy"`
	Contact AdminContactPage  `json:"contact"`
	Help    AdminHelpPage     `json:"help"`
	Terms   AdminOperatorPage `json:"terms"`
}

// AdminPageResponse returns one named page resource.
type AdminPageResponse struct {
	Page    string `json:"page"`
	Content any    `json:"content"`
}

// AdminOperatorPagePatch updates a standard authored page.
type AdminOperatorPagePatch struct {
	Format string          `json:"format"`
	Body   json.RawMessage `json:"body"`
}

// AdminHelpPagePatch updates the writable fields of help content.
type AdminHelpPagePatch struct {
	Content *string `json:"content"`
	MCP     *string `json:"mcp"`
}

// AdminContactPagePatch updates contact-page settings without overwriting
// values omitted from the patch.
type AdminContactPagePatch struct {
	Enabled        *bool   `json:"enabled"`
	RecipientEmail *string `json:"recipient_email"`
	Captcha        *string `json:"captcha"`
	SuccessMessage *string `json:"success_message"`
}

// AdminPageDeleteResponse identifies the page reset to its default.
type AdminPageDeleteResponse struct {
	Page string `json:"page"`
}

// AdminPagePreviewRequest carries source content for a non-persistent preview.
type AdminPagePreviewRequest struct {
	Format  string `json:"format"`
	Body    string `json:"body"`
	Content string `json:"content"`
}

// AdminPagePreviewResponse contains sanitized rendered HTML.
type AdminPagePreviewResponse struct {
	HTML string `json:"html"`
}
