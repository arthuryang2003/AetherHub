package core

import (
	"crypto/subtle"
	"errors"
	"hash/maphash"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	publicRegistrationPerClient  = 3
	publicRegistrationPerWindow  = 24
	publicRegistrationConcurrent = 2
	publicRegistrationWindow     = 10 * time.Minute
	publicRegistrationDaily      = 48
	publicRegistrationLifetime   = 512
	registrationStoreLimit       = 2048
)

type publicRegistrationConfig struct{ gatewayTag string }

func loadPublicRegistration(a *accountSet, wallet *walletConfig, publicBearer bool) (*publicRegistrationConfig, error) {
	switch os.Getenv("CORE_PUBLIC_REGISTRATION") {
	case "", "0":
		return nil, nil
	case "1":
	default:
		return nil, errors.New("CORE_PUBLIC_REGISTRATION must be 0 or 1")
	}
	if a == nil || wallet == nil || !publicBearer {
		return nil, errors.New("public signup requires public bearer and a file-provisioned wallet/revocation owner")
	}
	path := os.Getenv("CORE_PUBLIC_REGISTRATION_TRUST_FILE")
	bad := errors.New("CORE_PUBLIC_REGISTRATION_TRUST_FILE must be an absolute path to a readable, regular 64-hex secret file")
	if !filepath.IsAbs(path) {
		return nil, bad
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 64 || info.Size() > 66 {
		return nil, bad
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, bad
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, bad
	}
	b, err := io.ReadAll(io.LimitReader(f, 67))
	if err != nil {
		return nil, bad
	}
	secret := string(b)
	if strings.HasSuffix(secret, "\r\n") {
		secret = strings.TrimSuffix(secret, "\r\n")
	} else {
		secret = strings.TrimSuffix(secret, "\n")
	}
	if !nodeTaskLowerHex(secret, 64) {
		return nil, bad
	}
	return &publicRegistrationConfig{gatewayTag: digest(secret)}, nil
}

func (a *API) publicRegistrationOpen() bool {
	return a.PublicRegistration != nil && nodeTaskLowerHex(a.PublicRegistration.gatewayTag, 64) && a.PublicBearer && a.PrivateAccounts != nil && a.Wallet != nil
}

// Only the internal Next-to-Core bridge can authenticate the exact client peer
// recorded at Caddy. Ignore forwarded and direct socket addresses here.
func (cfg *publicRegistrationConfig) clientKey(h http.Header) (string, bool) {
	ip, auth := h.Values("X-Aether-Client-IP"), h.Values("X-Aether-Registration-Auth")
	if len(ip) != 1 || len(auth) != 1 || len(ip[0]) > 45 || !nodeTaskLowerHex(auth[0], 64) || subtle.ConstantTimeCompare([]byte(cfg.gatewayTag), []byte(digest(auth[0]))) != 1 {
		return "", false
	}
	addr, err := netip.ParseAddr(ip[0])
	if err != nil || addr.Zone() != "" || addr.IsUnspecified() || addr.IsMulticast() {
		return "", false
	}
	addr = addr.Unmap()
	if addr.IsUnspecified() || addr.IsMulticast() {
		return "", false
	}
	if addr.Is4() {
		return addr.String(), true
	}
	return netip.PrefixFrom(addr, 64).Masked().String(), true
}

type publicSignupThrottle struct {
	mu      sync.Mutex
	seed    maphash.Seed
	ready   bool
	clients [512]loginWindow
	global  loginWindow
	inUse   int
}

func renewSignupWindow(w *loginWindow, now time.Time) {
	if !now.Before(w.until) {
		w.until, w.attempts = now.Add(publicRegistrationWindow), 0
	}
}

func (g *publicSignupThrottle) admit(client string, at time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.ready {
		g.seed, g.ready = maphash.MakeSeed(), true
	}
	bucket := &g.clients[maphash.String(g.seed, client)%uint64(len(g.clients))]
	renewSignupWindow(bucket, at)
	renewSignupWindow(&g.global, at)
	if bucket.attempts >= publicRegistrationPerClient || g.global.attempts >= publicRegistrationPerWindow || g.inUse >= publicRegistrationConcurrent {
		return false
	}
	bucket.attempts++
	g.global.attempts++
	g.inUse++
	return true
}

func (g *publicSignupThrottle) release() {
	g.mu.Lock()
	g.inUse--
	g.mu.Unlock()
}

// The durable cap counts revoked names, never deletes existing users, and keeps
// public capacity independent of historical or newly invited rows. The total
// cap applies only to new rows. The daily limit applies across broker restarts.
func publicSignupCapacity(s *State, at time.Time) (lifetime, daily bool) {
	day := at.UTC().Truncate(24 * time.Hour)
	end := day.Add(24 * time.Hour)
	count, today := 0, 0
	for _, account := range s.Registered {
		if !account.SelfRegistered {
			continue
		}
		count++
		if !account.CreatedAt.Before(day) && account.CreatedAt.Before(end) {
			today++
		}
	}
	return count < publicRegistrationLifetime, today < publicRegistrationDaily
}
