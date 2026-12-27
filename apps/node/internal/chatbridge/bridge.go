// Package chatbridge adapts Core's chat-history-v1 commands to the local archive.
package chatbridge

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"aetherhub/node/internal/chathistory"
	"aetherhub/node/internal/nodeendpoint"
)

const (
	Capability          = chathistory.Capability
	PollWaitSeconds     = 15
	PollTimeout         = nodeendpoint.ChatPollTimeout
	ResultTimeout       = 8 * time.Second
	MaxPollRequestBytes = 128
	MaxCommandBytes     = 256 << 10
	MaxResultBytes      = chathistory.MaxDetailResultBytes

	maxCommandLifetime = 20 * time.Second // Current Core operation timeout.
	minBackoff         = 250 * time.Millisecond
	maxBackoff         = 5 * time.Second
)

var (
	ErrInactive = errors.New("chat history authorization is inactive")
	ErrRunning  = errors.New("chat history bridge is already running")
	errBackoff  = errors.New("chat poll requires backoff")
)

type PollRequest struct {
	WaitSeconds int `json:"wait_seconds"`
}

// Transport is scoped to one authorized device and the two fixed chat routes.
// Both methods must stop on context cancellation and must not retry requests.
type Transport interface {
	// Poll returns an owned, bounded, unmodified JSON body for 200, or nil
	// for 204. Other statuses are errors. The bridge clears the returned bytes.
	// Return ErrInactive when this device loses access to either route.
	Poll(context.Context, PollRequest) ([]byte, error)
	// Result sends the supplied JSON verbatim. Only 204 is success. The
	// buffer is valid during this call and must not be retained or logged.
	Result(context.Context, []byte) error
}

// DeviceState is a current snapshot from the host's device lifecycle.
type DeviceState struct {
	Enabled    bool      // The local user explicitly enabled chat history.
	Authorized bool      // The current device authorization is active and usable.
	AccountID  string    // Stable account binding confirmed by the trusted Core.
	ExpiresAt  time.Time // Expiration of the current device authorization.
}

func (s DeviceState) active(now time.Time) bool {
	return s.Enabled && s.Authorized && s.ExpiresAt.After(now) && accountIDPattern.MatchString(s.AccountID)
}

type Bridge struct {
	transport Transport
	state     func() DeviceState
	open      func(context.Context, string) (archive, error)
	running   atomic.Bool
}

// New creates an idle bridge. The host supplies a fresh, nonblocking state
// callback and one transport per authorized device lifecycle.
func New(transport Transport, state func() DeviceState) *Bridge {
	return &Bridge{
		transport: transport,
		state:     state,
		open: func(ctx context.Context, accountID string) (archive, error) {
			return chathistory.Open(ctx, accountID)
		},
	}
}

// NewWithStore uses the store already opened for this lifecycle's account.
func NewWithStore(transport Transport, state func() DeviceState, store *chathistory.Store) *Bridge {
	b := New(transport, state)
	b.open = func(context.Context, string) (archive, error) { return store, nil }
	return b
}

// Run polls, processes and submits results serially until canceled or until
// the host loses eligibility. The host cancels ctx on pause, revocation,
// disconnect, credential replacement or account change, and waits for Run to
// exit before starting another worker for the device.
func (b *Bridge) Run(ctx context.Context) error {
	if !b.running.CompareAndSwap(false, true) {
		return ErrRunning
	}
	defer b.running.Store(false)
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.transport == nil || b.state == nil {
		return ErrInactive
	}
	accountID := b.state().AccountID
	backoff := minBackoff
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		device, ok := b.authorized(ctx, accountID)
		if !ok {
			return ErrInactive
		}
		err := b.exchange(ctx, device)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, ErrInactive) {
			return ErrInactive
		}
		if err == nil {
			backoff = minBackoff
			continue
		}
		device, ok = b.authorized(ctx, accountID)
		if !ok {
			return ErrInactive
		}
		// Immediate empty polls, invalid commands, and uncertain receipts
		// delay only the next poll. The current receipt is never resent.
		timer := time.NewTimer(min(backoff, time.Until(device.ExpiresAt)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(2*backoff, maxBackoff)
	}
}

func (b *Bridge) exchange(ctx context.Context, device DeviceState) error {
	pollCtx, cancel := context.WithDeadline(ctx, earlier(device.ExpiresAt, time.Now().Add(PollTimeout)))
	if pollCtx.Err() != nil {
		cancel()
		return errBackoff
	}
	started := time.Now()
	raw, err := b.transport.Poll(pollCtx, PollRequest{WaitSeconds: PollWaitSeconds})
	elapsed := time.Since(started)
	pollErr := pollCtx.Err()
	cancel()
	defer clear(raw)
	if err != nil {
		return err
	}
	if pollErr != nil {
		return pollErr
	}
	if len(raw) == 0 {
		if elapsed >= PollWaitSeconds*time.Second {
			return nil
		}
		return errBackoff
	}
	cmd, ok := parseCommand(raw)
	now := time.Now()
	if !ok || cmd.accountID != device.AccountID || !cmd.expiresAt.After(now) || cmd.expiresAt.Sub(now) > maxCommandLifetime {
		return errBackoff
	}
	current, ok := b.authorized(ctx, cmd.accountID)
	if !ok {
		return errBackoff
	}
	cmdCtx, cancel := context.WithDeadline(ctx, earlier(cmd.expiresAt, earlier(device.ExpiresAt, current.ExpiresAt)))
	defer cancel()
	if cmdCtx.Err() != nil {
		return errBackoff
	}
	var result any
	var store archive
	err = chathistory.ErrInvalid
	if !cmd.messageTooLarge {
		store, err = b.open(cmdCtx, current.AccountID)
	}
	if err == nil {
		current, ok = b.authorized(cmdCtx, cmd.accountID)
		if !ok {
			return errBackoff
		}
		storageCtx, stop := context.WithDeadline(cmdCtx, current.ExpiresAt)
		if storageCtx.Err() == nil {
			result, err = cmd.execute(storageCtx, store)
		}
		storageErr := storageCtx.Err()
		stop()
		if storageErr != nil {
			return errBackoff
		}
	}
	if cmdCtx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return errBackoff
	}
	body := cmd.receipt(result, err)
	defer clear(body)
	current, ok = b.authorized(cmdCtx, cmd.accountID)
	if !ok || len(body) == 0 {
		return errBackoff
	}
	resultCtx, stop := context.WithDeadline(cmdCtx, current.ExpiresAt)
	defer stop()
	if resultCtx.Err() != nil {
		return resultCtx.Err()
	}
	if err := b.transport.Result(resultCtx, body); err != nil {
		return err
	}
	return resultCtx.Err()
}

func (b *Bridge) authorized(ctx context.Context, accountID string) (DeviceState, bool) {
	s := b.state()
	return s, ctx.Err() == nil && s.active(time.Now()) && s.AccountID == accountID
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
