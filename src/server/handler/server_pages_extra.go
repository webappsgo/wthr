package handler

import (
	"net/http"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// MCPToolInfo is one public MCP tool as shown on the MCP help page.
type MCPToolInfo = route.MCPHelpTool

// MCPHelpSource is what the MCP help page needs from the MCP server.
type MCPHelpSource interface {
	Enabled() bool
	PublicToolList() []MCPToolInfo
}

// dpoData builds the data shared by the /server/dpo page and its JSON mirror (AI.md requirements
// "Compliance Routes"). The email falls back to the general address and never to the admin
// address; privacy_url is absolute and built from the request, never cached.
func dpoData(r *http.Request, cfg *config.AppConfig) route.DPOResponse {
	name, email := "", ""
	var privacyURL *string
	if cfg != nil {
		name = strings.TrimSpace(cfg.Server.Contact.DPO.Name)
		email = cfg.Server.Contact.ResolveDPOEmail()
	}
	if resolved, ok := util.BuildAbsoluteURL(r, "/server/privacy"); ok {
		privacyURL = &resolved
	}
	return route.DPOResponse{Name: name, Email: email, PrivacyURL: privacyURL}
}

// ShowDPOPage renders the Data Protection Officer contact page.
// GET /server/dpo
func ShowDPOPage(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dpo := dpoData(r, cfg)
		data := map[string]interface{}{
			"page":     "dpo",
			"server":   pageServerData(r, map[string]interface{}{"Title": cfg.Server.Branding.Title}),
			"HostInfo": util.GetHostInfo(r),
			"DPO":      dpo,
			"name":     dpo.Name,
			"email":    dpo.Email,
			// Root-relative link for the HTML page; the JSON mirror carries the absolute one
			"privacy_url": "/server/privacy",
		}
		NegotiateResponse(w, r, "page/dpo.tmpl", data)
	}
}

// GetDPOAPI is the JSON mirror of the DPO page. It always answers 200: when no address
// resolves, email is "" (never 404).
// GET /api/{api_version}/server/dpo
func GetDPOAPI(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		RespondNegotiatedData(w, r, http.StatusOK, dpoData(r, cfg))
	}
}

// mcpHelpData builds the MCP help content: base sections are fixed, the project section comes
// from pages.help.mcp. Every URL is resolved per request (AI.md requirements "Resolution Order").
func mcpHelpData(r *http.Request, cfg *config.AppConfig, src MCPHelpSource) route.MCPHelpResponse {
	apiPath := cfg.GetAPIPath()
	tools := src.PublicToolList()
	if tools == nil {
		tools = []MCPToolInfo{}
	}
	project := strings.TrimSpace(cfg.Server.Pages.Help.MCP)
	if project == "" && len(tools) > 0 {
		var section strings.Builder
		section.WriteString("## ")
		section.WriteString(Translate(r, "help_mcp.project.generated_heading"))
		section.WriteString("\n\n")
		for _, tool := range tools {
			section.WriteString("- `")
			section.WriteString(tool.Name)
			section.WriteString("` — ")
			section.WriteString(strings.TrimSpace(tool.Description))
			section.WriteByte('\n')
		}
		section.WriteString("\n")
		section.WriteString(Translate(r, "help_mcp.project.guidance_missing"))
		project = section.String()
	}
	return route.MCPHelpResponse{
		Enabled: true,
		URL:     util.BuildURL(r, apiPath+"/server/mcp"),
		Aliases: []string{util.BuildURL(r, "/api/mcp"), util.BuildURL(r, "/mcp")},
		Auth:    route.MCPHelpAuth{Scheme: "Bearer"},
		Tools:   tools,
		Project: project,
	}
}

// ShowMCPHelpPage renders how to connect an AI assistant to this application. It answers 404
// when MCP is disabled.
// GET /server/help/mcp
func ShowMCPHelpPage(cfg *config.AppConfig, src MCPHelpSource) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if src == nil || !src.Enabled() {
			http.NotFound(w, r)
			return
		}
		content := mcpHelpData(r, cfg, src)
		data := map[string]interface{}{
			"page":     "help_mcp",
			"server":   pageServerData(r, map[string]interface{}{"Title": cfg.Server.Branding.Title}),
			"HostInfo": util.GetHostInfo(r),
			"MCP":      content,
			"Project":  renderPrivacyMarkdown(content.Project),
			"Tools":    mcpHelpPageTools(content.Tools),
			"MCP_name": util.ProjectName,
		}
		NegotiateResponse(w, r, "page/help_mcp.tmpl", data)
	}
}

func mcpHelpPageTools(tools []MCPToolInfo) []map[string]interface{} {
	items := make([]map[string]interface{}, 0, len(tools))
	for _, tool := range tools {
		items = append(items, map[string]interface{}{
			"Name":        tool.Name,
			"Description": renderPrivacyMarkdown(tool.Description),
		})
	}
	return items
}

// GetMCPHelpAPI is the JSON mirror of the MCP help page.
// GET /api/{api_version}/server/help/mcp
func GetMCPHelpAPI(cfg *config.AppConfig, src MCPHelpSource) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if src == nil || !src.Enabled() {
			RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "error.not_found"))
			return
		}
		RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": mcpHelpData(r, cfg, src)})
	}
}
