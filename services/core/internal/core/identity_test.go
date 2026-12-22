package core

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func testPrivateAccounts(t *testing.T) (string, []account) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("test-private-password"), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	entries := []account{
		{Username: "operator-a", Tenant: "private-a", Name: "Operator A", PasswordHash: string(hash), InitialPoints: 1234},
		{Username: "operator-b", Tenant: "private-b", Name: "Operator B", PasswordHash: string(hash)},
	}
	path := filepath.Join(t.TempDir(), "accounts.json")
	writeTestAccounts(t, path, entries)
	return path, entries
}

func writeTestAccounts(t *testing.T, path string, entries []account) {
	t.Helper()
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateAccountsIsolationAndGrants(t *testing.T) {
	path, entries := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, nil)
	ctx := context.Background()
	if err := accounts.grantInitialPoints(ctx, f.store, f.at); err != nil {
		t.Fatal(err)
	}
	entries[0].InitialPoints++
	writeTestAccounts(t, path, entries)
	accounts, err = readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.grantInitialPoints(ctx, f.store, f.at); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Read(ctx, func(s *State) error {
		if len(s.Ledger) != 1 || s.Ledger[0].Amount != 1234 || s.Ledger[0].Type != "credit" || s.Ledger[0].Tenant != "private-a" {
			t.Fatalf("expected one durable preview grant, got %+v", s.Ledger)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := (&API{Engine: f.engine, Origin: "https://preview.example", PrivateAccounts: accounts}).Handler()
	demoCookie := login(t, f.h, "merchant-a")
	expect(t, req(h, "GET", "/api/session", demoCookie, "", nil), http.StatusUnauthorized)
	expect(t, req(h, "POST", "/api/session", nil, `{"username":"merchant-a","password":"merchant-a-demo"}`, nil), http.StatusUnauthorized)
	expect(t, req(h, "POST", "/api/session", nil, `{"username":"operator-a","password":"wrong"}`, nil), http.StatusUnauthorized)
	capabilities := req(h, "GET", "/api/capabilities", nil, "", nil)
	expect(t, capabilities, http.StatusOK)
	if caps := unpack[map[string]any](t, capabilities); caps["demo_accounts_enabled"] != false || caps["auth_mode"] != authModeCookie {
		t.Fatal("private API advertised demo accounts")
	}
	var cookies []*http.Cookie
	for i, user := range []string{"operator-a", "operator-b"} {
		w := req(h, "POST", "/api/session", nil, `{"username":"`+user+`","password":"test-private-password"}`, nil)
		expect(t, w, http.StatusOK)
		session := unpack[map[string]any](t, w)
		want := []float64{1234, 0}[i]
		if session["balance_points"] != want || session["available_points"] != want || session["unit"] != "points" || session["demo"] != false || session["balance_cents"] != nil {
			t.Fatalf("unexpected private session: %+v", session)
		}
		set := w.Result().Cookies()
		if len(set) != 1 || !set[0].HttpOnly || !set[0].Secure || set[0].SameSite != http.SameSiteLaxMode || set[0].Domain != "" {
			t.Fatalf("unexpected private cookie: %v", set)
		}
		cookies = append(cookies, set[0])
	}
	expect(t, req(f.h, "GET", "/api/session", cookies[0], "", nil), http.StatusUnauthorized)
	id := instance(t, h, cookies[0], "digital-human")
	expect(t, req(h, "GET", "/api/instances/"+id, cookies[1], "", map[string]string{"X-Tenant-ID": "private-a"}), http.StatusNotFound)
	for _, c := range cookies {
		w := req(h, "GET", "/api/runtime", c, "", nil)
		expect(t, w, http.StatusOK)
		flags := unpack[map[string]any](t, w)
		for _, field := range []string{"live_available", "gpu_trial_available", "k1kn_available", "hopsapi_available"} {
			if value, exists := flags[field]; !exists || value != false {
				t.Fatalf("runtime must fail closed: %+v", flags)
			}
		}
	}
	w := req(h, "GET", "/api/payment/providers", cookies[0], "", nil)
	expect(t, w, http.StatusOK)
	providers := unpack[struct {
		Items []paymentProvider `json:"items"`
	}](t, w)
	if len(providers.Items) != 3 {
		t.Fatal("missing provider status")
	}
	for i, p := range providers.Items {
		if p.ID != []string{"wechat_pay", "alipay", "usdc"}[i] || p.Available || p.Reason == "" {
			t.Fatalf("payment provider must fail closed: %+v", p)
		}
	}
	expect(t, req(h, "POST", "/api/payment/wechat_pay/callback", nil, `{}`, nil), http.StatusNotFound)
	expect(t, req(h, "DELETE", "/api/session", cookies[0], "", nil), http.StatusNoContent)
	expect(t, req(h, "GET", "/api/session", cookies[0], "", nil), http.StatusUnauthorized)
	expect(t, req(h, "GET", "/api/session", cookies[1], "", nil), http.StatusOK)
}

func TestCoreStartupPrivateFailsClosed(t *testing.T) {
	t.Setenv("CORE_MODE", modePrivate)
	t.Setenv("DATABASE_URL", "")
	for _, role := range []string{"api", "worker", "gateway"} {
		if _, err := loadCoreConfig(role); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
			t.Fatalf("%s accepted private mode without PostgreSQL: %v", role, err)
		}
	}
	t.Setenv("DATABASE_URL", "postgresql://preview.local/example")
	t.Setenv("CORE_ACCOUNTS_FILE", "")
	t.Setenv("CORE_ADDR", "0.0.0.0:8080")
	t.Setenv("PLATFORM_ORIGIN", "http://localhost:17300")
	t.Setenv("STUDIO_URL", "http://localhost:3001")
	t.Setenv("ASSIST_URL", "http://localhost:8100")
	t.Setenv("HOPSAPI_API_KEY_FILE", "")
	t.Setenv("HOPSAPI_MODEL", "preview-model")
	if _, err := loadCoreConfig("api"); err == nil || !strings.Contains(err.Error(), "CORE_ACCOUNTS_FILE") {
		t.Fatalf("private API accepted missing accounts: %v", err)
	}
	if cfg, err := loadCoreConfig("worker"); err != nil || cfg.accounts != nil || cfg.assistant == nil {
		t.Fatalf("private worker could not load assistant without API credentials: %v", err)
	}
	path, entries := testPrivateAccounts(t)
	t.Setenv("CORE_ACCOUNTS_FILE", path)
	if cfg, err := loadCoreConfig("api"); err != nil || cfg.accounts == nil || cfg.assistant == nil || cfg.hops != nil {
		t.Fatalf("valid private configuration rejected: %v", err)
	}
	entries[0].Tenant = "merchant-a"
	writeTestAccounts(t, path, entries)
	if _, err := loadCoreConfig("api"); err == nil || !strings.Contains(err.Error(), "CORE_ACCOUNTS_FILE") {
		t.Fatalf("reserved demo tenant was accepted: %v", err)
	}
	t.Setenv("PLATFORM_ORIGIN", "http://preview.example")
	if _, err := loadCoreConfig("api"); err == nil || !strings.Contains(err.Error(), "PLATFORM_ORIGIN") {
		t.Fatalf("nonloopback plain HTTP was accepted: %v", err)
	}
	t.Setenv("CORE_MODE", modeDemo)
	t.Setenv("CORE_ACCOUNTS_FILE", "")
	t.Setenv("PLATFORM_ORIGIN", "http://localhost:3000")
	t.Setenv("AETHER_DEMO", "")
	if _, err := loadCoreConfig("api"); err == nil {
		t.Fatal("demo API accepted an implicit nonloopback bind")
	}
}
