package core

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

const registrationPoints int64 = 8

var registrationUsername = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{2,31}$`)

type registeredAccount struct {
	account
	CreatedAt, RevokedAt time.Time
	SelfRegistered       bool       `json:",omitempty"`
	EmailInviteAccepted  bool       `json:"email_invite_accepted,omitempty"`
	EmailAdminSince      *time.Time `json:"email_admin_since,omitempty"`
	CredentialVersion    int64      `json:"credential_version,omitempty"`
}

func loadWalletAccess(a *accountSet, public bool) (*walletConfig, bool, error) {
	owner, enabled := os.Getenv("CORE_WALLET_OWNER_USERNAME"), os.Getenv("CORE_INVITE_REGISTRATION")
	if enabled != "" && enabled != "0" && enabled != "1" {
		return nil, false, errors.New("CORE_INVITE_REGISTRATION must be 0 or 1")
	}
	if owner == "" && enabled != "1" {
		return nil, false, nil
	}
	if a == nil {
		return nil, false, errors.New("wallet issuer requires an existing private account")
	}
	if _, ok := a.users[owner]; !ok {
		return nil, false, errors.New("wallet issuer must be a file-provisioned account")
	}
	if enabled == "1" && !public {
		return nil, false, errors.New("invitation signup requires public bearer authentication")
	}
	return &walletConfig{owner: owner}, enabled == "1", nil
}
func (a *API) registrationOpen() bool {
	return !a.emailMode() && a.RegistrationEnabled && a.Wallet != nil && a.PublicBearer && a.PrivateAccounts != nil
}
func registrationDenied() error {
	return problem(400, "registration_unavailable_or_invalid", "Registration cannot be completed with the provided information")
}
func registrationRateLimited(c *gin.Context, seconds int) {
	c.Header("Retry-After", strconv.Itoa(seconds))
	respondError(c, problem(429, "registration_limited", "Too many attempts; wait and try again"))
}

func (a *API) register(c *gin.Context) {
	if a.emailMode() {
		respondError(c, missing())
		return
	}
	if !a.registrationOpen() && !a.publicRegistrationOpen() {
		respondError(c, registrationDenied())
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	if err != nil || !utf8.Valid(body) {
		respondError(c, registrationDenied())
		return
	}
	in, ok := decodeUniqueJSONObject(body, []string{"username", "password", "invite_code"})
	if !ok {
		respondError(c, registrationDenied())
		return
	}
	var username, plaintext, suppliedInvite, codeKey string
	if json.Unmarshal(in["username"], &username) != nil || json.Unmarshal(in["password"], &plaintext) != nil {
		respondError(c, registrationDenied())
		return
	}
	// Keep mode selection tied to presence, not to invite validity/truthiness.
	// Null/duplicate fields already failed structural decoding above.
	self := in["invite_code"] == nil
	at := a.Engine.now()
	if self {
		if !a.publicRegistrationOpen() {
			respondError(c, registrationDenied())
			return
		}
		peer, trusted := a.PublicRegistration.clientKey(c.Request.Header)
		if !trusted {
			respondError(c, problem(403, "registration_gateway_required", "Public registration requires the platform gateway"))
			return
		}
		if !a.publicSignupAuth.admit(peer, at) {
			registrationRateLimited(c, int(publicRegistrationWindow/time.Second))
			return
		}
		defer a.publicSignupAuth.release()
	} else {
		if !a.registrationOpen() {
			respondError(c, registrationDenied())
			return
		}
		if !a.registrationAuth.admit(username, at) {
			registrationRateLimited(c, 60)
			return
		}
		defer a.registrationAuth.release()
		if json.Unmarshal(in["invite_code"], &suppliedInvite) != nil || !validWalletCode(suppliedInvite, walletCodeInvite) {
			respondError(c, registrationDenied())
			return
		}
		codeKey = walletCodeDigest(suppliedInvite)
	}
	if !registrationUsername.MatchString(username) || len(plaintext) < 12 || !validText(plaintext, 72) {
		respondError(c, registrationDenied())
		return
	}
	// Reject unavailable invitation codes and full ledgers before bcrypt; the
	// authoritative checks (including the per-UTC-day cap) are in the write.
	// Do not preflight name collisions: known names take the same bcrypt path.
	check := func(s *State, at time.Time) error {
		if len(s.Registered) >= registrationStoreLimit {
			return registrationDenied()
		}
		if !self {
			if !a.validSignupInvite(s, codeKey, at) {
				return registrationDenied()
			}
			return nil
		}
		lifetime, daily := publicSignupCapacity(s, at)
		if !lifetime {
			return registrationDenied()
		}
		if !daily {
			return problem(429, "registration_limited", "Too many registrations; wait and try again")
		}
		return nil
	}
	e := a.Engine.Store.Read(c.Request.Context(), func(s *State) error { return check(s, a.Engine.now()) })
	write := func(e error) {
		var apiErr *apiError
		if errors.As(e, &apiErr) && apiErr.status == http.StatusTooManyRequests {
			now := a.Engine.now().UTC()
			seconds := max(1, int(now.Truncate(24*time.Hour).Add(24*time.Hour).Sub(now)/time.Second))
			registrationRateLimited(c, seconds)
			return
		}
		jsonOutput(c, 201, gin.H{"registered": true}, e)
	}
	if e != nil {
		write(e)
		return
	}
	if c.Request.Context().Err() != nil {
		return
	}
	password, e := bcrypt.GenerateFromPassword([]byte(plaintext), bcrypt.DefaultCost)
	if e != nil {
		respondError(c, e)
		return
	}
	id, e := newID("reg-")
	if e != nil {
		respondError(c, e)
		return
	}
	e = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		at := a.Engine.now()
		if err := check(s, at); err != nil {
			return err
		}
		if !a.registrationNameAvailable(s, username) {
			return registrationDenied()
		}
		if _, known := a.PrivateAccounts.tenants[id]; known {
			return errors.New("registration tenant identity collision")
		}
		for _, other := range s.Registered {
			if other.Tenant == id {
				return errors.New("registration tenant identity collision")
			}
		}
		record := registeredAccount{account: account{Username: username, Tenant: id, Name: username, PasswordHash: string(password)}, CreatedAt: at, SelfRegistered: self}
		s.Registered[username] = record
		if !self {
			consumeSignupInvite(s, codeKey, username, id, at)
		}
		s.Ledger = append(s.Ledger, Ledger{Tenant: id, Type: "credit", Amount: registrationPoints, At: at})
		return nil
	})
	write(e)
}
func (a *API) registrationNameAvailable(s *State, user string) bool {
	if _, known := a.PrivateAccounts.users[user]; known {
		return false
	}
	if _, reserved := demoAccounts[user]; reserved {
		return false
	}
	if _, known := s.Registered[user]; known {
		return false
	}
	return true
}
func (a *API) validSignupInvite(s *State, codeKey string, at time.Time) bool {
	invite, ok := s.WalletCodes[codeKey]
	return ok && a.availableInvite(invite, s.Registered[invite.IssuedBy], at)
}

func (a *API) availableInvite(invite walletCode, issuer registeredAccount, at time.Time) bool {
	if a.Wallet == nil || invite.Kind != walletCodeInvite || !invite.UsedAt.IsZero() || !at.Before(invite.ExpiresAt) {
		return false
	}
	return invite.IssuedBy == a.Wallet.owner || (a.emailAdmin(issuer) && !invite.IssuedAt.Before(*issuer.EmailAdminSince))
}

func consumeSignupInvite(s *State, codeKey, username, tenant string, at time.Time) {
	invite := s.WalletCodes[codeKey]
	invite.UsedAt, invite.UsedBy, invite.UsedTenant = at, username, tenant
	s.WalletCodes[codeKey] = invite
}
func (a *API) revokeRegistered(c *gin.Context) {
	if !a.mayAdminister(c) {
		respondError(c, problem(403, "owner_required", "Administrator access required"))
		return
	}
	if !readJSON(c, &struct{}{}, 64) {
		return
	}
	var memberTenant string
	a.nodeExecGate.Lock()
	e := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		if !a.administers(c, s) {
			return problem(403, "owner_required", "Administrator access required")
		}
		name := c.Param("username")
		entry, ok := s.Registered[name]
		if !ok {
			return missing()
		}
		if a.emailAdmin(entry) {
			return problem(403, "protected_admin", "Remove administrator privileges before revoking an account")
		}
		if entry.RevokedAt.IsZero() {
			entry.RevokedAt = a.Engine.now()
			if entry.CredentialVersion > 0 {
				entry.CredentialVersion++
			}
			s.Registered[name] = entry
		}
		for k, v := range s.Sessions {
			if v.Username == name && v.Tenant == entry.Tenant {
				delete(s.Sessions, k)
			}
		}
		for k, n := range s.Nodes {
			if n.Owner == name && n.Tenant == entry.Tenant && n.RevokedAt.IsZero() {
				n.RevokedAt = entry.RevokedAt
				s.Nodes[k] = n
				invalidateNodeTasks(s, n.ID, entry.RevokedAt)
			}
		}
		memberTenant = entry.Tenant
		for k, p := range s.NodePairings {
			if p.Owner == name && p.Tenant == entry.Tenant && p.Status == "approved" {
				p.Status = "denied"
				s.NodePairings[k] = p
			}
		}
		return nil
	})
	if e == nil && a.NodesEnabled {
		a.appSessions().RevokeAccount(memberTenant, c.Param("username"), "account_revoked")
		if a.emailMode() {
			id := chatAccountID(memberTenant, c.Param("username"))
			a.chatRelay.invalidate(func(j *chatRelayJob) bool { return j.cmd.AccountID == id }, chatSignedOut())
		}
	}
	a.nodeExecGate.Unlock()
	if e != nil {
		respondError(c, e)
		return
	}
	c.Status(http.StatusNoContent)
}

func (a *API) activeAccount(s *State, username string) (account, bool) {
	if a.PrivateAccounts == nil {
		return account{}, false
	}
	if entry, ok := a.PrivateAccounts.users[username]; ok {
		return entry, true
	}
	if !a.publicAccounts() {
		return account{}, false
	}
	entry, ok := s.Registered[username]
	return entry.account, ok && entry.RevokedAt.IsZero() && (!a.emailMode() || entry.CredentialVersion > 0)
}
func (a *API) authenticateStored(ctx context.Context, username, password string) (account, bool, error) {
	if a.PrivateAccounts == nil {
		tenant, ok := a.authenticate(username, password)
		return account{Username: username, Tenant: tenant}, ok, nil
	}
	if len(password) == 0 || len(password) > 72 {
		return account{}, false, nil
	}
	var entry account
	var ok bool
	if e := a.Engine.Store.Read(ctx, func(s *State) error { entry, ok = a.activeAccount(s, username); return nil }); e != nil {
		return account{}, false, e
	}
	hash := a.PrivateAccounts.fallbackHash
	if ok {
		hash = entry.PasswordHash
	}
	valid := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	return entry, ok && valid, nil
}
func (a *API) checkStoredActor(c *gin.Context, s *State) error {
	raw := a.sessionToken(c.Request)
	sess, ok := s.Sessions[digest(raw)]
	if raw == "" || !ok || sess.Tenant != tenantOf(c) || sess.Username != c.GetString(usernameKey) || !a.validStoredSession(s, sess, a.Engine.now()) {
		return problem(401, "unauthenticated", "Sign in required")
	}
	return nil
}

func (a *API) validStoredSession(state *State, s Session, at time.Time) bool {
	if a.emailMode() {
		entry, ok := a.activeAccount(state, s.Username)
		return ok && s.Transport == authModeEmailCookie && s.Expires.After(at) && s.AbsoluteExpires != nil &&
			s.AbsoluteExpires.After(at) && !s.Expires.After(*s.AbsoluteExpires) && entry.Tenant == s.Tenant &&
			s.CredentialVersion > 0 && a.emailCredentialVersion(state, s.Username) == s.CredentialVersion &&
			subtle.ConstantTimeCompare([]byte(s.CredentialTag), []byte(credentialTag(entry))) == 1
	}
	if a.PrivateAccounts == nil {
		return a.validSession(s, at)
	}
	if !s.Expires.After(at) || (a.PublicBearer && s.Transport != authModePublicBearer) || (!a.PublicBearer && s.Transport != "" && s.Transport != authModeCookie) {
		return false
	}
	entry, ok := a.activeAccount(state, s.Username)
	return ok && entry.Tenant == s.Tenant && subtle.ConstantTimeCompare([]byte(s.CredentialTag), []byte(credentialTag(entry))) == 1
}
