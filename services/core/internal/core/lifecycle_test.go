package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOfflineWorkflowResultIsolationAndFailure(t *testing.T) {
	var bad bool
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			AppID   string `json:"app_id"`
			Product string `json:"product"`
			Prompt  string `json:"prompt"`
		}
		if r.URL.Path != "/workflow" || json.NewDecoder(r.Body).Decode(&in) != nil || in.AppID != "csv-insights" || in.Product != "coffee" || in.Prompt != "hello" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected offline invocation")
		}
		if bad {
			w.WriteHeader(422)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"Aggregate by region","source":"offline"}`)
	}))
	defer stub.Close()
	u, err := NewFixedClient(stub.URL, "private-secret")
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, u)
	f.engine.Assistant = u
	a, b := login(t, f.h, "merchant-a"), login(t, f.h, "merchant-b")
	i := instance(t, f.h, a, "csv-insights")
	post := func(key string) *httptest.ResponseRecorder {
		return req(f.h, "POST", "/api/runs", a, `{"instance_id":"`+i+`","budget_points":25,"permissions":[],"mode":"copy"}`, map[string]string{"Idempotency-Key": key})
	}
	w := post("try-1")
	expect(t, w, 201)
	id := unpack[runView](t, w).ID
	step(t, f)
	path := "/api/runs/" + id
	v := unpack[runView](t, req(f.h, "GET", path, a, "", nil))
	if v.Status != succeeded || v.Result == nil || v.Result.Source != "offline" || !strings.Contains(v.Result.Text, "region") || v.BudgetPoints != 0 || v.SpentPoints != 0 {
		t.Fatalf("bad persisted result %+v", v)
	}
	expect(t, req(f.h, "GET", path, b, "", nil), 404)
	balance(t, f.h, a, 10000, 10000)
	bad = true
	w = post("try-2")
	expect(t, w, 201)
	step(t, f)
	v = unpack[runView](t, req(f.h, "GET", "/api/runs/"+unpack[runView](t, w).ID, a, "", nil))
	if v.Status != failed || v.Spent != 0 || v.Result != nil {
		t.Fatalf("unexpected failure accounting %+v", v)
	}
	balance(t, f.h, a, 10000, 10000)
}

func TestRecoverySettlementCapsAndRepeats(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		duration time.Duration
		points   int64
	}{
		{"normal", 8 * time.Second, 16}, {"late", 45 * time.Second, 60}, {"unknown time", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewState()
			r := Run{ID: "run_test", Tenant: "merchant-a", Mode: "live", Status: running, Rate: 120, Budget: 3000, Spent: 2830, StartedAt: at.Add(-time.Minute)}
			s.ledger(r, "freeze", r.Budget, at)
			s.ledger(r, "charge", r.Spent, at)
			requestStop(s, &r, at, stopped, "stop")
			requestStop(s, &r, at.Add(time.Second), stopped, "duplicate")
			if !r.StopAt.Equal(at) {
				t.Fatal("duplicate stop moved stop timestamp")
			}
			if tc.duration >= recoveryWindow {
				if !releaseDeadlineDue(r, at.Add(recoveryWindow)) {
					t.Fatal("unconfirmed release not due")
				}
				flagStopDeadline(s, &r, at.Add(recoveryWindow))
				if r.Status != reconciling {
					t.Fatal("no reconciliation state")
				}
			}
			var receipt time.Time
			if tc.duration != 0 {
				receipt = at.Add(tc.duration)
			}
			recordRelease(s, &r, at.Add(tc.duration), receipt)
			recordRelease(s, &r, at.Add(time.Minute), at.Add(time.Minute))
			finish(s, &r, at.Add(tc.duration))
			finish(s, &r, at.Add(time.Minute))
			if r.Spent != 2830+tc.points || r.Status != stopped {
				t.Fatalf("unexpected settled state %+v", r)
			}
			var charges, releases int64
			for _, tx := range s.Ledger {
				if tx.Type == "charge" {
					charges += tx.Amount
				}
				if tx.Type == "release" {
					releases += tx.Amount
				}
			}
			if charges+releases != r.Budget || releases != r.Budget-r.Spent {
				t.Fatalf("nonconserving ledger %+v", s.Ledger)
			}
		})
	}
}

func TestUsageReserveAndLateDuplicateReceipt(t *testing.T) {
	at := time.Now().UTC()
	s := NewState()
	r := Run{ID: "r", Tenant: "merchant-a", Mode: "live", Status: running, Budget: 3000, Rate: 120, Spent: 2800}
	if !reserveUsage(&r, "a", 50) || reserveUsage(&r, "b", 91) || reserveUsage(&r, "a", 5) || r.held() != 50 {
		t.Fatal("unexpected reservation")
	}
	requestStop(s, &r, at, stopped, "stop")
	late := UsageReceipt{Amount: 25, ProviderID: "up_1", OccurredAt: at.Add(40 * time.Second)}
	for range 2 {
		if err := settleUsage(s, &r, "a", late, late.OccurredAt); err != nil {
			t.Fatal(err)
		}
	}
	late.Amount = 26
	if err := settleUsage(s, &r, "a", late, late.OccurredAt); err == nil || r.Spent != 2800 || r.held() != 0 {
		t.Fatal("late or duplicate receipt charged tenant")
	}
}

type hopsFixture func(context.Context, string, Config) (HopsCompletion, error)

func (f hopsFixture) Complete(ctx context.Context, id string, cfg Config) (HopsCompletion, error) {
	return f(ctx, id, cfg)
}

func TestHopsLeaseExpiryDoesNotResendDispatchedCall(t *testing.T) {
	f := setup(t, nil)
	a := login(t, f.h, "merchant-a")
	i := instance(t, f.h, a, "copywriter")
	f.engine.HopsModel = "test"
	f.engine.Hops = hopsFixture(func(context.Context, string, Config) (HopsCompletion, error) {
		t.Error("already-dispatched request was sent again")
		return HopsCompletion{}, ErrHopsRejected
	})
	w := start(f.h, a, i, "hopsapi", "lease-expired", "10", `["model"]`)
	expect(t, w, 201)
	id := unpack[runView](t, w).ID
	if err := f.store.Update(context.Background(), func(s *State) error {
		r := s.Runs[id]
		r.Status = running
		r.ProviderDispatchedAt = f.at
		r.ProviderRequestID = "hops-" + id
		if !reserveUsage(&r, r.ProviderRequestID, modelSuccessfulPoints) {
			return errors.New("setup hold failed")
		}
		s.Runs[id] = r
		j := s.Jobs["start:"+id]
		j.Lease, j.LeaseUntil = "old-lease", f.at.Add(time.Second)
		s.Jobs["start:"+id] = j
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.at = f.at.Add(2 * time.Second)
	step(t, f)
	v := unpack[runView](t, req(f.h, "GET", "/api/runs/"+id, a, "", nil))
	if v.Status != reconciling || v.Spent != 0 {
		t.Fatalf("unexpected recovered dispatch state %+v", v)
	}
}

func TestHopsIntentBudgetAndNoRetryAfterLostReceipt(t *testing.T) {
	f := setup(t, nil)
	a := login(t, f.h, "merchant-a")
	id := instance(t, f.h, a, "copywriter")
	const mode = "hopsapi"
	expect(t, start(f.h, a, id, mode, "disabled", "10", `["model"]`), 503)
	f.engine.HopsModel = "test-model"
	f.engine.HopsDailyLimit = 2
	calls := 0
	f.engine.Hops = hopsFixture(func(_ context.Context, id string, cfg Config) (HopsCompletion, error) {
		calls++
		if !strings.HasPrefix(id, "hops-run_") || cfg.Product != "coffee" {
			t.Error("invalid provider request")
		}
		if calls == 1 {
			return HopsCompletion{RunResult: RunResult{"Useful text", "hopsapi"}, ProviderID: "request1", OccurredAt: f.at, PromptTokens: 20, CompletionTokens: 5}, nil
		}
		return HopsCompletion{}, errors.New("unknown transport outcome")
	})
	expect(t, start(f.h, a, id, mode, "no-consent", "10", `[]`), 403)
	expect(t, start(f.h, a, id, mode, "low-budget", "7", `["model"]`), 400)
	w := start(f.h, a, id, mode, "first", "10", `["model"]`)
	expect(t, w, 201)
	first := unpack[runView](t, w).ID
	step(t, f)
	r := unpack[runView](t, req(f.h, "GET", "/api/runs/"+first, a, "", nil))
	if r.Status != succeeded || r.Spent != 7 || r.Result == nil || r.Result.Source != "hopsapi" || calls != 1 {
		t.Fatalf("invalid model result %+v calls %d", r, calls)
	}
	balance(t, f.h, a, 9993, 9993)
	w = start(f.h, a, id, mode, "second", "11", `["model"]`)
	expect(t, w, 201)
	second := unpack[runView](t, w).ID
	step(t, f)
	r = unpack[runView](t, req(f.h, "GET", "/api/runs/"+second, a, "", nil))
	if r.Status != reconciling || r.Spent != 0 || r.Result != nil || calls != 2 {
		t.Fatalf("unknown model outcome was not preserved %+v", r)
	}
	balance(t, f.h, a, 9993, 9982)
	f.at = f.at.Add(time.Minute)
	reopened, err := OpenFileStore(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	f.engine.Store = reopened
	step(t, f)
	expect(t, start(f.h, a, id, mode, "second", "11", `["model"]`), 200)
	if calls != 2 {
		t.Fatalf("model dispatch was retried: %d", calls)
	}
	id = instance(t, f.h, a, "copywriter")
	w = start(f.h, a, id, mode, "daily-limit", "10", `["model"]`)
	expect(t, w, 201)
	dailyID := unpack[runView](t, w).ID
	step(t, f)
	r = unpack[runView](t, req(f.h, "GET", "/api/runs/"+dailyID, a, "", nil))
	if r.Status != failed || r.Spent != 0 || calls != 2 || !strings.Contains(r.Error, "Daily") {
		t.Fatalf("daily cap not enforced %+v", r)
	}
}
