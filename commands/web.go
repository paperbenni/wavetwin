package commands

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"strconv"

	"go.laravel.com/config"
	"go.laravel.com/console"

	"app/audio"
	"app/services"
)

// Web starts the Wave Twin web server with its random access key.
type Web struct {
	host    string
	port    int
	portSet bool
	dataDir string
	noAuth  bool
}

func (*Web) Name() string        { return "web" }
func (*Web) Description() string { return "Start the Wave Twin web server" }
func (*Web) LongRunning() bool   { return true }

func (w *Web) Flags(flags *flag.FlagSet) {
	flags.StringVar(&w.host, "host", "", "Listen on this address instead of SERVER_HOST")
	flags.Func("port", "Listen on this port instead of SERVER_PORT (0 picks a free port)", func(value string) error {
		port, err := strconv.Atoi(value)
		if err != nil || port < 0 || port > 65535 {
			return errors.New("expected a number from 0 to 65535")
		}
		w.port = port
		w.portSet = true
		return nil
	})
	flags.StringVar(&w.dataDir, "data-dir", "", "Folder for the library registry and per-library databases")
	flags.BoolVar(&w.noAuth, "no-auth", false, "Disable the access key gate (local use only)")
}

func freePort(host string) (int, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0, err
	}
	defer listener.Close()
	if addr, ok := listener.Addr().(*net.TCPAddr); ok {
		return addr.Port, nil
	}
	return 0, errors.New("could not determine a free port")
}

func displayHost(host string) string {
	switch host {
	case "", "0.0.0.0":
		return "127.0.0.1"
	case "::", "[::]":
		return "::1"
	default:
		return host
	}
}

func (w *Web) Run(ctx context.Context, c *console.Console) error {
	svc := services.From(ctx)

	if w.dataDir != "" {
		if err := svc.SetDataDir(w.dataDir); err != nil {
			return err
		}
	}
	if w.noAuth {
		svc.SetAuthEnabled(false)
	}

	cfg := config.From(ctx)
	host := w.host
	if host == "" {
		host = cfg.Server.Host
	}
	port := cfg.Server.Port
	if w.portSet {
		port = w.port
	}
	if port == 0 {
		selected, err := freePort(host)
		if err != nil {
			return fmt.Errorf("could not find a free port: %w", err)
		}
		port = selected
	}

	if _, err := svc.Libraries(); err != nil {
		return err
	}
	defer svc.Close()

	if err := audio.EnsureAudioTools(); err != nil {
		return fmt.Errorf("Wave Twin needs fpcalc and ffprobe: %w\n%s", err, audio.InstallHintText())
	}

	app := svc.App()
	if app == nil {
		return errors.New("the application is not available")
	}
	if err := app.Call(ctx, console.New(nil, c.Stdout(), c.Stderr()), "migrate", "--force", "--quiet"); err != nil {
		return fmt.Errorf("could not prepare the application database: %w", err)
	}

	urlHost := net.JoinHostPort(displayHost(host), strconv.Itoa(port))
	if svc.AuthEnabled() {
		key, err := svc.AccessKey()
		if err != nil {
			return fmt.Errorf("could not generate an access key: %w", err)
		}
		c.Line("Wave Twin is ready.")
		c.Linef("Open http://%s/?key=%s", urlHost, url.QueryEscape(key))
		c.Line("Keep this access key private. Anyone with it can open and change libraries while this server runs.")
	} else {
		c.Line("Wave Twin is ready.")
		c.Linef("Open http://%s/", urlHost)
		c.Warn("Authentication is disabled (--no-auth). Anyone who can reach this address can use Wave Twin.")
	}
	c.Linef("Data folder: %s", svc.DataDir())

	return app.Serve(ctx, net.JoinHostPort(host, strconv.Itoa(port)))
}
