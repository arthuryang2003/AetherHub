package core

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRegistrationInviteRaceRestartAndOwnerRevocation(t *testing.T) {
	f := setupGPU(t, nil)
	f.api.Wallet = &walletConfig{owner: "operator-a"}
	f.h = f.api.Handler()
	m := map[string]string{"Origin": gpuTestOrigin}
	expect(t, req(f.h, "POST", "/api/register", nil, `{"username":"registered-a","password":"fixture-registered-password","invite_code":"invalid"}`, m), 400)
	expect(t, req(f.h, "POST", "/api/owner/invites", nil, `{}`, f.operator), 503)
	f.api.RegistrationEnabled = true
	expect(t, req(f.h, "POST", "/api/owner/invites", nil, `{}`, f.other), 403)
	w := req(f.h, "POST", "/api/owner/invites", nil, `{}`, f.operator)
	expect(t, w, 201)
	code := unpack[issuedWalletCode](t, w).Code
	status := make([]int, 2)
	var group sync.WaitGroup
	for i := range status {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			name := []string{"registered-a", "registered-b"}[i]
			status[i] = req(f.h, "POST", "/api/register", nil, `{"username":"`+name+`","password":"fixture-registered-password","invite_code":"`+code+`"}`, m).Code
		}(i)
	}
	group.Wait()
	if status[0]+status[1] != 601 || (status[0] != 201 && status[1] != 201) {
		t.Fatalf("invite did not consume exactly once: %v", status)
	}
	user := "registered-a"
	if status[0] != 201 {
		user = "registered-b"
	}
	// Reopening the store simulates API restart without loading accounts from a file.
	f.store.Close()
	store, e := OpenFileStore(f.path)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	f.store, f.engine.Store = store, store
	f.api.RegistrationEnabled = false
	loginBody := `{"username":"` + user + `","password":"fixture-registered-password"}`
	w = req(f.h, "POST", "/api/session", nil, loginBody, m)
	expect(t, w, 200)
	s := unpack[struct {
		Token   string `json:"session_token"`
		Tenant  string `json:"tenant_id"`
		Balance int    `json:"balance_points"`
	}](t, w)
	if !strings.HasPrefix(s.Tenant, "reg-") || s.Balance != int(registrationPoints) || s.Token == "" {
		t.Fatal("missing persistent user/tenant/grant")
	}
	member := map[string]string{"Authorization": "Bearer " + s.Token, "Origin": gpuTestOrigin}
	w = req(f.h, "GET", "/api/runtime", nil, "", member)
	expect(t, w, 200)
	for _, v := range []string{`"hopsapi_available":false`, `"gpu_job_available":false`, `"first_party_live_trial_available":false`} {
		if !strings.Contains(w.Body.String(), v) {
			t.Fatal("registered user inherited operator privileges")
		}
	}
	w = req(f.h, "GET", "/api/wallet", nil, "", member)
	expect(t, w, 200)
	if view := unpack[walletView](t, w); view.BalancePoints != 8 || view.AvailablePoints != 8 || view.CanIssueCodes || len(view.Items) != 1 {
		t.Fatal("new wallet was not independently credited")
	}
	expect(t, req(f.h, "POST", "/api/owner/accounts/"+user+"/revoke", nil, `{}`, f.other), 403)
	expect(t, req(f.h, "POST", "/api/owner/accounts/"+user+"/revoke", nil, `{}`, f.operator), 204)
	expect(t, req(f.h, "GET", "/api/session", nil, "", member), 401)
	expect(t, req(f.h, "POST", "/api/session", nil, loginBody, m), 401)
	expect(t, req(f.h, "POST", "/api/owner/accounts/operator-a/revoke", nil, `{}`, f.operator), 404)
	expect(t, req(f.h, "GET", "/api/session", nil, "", f.operator), 200)
	if err := f.store.Read(context.Background(), func(s *State) error {
		if len(s.Registered) != 1 || s.Registered[user].RevokedAt.IsZero() || len(s.WalletCodes) != 1 || s.WalletCodes[walletCodeDigest(code)].UsedAt.IsZero() {
			t.Fatal("registration audit not durable")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresChatEnrollmentAndWalletPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	s, e := OpenPGStoreMode(ctx, dsn, modePrivate)
	if e != nil {
		t.Fatal(e)
	}
	at := time.Now().UTC()
	e = s.Update(ctx, func(st *State) error {
		st.Chats["chat_fixture"] = chatConversation{ID: "chat_fixture", Tenant: "reg-fixture", Owner: "member", Title: "Persistence", CreatedAt: at, UpdatedAt: at}
		st.Registered["member"] = registeredAccount{account: account{Username: "member", Tenant: "reg-fixture", Name: "Member", PasswordHash: "fixture-not-a-password-hash"}, CreatedAt: at}
		st.WalletCodes["code-digest"] = walletCode{Kind: walletCodeInvite, IssuedBy: "owner", IssuedAt: at, ExpiresAt: at.Add(time.Hour), UsedAt: at, UsedBy: "member", UsedTenant: "reg-fixture"}
		return nil
	})
	s.Close()
	if e != nil {
		t.Fatal(e)
	}
	s, e = OpenPGStoreMode(ctx, dsn, modePrivate)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if e := s.Read(ctx, func(st *State) error {
		if st.Chats["chat_fixture"].Owner != "member" || st.Registered["member"].Username != "member" || st.Registered["member"].Tenant != "reg-fixture" || !st.WalletCodes["code-digest"].UsedAt.Equal(at) {
			t.Fatal("chat, registration, or wallet state failed round-trip")
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if e := s.Update(ctx, func(st *State) error {
		rec := st.WalletCodes["code-digest"]
		rec.UsedAt = time.Time{}
		st.WalletCodes["code-digest"] = rec
		return nil
	}); e == nil {
		t.Fatal("consumed code was reset")
	}
}
