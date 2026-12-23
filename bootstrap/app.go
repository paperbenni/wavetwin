package bootstrap

import (
	"fmt"
	"net"
	"os"
	"strconv"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/inertia"

	webhandlers "app/handlers/web"

	"app/commands"
	"app/database/migrations"
	"app/database/schema"
	"app/database/seeders"
	"app/models"
	"app/resources"
	"app/routes"
	"app/services"
)

func Options() laravel.Options {
	return laravel.Options{
		Configure: configure,
		Routes: laravel.Routes{
			Web:    routes.Web,
			API:    routes.API,
			Bare:   routes.Bare,
			Health: "/up",
		},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			if len(m.Proxies) == 0 {
				m.Proxies = []string{"*"}
			}
			m.Web.Append(auth.Session[models.User]{})
			m.Web.Append(webhandlers.RequireAccess{})

			m.Web.Append(inertia.Middleware{
				Share:     webhandlers.Share,
				ErrorPage: "Error",
			})
		},
		Views: resources.Views,

		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: migrations.All,
		Schema:     schema.Dumps,
		Seeders:    seeders.All,

		Commands: commands.All,

		Services: laravel.BuildServices(services.New),
	}
}

func configure(cfg *config.Config, env *config.Env) {
	if _, ok := env.Lookup("APP_NAME"); !ok {
		cfg.App.Name = "Wave Twin"
	}
	if cfg.App.Key == "" {
		cfg.App.Key = crypt.GenerateKey(cfg.App.Cipher)
	}
	if _, ok := env.Lookup("SERVER_PORT"); !ok {
		cfg.Server.Port = 8765
	}
	if _, ok := env.Lookup("APP_URL"); !ok {
		cfg.App.URL = fmt.Sprintf("http://%s", net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port)))
	}
	if _, ok := env.Lookup("DATABASE_URL"); !ok {
		cfg.Database.URL = "sqlite:storage/database.sqlite"
	}

	_ = os.MkdirAll(cfg.App.StoragePath(), 0o755)
	_ = os.MkdirAll(cfg.App.StoragePath("framework", "sessions"), 0o755)
	_ = os.MkdirAll(cfg.App.StoragePath("logs"), 0o755)
}
