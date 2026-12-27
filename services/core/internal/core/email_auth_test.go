package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const emailTestOrigin = "https://127.0.0.2:56443"

type testEmailMailer struct {
	mu       sync.Mutex
	messages map[string]string
	delivery string
	call     func() string
}

func (m *testEmailMailer) send(_ context.Context, to, code string) string {
	m.mu.Lock()
	m.messages[to] = code
	delivery, call := m.delivery, m.call
	m.mu.Unlock()
	if call != nil {
		return call()
	}
	return delivery
}

func (m *testEmailMailer) code(t *testing.T, to string) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	code := m.messages[to]
	if !emailCode.MatchString(code) {
		t.Fatal("fixture did not capture a valid six-digit verification code")
	}
	return code
}

type emailFixture struct {
	api     *API
	pg      *PGStore
	h       http.Handler
	open    func() *PGStore
	now     time.Time
	mail    *testEmailMailer
	headers map[string]string
	origin  map[string]string
}

func setupEmailAuth(t *testing.T) *emailFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	dsn := pgTestDSNFor(t, ctx, "CORE_EMAIL_TEST_DATABASE_URL")
	f := &emailFixture{now: time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC),
		mail:   &testEmailMailer{messages: map[string]string{}, delivery: "accepted"},
		origin: map[string]string{"Origin": emailTestOrigin},
	}
	trust := strings.Repeat("a", 64)
	f.headers = map[string]string{"Origin": emailTestOrigin, "X-Aether-Client-IP": "192.0.2.8", "X-Aether-Registration-Auth": trust}
	path, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	f.api = &API{
		Origin: emailTestOrigin, PrivateAccounts: accounts, NodesEnabled: true, NodeOperator: "operator-a",
		Wallet: &walletConfig{owner: "operator-a"},
		Engine: &Engine{Now: func() time.Time { return f.now }, publicModelMode: true, emailCookie: true},
		EmailAuth: &emailAuthConfig{signup: true, hourly: 5, mailer: f.mail, codeKey: bytes.Repeat([]byte{3}, 32),
			gateway: publicRegistrationConfig{gatewayTag: digest(trust)}},
	}
	f.open = func() *PGStore {
		t.Helper()
		pg, err := OpenPGStoreMode(ctx, dsn, authModeEmailCookie)
		if err != nil {
			t.Fatal(err)
		}
		return pg
	}
	f.pg = f.open()
	f.api.Engine.Store = f.pg
	f.h = f.api.Handler()
	t.Cleanup(func() { f.pg.Close() })
	return f
}

type emailTestChallenge struct {
	ID       string `json:"challenge_id"`
	Delivery string `json:"delivery"`
	Expires  int    `json:"expires_in"`
	Resend   int    `json:"resend_after"`
}

type emailTestSession struct {
	Tenant    string    `json:"tenant_id"`
	Balance   int       `json:"balance_points"`
	Available int       `json:"available_points"`
	Unit      string    `json:"unit"`
	Demo      bool      `json:"demo"`
	New       bool      `json:"new_account"`
	Expires   time.Time `json:"expires_at"`
	Token     string    `json:"session_token"`
}

func (f *emailFixture) advance(d time.Duration) { f.now = f.now.Add(d) }

func (f *emailFixture) start(t *testing.T, email string) emailTestChallenge {
	t.Helper()
	w := req(f.h, "POST", "/api/auth/email/start", nil, gpuTestJSON(t, map[string]string{"email": email}), f.headers)
	expect(t, w, 202)
	out := unpack[emailTestChallenge](t, w)
	if !nodeOpaque(out.ID, "ech_") || out.Expires != 600 || out.Resend != 60 {
		t.Fatal("challenge does not match the wire contract")
	}
	return out
}

func emailVerifyBody(t *testing.T, ch emailTestChallenge, email, code string, invite ...string) string {
	t.Helper()
	body := map[string]string{"challenge_id": ch.ID, "email": email, "code": code}
	if len(invite) != 0 {
		body["invite_code"] = invite[0]
	}
	return gpuTestJSON(t, body)
}

func emailTestCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("expected one session cookie")
	}
	cookie := cookies[0]
	if cookie.Name != httpsCookieName || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.Domain != "" {
		t.Fatal("session cookie does not have the approved host-only policy")
	}
	return cookie
}

func (f *emailFixture) login(t *testing.T, email string) (*http.Cookie, emailTestSession) {
	t.Helper()
	ch := f.start(t, email)
	var existing bool
	if err := f.pg.pool.QueryRow(context.Background(), "SELECT EXISTS (SELECT FROM auth_email_identities WHERE email=$1)", email).Scan(&existing); err != nil {
		t.Fatal(err)
	}
	var invites []string
	if !existing && f.api.EmailAuth.signup {
		invites = append(invites, f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(walletCodeTTL)))
	}
	w := req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, ch, email, f.mail.code(t, email), invites...), f.headers)
	expect(t, w, 200)
	return emailTestCookie(t, w), unpack[emailTestSession](t, w)
}

func (f *emailFixture) seedWalletCode(t *testing.T, kind, issuer string, expires time.Time) string {
	t.Helper()
	code, err := newID(walletCodePrefix(kind))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.pg.Update(context.Background(), func(s *State) error {
		s.WalletCodes[walletCodeDigest(code)] = walletCode{Kind: kind, IssuedBy: issuer, IssuedAt: f.now, ExpiresAt: expires}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return code
}

func requireEmailError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("HTTP status %d, want %d (%s)", w.Code, status, code)
	}
	var out struct{ Error struct{ Code string } }
	if json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Error.Code != code {
		t.Errorf("error code %q, expected %q", out.Error.Code, code)
	}
}

func TestPostgresEmailAuthTwentyVerifications(t *testing.T) {
	f := setupEmailAuth(t)
	email := "parallel@example.test"
	ch := f.start(t, " Parallel@EXAMPLE.TEST ")
	code := f.mail.code(t, email)
	invite := f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(walletCodeTTL))
	body := emailVerifyBody(t, ch, email, code, invite)
	var stored string
	if err := f.pg.pool.QueryRow(context.Background(), "SELECT code_tag FROM auth_email_challenges WHERE id=$1", ch.ID).Scan(&stored); err != nil || !nodeTaskLowerHex(stored, 64) || stored == digest(code) {
		t.Fatal("verification storage does not contain a keyed verification tag")
	}
	// Two handlers and PostgreSQL pools exercise cross-process lock semantics.
	pg2 := f.open()
	defer pg2.Close()
	a2 := &API{Origin: f.api.Origin, PrivateAccounts: f.api.PrivateAccounts, EmailAuth: f.api.EmailAuth, Wallet: f.api.Wallet,
		Engine: &Engine{Store: pg2, Now: f.api.Engine.Now}}
	handlers := []http.Handler{f.h, a2.Handler()}
	results := make(chan *httptest.ResponseRecorder, 20)
	start := make(chan struct{})
	for i := range 20 {
		go func(h http.Handler) {
			<-start
			results <- req(h, "POST", "/api/auth/email/verify", nil, body, f.headers)
		}(handlers[i%2])
	}
	close(start)
	count := map[int]int{}
	for range 20 {
		w := <-results
		count[w.Code]++
		switch w.Code {
		case 200:
			session := unpack[emailTestSession](t, w)
			cookie := emailTestCookie(t, w)
			if !session.New || session.Demo || session.Balance != 30 || session.Available != 30 || session.Unit != "points" ||
				session.Token != "" || cookie.MaxAge != int(emailSliding/time.Second) || !session.Expires.Equal(f.now.Add(emailSliding)) {
				t.Fatal("unexpected first sign-in result")
			}
		case 409:
			requireEmailError(t, w, 409, "challenge_used")
		default:
			t.Errorf("unexpected concurrent verification status %d", w.Code)
		}
	}
	if count[200] != 1 || count[409] != 19 {
		t.Fatalf("unexpected concurrent outcomes: %v", count)
	}
	var identities int
	if err := f.pg.pool.QueryRow(context.Background(), "SELECT count(*) FROM auth_email_identities").Scan(&identities); err != nil || identities != 1 {
		t.Fatal("exactly one identity was not persisted")
	}
	if err := f.pg.Read(context.Background(), func(s *State) error {
		if len(s.Registered) != 1 || len(s.Sessions) != 1 || len(s.Ledger) != 1 || s.Ledger[0].Amount != 30 {
			return fmt.Errorf("account, credential or grant was duplicated")
		}
		redeemed := s.WalletCodes[walletCodeDigest(invite)]
		if redeemed.UsedAt.IsZero() || !s.Registered[redeemed.UsedBy].EmailInviteAccepted || redeemed.UsedTenant != s.Ledger[0].Tenant {
			return fmt.Errorf("the winning account did not consume the invitation")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.advance(time.Minute)
	_, again := f.login(t, email)
	if again.New || again.Balance != 30 {
		t.Fatal("repeat authentication created an account or additional grant")
	}
}

func TestPostgresEmailAuthWrongAttemptsSurviveRestart(t *testing.T) {
	f := setupEmailAuth(t)
	email := "wrong@example.test"
	ch := f.start(t, email)
	code := f.mail.code(t, email)
	wrong := "000000"
	if wrong == code {
		wrong = "000001"
	}
	for range 5 {
		requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, ch, email, wrong), f.headers), 400, "invalid_code")
	}
	f.pg.Close()
	f.pg = f.open()
	f.api.Engine.Store = f.pg
	f.h = f.api.Handler()
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, ch, email, code), f.headers), 400, "code_expired")
	var attempts int
	var tag string
	if err := f.pg.pool.QueryRow(context.Background(), "SELECT attempts,code_tag FROM auth_email_challenges WHERE id=$1", ch.ID).Scan(&attempts, &tag); err != nil || attempts != 5 || tag != "" {
		t.Fatal("wrong attempts or verifier retirement was not durable")
	}
}

func TestPostgresEmailAuthDeliveryOriginAndLimits(t *testing.T) {
	f := setupEmailAuth(t)
	email := "delivery@example.test"
	start := func(headers map[string]string) *httptest.ResponseRecorder {
		return req(f.h, "POST", "/api/auth/email/start", nil, gpuTestJSON(t, map[string]string{"email": email}), headers)
	}
	requireEmailError(t, start(map[string]string{"Origin": emailTestOrigin + "/"}), 403, "origin_forbidden")
	requireEmailError(t, start(map[string]string{"Origin": emailTestOrigin, "X-Aether-Client-IP": "192.0.2.8", "X-Aether-Registration-Auth": "untrusted"}), 403, "source_forbidden")
	f.mail.call = func() string {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := f.pg.Update(ctx, func(*State) error { return nil }); err != nil {
			t.Error("mail send unexpectedly blocks a business write")
		}
		return "failed"
	}
	requireEmailError(t, start(f.headers), 503, "email_unavailable")
	f.mail.call, f.mail.delivery = nil, "unknown"
	unknown := f.start(t, email)
	if unknown.Delivery != "unknown" {
		t.Fatal("ambiguous delivery response was lost")
	}
	limited := start(f.headers)
	requireEmailError(t, limited, 429, "email_rate_limited")
	if limited.Header().Get("Retry-After") != "60" {
		t.Fatal("cooldown missing exact Retry-After")
	}
	f.advance(time.Minute)
	f.mail.delivery = "accepted"
	replacement := f.start(t, email)
	current := f.mail.code(t, email)
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, unknown, email, current), f.headers), 400, "code_expired")
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, replacement, "other@example.test", current), f.headers), 400, "invalid_code")
	f.advance(10 * time.Minute)
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, replacement, email, current), f.headers), 400, "code_expired")
	f.start(t, email)
	f.advance(time.Minute)
	f.start(t, email)
	f.advance(time.Minute)
	limited = start(f.headers)
	requireEmailError(t, limited, 429, "email_rate_limited")
	if limited.Header().Get("Retry-After") == "60" || limited.Header().Get("Retry-After") == "" {
		t.Fatal("expected the persistent per-mailbox hourly cap")
	}
}

func TestPostgresEmailAuthClosedSignupAndOperator(t *testing.T) {
	f := setupEmailAuth(t)
	cfg := f.api.EmailAuth
	cfg.signup, cfg.operatorUsername = false, "operator-a"
	email := "operator@example.test"
	entry := f.api.PrivateAccounts.users[cfg.operatorUsername]
	if err := f.pg.provisionEmailOperator(context.Background(), email, entry, f.now); err != nil {
		t.Fatal(err)
	}
	seensend := make(chan struct{}, 1)
	f.mail.call = func() string { seensend <- struct{}{}; return "accepted" }
	known := f.start(t, email)
	unknown := f.start(t, "unknown@example.test")
	if known.Delivery != "accepted" || unknown.Delivery != "accepted" {
		t.Fatal("closed registration disclosed identity by delivery status")
	}
	select {
	case <-seensend:
	case <-time.After(time.Second):
		t.Fatal("operator email was not dispatched")
	}
	f.mail.mu.Lock()
	n := len(f.mail.messages)
	f.mail.mu.Unlock()
	if n != 1 {
		t.Fatal("closed registration sent to an unknown mailbox")
	}
	invite := f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(walletCodeTTL))
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, unknown, "unknown@example.test", "012345", invite), f.headers), 400, "invalid_code")
	w := req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, known, email, f.mail.code(t, email), invite), f.headers)
	expect(t, w, 200)
	if session := unpack[emailTestSession](t, w); session.New || session.Tenant != entry.Tenant {
		t.Fatal("explicitly provisioned operator was incorrectly registered")
	}
	operator := emailTestCookie(t, w)
	requireEmailError(t, req(f.h, "POST", "/api/owner/invites", operator, "{}", f.origin), 503, "registration_unavailable")
	w = req(f.h, "GET", "/api/capabilities", nil, "", nil)
	expect(t, w, 200)
	if flags := unpack[map[string]any](t, w); flags["public_registration_available"] != false || flags["invite_required"] != true {
		t.Fatal("closing registration changed the email invitation contract")
	}
	if err := f.pg.Read(context.Background(), func(s *State) error {
		if !s.WalletCodes[walletCodeDigest(invite)].UsedAt.IsZero() || len(s.Registered) != 0 {
			t.Error("closed registration consumed an invitation or created an account")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresEmailAuthRevokesIdentityAndAllSessions(t *testing.T) {
	f := setupEmailAuth(t)
	f.api.Wallet = &walletConfig{owner: "operator-a"}
	f.api.EmailAuth.operatorUsername = "operator-a"
	entry := f.api.PrivateAccounts.users["operator-a"]
	if err := f.pg.provisionEmailOperator(context.Background(), "operator@example.test", entry, f.now); err != nil {
		t.Fatal(err)
	}
	operator, _ := f.login(t, "operator@example.test")
	const mailbox = "revoked@example.test"
	first, session := f.login(t, mailbox)
	f.advance(time.Minute)
	second, _ := f.login(t, mailbox)
	var username string
	if err := f.pg.pool.QueryRow(context.Background(), "SELECT username FROM auth_email_identities WHERE email=$1", mailbox).Scan(&username); err != nil {
		t.Fatal("fixture identity did not persist")
	}
	route := "/api/owner/accounts/" + username + "/revoke"
	requireEmailError(t, req(f.h, "POST", route, first, "{}", f.origin), 403, "owner_required")
	expect(t, req(f.h, "POST", route, operator, "{}", f.origin), 204)
	for _, cookie := range []*http.Cookie{first, second} {
		expect(t, req(f.h, "GET", "/api/session", cookie, "", nil), 401)
		expect(t, req(f.h, "POST", "/api/session/refresh", cookie, "", f.origin), 401)
	}
	f.advance(publicRegistrationWindow)
	ch := f.start(t, mailbox)
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil,
		emailVerifyBody(t, ch, mailbox, f.mail.code(t, mailbox)), f.headers), 403, "account_unavailable")
	if err := f.pg.Read(context.Background(), func(s *State) error {
		member := s.Registered[username]
		balance, _ := s.balance(session.Tenant)
		if member.RevokedAt.IsZero() || member.CredentialVersion != 2 || balance != 30 || len(s.Registered) != 1 || len(s.Sessions) != 1 {
			return fmt.Errorf("revocation changed the account or grant or left a usable member session")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresEmailCookieBrowserAndMachineBoundaries(t *testing.T) {
	f := setupEmailAuth(t)
	pkg, pin, terms, installer := fixtureWindowsPackage(t, "base", syntheticWindowsPEWithCertificateTable())
	var err error
	f.api.NodeDownloads, err = loadApprovedWindowsRelease(pkg, pin)
	if err != nil {
		t.Fatal(err)
	}
	f.api.ModelServices = &modelServicesConfig{cipher: registryCipher(t, strings.Repeat("ab", 32)), platformOwner: "operator-a"}
	f.h = f.api.Handler()
	a, sa := f.login(t, "first@example.test")
	b, sb := f.login(t, "second@example.test")
	if sa.Tenant == sb.Tenant {
		t.Fatal("independent users share a tenant")
	}
	for _, path := range []string{"/api/session", "/api/wallet", "/api/nodes", "/api/nodes/capabilities", "/api/model-services"} {
		expect(t, req(f.h, "GET", path, a, "", nil), 200)
	}
	expect(t, req(f.h, "GET", "/api/node/downloads", nil, "", nil), 200)
	expect(t, req(f.h, "GET", "/api/node/downloads", a, "", nil), 200)
	for _, path := range []string{fixtureWindowsRoute + "/terms", fixtureWindowsRoute} {
		expect(t, req(f.h, "GET", path, nil, "", nil), 401)
	}
	expect(t, req(f.h, "GET", fixtureWindowsRoute+"/terms", a, "", nil), 200)
	requireEmailError(t, req(f.h, "GET", fixtureWindowsRoute, a, "", nil), 403, "windows_terms_required")
	consent := windowsConsentInput{true, "0.3.0", releaseSHA(installer), "demo.1", releaseSHA([]byte(terms)), pin}
	expect(t, req(f.h, "POST", fixtureWindowsRoute+"/consent", a, gpuTestJSON(t, consent), nil), 403)
	expect(t, req(f.h, "POST", fixtureWindowsRoute+"/consent", a, gpuTestJSON(t, consent), f.origin), 204)
	dl := req(f.h, "GET", fixtureWindowsRoute, a, "", nil)
	expect(t, dl, 200)
	if !bytes.Equal(dl.Body.Bytes(), installer) {
		t.Fatal("approved package bytes differed")
	}
	requireEmailError(t, req(f.h, "GET", fixtureWindowsRoute, b, "", nil), 403, "windows_terms_required")

	w := req(f.h, "POST", "/api/model-services", a, `{"name":"Personal","provider_kind":"openai","api_key":"sk-synthetic-fixture"}`, f.origin)
	expect(t, w, 201)
	model := unpack[modelServiceProjection](t, w)
	expect(t, req(f.h, "GET", "/api/model-services/"+model.ID, b, "", nil), 404)
	expect(t, req(f.h, "GET", "/api/platform/model-services", a, "", nil), 404)
	expect(t, req(f.h, "POST", "/api/owner/point-codes", a, `{}`, f.origin), 403)
	expect(t, req(f.h, "POST", "/api/session", nil, `{"username":"operator-a","password":"test-private-password"}`, f.origin), 404)
	expect(t, req(f.h, "POST", "/api/register", nil, `{}`, f.origin), 404)
	expect(t, req(f.h, "GET", "/api/session", nil, "", map[string]string{"Authorization": "Bearer " + a.Value}), 401)

	pairBody := `{"name":"Synthetic desktop","platform":"windows","arch":"amd64","version":"0.2.0"}`
	for _, route := range []struct{ method, path, body string }{
		{"POST", "/api/node/device/start", pairBody},
		{"POST", "/api/node/device/poll", `{}`},
		{"POST", "/api/node/heartbeat", ownedGPUHeartbeat},
		{"GET", "/api/node/task/ntask_" + strings.Repeat("1", 48), ""},
		{"POST", "/api/node/session/claim", `{}`},
	} {
		requireEmailError(t, req(f.h, route.method, route.path, a, route.body, f.origin), 403, "node_transport_required")
	}
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, f.origin), 401)
	w = req(f.h, "POST", "/api/node/device/start", nil, pairBody, f.origin)
	expect(t, w, 201)
	var pair struct {
		DeviceSecret string `json:"device_secret"`
		UserCode     string `json:"user_code"`
	}
	if json.Unmarshal(w.Body.Bytes(), &pair) != nil {
		t.Fatal("invalid device start response")
	}
	approve := gpuTestJSON(t, map[string]string{"user_code": pair.UserCode})
	expect(t, req(f.h, "POST", "/api/nodes/pair/inspect", a, approve, f.origin), 200)
	expect(t, req(f.h, "POST", "/api/nodes/pair/approve", a, approve, f.origin), 200)
	expect(t, req(f.h, "POST", "/api/nodes/pair/inspect", b, approve, f.origin), 404)
	w = req(f.h, "POST", "/api/node/device/poll", nil, gpuTestJSON(t, map[string]string{"device_secret": pair.DeviceSecret}), f.origin)
	expect(t, w, 200)
	var device struct {
		ID    string `json:"node_id"`
		Token string `json:"node_token"`
	}
	if json.Unmarshal(w.Body.Bytes(), &device) != nil {
		t.Fatal("invalid node poll response")
	}
	deviceHeaders := map[string]string{"Origin": emailTestOrigin, "Authorization": "Bearer " + device.Token}
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, deviceHeaders), 200)
	expect(t, req(f.h, "POST", "/api/nodes/"+device.ID+"/revoke", b, "{}", f.origin), 404)
	w = req(f.h, "GET", "/api/nodes", b, "", nil)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), device.ID) {
		t.Fatal("foreign device visible")
	}
	verifyEmailMediaRefresh(t, f, a, device.ID, deviceHeaders)

}

func verifyEmailMediaRefresh(t *testing.T, f *emailFixture, cookie *http.Cookie, nodeID string, deviceHeaders map[string]string) {
	t.Helper()
	tag := digest(cookie.Value)
	var stored Session
	if err := f.pg.Update(context.Background(), func(s *State) error {
		stored = s.Sessions[tag]
		stored.Expires = f.now.Add(3 * time.Second)
		s.Sessions[tag] = stored
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := req(f.h, "POST", ownedGPUSessionsURL, cookie, "{}", map[string]string{"Origin": emailTestOrigin, "Idempotency-Key": "email-media"})
	expect(t, w, 201)
	media := unpack[appSessionStatus](t, w)
	if media.NodeID != nodeID {
		t.Fatal("incorrect device assigned")
	}
	w = req(f.h, "POST", "/api/node/session/claim", nil, "{}", deviceHeaders)
	expect(t, w, 200)
	claim := unpack[appSessionClaim](t, w)
	lease := map[string]string{"Origin": emailTestOrigin, "Authorization": deviceHeaders["Authorization"], "Node-Lease": claim.Lease}
	expect(t, req(f.h, "POST", "/api/node/session/"+media.ID+"/ready", nil, "{}", lease), 204)
	p := appSessionPrincipal{TenantID: stored.Tenant, AccountID: stored.Username, CredentialID: tag, ExpiresAt: stored.Expires}
	_, events, detach, err := f.api.appSessions().Attach(p, media.ID)
	if err != nil {
		t.Fatal("synthetic media stream could not attach")
	}
	defer detach()
	requireEmailError(t, req(f.h, "POST", "/api/session/refresh", cookie, "", nil), 403, "origin_forbidden")
	w = req(f.h, "POST", "/api/session/refresh", cookie, "", f.origin)
	expect(t, w, 200)
	if rc := emailTestCookie(t, w); rc.Value != cookie.Value {
		t.Fatal("refresh rotated the credential")
	}
	if session := unpack[emailTestSession](t, w); !session.Expires.Equal(f.now.Add(emailSliding)) {
		t.Fatal("refresh did not extend the sliding expiry")
	}
	f.advance(4 * time.Second)
	w = req(f.h, "GET", "/api/app-sessions/"+media.ID, cookie, "", nil)
	expect(t, w, 200)
	if state := unpack[appSessionStatus](t, w); state.Status != "READY" || state.Generation != media.Generation {
		t.Fatal("refresh interrupted the live media lease")
	}
	expect(t, req(f.h, "POST", "/api/node/session/"+media.ID+"/command", nil, "{}", lease), 200)
	w = req(f.h, "DELETE", "/api/session", cookie, "", f.origin)
	expect(t, w, 204)
	if removed := emailTestCookie(t, w); removed.MaxAge >= 0 {
		t.Fatal("logout retained the cookie")
	}
	expect(t, req(f.h, "GET", "/api/session", cookie, "", nil), 401)
	expect(t, req(f.h, "GET", "/api/app-sessions/"+media.ID, cookie, "", nil), 401)
	select {
	case event := <-events:
		if event.Status != "STOPPED" {
			t.Fatalf("media status after logout: %s", event.Status)
		}
	case <-time.After(time.Second):
		t.Fatal("logout did not revoke the active media subscription")
	}
}

func TestPostgresEmailCookieAbsoluteSessionDeadline(t *testing.T) {
	f := setupEmailAuth(t)
	cookie, initial := f.login(t, "expiry@example.test")
	absolute := f.now.Add(emailAbsolute)
	if !initial.Expires.Equal(f.now.Add(emailSliding)) {
		t.Fatal("wrong initial expiry")
	}
	for range 5 {
		f.advance(6*24*time.Hour - time.Second)
		w := req(f.h, "POST", "/api/session/refresh", cookie, "", f.origin)
		expect(t, w, 200)
		expected := f.now.Add(emailSliding)
		if absolute.Before(expected) {
			expected = absolute
		}
		if got := unpack[emailTestSession](t, w); !got.Expires.Equal(expected) {
			t.Fatal("absolute/session deadline mismatch")
		}
	}
	f.advance(6 * time.Second)
	expect(t, req(f.h, "GET", "/api/session", cookie, "", nil), 401)
	expect(t, req(f.h, "POST", "/api/session/refresh", cookie, "", f.origin), 401)
}
