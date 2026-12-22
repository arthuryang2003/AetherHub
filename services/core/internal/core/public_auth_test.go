package core

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublicBearerLifecycleAndSSE(t *testing.T) {
	path, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	if err := accounts.grantInitialPoints(context.Background(), f.store, f.at); err != nil {
		t.Fatal(err)
	}
	const origin = "https://192.0.2.10:18443"
	public := (&API{Engine: f.engine, Origin: origin, PrivateAccounts: accounts, PublicBearer: true}).Handler()
	private := (&API{Engine: f.engine, Origin: "http://localhost:17300", PrivateAccounts: accounts}).Handler()
	const body = `{"username":"operator-a","password":"test-private-password"}`
	expect(t, req(public, "POST", "/api/session", nil, body, nil), 403)
	expect(t, req(public, "POST", "/api/session", nil, body, map[string]string{"Origin": "https://192.0.2.10"}), 403)
	dup := httptest.NewRequest("POST", "/api/session", strings.NewReader(body))
	dup.Header.Add("Origin", origin)
	dup.Header.Add("Origin", origin)
	dupResult := httptest.NewRecorder()
	public.ServeHTTP(dupResult, dup)
	expect(t, dupResult, 403)
	caps := unpack[map[string]any](t, req(public, "GET", "/api/capabilities", nil, "", nil))
	if caps["demo_accounts_enabled"] != false || caps["auth_mode"] != authModePublicBearer {
		t.Fatal("incorrect public authentication capability")
	}
	login := func() string {
		w := req(public, "POST", "/api/session", nil, body, map[string]string{"Origin": origin, "Cookie": "other_site=ignored"})
		expect(t, w, 200)
		v := unpack[struct {
			Token   string    `json:"session_token"`
			Expires time.Time `json:"expires_at"`
		}](t, w)
		if !strings.HasPrefix(v.Token, "ab_") || len(v.Token) != 51 || !v.Expires.Equal(f.at.Add(15*time.Minute)) || len(w.Result().Cookies()) != 0 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal("incorrect opaque short-lived bearer session response")
		}
		return v.Token
	}
	token := login()
	auth := map[string]string{"Authorization": "Bearer " + token}
	mut := map[string]string{"Authorization": auth["Authorization"], "Origin": origin}
	expect(t, req(public, "GET", "/api/session", nil, "", nil), 401)
	for _, name := range []string{cookieName, httpsCookieName} {
		expect(t, req(public, "GET", "/api/session", &http.Cookie{Name: name, Value: token}, "", nil), 401)
	}
	expect(t, req(public, "GET", "/api/session?session_token="+token, nil, "", nil), 401)
	expect(t, req(private, "GET", "/api/session", nil, "", auth), 401)
	privateLogin := req(private, "POST", "/api/session", nil, body, nil)
	expect(t, privateLogin, 200)
	cookie := privateLogin.Result().Cookies()[0]
	expect(t, req(public, "GET", "/api/session", cookie, "", map[string]string{"Authorization": "Bearer " + cookie.Value}), 401)
	dup = httptest.NewRequest("GET", "/api/session", nil)
	dup.Header.Add("Authorization", auth["Authorization"])
	dup.Header.Add("Authorization", auth["Authorization"])
	dupResult = httptest.NewRecorder()
	public.ServeHTTP(dupResult, dup)
	expect(t, dupResult, 401)
	w := req(public, "GET", "/api/session", nil, "", auth)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), "session_token") || len(w.Result().Cookies()) != 0 {
		t.Fatal("GET echoed a credential")
	}
	expect(t, req(public, "GET", "/api/session", nil, "", map[string]string{"Authorization": auth["Authorization"], "Origin": "https://192.0.2.10"}), 403)
	expect(t, req(public, "POST", "/api/instances", nil, `{}`, auth), 403)
	w = req(public, "POST", "/api/instances", nil, `{"app_id":"digital-human","name":"Synthetic fixture","config":{}}`, mut)
	expect(t, w, 201)
	i := unpack[Instance](t, w).ID
	mut["Idempotency-Key"] = "sse-fixture"
	w = req(public, "POST", "/api/runs", nil, `{"instance_id":"`+i+`","budget_points":8,"mode":"demo","permissions":[]}`, mut)
	expect(t, w, 201)
	r := unpack[runView](t, w)
	defer func() { expect(t, req(private, "GET", "/api/session", cookie, "", nil), 200) }()
	func() {
		s := httptest.NewServer(public)
		defer s.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "GET", s.URL+"/api/runs/"+r.ID+"/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", auth["Authorization"])
		resp, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		lines := bufio.NewScanner(resp.Body)
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") || len(resp.Cookies()) != 0 || !lines.Scan() || lines.Text() != "event: snapshot" || !lines.Scan() || !strings.Contains(lines.Text(), r.ID) || strings.Contains(lines.Text(), token) {
			t.Fatal("invalid private bearer SSE snapshot")
		}
	}()
	w = req(public, "DELETE", "/api/session", nil, "", mut)
	expect(t, w, 204)
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("bearer sign-out sent a cookie")
	}
	expect(t, req(public, "GET", "/api/session", nil, "", auth), 401)
	token = login()
	f.at = f.at.Add(15 * time.Minute)
	expect(t, req(public, "GET", "/api/session", nil, "", map[string]string{"Authorization": "Bearer " + token}), 401)
}

func TestPublicBearerRequiresExplicitPrivateHTTPS(t *testing.T) {
	t.Setenv("CORE_AUTH_MODE", authModePublicBearer)
	t.Setenv("CORE_MODE", modeDemo)
	if _, err := loadCoreConfig("api"); err == nil || !strings.Contains(err.Error(), "CORE_MODE=private") {
		t.Fatal("public bearer accepted demo API")
	}
	path, _ := testPrivateAccounts(t)
	t.Setenv("CORE_MODE", modePrivate)
	t.Setenv("CORE_ACCOUNTS_FILE", path)
	t.Setenv("DATABASE_URL", "postgresql://preview.local/example")
	t.Setenv("CORE_ADDR", "127.0.0.1:8080")
	t.Setenv("HOPSAPI_API_KEY_FILE", "")
	t.Setenv("K1KN_API_KEY_FILE", "")
	t.Setenv("PLATFORM_ORIGIN", "http://localhost:17300")
	if _, err := loadCoreConfig("api"); err == nil || !strings.Contains(err.Error(), "HTTPS PLATFORM_ORIGIN") {
		t.Fatal("public bearer accepted HTTP")
	}
	t.Setenv("PLATFORM_ORIGIN", "https://192.0.2.10:18443")
	if cfg, err := loadCoreConfig("api"); err != nil || !cfg.publicBearer || cfg.accounts == nil {
		t.Fatalf("valid public bearer config failed: %v", err)
	}
}
