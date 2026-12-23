// Package access implements Wave Twin access-key checks, server-side session
// tokens, cookie formatting and safe redirect path handling.
package access

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// CookieName is the session cookie name used by the web UI.
	CookieName = "wavetwin_session"
	// CookieMaxAgeSeconds is the seven day session lifetime.
	CookieMaxAgeSeconds = 7 * 24 * 60 * 60
	// CookieMaxAge is the same lifetime as a duration.
	CookieMaxAge = 7 * 24 * time.Hour
)

// tokenBytes matches Python secrets.token_urlsafe(32).
const tokenBytes = 32

// KeysMatch compares an access key candidate in constant time.
func KeysMatch(candidate string, expected string) bool {
	return hmac.Equal([]byte(candidate), []byte(expected))
}

// GenerateAccessKey returns a random URL-safe access key (43 characters).
func GenerateAccessKey() (string, error) {
	return randomToken()
}

func randomToken() (string, error) {
	buffer := make([]byte, tokenBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

// SessionStore holds server-side session tokens with expiry and revocation.
// All methods are safe for concurrent use.
type SessionStore struct {
	mu       sync.Mutex
	maxAge   float64
	clock    func() time.Time
	sessions map[string]float64
}

// NewSessionStore creates a store with the given lifetime and clock.
// A zero or negative maxAge uses the seven day default; a nil clock uses time.Now.
func NewSessionStore(maxAge time.Duration, clock func() time.Time) *SessionStore {
	seconds := maxAge.Seconds()
	if maxAge <= 0 {
		seconds = float64(CookieMaxAgeSeconds)
	}
	if clock == nil {
		clock = time.Now
	}
	return &SessionStore{
		maxAge:   seconds,
		clock:    clock,
		sessions: make(map[string]float64),
	}
}

// NewDefaultSessionStore creates a store with the seven day lifetime and wall clock.
func NewDefaultSessionStore() *SessionStore {
	return NewSessionStore(CookieMaxAge, time.Now)
}

func (s *SessionStore) nowSeconds() float64 {
	return float64(s.clock().UnixNano()) / 1e9
}

func (s *SessionStore) pruneLocked(now float64) {
	for token, expiry := range s.sessions {
		if expiry <= now {
			delete(s.sessions, token)
		}
	}
}

// Create returns a fresh session token and records its expiry.
func (s *SessionStore) Create() (string, error) {
	token, err := randomToken()
	if err != nil {
		return "", err
	}
	now := s.nowSeconds()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	s.sessions[token] = now + s.maxAge
	return token, nil
}

// IsValid reports whether a token exists, is unexpired and was not revoked.
func (s *SessionStore) IsValid(token string) bool {
	if token == "" {
		return false
	}
	now := s.nowSeconds()
	s.mu.Lock()
	defer s.mu.Unlock()
	expiry, ok := s.sessions[token]
	if !ok {
		return false
	}
	if expiry <= now {
		delete(s.sessions, token)
		return false
	}
	return true
}

// Revoke removes one session token and reports whether it existed.
func (s *SessionStore) Revoke(token string) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[token]; !ok {
		return false
	}
	delete(s.sessions, token)
	return true
}

// Cleanup removes all expired sessions.
func (s *SessionStore) Cleanup() {
	now := s.nowSeconds()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
}

// Count returns the number of stored sessions, including expired ones.
func (s *SessionStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

// CookieValue extracts one named cookie value from a Cookie request header.
// The boolean reports whether the cookie was present.
func CookieValue(cookieHeader string, cookieName string) (string, bool) {
	if cookieHeader == "" {
		return "", false
	}
	for _, part := range strings.Split(cookieHeader, ";") {
		idx := strings.Index(part, "=")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(part[:idx])
		if name == cookieName {
			return strings.TrimSpace(part[idx+1:]), true
		}
	}
	return "", false
}

// HasValidSession reports whether the Cookie header carries a live token.
func HasValidSession(cookieHeader string, sessions *SessionStore, cookieName string) bool {
	value, ok := CookieValue(cookieHeader, cookieName)
	if !ok || value == "" {
		return false
	}
	return sessions.IsValid(value)
}

// BuildSessionCookieWith builds a Set-Cookie header value for the session token.
// clear=true emits an empty value with Max-Age=0.
func BuildSessionCookieWith(token string, cookieName string, clear bool, secure bool, maxAge int) string {
	value := token
	age := maxAge
	if clear {
		value = ""
		age = 0
	}
	header := fmt.Sprintf("%s=%s; HttpOnly; SameSite=Lax; Path=/; Max-Age=%d", cookieName, value, age)
	if secure {
		header += "; Secure"
	}
	return header
}

// BuildSessionCookie returns a Set-Cookie value with the default name and max age.
func BuildSessionCookie(token string, secure bool) string {
	return BuildSessionCookieWith(token, CookieName, false, secure, CookieMaxAgeSeconds)
}

// ClearSessionCookie returns a Set-Cookie value that clears the session cookie.
func ClearSessionCookie(secure bool) string {
	return BuildSessionCookieWith("", CookieName, true, secure, CookieMaxAgeSeconds)
}

// SanitizeNext allows only safe local absolute redirect paths for next targets.
func SanitizeNext(value string) string {
	if value == "" {
		return "/"
	}
	if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") {
		return "/"
	}
	if strings.Contains(value, "\\") {
		return "/"
	}
	for _, r := range value {
		if r < 32 || r == 127 {
			return "/"
		}
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "/"
	}
	if parsed.Scheme != "" || parsed.Host != "" {
		return "/"
	}
	if parsed.Path == "/logout" || parsed.Path == "/login" {
		return "/"
	}
	return value
}

// NormalizeRedirectPath collapses leading slashes to one before sanitizing.
func NormalizeRedirectPath(path string) string {
	if path == "" {
		return "/"
	}
	collapsed := "/" + strings.TrimLeft(path, "/")
	return SanitizeNext(collapsed)
}

// OriginAllowed reports whether an Origin header matches the request Host.
// An empty origin means the header was absent and is allowed.
func OriginAllowed(origin string, host string) bool {
	if origin == "" {
		return true
	}
	if host == "" {
		return false
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsedOrigin.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if parsedOrigin.User != nil {
		return false
	}
	if parsedOrigin.Path != "" && parsedOrigin.Path != "/" {
		return false
	}
	if parsedOrigin.RawQuery != "" || parsedOrigin.Fragment != "" {
		return false
	}
	originHostname := parsedOrigin.Hostname()
	if originHostname == "" {
		return false
	}
	defaultPort := "80"
	if scheme == "https" {
		defaultPort = "443"
	}
	originPort := parsedOrigin.Port()
	if originPort == "" {
		originPort = defaultPort
	}
	parsedHost, err := url.Parse("//" + host)
	if err != nil {
		return false
	}
	hostHostname := parsedHost.Hostname()
	if hostHostname == "" {
		return false
	}
	hostPort := parsedHost.Port()
	if hostPort == "" {
		hostPort = defaultPort
	}
	return strings.EqualFold(originHostname, hostHostname) && originPort == hostPort
}

// IsHTTPS reports whether the request scheme or first X-Forwarded-Proto value is https.
func IsHTTPS(scheme string, forwardedProto string) bool {
	if strings.EqualFold(scheme, "https") {
		return true
	}
	if forwardedProto == "" {
		return false
	}
	first := forwardedProto
	if idx := strings.Index(first, ","); idx >= 0 {
		first = first[:idx]
	}
	return strings.EqualFold(strings.TrimSpace(first), "https")
}

// ErrEmptyKey is reserved for callers that reject empty access keys.
var ErrEmptyKey = errors.New("access key must not be empty")
