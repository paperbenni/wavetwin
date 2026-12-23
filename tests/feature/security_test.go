package feature_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	fw "go.laravel.com/web"

	"app/access"
	"app/library"
	"app/tests"
)

func TestUnauthPagesDoNotLeakOrOpenLibraries(t *testing.T) {
	dataDir := t.TempDir()
	missingRoot := filepath.Join(t.TempDir(), "missing-music")
	libraryID := library.MakeLibraryID(missingRoot)
	registry := map[string]any{
		"version": 1,
		"libraries": map[string]any{
			libraryID: map[string]any{
				"id":             libraryID,
				"root":           missingRoot,
				"created_at":     "2026-01-01T00:00:00+00:00",
				"last_opened_at": "2026-01-01T00:00:00+00:00",
				"last_scan_at":   nil,
				"track_count":    3,
				"group_count":    1,
			},
		},
	}
	raw, err := json.Marshal(registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "libraries.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dataDir, "libraries", libraryID+".db")

	client := tests.New(t, laraveltest.Env(map[string]string{"WAVETWIN_DATA_DIR": dataDir}))

	assertNoLeak := func(label string, body string) {
		t.Helper()
		if strings.Contains(body, libraryID) || strings.Contains(body, missingRoot) {
			t.Fatalf("%s leaked library metadata: %s", label, body)
		}
		if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
			t.Fatalf("%s lazily opened the library database (stat err=%v)", label, err)
		}
	}

	loginPage := client.Get("/login").AssertOK().AssertInertia("Auth/Login")
	loginPage.AssertPropCount("libraries", 0)
	assertNoLeak("unauth /login", loginPage.Body)

	unknown := client.WithoutRedirects().Get("/does-not-exist")
	if unknown.Status != http.StatusSeeOther || unknown.Header.Get("Location") != "/login?next=%2Fdoes-not-exist" {
		t.Fatalf("unauth unknown route status=%d location=%q", unknown.Status, unknown.Header.Get("Location"))
	}
	if strings.Contains(unknown.Body, libraryID) || strings.Contains(unknown.Body, missingRoot) {
		t.Fatalf("unauth unknown route leaked library metadata: %s", unknown.Body)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("unauth unknown route lazily opened the library database (stat err=%v)", err)
	}

	inertia := client.WithHeader("X-Inertia", "true").WithoutRedirects().Get("/")
	if inertia.Status != http.StatusUnauthorized {
		t.Fatalf("unauth X-Inertia status = %d", inertia.Status)
	}
	if inertia.Body != "{\"message\":\"Unauthorized\"}" {
		t.Fatalf("unauth X-Inertia body = %q", inertia.Body)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("unauth X-Inertia request lazily opened the library database (stat err=%v)", err)
	}

	// Authenticated pages still receive the shared library summaries.
	authed := client.NewBrowser()
	loginWithKey(t, authed, authKey(t, client))
	home := authed.Get("/").AssertOK().AssertInertia("Home")
	home.AssertPropCount("libraries", 1)
	home.AssertProp("libraries.0.id", libraryID)
}

func TestAccessKeyNeverEntersFrameworkSessionsOrURLs(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"SESSION_DRIVER": "database"}))
	key := authKey(t, client)
	frameworkCookie := config.From(client.Context()).Session.Cookie

	// Valid key on GET redirects to the clean URL and never starts a framework
	// session.
	browser := client.NewBrowser()
	res := browser.WithoutRedirects().Get("/?key=" + url.QueryEscape(key) + "&browse=%2Ftmp")
	if res.Status != http.StatusSeeOther {
		t.Fatalf("valid key status = %d", res.Status)
	}
	if got := res.Header.Get("Location"); got != "/?browse=%2Ftmp" {
		t.Fatalf("valid key location = %q", got)
	}
	if res.Cookie(access.CookieName) == nil {
		t.Fatal("valid key did not set the access session cookie")
	}
	if res.Cookie(frameworkCookie) != nil {
		t.Fatalf("valid key started a framework session cookie: %+v", res.Cookie(frameworkCookie))
	}
	if strings.Contains(res.Body, key) {
		t.Fatalf("valid key response echoed the key: %s", res.Body)
	}
	client.AssertDatabaseCount("sessions", 0)

	// Invalid key on an unauthenticated page redirects to login with a clean
	// next target and starts no framework session.
	bad := client.NewBrowser()
	res = bad.WithoutRedirects().Get("/libraries/missing?key=SECRETBAD&x=1")
	if res.Status != http.StatusSeeOther {
		t.Fatalf("invalid key status = %d", res.Status)
	}
	if got := res.Header.Get("Location"); got != "/login?error=invalid_key&next=%2Flibraries%2Fmissing%3Fx%3D1" {
		t.Fatalf("invalid key location = %q", got)
	}
	if strings.Contains(res.Header.Get("Location"), "SECRETBAD") || strings.Contains(res.Header.Get("Location"), "key=") {
		t.Fatalf("invalid key location leaked key: %q", res.Header.Get("Location"))
	}
	if res.Cookie(frameworkCookie) != nil {
		t.Fatalf("invalid key started a framework session cookie: %+v", res.Cookie(frameworkCookie))
	}
	client.AssertDatabaseCount("sessions", 0)

	// Following the clean login URL sets an error prop and stores only the
	// clean URL in the framework session.
	badLogin := bad.Get("/login?error=invalid_key&next=%2Flibraries%2Fmissing%3Fx%3D1")
	badLogin.AssertOK().AssertInertia("Auth/Login")
	badLogin.AssertProp("error", "invalid_key")
	badLogin.AssertProp("next", "/libraries/missing?x=1")
	payloads, err := db.Table("sessions").Pluck[string](client.Context(), "payload")
	if err != nil {
		t.Fatal(err)
	}
	if len(payloads) == 0 {
		t.Fatal("expected a framework session after loading the login page")
	}
	for _, payload := range payloads {
		if strings.Contains(payload, key) || strings.Contains(payload, "SECRETBAD") || strings.Contains(payload, "key=") {
			t.Fatalf("framework session payload leaked the access key: %s", payload)
		}
	}

	// Authenticated bad key redirects to the clean URL with no error noise.
	authed := client.NewBrowser()
	loginWithKey(t, authed, key)
	res = authed.WithoutRedirects().Get("/?key=SECRETBAD&browse=%2Ftmp")
	if res.Status != http.StatusSeeOther || res.Header.Get("Location") != "/?browse=%2Ftmp" {
		t.Fatalf("authenticated bad key status=%d location=%q", res.Status, res.Header.Get("Location"))
	}
	payloads, err = db.Table("sessions").Pluck[string](client.Context(), "payload")
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range payloads {
		if strings.Contains(payload, key) || strings.Contains(payload, "SECRETBAD") || strings.Contains(payload, "key=") {
			t.Fatalf("framework session payload leaked the access key after authenticated bad key: %s", payload)
		}
	}
}

func TestProductionServerErrorsHideDetailsAndKeyQuery(t *testing.T) {
	client := tests.NewWithOptions(t, func(options *laravel.Options) {
		original := options.Routes.Web
		options.Routes.Web = func(route *routing.Router, cfg *config.Config) {
			original(route, cfg)
			route.Post("/__test/boom", func(*fw.Request) *fw.Response {
				panic("boom-secret-detail")
			}).Name("test.boom")
		}
	}, laraveltest.Env(map[string]string{
		"APP_ENV":   "production",
		"APP_DEBUG": "false",
		"APP_URL":   "http://example.com",
	}))
	login(t, client)

	res := client.Post("/__test/boom?key=SUPERSECRETKEY", url.Values{})
	if res.Status != http.StatusInternalServerError {
		t.Fatalf("boom status = %d body=%s", res.Status, res.Body)
	}
	for _, forbidden := range []string{"SUPERSECRETKEY", "boom-secret-detail", ".go:", "goroutine", "runtime/debug", "trace"} {
		if strings.Contains(res.Body, forbidden) {
			t.Fatalf("production 500 leaked %q: %s", forbidden, res.Body)
		}
	}
}

func TestUntrustedForwardedHeadersAreIgnoredAndTrustedProxyIsUsed(t *testing.T) {
	client := tests.New(t)
	key := authKey(t, client)

	// An untrusted direct peer cannot force a Secure cookie.
	spoofLogin := client.NewBrowser().
		WithHeader("X-Forwarded-Proto", "https").
		WithoutRedirects().
		Post("/login", url.Values{"key": {key}, "next": {"/"}})
	if spoofLogin.Status != http.StatusSeeOther {
		t.Fatalf("spoof login status = %d", spoofLogin.Status)
	}
	if cookie := spoofLogin.Cookie(access.CookieName); cookie == nil || cookie.Secure {
		t.Fatalf("untrusted forwarded proto changed cookie flags: %+v", cookie)
	}

	// An untrusted direct peer cannot poison redirect hosts.
	authed := newLoggedInClient(t)
	spoofBack := authed.
		WithHeader("X-Forwarded-Host", "evil.example").
		WithoutRedirects().
		Post("/libraries", url.Values{})
	if spoofBack.Status != http.StatusSeeOther {
		t.Fatalf("spoof back status = %d", spoofBack.Status)
	}
	if got := spoofBack.Header.Get("Location"); got != "http://example.com/" || strings.Contains(got, "evil.example") {
		t.Fatalf("untrusted forwarded host changed redirect location: %q", got)
	}

	// Explicitly trusting the test peer accepts forwarded HTTPS and sets Secure.
	trusted := tests.New(t, laraveltest.Env(map[string]string{"TRUSTED_PROXIES": "192.0.2.1"}))
	trustedKey := authKey(t, trusted)
	secureLogin := trusted.NewBrowser().
		WithHeader("X-Forwarded-Proto", "https").
		WithoutRedirects().
		Post("/login", url.Values{"key": {trustedKey}, "next": {"/"}})
	if secureLogin.Status != http.StatusSeeOther {
		t.Fatalf("trusted https login status = %d", secureLogin.Status)
	}
	if cookie := secureLogin.Cookie(access.CookieName); cookie == nil || !cookie.Secure {
		t.Fatalf("trusted forwarded proto did not set Secure cookie: %+v", cookie)
	}
}

func TestProductionHostTrustSupportsTunnelHostConfiguration(t *testing.T) {
	tunnelHost := "wavetwin.example.opentunnel.xyz"
	request := func() *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.Host = tunnelHost
		return req
	}

	defaultClient := tests.New(t, laraveltest.Env(map[string]string{
		"APP_ENV":   "production",
		"APP_DEBUG": "false",
		"APP_URL":   "http://127.0.0.1:8765",
	}))
	if res := defaultClient.Do(request()); res.Status != http.StatusBadRequest {
		t.Fatalf("untrusted production host status = %d", res.Status)
	}

	publicURLClient := tests.New(t, laraveltest.Env(map[string]string{
		"APP_ENV":   "production",
		"APP_DEBUG": "false",
		"APP_URL":   "https://" + tunnelHost,
	}))
	if res := publicURLClient.Do(request()); res.Status != http.StatusOK {
		t.Fatalf("APP_URL tunnel host status = %d", res.Status)
	}

	trustedHostsClient := tests.New(t, laraveltest.Env(map[string]string{
		"APP_ENV":       "production",
		"APP_DEBUG":     "false",
		"APP_URL":       "http://127.0.0.1:8765",
		"TRUSTED_HOSTS": tunnelHost,
	}))
	if res := trustedHostsClient.Do(request()); res.Status != http.StatusOK {
		t.Fatalf("TRUSTED_HOSTS tunnel host status = %d", res.Status)
	}
}
