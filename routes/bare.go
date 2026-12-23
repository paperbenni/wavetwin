package routes

import (
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func Bare(route *routing.Router, cfg *config.Config) {
	route.Get("/healthz", func(*web.Request) *web.Response {
		return web.JSON(map[string]string{"status": "ok"})
	}).Name("healthz")
}
