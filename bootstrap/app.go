package bootstrap

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/inertia"
	"go.laravel.com/middleware"

	"app/access"
	"app/commands"
	"app/database/migrations"
	"app/database/schema"
	"app/database/seeders"
	webhandlers "app/handlers/web"
	"app/models"
	"app/resources"
	"app/routes"
	"app/services"
)

type runtimeSettings struct {
	trustedProxies []string
	trustedHosts   []string
}

func Options() laravel.Options {
	var settings runtimeSettings
	return laravel.Options{
		Configure: func(cfg *config.Config, env *config.Env) {
			configure(cfg, env)
			settings = settingsFromEnv(env)
		},
		Routes: laravel.Routes{
			Web:    routes.Web,
			API:    routes.API,
			Bare:   routes.Bare,
			Health: "/up",
		},
		Middleware: func(m *laravel.Middleware, cfg *config.Config) {
			// Never trust forwarded headers from peers unless an explicit
			// allowlist of proxy addresses or CIDR networks is configured.
			m.Proxies = append([]string(nil), settings.trustedProxies...)
			if len(settings.trustedHosts) > 0 {
				m.Global.Replace(middleware.TrustHosts{
					Hosts: trustedHostPatterns(cfg.App.URL, settings.trustedHosts),
				})
			}
			m.Web.Replace(middleware.EncryptCookies{Except: []string{access.CookieName}})
			m.Web.Prepend(webhandlers.HandleAccessKey{})
			m.Web.Append(auth.Session[models.User]{})
			m.Web.Append(webhandlers.RequireAccess{})
			m.API.Prepend(webhandlers.HandleAccessKey{})
			m.API.Append(webhandlers.RequireAccess{})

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

func settingsFromEnv(env *config.Env) runtimeSettings {
	parseProxies := func(raw string) ([]string, error) {
		proxies := make([]string, 0)
		for _, entry := range strings.Split(raw, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			if entry == "*" {
				return nil, errors.New("must list explicit proxy IP addresses or CIDR ranges, not *")
			}
			proxies = append(proxies, entry)
		}
		return proxies, nil
	}
	return runtimeSettings{
		trustedProxies: env.Value("TRUSTED_PROXIES", []string{}, parseProxies),
		trustedHosts:   env.List("TRUSTED_HOSTS"),
	}
}

// trustedHostPatterns combines the APP_URL host (including its subdomains,
// matching TrustHosts' default behavior) with configured TRUSTED_HOSTS so the
// extra hosts are additive rather than replacing the app's own host.
func trustedHostPatterns(appURL string, configured []string) []string {
	patterns := make([]string, 0, len(configured)+2)
	if appHost := appURLHost(appURL); appHost != "" {
		patterns = append(patterns, appHost)
		if appHost != "*" && !strings.HasPrefix(appHost, "*.") {
			patterns = append(patterns, "*."+appHost)
		}
	}
	for _, host := range configured {
		if host = strings.TrimSpace(host); host != "" {
			patterns = append(patterns, host)
		}
	}
	return patterns
}

func appURLHost(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

func configure(cfg *config.Config, env *config.Env) {
	if _, ok := env.Lookup("APP_NAME"); !ok {
		cfg.App.Name = "Wave Twin"
	}
	if _, ok := env.Lookup("APP_ENV"); !ok {
		cfg.App.Env = config.Production
	}
	if _, ok := env.Lookup("APP_DEBUG"); !ok {
		cfg.App.Debug = false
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
