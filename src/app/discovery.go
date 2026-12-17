package app

import (
	"net/http"

	"github.com/webappsgo/wthr/src/config"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

type autodiscoverEnvelope struct {
	OK   bool                             `json:"ok"`
	Data serverroute.APIDiscoveryResponse `json:"data"`
}

func autodiscoverHandler(cfg *config.AppConfig, version, binaryDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		cliVersions := make(map[string]serverroute.CLIReleaseVersion)
		for name, release := range discoverCLIVersions(binaryDir, util.ProjectName) {
			cliVersions[name] = serverroute.CLIReleaseVersion{Version: release.Version, SHA256: release.SHA256}
		}
		document := serverroute.APIDiscoveryResponse{
			Name: util.ProjectName, Version: version,
			API:           serverroute.APIVersionInfo{CurrentVersion: cfg.GetAPIVersion()},
			URLs:          util.PublicOriginURLs(r),
			CLIVersions:   cliVersions,
			CLIMinVersion: cfg.Server.Update.CLIMinVersion,
		}
		if address, _ := util.TorTemplateInfo(cfg)["OnionAddress"].(string); address != "" {
			document.Onion = address
		}
		if address, _ := util.I2PTemplateInfo(cfg)["Address"].(string); address != "" {
			document.I2P = address
		}
		writeJSON(w, http.StatusOK, autodiscoverEnvelope{OK: true, Data: document})
	}
}
