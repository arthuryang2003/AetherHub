package core

import (
	"context"
	"testing"
	"time"
)

func TestPostgresEmailAdminDelegation(t *testing.T) {
	f := setupEmailAuth(t)
	ctx := context.Background()
	const ownerAddress = "owner@example.test"
	const adminAddress = "extra@example.test"
	const route = "/api/owner/email-admins"
	f.api.EmailAuth.operatorUsername = f.api.Wallet.owner
	if err := f.pg.provisionEmailOperator(ctx, ownerAddress, f.api.PrivateAccounts.users[f.api.Wallet.owner], f.now); err != nil {
		t.Fatal(err)
	}
	owner, _ := f.login(t, ownerAddress)
	admin, before := f.login(t, adminAddress)
	var name string
	if err := f.pg.pool.QueryRow(ctx, "SELECT username FROM auth_email_identities WHERE email=$1", adminAddress).Scan(&name); err != nil {
		t.Fatal(err)
	}
	grant := `{"email":"EXTRA@example.test","action":"grant"}`
	remove := `{"email":"extra@example.test","action":"remove"}`
	expect(t, req(f.h, "GET", route, nil, "", nil), 401)
	expect(t, req(f.h, "GET", route, admin, "", nil), 403)
	expect(t, req(f.h, "POST", route, admin, grant, f.origin), 403)
	expect(t, req(f.h, "POST", route, owner, grant, nil), 403)
	expect(t, req(f.h, "POST", route, owner, `{"email":"unknown@example.test","action":"grant"}`, f.origin), 409)
	expect(t, req(f.h, "POST", route, owner, `{"email":"owner@example.test","action":"remove"}`, f.origin), 409)
	expect(t, req(f.h, "POST", route, owner, `{"email":"extra@example.test","action":"other"}`, f.origin), 400)
	for i := 0; i < 2; i++ {
		expect(t, req(f.h, "POST", route, owner, grant, f.origin), 200)
	}
	f.pg.Close()
	f.pg = f.open()
	f.api.Engine.Store = f.pg
	list := req(f.h, "GET", route, owner, "", nil)
	expect(t, list, 200)
	if got := unpack[struct {
		Admins []string `json:"admins"`
	}](t, list).Admins; len(got) != 1 || got[0] != adminAddress {
		t.Fatal("configured owner cannot list the one delegated account")
	}
	for _, actor := range []struct{ owner bool }{{true}, {false}} {
		cookie := admin
		if actor.owner {
			cookie = owner
		}
		w := req(f.h, "GET", "/api/wallet", cookie, "", nil)
		expect(t, w, 200)
		info := unpack[walletView](t, w)
		if !info.CanIssueCodes || info.CanManageAdmins != actor.owner || (!actor.owner && info.BalancePoints != int64(before.Balance)) {
			t.Fatal("promotion changed balance or returned incorrect capabilities")
		}
	}
	expect(t, req(f.h, "GET", route, admin, "", nil), 403)
	expect(t, req(f.h, "POST", route, admin, remove, f.origin), 403)
	expect(t, req(f.h, "POST", "/api/owner/accounts/"+name+"/revoke", admin, "{}", f.origin), 403)
	expect(t, req(f.h, "POST", "/api/owner/accounts/"+name+"/revoke", owner, "{}", f.origin), 403)
	expect(t, req(f.h, "POST", "/api/owner/point-codes", admin, `{"points":2}`, f.origin), 201)
	newInvite := func() string {
		resp := req(f.h, "POST", "/api/owner/invites", admin, "{}", f.origin)
		expect(t, resp, 201)
		return unpack[issuedWalletCode](t, resp).Code
	}
	f.api.EmailAuth.inviteBeforeSend = true
	invite := newInvite()
	const target = "target@example.test"
	startBody := gpuTestJSON(t, map[string]string{"email": target, "invite_code": invite})
	w := req(f.h, "POST", "/api/auth/email/start", nil, startBody, f.headers)
	expect(t, w, 202)
	ch := unpack[emailTestChallenge](t, w)
	w = req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, ch, target, f.mail.code(t, target), invite), f.headers)
	expect(t, w, 200)
	ordinary := emailTestCookie(t, w)
	expect(t, req(f.h, "POST", "/api/owner/invites", ordinary, "{}", f.origin), 403)
	var targetUser string
	if err := f.pg.pool.QueryRow(ctx, "SELECT username FROM auth_email_identities WHERE email=$1", target).Scan(&targetUser); err != nil {
		t.Fatal(err)
	}
	expect(t, req(f.h, "POST", "/api/owner/accounts/"+targetUser+"/revoke", admin, "{}", f.origin), 204)
	expect(t, req(f.h, "POST", route, owner, `{"email":"target@example.test","action":"grant"}`, f.origin), 409)
	unused := newInvite()
	expect(t, req(f.h, "POST", route, owner, remove, f.origin), 200)
	expect(t, req(f.h, "POST", "/api/owner/invites", admin, "{}", f.origin), 403)
	expect(t, req(f.h, "POST", "/api/owner/point-codes", admin, `{"points":1}`, f.origin), 403)
	expect(t, req(f.h, "GET", "/api/session", admin, "", nil), 200)
	f.advance(11 * time.Minute)
	expect(t, req(f.h, "POST", route, owner, grant, f.origin), 200)
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/start", nil, gpuTestJSON(t, map[string]string{"email": "late@example.test", "invite_code": unused}), f.headers), 400, "invalid_invite")
}
