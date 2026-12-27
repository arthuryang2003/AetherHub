package chatbridge

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aetherhub/node/internal/chathistory"
	"aetherhub/node/internal/nodeendpoint"
)

var fixtureNodeToken = "nkey_" + strings.Repeat("a", 48)

func chatTLSFixture(t *testing.T, handler http.HandlerFunc) *HTTPTransport {
	t.Helper()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.Method != http.MethodPost || r.URL.RawQuery != "" || r.URL.ForceQuery ||
			(r.URL.Path != nodeendpoint.ChatPollPath && r.URL.Path != nodeendpoint.ChatResultPath) ||
			r.Header.Get("Origin") != "https://"+r.Host || r.Header.Get("Authorization") != "Bearer "+fixtureNodeToken ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Accept") != "application/json" ||
			r.Header.Get("Accept-Encoding") != "identity" || len(r.Cookies()) != 0 || r.Header.Get("Node-Lease") != "" {
			t.Error("unexpected chat HTTPS request envelope")
		}
		for name := range r.Header {
			if strings.HasPrefix(strings.ToLower(name), "sec-fetch-") || strings.Contains(strings.ToLower(name), "idempotency") {
				t.Error("unexpected request header")
			}
		}
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	client := s.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &HTTPTransport{client: client, origin: s.URL, token: fixtureNodeToken}
}

func TestHTTPSChatBoundsAndCredential(t *testing.T) {
	for _, token := range []string{"", "Bearer " + fixtureNodeToken, "ndev_" + strings.Repeat("a", 48), fixtureNodeToken + "\r\nCookie: bad"} {
		if transport, err := NewHTTPTransport(token); transport != nil || !errors.Is(err, ErrInactive) {
			t.Fatal("non-device credential accepted")
		}
	}
	wantPoll := []byte(`{"wait_seconds":15}`)
	command := []byte(`{"synthetic":"` + strings.Repeat("a", MaxCommandBytes-16) + `"}`)
	if len(wantPoll) > MaxPollRequestBytes || len(command) != MaxCommandBytes {
		t.Fatal("test payload sizes are wrong")
	}
	receipt := []byte(`{"result":"` + strings.Repeat("b", MaxResultBytes-13) + `"}`)
	if len(receipt) != MaxResultBytes || len(receipt) <= nodeendpoint.NodeWireLimit {
		t.Fatal("wrong large receipt fixture size")
	}
	var polls, results atomic.Int32
	transport := chatTLSFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == nodeendpoint.ChatPollPath {
			n := polls.Add(1)
			raw, err := io.ReadAll(io.LimitReader(r.Body, MaxPollRequestBytes+1))
			if err != nil || !bytes.Equal(raw, wantPoll) {
				t.Error("unexpected poll body")
			}
			w.Header().Set("Content-Type", "application/json")
			switch n {
			case 1:
				_, _ = w.Write(command)
			case 2:
				_ = http.NewResponseController(w).Flush()
				_, _ = w.Write(command)
				_, _ = w.Write([]byte(" "))
			case 3:
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write([]byte("{}"))
			case 4:
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte("{}"))
			case 5:
				w.WriteHeader(http.StatusOK)
			}
			return
		}
		results.Add(1)
		raw, err := io.ReadAll(io.LimitReader(r.Body, MaxResultBytes+1))
		if err != nil || !bytes.Equal(raw, receipt) || r.ContentLength != MaxResultBytes {
			t.Error("large receipt did not arrive verbatim")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	ctx := context.Background()
	if _, err := transport.Poll(ctx, PollRequest{WaitSeconds: 0}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("unexpected poll wait accepted")
	}
	if err := transport.Result(ctx, append(bytes.Clone(receipt), ' ')); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("oversized receipt accepted")
	}
	if err := transport.Result(ctx, nil); !errors.Is(err, ErrInvalidRequest) {
		t.Fatal("empty receipt accepted")
	}
	request := PollRequest{WaitSeconds: PollWaitSeconds}
	if raw, err := transport.Poll(ctx, request); err != nil || !bytes.Equal(raw, command) {
		t.Fatal("bounded command was changed or rejected")
	}
	for range 4 {
		if raw, err := transport.Poll(ctx, request); !errors.Is(err, ErrUnconfirmed) || raw != nil {
			t.Fatal("invalid poll response accepted")
		}
	}
	if err := transport.Result(ctx, receipt); err != nil || polls.Load() != 5 || results.Load() != 1 {
		t.Fatal("large receipt failed or invalid input reached network")
	}
}

func TestHTTPSChatCancellationReachesBothRoutes(t *testing.T) {
	for _, poll := range []bool{true, false} {
		started, canceled := make(chan struct{}), make(chan struct{})
		transport := chatTLSFixture(t, func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			close(started)
			<-r.Context().Done()
			close(canceled)
		})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		done := make(chan error, 1)
		go func() {
			if poll {
				_, err := transport.Poll(ctx, PollRequest{WaitSeconds: PollWaitSeconds})
				done <- err
				return
			}
			done <- transport.Result(ctx, []byte(`{}`))
		}()
		select {
		case <-started:
		case <-ctx.Done():
			cancel()
			t.Fatal("request did not reach the fixture")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatal("transport did not report request cancellation")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("transport retained canceled request")
		}
		select {
		case <-canceled:
		case <-time.After(2 * time.Second):
			t.Fatal("fixture did not observe cancellation")
		}
	}
}

func TestHTTPSAuthorizationLossStopsWorker(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result bool
		status int
		code   string
	}{
		{"revoked poll", false, 401, "node_authentication_required"},
		{"forbidden poll", false, 403, "node_transport_required"},
		{"unbound poll", false, 404, "not_found"},
		{"unbound result", true, 404, "not_found"},
		{"busy or paused result", true, 503, "chat_device_unavailable"},
		{"changed primary result", true, 409, "chat_primary_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var polls, results atomic.Int32
			transport := chatTLSFixture(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == nodeendpoint.ChatPollPath {
					polls.Add(1)
					if tc.result {
						_, _ = w.Write(wireCommand(requestA, accountA, opList, time.Now().Add(10*time.Second), `,"limit":1`))
						return
					}
				} else {
					results.Add(1)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":{"code":"`+tc.code+`","message":"synthetic private text"}}`)
			})
			device := testDevice(accountA)
			b := New(transport, func() DeviceState { return device })
			b.open = func(context.Context, string) (archive, error) { return nil, chathistory.ErrCorrupt }
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := b.Run(ctx); !errors.Is(err, ErrInactive) || polls.Load() != 1 || (results.Load() == 1) != tc.result {
				t.Fatal("authorization loss did not stop the worker")
			}
		})
	}
}

func TestHTTPSLostOrGoneResultDoesNotReplay(t *testing.T) {
	for _, gone := range []bool{false, true} {
		var polls, results, opens atomic.Int32
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		transport := chatTLSFixture(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == nodeendpoint.ChatPollPath {
				if polls.Add(1) == 1 {
					_, _ = w.Write(wireCommand(requestA, accountA, opList, time.Now().Add(10*time.Second), `,"limit":1`))
					return
				}
				cancel()
				return
			}
			results.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			if gone {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"code":"chat_request_gone","message":"synthetic"}}`)
				return
			}
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error("fixture could not drop the acknowledged request")
				return
			}
			_ = conn.Close()
		})
		device := testDevice(accountA)
		b := New(transport, func() DeviceState { return device })
		b.open = func(context.Context, string) (archive, error) {
			opens.Add(1)
			return nil, chathistory.ErrCorrupt
		}
		err := b.Run(ctx)
		cancel()
		if !errors.Is(err, context.Canceled) || polls.Load() != 2 || results.Load() != 1 || opens.Load() != 1 {
			t.Fatal("lost or expired receipt did not proceed to a fresh poll exactly once")
		}
	}
}

func TestHTTPSFullLongPollResumesWithoutBackoff(t *testing.T) {
	var count atomic.Int32
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	starts := make(chan time.Time, 5)
	finished := make(chan time.Time, 1)
	transport := chatTLSFixture(t, func(w http.ResponseWriter, r *http.Request) {
		n := count.Add(1)
		starts <- time.Now()
		switch n {
		case 3:
			timer := time.NewTimer(PollWaitSeconds * time.Second)
			defer timer.Stop()
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
				finished <- time.Now()
			}
		case 5:
			cancel()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	device := testDevice(accountA)
	b := New(transport, func() DeviceState { return device })
	if err := b.Run(ctx); !errors.Is(err, context.Canceled) || count.Load() != 5 || len(finished) != 1 {
		t.Fatal("the fixture did not complete a full server-side long poll")
	}
	first, second, third, fourth, fifth := <-starts, <-starts, <-starts, <-starts, <-starts
	if second.Sub(first) < minBackoff || third.Sub(second) < 2*minBackoff || fifth.Sub(fourth) < minBackoff {
		t.Fatal("early empty responses did not receive bounded backoff")
	}
	if fourth.Sub(<-finished) >= 3*minBackoff || fifth.Sub(fourth) >= 3*minBackoff {
		t.Fatal("full long poll did not reset backoff and quickly resume")
	}
}
