package core

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPostgresEmailInvitationBeforeSend(t *testing.T) {
	f := setupEmailAuth(t)
	f.api.EmailAuth.inviteBeforeSend = true
	const mailbox = "new-recipient@example.test"
	start := func(email, invite string) *httptest.ResponseRecorder {
		body := gpuTestJSON(t, map[string]string{"email": email, "invite_code": invite})
		return req(f.h, "POST", "/api/auth/email/start", nil, body, f.headers)
	}
	hidden := f.start(t, mailbox)
	requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil,
		emailVerifyBody(t, hidden, mailbox, "123456"), f.headers), 400, "invalid_code")
	f.advance(time.Minute)
	expired := f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(-time.Minute))
	requireEmailError(t, start(mailbox, expired), 400, "invalid_invite")
	requireEmailError(t, start(mailbox, "malformed"), 400, "invalid_invite")
	if len(f.mail.messages) != 0 {
		t.Fatal("uninvited address received a code")
	}
	invite := f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(walletCodeTTL))
	w := start(mailbox, invite)
	expect(t, w, 202)
	ch := unpack[emailTestChallenge](t, w)
	requireEmailError(t, start("another@example.test", invite), 429, "email_rate_limited")
	verify := func(ch emailTestChallenge, optional ...string) *httptest.ResponseRecorder {
		return req(f.h, "POST", "/api/auth/email/verify", nil,
			emailVerifyBody(t, ch, mailbox, f.mail.code(t, mailbox), optional...), f.headers)
	}
	requireEmailError(t, verify(ch), 400, "invite_required")
	w = verify(ch, invite)
	expect(t, w, 200)
	member := unpack[emailTestSession](t, w)
	if !member.New || member.Balance != 30 {
		t.Fatal("invited registration did not create the expected account")
	}
	f.advance(11 * time.Minute)
	requireEmailError(t, start("another@example.test", invite), 400, "invalid_invite")
	sent := make(chan struct{}, 1)
	f.mail.call = func() string { sent <- struct{}{}; return "accepted" }
	login := f.start(t, mailbox)
	select {
	case <-sent:
	case <-time.After(3 * time.Second):
		t.Fatal("returning member did not receive login code")
	}
	w = verify(login)
	expect(t, w, 200)
	if session := unpack[emailTestSession](t, w); session.New || session.Tenant != member.Tenant || session.Balance != member.Balance {
		t.Fatal("returning sign-in changed account or balance")
	}
}

func TestPostgresEmailInviteAdmissionAndRollback(t *testing.T) {
	f := setupEmailAuth(t)
	ctx := context.Background()
	const ownerMailbox = "invite-owner@example.test"
	f.api.EmailAuth.operatorUsername = f.api.Wallet.owner
	walletOwner := f.api.PrivateAccounts.users[f.api.Wallet.owner]
	if err := f.pg.provisionEmailOperator(ctx, ownerMailbox, walletOwner, f.now); err != nil {
		t.Fatal(err)
	}
	admin, _ := f.login(t, ownerMailbox)

	w := req(f.h, "GET", "/api/capabilities", nil, "", nil)
	expect(t, w, 200)
	out := unpack[map[string]any](t, w)
	if out["invite_required"] != true || out["registration_available"] != false || out["public_registration_available"] != true {
		t.Fatal("email-cookie capabilities did not advertise invite-only registration")
	}
	w = req(f.h, "GET", "/api/wallet", admin, "", nil)
	expect(t, w, 200)
	if !unpack[walletView](t, w).CanIssueCodes {
		t.Fatal("configured owner lost wallet-code access")
	}
	expect(t, req(f.h, "POST", "/api/owner/invites", nil, "{}", f.origin), 401)
	w = req(f.h, "POST", "/api/owner/invites", admin, "{}", f.origin)
	expect(t, w, 201)
	invite := unpack[issuedWalletCode](t, w)
	if !validWalletCode(invite.Code, walletCodeInvite) || !invite.ExpiresAt.Equal(f.now.Add(walletCodeTTL)) {
		t.Fatal("invite issuance changed the code format or lifetime")
	}
	expect(t, req(f.h, "POST", "/api/register", nil, `{}`, f.origin), 404)

	const mailbox = "invite-retry@example.test"
	challenge := f.start(t, mailbox)
	otp := f.mail.code(t, mailbox)
	verify := func(code string, optional ...string) *httptest.ResponseRecorder {
		return req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, challenge, mailbox, code, optional...), f.headers)
	}
	wrong := "000000"
	if wrong == otp {
		wrong = "000001"
	}
	requireEmailError(t, verify(wrong, invite.Code), 400, "invalid_code")
	requireEmailError(t, verify(otp), 400, "invite_required")
	expired := f.seedWalletCode(t, walletCodeInvite, walletOwner.Username, f.now)
	wrongIssuer := f.seedWalletCode(t, walletCodeInvite, "operator-b", f.now.Add(walletCodeTTL))
	pointsCode := f.seedWalletCode(t, walletCodePoints, walletOwner.Username, f.now.Add(walletCodeTTL))
	for _, bad := range []string{"malformed", expired, wrongIssuer, pointsCode} {
		requireEmailError(t, verify(otp, bad), 400, "invalid_invite")
	}
	f.api.EmailAuth.signup = false
	requireEmailError(t, verify(otp, invite.Code), 403, "account_unavailable")
	f.api.EmailAuth.signup = true

	// Fail the final challenge write after account, invite, points and session
	// have been written in the transaction. The original request must be retryable.
	if _, err := f.pg.pool.Exec(ctx, `CREATE FUNCTION synthetic_reject_challenge_use() RETURNS trigger
		LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic finalization failure'; END; $$;
		CREATE TRIGGER synthetic_reject_challenge_use BEFORE UPDATE ON auth_email_challenges
		FOR EACH ROW WHEN (NEW.used_at IS NOT NULL) EXECUTE FUNCTION synthetic_reject_challenge_use()`); err != nil {
		t.Fatal(err)
	}
	w = verify(otp, invite.Code)
	requireEmailError(t, w, 503, "email_unavailable")
	if len(w.Result().Cookies()) != 0 {
		t.Fatal("failed transaction issued a session cookie")
	}
	if err := f.pg.Read(ctx, func(s *State) error {
		if len(s.Registered) != 0 || len(s.Ledger) != 0 || len(s.Sessions) != 1 ||
			!s.WalletCodes[walletCodeDigest(invite.Code)].UsedAt.IsZero() {
			t.Error("failed transaction left account, grant, session or invite consumption")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var persistedIdentity bool
	var attempts int
	if err := f.pg.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM auth_email_identities WHERE email=$1),
		(SELECT attempts FROM auth_email_challenges WHERE id=$2)`, mailbox, challenge.ID).Scan(&persistedIdentity, &attempts); err != nil ||
		persistedIdentity || attempts != 1 {
		t.Fatal("failed registration persisted an identity or counted a correct code as a wrong attempt")
	}
	if _, err := f.pg.pool.Exec(ctx, "DROP TRIGGER synthetic_reject_challenge_use ON auth_email_challenges"); err != nil {
		t.Fatal(err)
	}
	w = verify(otp, invite.Code)
	expect(t, w, 200)
	member := emailTestCookie(t, w)
	if session := unpack[emailTestSession](t, w); !session.New || session.Balance != 30 {
		t.Fatal("retry failed to grant the single starter credit")
	}
	requireEmailError(t, req(f.h, "POST", "/api/owner/invites", member, "{}", f.origin), 403, "wallet_owner_required")
	w = req(f.h, "GET", "/api/wallet", member, "", nil)
	expect(t, w, 200)
	if unpack[walletView](t, w).CanIssueCodes {
		t.Fatal("invited member gained wallet-code issuance")
	}

	f.advance(time.Minute)
	unused := f.seedWalletCode(t, walletCodeInvite, walletOwner.Username, f.now.Add(walletCodeTTL))
	known := f.start(t, mailbox)
	w = req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, known, mailbox, f.mail.code(t, mailbox), unused), f.headers)
	expect(t, w, 200)
	if session := unpack[emailTestSession](t, w); session.New || session.Balance != 30 {
		t.Fatal("existing identity was registered again")
	}
	if err := f.pg.Read(ctx, func(s *State) error {
		if !s.WalletCodes[walletCodeDigest(unused)].UsedAt.IsZero() {
			t.Error("existing identity consumed an invitation")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresEmailDifferentMailboxesCompeteForOneInvite(t *testing.T) {
	f := setupEmailAuth(t)
	invite := f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(walletCodeTTL))
	type attempt struct {
		mailbox   string
		challenge emailTestChallenge
		code      string
	}
	candidates := []attempt{{mailbox: "invite-first@example.test"}, {mailbox: "invite-second@example.test"}}
	for i := range candidates {
		c := &candidates[i]
		c.challenge = f.start(t, c.mailbox)
		c.code = f.mail.code(t, c.mailbox)
	}
	start := make(chan struct{})
	results := make(chan int, len(candidates))
	responses := make([]*httptest.ResponseRecorder, len(candidates))
	for i, candidate := range candidates {
		go func() {
			<-start
			responses[i] = req(f.h, "POST", "/api/auth/email/verify", nil,
				emailVerifyBody(t, candidate.challenge, candidate.mailbox, candidate.code, invite), f.headers)
			results <- i
		}()
	}
	close(start)
	successes, loser := 0, -1
	for range candidates {
		i := <-results
		if responses[i].Code == 200 {
			successes++
		} else {
			requireEmailError(t, responses[i], 400, "invalid_invite")
			loser = i
		}
	}
	if successes != 1 || loser < 0 {
		t.Fatal("one invitation did not yield exactly one registration")
	}
	if err := f.pg.Read(context.Background(), func(s *State) error {
		if len(s.Registered) != 1 || len(s.Ledger) != 1 || len(s.Sessions) != 1 {
			t.Error("invitation race created extra accounts, credits or sessions")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	next := f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(walletCodeTTL))
	c := candidates[loser]
	expect(t, req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, c.challenge, c.mailbox, c.code, next), f.headers), 200)
}

func TestPostgresEmailInviteRetriesAreRateLimited(t *testing.T) {
	f := setupEmailAuth(t)
	const mailbox = "invite-rate@example.test"
	ch := f.start(t, mailbox)
	otp := f.mail.code(t, mailbox)
	payload := emailVerifyBody(t, ch, mailbox, otp)
	for range 60 {
		requireEmailError(t, req(f.h, "POST", "/api/auth/email/verify", nil, payload, f.headers), 400, "invite_required")
	}
	limited := req(f.h, "POST", "/api/auth/email/verify", nil, payload, f.headers)
	requireEmailError(t, limited, 429, "email_rate_limited")
	if limited.Header().Get("Retry-After") != "60" {
		t.Fatal("verification throttle omitted Retry-After")
	}
	f.advance(time.Minute)
	invite := f.seedWalletCode(t, walletCodeInvite, f.api.Wallet.owner, f.now.Add(walletCodeTTL))
	expect(t, req(f.h, "POST", "/api/auth/email/verify", nil, emailVerifyBody(t, ch, mailbox, otp, invite), f.headers), 200)
}
