package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aetherhub/node/internal/chatbridge"
	"aetherhub/node/internal/chathistory"
)

const fixtureAccount = "cha_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const otherAccount = "cha_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

type hostTransport struct {
	poll   func(context.Context, chatbridge.PollRequest) ([]byte, error)
	result func(context.Context, []byte) error
}

func (f hostTransport) Poll(ctx context.Context, p chatbridge.PollRequest) ([]byte, error) {
	return f.poll(ctx, p)
}

func (f hostTransport) Result(ctx context.Context, body []byte) error {
	return f.result(ctx, body)
}

func isolatedChatHost(t *testing.T, transport hostTransport) (*chatHost, string) {
	t.Helper()
	archive, credentialDir := t.TempDir(), t.TempDir()
	h := newChatHost()
	h.transport = func(string) (chatbridge.Transport, error) { return transport, nil }
	h.open = func(ctx context.Context, account string) (*chathistory.Store, error) {
		return chathistory.OpenIn(ctx, archive, account)
	}
	h.clear = func(ctx context.Context, account string) error { return chathistory.ClearIn(ctx, archive, account) }
	return h, credentialDir
}

func hostBeat(c credential, account string, primary bool) heartbeat {
	return heartbeat{ID: c.NodeID, Status: "online", ExpiresAt: c.ExpiresAt, Interval: 15, AccountID: account, ChatPrimary: &primary}
}

func awaitHostEvent[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for lifecycle event")
	}
	var zero T
	return zero
}

func awaitChatStatus(t *testing.T, h *chatHost, want ChatStatus) {
	t.Helper()
	limit := time.After(5 * time.Second)
	for h.Status().Chat != want {
		select {
		case <-h.changed:
		case <-limit:
			t.Fatalf("wanted chat status %s, got %s", want, h.Status().Chat)
		}
	}
}

func TestHostRequiresFreshHeartbeatAndSingleBridge(t *testing.T) {
	polled, canceled := make(chan struct{}, 8), make(chan struct{}, 8)
	h, dir := isolatedChatHost(t, hostTransport{
		poll: func(ctx context.Context, _ chatbridge.PollRequest) ([]byte, error) {
			polled <- struct{}{}
			<-ctx.Done()
			canceled <- struct{}{}
			return nil, ctx.Err()
		},
	})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	c := testCred()
	r, err := h.begin(ctx, c, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.end()
	trueBeat, falseBeat := hostBeat(c, fixtureAccount, true), hostBeat(c, fixtureAccount, false)
	r.heartbeat(trueBeat, time.Now(), false, 0)
	if h.Status().Chat != ChatDisabled {
		t.Fatal("default opted into storage")
	}
	if err = h.SetChatEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	_, epoch := r.consent()
	r.heartbeat(falseBeat, time.Now(), true, epoch)
	if h.Status().Chat != ChatNotPrimary || r.done != nil {
		t.Fatal("non-primary opened a worker")
	}
	noBinding := trueBeat
	noBinding.ChatPrimary = nil
	r.heartbeat(noBinding, time.Now(), true, epoch)
	if h.Status().Chat != ChatBindingRejected || r.done != nil {
		t.Fatal("missing binding opened a worker")
	}
	r.heartbeat(trueBeat, time.Now(), true, epoch)
	awaitHostEvent(t, polled)
	if _, err := h.begin(ctx, c, dir); !errors.Is(err, errChatAction) {
		t.Fatal("concurrent device lifecycle accepted")
	}
	r.heartbeat(trueBeat, time.Now(), true, epoch)
	select {
	case <-polled:
		t.Fatal("duplicate poller")
	case <-time.After(30 * time.Millisecond):
	}
	if err := h.SetChatEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	awaitHostEvent(t, canceled)
	if err := h.SetChatEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	r.heartbeat(trueBeat, time.Now(), true, epoch)
	if h.Status().Chat != ChatWaitingHeartbeat {
		t.Fatal("stale heartbeat admitted a worker")
	}
	_, epoch = r.consent()
	r.heartbeat(trueBeat, time.Now(), true, epoch)
	awaitHostEvent(t, polled)
	r.heartbeat(falseBeat, time.Now(), true, epoch)
	awaitHostEvent(t, canceled)
	if h.Status().Chat != ChatNotPrimary || h.Status().Primary {
		t.Fatal("primary removal left the bridge eligible")
	}
}

func TestHostRejectsAccountChangeAcrossRestart(t *testing.T) {
	polled := make(chan struct{}, 2)
	transport := hostTransport{poll: func(ctx context.Context, _ chatbridge.PollRequest) ([]byte, error) {
		polled <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	h, dir := isolatedChatHost(t, transport)
	c := testCred()
	ctx := context.Background()
	if err := h.SetChatEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	r, err := h.begin(ctx, c, dir)
	if err != nil {
		t.Fatal(err)
	}
	_, epoch := r.consent()
	r.heartbeat(hostBeat(c, fixtureAccount, true), time.Now(), true, epoch)
	awaitHostEvent(t, polled)
	r.end()

	restarted, _ := isolatedChatHost(t, transport)
	if err := restarted.SetChatEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	r, err = restarted.begin(ctx, c, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.end()
	_, epoch = r.consent()
	r.heartbeat(hostBeat(c, otherAccount, true), time.Now(), true, epoch)
	awaitChatStatus(t, restarted, ChatBindingRejected)
	select {
	case <-polled:
		t.Fatal("changed account reached the bridge")
	default:
	}
}

func TestMainChatStorageOnlyAndCPUOverlap(t *testing.T) {
	for _, mode := range []struct {
		name                 string
		storageOnly, gpuOnly bool
	}{
		{name: "base_cpu_and_storage"},
		{name: "storage_only", storageOnly: true},
		{name: "cuda_and_storage", gpuOnly: true},
	} {
		name, storageOnly, gpuOnly := mode.name, mode.storageOnly, mode.gpuOnly
		t.Run(name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(context.Background(), 6*time.Second)
			defer stop()
			pollAgain := make(chan struct{})
			cpu := make(chan struct{}, 1)
			var polls, results atomic.Int32
			c := testCred()
			h, dir := isolatedChatHost(t, hostTransport{
				poll: func(local context.Context, req chatbridge.PollRequest) ([]byte, error) {
					if req.WaitSeconds != 15 {
						t.Error("unexpected wait")
					}
					if polls.Add(1) == 1 {
						body, _ := json.Marshal(map[string]any{
							"request_id": "chreq_" + strings.Repeat("a", 48), "account_id": fixtureAccount,
							"assistant": "gpt", "operation": "create", "expires_at": time.Now().UTC().Add(10 * time.Second),
							"operation_id": "fixture-create", "title": "synthetic archive fixture",
						})
						return body, nil
					}
					close(pollAgain)
					<-local.Done()
					return nil, local.Err()
				},
				result: func(_ context.Context, body []byte) error {
					results.Add(1)
					var ack struct {
						Status string              `json:"status"`
						Data   struct{ ID string } `json:"data"`
					}
					if json.Unmarshal(body, &ack) != nil || len(body) == 0 {
						t.Error("invalid result receipt")
					}
					return chatbridge.ErrUnconfirmed
				},
			})
			if err := h.SetChatEnabled(ctx, true); err != nil {
				t.Fatal(err)
			}
			api := fixtureAPI()
			api.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case "/api/node/resume", "/api/node/pause":
					return mockResp(http.StatusNoContent, ""), nil
				case "/api/node/heartbeat":
					var sent struct {
						Capabilities []string `json:"capabilities"`
					}
					want := []string{chatbridge.Capability}
					switch {
					case gpuOnly:
						want = []string{gpuCapability, chatbridge.Capability}
					case !storageOnly:
						want = append(slices.Clone(kinds), chatbridge.Capability)
					}
					if json.NewDecoder(r.Body).Decode(&sent) != nil || !slices.Equal(want, sent.Capabilities) {
						t.Error("unexpected capabilities")
					}
					raw, _ := json.Marshal(hostBeat(c, fixtureAccount, true))
					return mockResp(http.StatusOK, string(raw)), nil
				case "/api/node/task/claim", "/api/node/session/claim":
					if storageOnly || gpuOnly != (r.URL.Path == "/api/node/session/claim") {
						t.Error("storage-only asked for compute")
					}
					cpu <- struct{}{}
					// Keep compute busy while the bridge writes and asks for fresh work.
					select {
					case <-pollAgain:
					case <-r.Context().Done():
					}
					return mockResp(http.StatusNoContent, ""), nil
				default:
					t.Error("unexpected machine route")
					return nil, errClosed
				}
			})
			finished := make(chan error, 1)
			go func() {
				var caps []string
				if gpuOnly {
					caps = []string{gpuCapability}
				}
				finished <- runNodeWithHost(ctx, api, c, io.Discard, "must-not-start.exe", caps, !gpuOnly, gpuOnly, storageOnly, h, dir)
			}()
			if !storageOnly {
				awaitHostEvent(t, cpu)
			}
			awaitHostEvent(t, pollAgain)
			stop()
			if err := awaitHostEvent(t, finished); err != nil || h.Status().Running || h.Status().Online || !h.Status().PauseConfirmed || results.Load() != 1 {
				t.Fatal("local stop did not join the bridge or replayed an uncertain result", err)
			}
			store, err := h.open(context.Background(), fixtureAccount)
			if err != nil {
				t.Fatal(err)
			}
			page, err := store.List(context.Background(), chathistory.GPT, chathistory.Page{})
			if err != nil || len(page.Items) != 1 {
				t.Fatal("unknown result did not retain exactly one committed conversation")
			}
			if err := h.clearLocal(context.Background(), c, false); !errors.Is(err, errChatAction) {
				t.Fatal("local clear accepted without confirmation")
			}
			h.resetIdentity()
			page, err = store.List(context.Background(), chathistory.GPT, chathistory.Page{})
			if err != nil || len(page.Items) != 1 {
				t.Fatal("credential replacement cleared history")
			}
		})
	}
}

func TestMainStorageRevocationCancelsUnfinishedPoll(t *testing.T) {
	initialPoll, cancelled := make(chan struct{}), make(chan struct{})
	h, dir := isolatedChatHost(t, hostTransport{poll: func(ctx context.Context, _ chatbridge.PollRequest) ([]byte, error) {
		close(initialPoll)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	}})
	ctx, stop := context.WithTimeout(context.Background(), 25*time.Second)
	defer stop()
	if err := h.SetChatEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	c := testCred()
	api := fixtureAPI()
	beats := 0
	api.http.Transport = fixtureHTTP(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/node/resume":
			return mockResp(http.StatusNoContent, ""), nil
		case "/api/node/heartbeat":
			beats++
			if beats == 1 {
				raw, _ := json.Marshal(hostBeat(c, fixtureAccount, true))
				return mockResp(http.StatusOK, string(raw)), nil
			}
			return mockResp(http.StatusUnauthorized, "{}"), nil
		default:
			t.Error("storage-only lifecycle reached an unexpected route")
			return nil, errClosed
		}
	})
	done := make(chan error, 1)
	go func() { done <- runNodeWithHost(ctx, api, c, io.Discard, "", nil, true, false, true, h, dir) }()
	awaitHostEvent(t, initialPoll)
	select {
	case err := <-done:
		if !errors.Is(err, errClosed) || beats != 2 || h.Status().Online {
			t.Fatal("revocation did not stop the runtime")
		}
	case <-ctx.Done():
		t.Fatal("host missed scheduled authorization renewal")
	}
	select {
	case <-cancelled:
	default:
		t.Fatal("runtime returned before the bridge exited")
	}
}

func TestHostPollLossNeedsFreshHeartbeat(t *testing.T) {
	polled := make(chan struct{}, 2)
	h, dir := isolatedChatHost(t, hostTransport{})
	h.transport = func(string) (chatbridge.Transport, error) {
		return heartbeatChatTransport{hostTransport{poll: func(context.Context, chatbridge.PollRequest) ([]byte, error) {
			polled <- struct{}{}
			return nil, chatbridge.ErrUnconfirmed
		}}}, nil
	}
	ctx := context.Background()
	if err := h.SetChatEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	c := testCred()
	r, err := h.begin(ctx, c, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.end()
	_, epoch := r.consent()
	r.heartbeat(hostBeat(c, fixtureAccount, true), time.Now(), true, epoch)
	awaitHostEvent(t, polled)
	awaitChatStatus(t, h, ChatUnavailable)
	select {
	case <-polled:
		t.Fatal("lost poll retried without a new heartbeat")
	default:
	}
	r.heartbeat(hostBeat(c, fixtureAccount, true), time.Now(), true, epoch)
	awaitHostEvent(t, polled)
}

func TestHostExplicitLocalClearKeepsCredential(t *testing.T) {
	h, dir := isolatedChatHost(t, hostTransport{})
	c := testCred()
	ctx := context.Background()
	if err := saveCredential(dir, c); err != nil {
		t.Fatal(err)
	}
	h.boundCredential, h.boundAccount, h.bindingPinned = c, fixtureAccount, true
	store, err := h.open(ctx, fixtureAccount)
	if err != nil {
		t.Fatal(err)
	}
	other, err := h.open(ctx, otherAccount)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*chathistory.Store{store, other} {
		if _, err := s.Create(ctx, chathistory.GPT, chathistory.Mutation{OperationID: "fixture"}, "synthetic"); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.clearLocal(ctx, c, false); !errors.Is(err, errChatAction) {
		t.Fatal("unconfirmed clear accepted")
	}
	if err := h.clearLocal(ctx, c, true); err != nil {
		t.Fatal(err)
	}
	own, err := store.List(ctx, chathistory.GPT, chathistory.Page{})
	keep, otherErr := other.List(ctx, chathistory.GPT, chathistory.Page{})
	if err != nil || otherErr != nil || len(own.Items) != 0 || len(keep.Items) != 1 {
		t.Fatal("clear did not stay within the confirmed account")
	}
	if got, err := loadCredential(dir, time.Now()); err != nil || got != c {
		t.Fatal("history clear changed device credentials")
	}
}

func TestMainStorageCredentialExpiry(t *testing.T) {
	entered, exited := make(chan struct{}), make(chan struct{})
	h, dir := isolatedChatHost(t, hostTransport{
		poll: func(ctx context.Context, _ chatbridge.PollRequest) ([]byte, error) {
			close(entered)
			<-ctx.Done()
			close(exited)
			return nil, ctx.Err()
		},
	})
	ctx, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	if err := h.SetChatEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	c := testCred()
	c.ExpiresAt = time.Now().UTC().Add(3 * time.Second)
	api := fixtureAPI()
	api.http.Transport = fixtureHTTP(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/node/resume":
			return mockResp(http.StatusNoContent, ""), nil
		case "/api/node/heartbeat":
			raw, _ := json.Marshal(hostBeat(c, fixtureAccount, true))
			return mockResp(http.StatusOK, string(raw)), nil
		default:
			t.Error("expired credential reached an unexpected route")
			return nil, errClosed
		}
	})
	done := make(chan error, 1)
	go func() { done <- runNodeWithHost(ctx, api, c, io.Discard, "", nil, true, false, true, h, dir) }()
	awaitHostEvent(t, entered)
	if err := awaitHostEvent(t, done); !errors.Is(err, errCredential) || h.Status().Online {
		t.Fatal("expired credential retained authorization")
	}
	select {
	case <-exited:
	default:
		t.Fatal("runtime did not wait for the expired bridge")
	}
}
