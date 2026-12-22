package core

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	signupTestOrigin = "https://signup.example.invalid"
	signupTestKey    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	signupTestPass   = "fixture-public-signup-password"
)

func signupTestAccounts(t *testing.T) *accountSet {
	t.Helper()
	path, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	return accounts
}

func signupTestAPI(store Store, accounts *accountSet, public, invite bool) *API {
	api := &API{
		Engine:              &Engine{Store: store},
		PrivateAccounts:     accounts,
		Origin:              signupTestOrigin,
		PublicBearer:        true,
		Wallet:              &walletConfig{owner: "operator-a"},
		RegistrationEnabled: invite,
	}
	if public {
		api.PublicRegistration = &publicRegistrationConfig{gatewayTag: digest(signupTestKey)}
	}
	return api
}

func signupTestBody(user, pass string) string {
	return fmt.Sprintf(`{"username":%q,"password":%q}`, user, pass)
}

func signupTestInviteBody(user, invite string) string {
	return strings.TrimSuffix(signupTestBody(user, signupTestPass), "}") + fmt.Sprintf(`,"invite_code":%q}`, invite)
}

func signupTestPost(h http.Handler, body string, addr int) *httptest.ResponseRecorder {
	return req(h, "POST", "/api/register", nil, body, map[string]string{
		"Origin":                     signupTestOrigin,
		"X-Aether-Client-IP":         fmt.Sprintf("198.51.100.%d", addr),
		"X-Aether-Registration-Auth": signupTestKey,
	})
}

func signupTestCapabilities(t *testing.T, h http.Handler, public, invite bool) {
	t.Helper()
	w := req(h, "GET", "/api/capabilities", nil, "", nil)
	expect(t, w, 200)
	caps := unpack[map[string]any](t, w)
	if caps["registration_available"] != invite || caps["public_registration_available"] != public {
		t.Fatalf("wrong independent signup capabilities: %v", caps)
	}
}

type signupTestSession struct {
	Tenant  string `json:"tenant_id"`
	Token   string `json:"session_token"`
	Balance int64  `json:"balance_points"`
}

func (s signupTestSession) headers() map[string]string {
	return map[string]string{"Origin": signupTestOrigin, "Authorization": "Bearer " + s.Token}
}

func signupTestLogin(t *testing.T, h http.Handler, user, pass string) signupTestSession {
	t.Helper()
	w := req(h, "POST", "/api/session", nil, signupTestBody(user, pass), map[string]string{"Origin": signupTestOrigin})
	expect(t, w, 200)
	s := unpack[signupTestSession](t, w)
	if s.Token == "" || s.Tenant == "" || len(w.Result().Cookies()) != 0 {
		t.Fatal("expected an opaque bearer session without a cookie")
	}
	return s
}

func TestPublicRegistrationRequiresOptInAndGateway(t *testing.T) {
	f := setup(t, nil)
	accounts := signupTestAccounts(t)
	body := signupTestBody("gateway-case", signupTestPass)
	closed := signupTestAPI(f.store, accounts, false, false).Handler()
	signupTestCapabilities(t, closed, false, false)
	expect(t, signupTestPost(closed, body, 1), 400)

	h := signupTestAPI(f.store, accounts, true, false).Handler()
	signupTestCapabilities(t, h, true, false)
	for _, tc := range []struct {
		name  string
		ips   []string
		auths []string
	}{
		{name: "missing both"},
		{name: "missing credential", ips: []string{"198.51.100.1"}},
		{name: "missing client IP", auths: []string{signupTestKey}},
		{name: "wrong credential", ips: []string{"198.51.100.1"}, auths: []string{strings.Repeat("f", 64)}},
		{name: "duplicate credential", ips: []string{"198.51.100.1"}, auths: []string{signupTestKey, signupTestKey}},
		{name: "duplicate client IP", ips: []string{"198.51.100.1", "198.51.100.1"}, auths: []string{signupTestKey}},
		{name: "combined client IP", ips: []string{"198.51.100.1,198.51.100.2"}, auths: []string{signupTestKey}},
		{name: "address with port", ips: []string{"198.51.100.1:443"}, auths: []string{signupTestKey}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/api/register", strings.NewReader(body))
			r.RemoteAddr = "198.51.100.1:443"
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", signupTestOrigin)
			r.Header.Set("X-Forwarded-For", "198.51.100.1")
			r.Header.Set("Forwarded", "for=198.51.100.1")
			for _, ip := range tc.ips {
				r.Header.Add("X-Aether-Client-IP", ip)
			}
			for _, auth := range tc.auths {
				r.Header.Add("X-Aether-Registration-Auth", auth)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			expect(t, w, 403)
			if strings.Contains(w.Body.String(), signupTestKey) || strings.Contains(w.Body.String(), "198.51.100.1") {
				t.Fatal("registration leaked internal gateway metadata")
			}
		})
	}
	expect(t, req(h, "POST", "/api/register", nil, body, map[string]string{
		"Origin":                     "https://other.example.invalid",
		"X-Aether-Client-IP":         "198.51.100.1",
		"X-Aether-Registration-Auth": signupTestKey,
	}), 403)
	expect(t, signupTestPost(h, body, 1), 201)
}

func TestPublicRegistrationNeverFallsBackFromInvite(t *testing.T) {
	f := setup(t, nil)
	accounts := signupTestAccounts(t)
	h := signupTestAPI(f.store, accounts, true, true).Handler()
	signupTestCapabilities(t, h, true, true)
	owner := signupTestLogin(t, h, "operator-a", "test-private-password")
	issued := req(h, "POST", "/api/owner/invites", nil, `{}`, owner.headers())
	expect(t, issued, 201)
	code := unpack[issuedWalletCode](t, issued).Code
	for i, field := range []string{
		`"invite_code":"invalid"`,
		`"invite_code":""`,
		`"invite_code":null`,
		`"invite_code":42`,
		fmt.Sprintf(`"invite_code":%q,"invite_code":%q`, code, code),
		fmt.Sprintf(`"invite_code":%q,"invite_\u0063ode":null`, code),
	} {
		body := strings.TrimSuffix(signupTestBody(fmt.Sprintf("invalid-invite-%d", i), signupTestPass), "}") + "," + field + "}"
		expect(t, signupTestPost(h, body, 10+i), 400)
	}

	// A public-signup attestation cannot turn an invite into an open signup
	// while the independent invite flag is off, or consume it while disabled.
	closed := signupTestAPI(f.store, accounts, true, false).Handler()
	expect(t, req(closed, "POST", "/api/owner/invites", nil, `{}`, owner.headers()), 503)
	expect(t, signupTestPost(closed, signupTestInviteBody("invited-user", code), 20), 400)

	// Historical invite-only clients still work without either gateway header.
	inviteOnly := signupTestAPI(f.store, accounts, false, true).Handler()
	signupTestCapabilities(t, inviteOnly, false, true)
	origin := map[string]string{"Origin": signupTestOrigin}
	expect(t, req(inviteOnly, "POST", "/api/register", nil, signupTestBody("missing-invite", signupTestPass), origin), 400)
	expect(t, req(inviteOnly, "POST", "/api/register", nil, signupTestInviteBody("invited-user", code), origin), 201)
	expect(t, signupTestPost(h, signupTestInviteBody("replay-invite", code), 21), 400)
	if err := f.store.Read(context.Background(), func(s *State) error {
		inv := s.WalletCodes[walletCodeDigest(code)]
		if len(s.Registered) != 1 || len(s.Ledger) != 1 || inv.UsedAt.IsZero() || inv.UsedBy != "invited-user" {
			return fmt.Errorf("expected exactly one invited account, grant and redemption")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPublicRegistrationFileStoreLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "public-registration.json")
	publicSignupStoreLifecycle(t, func() (Store, error) { return OpenFileStore(path) })
}

func TestPostgresPublicRegistrationLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	publicSignupStoreLifecycle(t, func() (Store, error) { return OpenPGStoreMode(ctx, dsn, modePrivate) })
}

func publicSignupStoreLifecycle(t *testing.T, open func() (Store, error)) {
	t.Helper()
	store, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	accounts := signupTestAccounts(t)
	if err := accounts.grantInitialPoints(context.Background(), store, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	restart := func(public bool) http.Handler {
		store.Close()
		if reopened, err := open(); err != nil {
			t.Fatal(err)
		} else {
			store = reopened
		}
		return signupTestAPI(store, accounts, public, false).Handler()
	}
	h := signupTestAPI(store, accounts, true, false).Handler()
	for i, name := range []string{"operator-a", "merchant-a"} {
		expect(t, signupTestPost(h, signupTestBody(name, signupTestPass), 30+i), 400)
	}
	owner := signupTestLogin(t, h, "operator-a", "test-private-password")
	const a, b = "signup-user-a", "signup-user-b"
	for i, name := range []string{a, b} {
		w := signupTestPost(h, signupTestBody(name, signupTestPass), 40+i)
		expect(t, w, 201)
		if strings.Contains(w.Body.String(), signupTestPass) || strings.Contains(w.Body.String(), "session_token") || len(w.Result().Cookies()) != 0 {
			t.Fatal("signup response disclosed credentials or implicitly authenticated")
		}
	}
	expect(t, signupTestPost(h, signupTestBody(a, "replacement-fixture-password"), 42), 400)

	// Disabling signups later must not disable already-created account logins.
	h = restart(false)
	signupTestCapabilities(t, h, false, false)
	sa := signupTestLogin(t, h, a, signupTestPass)
	sb := signupTestLogin(t, h, b, signupTestPass)
	if !strings.HasPrefix(sa.Tenant, "reg-") || !strings.HasPrefix(sb.Tenant, "reg-") || sa.Tenant == sb.Tenant || sa.Tenant == owner.Tenant || sb.Tenant == owner.Tenant {
		t.Fatal("self-signup failed to create distinct private tenants")
	}
	for _, member := range []signupTestSession{sa, sb} {
		w := req(h, "GET", "/api/wallet", nil, "", member.headers())
		expect(t, w, 200)
		wallet := unpack[walletView](t, w)
		if member.Balance != 8 || wallet.BalancePoints != 8 || wallet.AvailablePoints != 8 || wallet.HeldPoints != 0 || wallet.CanIssueCodes || len(wallet.Items) != 1 {
			t.Fatal("self-signup did not create exactly one isolated +8 point grant")
		}
	}
	w := req(h, "POST", "/api/instances", nil, `{"app_id":"digital-human","name":"Synthetic private instance","config":{}}`, sa.headers())
	expect(t, w, 201)
	path := "/api/instances/" + unpack[Instance](t, w).ID
	expect(t, req(h, "GET", path, nil, "", sa.headers()), 200)
	expect(t, req(h, "GET", path, nil, "", sb.headers()), 404)
	expect(t, req(h, "POST", "/api/owner/accounts/"+a+"/revoke", nil, `{}`, sb.headers()), 403)
	expect(t, req(h, "POST", "/api/owner/accounts/"+a+"/revoke", nil, `{}`, owner.headers()), 204)
	expect(t, req(h, "GET", "/api/session", nil, "", sa.headers()), 401)

	h = restart(true)
	expect(t, req(h, "GET", "/api/session", nil, "", sa.headers()), 401)
	expect(t, req(h, "POST", "/api/session", nil, signupTestBody(a, signupTestPass), map[string]string{"Origin": signupTestOrigin}), 401)
	expect(t, signupTestPost(h, signupTestBody(a, signupTestPass), 43), 400)
	expect(t, req(h, "GET", "/api/session", nil, "", sb.headers()), 200)
	w = req(h, "GET", "/api/wallet", nil, "", owner.headers())
	expect(t, w, 200)
	if wallet := unpack[walletView](t, w); wallet.BalancePoints != 1234 || !wallet.CanIssueCodes || len(wallet.Items) != 1 {
		t.Fatal("historical owner privileges or wallet changed after signup and restart")
	}
	if err := store.Read(context.Background(), func(s *State) error {
		if len(s.Registered) != 2 || len(s.WalletCodes) != 0 || len(s.Ledger) != 3 || s.Registered[a].RevokedAt.IsZero() || !s.Registered[b].RevokedAt.IsZero() {
			return fmt.Errorf("expected exactly two new accounts and grants, with one durable revocation and no invite records")
		}
		for _, name := range []string{a, b} {
			if err := bcrypt.CompareHashAndPassword([]byte(s.Registered[name].PasswordHash), []byte(signupTestPass)); err != nil {
				return fmt.Errorf("account %s did not retain a bcrypt hash: %w", name, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
