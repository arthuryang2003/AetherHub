package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const walletTestOrigin = "https://wallet.example.test"

func walletFixture(t *testing.T) (*fixture, *API, map[string]string) {
	t.Helper()
	f := setup(t, nil)
	accounts := &accountSet{users: map[string]account{}, tenants: map[string]account{}}
	for name, tenant := range map[string]string{"owner": "owner-tenant", "alpha": "tenant-a", "alias": "tenant-a", "beta": "tenant-b"} {
		entry := account{Username: name, Tenant: tenant, Name: tenant, PasswordHash: "test-session-tag-" + name}
		accounts.users[name], accounts.tenants[tenant] = entry, entry
	}
	a := &API{Engine: f.engine, Origin: walletTestOrigin, PrivateAccounts: accounts, PublicBearer: true, Wallet: &walletConfig{owner: "owner"}, RegistrationEnabled: true}
	tokens := map[string]string{}
	if err := f.store.Update(context.Background(), func(s *State) error {
		for name, entry := range accounts.users {
			raw, err := newID("ab_")
			if err != nil {
				return err
			}
			tokens[name] = raw
			s.Sessions[digest(raw)] = Session{Tenant: entry.Tenant, Username: name, CredentialTag: credentialTag(entry), Expires: f.at.Add(48 * time.Hour), Transport: authModePublicBearer}
		}
		s.Ledger = append(s.Ledger,
			Ledger{Tenant: "tenant-a", Type: "credit", Amount: 8, At: f.at},
			Ledger{Tenant: "tenant-a", RunID: "alpha-run", Type: "freeze", Amount: 3, At: f.at},
			Ledger{Tenant: "tenant-b", RunID: "beta-private-run", Type: "credit", Amount: 80, At: f.at},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.h = a.Handler()
	return f, a, tokens
}

func walletRequest(h http.Handler, method, route, token, body, key string) *httptest.ResponseRecorder {
	headers := map[string]string{"Origin": walletTestOrigin}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	if key != "" {
		headers["Idempotency-Key"] = key
	}
	return req(h, method, route, nil, body, headers)
}

func walletIssueForTest(t *testing.T, h http.Handler, route, token, body string) issuedWalletCode {
	t.Helper()
	w := walletRequest(h, "POST", route, token, body, "")
	expect(t, w, 201)
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("issued code response was not marked no-store")
	}
	return unpack[issuedWalletCode](t, w)
}

func TestWalletReadAndOwnerIssue(t *testing.T) {
	f, a, tokens := walletFixture(t)
	expect(t, walletRequest(f.h, "GET", "/api/wallet", "", "", ""), 401)
	expect(t, walletRequest(f.h, "GET", "/api/wallet?type=refund", tokens["alpha"], "", ""), 400)
	expect(t, walletRequest(f.h, "GET", "/api/wallet?limit=101", tokens["alpha"], "", ""), 400)
	w := walletRequest(f.h, "GET", "/api/wallet?type=freeze&limit=1", tokens["alpha"], "", "")
	expect(t, w, 200)
	v := unpack[walletView](t, w)
	if v.BalancePoints != 8 || v.AvailablePoints != 5 || v.HeldPoints != 3 || v.Unit != pointUnit || v.CanIssueCodes || len(v.Items) != 1 || v.Items[0].AmountPoints != 3 || v.Items[0].RunID != "alpha-run" {
		t.Fatalf("unexpected wallet snapshot: %+v", v)
	}
	if strings.Contains(w.Body.String(), "cents") || strings.Contains(w.Body.String(), "beta-private-run") || strings.Contains(w.Body.String(), "tenant-a") {
		t.Fatal("wallet response exposed legacy currency or tenant data")
	}
	ownerWallet := walletRequest(f.h, "GET", "/api/wallet", tokens["owner"], "", "")
	expect(t, ownerWallet, 200)
	if !unpack[walletView](t, ownerWallet).CanIssueCodes {
		t.Fatal("owner issuance capability not reported")
	}
	for _, route := range []string{"/api/owner/invites", "/api/owner/point-codes"} {
		expect(t, walletRequest(f.h, "POST", route, tokens["alpha"], `{}`, ""), 403)
	}
	otherOrigin := map[string]string{"Origin": "https://different.example.test", "Authorization": "Bearer " + tokens["owner"]}
	expect(t, req(f.h, "POST", "/api/owner/invites", nil, `{}`, otherOrigin), 403)
	for _, body := range []string{`{}`, `{"points":0}`, `{"points":1001}`, `{"points":1.5}`, `{"points":1,"amount_cents":1}`} {
		expect(t, walletRequest(f.h, "POST", "/api/owner/point-codes", tokens["owner"], body, ""), 400)
	}
	invite := walletIssueForTest(t, f.h, "/api/owner/invites", tokens["owner"], `{}`)
	points := walletIssueForTest(t, f.h, "/api/owner/point-codes", tokens["owner"], `{"points":1000}`)
	if !validWalletCode(invite.Code, walletCodeInvite) || !validWalletCode(points.Code, walletCodePoints) || !invite.ExpiresAt.Equal(f.at.Add(walletCodeTTL)) || !points.ExpiresAt.Equal(invite.ExpiresAt) {
		t.Fatal("unexpected issued code format or lifetime")
	}
	rawState, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes := string(rawState); strings.Contains(bytes, invite.Code) || strings.Contains(bytes, points.Code) || !strings.Contains(bytes, walletCodeDigest(invite.Code)) || !strings.Contains(bytes, walletCodeDigest(points.Code)) {
		t.Fatal("wallet codes were not stored exclusively by digest")
	}
	if err := f.store.Read(context.Background(), func(s *State) error {
		issued := s.WalletCodes[walletCodeDigest(points.Code)]
		if issued.IssuedBy != "owner" || !issued.IssuedAt.Equal(f.at) || !issued.UsedAt.IsZero() || issued.Points != walletCodeMax || len(s.Ledger) != 3 {
			t.Fatal("issuance was not audited or altered balances")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.RegistrationEnabled = false
	expect(t, walletRequest(f.h, "POST", "/api/owner/invites", tokens["owner"], `{}`, ""), 503)
}

func TestWalletRedeemConcurrentReplayAcrossRestart(t *testing.T) {
	f, a, tokens := walletFixture(t)
	p := walletIssueForTest(t, f.h, "/api/owner/point-codes", tokens["owner"], `{"points":7}`)
	other := walletIssueForTest(t, f.h, "/api/owner/point-codes", tokens["owner"], `{"points":4}`)
	invite := walletIssueForTest(t, f.h, "/api/owner/invites", tokens["owner"], `{}`)
	redeem := func(code, who, key string) *httptest.ResponseRecorder {
		return walletRequest(f.h, "POST", "/api/wallet/redeem", tokens[who], `{"code":"`+code+`"}`, key)
	}
	expect(t, redeem(p.Code, "alpha", ""), 400)
	expect(t, redeem(invite.Code, "alpha", "alpha-key"), 400)
	expect(t, redeem(p.Code+" ", "alpha", "alpha-key"), 400)
	const n = 6
	var wg sync.WaitGroup
	responses := make(chan *httptest.ResponseRecorder, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			responses <- redeem(p.Code, "alpha", "alpha-key")
		}()
	}
	wg.Wait()
	close(responses)
	for w := range responses {
		expect(t, w, 200)
		v := unpack[walletView](t, w)
		if v.BalancePoints != 15 || v.AvailablePoints != 12 || v.HeldPoints != 3 || len(v.Items) != 3 || v.Items[0].AmountPoints != 7 {
			t.Fatalf("unexpected replay snapshot: %+v", v)
		}
	}
	expect(t, redeem(p.Code, "alpha", "changed-key"), 400)
	expect(t, redeem(p.Code, "alias", "alpha-key"), 400)
	expect(t, redeem(p.Code, "beta", "alpha-key"), 400)
	expect(t, redeem(other.Code, "alpha", "alpha-key"), 409)
	if err := f.store.Read(context.Background(), func(s *State) error {
		record := s.WalletCodes[walletCodeDigest(p.Code)]
		last := s.Ledger[len(s.Ledger)-1]
		if len(s.Ledger) != 4 || record.UsedRef == "" || record.UsedRef != last.RunID || record.UsedTenant != last.Tenant || !record.UsedAt.Equal(last.At) || record.UsedBy != "alpha" || record.UsedKey == "" || record.UsedKey == "alpha-key" {
			t.Fatalf("redemption was not credited and audited exactly once: ledger count=%d", len(s.Ledger))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.store.Close()
	reopened, err := OpenFileStore(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	a.Engine = &Engine{Store: reopened, Now: func() time.Time { return other.ExpiresAt }}
	f.h = a.Handler()
	w := redeem(p.Code, "alpha", "alpha-key")
	expect(t, w, 200) // Known successful operations remain replayable past expiration.
	if unpack[walletView](t, w).BalancePoints != 15 {
		t.Fatal("replay credited points after restart")
	}
	expect(t, redeem(other.Code, "alpha", "fresh-key"), 400) // expiry is exclusive
	beta := walletRequest(f.h, "GET", "/api/wallet", tokens["beta"], "", "")
	expect(t, beta, 200)
	if v := unpack[walletView](t, beta); v.BalancePoints != 80 || len(v.Items) != 1 {
		t.Fatalf("another tenant's wallet changed: %+v", v)
	}
}

func TestWalletPointCodeClaimHasOneWinnerAcrossTenants(t *testing.T) {
	f, _, tokens := walletFixture(t)
	p := walletIssueForTest(t, f.h, "/api/owner/point-codes", tokens["owner"], `{"points":7}`)
	ready := make(chan struct{})
	statuses := make(chan int, 2)
	for _, who := range []string{"alpha", "beta"} {
		go func(token string) {
			<-ready
			statuses <- walletRequest(f.h, "POST", "/api/wallet/redeem", token, `{"code":"`+p.Code+`"}`, "same-key-allowed-in-different-tenants").Code
		}(tokens[who])
	}
	close(ready)
	codes := map[int]int{}
	for i := 0; i < 2; i++ {
		codes[<-statuses]++
	}
	if codes[200] != 1 || codes[400] != 1 {
		t.Fatalf("expected exactly one winning tenant, got statuses %v", codes)
	}
	if err := f.store.Read(context.Background(), func(s *State) error {
		record := s.WalletCodes[walletCodeDigest(p.Code)]
		a, _ := s.balance("tenant-a")
		b, _ := s.balance("tenant-b")
		if len(s.Ledger) != 4 || a+b != 95 || (record.UsedTenant != "tenant-a" && record.UsedTenant != "tenant-b") {
			t.Fatalf("concurrent claim credited the wrong wallet(s): tenant-a=%d tenant-b=%d", a, b)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
