package main

import (
	"context"
	"errors"
	"log"
	"os"

	"github.com/webappsgo/wthr/src/app"
	"github.com/webappsgo/wthr/src/config"
)

func main() {
	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		log.Printf("Failed to parse CLI: %v", err)
		os.Exit(64)
	}
	cfg.Runtime.Build = config.BuildMetadata{
		Version: Version, CommitID: CommitID, BuildEpoch: BuildEpoch,
		BuildDate: BuildDate, OfficialSite: OfficialSite,
	}
	if err := app.Run(context.Background(), cfg); err != nil {
		log.Printf("Application failed: %v", err)
		var exitError *app.ExitError
		if errors.As(err, &exitError) {
			os.Exit(exitError.Code)
		}
		os.Exit(1)
	}
}
