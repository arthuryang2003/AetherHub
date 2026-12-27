package core

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"image/jpeg"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	brokerAppID             = "livetalking"
	brokerCapability        = "livetalking-cuda-v1"
	brokerExecution         = "user_node"
	brokerLease             = 10 * time.Second
	brokerCleanupGrace      = 5 * time.Second
	brokerStartup           = 30 * time.Second
	brokerAttach            = 15 * time.Second
	brokerMaxLive           = 10 * time.Minute
	brokerRetention         = 15 * time.Minute
	brokerMaxReservations   = 16
	brokerMaxRecords        = 2048
	brokerMaxAccountRecords = 32
	brokerStreamDepth       = 8
	brokerMediaRate         = 30 // validation attempts per second per lease
	brokerMediaBurst        = 12
	brokerMediaUnit         = int64(time.Second)
)

type appSessionPrincipal struct {
	TenantID, AccountID, CredentialID string
	ExpiresAt                         time.Time
}

type appSessionStatus struct {
	ID         string `json:"id"`
	AppID      string `json:"app_id"`
	Execution  string `json:"execution"`
	NodeID     string `json:"node_id"`
	Status     string `json:"status"`
	Generation uint64 `json:"generation"`
	Reason     string `json:"reason,omitempty"`
	Release    string `json:"release"`
}

type appSessionEvent struct {
	Type       string `json:"type"`
	Generation uint64 `json:"generation"`
	Seq        uint64 `json:"seq,omitempty"`
	Data       string `json:"data,omitempty"`
	Status     string `json:"status,omitempty"`
}

type appSessionClaim struct {
	SessionID  string `json:"session_id"`
	AppID      string `json:"app_id"`
	Capability string `json:"capability"`
	Lease      string `json:"lease"`
	LeaseMS    int    `json:"lease_ms"`
	Generation uint64 `json:"generation"`
}

type appSessionCommand struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type appSessionCommandResponse struct {
	LeaseMS    int                `json:"lease_ms"`
	Generation uint64             `json:"generation"`
	Command    *appSessionCommand `json:"command,omitempty"`
}

type appSessionError struct {
	Status int
	Code   string
}

func (e *appSessionError) Error() string        { return e.Code }
func brokerError(status int, code string) error { return &appSessionError{Status: status, Code: code} }

func brokerPrincipalOK(p appSessionPrincipal, now time.Time) bool {
	return p.TenantID != "" && p.AccountID != "" && p.CredentialID != "" && now.Before(p.ExpiresAt)
}

type brokerAccountKey struct{ tenant, account string }

func brokerAccountOf(p appSessionPrincipal) brokerAccountKey {
	return brokerAccountKey{p.TenantID, p.AccountID}
}

type brokerIdempotencyKey struct {
	owner           brokerAccountKey
	credential, key string
}

type brokerIdempotencyEntry struct {
	id, requestedNode string
	expires           time.Time
}

type brokerSession struct {
	mediaRefilledAt                  time.Time
	mediaCredits                     int64
	owner                            appSessionPrincipal
	view                             appSessionStatus
	storedAt, terminalAt, leaseUntil time.Time
	lease                            string
	command                          *appSessionCommand
	seq                              uint64
	attached                         bool
	stream                           chan appSessionEvent
	historyAdmitted                  bool
	history                          deviceSessionSummary
}

func (s *brokerSession) live() bool { return s.terminalAt.IsZero() }
func (s *brokerSession) stateEvent() appSessionEvent {
	return appSessionEvent{Type: "state", Status: s.view.Status, Generation: s.view.Generation}
}

// appSessionBroker holds only transient, process-local state. Every reservation,
// state transition, media publication and lease renewal is serialized by mu. The
// caller supplies already-authenticated principals, authorized Node IDs, ordered
// eligible candidates, and periodic credential/eligibility revalidation.
type appSessionBroker struct {
	mu        sync.Mutex
	now       func() time.Time
	byID      map[string]*brokerSession
	byNode    map[string]*brokerSession
	byAccount map[brokerAccountKey]*brokerSession
	idem      map[brokerIdempotencyKey]brokerIdempotencyEntry
	history   map[string]deviceSessionSummary // bounded, coalesced lifecycle snapshots awaiting persistence
}

func newAppSessionBroker() *appSessionBroker {
	return &appSessionBroker{
		now: time.Now, byID: make(map[string]*brokerSession), byNode: make(map[string]*brokerSession),
		byAccount: make(map[brokerAccountKey]*brokerSession), idem: make(map[brokerIdempotencyKey]brokerIdempotencyEntry),
	}
}

func brokerToken(prefix string, n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", brokerError(http.StatusServiceUnavailable, "BROKER_UNAVAILABLE")
	}
	return prefix + hex.EncodeToString(raw), nil
}

func (b *appSessionBroker) Create(p appSessionPrincipal, idemKey, requestedNode string, eligibleNodeIDs []string, durableBlocked ...map[string]bool) (appSessionStatus, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if !brokerPrincipalOK(p, now) {
		return appSessionStatus{}, false, brokerError(http.StatusUnauthorized, "APP_SESSION_AUTH_EXPIRED")
	}
	if len(idemKey) == 0 || len(idemKey) > 128 {
		return appSessionStatus{}, false, brokerError(http.StatusBadRequest, "INVALID_IDEMPOTENCY_KEY")
	}
	b.reapLocked(now)
	account := brokerAccountOf(p)
	key := brokerIdempotencyKey{account, p.CredentialID, idemKey}
	if prior, ok := b.idem[key]; ok {
		if requestedNode != prior.requestedNode {
			return appSessionStatus{}, false, brokerError(http.StatusConflict, "IDEMPOTENCY_KEY_REUSED")
		}
		return b.byID[prior.id].view, true, nil
	}
	if b.byAccount[account] != nil {
		return appSessionStatus{}, false, brokerError(http.StatusConflict, "APP_SESSION_ACTIVE")
	}
	selected := ""
	eligible := false
	for _, id := range eligibleNodeIDs {
		if id == "" || (requestedNode != "" && id != requestedNode) {
			continue
		}
		eligible = true
		if b.byNode[id] == nil && (len(durableBlocked) == 0 || !durableBlocked[0][id]) {
			selected = id
			break
		}
	}
	if selected == "" {
		code := "NO_ELIGIBLE_NODE"
		if eligible {
			code = "NODE_BUSY"
		} else if requestedNode != "" {
			code = "NODE_UNAVAILABLE"
		}
		return appSessionStatus{}, false, brokerError(http.StatusConflict, code)
	}
	if len(b.byNode) >= brokerMaxReservations || len(b.byID) >= brokerMaxRecords || len(b.idem) >= brokerMaxRecords ||
		len(b.history) >= brokerMaxRecords {
		return appSessionStatus{}, false, brokerError(http.StatusServiceUnavailable, "BROKER_CAPACITY")
	}
	// An account cycling short-lived sessions cannot monopolize global history.
	retained := 0
	for _, s := range b.byID {
		if brokerAccountOf(s.owner) == account {
			retained++
			if retained >= brokerMaxAccountRecords {
				return appSessionStatus{}, false, brokerError(http.StatusTooManyRequests, "APP_SESSION_RATE_LIMIT")
			}
		}
	}
	id, err := brokerToken("aps_", 16)
	if err != nil {
		return appSessionStatus{}, false, err
	}
	if b.byID[id] != nil { // Never overwrite even in the event of an entropy collision.
		return appSessionStatus{}, false, brokerError(http.StatusServiceUnavailable, "BROKER_UNAVAILABLE")
	}
	s := &brokerSession{owner: p, storedAt: now, view: appSessionStatus{
		ID: id, AppID: brokerAppID, Execution: brokerExecution, NodeID: selected,
		Status: "PENDING", Generation: 1, Release: "not_claimed",
	}}
	b.byID[id], b.byNode[selected], b.byAccount[account] = s, s, s
	b.idem[key] = brokerIdempotencyEntry{id, requestedNode, now.Add(brokerRetention)}
	if b.history != nil {
		s.history = deviceSessionSummary{ID: id, Owner: account, CreatedAt: summaryTime(now)}
		b.recordHistoryLocked(s, now)
	}
	return s.view, false, nil
}

func (b *appSessionBroker) ownerLocked(p appSessionPrincipal, id string, sameCredential bool) (*brokerSession, error) {
	now := b.now()
	if !brokerPrincipalOK(p, now) {
		return nil, brokerError(http.StatusUnauthorized, "APP_SESSION_AUTH_EXPIRED")
	}
	s := b.byID[id]
	if s == nil || brokerAccountOf(s.owner) != brokerAccountOf(p) || (sameCredential && s.owner.CredentialID != p.CredentialID) {
		return nil, brokerError(http.StatusNotFound, "APP_SESSION_NOT_FOUND")
	}
	b.expireLocked(s, now)
	return s, nil
}

func (b *appSessionBroker) Status(p appSessionPrincipal, id string) (appSessionStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, err := b.ownerLocked(p, id, false)
	if err != nil {
		return appSessionStatus{}, err
	}
	return s.view, nil
}

// List shows live sessions and pending cleanup reservations for the account.
// Direct status lookup retains recent terminal outcomes for idempotent replay.
func (b *appSessionBroker) List(p appSessionPrincipal) []appSessionStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	out := make([]appSessionStatus, 0)
	if !brokerPrincipalOK(p, now) {
		return out
	}
	for _, s := range b.byNode {
		if brokerAccountOf(s.owner) == brokerAccountOf(p) {
			b.expireLocked(s, now)
			if s.live() || s.view.Release == "pending" {
				out = append(out, s.view)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (b *appSessionBroker) Attach(p appSessionPrincipal, id string) (appSessionEvent, <-chan appSessionEvent, func(), error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, err := b.ownerLocked(p, id, true)
	if err != nil {
		return appSessionEvent{}, nil, nil, err
	}
	if !s.live() {
		return appSessionEvent{}, nil, nil, brokerError(http.StatusGone, "APP_SESSION_ENDED")
	}
	if s.attached {
		return appSessionEvent{}, nil, nil, brokerError(http.StatusConflict, "STREAM_ALREADY_ATTACHED")
	}
	s.attached, s.stream = true, make(chan appSessionEvent, brokerStreamDepth)
	return s.stateEvent(), s.stream, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if s.live() {
			b.terminateLocked(s, b.now(), "STOPPED", "stream_disconnected")
		}
	}, nil
}

func (b *appSessionBroker) Speak(p appSessionPrincipal, id, text string) (appSessionStatus, error) {
	return b.enqueue(p, id, appSessionCommand{Type: "speak", Text: text})
}

func (b *appSessionBroker) Interrupt(p appSessionPrincipal, id string) (appSessionStatus, error) {
	return b.enqueue(p, id, appSessionCommand{Type: "interrupt"})
}

func (b *appSessionBroker) enqueue(p appSessionPrincipal, id string, command appSessionCommand) (appSessionStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, err := b.ownerLocked(p, id, true)
	if err != nil {
		return appSessionStatus{}, err
	}
	if !s.live() {
		return appSessionStatus{}, brokerError(http.StatusGone, "APP_SESSION_ENDED")
	}
	if s.view.Status != "READY" || !s.attached {
		return appSessionStatus{}, brokerError(http.StatusConflict, "APP_SESSION_NOT_READY")
	}
	if command.Type == "speak" && (len(command.Text) > 600 || !utf8.ValidString(command.Text) || utf8.RuneCountInString(command.Text) > 120 || strings.TrimSpace(command.Text) == "" || strings.ContainsFunc(command.Text, unicode.IsControl)) {
		return appSessionStatus{}, brokerError(http.StatusBadRequest, "INVALID_SPEECH_TEXT")
	}
	s.view.Generation++
	s.seq = 0
	// Only the newest generation matters; a command replaces undelivered work.
	s.command = &command
	b.emitStateLocked(s, true)
	return s.view, nil
}

func (b *appSessionBroker) Stop(p appSessionPrincipal, id string) (appSessionStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, err := b.ownerLocked(p, id, false)
	if err != nil {
		return appSessionStatus{}, err
	}
	b.terminateLocked(s, b.now(), "STOPPED", "user_stopped")
	return s.view, nil
}

// Pending reports the exact reservation Core is about to protect with a durable
// fence. The integration serializes Node operations with its execution gate.
func (b *appSessionBroker) Pending(nodeID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.byNode[nodeID]; s != nil {
		b.expireLocked(s, b.now())
		if s.view.Status == "PENDING" && (b.history == nil || s.historyAdmitted) {
			return s.view.ID
		}
	}
	return ""
}

func (b *appSessionBroker) Claim(nodeID string) (appSessionClaim, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.byNode[nodeID]
	if s == nil {
		return appSessionClaim{}, false, nil
	}
	now := b.now()
	b.expireLocked(s, now)
	if s.view.Status != "PENDING" || (b.history != nil && !s.historyAdmitted) {
		return appSessionClaim{}, false, nil
	}
	lease, err := brokerToken("ngpu_", 24)
	if err != nil {
		return appSessionClaim{}, false, err
	}
	s.lease, s.leaseUntil, s.view.Status, s.view.Release = lease, now.Add(brokerLease), "STARTING", "pending"
	b.recordHistoryLocked(s, now)
	b.emitStateLocked(s, false)
	return appSessionClaim{
		SessionID: s.view.ID, AppID: brokerAppID, Capability: brokerCapability, Lease: lease,
		LeaseMS: int(brokerLease.Milliseconds()), Generation: s.view.Generation,
	}, true, nil
}

func (b *appSessionBroker) nodeLocked(nodeID, id, lease string, terminalOK bool) (*brokerSession, time.Time, error) {
	now := b.now()
	s := b.byID[id]
	if s == nil || s.view.NodeID != nodeID {
		return nil, now, brokerError(http.StatusNotFound, "APP_SESSION_NOT_FOUND")
	}
	if s.lease == "" || subtle.ConstantTimeCompare([]byte(lease), []byte(s.lease)) != 1 {
		return nil, now, brokerError(http.StatusUnauthorized, "INVALID_NODE_LEASE")
	}
	b.expireLocked(s, now)
	if !s.live() && !terminalOK {
		return nil, now, brokerError(http.StatusGone, "APP_SESSION_ENDED")
	}
	return s, now, nil
}

// CanRenew checks the exact live lease without renewal or command consumption.
func (b *appSessionBroker) CanRenew(nodeID, id, lease string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _, err := b.nodeLocked(nodeID, id, lease, false)
	return err
}

func (b *appSessionBroker) Command(nodeID, id, lease string) (appSessionCommandResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, now, err := b.nodeLocked(nodeID, id, lease, false)
	if err != nil {
		return appSessionCommandResponse{}, err
	}
	s.leaseUntil = now.Add(brokerLease)
	result := appSessionCommandResponse{LeaseMS: int(brokerLease.Milliseconds()), Generation: s.view.Generation, Command: s.command}
	s.command = nil
	return result, nil
}

func (b *appSessionBroker) Ready(nodeID, id, lease string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, now, err := b.nodeLocked(nodeID, id, lease, false)
	if err != nil {
		return err
	}
	if s.view.Status == "READY" {
		return nil
	}
	s.view.Status = "READY"
	if b.history != nil {
		started := summaryTime(now)
		s.history.StartedAt = &started
		b.recordHistoryLocked(s, now)
	}
	b.emitStateLocked(s, false)
	return nil
}

func (b *appSessionBroker) checkChunkLocked(nodeID, id, lease string, event appSessionEvent) (*brokerSession, time.Time, error) {
	s, now, err := b.nodeLocked(nodeID, id, lease, false)
	if err != nil {
		return nil, now, err
	}
	if s.view.Status != "READY" {
		return nil, now, brokerError(http.StatusConflict, "APP_SESSION_NOT_READY")
	}
	if event.Generation < s.view.Generation {
		return nil, now, brokerError(http.StatusConflict, "STALE_GENERATION")
	}
	if event.Generation != s.view.Generation {
		return nil, now, brokerError(http.StatusConflict, "INVALID_GENERATION")
	}
	if event.Seq <= s.seq || (s.seq == 0 && event.Seq != 1) {
		return nil, now, brokerError(http.StatusConflict, "INVALID_SEQUENCE")
	}
	return s, now, nil
}

func (b *appSessionBroker) Chunk(nodeID, id, lease string, event appSessionEvent) error {
	b.mu.Lock()
	s, now, err := b.checkChunkLocked(nodeID, id, lease, event)
	if err == nil && !s.takeMediaCredit(now) {
		err = brokerError(http.StatusTooManyRequests, "APP_MEDIA_RATE_LIMIT")
	}
	b.mu.Unlock()
	if err != nil {
		return err
	}
	// Validate only after authentication; decode outside the global lock so a
	// single Node cannot block commands, renewals or cleanup for other accounts.
	if !brokerValidMedia(event) {
		return brokerError(http.StatusBadRequest, "INVALID_MEDIA_CHUNK")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s, now, err = b.checkChunkLocked(nodeID, id, lease, event)
	if err != nil {
		return err
	}
	s.seq = event.Seq
	if s.stream == nil {
		return nil // No pre-attachment media retention.
	}
	select {
	case s.stream <- event:
		return nil
	default:
		b.terminateLocked(s, now, "FAILED", "stream_backpressure")
		return brokerError(http.StatusGone, "APP_SESSION_ENDED")
	}
}

// Keep a single rate budget across generations; rapidly issuing speak/interrupt
// does not reset it. An admitted malformed chunk costs validation budget but
// does not consume sequence, and stale generations are rejected before charging.
func (s *brokerSession) takeMediaCredit(now time.Time) bool {
	const capacity = brokerMediaUnit * brokerMediaBurst
	elapsed := now.Sub(s.mediaRefilledAt)
	if s.mediaRefilledAt.IsZero() || elapsed >= time.Second {
		s.mediaRefilledAt, s.mediaCredits = now, capacity
	} else if elapsed > 0 {
		s.mediaRefilledAt = now
		s.mediaCredits = min(capacity, s.mediaCredits+int64(elapsed)*brokerMediaRate)
	}
	if s.mediaCredits < brokerMediaUnit {
		return false
	}
	s.mediaCredits -= brokerMediaUnit
	return true
}

func brokerValidMedia(event appSessionEvent) bool {
	if event.Status != "" || len(event.Data) == 0 {
		return false
	}
	var limit int
	switch event.Type {
	case "video":
		limit = 64 * 1024
	case "audio":
		limit = 3200
	default:
		return false
	}
	if len(event.Data) > base64.StdEncoding.EncodedLen(limit) {
		return false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(event.Data)
	if err != nil || len(raw) == 0 || len(raw) > limit || base64.StdEncoding.EncodeToString(raw) != event.Data {
		return false
	}
	if event.Type == "audio" {
		return len(raw)%2 == 0
	}
	if len(raw) < 4 || raw[0] != 0xff || raw[1] != 0xd8 || raw[len(raw)-2] != 0xff || raw[len(raw)-1] != 0xd9 {
		return false
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 320 || cfg.Height != 180 {
		return false
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	return err == nil && img.Bounds().Dx() == 320 && img.Bounds().Dy() == 180
}

func (b *appSessionBroker) End(nodeID, id, lease, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, now, err := b.nodeLocked(nodeID, id, lease, true)
	if err != nil {
		return err
	}
	if reason != "stopped" && reason != "failed" {
		return brokerError(http.StatusBadRequest, "INVALID_END_REASON")
	}
	status := "STOPPED"
	if reason == "failed" {
		status = "FAILED"
	}
	b.terminateLocked(s, now, status, "node_"+reason)
	if s.view.Release != "confirmed" {
		s.view.Release = "confirmed"
		if b.history != nil {
			released := summaryTime(now)
			s.history.ReleasedAt = &released
			b.recordHistoryLocked(s, now)
		}
	}
	b.releaseNodeLocked(s)
	return nil
}

func (b *appSessionBroker) Busy(nodeID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.byNode[nodeID]
	if s != nil {
		b.expireLocked(s, b.now())
	}
	return b.byNode[nodeID] != nil
}

func (b *appSessionBroker) RevokeNode(nodeID, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.byNode[nodeID]; s != nil {
		b.terminateLocked(s, b.now(), "STOPPED", reason)
	}
}

// RefreshPrincipal preserves the media lease and stream of this exact credential.
func (b *appSessionBroker) RefreshPrincipal(p appSessionPrincipal) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.byAccount[brokerAccountOf(p)]
	if s != nil && s.owner.CredentialID == p.CredentialID && brokerPrincipalOK(p, b.now()) {
		s.owner.ExpiresAt = p.ExpiresAt
	}
}

func (b *appSessionBroker) RevokePrincipal(p appSessionPrincipal, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.byAccount[brokerAccountOf(p)]; s != nil && p.CredentialID == s.owner.CredentialID {
		b.terminateLocked(s, b.now(), "STOPPED", reason)
	}
}

func (b *appSessionBroker) RevokeAccount(tenantID, accountID, reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.byAccount[brokerAccountKey{tenantID, accountID}]; s != nil {
		b.terminateLocked(s, b.now(), "STOPPED", reason)
	}
}

// Sweep expires local deadlines and revalidates live sessions from a snapshot.
// Callbacks never run under the broker lock; a stale snapshot cannot affect a
// new reservation, because termination applies to the original session only.
func (b *appSessionBroker) Sweep(validOwner func(appSessionPrincipal) bool, validNode func(string) bool) {
	b.mu.Lock()
	b.reapLocked(b.now())
	type liveSession struct {
		session *brokerSession
		owner   appSessionPrincipal
		node    string
	}
	var live []liveSession
	if validOwner != nil || validNode != nil {
		live = make([]liveSession, 0, len(b.byAccount))
		for _, s := range b.byAccount {
			live = append(live, liveSession{s, s.owner, s.view.NodeID})
		}
	}
	b.mu.Unlock()
	for _, item := range live {
		s, owner, node := item.session, item.owner, item.node
		reason := ""
		if validOwner != nil && !validOwner(owner) {
			reason = "auth_revoked"
		} else if validNode != nil && !validNode(node) {
			reason = "node_unavailable"
		}
		if reason != "" {
			b.mu.Lock()
			b.terminateLocked(s, b.now(), "STOPPED", reason)
			b.mu.Unlock()
		}
	}
}

func (b *appSessionBroker) emitStateLocked(s *brokerSession, flush bool) {
	if s.stream == nil {
		return
	}
	if flush {
		for {
			select {
			case <-s.stream:
				continue
			default:
			}
			break
		}
	}
	// Non-flush states only occur prior to READY (there are then no media).
	s.stream <- s.stateEvent()
}

func (b *appSessionBroker) releaseNodeLocked(s *brokerSession) {
	if b.byNode[s.view.NodeID] == s {
		delete(b.byNode, s.view.NodeID)
	}
}

func (b *appSessionBroker) terminateLocked(s *brokerSession, now time.Time, status, reason string) {
	if !s.live() {
		return
	}
	s.terminalAt, s.view.Status, s.view.Reason, s.command = now, status, reason, nil
	if b.history != nil {
		stopped := summaryTime(now)
		s.history.StoppedAt = &stopped
		b.recordHistoryLocked(s, now)
	}
	delete(b.byAccount, brokerAccountOf(s.owner))
	if s.lease == "" {
		b.releaseNodeLocked(s)
	}
	if s.stream != nil {
		b.emitStateLocked(s, true)
		close(s.stream)
		s.stream = nil
	}
}

func (b *appSessionBroker) expireLocked(s *brokerSession, now time.Time) {
	if s.live() {
		switch {
		case !brokerPrincipalOK(s.owner, now):
			b.terminateLocked(s, now, "STOPPED", "auth_expired")
		case !s.attached && !now.Before(s.storedAt.Add(brokerAttach)):
			b.terminateLocked(s, now, "FAILED", "attach_timeout")
		case s.lease != "" && !now.Before(s.leaseUntil):
			b.terminateLocked(s, now, "FAILED", "lease_expired")
		case s.view.Status != "READY" && !now.Before(s.storedAt.Add(brokerStartup)):
			b.terminateLocked(s, now, "FAILED", "startup_timeout")
		case !now.Before(s.storedAt.Add(brokerMaxLive)):
			b.terminateLocked(s, now, "STOPPED", "session_timeout")
		}
	}
	if !s.live() && s.view.Release == "pending" && !now.Before(s.leaseUntil.Add(brokerCleanupGrace)) {
		s.view.Release = "unconfirmed"
		b.recordHistoryLocked(s, now)
		b.releaseNodeLocked(s)
	}
}

func (b *appSessionBroker) reapLocked(now time.Time) {
	for _, s := range b.byNode {
		b.expireLocked(s, now)
	}
	for key, entry := range b.idem {
		if !now.Before(entry.expires) {
			delete(b.idem, key)
		}
	}
	for id, s := range b.byID {
		if !s.live() && !now.Before(s.terminalAt.Add(brokerRetention)) {
			delete(b.byID, id)
		}
	}
}
