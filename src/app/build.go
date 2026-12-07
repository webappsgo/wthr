package app

import (
	"github.com/webappsgo/wthr/src/cli"
	"github.com/webappsgo/wthr/src/config"
)

var (
	Version      = "devel"
	CommitID     = "N/A"
	BuildEpoch   = "0"
	BuildDate    = "N/A"
	OfficialSite string
)

func setBuildMetadata(metadata config.BuildMetadata) {
	if metadata.Version != "" {
		Version = metadata.Version
	}
	if metadata.CommitID != "" {
		CommitID = metadata.CommitID
	}
	if metadata.BuildEpoch != "" {
		BuildEpoch = metadata.BuildEpoch
	}
	if metadata.BuildDate != "" {
		BuildDate = metadata.BuildDate
	}
	OfficialSite = metadata.OfficialSite
	cli.Version = Version
	cli.BuildDate = BuildDate
	cli.CommitID = CommitID
}
