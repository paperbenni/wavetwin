package feature_test

import (
	"net/http"
	"net/url"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"strings"

	"app/access"
	"app/tests"
)

func TestAccessGateLoginLogoutAndKeyUnlock(t *testing.T) {
	client := tests.New(t)
	key := authKey(t, client)

	res := client.WithoutRedirects().Get("/")
	if res.Status != http.StatusSeeOther {
		t.Fatalf("unauth GET / status = %d, want 303", res.Status)
	}
	if got := res.Header.Get("Location"); got != "/login?next=%2F" {
		t.Fatalf("unauth GET / location = %q", got)
	}

	loginPage := client.Get("/").AssertOK().AssertInertia("Auth/Login")
	loginPage.AssertProp("next", "/").AssertPropMissing("error").AssertProp("auth.enabled", true)

	// Inertia and JSON page requests receive a 401 JSON response rather than HTML.
	res = client.WithHeader("X-Inertia", "true").WithoutRedirects().Get("/")
	if res.Status != http.StatusUnauthorized {
		t.Fatalf("unauth Inertia GET status = %d, want 401", res.Status)
	}
	if got := res.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("unauth Inertia GET content-type = %q", got)
	}
	if res.Body != "{\"message\":\"Unauthorized\"}" {
		t.Fatalf("unauth Inertia GET body = %q", res.Body)
	}

	// Wrong key returns 401 with the error prop and sets no session cookie.
	wrong := client.Post("/login", url.Values{"key": {"not-the-key"}})
	wrong.AssertUnauthorized().AssertInertia("Auth/Login")
	wrong.AssertProp("error", "invalid_key").AssertProp("next", "/")
	if cookie := wrong.Cookie(access.CookieName); cookie != nil {
		t.Fatalf("wrong key set cookie %+v", cookie)
	}

	// Valid key logs in and redirects to a sanitized local next target.
	badNext := loginWithKey(t, client.NewBrowser(), key)
	badNext.AssertRedirect("/").AssertOK()
	badNext.AssertInertia("Home").AssertProp("auth.enabled", true)

	// Unsafe protocol-relative next targets fall back to home.
	safeBrowser := client.NewBrowser()
	res = safeBrowser.Post("/login", url.Values{"key": {key}, "next": {"//evil.example/path"}})
	res.AssertRedirect("/").AssertOK()

	// Secure flag is set only when forwarded HTTPS came from a trusted proxy.
	proxyClient := tests.New(t, laraveltest.Env(map[string]string{"TRUSTED_PROXIES": "192.0.2.1"}))
	proxyKey := authKey(t, proxyClient)
	secureBrowser := proxyClient.NewBrowser()
	httpsLogin := secureBrowser.
		WithHeader("X-Forwarded-Proto", "https").
		WithoutRedirects().
		Post("/login", url.Values{"key": {proxyKey}, "next": {"/somewhere"}})
	if httpsLogin.Status != http.StatusSeeOther {
		t.Fatalf("https login status = %d", httpsLogin.Status)
	}
	if got := httpsLogin.Header.Get("Location"); got != "/somewhere" {
		t.Fatalf("https login location = %q", got)
	}
	cookie := httpsLogin.Cookie(access.CookieName)
	if cookie == nil {
		t.Fatal("https login did not set session cookie")
	}
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Fatalf("session cookie flags = %+v", cookie)
	}
	if cookie.MaxAge != access.CookieMaxAgeSeconds {
		t.Fatalf("session cookie max age = %d, want %d", cookie.MaxAge, access.CookieMaxAgeSeconds)
	}

	// ?key= sets a session cookie and redirects to the same path without the key.
	unlocked := client.NewBrowser()
	res = unlocked.WithoutRedirects().Get("/?key=" + url.QueryEscape(key) + "&browse=%2Ftmp")
	if res.Status != http.StatusSeeOther {
		t.Fatalf("?key= unlock status = %d", res.Status)
	}
	if got := res.Header.Get("Location"); got != "/?browse=%2Ftmp" {
		t.Fatalf("?key= unlock location = %q", got)
	}
	if cookie := res.Cookie(access.CookieName); cookie == nil {
		t.Fatal("?key= unlock did not set session cookie")
	}
	res = unlocked.Get("/?browse=%2Ftmp")
	if res.Status != http.StatusOK {
		t.Fatalf("unlocked GET / status = %d body=%s", res.Status, res.Body)
	}
	res.AssertInertia("Home")

	// Wrong query key redirects page requests to login with an error prop and
	// no key in the URL, while data/audio requests receive 401 JSON.
	bad := client.NewBrowser()
	res = bad.WithoutRedirects().Get("/?key=wrong&browse=%2Ftmp")
	if res.Status != http.StatusSeeOther || res.Header.Get("Location") == "" {
		t.Fatalf("invalid ?key= status=%d location=%q", res.Status, res.Header.Get("Location"))
	}
	if got := res.Header.Get("Location"); got != "/login?error=invalid_key&next=%2F%3Fbrowse%3D%252Ftmp" {
		t.Fatalf("invalid ?key= location = %q", got)
	}
	badLogin := bad.Get("/login?error=invalid_key&next=%2F%3Fbrowse%3D%252Ftmp")
	badLogin.AssertOK().AssertInertia("Auth/Login")
	badLogin.AssertProp("error", "invalid_key")
	badLogin.AssertProp("next", "/?browse=%2Ftmp")
	res = bad.WithoutRedirects().Get("/libraries/abc/tracks/1/audio?key=wrong")
	if res.Status != http.StatusUnauthorized {
		t.Fatalf("invalid ?key= audio status = %d", res.Status)
	}
	if strings.Contains(res.Header.Get("Location"), "wrong") {
		t.Fatalf("invalid ?key= audio leaked key location = %q", res.Header.Get("Location"))
	}

	// Successful login unlocks protected pages.
	app := client.NewBrowser()
	loginWithKey(t, app, key)
	page := app.Get("/").AssertOK().AssertInertia("Home")
	page.AssertProp("auth.enabled", true)
	page.AssertPropCount("libraries", 0)

	// Logout revokes the server-side session and clears the cookie.
	sessionsBeforeLogout := servicesSessionCount(t, client)
	logout := app.WithoutRedirects().Get("/logout")
	logout.AssertRedirect("/login")
	logout.AssertCookieExpired(access.CookieName)
	afterLogout := app.WithoutRedirects().Get("/")
	if afterLogout.Status != http.StatusSeeOther {
		t.Fatalf("after logout GET / status = %d", afterLogout.Status)
	}
	if count := servicesSessionCount(t, client); count != sessionsBeforeLogout-1 {
		t.Fatalf("sessions after logout = %d, want %d", count, sessionsBeforeLogout-1)
	}
}

func TestFixedAccessKeyFromEnv(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"WAVETWIN_ACCESS_KEY": "test-fixed-key"}))
	if got := authKey(t, client); got != "test-fixed-key" {
		t.Fatalf("access key = %q, want fixed key", got)
	}
	loginWithKey(t, client.NewBrowser(), "test-fixed-key")
	anon := client.NewBrowser()
	res := anon.WithoutRedirects().Get("/")
	if res.Status != http.StatusSeeOther {
		t.Fatalf("unauth GET / status = %d", res.Status)
	}
}

func TestAuthDisabledBypassesGate(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"WAVETWIN_NO_AUTH": "true"}))

	home := client.WithoutRedirects().Get("/")
	if home.Status != http.StatusOK {
		t.Fatalf("auth disabled GET / status = %d", home.Status)
	}
	home.AssertOK().AssertInertia("Home").AssertProp("auth.enabled", false)

	client.Get("/login").AssertRedirect("/").AssertOK()
	client.Get("/logout").AssertRedirect("/").AssertOK()

	// With auth disabled, a ?key= URL is still stripped without creating noise.
	stripped := client.WithoutRedirects().Get("/?key=ignored&browse=%2Ftmp")
	if stripped.Status != http.StatusSeeOther || stripped.Header.Get("Location") != "/?browse=%2Ftmp" {
		t.Fatalf("auth disabled key redirect status=%d location=%q", stripped.Status, stripped.Header.Get("Location"))
	}
}

func TestPublicHealthAndErrors(t *testing.T) {
	client := tests.New(t)

	health := client.GetJSON("/healthz").AssertOK()
	health.AssertJSONPath("status", "ok")

	up := client.Get("/up")
	if up.Status != http.StatusOK {
		t.Fatalf("/up status = %d", up.Status)
	}

	client.GetJSON("/api/version").AssertUnauthorized()

	login(t, client)
	client.GetJSON("/api/version").AssertNotFound().AssertJSONPath("message", "Not Found")
	client.Get("/does-not-exist").AssertNotFound().AssertInertia("Error")
	client.Get("/libraries/unknown-id").AssertNotFound().AssertInertia("Library/NotFound")

	json404 := client.GetJSON("/does-not-exist").AssertNotFound()
	json404.AssertJSONPath("message", "Not Found")
}

func TestLoginAlreadyAuthenticatedRedirectsToNext(t *testing.T) {
	client := tests.New(t)
	key := authKey(t, client)
	res := client.Post("/login", url.Values{"key": {key}, "next": {"/libraries/mine?x=1"}})
	res.AssertRedirect("/libraries/mine?x=1")
	client.Get("/libraries/mine?x=1").AssertNotFound().AssertInertia("Library/NotFound")
	client.Get("/login?next=%2Flibraries%2Fmine").AssertRedirect("/libraries/mine").AssertNotFound()
}

var _ = webtest.New
