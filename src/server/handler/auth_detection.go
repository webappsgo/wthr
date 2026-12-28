package handler

import (
	"log"
	"net/http"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func recordLoginFailure(r *http.Request, identifier string) {
	if r == nil {
		return
	}
	if config.IsIPAllowlisted(util.TrustedGetClientIP(r)) {
		return
	}
	if err := service.RecordLoginFailure(
		r.Context(),
		database.GetUsersStore(),
		database.GetServerStore(),
		util.TrustedGetClientIP(r),
		identifier,
	); err != nil {
		log.Printf("WARNING: login failure detection failed")
	}
}
