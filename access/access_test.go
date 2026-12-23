package access

import (
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestSessionStoreExpiryAndRevocation(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1700000000, 0)}
	store := NewSessionStore(CookieMaxAge, clock.Now)
	token, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 43 || strings.ContainsAny(token, "+/=") {
		t.Fatalf("unexpected token %q", token)
	}
	if !store.IsValid(token) {
		t.Fatal("fresh token should be valid")
	}
	if store.IsValid("") || store.IsValid("unknown") {
		t.Fatal("unknown tokens must be invalid")
	}
	clock.Advance(7*24*time.Hour - time.Second)
	if !store.IsValid(token) {
		t.Fatal("token should still be valid before expiry")
	}
	clock.Advance(time.Second)
	if store.IsValid(token) {
		t.Fatal("token should expire after seven days")
	}
	token2, _ := store.Create()
	if !store.Revoke(token2) {
		t.Fatal("revoke should report true for existing token")
	}
	if store.Revoke(token2) {
		t.Fatal("second revoke should report false")
	}
	if store.IsValid(token2) {
		t.Fatal("revoked token must be invalid")
	}
}

func TestSessionStoreThreadSafetyAndCleanup(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1700000000, 0)}
	store := NewSessionStore(time.Minute, clock.Now)
	var wg sync.WaitGroup
	tokens := make(chan string, 100)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				token, err := store.Create()
				if err != nil {
					t.Errorf("create: %v", err)
					return
				}
				if !store.IsValid(token) {
					t.Errorf("fresh token invalid")
				}
				tokens <- token
			}
		}()
	}
	wg.Wait()
	close(tokens)
	clock.Advance(2 * time.Minute)
	store.Cleanup()
	if store.Count() != 0 {
		t.Fatalf("expected expired sessions pruned, got %d", store.Count())
	}
}

func TestKeysMatch(t *testing.T) {
	if !KeysMatch("secret-key", "secret-key") {
		t.Fatal("identical keys should match")
	}
	if KeysMatch("secret-key", "secret-kez") || KeysMatch("", "secret") || KeysMatch("secret", "") {
		t.Fatal("different keys must not match")
	}
	key, err := GenerateAccessKey()
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 43 || strings.ContainsAny(key, "+/=") {
		t.Fatalf("unexpected generated key %q", key)
	}
	key2, _ := GenerateAccessKey()
	if key == key2 {
		t.Fatal("generated keys should be unique")
	}
}

func TestCookieParsingAndBuilders(t *testing.T) {
	header := "a=1; wavetwin_session = token-abc ; other=x=y"
	value, ok := CookieValue(header, CookieName)
	if !ok || value != "token-abc" {
		t.Fatalf("cookie value got %q %v", value, ok)
	}
	if value, ok := CookieValue(header, "missing"); ok || value != "" {
		t.Fatalf("missing cookie got %q %v", value, ok)
	}
	if _, ok := CookieValue("malformed", CookieName); ok {
		t.Fatal("malformed header should not find cookie")
	}
	cookie := BuildSessionCookie("tok", false)
	if cookie != "wavetwin_session=tok; HttpOnly; SameSite=Lax; Path=/; Max-Age=604800" {
		t.Fatalf("unexpected cookie %q", cookie)
	}
	if !strings.HasSuffix(BuildSessionCookie("tok", true), "; Secure") {
		t.Fatal("secure cookie flag missing")
	}
	cleared := ClearSessionCookie(false)
	if !strings.Contains(cleared, "wavetwin_session=;") || !strings.Contains(cleared, "Max-Age=0") {
		t.Fatalf("unexpected clear cookie %q", cleared)
	}
	if strings.Contains(cleared, "Secure") {
		t.Fatal("clear cookie should not be secure by default")
	}
	custom := BuildSessionCookieWith("tok", "other", false, true, 60)
	if custom != "other=tok; HttpOnly; SameSite=Lax; Path=/; Max-Age=60; Secure" {
		t.Fatalf("unexpected custom cookie %q", custom)
	}
	clock := &fakeClock{now: time.Unix(1700000000, 0)}
	store := NewSessionStore(time.Hour, clock.Now)
	token, _ := store.Create()
	if !HasValidSession("x=1; "+CookieName+"="+token, store, CookieName) {
		t.Fatal("valid cookie should pass")
	}
	if HasValidSession("x=1", store, CookieName) {
		t.Fatal("absent cookie should fail")
	}
	store.Revoke(token)
	if HasValidSession(CookieName+"="+token, store, CookieName) {
		t.Fatal("revoked cookie should fail")
	}
}

func TestSanitizeNext(t *testing.T) {
	allowed := []string{
		"/",
		"/libraries/abc",
		"/libraries/abc?x=1&y=2",
		"/libraries/abc/removals/token?tab=1",
		"/false-positives",
		"/logout/extra",
	}
	for _, value := range allowed {
		if got := SanitizeNext(value); got != value {
			t.Errorf("SanitizeNext(%q) = %q, want unchanged", value, got)
		}
	}
	rejected := []string{
		"",
		"https://evil.example/",
		"//evil.example/",
		"///evil.example/",
		"/\\evil.example/",
		"/libraries\\x",
		"libraries/abc",
		"/libraries/abc\nSet-Cookie: x",
		"/libraries/abc\x00",
		"/libraries/abc\x7f",
		"/logout",
		"/logout?x=1",
	}
	for _, value := range rejected {
		if got := SanitizeNext(value); got != "/" {
			t.Errorf("SanitizeNext(%q) = %q, want /", value, got)
		}
	}
	if got := NormalizeRedirectPath("//evil.example/?key=K&x=1"); got != "/evil.example/?key=K&x=1" {
		t.Fatalf("normalize protocol-relative got %q", got)
	}
	if got := NormalizeRedirectPath("///libraries/x?y=1"); got != "/libraries/x?y=1" {
		t.Fatalf("normalize triple slash got %q", got)
	}
	if got := NormalizeRedirectPath(""); got != "/" {
		t.Fatalf("normalize empty got %q", got)
	}
	if got := NormalizeRedirectPath("logout"); got != "/" {
		t.Fatalf("normalize plain logout got %q", got)
	}
	if got := NormalizeRedirectPath("libraries/x?y=1"); got != "/libraries/x?y=1" {
		t.Fatalf("normalize relative got %q", got)
	}
}

func TestOriginAllowedAndHTTPS(t *testing.T) {
	cases := []struct {
		origin string
		host   string
		want   bool
	}{
		{"", "example.test", true},
		{"http://example.test", "example.test", true},
		{"http://example.test:80", "example.test", true},
		{"https://example.test", "example.test:443", true},
		{"https://EXAMPLE.test", "example.test", true},
		{"http://example.test:8080", "example.test:8080", true},
		{"http://example.test:8080", "example.test", false},
		{"https://example.test", "example.test", true},
		{"https://evil.test", "example.test", false},
		{"http://user@example.test", "example.test", false},
		{"http://example.test/path", "example.test", false},
		{"http://example.test?q=1", "example.test", false},
		{"ftp://example.test", "example.test", false},
		{"http://example.test/", "example.test", true},
		{"http://example.test", "", false},
	}
	for _, tc := range cases {
		if got := OriginAllowed(tc.origin, tc.host); got != tc.want {
			t.Errorf("OriginAllowed(%q, %q) = %v want %v", tc.origin, tc.host, got, tc.want)
		}
	}
	if !IsHTTPS("https", "") || IsHTTPS("http", "") || IsHTTPS("ws", "") {
		t.Fatal("scheme https detection failed")
	}
	if !IsHTTPS("http", "https") || !IsHTTPS("http", "HTTPS, http") || IsHTTPS("http", "http, https") {
		t.Fatal("forwarded proto detection failed")
	}
}
