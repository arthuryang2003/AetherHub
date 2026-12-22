package core

import (
	"bytes"
	"log"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestPrivateLoginRateLimitAndAuditShape(t *testing.T) {
	var audit bytes.Buffer
	initialWriter := log.Writer()
	log.SetOutput(&audit)
	t.Cleanup(func() { log.SetOutput(initialWriter) })
	path, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	h := (&API{Engine: f.engine, Origin: "https://example.invalid", PrivateAccounts: accounts}).Handler()
	bad := `{"username":"operator-a","password":"wrong"}`
	good := `{"username":"operator-a","password":"test-private-password"}`
	for range privateLoginPerBucket {
		expect(t, req(h, "POST", "/api/session", nil, bad, nil), http.StatusUnauthorized)
	}
	w := req(h, "POST", "/api/session", nil, good, map[string]string{"X-Forwarded-For": "203.0.113.2"})
	expect(t, w, http.StatusTooManyRequests)
	if w.Header().Get("Retry-After") == "" || len(w.Result().Cookies()) != 0 || !strings.Contains(w.Body.String(), "login_limited") {
		t.Fatal("throttled response malformed")
	}
	for range 6 {
		expect(t, req(h, "POST", "/api/session", nil, good, nil), http.StatusTooManyRequests)
	}
	f.at = f.at.Add(privateLoginWindow)
	expect(t, req(h, "POST", "/api/session", nil, good, nil), http.StatusOK)
	text := audit.String()
	if strings.Count(text, "outcome=limited") != 2 || !strings.Contains(text, "outcome=accepted") || !strings.Contains(text, "outcome=denied") || strings.Contains(text, "operator-a") || strings.Contains(text, "test-private-password") || strings.Contains(text, "203.0.113.2") {
		t.Fatal("audit was not sampled or contained caller data")
	}
}

func TestHTTPSUsesOnlyUniqueSecureSessionCookie(t *testing.T) {
	path, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	h := (&API{Engine: f.engine, Origin: "https://preview.example:18443", PrivateAccounts: accounts}).Handler()
	body := `{"username":"operator-a","password":"test-private-password"}`
	expect(t, req(h, "POST", "/api/session", nil, body, map[string]string{"Origin": "https://preview.example"}), http.StatusForbidden)
	w := req(h, "POST", "/api/session", nil, body, map[string]string{"Origin": "https://preview.example:18443"})
	expect(t, w, http.StatusOK)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("wrong session cookie count")
	}
	s := cookies[0]
	if s.Name != "__Host-aetherhub_session" || !s.Secure || !s.HttpOnly || s.Path != "/" || s.Domain != "" || s.SameSite != http.SameSiteLaxMode {
		t.Fatal("HTTPS cookie not host-only and Secure")
	}
	legacy := &http.Cookie{Name: "aether_session", Value: s.Value}
	expect(t, req(h, "GET", "/api/session", legacy, "", nil), http.StatusUnauthorized)
	expect(t, req(h, "GET", "/api/session", nil, "", map[string]string{"Cookie": "other_site=ignored; " + s.Name + "=" + s.Value}), http.StatusOK)
	expect(t, req(h, "GET", "/api/session", nil, "", map[string]string{"Cookie": s.Name + "=" + s.Value + "; " + s.Name + "=" + s.Value}), http.StatusUnauthorized)
	expect(t, req(h, "DELETE", "/api/session", s, "", map[string]string{"Origin": "https://preview.example"}), http.StatusForbidden)
	expect(t, req(h, "GET", "/api/session", s, "", nil), http.StatusOK)
}

func TestPrivateSessionRevokedByCredentialRotationOrRemoval(t *testing.T) {
	path, entries := testPrivateAccounts(t)
	// Distinct user in the same tenant must not keep the first user's session valid.
	entries[1].Tenant, entries[1].Name = entries[0].Tenant, entries[0].Name
	writeTestAccounts(t, path, entries)
	f := setup(t, nil)
	handler := func() http.Handler {
		accounts, err := readAccounts(path)
		if err != nil {
			t.Fatal(err)
		}
		return (&API{Engine: f.engine, Origin: "https://example.invalid", PrivateAccounts: accounts}).Handler()
	}
	h := handler()
	w := req(h, "POST", "/api/session", nil, `{"username":"operator-a","password":"test-private-password"}`, nil)
	expect(t, w, http.StatusOK)
	cookie := w.Result().Cookies()[0]
	expect(t, req(handler(), "GET", "/api/session", cookie, "", nil), http.StatusOK)
	hash, err := bcrypt.GenerateFromPassword([]byte("new-fixture-password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	entries[0].PasswordHash = string(hash)
	writeTestAccounts(t, path, entries)
	expect(t, req(handler(), "GET", "/api/session", cookie, "", nil), http.StatusUnauthorized)
	w = req(handler(), "POST", "/api/session", nil, `{"username":"operator-a","password":"new-fixture-password"}`, nil)
	expect(t, w, http.StatusOK)
	cookie = w.Result().Cookies()[0]
	writeTestAccounts(t, path, entries[1:])
	expect(t, req(handler(), "GET", "/api/session", cookie, "", nil), http.StatusUnauthorized)
}
