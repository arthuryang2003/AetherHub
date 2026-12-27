package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"time"

	"aetherhub/node/internal/chatbridge"
	"aetherhub/node/internal/chathistory"
	"aetherhub/node/internal/nodeendpoint"
)

const nodeBeatInterval = 15 * time.Second

// Stop serving history when an expected heartbeat and its request budget have elapsed.
const chatHeartbeatLifetime = nodeBeatInterval + nodeendpoint.NodeTimeout

var chatAccountID = regexp.MustCompile(`^cha_[a-f0-9]{64}$`)
var errChatBindingChanged = errors.New("local device account binding changed")
var errChatAction = errors.New("chat storage action is unavailable in the current local state")

type ChatStatus string

const (
	ChatDisabled         ChatStatus = "disabled"
	ChatWaitingHeartbeat ChatStatus = "waiting_heartbeat"
	ChatBindingRejected  ChatStatus = "binding_rejected"
	ChatNotPrimary       ChatStatus = "not_primary"
	ChatOpening          ChatStatus = "opening"
	ChatAvailable        ChatStatus = "available"
	ChatUnavailable      ChatStatus = "unavailable"
)

// NodeStatus is safe to deliver to a UI. OnlineUntil uses the local heartbeat
// freshness window, which may end before the device credential expires.
type NodeStatus struct {
	Running, Online, ChatEnabled, Primary              bool
	Paused, PauseConfirmed                             bool
	LastHeartbeat, OnlineUntil, AuthorizationExpiresAt time.Time
	Chat                                               ChatStatus
}

type chatHost struct {
	mu              sync.Mutex
	changed         chan struct{}
	status          NodeStatus
	epoch           uint64
	run             *chatRun
	boundCredential credential
	boundAccount    string
	bindingPinned   bool
	bindingChanged  bool
	clearing        bool

	transport func(string) (chatbridge.Transport, error)
	open      func(context.Context, string) (*chathistory.Store, error)
	clear     func(context.Context, string) error
}

func newChatHost() *chatHost {
	return &chatHost{
		changed: make(chan struct{}, 1),
		status:  NodeStatus{Chat: ChatDisabled},
		transport: func(token string) (chatbridge.Transport, error) {
			t, err := chatbridge.NewHTTPTransport(token)
			if err != nil {
				return nil, err
			}
			return heartbeatChatTransport{t}, nil
		},
		open:  chathistory.Open,
		clear: chathistory.ClearLocal,
	}
}

// A failed poll invalidates reachability for chat. An uncertain result is
// handled by Bridge without ever resending the current operation receipt.
type heartbeatChatTransport struct{ chatbridge.Transport }

func (t heartbeatChatTransport) Poll(ctx context.Context, p chatbridge.PollRequest) ([]byte, error) {
	raw, err := t.Transport.Poll(ctx, p)
	if errors.Is(err, chatbridge.ErrUnconfirmed) {
		return nil, chatbridge.ErrInactive
	}
	return raw, err
}

func (h *chatHost) notify() {
	select {
	case h.changed <- struct{}{}:
	default:
	}
}

func (h *chatHost) Status() NodeStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.status
	if !s.OnlineUntil.After(time.Now()) || (h.run != nil && h.run.ctx.Err() != nil) {
		s.Online, s.Primary = false, false
		if s.Chat == ChatAvailable || s.Chat == ChatOpening {
			s.Chat = ChatWaitingHeartbeat
		}
	}
	return s
}

// Watch calls one subscriber on the caller's goroutine. Updates are coalesced.
func (h *chatHost) Watch(ctx context.Context, notify func(NodeStatus)) {
	for ctx.Err() == nil {
		notify(h.Status())
		select {
		case <-ctx.Done():
			return
		case <-h.changed:
		}
	}
}

// SetChatEnabled is a manual, in-memory choice. Turning storage off cancels
// admission first and waits for the old worker independently of the heartbeat.
func (h *chatHost) SetChatEnabled(ctx context.Context, enabled bool) error {
	if enabled && (runtime.GOOS != "windows" || runtime.GOARCH != "amd64") {
		return errChatAction
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h.mu.Lock()
	if h.clearing {
		h.mu.Unlock()
		return errChatAction
	}
	if h.status.ChatEnabled != enabled {
		h.epoch++
		h.status.ChatEnabled = enabled
		h.status.Primary = false
		h.status.Chat = h.idleChatStatus()
		if h.run != nil {
			h.run.stopWorker()
		}
		h.notify()
	}
	var done <-chan struct{}
	if !enabled && h.run != nil {
		done = h.run.done
	}
	h.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (h *chatHost) idleChatStatus() ChatStatus {
	if h.status.ChatEnabled {
		return ChatWaitingHeartbeat
	}
	return ChatDisabled
}

// clearLocal requires a separate local confirmation and the same credential
// that supplied the last verified account binding. It runs only while idle.
func (h *chatHost) clearLocal(ctx context.Context, c credential, confirmed bool) error {
	h.mu.Lock()
	if !confirmed || h.clearing || h.run != nil || h.status.ChatEnabled ||
		h.boundCredential != c || !h.bindingPinned || h.bindingChanged {
		h.mu.Unlock()
		return errChatAction
	}
	account := h.boundAccount
	h.clearing = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.clearing = false
		h.mu.Unlock()
	}()
	return h.clear(ctx, account)
}

// resetIdentity is called inside the profile lock after a pairing change.
func (h *chatHost) resetIdentity() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.epoch++
	h.boundCredential, h.boundAccount, h.bindingChanged, h.bindingPinned = credential{}, "", false, false
	h.status = NodeStatus{Chat: ChatDisabled}
	h.notify()
}

type chatRun struct {
	host         *chatHost
	ctx          context.Context
	credential   credential
	dir          string
	cancelWorker context.CancelFunc
	done         chan struct{}
}

func (h *chatHost) begin(ctx context.Context, c credential, dir string) (*chatRun, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.run != nil || h.clearing {
		return nil, errChatAction
	}
	if h.boundCredential != c {
		if h.boundCredential != (credential{}) {
			// Consent belongs to the previous paired identity.
			h.status.ChatEnabled = false
			h.epoch++
		}
		h.boundCredential, h.boundAccount, h.bindingChanged, h.bindingPinned = c, "", false, false
	}
	r := &chatRun{host: h, ctx: ctx, credential: c, dir: dir}
	h.run = r
	h.status.Running = true
	h.status.Paused, h.status.PauseConfirmed = false, false
	h.status.AuthorizationExpiresAt = c.ExpiresAt
	h.status.Chat = h.idleChatStatus()
	h.notify()
	return r, nil
}

func (r *chatRun) stopWorker() {
	if r.cancelWorker != nil {
		r.cancelWorker()
	}
}

func (r *chatRun) invalidate() {
	h := r.host
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status.Online, h.status.Primary = false, false
	h.status.OnlineUntil = time.Time{}
	h.status.Chat = h.idleChatStatus()
	r.stopWorker()
	h.notify()
}

func (r *chatRun) paused(confirmed bool) {
	r.invalidate()
	h := r.host
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status.Paused, h.status.PauseConfirmed = true, confirmed
	h.notify()
}

func (r *chatRun) end() {
	r.invalidate()
	h := r.host
	h.mu.Lock()
	done := r.done
	h.mu.Unlock()
	if done != nil {
		<-done
	}
	h.mu.Lock()
	h.run = nil
	h.status.Running = false
	h.notify()
	h.mu.Unlock()
}

func (r *chatRun) consent() (bool, uint64) {
	h := r.host
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.status.ChatEnabled && !h.bindingChanged, h.epoch
}

func (r *chatRun) heartbeat(result heartbeat, started time.Time, offered bool, epoch uint64) {
	h := r.host
	h.mu.Lock()
	defer h.mu.Unlock()
	expiry := minTime(started.Add(chatHeartbeatLifetime), r.credential.ExpiresAt)
	if r.ctx.Err() != nil || !expiry.After(time.Now()) {
		return
	}
	h.status.Online = true
	h.status.LastHeartbeat, h.status.OnlineUntil = time.Now(), expiry
	defer h.notify()
	if h.status.ChatEnabled && h.bindingChanged {
		h.status.Chat = ChatBindingRejected
		return
	}
	if !h.status.ChatEnabled || !offered || epoch != h.epoch {
		return
	}
	valid := result.ChatPrimary != nil && chatAccountID.MatchString(result.AccountID)
	if valid && h.boundAccount != "" && result.AccountID != h.boundAccount {
		h.bindingChanged = true
		valid = false
	}
	if !valid || !*result.ChatPrimary {
		h.status.Primary = false
		h.status.Chat = ChatBindingRejected
		if valid {
			h.boundAccount = result.AccountID
			h.status.Chat = ChatNotPrimary
		}
		r.stopWorker()
		return
	}
	h.boundAccount = result.AccountID
	h.status.Primary = true
	if r.done != nil {
		// Another poller may still be draining. A later heartbeat can retry.
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	r.cancelWorker, r.done = cancel, done
	h.status.Chat = ChatOpening
	go r.serve(ctx, h.boundAccount, expiry, done)
}

func (r *chatRun) serve(ctx context.Context, account string, expiry time.Time, done chan struct{}) {
	h := r.host
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		r.cancelWorker()
		r.cancelWorker, r.done = nil, nil
		if h.status.Chat == ChatAvailable || h.status.Chat == ChatOpening {
			h.status.Chat = ChatUnavailable
		}
		h.notify()
		close(done)
	}()
	transport, err := h.transport(r.credential.Token)
	if err != nil {
		return
	}
	check, cancel := context.WithDeadline(ctx, expiry)
	defer cancel()
	err = r.pinAccount(check, account)
	h.mu.Lock()
	if errors.Is(err, errChatBindingChanged) {
		h.bindingChanged = true
		h.status.Primary = false
		h.status.Chat = ChatBindingRejected
	}
	if err != nil || check.Err() != nil {
		h.mu.Unlock()
		return
	}
	h.bindingPinned = true
	h.mu.Unlock()
	store, err := h.open(check, account)
	if err != nil || store == nil {
		return
	}
	state := func() chatbridge.DeviceState {
		h.mu.Lock()
		defer h.mu.Unlock()
		return chatbridge.DeviceState{
			AccountID:  account,
			Enabled:    h.status.ChatEnabled,
			Authorized: ctx.Err() == nil && h.status.Online && h.status.Primary && h.boundAccount == account,
			ExpiresAt:  h.status.OnlineUntil,
		}
	}
	h.mu.Lock()
	if ctx.Err() != nil || !h.status.OnlineUntil.After(time.Now()) {
		h.mu.Unlock()
		return
	}
	h.status.Chat = ChatAvailable
	h.notify()
	h.mu.Unlock()
	if err := chatbridge.NewWithStore(transport, state, store).Run(ctx); errors.Is(err, chatbridge.ErrInactive) {
		h.mu.Lock()
		if ctx.Err() == nil {
			h.status.Primary = false
		}
		h.mu.Unlock()
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// The pin survives a restart and belongs to this fixed endpoint/profile and
// device ID. It contains only the verified account binding, under the same
// local file protection as the device credential.
func (r *chatRun) pinAccount(ctx context.Context, account string) error {
	if ctx.Err() != nil || r.dir == "" || !nodeID.MatchString(r.credential.NodeID) {
		return errChatAction
	}
	file := filepath.Join(r.dir, "chat-account-v1-"+r.credential.NodeID)
	value := origin + "\n" + account
	raw, err := readProtected(file)
	if os.IsNotExist(err) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return writeProtected(file, []byte(value))
	}
	if err != nil {
		return err
	}
	if string(raw) != value {
		return errChatBindingChanged
	}
	return nil
}
