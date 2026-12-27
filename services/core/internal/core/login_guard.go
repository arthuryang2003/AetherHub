package core

import (
	"crypto/subtle"
	"hash/maphash"
	"log"
	"sync"
	"time"
)

const privateLoginWindow = time.Minute
const privateLoginPerBucket = 5
const privateLoginGlobal = 48
const privateLoginConcurrent = 3

type loginWindow struct {
	until    time.Time
	attempts int
}

func (w *loginWindow) renew(at time.Time) {
	if !at.Before(w.until) {
		w.until, w.attempts = at.Add(privateLoginWindow), 0
	}
}

// loginThrottle does not identify clients by forwarding headers. Account-name
// buckets have a fixed memory bound and equal behavior for unrecognized names;
// the global budget and concurrency guard also bound bcrypt under distributed
// inputs. Public delivery still requires an authenticated, rate-limited edge.
type loginThrottle struct {
	mu           sync.Mutex
	seed         maphash.Seed
	initialized  bool
	accounts     [512]loginWindow
	global       loginWindow
	limitedAudit loginWindow
	inFlight     int
}

func (g *loginThrottle) admit(username string, at time.Time) bool {
	return g.admitWithin(username, at, privateLoginPerBucket, privateLoginGlobal, privateLoginConcurrent)
}

func (g *loginThrottle) admitWithin(key string, at time.Time, perBucket, global, concurrent int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.initialized {
		g.seed = maphash.MakeSeed()
		g.initialized = true
	}
	bucket := &g.accounts[maphash.String(g.seed, key)%uint64(len(g.accounts))]
	bucket.renew(at)
	g.global.renew(at)
	if bucket.attempts >= perBucket || g.global.attempts >= global || g.inFlight >= concurrent {
		return false
	}
	bucket.attempts++
	g.global.attempts++
	g.inFlight++
	return true
}

func (g *loginThrottle) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inFlight--
}

func (a *API) auditLogin(outcome string) {
	if a.PrivateAccounts == nil {
		return
	}
	if outcome == "limited" {
		// Sample rejected-at-entry requests so unauthenticated traffic cannot use
		// the throttle audit event as a log-volume amplifier.
		g := &a.privateAuth
		g.mu.Lock()
		g.limitedAudit.renew(a.Engine.now())
		g.limitedAudit.attempts = min(3, g.limitedAudit.attempts+1)
		emit := g.limitedAudit.attempts <= 2
		g.mu.Unlock()
		if !emit {
			return
		}
	}
	// Do not record usernames, passwords, sessions, addresses or payloads.
	log.Printf("core audit event=private_login outcome=%s", outcome)
}

func credentialTag(entry account) string { return digest("private-session\x00" + entry.PasswordHash) }

func (a *API) newSession(tenant, username string, expires time.Time) Session {
	session := Session{Tenant: tenant, Expires: expires}
	if a.PublicBearer {
		session.Transport = authModePublicBearer
	}
	if a.PrivateAccounts != nil {
		session.Username = username
		session.CredentialTag = credentialTag(a.PrivateAccounts.users[username])
	}
	return session
}

func (a *API) validSession(s Session, at time.Time) bool {
	if !s.Expires.After(at) || (a.PublicBearer && s.Transport != authModePublicBearer) || (!a.PublicBearer && s.Transport != "" && s.Transport != authModeCookie) {
		return false
	}
	if a.PrivateAccounts == nil {
		if a.PublicBearer {
			return false
		}
		_, exists := demoAccounts[s.Tenant]
		return exists && s.Username == "" && s.CredentialTag == ""
	}
	entry, exists := a.PrivateAccounts.users[s.Username]
	return exists && s.Tenant == entry.Tenant && subtle.ConstantTimeCompare([]byte(s.CredentialTag), []byte(credentialTag(entry))) == 1
}
