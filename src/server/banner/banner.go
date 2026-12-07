package banner

import (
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
	OnionURL        string
	I2PURL          string
	SMTPAddress     string
	AdminToken      string
	SetupURL        string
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
	banner.Groups = append(banner.Groups,
		[]common.Line{{Plain: info.AppName + " · " + info.Version, Fancy: "🚀 " + info.AppName + " · 📦 " + info.Version}},
		[]common.Line{{Icon: modeIcon(info.AppMode), Plain: label(info.Lang, "cli.running_in_mode_label", "Running in mode") + ": " + info.AppMode}},
	)
	var overlays []common.Line
	for _, item := range []struct {
		icon, key, fallback, value string
	}{
		{"🧅", "cli.banner_onion_label", "Tor", info.OnionURL},
		{"🔗", "cli.banner_i2p_label", "I2P", info.I2PURL},
		{"📧", "cli.banner_smtp_label", "SMTP", info.SMTPAddress},
	} {
		if item.value != "" {
			overlays = append(overlays, common.Line{Icon: item.icon, Plain: label(info.Lang, item.key, item.fallback) + ": " + item.value})
		}
	}
	if len(overlays) != 0 {
		banner.Groups = append(banner.Groups, overlays)
	}
	var finalLines []common.Line
	for _, address := range info.URLs {
		finalLines = append(finalLines, common.Line{Icon: "📡", Plain: label(info.Lang, "cli.banner_listening_label", "Listening on") + " " + address})
	}
	finalLines = append(finalLines, common.Line{Icon: "✅", Plain: label(info.Lang, "cli.banner_started_label", "Server started on") + " " + info.StartupDatetime})
	banner.Groups = append(banner.Groups, finalLines)
	if len(info.URLs) > 0 {
		banner.Micro += " " + info.URLs[0]
	}
	if info.AdminToken != "" {
		banner.After = append(banner.After, label(info.Lang, "cli.banner_admin_token_label", "Admin token (shown once)")+": "+info.AdminToken)
	}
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
	if strings.HasPrefix(appMode, "development") {
		return "🔧"
	}
	return "🔒"
}
