package routes

import (
	"net/http"

	"go.laravel.com/config"
	"go.laravel.com/routing"
	fw "go.laravel.com/web"

	webhandlers "app/handlers/web"
)

func Web(route *routing.Router, cfg *config.Config) {
	route.Get("/login", webhandlers.LoginShow).Name("login")
	route.Post("/login", webhandlers.LoginStore).Name("login.store")
	route.Get("/logout", webhandlers.Logout).Name("logout")

	route.Get("/", webhandlers.Home).Name("home")
	route.Get("/libraries/new", webhandlers.AddLibrary).Name("libraries.create")
	route.Post("/libraries", webhandlers.StoreLibrary).Name("libraries.store")
	route.Post("/libraries/{id}/forget", webhandlers.ForgetLibrary).Name("libraries.forget")
	route.Get("/libraries/{id}", webhandlers.LibraryIndex).Name("libraries.show")
	route.Post("/libraries/{id}/scan", webhandlers.LibraryScan).Name("libraries.scan")
	route.Get("/libraries/{id}/groups/{group}", webhandlers.LibraryGroup).Name("libraries.groups.show")
	route.Post("/libraries/{id}/groups/{group}/plans", webhandlers.LibraryCreatePlan).Name("libraries.groups.plans.store")
	route.Post("/libraries/{id}/groups/{group}/false-positive", webhandlers.LibraryMarkFalsePositive).Name("libraries.groups.false-positive")
	route.Get("/libraries/{id}/removals/recommended", webhandlers.ReviewRecommended).Name("libraries.removals.recommended")
	route.Get("/libraries/{id}/removals/{token}", webhandlers.ReviewShow).Name("libraries.removals.show")
	route.Post("/libraries/{id}/removals/{token}", webhandlers.ReviewConfirm).Name("libraries.removals.confirm")
	route.Get("/libraries/{id}/removed", webhandlers.RemovedIndex).Name("libraries.removed.index")
	route.Post("/libraries/{id}/batches/{batch}/restore", webhandlers.RestoreBatch).Name("libraries.batches.restore")
	route.Get("/libraries/{id}/false-positives", webhandlers.FalsePositivesIndex).Name("libraries.false-positives.index")
	route.Post("/libraries/{id}/false-positives/{pair}/enable", webhandlers.EnableFalsePositive).Name("libraries.false-positives.enable")
	route.Match([]string{http.MethodGet, http.MethodHead}, "/libraries/{id}/tracks/{track}/audio",
		fw.WrapHandler(http.HandlerFunc(webhandlers.AudioServeHTTP))).
		Name("libraries.tracks.audio").
		Where("track", routing.Number).
		Timeout(0)

	route.Fallback(webhandlers.NotFound)
}
