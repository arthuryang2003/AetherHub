package core

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPublicHopsOwnerAndWorkerFenceDoNotConsumeOnDenial(t *testing.T) {
	f := setupGPU(t, nil)
	calls := 0
	f.engine.Hops = hopsFixture(func(context.Context, string, Config) (HopsCompletion, error) {
		calls++
		return HopsCompletion{RunResult: RunResult{Text: "Fixture", Source: "hopsapi"}, ProviderID: "test_hops_receipt", OccurredAt: f.at, PromptTokens: 10, CompletionTokens: 1}, nil
	})
	f.engine.HopsModel, f.engine.HopsDailyLimit, f.engine.publicModelMode = "fake-static", 1, true
	boundary := f.at.Add(time.Minute)
	f.engine.hopsAccess = modelAccess{owner: "operator-a", notBefore: boundary, armed: false}
	newInstance := func(h map[string]string) string {
		w := req(f.h, "POST", "/api/instances", nil, `{"app_id":"copywriter","name":"Synthetic","config":{"product":"fixture","script":""}}`, h)
		expect(t, w, 201)
		return unpack[Instance](t, w).ID
	}
	iA, iB := newInstance(f.operator), newInstance(f.other)
	start := func(h map[string]string, id, key string) int {
		w := req(f.h, "POST", "/api/runs", nil, `{"instance_id":"`+id+`","mode":"hopsapi","budget_points":8,"permissions":["model"]}`, map[string]string{"Authorization": h["Authorization"], "Origin": gpuTestOrigin, "Idempotency-Key": key})
		return w.Code
	}
	if start(f.operator, iA, "early") != 503 {
		t.Fatal("early admissions enabled")
	}
	f.at = boundary.Add(time.Second)
	if start(f.operator, iA, "no-restart") != 503 {
		t.Fatal("crossing date auto-armed an earlier API")
	}
	f.engine.hopsAccess.armed = true
	if start(f.other, iB, "other") != 403 {
		t.Fatal("another verified tenant can dispatch public Hops")
	}
	for h, want := range map[string]bool{f.operator["Authorization"]: true, f.other["Authorization"]: false} {
		w := req(f.h, "GET", "/api/runtime", nil, "", map[string]string{"Authorization": h})
		expect(t, w, 200)
		if got := strings.Contains(w.Body.String(), `"hopsapi_available":true`); got != want {
			t.Fatal("wrong owner-specific capability")
		}
	}
	if err := f.store.Read(context.Background(), func(s *State) error {
		if len(s.Runs) != 0 || len(s.Ledger) != 1 {
			t.Fatal("denied request changed run/ledger")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if start(f.operator, iA, "stale-worker") != 201 {
		t.Fatal("owner unable to queue post-boundary")
	}
	f.engine.hopsAccess.armed = false
	step(t, f.fixture)
	if calls != 0 {
		t.Fatal("fenced worker called provider")
	}
	f.engine.hopsAccess.armed = true
	if start(f.operator, iA, "owner") != 201 {
		t.Fatal("owner unable to queue an admissible job")
	}
	step(t, f.fixture)
	if calls != 1 {
		t.Fatal("approved fixture dispatcher not called once")
	}
	if start(f.operator, iA, "over-cap") != 201 {
		t.Fatal("could not exercise worker quota")
	}
	step(t, f.fixture)
	if calls != 1 {
		t.Fatal("public daily quota reused")
	}
	if err := f.store.Read(context.Background(), func(s *State) error {
		if total, available := s.balance("private-a"); total != 1227 || available != 1227 {
			t.Fatal("only the one fixture success may settle 7 points")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPublicModelAccessRequiresExactUTCAndProvisionedOwner(t *testing.T) {
	path, _ := testPrivateAccounts(t)
	accounts, err := readAccounts(path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	t.Setenv("HOPSAPI_OPERATOR_USERNAME", "operator-missing")
	t.Setenv("HOPSAPI_NOT_BEFORE_UTC", "2026-12-22T00:00:00Z")
	if _, err := loadPublicModelAccess("HOPSAPI", accounts, at); err == nil {
		t.Fatal("missing owner accepted")
	}
	t.Setenv("HOPSAPI_OPERATOR_USERNAME", "operator-a")
	for _, raw := range []string{"", "2026-12-22T01:00:00Z", "2026-12-22T00:00:00+00:00", "2026-12-22T00:00:00.000Z"} {
		t.Setenv("HOPSAPI_NOT_BEFORE_UTC", raw)
		if _, err := loadPublicModelAccess("HOPSAPI", accounts, at); err == nil {
			t.Fatalf("invalid date accepted: %q", raw)
		}
	}
	t.Setenv("HOPSAPI_NOT_BEFORE_UTC", "2026-12-22T00:00:00Z")
	early, err := loadPublicModelAccess("HOPSAPI", accounts, at.Add(-time.Second))
	if err != nil || early.live(at.Add(time.Hour)) {
		t.Fatal("early-started process automatically activated")
	}
	active, err := loadPublicModelAccess("HOPSAPI", accounts, at)
	if err != nil || !active.live(at) || active.live(at.Add(-time.Second)) {
		t.Fatal("post-boundary configuration or clock rollback incorrect")
	}
}
