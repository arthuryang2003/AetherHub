package core

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublicRegistrationConfigAndCanonicalPeer(t *testing.T) {
	const secret = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	t.Setenv("CORE_PUBLIC_REGISTRATION", "0")
	t.Setenv("CORE_PUBLIC_REGISTRATION_TRUST_FILE", "broken")
	if c, err := loadPublicRegistration(nil, nil, false); c != nil || err != nil {
		t.Fatal("sealed feature should not read credentials")
	}
	accounts, wallet := &accountSet{}, &walletConfig{owner: "configured"}
	t.Setenv("CORE_PUBLIC_REGISTRATION", "true")
	if _, err := loadPublicRegistration(accounts, wallet, true); err == nil {
		t.Fatal("unknown opt-in must be rejected")
	}
	t.Setenv("CORE_PUBLIC_REGISTRATION", "1")
	if _, err := loadPublicRegistration(accounts, wallet, true); err == nil {
		t.Fatal("relative secret path accepted")
	}
	p := filepath.Join(t.TempDir(), "trust")
	t.Setenv("CORE_PUBLIC_REGISTRATION_TRUST_FILE", p)
	for _, bad := range []string{secret + "\n\n", " " + secret, strings.ToUpper(secret), secret + "\r", ""} {
		if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadPublicRegistration(accounts, wallet, true); err == nil {
			t.Fatal("invalid secret contents accepted")
		}
	}
	if err := os.WriteFile(p, []byte(secret+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPublicRegistration(accounts, nil, true); err == nil {
		t.Fatal("signup accepted without a revocation owner")
	}
	cfg, err := loadPublicRegistration(accounts, wallet, true)
	if err != nil || cfg.gatewayTag != digest(secret) {
		t.Fatal("valid secret did not load")
	}
	key := func(ip string) (string, bool) {
		h := make(http.Header)
		h.Set("X-Aether-Client-IP", ip)
		h.Set("X-Aether-Registration-Auth", secret)
		return cfg.clientKey(h)
	}
	for _, bad := range []string{"::", "::ffff:0.0.0.0", "fe80::a%zone", "198.51.100.7:1234", " 198.51.100.7", "1.2.3.4,5.6.7.8", "ff02::1"} {
		if _, ok := key(bad); ok {
			t.Fatal("malformed peer accepted")
		}
	}
	for peer, expected := range map[string]string{"::ffff:198.51.100.7": "198.51.100.7", "198.51.100.7": "198.51.100.7", "2001:db8:100:2::1": "2001:db8:100:2::/64", "2001:db8:100:2:2222:3333:4444:5555": "2001:db8:100:2::/64"} {
		if got, ok := key(peer); !ok || got != expected {
			t.Fatalf("wrong normalized peer for %s", peer)
		}
	}
}

func TestPublicRegistrationBoundedAdmission(t *testing.T) {
	var throttle publicSignupThrottle
	at := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	if !throttle.admit("192.0.2.1", at) || !throttle.admit("192.0.2.1", at) || throttle.admit("192.0.2.1", at) {
		t.Fatal("concurrency admission not bounded")
	}
	throttle.release()
	throttle.release()
	for i := 2; i < publicRegistrationPerClient; i++ {
		if !throttle.admit("192.0.2.1", at) {
			t.Fatal("unexpected client rejection")
		}
		throttle.release()
	}
	if throttle.admit("192.0.2.1", at) || !throttle.admit("192.0.2.1", at.Add(publicRegistrationWindow)) {
		t.Fatal("client quota or expiry incorrect")
	}
	throttle.release()
	var aggregate publicSignupThrottle
	winners := 0
	for i := 0; i < 512; i++ {
		if aggregate.admit(fmt.Sprintf("2001:db8:%x::/64", i), at) {
			winners++
			aggregate.release()
		}
	}
	if winners != publicRegistrationPerWindow {
		t.Fatalf("rotating clients admitted %d", winners)
	}
}

func TestPublicRegistrationPersistentAdmissionCaps(t *testing.T) {
	at := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)
	s := NewState()
	for i := 0; i < publicRegistrationDaily; i++ {
		s.Registered[fmt.Sprint(i)] = registeredAccount{CreatedAt: at, SelfRegistered: true, RevokedAt: at}
	}
	s.Registered["old-invite"] = registeredAccount{CreatedAt: at}
	if life, daily := publicSignupCapacity(s, at); !life || daily {
		t.Fatal("daily quota failed to count persisted/revoked public rows")
	}
	if life, daily := publicSignupCapacity(s, at.Add(23*time.Hour)); !life || !daily {
		t.Fatal("daily quota did not reset on UTC boundary")
	}
	for i := publicRegistrationDaily; i < publicRegistrationLifetime; i++ {
		s.Registered[fmt.Sprint(i)] = registeredAccount{CreatedAt: at.Add(-48 * time.Hour), SelfRegistered: true}
	}
	if life, _ := publicSignupCapacity(s, at); life {
		t.Fatal("lifetime public cap was not enforced")
	}
}

func TestOwnedGPUWindowsOnlyLeavesLinuxCPUAvailable(t *testing.T) {
	f := setupGPU(t, nil)
	ownedGPUFixture(t, f)
	id, device := ownedGPUPair(t, f, f.operator, "0.2.0")
	if err := f.store.Update(context.Background(), func(s *State) error {
		n := s.Nodes[id]
		n.Platform = "linux"
		s.Nodes[id] = n
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, device), 200)
	f.api.NodeGPUWindowsOnly = true
	f.h = f.api.Handler()
	w := req(f.h, "GET", "/api/nodes/capabilities", nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"gpu_platforms":["windows"]`) {
		t.Fatal("Windows-only platform policy missing")
	}
	w = req(f.h, "GET", "/api/nodes", nil, "", f.operator)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), ownedLiveTalkingCapability) || !strings.Contains(w.Body.String(), "cpu-summary-v1") {
		t.Fatal("historical Linux GPU advertisement not sealed")
	}
	ownedGPUCreate(t, f, f.operator, "explicit-linux", id, 409)
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, device), 400)
	expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, `{"capabilities":["cpu-summary-v1"]}`, device), 200)
}
