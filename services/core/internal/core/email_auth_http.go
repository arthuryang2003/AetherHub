package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const (
	authModeEmailCookie     = "email-cookie"
	emailTTL                = 10 * time.Minute
	emailResend             = time.Minute
	emailMaxWrong           = 5
	emailRegistrationPoints = 30
	emailSliding            = 7 * 24 * time.Hour
	emailAbsolute           = 30 * 24 * time.Hour
)

var mailboxLocal = regexp.MustCompile(`^[a-z0-9!#$%&'*+/=?^_{|}~-]+(\.[a-z0-9!#$%&'*+/=?^_{|}~-]+)*$`)
var mailboxDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
var emailCode = regexp.MustCompile(`^[0-9]{6}$`)

func normalizeMailbox(input string) string {
	email := strings.ToLower(strings.TrimSpace(input))
	local, domain, ok := strings.Cut(email, "@")
	if !ok || len(email) > 254 || len(local) > 64 || !mailboxLocal.MatchString(local) || !mailboxDomain.MatchString(domain) {
		return ""
	}
	return email
}

type emailAuthConfig struct {
	gateway                         publicRegistrationConfig
	codeKey                         []byte
	signup                          bool
	inviteBeforeSend                bool
	hourly                          int
	mailer                          emailMailer
	operatorEmail, operatorUsername string
	acceptMailbox                   func(string) bool // optional additional restriction for isolated mail delivery
}

func (cfg *emailAuthConfig) mailboxAllowed(email string) bool {
	return email != "" && (cfg.acceptMailbox == nil || cfg.acceptMailbox(email))
}

func (a *API) emailMode() bool      { return a.EmailAuth != nil }
func (a *API) publicAccounts() bool { return a.PublicBearer || a.emailMode() }

func (a *API) emailCredentialVersion(s *State, username string) int64 {
	if a.PrivateAccounts != nil {
		if _, ok := a.PrivateAccounts.users[username]; ok && username == a.EmailAuth.operatorUsername {
			return 1
		}
	}
	return s.Registered[username].CredentialVersion
}

func (cfg *emailAuthConfig) tag(scope, value string) string {
	mac := hmac.New(sha256.New, cfg.codeKey)
	_, _ = io.WriteString(mac, "aetherhub-email-v1\x00"+scope+"\x00"+value)
	return hex.EncodeToString(mac.Sum(nil))
}

func invalidEmailCode() error { return problem(400, "invalid_code", "Invalid verification code") }
func invalidMailbox() error   { return problem(400, "invalid_email", "Invalid email address") }
func emailUnavailable() error {
	return problem(503, "email_unavailable", "Email authentication is temporarily unavailable")
}
func emailAccountUnavailable() error {
	return problem(403, "account_unavailable", "Email sign-in cannot be completed")
}

func respondEmailError(c *gin.Context, err error) {
	var limit emailRateError
	var business *apiError
	switch {
	case errors.As(err, &limit):
		seconds := max(1, int((limit.delay+time.Second-1)/time.Second))
		c.Header("Retry-After", strconv.Itoa(seconds))
		respondError(c, problem(429, "email_rate_limited", "Too many requests. Try again later."))
	case errors.As(err, &business):
		respondError(c, business)
	default:
		// SQL/provider errors can contain addresses or provider internals.
		respondError(c, emailUnavailable())
	}
}

func (a *API) emailIngress(c *gin.Context) (*PGStore, string, bool) {
	if !a.emailMode() {
		respondError(c, missing())
		return nil, "", false
	}
	source, ok := a.EmailAuth.gateway.clientKey(c.Request.Header)
	if !ok {
		respondError(c, problem(403, "source_forbidden", "Trusted ingress is required"))
		return nil, "", false
	}
	pg, ok := a.Engine.Store.(*PGStore)
	if !ok || pg.namespace != authModeEmailCookie || a.EmailAuth.mailer == nil {
		respondError(c, emailUnavailable())
		return nil, "", false
	}
	return pg, a.EmailAuth.tag("source", source), true
}

func (a *API) emailStart(c *gin.Context) {
	pg, source, ok := a.emailIngress(c)
	if !ok {
		return
	}
	var in struct {
		Email      string `json:"email"`
		InviteCode string `json:"invite_code"`
	}
	if !readJSON(c, &in, 4096) {
		return
	}
	email := normalizeMailbox(in.Email)
	if !a.EmailAuth.mailboxAllowed(email) {
		respondError(c, invalidMailbox())
		return
	}
	id, err := newID("ech_")
	if err != nil {
		respondEmailError(c, err)
		return
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		respondEmailError(c, err)
		return
	}
	code := fmt.Sprintf("%06d", n.Int64())
	at := a.Engine.now()
	ch := emailChallenge{id: id, email: email, source: source, created: at, expires: at.Add(emailTTL),
		tag: a.EmailAuth.tag("code", id+"\x00"+email+"\x00"+code)}
	// Without an invitation, IP login must look the same for every address.
	// Only a bound identity will receive its code. Explicit invitations are
	// checked independently of mailbox existence and consumed only at verify.
	allowNew := a.EmailAuth.signup && (!a.EmailAuth.inviteBeforeSend || in.InviteCode != "")
	if allowNew && a.EmailAuth.inviteBeforeSend {
		if !validWalletCode(in.InviteCode, walletCodeInvite) {
			respondError(c, invalidEmailInvite())
			return
		}
		ch.inviteKey = walletCodeDigest(in.InviteCode)
		if !a.emailStartThrottle.admitWithin(source, at, 20, 120, 16) {
			respondEmailError(c, emailRateError{time.Minute})
			return
		}
		defer a.emailStartThrottle.release()
	}
	if err := pg.reserveEmailChallenge(c.Request.Context(), &ch, allowNew, a.EmailAuth.hourly, a); err != nil {
		respondEmailError(c, err)
		return
	}
	delivery := "accepted"
	if !allowNew {
		// Hide SMTP/SES response timing and status when only known addresses
		// receive mail. The durable reservation still counts toward every limit.
		if ch.deliver {
			go a.deliverEmail(pg, ch, code, true)
		}
	} else {
		delivery = a.deliverEmail(pg, ch, code, false)
		if delivery == "failed" {
			respondError(c, emailUnavailable())
			return
		}
	}
	c.JSON(202, gin.H{"challenge_id": id, "expires_in": 600, "resend_after": 60, "delivery": delivery})
}

func (a *API) deliverEmail(pg *PGStore, ch emailChallenge, code string, hidden bool) string {
	// Once reserved, a disconnect cannot cancel sending or the finalization.
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	delivery := a.EmailAuth.mailer.send(ctx, ch.email, code)
	cancel()
	ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if hidden && delivery == "failed" {
		delivery = "failed_hidden"
	}
	if err := pg.finishEmailChallenge(ctx, ch, delivery, a.Engine.now()); err != nil {
		// The reservation remains pending. A received code can still be
		// verified and a new send still observes the cooldown.
		return "unknown"
	}
	return delivery
}

func (a *API) emailVerify(c *gin.Context) {
	pg, source, ok := a.emailIngress(c)
	if !ok {
		return
	}
	// Keep network and database admission bounded without making the five
	// persisted wrong guesses depend on a process-level counter.
	if !a.emailVerifyThrottle.admitWithin(source, a.Engine.now(), 60, 240, 32) {
		respondEmailError(c, emailRateError{time.Minute})
		return
	}
	defer a.emailVerifyThrottle.release()
	var in struct {
		Email       string `json:"email"`
		Code        string `json:"code"`
		ChallengeID string `json:"challenge_id"`
		InviteCode  string `json:"invite_code"`
	}
	if !readJSON(c, &in, 4096) {
		return
	}
	email := normalizeMailbox(in.Email)
	if !a.EmailAuth.mailboxAllowed(email) {
		respondError(c, invalidMailbox())
		return
	}
	if !nodeOpaque(in.ChallengeID, "ech_") || !emailCode.MatchString(in.Code) {
		respondError(c, invalidEmailCode())
		return
	}
	ch := emailChallenge{id: in.ChallengeID, email: email, tag: a.EmailAuth.tag("code", in.ChallengeID+"\x00"+email+"\x00"+in.Code)}
	raw, err := newID("")
	if err != nil {
		respondEmailError(c, err)
		return
	}
	old := a.sessionToken(c.Request)
	if old != "" && a.NodesEnabled {
		a.nodeExecGate.Lock()
		defer a.nodeExecGate.Unlock()
	}
	ctx := c.Request.Context()
	var output gin.H
	var replaced Session
	err = pg.verifyEmailChallenge(ctx, ch, a.Engine.now, !a.EmailAuth.signup, func(tx pgx.Tx, expires time.Time) error {
		var user, tenant string
		err := tx.QueryRow(ctx, `SELECT username, tenant_id FROM auth_email_identities WHERE email=$1`, email).Scan(&user, &tenant)
		first := errors.Is(err, pgx.ErrNoRows)
		if err != nil && !first {
			return err
		}
		return pg.updateTx(ctx, tx, func(s *State) error {
			at := a.Engine.now()
			if !at.Before(expires) {
				return problem(400, "code_expired", "Request a new code")
			}
			if first {
				if !a.EmailAuth.signup {
					return emailAccountUnavailable()
				}
				user, tenant, err = a.createEmailAccount(ctx, tx, s, email, in.InviteCode, at)
				if err != nil {
					return err
				}
			}
			entry, active := a.activeAccount(s, user)
			version := a.emailCredentialVersion(s, user)
			if !active || entry.Tenant != tenant || version < 1 {
				return emailAccountUnavailable()
			}
			for tag, session := range s.Sessions {
				if !session.Expires.After(at) {
					delete(s.Sessions, tag)
				}
			}
			if old != "" {
				tag := digest(old)
				replaced = s.Sessions[tag]
				delete(s.Sessions, tag)
			}
			absolute := at.Add(emailAbsolute)
			session := Session{Tenant: tenant, Username: user, Expires: at.Add(emailSliding), AbsoluteExpires: &absolute,
				CredentialVersion: version, CredentialTag: credentialTag(entry), Transport: authModeEmailCookie}
			s.Sessions[digest(raw)] = session
			output = a.emailSessionView(s, session)
			output["new_account"] = first
			return nil
		})
	})
	if err != nil {
		respondEmailError(c, err)
		return
	}
	if old != "" && a.NodesEnabled {
		a.revokeAppSession(replaced, digest(old))
	}
	a.cookie(c, raw, int(emailSliding/time.Second))
	c.JSON(200, output)
}

func invalidEmailInvite() error {
	return problem(400, "invalid_invite", "Invitation code is invalid or no longer available")
}

func (a *API) createEmailAccount(ctx context.Context, tx pgx.Tx, s *State, email, inviteCode string, at time.Time) (string, string, error) {
	if inviteCode == "" {
		return "", "", problem(400, "invite_required", "An invitation code is required to register")
	}
	key := walletCodeDigest(inviteCode)
	if !validWalletCode(inviteCode, walletCodeInvite) || !a.validSignupInvite(s, key, at) {
		return "", "", invalidEmailInvite()
	}
	lifetime, daily := publicSignupCapacity(s, at)
	if !lifetime || len(s.Registered) >= registrationStoreLimit {
		return "", "", emailAccountUnavailable()
	}
	if !daily {
		until := at.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		return "", "", emailRateError{until.Sub(at)}
	}
	user, err := newID("member_")
	if err != nil {
		return "", "", err
	}
	tenant, err := newID("tenant_")
	if err != nil {
		return "", "", err
	}
	// Do not make a user's mailbox their public display name.
	entry := account{Username: user, Tenant: tenant, Name: "AetherHub User"}
	s.Registered[user] = registeredAccount{account: entry, CreatedAt: at, EmailInviteAccepted: true, CredentialVersion: 1}
	consumeSignupInvite(s, key, user, tenant, at)
	s.Ledger = append(s.Ledger, Ledger{Tenant: tenant, Type: "credit", Amount: emailRegistrationPoints, At: at})
	_, err = tx.Exec(ctx, `INSERT INTO auth_email_identities(email,username,tenant_id,created_at) VALUES ($1,$2,$3,$4)`,
		email, user, tenant, at)
	return user, tenant, err
}

func (a *API) emailSessionView(s *State, session Session) gin.H {
	out := a.sessionView(s, session.Tenant)
	out["expires_at"] = session.Expires.UTC().Format(time.RFC3339)
	return out
}

func (a *API) refreshEmailSession(c *gin.Context) {
	if !a.emailMode() {
		respondError(c, missing())
		return
	}
	if body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1)); err != nil || len(body) != 0 {
		respondError(c, problem(400, "invalid_json", "Session refresh requires an empty request"))
		return
	}
	raw := a.sessionToken(c.Request)
	tag := digest(raw)
	var session Session
	var out gin.H
	var ttl int
	if a.NodesEnabled {
		a.nodeExecGate.Lock()
		defer a.nodeExecGate.Unlock()
	}
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		at := a.Engine.now()
		session = s.Sessions[tag]
		session.Expires = at.Add(emailSliding)
		if session.Expires.After(*session.AbsoluteExpires) {
			session.Expires = *session.AbsoluteExpires
		}
		ttl = int((session.Expires.Sub(at) + time.Second - 1) / time.Second)
		s.Sessions[tag] = session
		out = a.emailSessionView(s, session)
		return nil
	})
	if err != nil {
		respondEmailError(c, err)
		return
	}
	if a.NodesEnabled {
		a.appSessions().RefreshPrincipal(appSessionPrincipal{TenantID: session.Tenant, AccountID: session.Username, CredentialID: tag, ExpiresAt: session.Expires})
	}
	a.cookie(c, raw, ttl)
	c.JSON(200, out)
}
