package banner

import (
	"net"
	"strings"

	common "github.com/webappsgo/wthr/src/common/banner"
	"github.com/webappsgo/wthr/src/common/i18n"
)

// ServerBannerInfo contains the server's resolved startup banner values.
type ServerBannerInfo struct {
	AppName         string
	Version         string
	AppMode         string
	StartupDatetime string
	URLs            []string
	Listeners       []string
	OnionURL        string
	I2PURL          string
	SMTPAddress     string
	AdminToken      string
	SetupURL        string
	RunUser         string
	RunGroup        string
	GlobalIP        string
	Lang            string
}

// RenderServerBanner returns the banner using the current terminal layout.
func RenderServerBanner(info ServerBannerInfo) string {
	return common.Render(serverBanner(info))
}

// PrintServerStartupBanner writes the shared server banner as one console event.
func PrintServerStartupBanner(info ServerBannerInfo) {
	common.Print(serverBanner(info))
}

func serverBanner(info ServerBannerInfo) common.Banner {
	banner := common.Banner{Micro: info.AppName}
	if len(info.URLs) > 0 {
		banner.MicroURL = info.URLs[0]
	}
	banner.MicroToken = info.AdminToken
	lines := []common.Line{
		{Plain: info.AppName + ": " + info.Version, Fancy: "🚀 " + info.AppName + ": 📦 " + info.Version},
		{Icon: modeIcon(info.AppMode), Plain: label(info.Lang, "cli.running_in_mode_label", "mode") + ": " + info.AppMode},
		{Icon: "👤", Plain: label(info.Lang, "cli.banner_running_as_label", "running as") + ": " + strings.TrimSpace(info.RunUser+" "+info.RunGroup)},
	}
	if info.GlobalIP != "" {
		for _, listener := range info.Listeners {
			lines = append(lines, common.Line{Icon: "📡", Plain: label(info.Lang, "cli.banner_listening_label", "listening on") + ": " + net.JoinHostPort(info.GlobalIP, listener)})
		}
	}
	for _, item := range []struct {
		icon, key, fallback, value string
	}{
		{"🧅", "", "", info.OnionURL},
		{"🔗", "", "", info.I2PURL},
		{"📧", "cli.banner_smtp_label", "smtp", info.SMTPAddress},
	} {
		if item.value != "" {
			value := item.value
			if item.key != "" {
				value = label(info.Lang, item.key, item.fallback) + ": " + item.value
			}
			lines = append(lines, common.Line{Icon: item.icon, Plain: value})
		}
	}
	for _, address := range info.URLs {
		lines = append(lines, common.Line{Icon: "🌐", Plain: address})
	}
	if info.AdminToken != "" {
		lines = append(lines, common.Line{Icon: "🔑", Plain: label(info.Lang, "cli.banner_admin_token_label", "token") + ": " + info.AdminToken + " (" + label(info.Lang, "cli.banner_shown_once", "shown once") + ")"})
	}
	lines = append(lines, common.Line{Icon: "✅", Plain: label(info.Lang, "cli.banner_started_label", "started on") + " " + info.StartupDatetime})
	banner.Groups = [][]common.Line{lines}
	if info.SetupURL != "" {
		banner.After = append(banner.After, label(info.Lang, "cli.banner_setup_url_label", "Setup URL")+": "+info.SetupURL)
	}
	return banner
}

func label(lang, key, fallback string) string {
	if translations := i18n.GetGlobalI18n(); translations != nil {
		if translated := translations.T(lang, key); translated != key {
			return translated
		}
	}
	return fallback
}

func modeIcon(appMode string) string {
	if strings.HasPrefix(appMode, "debug") {
		return "🐛"
	}
	if strings.HasPrefix(appMode, "development") {
		return "🔧"
	}
	return "🔒"
}
