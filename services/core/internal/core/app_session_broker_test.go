package core

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAppSessionBrokerHistoryAdmissionAndCoalescing(t *testing.T) {
	b, now, p := brokerFixture(t)
	b.history = make(map[string]deviceSessionSummary)
	s := brokerCreate(t, b, p, "history", "node")
	if b.Pending(s.NodeID) != "" {
		t.Fatal("uncommitted reservation was presented to a node")
	}
	if _, ok, err := b.Claim(s.NodeID); err != nil || ok {
		t.Fatal("uncommitted reservation was claimable")
	}
	first := b.history[s.ID]
	b.byID[s.ID].historyAdmitted = true
	c := brokerClaim(t, b, s)
	if err := b.Ready(s.NodeID, s.ID, c.Lease); err != nil {
		t.Fatal(err)
	}
	b.ackHistoryLocked(first)
	latest := b.history[s.ID]
	if latest.Revision != 3 || latest.Status != "READY" || latest.StartedAt == nil {
		t.Fatal("an older write acknowledgement lost the newest snapshot")
	}
	*now = now.Add(time.Second)
	b.RevokeNode(s.NodeID, "node_revoked")
	revoked := b.history[s.ID]
	if revoked.Status != "STOPPED" || revoked.Release != "pending" || revoked.StoppedAt == nil {
		t.Fatal("revocation did not record the stop and pending release")
	}
	*now = now.Add(brokerLease + brokerCleanupGrace)
	b.Sweep(nil, nil)
	unknown := b.history[s.ID]
	if unknown.Release != "unconfirmed" || unknown.ReleasedAt != nil || unknown.Revision <= latest.Revision {
		t.Fatal("expired release was incorrectly confirmed")
	}
}

func brokerFixture(t *testing.T) (*appSessionBroker, *time.Time, appSessionPrincipal) {
	t.Helper()
	b := newAppSessionBroker()
	now := time.Unix(1500000000, 0)
	b.now = func() time.Time { return now }
	return b, &now, appSessionPrincipal{TenantID: "tenant", AccountID: "owner", CredentialID: "login", ExpiresAt: now.Add(time.Hour)}
}

func brokerWantError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var got *appSessionError
	if !errors.As(err, &got) || got.Status != status || got.Code != code {
		t.Fatalf("got %v; want HTTP %d %s", err, status, code)
	}
}

func brokerCreate(t *testing.T, b *appSessionBroker, owner appSessionPrincipal, key, node string) appSessionStatus {
	t.Helper()
	s, replay, err := b.Create(owner, key, node, []string{node})
	if err != nil || replay || s.Status != "PENDING" || s.Release != "not_claimed" || s.Generation != 1 || !strings.HasPrefix(s.ID, "aps_") || len(s.ID) != 36 {
		t.Fatalf("create: %+v replay=%v err=%v", s, replay, err)
	}
	return s
}

func brokerClaim(t *testing.T, b *appSessionBroker, s appSessionStatus) appSessionClaim {
	t.Helper()
	if b.Pending(s.NodeID) != s.ID {
		t.Fatal("pending reservation unavailable to durable fence")
	}
	c, ok, err := b.Claim(s.NodeID)
	if err != nil || !ok || c.SessionID != s.ID || c.Capability != brokerCapability || c.LeaseMS != 10000 || c.Generation != 1 || !strings.HasPrefix(c.Lease, "ngpu_") || len(c.Lease) != 53 {
		t.Fatalf("claim: %+v ok=%v err=%v", c, ok, err)
	}
	if b.Pending(s.NodeID) != "" {
		t.Fatal("claimed reservation still pending")
	}
	return c
}

func TestAppSessionBrokerSelectionAndIsolation(t *testing.T) {
	b, _, p := brokerFixture(t)
	s := brokerCreate(t, b, p, "same", "first")
	replay, ok, err := b.Create(p, "same", "first", nil)
	if err != nil || !ok || replay.ID != s.ID {
		t.Fatalf("idempotency failed: %+v %v %v", replay, ok, err)
	}
	_, _, err = b.Create(p, "same", "second", []string{"second"})
	brokerWantError(t, err, http.StatusConflict, "IDEMPOTENCY_KEY_REUSED")
	otherLogin := p
	otherLogin.CredentialID = "new-login"
	_, _, err = b.Create(otherLogin, "same", "second", []string{"second"})
	brokerWantError(t, err, http.StatusConflict, "APP_SESSION_ACTIVE")
	_, _, _, err = b.Attach(otherLogin, s.ID)
	brokerWantError(t, err, http.StatusNotFound, "APP_SESSION_NOT_FOUND")
	if got, err := b.Status(otherLogin, s.ID); err != nil || got.ID != s.ID {
		t.Fatalf("same account cannot recover status: %+v %v", got, err)
	}
	other := p
	other.TenantID = "another-tenant"
	_, err = b.Status(other, s.ID)
	brokerWantError(t, err, http.StatusNotFound, "APP_SESSION_NOT_FOUND")
	if got := b.List(other); len(got) != 0 {
		t.Fatalf("cross-tenant leak: %+v", got)
	}
	_, _, err = b.Create(other, "same", "first", []string{"first", "second"})
	brokerWantError(t, err, http.StatusConflict, "NODE_BUSY")
	_, _, err = b.Create(other, "same", "offline", []string{"first", "second"})
	brokerWantError(t, err, http.StatusConflict, "NODE_UNAVAILABLE")
	selected, _, err := b.Create(other, "same", "", []string{"first", "third", "second"})
	if err != nil || selected.NodeID != "third" {
		t.Fatalf("deterministic next eligible node: %+v %v", selected, err)
	}
	result, err := b.Stop(otherLogin, s.ID)
	if err != nil || result.Release != "not_claimed" || b.Busy(s.NodeID) {
		t.Fatalf("unclaimed stop: %+v %v", result, err)
	}
}

func TestAppSessionBrokerConcurrentReservations(t *testing.T) {
	b, _, p := brokerFixture(t)
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 20)
	for i := 0; i < cap(results); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			owner := p
			owner.AccountID = fmt.Sprint(i)
			_, _, err := b.Create(owner, "same", "shared", []string{"shared"})
			results <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	winners := 0
	for err := range results {
		if err == nil {
			winners++
		} else {
			brokerWantError(t, err, http.StatusConflict, "NODE_BUSY")
		}
	}
	if winners != 1 {
		t.Fatalf("wanted one reservation, got %d", winners)
	}
}

func TestAppSessionBrokerMediaAndGenerations(t *testing.T) {
	b, _, p := brokerFixture(t)
	s := brokerCreate(t, b, p, "key", "node")
	state, stream, detach, err := b.Attach(p, s.ID)
	if err != nil || state.Status != "PENDING" {
		t.Fatalf("attach: %+v %v", state, err)
	}
	defer detach()
	_, _, _, err = b.Attach(p, s.ID)
	brokerWantError(t, err, http.StatusConflict, "STREAM_ALREADY_ATTACHED")
	c := brokerClaim(t, b, s)
	_, err = b.Command("other-node", s.ID, c.Lease)
	brokerWantError(t, err, http.StatusNotFound, "APP_SESSION_NOT_FOUND")
	_, err = b.Command(s.NodeID, s.ID, "wrong-lease")
	brokerWantError(t, err, http.StatusUnauthorized, "INVALID_NODE_LEASE")
	if err = b.Ready(s.NodeID, s.ID, c.Lease); err != nil {
		t.Fatal(err)
	}
	if start, ready := <-stream, <-stream; start.Status != "STARTING" || ready.Status != "READY" {
		t.Fatalf("startup states: %+v %+v", start, ready)
	}
	_, err = b.Speak(p, s.ID, strings.Repeat("你", 121))
	brokerWantError(t, err, http.StatusBadRequest, "INVALID_SPEECH_TEXT")
	_, err = b.Speak(p, s.ID, "仅一次\x00")
	brokerWantError(t, err, http.StatusBadRequest, "INVALID_SPEECH_TEXT")
	first, err := b.Speak(p, s.ID, "第一句话")
	if err != nil || first.Generation != 2 {
		t.Fatalf("speak: %+v %v", first, err)
	}
	command, err := b.Command(s.NodeID, s.ID, c.Lease)
	if err != nil || command.Command == nil || command.Command.Text != "第一句话" || command.Command.Type != "speak" || command.Generation != 2 {
		t.Fatalf("command: %+v %v", command, err)
	}
	if frame := <-stream; frame.Type != "state" || frame.Generation != 2 {
		t.Fatalf("missing generation marker: %+v", frame)
	}
	oldAudio := appSessionEvent{Type: "audio", Generation: 2, Seq: 1, Data: "AAE="}
	if err := b.Chunk(s.NodeID, s.ID, c.Lease, oldAudio); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Interrupt(p, s.ID); err != nil {
		t.Fatal(err)
	}
	brokerWantError(t, b.Chunk(s.NodeID, s.ID, c.Lease, oldAudio), http.StatusConflict, "STALE_GENERATION")
	if frame := <-stream; frame.Type != "state" || frame.Generation != 3 {
		t.Fatalf("queued stale audio not purged: %+v", frame)
	}
	command, err = b.Command(s.NodeID, s.ID, c.Lease)
	if err != nil || command.Command == nil || command.Command.Type != "interrupt" || command.Generation != 3 {
		t.Fatalf("interrupt: %+v %v", command, err)
	}
	command, err = b.Command(s.NodeID, s.ID, c.Lease)
	if err != nil || command.Command != nil {
		t.Fatalf("delivered command replayed: %+v %v", command, err)
	}
	var jpegBytes bytes.Buffer
	if err := jpeg.Encode(&jpegBytes, image.NewGray(image.Rect(0, 0, 320, 180)), nil); err != nil {
		t.Fatal(err)
	}
	video := appSessionEvent{Type: "video", Generation: 3, Seq: 1, Data: base64.StdEncoding.EncodeToString(jpegBytes.Bytes())}
	if err := b.Chunk(s.NodeID, s.ID, c.Lease, video); err != nil {
		t.Fatal(err)
	}
	brokerWantError(t, b.Chunk(s.NodeID, s.ID, c.Lease, video), http.StatusConflict, "INVALID_SEQUENCE")
	invalid := appSessionEvent{Type: "audio", Generation: 3, Seq: 2, Data: "AAE=\n"}
	brokerWantError(t, b.Chunk(s.NodeID, s.ID, c.Lease, invalid), http.StatusBadRequest, "INVALID_MEDIA_CHUNK")
	if frame := <-stream; frame != video {
		t.Errorf("unexpected media relay: %+v", frame)
	}
	detach()
	terminal := <-stream
	if terminal.Type != "state" || terminal.Status != "STOPPED" || !b.Busy(s.NodeID) {
		t.Fatalf("detach failed to transition/hold: %+v", terminal)
	}
	if _, open := <-stream; open {
		t.Fatal("terminal stream did not close")
	}
}

func TestAppSessionBrokerLeaseCleanupAndOldReceipts(t *testing.T) {
	b, now, p := brokerFixture(t)
	s := brokerCreate(t, b, p, "first", "node")
	_, _, _, err := b.Attach(p, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := brokerClaim(t, b, s)
	*now = now.Add(9 * time.Second)
	if err := b.CanRenew(s.NodeID, s.ID, c.Lease); err != nil {
		t.Fatal(err)
	}
	if err := b.Ready(s.NodeID, s.ID, c.Lease); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Second)
	brokerWantError(t, b.CanRenew(s.NodeID, s.ID, c.Lease), http.StatusGone, "APP_SESSION_ENDED")
	result, err := b.Status(p, s.ID)
	if err != nil || result.Status != "FAILED" || result.Reason != "lease_expired" || result.Release != "pending" || !b.Busy(s.NodeID) {
		t.Fatalf("expired/cooldown state: %+v %v", result, err)
	}
	_, _, err = b.Create(p, "second", s.NodeID, []string{s.NodeID})
	brokerWantError(t, err, http.StatusConflict, "NODE_BUSY")
	*now = now.Add(brokerCleanupGrace)
	b.Sweep(nil, nil)
	result, err = b.Status(p, s.ID)
	if err != nil || result.Release != "unconfirmed" || b.Busy(s.NodeID) {
		t.Fatalf("unconfirmed release: %+v %v", result, err)
	}
	next := brokerCreate(t, b, p, "second", s.NodeID)
	for range 2 {
		if err := b.End(s.NodeID, s.ID, c.Lease, "stopped"); err != nil {
			t.Fatal(err)
		}
	}
	if b.Pending(s.NodeID) != next.ID {
		t.Fatal("late historical receipt cleared a new reservation")
	}
	result, err = b.Status(p, s.ID)
	if err != nil || result.Release != "confirmed" || result.Reason != "lease_expired" {
		t.Fatalf("historical receipt not recorded without rewriting outcome: %+v %v", result, err)
	}
}

func TestAppSessionBrokerRenewedOverThirtySecondsAndRevoked(t *testing.T) {
	b, now, p := brokerFixture(t)
	s := brokerCreate(t, b, p, "first", "node")
	_, _, _, err := b.Attach(p, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := brokerClaim(t, b, s)
	if err := b.Ready(s.NodeID, s.ID, c.Lease); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		*now = now.Add(8 * time.Second)
		if _, err := b.Command(s.NodeID, s.ID, c.Lease); err != nil {
			t.Fatal(err)
		}
	}
	b.Sweep(func(got appSessionPrincipal) bool {
		// A callback may inspect the broker without creating a lock inversion.
		return got != p || !b.Busy(s.NodeID)
	}, nil)
	result, err := b.Status(p, s.ID)
	if err != nil || result.Status != "STOPPED" || result.Reason != "auth_revoked" || result.Release != "pending" {
		t.Fatalf("revocation after >30s: %+v %v", result, err)
	}
	_, err = b.Command(s.NodeID, s.ID, c.Lease)
	brokerWantError(t, err, http.StatusGone, "APP_SESSION_ENDED")
	if err := b.End(s.NodeID, s.ID, c.Lease, "stopped"); err != nil || b.Busy(s.NodeID) {
		t.Fatalf("clean receipt did not release device: %v", err)
	}
	replay, ok, err := b.Create(p, "first", s.NodeID, []string{s.NodeID})
	if err != nil || !ok || replay.ID != s.ID || replay.Release != "confirmed" {
		t.Fatalf("terminal idempotency: %+v %v %v", replay, ok, err)
	}
	*now = now.Add(brokerRetention)
	next := brokerCreate(t, b, p, "first", s.NodeID)
	if next.ID == s.ID {
		t.Fatal("idempotency record did not expire")
	}
}

func TestAppSessionBrokerBackpressureAndDeadlines(t *testing.T) {
	b, now, p := brokerFixture(t)
	forgot := brokerCreate(t, b, p, "forgot", "node")
	*now = now.Add(brokerAttach)
	b.Sweep(nil, nil)
	if status, _ := b.Status(p, forgot.ID); status.Reason != "attach_timeout" || b.Busy(forgot.NodeID) {
		t.Fatalf("attach watchdog: %+v", status)
	}
	startup := brokerCreate(t, b, p, "startup", "node")
	_, _, _, err := b.Attach(p, startup.ID)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(brokerStartup)
	b.Sweep(nil, nil)
	if status, _ := b.Status(p, startup.ID); status.Reason != "startup_timeout" || b.Busy(startup.NodeID) {
		t.Fatalf("startup watchdog: %+v", status)
	}
	s := brokerCreate(t, b, p, "slow", "node")
	_, stream, _, err := b.Attach(p, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := brokerClaim(t, b, s)
	if err := b.Ready(s.NodeID, s.ID, c.Lease); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= brokerStreamDepth-1; i++ {
		err = b.Chunk(s.NodeID, s.ID, c.Lease, appSessionEvent{Type: "audio", Generation: 1, Seq: uint64(i), Data: "AAA="})
		if i <= brokerStreamDepth-2 && err != nil {
			t.Fatal(err)
		}
	}
	brokerWantError(t, err, http.StatusGone, "APP_SESSION_ENDED")
	if got := <-stream; got.Status != "FAILED" {
		t.Fatalf("overflow did not notify stream: %+v", got)
	}
	if status, _ := b.Status(p, s.ID); status.Reason != "stream_backpressure" || !b.Busy(s.NodeID) {
		t.Fatalf("overflow watchdog did not protect cleanup: %+v", status)
	}
}

func TestAppSessionBrokerDurableBlockAndAccountQuota(t *testing.T) {
	b, now, p := brokerFixture(t)
	blocked := map[string]bool{"cpu": true, "previous-gpu": true}
	_, _, err := b.Create(p, "quota", "previous-gpu", []string{"cpu", "previous-gpu", "available"}, blocked)
	brokerWantError(t, err, http.StatusConflict, "NODE_BUSY")
	s, replay, err := b.Create(p, "quota", "", []string{"cpu", "previous-gpu", "available"}, blocked)
	if err != nil || replay || s.NodeID != "available" {
		t.Fatalf("durable blocked selection: %+v %v %v", s, replay, err)
	}
	if _, err := b.Stop(p, s.ID); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < brokerMaxAccountRecords; i++ {
		s := brokerCreate(t, b, p, fmt.Sprint(i), "available")
		if _, err := b.Stop(p, s.ID); err != nil {
			t.Fatal(err)
		}
	}
	_, _, err = b.Create(p, "next", "available", []string{"available"})
	brokerWantError(t, err, http.StatusTooManyRequests, "APP_SESSION_RATE_LIMIT")
	if got, replay, err := b.Create(p, "quota", "", nil); err != nil || !replay || got.ID != s.ID {
		t.Fatalf("account quota hid idempotent replay: %+v %v %v", got, replay, err)
	}
	other := p
	other.AccountID = "other"
	otherSession := brokerCreate(t, b, other, "other", "available")
	if _, err := b.Stop(other, otherSession.ID); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(brokerRetention)
	brokerCreate(t, b, p, "allowed-again", "available")
}

func TestAppSessionBrokerCredentialExpiry(t *testing.T) {
	b, now, p := brokerFixture(t)
	p.ExpiresAt = now.Add(time.Second)
	s := brokerCreate(t, b, p, "key", "node")
	_, stream, _, err := b.Attach(p, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := brokerClaim(t, b, s)
	<-stream // STARTING
	*now = now.Add(time.Second)
	b.Sweep(nil, nil)
	if state := <-stream; state.Status != "STOPPED" {
		t.Fatalf("credential expiry did not terminate stream: %+v", state)
	}
	_, err = b.Command(s.NodeID, s.ID, c.Lease)
	brokerWantError(t, err, http.StatusGone, "APP_SESSION_ENDED")
	_, err = b.Status(p, s.ID)
	brokerWantError(t, err, http.StatusUnauthorized, "APP_SESSION_AUTH_EXPIRED")
	p.CredentialID, p.ExpiresAt = "new", now.Add(time.Hour)
	if status, err := b.Status(p, s.ID); err != nil || status.Reason != "auth_expired" || status.Release != "pending" {
		t.Fatalf("new login could not recover expiry outcome: %+v %v", status, err)
	}
}

func TestAppSessionBrokerMediaValidationBudget(t *testing.T) {
	b, now, p := brokerFixture(t)
	s := brokerCreate(t, b, p, "key", "node")
	c := brokerClaim(t, b, s)
	if err := b.Ready(s.NodeID, s.ID, c.Lease); err != nil {
		t.Fatal(err)
	}
	event := appSessionEvent{Type: "audio", Generation: 1, Seq: 1, Data: "not base64"}
	for range brokerMediaBurst {
		brokerWantError(t, b.Chunk(s.NodeID, s.ID, c.Lease, event), http.StatusBadRequest, "INVALID_MEDIA_CHUNK")
	}
	event.Data = "AAA="
	brokerWantError(t, b.Chunk(s.NodeID, s.ID, c.Lease, event), http.StatusTooManyRequests, "APP_MEDIA_RATE_LIMIT")
	*now = now.Add(34 * time.Millisecond)
	if err := b.Chunk(s.NodeID, s.ID, c.Lease, event); err != nil {
		t.Fatalf("validation quota should refill without consuming seq: %v", err)
	}
}
