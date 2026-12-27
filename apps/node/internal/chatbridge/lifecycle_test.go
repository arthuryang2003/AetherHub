package chatbridge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"aetherhub/node/internal/chathistory"
)

func TestInactiveDeviceNeverPolls(t *testing.T) {
	for _, set := range []func(*DeviceState){
		func(s *DeviceState) { s.Enabled = false },
		func(s *DeviceState) { s.Authorized = false },
		func(s *DeviceState) { s.AccountID = "" },
		func(s *DeviceState) { s.ExpiresAt = time.Now() },
	} {
		device := testDevice(accountA)
		set(&device)
		b := New(fakeTransport{}, func() DeviceState { return device })
		if err := b.Run(context.Background()); !errors.Is(err, ErrInactive) {
			t.Fatal("inactive device entered poll loop")
		}
	}
}

func TestAccountAndAssistantDoNotFollowUnexpectedPollIdentity(t *testing.T) {
	for _, account := range []string{accountA, accountB} {
		other := accountB
		if account == other {
			other = accountA
		}
		device := testDevice(account)
		var opens int
		result := func(_ context.Context, body []byte) error {
			assertJSON(t, body, `{"request_id":"`+requestA+`","result":{"items":[],"next_cursor":null}}`)
			return nil
		}
		wire := wireCommand(requestA, other, opList, time.Now().Add(10*time.Second), `,"limit":1`)
		b := fixture(nil, &device, wire, result)
		b.open = func(_ context.Context, id string) (archive, error) {
			opens++
			if id != account {
				t.Fatal("store bound to the wrong account")
			}
			return fakeArchive{list: func(_ context.Context, a chathistory.Assistant, p chathistory.Page) (chathistory.ConversationPage, error) {
				if a != chathistory.Claude || p.Limit != 1 {
					t.Fatal("assistant partition or page lost")
				}
				return chathistory.ConversationPage{}, nil
			}}, nil
		}
		if b.exchange(context.Background(), device) == nil || opens != 0 {
			t.Fatal("foreign account reached storage")
		}
		wire = wireCommand(requestA, account, opList, time.Now().Add(10*time.Second), `,"limit":1`)
		wire = bytes.Replace(wire, []byte(`"gpt"`), []byte(`"claude"`), 1)
		b.transport = fixture(nil, &device, wire, result).transport
		if b.exchange(context.Background(), device) != nil || opens != 1 {
			t.Fatal("authorized partition was not read")
		}
	}
}

func TestRecheckAuthorizationAndDeadline(t *testing.T) {
	for _, stage := range []string{"expired", "excessive_lifetime", "revoked_after_poll", "switched_after_open", "paused_after_write", "expired_during_write"} {
		t.Run(stage, func(t *testing.T) {
			device := testDevice(accountA)
			expires := time.Now().Add(10 * time.Second)
			switch stage {
			case "expired":
				expires = time.Now().Add(-time.Second)
			case "excessive_lifetime":
				expires = time.Now().Add(time.Minute)
			case "expired_during_write":
				expires = time.Now().Add(500 * time.Millisecond)
			}
			var opens, writes int
			store := fakeArchive{append: func(ctx context.Context, _ chathistory.Assistant, _ string, _ chathistory.Mutation, _ []chathistory.NewMessage) (chathistory.WriteResult, error) {
				writes++
				if stage == "paused_after_write" {
					device.Enabled = false
				}
				if stage == "expired_during_write" {
					<-ctx.Done()
					if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
						t.Fatal("command expiration was not propagated to storage")
					}
				}
				return chathistory.WriteResult{}, nil
			}}
			wire := wireCommand(requestA, accountA, opAppend, expires, appendFields)
			b := New(fakeTransport{
				poll: func(context.Context, PollRequest) ([]byte, error) {
					if stage == "revoked_after_poll" {
						device.Authorized = false
					}
					return wire, nil
				},
				result: func(context.Context, []byte) error { t.Fatal("stale command sent a receipt"); return nil },
			}, func() DeviceState { return device })
			b.open = func(context.Context, string) (archive, error) {
				opens++
				if stage == "switched_after_open" {
					device.AccountID = accountB
				}
				return store, nil
			}
			if b.exchange(context.Background(), device) == nil {
				t.Fatal("stale exchange succeeded")
			}
			wantOpens, wantWrites := 0, 0
			if stage == "switched_after_open" || stage == "paused_after_write" || stage == "expired_during_write" {
				wantOpens = 1
			}
			if stage == "paused_after_write" || stage == "expired_during_write" {
				wantWrites = 1
			}
			if opens != wantOpens || writes != wantWrites {
				t.Fatal("authorization change did not stop the next stage")
			}
		})
	}
}

func TestRunCancellationPropagatesToEveryStage(t *testing.T) {
	stages := []string{"poll", "open", "get", "result"}
	for stopIndex, stopAt := range stages {
		t.Run(stopAt, func(t *testing.T) {
			device := testDevice(accountA)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var reached []string
			observe := func(stage string, stepCtx context.Context) {
				reached = append(reached, stage)
				if stage == stopAt {
					cancel()
					<-stepCtx.Done()
					if !errors.Is(stepCtx.Err(), context.Canceled) {
						t.Fatal("stage did not receive parent cancellation")
					}
				}
			}
			b := New(fakeTransport{
				poll: func(ctx context.Context, _ PollRequest) ([]byte, error) {
					observe("poll", ctx)
					return wireCommand(requestA, accountA, opGet, time.Now().Add(10*time.Second), `,"conversation_id":"c_example","limit":10`), nil
				},
				result: func(ctx context.Context, _ []byte) error { observe("result", ctx); return ctx.Err() },
			}, func() DeviceState { return device })
			b.open = func(ctx context.Context, _ string) (archive, error) {
				observe("open", ctx)
				return fakeArchive{get: func(ctx context.Context, _ chathistory.Assistant, _ string, _ chathistory.Page) (chathistory.MessagePage, error) {
					observe("get", ctx)
					return chathistory.MessagePage{}, chathistory.ErrNotFound
				}}, nil
			}
			if !errors.Is(b.Run(ctx), context.Canceled) || strings.Join(reached, ",") != strings.Join(stages[:stopIndex+1], ",") {
				t.Fatal("work continued after cancellation")
			}
		})
	}
}

func TestRunSinglePollAndBoundedBackoff(t *testing.T) {
	device := testDevice(accountA)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan PollRequest, 1)
	resume := make(chan struct{})
	var times []time.Time
	b := New(fakeTransport{poll: func(ctx context.Context, p PollRequest) ([]byte, error) {
		times = append(times, time.Now())
		switch len(times) {
		case 1:
			started <- p
			select {
			case <-resume:
			case <-ctx.Done():
			}
			return nil, nil
		case 2:
			return nil, errors.New("synthetic poll failure")
		default:
			cancel()
			return nil, ctx.Err()
		}
	}}, func() DeviceState { return device })
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()
	select {
	case p := <-started:
		if p.WaitSeconds != 15 || !errors.Is(b.Run(ctx), ErrRunning) {
			t.Fatal("parallel poll admitted or wrong wait requested")
		}
	case <-ctx.Done():
		t.Fatal("poll did not start")
	}
	close(resume)
	if err := <-done; !errors.Is(err, context.Canceled) || len(times) != 3 ||
		times[1].Sub(times[0]) < minBackoff || times[2].Sub(times[1]) < 2*minBackoff {
		t.Fatal("empty and failed polls did not back off serially")
	}
}

func TestUnknownResultDoesNotReplayAndFreshRequestPreservesIdempotency(t *testing.T) {
	device := testDevice(accountA)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var polls, writes, commits, submits int
	stamp := time.Date(2026, 12, 26, 8, 1, 0, 0, time.UTC)
	stored := chathistory.WriteResult{Conversation: chathistory.Conversation{ID: "c_example", Assistant: chathistory.GPT, Title: "Example", Version: 2, CreatedAt: stamp, UpdatedAt: stamp}}
	var first []byte
	b := New(fakeTransport{
		poll: func(ctx context.Context, _ PollRequest) ([]byte, error) {
			polls++
			ids := []string{requestA, requestB}
			if polls > len(ids) {
				t.Fatal("unexpected extra poll")
			}
			if writes != polls-1 || submits != polls-1 {
				t.Fatal("a write or result was retried before a fresh poll")
			}
			return wireCommand(ids[polls-1], accountA, opAppend, time.Now().Add(10*time.Second), appendFields), nil
		},
		result: func(_ context.Context, body []byte) error {
			submits++
			if commits != 1 || writes != submits {
				t.Fatal("receipt preceded durable completion or duplicate write occurred")
			}
			if submits == 1 {
				first = bytes.Clone(body)
				return errors.New("synthetic result outcome unknown")
			}
			if !bytes.Equal(bytes.Replace(first, []byte(requestA), []byte(requestB), 1), body) {
				t.Fatal("explicit retry did not return the original receipt")
			}
			cancel()
			return nil
		},
	}, func() DeviceState { return device })
	b.open = func(context.Context, string) (archive, error) {
		return fakeArchive{append: func(_ context.Context, a chathistory.Assistant, id string, m chathistory.Mutation, msgs []chathistory.NewMessage) (chathistory.WriteResult, error) {
			writes++
			if a != chathistory.GPT || id != stored.ID || m.OperationID != "op_append_1" || m.ExpectedVersion != 1 ||
				len(msgs) != 1 || msgs[0] != (chathistory.NewMessage{Role: chathistory.User, Content: "Example"}) {
				t.Fatal("idempotent storage arguments changed")
			}
			if writes == 1 {
				commits++
			}
			return stored, nil
		}}, nil
	}
	if err := b.Run(ctx); !errors.Is(err, context.Canceled) || polls != 2 || writes != 2 || submits != 2 {
		t.Fatal("fresh retry flow did not complete")
	}
}

func TestStoreErrorsProduceFixedReceipts(t *testing.T) {
	for _, tt := range []struct {
		op   string
		err  error
		code string
	}{
		{opList, chathistory.ErrInvalidCursor, "invalid_cursor"},
		{opGet, chathistory.ErrStaleCursor, "invalid_cursor"},
		{opGet, chathistory.ErrNotFound, "not_found"},
		{opAppend, chathistory.ErrConflict, "version_conflict"},
		{opDelete, chathistory.ErrOperationConflict, "operation_conflict"},
		{opCreate, chathistory.ErrUnsafe, deviceFailure},
		{opList, chathistory.ErrConflict, deviceFailure},
		{opAppend, chathistory.ErrLimit, deviceFailure},
		{opGet, errors.New("synthetic storage failure detail"), deviceFailure},
	} {
		cmd := command{requestID: requestA, operation: tt.op}
		err := fmt.Errorf("private synthetic diagnostic: %w", tt.err)
		assertJSON(t, cmd.receipt(nil, err), `{"request_id":"`+requestA+`","error":{"code":"`+tt.code+`"}}`)
	}
	device := testDevice(accountA)
	b := fixture(nil, &device, wireCommand(requestA, accountA, opList, time.Now().Add(10*time.Second), `,"limit":1`), func(_ context.Context, body []byte) error {
		assertJSON(t, body, `{"request_id":"`+requestA+`","error":{"code":"chat_device_failure"}}`)
		return nil
	})
	b.open = func(context.Context, string) (archive, error) { return nil, chathistory.ErrCorrupt }
	if b.exchange(context.Background(), device) != nil {
		t.Fatal("storage open failure was not sent as a fixed error")
	}
}

func TestDetailReceiptFitsDedicatedTransportLimit(t *testing.T) {
	device := testDevice(accountA)
	stamp := time.Date(2026, 12, 26, 8, 1, 0, 0, time.UTC)
	store := fakeArchive{get: func(context.Context, chathistory.Assistant, string, chathistory.Page) (chathistory.MessagePage, error) {
		page := chathistory.MessagePage{Conversation: chathistory.Conversation{
			ID: "c_example", Assistant: chathistory.GPT, Title: "Example", Version: 20, CreatedAt: stamp, UpdatedAt: stamp,
		}}
		for i := 0; i < chathistory.MaxMessagePageSize; i++ {
			page.Messages = append(page.Messages, chathistory.Message{ID: fmt.Sprintf("m_%d", i), Role: chathistory.User,
				Content: strings.Repeat("文", chathistory.MaxMessageBytes/3), CreatedAt: stamp})
		}
		return page, nil
	}}
	b := fixture(store, &device, wireCommand(requestA, accountA, opGet, time.Now().Add(10*time.Second), `,"conversation_id":"c_example","limit":20`), func(_ context.Context, body []byte) error {
		if len(body) <= 72<<10 || len(body) > MaxResultBytes || !bytes.Contains(body, []byte(`"messages":[`)) {
			t.Fatal("large legal detail result did not fit the dedicated limit")
		}
		return nil
	})
	if b.exchange(context.Background(), device) != nil {
		t.Fatal("large detail result not sent")
	}
}
