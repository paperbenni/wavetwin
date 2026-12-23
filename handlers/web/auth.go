package web

import (
	"net/http"
	"net/url"
	"strings"

	"go.laravel.com/cookie"
	"go.laravel.com/inertia"
	fw "go.laravel.com/web"

	"app/access"
	"app/services"
)

// isPublicRoute is the explicit allowlist of routes that never require an
// access session. The unnamed fallback route is intentionally not included.
func isPublicRoute(r *fw.Request) bool {
	switch r.Route().Name {
	case "login", "login.store", "logout", "healthz":
		return true
	}
	return false
}

// HandleAccessKey handles ?key= links before the framework session starts so
// the key never enters session storage, WAL, previous_url or Inertia URLs.
type HandleAccessKey struct{}

type rawQueryInfo struct {
	cleaned   string
	hasKey    bool
	key       string
	keyUsable bool
	dirty     bool
}

// parseRawQuery parses the raw query independently of net/url's ParseQuery so
// semicolon separators, percent-encoded names/values and malformed segments are
// still detected, stripped and rebuilt safely. Semicolons and ampersands both
// separate pairs, matching browser/query-string conventional handling rather
// than the stricter url.ParseQuery behavior that drops such segments.
func parseRawQuery(raw string) rawQueryInfo {
	values := url.Values{}
	var keys []string
	keyMalformed := false
	dirty := false
	for _, segment := range strings.FieldsFunc(raw, func(r rune) bool { return r == '&' || r == ';' }) {
		rawName, rawValue, _ := strings.Cut(segment, "=")
		name, err := url.QueryUnescape(rawName)
		if err != nil {
			// Drop malformed segments entirely so raw key material can never
			// survive in the cleaned query.
			dirty = true
			continue
		}
		value, valueErr := url.QueryUnescape(rawValue)
		if strings.EqualFold(name, "key") {
			if valueErr != nil {
				keyMalformed = true
				dirty = true
				continue
			}
			keys = append(keys, value)
			continue
		}
		if valueErr != nil {
			dirty = true
			continue
		}
		values.Add(name, value)
	}
	result := rawQueryInfo{cleaned: values.Encode(), dirty: dirty}
	if len(keys) > 0 || keyMalformed {
		result.hasKey = true
	}
	if len(keys) > 0 && !keyMalformed {
		result.key = keys[0]
		result.keyUsable = true
		for _, key := range keys[1:] {
			if key != result.key {
				result.keyUsable = false
				break
			}
		}
	}
	return result
}

func (HandleAccessKey) Handle(r *fw.Request, next fw.Next) *fw.Response {
	parsed := parseRawQuery(r.URL.RawQuery)
	if !parsed.hasKey && !parsed.dirty {
		return next(r)
	}

	// Rewrite the URL before anything else sees it: sessions, Inertia props,
	// redirects, handlers and logs must only ever observe the clean query.
	stripped := *r.URL
	stripped.RawQuery = parsed.cleaned
	r.URL = &stripped
	r.RequestURI = stripped.RequestURI()
	if !parsed.hasKey {
		return next(r)
	}
	svc := services.From(r)

	// For non-GET/HEAD requests, strip the key from the URL and continue so it
	// cannot leak into framework sessions, logs or error pages.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return next(r)
	}

	target := targetWithoutKey(r)
	if !svc.AuthEnabled() {
		return fw.Redirect(target).WithStatus(http.StatusSeeOther)
	}

	if parsed.keyUsable && parsed.key != "" {
		expected, err := svc.AccessKey()
		if err != nil {
			return renderErrorPage(r, http.StatusInternalServerError, "The access key is not available for this server.")
		}
		if access.KeysMatch(parsed.key, expected) {
			token, err := svc.Sessions().Create()
			if err != nil {
				return renderErrorPage(r, http.StatusInternalServerError, "Could not start a session. Try again.")
			}
			return fw.Redirect(target).
				WithStatus(http.StatusSeeOther).
				WithCookie(newSessionCookie(r, token))
		}
	}

	if hasValidSession(r, svc) {
		return fw.Redirect(target).WithStatus(http.StatusSeeOther)
	}
	if wantsUnauthorizedJSON(r) {
		return fw.JSON(map[string]string{"message": "Unauthorized"}).
			WithStatus(http.StatusUnauthorized)
	}
	nextPath := sanitizeNextNoKey(target)
	return fw.Redirect("/login?error=invalid_key&next=" + url.QueryEscape(nextPath)).
		WithStatus(http.StatusSeeOther)
}

// RequireAccess enforces the access-key session on protected routes.
type RequireAccess struct{}

func (RequireAccess) Handle(r *fw.Request, next fw.Next) *fw.Response {
	svc := services.From(r)
	if !svc.AuthEnabled() {
		return next(r)
	}
	if isPublicRoute(r) {
		return next(r)
	}
	if hasValidSession(r, svc) {
		return next(r)
	}

	if wantsUnauthorizedJSON(r) {
		return fw.JSON(map[string]string{"message": "Unauthorized"}).
			WithStatus(http.StatusUnauthorized)
	}

	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		nextPath := sanitizeNextNoKey(r.URL.RequestURI())
		return fw.Redirect("/login?next=" + url.QueryEscape(nextPath)).
			WithStatus(http.StatusSeeOther)
	}

	return fw.Redirect("/login").WithStatus(http.StatusSeeOther)
}

func hasValidSession(r *fw.Request, svc *services.Services) bool {
	token := r.CookieValue(access.CookieName)
	if token == "" {
		return false
	}
	return svc.Sessions().IsValid(token)
}

func wantsUnauthorizedJSON(r *fw.Request) bool {
	if r.Header.Get("X-Inertia") != "" {
		return true
	}
	if r.RouteIs("libraries.tracks.audio") {
		return true
	}
	if strings.HasSuffix(strings.TrimSuffix(r.URL.Path, "/"), "/audio") {
		return true
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		return true
	}
	return r.ExpectsJSON() || r.WantsJSON()
}

func queryWithoutKey(raw string) string {
	return parseRawQuery(raw).cleaned
}

func targetWithoutKey(r *fw.Request) string {
	candidate := *r.URL
	candidate.RawQuery = queryWithoutKey(r.URL.RawQuery)
	return access.SanitizeNext(candidate.RequestURI())
}

func sanitizeNextNoKey(raw string) string {
	safe := access.SanitizeNext(raw)
	parsed, err := url.Parse(safe)
	if err != nil || parsed.RawQuery == "" {
		return safe
	}
	parsedQuery := parseRawQuery(parsed.RawQuery)
	if !parsedQuery.hasKey && !parsedQuery.dirty {
		return safe
	}
	parsed.RawQuery = parsedQuery.cleaned
	return access.SanitizeNext(parsed.RequestURI())
}

func secureRequest(r *fw.Request) bool {
	return r.TLS != nil || r.IsSecure()
}

func newSessionCookie(r *fw.Request, token string) *http.Cookie {
	c := cookie.New(access.CookieName, token, access.CookieMaxAge)
	c.Path = "/"
	c.SameSite = http.SameSiteLaxMode
	c.HttpOnly = true
	if secureRequest(r) {
		c.Secure = true
	}
	return c
}

func clearSessionCookie(r *fw.Request) *http.Cookie {
	c := cookie.Forget(access.CookieName)
	c.Path = "/"
	c.SameSite = http.SameSiteLaxMode
	c.HttpOnly = true
	if secureRequest(r) {
		c.Secure = true
	}
	return c
}

type loginForm struct {
	Key  string `json:"key"`
	Next string `json:"next"`
}

func renderLogin(r *fw.Request, next string, errorValue string, status int) *fw.Response {
	props := inertia.Props{"next": next}
	if errorValue != "" {
		props["error"] = errorValue
	}
	return inertia.Render("Auth/Login", props).WithStatus(status)
}

// LoginShow renders the access-key form, or redirects when already unlocked.
func LoginShow(r *fw.Request) *fw.Response {
	svc := services.From(r)
	if !svc.AuthEnabled() {
		return fw.Redirect("/").WithStatus(http.StatusSeeOther)
	}
	next := sanitizeNextNoKey(r.URL.Query().Get("next"))
	errorValue := ""
	if r.URL.Query().Get("error") == "invalid_key" {
		errorValue = "invalid_key"
	}
	if hasValidSession(r, svc) {
		return fw.Redirect(next).WithStatus(http.StatusSeeOther)
	}
	return renderLogin(r, next, errorValue, http.StatusOK)
}

// LoginStore checks the submitted access key and starts a server-side session.
func LoginStore(r *fw.Request) *fw.Response {
	svc := services.From(r)
	if !svc.AuthEnabled() {
		return fw.Redirect("/").WithStatus(http.StatusSeeOther)
	}

	var form loginForm
	if err := r.BindInto(&form); err != nil {
		next := sanitizeNextNoKey(r.URL.Query().Get("next"))
		return renderLogin(r, next, "invalid_key", http.StatusUnauthorized)
	}
	next := sanitizeNextNoKey(form.Next)

	expected, keyErr := svc.AccessKey()
	if keyErr != nil || form.Key == "" || !access.KeysMatch(form.Key, expected) {
		return renderLogin(r, next, "invalid_key", http.StatusUnauthorized)
	}

	token, err := svc.Sessions().Create()
	if err != nil {
		return renderErrorPage(r, http.StatusInternalServerError, "Could not start a session. Try again.")
	}

	return fw.Redirect(next).
		WithStatus(http.StatusSeeOther).
		WithCookie(newSessionCookie(r, token))
}

// Logout revokes the current access session and clears its cookie.
func Logout(r *fw.Request) *fw.Response {
	svc := services.From(r)
	if token := r.CookieValue(access.CookieName); token != "" {
		svc.Sessions().Revoke(token)
	}
	target := "/login"
	if !svc.AuthEnabled() {
		target = "/"
	}
	return fw.Redirect(target).
		WithStatus(http.StatusSeeOther).
		WithCookie(clearSessionCookie(r))
}
