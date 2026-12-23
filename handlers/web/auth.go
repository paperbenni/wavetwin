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

// RequireAccess enforces the access-key session on protected routes and
// handles ?key= auto-unlock links.
type RequireAccess struct{}

func (RequireAccess) Handle(r *fw.Request, next fw.Next) *fw.Response {
	svc := services.From(r)
	if !svc.AuthEnabled() {
		return next(r)
	}
	switch r.Route().Name {
	case "", "login", "login.store", "logout":
		return next(r)
	}

	if r.Method == http.MethodGet {
		if values, ok := r.URL.Query()["key"]; ok {
			candidate := ""
			if len(values) > 0 {
				candidate = values[0]
			}
			if candidate != "" {
				expected, err := svc.AccessKey()
				if err != nil {
					return renderErrorPage(r, http.StatusInternalServerError, "The access key is not available for this server.")
				}
				if access.KeysMatch(candidate, expected) {
					token, err := svc.Sessions().Create()
					if err != nil {
						return renderErrorPage(r, http.StatusInternalServerError, "Could not start a session. Try again.")
					}
					target := targetWithoutKey(r)
					return fw.Redirect(target).
						WithStatus(http.StatusSeeOther).
						WithCookie(newSessionCookie(r, token))
				}
			}
		}
	}

	if hasValidSession(r, svc) {
		return next(r)
	}

	if wantsUnauthorizedJSON(r) {
		return fw.JSON(map[string]string{"message": "Unauthorized"}).
			WithStatus(http.StatusUnauthorized)
	}

	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		nextPath := access.SanitizeNext(r.URL.RequestURI())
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
	return r.ExpectsJSON() || r.WantsJSON()
}

func targetWithoutKey(r *fw.Request) string {
	parts := strings.Split(r.URL.RawQuery, "&")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		name, _, _ := strings.Cut(part, "=")
		decoded, err := url.QueryUnescape(name)
		if err != nil {
			decoded = name
		}
		if decoded == "key" {
			continue
		}
		kept = append(kept, part)
	}
	candidate := *r.URL
	candidate.RawQuery = strings.Join(kept, "&")
	return access.SanitizeNext(candidate.RequestURI())
}

func secureRequest(r *fw.Request) bool {
	if r.TLS != nil || r.IsSecure() {
		return true
	}
	return access.IsHTTPS(r.URL.Scheme, r.Header.Get("X-Forwarded-Proto"))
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
	next := access.SanitizeNext(r.URL.Query().Get("next"))
	if hasValidSession(r, svc) {
		return fw.Redirect(next).WithStatus(http.StatusSeeOther)
	}
	return renderLogin(r, next, "", http.StatusOK)
}

// LoginStore checks the submitted access key and starts a server-side session.
func LoginStore(r *fw.Request) *fw.Response {
	svc := services.From(r)
	if !svc.AuthEnabled() {
		return fw.Redirect("/").WithStatus(http.StatusSeeOther)
	}

	var form loginForm
	if err := r.BindInto(&form); err != nil {
		next := access.SanitizeNext(r.URL.Query().Get("next"))
		return renderLogin(r, next, "invalid_key", http.StatusUnauthorized)
	}
	next := access.SanitizeNext(form.Next)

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
