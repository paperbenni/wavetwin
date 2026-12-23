package feature_test

import (
	"encoding/json"
	"io"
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

func rawQueryRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.RequestURI = target
	return req
}

func sessionPayloads(t *testing.T, client *laraveltest.Client) []string {
	t.Helper()
	payloads, err := db.Table("sessions").Pluck[string](client.Context(), "payload")
	if err != nil {
		t.Fatal(err)
	}
	return payloads
}

func assertPayloadsClean(t *testing.T, payloads []string, secrets ...string) {
	t.Helper()
	if len(payloads) == 0 {
		t.Fatal("expected at least one framework session payload")
	}
	for _, payload := range payloads {
		for _, secret := range secrets {
			if strings.Contains(payload, secret) {
				t.Fatalf("framework session payload leaked %q: %s", secret, payload)
			}
		}
		if strings.Contains(payload, "key%3D") || strings.Contains(payload, "key=") {
			t.Fatalf("framework session payload kept a key parameter: %s", payload)
		}
	}
}

func TestRawSemicolonAccessKeyNeverLeaksBeforeSessions(t *testing.T) {
	const secret = "TESTKEY123"
	const encodedSecret = "TEST%4B%45Y123"
	key := "v2-fixed-access-key"
	env := map[string]string{
		"SESSION_DRIVER":      "database",
		"WAVETWIN_ACCESS_KEY": key,
		"WAVETWIN_NO_AUTH":    "false",
	}

	invalidCases := []struct {
		name   string
		target string
	}{
		{"semicolon after key on login", "/login?key=" + secret + ";foo=bar"},
		{"semicolon after key on home", "/?key=" + secret + ";x"},
		{"leading semicolon", "/?;key=" + secret + "&browse=%2Ftmp"},
		{"percent encoded name", "/?%6Bey=" + secret + ";browse=%2Ftmp"},
		{"percent encoded lowercase name", "/?ke%79=" + secret + "&browse=%2Ftmp"},
		{"percent encoded value", "/?key=" + encodedSecret + ";browse=%2Ftmp"},
		{"malformed key value", "/?key=%ZZ" + secret + "&browse=%2Ftmp"},
		{"malformed segment with key", "/?key=" + secret + ";%ZZ=oops&browse=%2Ftmp"},
		{"ambiguous multiple keys", "/?key=" + key + "&key=OTHER;browse=%2Ftmp"},
	}
	for _, tc := range invalidCases {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			client := tests.New(t, laraveltest.Env(env))
			frameworkCookie := config.From(client.Context()).Session.Cookie
			before := sessionPayloads(t, client)

			res := client.WithoutRedirects().Do(rawQueryRequest(http.MethodGet, tc.target, nil))
			if res.Status != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", res.Status)
			}
			location := res.Header.Get("Location")
			if location == "" {
				t.Fatal("missing Location")
			}
			for _, forbidden := range []string{secret, encodedSecret, "TEST%4B", "OTHER", "key=" + key, "key%3D"} {
				if strings.Contains(location, forbidden) {
					t.Fatalf("Location leaked %q: %q", forbidden, location)
				}
			}
			if strings.Contains(location, "?key=") || strings.Contains(location, "&key=") || strings.Contains(location, ";key=") {
				t.Fatalf("Location kept key parameter: %q", location)
			}
			if res.Cookie(access.CookieName) != nil {
				t.Fatal("invalid raw key must not set an access cookie")
			}
			if res.Cookie(frameworkCookie) != nil {
				t.Fatal("raw key handling must happen before framework sessions start")
			}
			after := sessionPayloads(t, client)
			if len(after) != len(before) {
				t.Fatalf("framework sessions changed from %d to %d", len(before), len(after))
			}
			for _, body := range []string{res.Body, location} {
				if strings.Contains(body, secret) || strings.Contains(body, encodedSecret) {
					t.Fatalf("response leaked raw key: %s", body)
				}
			}
		})
	}

	t.Run("malformed raw name is dropped cleanly", func(t *testing.T) {
		client := tests.New(t, laraveltest.Env(env))
		browser := client.NewBrowser()
		res := browser.WithoutRedirects().Do(rawQueryRequest(http.MethodGet, "/?%ZZkey="+secret+"&browse=%2Ftmp", nil))
		if res.Status != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", res.Status)
		}
		location := res.Header.Get("Location")
		if location != "/login?next=%2F%3Fbrowse%3D%252Ftmp" {
			t.Fatalf("Location = %q", location)
		}
		if strings.Contains(location, secret) || strings.Contains(res.Body, secret) {
			t.Fatal("malformed raw query leaked key")
		}
		loginPage := browser.Get(location)
		if loginPage.Status != http.StatusOK || strings.Contains(loginPage.Body, secret) {
			t.Fatalf("clean login page status=%d body=%s", loginPage.Status, loginPage.Body)
		}
		payloads := sessionPayloads(t, client)
		for _, payload := range payloads {
			if strings.Contains(payload, secret) {
				t.Fatalf("malformed raw query leaked into session: %s", payload)
			}
		}
	})

	t.Run("invalid login redirect stores clean previous url", func(t *testing.T) {
		client := tests.New(t, laraveltest.Env(env))
		browser := client.NewBrowser()
		res := browser.WithoutRedirects().Do(rawQueryRequest(http.MethodGet, "/login?key="+secret+";foo=bar", nil))
		location := res.Header.Get("Location")
		if location != "/login?error=invalid_key&next=%2F" {
			t.Fatalf("Location = %q", location)
		}
		loginPage := browser.Get(location)
		if loginPage.Status != http.StatusOK {
			t.Fatalf("clean login page status = %d", loginPage.Status)
		}
		if strings.Contains(loginPage.Body, secret) {
			t.Fatalf("login HTML leaked raw key: %s", loginPage.Body)
		}
		loginPage.AssertInertia("Auth/Login")
		payloads := sessionPayloads(t, client)
		assertPayloadsClean(t, payloads, secret, encodedSecret, key)
		foundPrevious := false
		for _, payload := range payloads {
			if strings.Contains(payload, "/login?error=invalid_key") {
				foundPrevious = true
			}
		}
		if !foundPrevious {
			t.Fatalf("expected clean previous_url in session payloads: %v", payloads)
		}
	})

	validCases := []struct {
		name     string
		target   string
		location string
	}{
		{"semicolon junk after valid key", "/?key=" + url.QueryEscape(key) + ";foo=bar&browse=%2Ftmp", "/?browse=%2Ftmp&foo=bar"},
		{"percent encoded key name", "/?%6Bey=" + url.QueryEscape(key) + ";foo=bar&browse=%2Ftmp", "/?browse=%2Ftmp&foo=bar"},
		{"percent encoded lowercase key name", "/?ke%79=" + url.QueryEscape(key) + "&browse=%2Ftmp", "/?browse=%2Ftmp"},
		{"percent encoded key value", "/?key=" + strings.ReplaceAll(url.QueryEscape(key), "-", "%2D") + ";browse=%2Ftmp", "/?browse=%2Ftmp"},
	}
	for _, tc := range validCases {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			client := tests.New(t, laraveltest.Env(env))
			frameworkCookie := config.From(client.Context()).Session.Cookie
			res := client.WithoutRedirects().Do(rawQueryRequest(http.MethodGet, tc.target, nil))
			if res.Status != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", res.Status)
			}
			if got := res.Header.Get("Location"); got != tc.location {
				t.Fatalf("Location = %q, want %q", got, tc.location)
			}
			if strings.Contains(res.Header.Get("Location"), key) || strings.Contains(res.Body, key) {
				t.Fatal("valid raw key unlock leaked the key")
			}
			if res.Cookie(access.CookieName) == nil {
				t.Fatal("valid raw key did not set access session cookie")
			}
			if res.Cookie(frameworkCookie) != nil {
				t.Fatal("valid raw key started a framework session cookie early")
			}
			client.AssertDatabaseCount("sessions", 0)

			home := client.Get(tc.location)
			if home.Status != http.StatusOK {
				t.Fatalf("clean home status = %d body=%s", home.Status, home.Body)
			}
			if strings.Contains(home.Body, key) {
				t.Fatalf("home HTML leaked key: %s", home.Body)
			}
			home.AssertInertia("Home")
			assertPayloadsClean(t, sessionPayloads(t, client), secret, encodedSecret, key)
		})
	}

	t.Run("authenticated invalid raw key redirects clean", func(t *testing.T) {
		client := tests.New(t, laraveltest.Env(env))
		frameworkCookie := config.From(client.Context()).Session.Cookie
		browser := client.NewBrowser()
		loginWithKey(t, browser, key)
		res := browser.WithoutRedirects().Do(rawQueryRequest(http.MethodGet, "/?key="+secret+";browse=%2Ftmp", nil))
		if res.Status != http.StatusSeeOther || res.Header.Get("Location") != "/?browse=%2Ftmp" {
			t.Fatalf("authenticated bad raw key status=%d location=%q", res.Status, res.Header.Get("Location"))
		}
		if res.Cookie(frameworkCookie) != nil {
			t.Fatal("authenticated bad raw key started a framework session early")
		}
		assertPayloadsClean(t, sessionPayloads(t, client), secret, encodedSecret, key)
	})

	t.Run("audio and inertia reject raw key with json", func(t *testing.T) {
		client := tests.New(t, laraveltest.Env(env))
		req := rawQueryRequest(http.MethodGet, "/libraries/abc/tracks/1/audio?key="+secret+";foo=bar", nil)
		res := client.WithoutRedirects().Do(req)
		if res.Status != http.StatusUnauthorized {
			t.Fatalf("audio raw key status = %d, want 401", res.Status)
		}
		if strings.Contains(res.Body, secret) || strings.Contains(res.Header.Get("Location"), secret) {
			t.Fatal("audio raw key response leaked key")
		}
		req = rawQueryRequest(http.MethodGet, "/login?key="+secret+";foo=bar", nil)
		req.Header.Set("X-Inertia", "true")
		res = client.WithoutRedirects().Do(req)
		if res.Status != http.StatusUnauthorized {
			t.Fatalf("inertia raw key status = %d, want 401", res.Status)
		}
		if res.Body != "{\"message\":\"Unauthorized\"}" {
			t.Fatalf("inertia raw key body = %q", res.Body)
		}
	})

	t.Run("non get strips raw key before session and body", func(t *testing.T) {
		client := tests.New(t, laraveltest.Env(env))
		req := rawQueryRequest(http.MethodPost, "/login?key="+secret+";foo=bar&browse=%2Ftmp", strings.NewReader(url.Values{"key": {"wrong"}, "next": {"/"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res := client.WithoutRedirects().Do(req)
		if res.Status != http.StatusUnauthorized {
			t.Fatalf("non-GET raw key status = %d, want 401", res.Status)
		}
		if strings.Contains(res.Body, secret) || strings.Contains(res.Body, key) {
			t.Fatal("non-GET response leaked raw key")
		}
		payloads := sessionPayloads(t, client)
		for _, payload := range payloads {
			if strings.Contains(payload, secret) || strings.Contains(payload, encodedSecret) {
				t.Fatalf("non-GET framework session payload leaked key: %s", payload)
			}
		}

		echoClient := tests.NewWithOptions(t, func(options *laravel.Options) {
			original := options.Routes.Web
			options.Routes.Web = func(route *routing.Router, cfg *config.Config) {
				original(route, cfg)
				route.Post("/__test/echo", func(r *fw.Request) *fw.Response {
					return fw.JSON(map[string]string{
						"uri":   r.URL.RequestURI(),
						"query": r.URL.RawQuery,
						"path":  r.URL.Path,
					})
				}).Name("test.echo")
			}
		}, laraveltest.Env(env))
		authed := echoClient.NewBrowser()
		loginWithKey(t, authed, key)
		res = authed.Do(rawQueryRequest(http.MethodPost, "/__test/echo?key="+secret+";foo=bar&browse=%2Ftmp", nil))
		if res.Status != http.StatusOK {
			t.Fatalf("non-GET echo status = %d body=%s", res.Status, res.Body)
		}
		if strings.Contains(res.Body, secret) {
			t.Fatalf("non-GET echo leaked raw key: %s", res.Body)
		}
		echo := res.JSON[map[string]string]()
		if echo["uri"] != "/__test/echo?browse=%2Ftmp&foo=bar" || echo["query"] != "browse=%2Ftmp&foo=bar" {
			t.Fatalf("non-GET handler saw unclean URL: %v", echo)
		}
		assertPayloadsClean(t, sessionPayloads(t, echoClient), secret, encodedSecret)

		// A valid key in a non-GET query is stripped, never used to unlock.
		anon := echoClient.NewBrowser()
		res = anon.WithoutRedirects().Do(rawQueryRequest(http.MethodPost, "/__test/echo?key="+url.QueryEscape(key)+";foo=bar", nil))
		if res.Status != http.StatusSeeOther || res.Header.Get("Location") != "/login" {
			t.Fatalf("non-GET valid query key status=%d location=%q", res.Status, res.Header.Get("Location"))
		}
		if res.Cookie(access.CookieName) != nil {
			t.Fatal("non-GET query key must not unlock")
		}
		if strings.Contains(res.Body, key) {
			t.Fatal("non-GET valid query key leaked in response")
		}
	})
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
	request := func(target, host string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = host
		return req
	}

	defaultClient := tests.New(t, laraveltest.Env(map[string]string{
		"APP_ENV":   "production",
		"APP_DEBUG": "false",
		"APP_URL":   "http://127.0.0.1:8765",
	}))
	for _, target := range []string{"/login", "/healthz", "/favicon.svg"} {
		if res := defaultClient.Do(request(target, tunnelHost)); res.Status != http.StatusBadRequest {
			t.Fatalf("untrusted production host %s status = %d", target, res.Status)
		}
		if res := defaultClient.Do(request(target, "127.0.0.1:8765")); res.Status != http.StatusOK {
			t.Fatalf("APP_URL host %s status = %d", target, res.Status)
		}
	}
	if res := defaultClient.Do(request("/up", tunnelHost)); res.Status != http.StatusOK {
		t.Fatalf("health endpoint bypass status = %d", res.Status)
	}

	publicURLClient := tests.New(t, laraveltest.Env(map[string]string{
		"APP_ENV":   "production",
		"APP_DEBUG": "false",
		"APP_URL":   "https://" + tunnelHost,
	}))
	if res := publicURLClient.Do(request("/login", tunnelHost)); res.Status != http.StatusOK {
		t.Fatalf("APP_URL tunnel host status = %d", res.Status)
	}
	if res := publicURLClient.Do(request("/login", "sub."+tunnelHost)); res.Status != http.StatusOK {
		t.Fatalf("APP_URL tunnel subdomain status = %d", res.Status)
	}

	trustedHostsClient := tests.New(t, laraveltest.Env(map[string]string{
		"APP_ENV":       "production",
		"APP_DEBUG":     "false",
		"APP_URL":       "http://127.0.0.1:8765",
		"TRUSTED_HOSTS": tunnelHost + ",*.music.example",
	}))
	// TRUSTED_HOSTS is additive: both the configured tunnel host and the
	// APP_URL host remain accepted for pages, bare API routes and static files.
	for _, target := range []string{"/login", "/healthz", "/favicon.svg"} {
		for _, host := range []string{tunnelHost, "127.0.0.1:8765", "eu.music.example"} {
			if res := trustedHostsClient.Do(request(target, host)); res.Status != http.StatusOK {
				t.Fatalf("trusted host %s %s status = %d", host, target, res.Status)
			}
		}
		for _, host := range []string{"evil.example", "music.example"} {
			if res := trustedHostsClient.Do(request(target, host)); res.Status != http.StatusBadRequest {
				t.Fatalf("untrusted host %s %s status = %d", host, target, res.Status)
			}
		}
	}
}
