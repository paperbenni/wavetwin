package bootstrap

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/config"
)

func TestConfigureDefaultsToProductionAndNotDebug(t *testing.T) {
	env := config.NewEnv(nil)
	cfg := config.FromEnv(env)
	cfg.App.BasePath = t.TempDir()
	configure(cfg, env)
	if cfg.App.Env != config.Production {
		t.Fatalf("default APP_ENV = %q, want production", cfg.App.Env)
	}
	if cfg.App.Debug {
		t.Fatal("default APP_DEBUG must be false")
	}

	raw, err := os.ReadFile(filepath.Join("..", ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	example := string(raw)
	for _, line := range []string{"APP_ENV=production", "APP_DEBUG=false"} {
		if !strings.Contains(example, line) {
			t.Fatalf(".env.example missing %q", line)
		}
	}
	if strings.Contains(example, "APP_ENV=local") || strings.Contains(example, "APP_DEBUG=true") {
		t.Fatal(".env.example must not enable local debug defaults")
	}
}

func TestTrustedHostPatternsAreAdditiveWithAPPURL(t *testing.T) {
	patterns := trustedHostPatterns("http://127.0.0.1:8765", []string{
		"wavetwin.example.opentunnel.xyz",
		"*.music.example",
	})
	want := []string{"127.0.0.1", "*.127.0.0.1", "wavetwin.example.opentunnel.xyz", "*.music.example"}
	if strings.Join(patterns, ",") != strings.Join(want, ",") {
		t.Fatalf("trusted patterns = %v, want %v", patterns, want)
	}

	patterns = trustedHostPatterns("https://Music.Example:8443/library", nil)
	if strings.Join(patterns, ",") != "music.example,*.music.example" {
		t.Fatalf("APP_URL patterns = %v", patterns)
	}

	env := config.NewEnv(map[string]string{
		"TRUSTED_HOSTS": " tunnel.example , *.Wild.Example , ",
	})
	settings := settingsFromEnv(env)
	if env.Err() != nil {
		t.Fatal(env.Err())
	}
	if strings.Join(settings.trustedHosts, ",") != "tunnel.example,*.Wild.Example" {
		t.Fatalf("trusted hosts parsed = %v", settings.trustedHosts)
	}
}

func TestTrustedProxySettingsRequireExplicitHosts(t *testing.T) {
	env := config.NewEnv(map[string]string{"TRUSTED_PROXIES": "*"})
	settings := settingsFromEnv(env)
	if env.Err() == nil {
		t.Fatal("TRUSTED_PROXIES=* must be rejected")
	}
	if len(settings.trustedProxies) != 0 {
		t.Fatalf("wildcard trusted proxies must not be accepted: %v", settings.trustedProxies)
	}

	env = config.NewEnv(map[string]string{
		"TRUSTED_PROXIES": "10.0.0.0/8, 127.0.0.1",
		"TRUSTED_HOSTS":   "tunnel.example, music.example",
	})
	settings = settingsFromEnv(env)
	if env.Err() != nil {
		t.Fatal(env.Err())
	}
	if strings.Join(settings.trustedProxies, ",") != "10.0.0.0/8,127.0.0.1" {
		t.Fatalf("trusted proxies = %v", settings.trustedProxies)
	}
	if strings.Join(settings.trustedHosts, ",") != "tunnel.example,music.example" {
		t.Fatalf("trusted hosts = %v", settings.trustedHosts)
	}
}
