package graphql

import (
	"net/http"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/handler"
	"github.com/webappsgo/wthr/src/server/service"
)

// This file will NOT be regenerated automatically by gqlgen.
// Resolver is the root GraphQL resolver.
// It holds the public router used to resolve read-only API queries.
type Resolver struct {
	PublicAPIRouter http.Handler
	// Database connections
	ServerDB *database.Store
	UsersDB  *database.Store

	// Services
	WeatherService *service.WeatherService

	// Handlers (we'll use their logic in resolvers)
	APIHandler           *handler.APIHandler
	AuthHandler          *handler.AuthHandler
	LocationHandler      *handler.LocationHandler
	NotificationHandler  *handler.NotificationHandler
	AdminHandler         *handler.AdminHandler
	TorAdminHandler      *handler.TorAdminHandler
	SettingsHandler      *handler.AdminSettingsHandler
	SchedulerHandler     *handler.SchedulerHandler
	EarthquakeHandler    *handler.EarthquakeHandler
	HurricaneHandler     *handler.HurricaneHandler
	SevereWeatherHandler *handler.SevereWeatherHandler
	MoonHandler          *handler.MoonHandler
}

// adminAccountsDB returns the database holding Server Admin accounts, which is
// users.db (AI.md requirements). A resolver wired with a single handle falls back to
// ServerDB so single-database tests keep working.

// NewResolver creates a new root resolver with all dependencies
func NewResolver(
	serverDB, usersDB *database.Store,
	weatherService *service.WeatherService,
	apiHandler *handler.APIHandler,
	authHandler *handler.AuthHandler,
	locationHandler *handler.LocationHandler,
	notificationHandler *handler.NotificationHandler,
	adminHandler *handler.AdminHandler,
	torAdminHandler *handler.TorAdminHandler,
	settingsHandler *handler.AdminSettingsHandler,
	schedulerHandler *handler.SchedulerHandler,
	earthquakeHandler *handler.EarthquakeHandler,
	hurricaneHandler *handler.HurricaneHandler,
	severeWeatherHandler *handler.SevereWeatherHandler,
	moonHandler *handler.MoonHandler,
	publicAPIRouter ...http.Handler,
) *Resolver {
	resolver := &Resolver{
		ServerDB:             serverDB,
		UsersDB:              usersDB,
		WeatherService:       weatherService,
		APIHandler:           apiHandler,
		AuthHandler:          authHandler,
		LocationHandler:      locationHandler,
		NotificationHandler:  notificationHandler,
		AdminHandler:         adminHandler,
		TorAdminHandler:      torAdminHandler,
		SettingsHandler:      settingsHandler,
		SchedulerHandler:     schedulerHandler,
		EarthquakeHandler:    earthquakeHandler,
		HurricaneHandler:     hurricaneHandler,
		SevereWeatherHandler: severeWeatherHandler,
		MoonHandler:          moonHandler,
	}
	if len(publicAPIRouter) > 0 {
		resolver.PublicAPIRouter = publicAPIRouter[0]
	}
	return resolver
}
