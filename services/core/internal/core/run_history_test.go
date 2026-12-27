package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPostgresEmailRunHistoryAndTemplateSettlement(t *testing.T) {
	f := setupEmailAuth(t)
	owner, _ := f.login(t, "history@example.test")
	foreign, _ := f.login(t, "history-other@example.test")
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in Config
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || r.URL.Path != "/script" || r.Header.Get("Cookie") != "" {
			t.Error("invalid template request")
			http.Error(w, "invalid fixture request", 400)
			return
		}
		if in.Product == "Synthetic failure" {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"text":"Synthetic template result","source":"template"}`)
	}))
	defer upstream.Close()
	assistant, err := NewFixedClient(upstream.URL, "fixture")
	if err != nil {
		t.Fatal(err)
	}

	const lookup = "/api/runs/by-idempotency-key"
	const list = "/api/runs?limit=2"
	createInstance := func(product string) Instance {
		w := req(f.h, "POST", "/api/instances", owner, gpuTestJSON(t, map[string]any{
			"app_id": "copywriter", "name": "Synthetic copy", "config": Config{Product: product, Script: "Short"},
		}), f.origin)
		expect(t, w, 201)
		return unpack[Instance](t, w)
	}
	submit := func(i Instance, key string) *httptest.ResponseRecorder {
		return req(f.h, "POST", "/api/runs", owner, gpuTestJSON(t, map[string]any{
			"instance_id": i.ID, "budget_points": 3, "permissions": []string{}, "mode": "copy",
		}), map[string]string{"Origin": emailTestOrigin, "Idempotency-Key": key})
	}
	find := func(cookie *http.Cookie, key string) *httptest.ResponseRecorder {
		return req(f.h, "GET", lookup, cookie, "", map[string]string{"Idempotency-Key": key})
	}
	wallet := func(cookie *http.Cookie, points, held int64) {
		w := req(f.h, "GET", "/api/wallet", cookie, "", nil)
		expect(t, w, 200)
		v := unpack[walletView](t, w)
		if v.BalancePoints != points || v.HeldPoints != held || v.AvailablePoints != points-held {
			t.Fatalf("wallet balance/available/held = %d/%d/%d; want %d/%d/%d", v.BalancePoints, v.AvailablePoints, v.HeldPoints, points, points-held, held)
		}
	}
	failedInstance := createInstance("Synthetic failure")
	wallet(owner, 30, 0)
	requireEmailError(t, submit(failedInstance, "unconfigured"), 503, "workflow_unavailable")
	expect(t, find(owner, "unconfigured"), 404)
	wallet(owner, 30, 0)

	f.api.Engine.Assistant = assistant
	expect(t, submit(failedInstance, "worker-lost-assistant"), 201)
	wallet(owner, 30, 0)
	f.api.Engine.Assistant = nil
	if err := f.api.Engine.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	wallet(owner, 30, 0)
	w := find(owner, "worker-lost-assistant")
	expect(t, w, 200)
	if detail := unpack[runDetail](t, w); detail.Status != failed || detail.Budget != 0 || detail.Spent != 0 {
		t.Fatal("missing worker assistant did not fail the free run")
	}

	f.api.Engine.Assistant = assistant
	expect(t, submit(failedInstance, "offline-failure"), 201)
	if err := f.api.Engine.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	wallet(owner, 30, 0)
	w = find(owner, "offline-failure")
	expect(t, w, 200)
	if detail := unpack[runDetail](t, w); detail.Status != failed || detail.Budget != 0 || detail.Spent != 0 {
		t.Fatal("template failure changed free run accounting")
	}
	good := createInstance("Sample bottle")
	for n := 0; n < 10; n++ {
		key := fmt.Sprintf("template-%d", n)
		if n == 9 {
			f.advance(time.Minute)
		}
		expect(t, submit(good, key), 201)
		if err := f.api.Engine.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
		wallet(owner, 30, 0)
	}
	expect(t, submit(good, "template-9"), 200)
	wallet(foreign, 30, 0)

	expect(t, req(f.h, "PATCH", "/api/instances/"+good.ID, owner, `{"config":{"product":"Changed bottle"}}`, f.origin), 200)
	w = find(owner, "template-9")
	expect(t, w, 200)
	detail := unpack[runDetail](t, w)
	if detail.Config != good.Config || detail.Budget != 0 || detail.Spent != 0 || detail.Status != succeeded || detail.Result == nil || detail.Result.Text != "Synthetic template result" {
		t.Fatal("recovery did not return the original input and settled output")
	}
	path := "/api/runs/" + detail.ID
	detailResponse := req(f.h, "GET", path, owner, "", nil)
	expect(t, detailResponse, 200)
	if w.Body.String() != detailResponse.Body.String() {
		t.Fatal("lookup and normal detail returned different projections")
	}
	requireEmailError(t, req(f.h, "GET", lookup, owner, "", nil), 400, "idempotency_key_required")
	expect(t, find(owner, "unknown"), 404)
	expect(t, find(foreign, "template-9"), 404)
	expect(t, req(f.h, "GET", path, foreign, "", nil), 404)
	if calls.Load() != 11 {
		t.Fatalf("template upstream was called %d times, want 11", calls.Load())
	}

	w = req(f.h, "GET", list, foreign, "", nil)
	expect(t, w, 200)
	if w.Body.String() != `{"items":[],"next_cursor":null}` {
		t.Fatal("empty history contract differs")
	}
	var items []runSummary
	for pageURL := list; pageURL != ""; {
		w = req(f.h, "GET", pageURL, owner, "", nil)
		expect(t, w, 200)
		page := unpack[runPage](t, w)
		if strings.Contains(w.Body.String(), `"config"`) || strings.Contains(w.Body.String(), `"result"`) {
			t.Fatal("summary exposed the task content")
		}
		items = append(items, page.Items...)
		if len(items) > 12 {
			t.Fatal("history duplicated tasks")
		}
		if page.NextCursor == nil {
			if !strings.Contains(w.Body.String(), `"next_cursor":null`) {
				t.Fatal("terminal page must explicitly contain a null cursor")
			}
			break
		}
		pageURL = list + "&cursor=" + url.QueryEscape(*page.NextCursor)
		if len(items) == 2 {
			requireEmailError(t, req(f.h, "GET", pageURL, foreign, "", nil), 400, "invalid_pagination")
			requireEmailError(t, req(f.h, "GET", pageURL+"0", owner, "", nil), 400, "invalid_pagination")
		}
	}
	if len(items) != 12 || items[0].ID != detail.ID {
		t.Fatal("history missed tasks or placed the most recently updated task incorrectly")
	}
	for i := 1; i < len(items); i++ {
		prev, next := items[i-1], items[i]
		if prev.UpdatedAt.Before(next.UpdatedAt) || prev.UpdatedAt.Equal(next.UpdatedAt) && prev.ID >= next.ID {
			t.Fatal("history is not strictly sorted by updated_at descending, id ascending")
		}
	}
	for _, query := range []string{"limit=0", "limit=101", "limit=1&limit=2", "cursor=", "cursor=%ZZ"} {
		requireEmailError(t, req(f.h, "GET", "/api/runs?"+query, owner, "", nil), 400, "invalid_pagination")
	}

	expect(t, req(f.h, "DELETE", "/api/session", owner, "", f.origin), 204)
	f.advance(time.Minute)
	relogged, session := f.login(t, "history@example.test")
	if session.New || session.Balance != 30 {
		t.Fatal("relogin recreated the account or credited the wallet")
	}
	expect(t, find(owner, "template-9"), 401)
	expect(t, find(relogged, "template-9"), 200)
	if calls.Load() != 11 {
		t.Fatal("reading history re-executed a task")
	}
}

func TestPostgresEmailFreeCPUZeroBalanceAndLegacyHold(t *testing.T) {
	f := setupEmailAuth(t)
	zero, zeroSession := f.login(t, "zero-cpu@example.test")
	legacy, legacySession := f.login(t, "legacy-cpu@example.test")
	ctx := context.Background()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/script":
			_, _ = io.WriteString(w, `{"text":"Template result","source":"template"}`)
		case "/workflow":
			_, _ = io.WriteString(w, `{"text":"Offline analysis","source":"offline"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	assistant, err := NewFixedClient(upstream.URL, "synthetic")
	if err != nil {
		t.Fatal(err)
	}
	f.api.Engine.Assistant = assistant

	newInstance := func(cookie *http.Cookie, app string) Instance {
		t.Helper()
		w := req(f.h, "POST", "/api/instances", cookie, gpuTestJSON(t, map[string]any{
			"app_id": app, "name": "Synthetic sample", "config": Config{Product: "Search terms", Script: "Synthetic input"},
		}), f.origin)
		expect(t, w, 201)
		return unpack[Instance](t, w)
	}
	submit := func(cookie *http.Cookie, i Instance, key, budget string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"instance_id":%q,"permissions":[],"mode":"copy",%s}`, i.ID, budget)
		return req(f.h, "POST", "/api/runs", cookie, body,
			map[string]string{"Origin": emailTestOrigin, "Idempotency-Key": key})
	}
	legacyInstance := newInstance(legacy, "copywriter")
	legacyRequest := submit(legacy, legacyInstance, "legacy-key", `"budget_cents":8`)
	expect(t, legacyRequest, 201)
	legacyRunID := unpack[runView](t, legacyRequest).ID
	if err := f.pg.Update(ctx, func(s *State) error {
		// Model a wallet depleted by a prior settled task and a separate task
		// that still has its historical reservation when the new worker starts.
		settled := Run{ID: "run_previous", Tenant: zeroSession.Tenant, AppID: "copywriter", Mode: "copy",
			Status: succeeded, Fee: platformFee, Budget: 30, Spent: 30, CreatedAt: f.now, UpdatedAt: f.now}
		s.Runs[settled.ID] = settled
		s.ledger(settled, "freeze", 30, f.now)
		s.ledger(settled, "charge", 30, f.now)
		queued := s.Runs[legacyRunID]
		queued.Fee, queued.Budget = platformFee, 8
		s.Runs[legacyRunID] = queued
		s.ledger(queued, "freeze", 8, f.now)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	replay := submit(legacy, legacyInstance, "legacy-key", `"budget_points":8`)
	expect(t, replay, 200)
	if v := unpack[runView](t, replay); v.ID != legacyRunID || v.Budget != 8 {
		t.Fatalf("legacy idempotency replay changed the original task: %+v", v)
	}
	if err := f.api.Engine.Step(ctx); err != nil {
		t.Fatal(err)
	}
	legacyFinished := unpack[runDetail](t, req(f.h, "GET", "/api/runs/"+legacyRunID, legacy, "", nil))
	if legacyFinished.Status != succeeded || legacyFinished.Budget != 8 || legacyFinished.Spent != 0 {
		t.Fatalf("legacy task settlement changed its historical budget or charged: %+v", legacyFinished)
	}

	for _, tc := range []struct{ app, budget, source string }{
		{"copywriter", `"budget_points":0`, "template"},
		{"csv-insights", `"budget_cents":5`, "offline"},
		{"knowledge-digest", `"budget_points":0`, "offline"},
	} {
		app := unpack[appView](t, req(f.h, "GET", "/api/apps/"+tc.app, nil, "", nil))
		if app.Fee != 0 || app.FeePoints != 0 || app.MinimumBudget != 0 || app.CopyFeePoints == nil || *app.CopyFeePoints != 0 {
			t.Fatalf("nonzero or missing free catalog price for %s: %+v", tc.app, app)
		}
		i := newInstance(zero, tc.app)
		w := submit(zero, i, tc.app, tc.budget)
		expect(t, w, 201)
		run := unpack[runView](t, w)
		if run.Status != pending || run.BudgetPoints != 0 || run.SpentPoints != 0 {
			t.Fatalf("free run was admitted with an unexpected budget: %+v", run)
		}
		if err := f.api.Engine.Step(ctx); err != nil {
			t.Fatal(err)
		}
		v := unpack[runDetail](t, req(f.h, "GET", "/api/runs/"+run.ID, zero, "", nil))
		if v.Status != succeeded || v.BudgetPoints != 0 || v.SpentPoints != 0 || v.Result == nil || v.Result.Source != tc.source {
			t.Fatalf("free run did not complete correctly: %+v", v)
		}
	}
	if err := f.pg.Read(ctx, func(s *State) error {
		if total, available := s.balance(zeroSession.Tenant); total != 0 || available != 0 || s.Runs["run_previous"].Spent != 30 {
			t.Fatal("free runs changed the zero balance or rewrote a settled historical charge")
		}
		if total, available := s.balance(legacySession.Tenant); total != 30 || available != 30 {
			t.Fatal("legacy wallet did not recover its original hold")
		}
		var oldEntries []string
		for _, row := range s.Ledger {
			if row.RunID == legacyRunID {
				oldEntries = append(oldEntries, fmt.Sprintf("%s:%d", row.Type, row.Amount))
			} else if row.Tenant == zeroSession.Tenant && row.RunID != "" && row.RunID != "run_previous" {
				t.Fatalf("free task wrote an unexpected ledger entry: %+v", row)
			}
		}
		if !slices.Equal(oldEntries, []string{"freeze:8", "release:8"}) {
			t.Fatalf("unexpected legacy settlement entries: %v", oldEntries)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresEmailRecommendationAndLegacyChatBoundary(t *testing.T) {
	f := setupEmailAuth(t)
	cookie, _ := f.login(t, "recommendation@example.test")
	var upstreamCalls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		var in struct {
			Query   string `json:"query"`
			Format  string `json:"response_format"`
			Catalog []struct{ ID string }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Format != "candidates" ||
			r.URL.Path != "/recommend" || r.Method != http.MethodPost ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("invalid recommendation request")
		}
		ids := make([]string, 0, len(in.Catalog))
		for _, app := range in.Catalog {
			ids = append(ids, app.ID)
		}
		want := make([]string, 0, len(publicCatalog()))
		for _, app := range publicCatalog() {
			want = append(want, app.ID)
		}
		if !slices.Equal(ids, want) {
			t.Errorf("catalog IDs %v, want %v", ids, want)
		}
		w.Header().Set("Content-Type", "application/json")
		switch in.Query {
		case "avatar":
			_, _ = io.WriteString(w, `{"match":"exact","candidates":[{"app_id":"livetalking","reason":"Local avatar","prefill":{"script":"Synthetic script"}}]}`)
		case "legacy":
			_, _ = io.WriteString(w, `{"match":"exact","candidates":[{"app_id":"digital-human","reason":"Hidden app","prefill":{}}]}`)
		case "duplicate":
			_, _ = io.WriteString(w, `{"match":"choices","candidates":[{"app_id":"copywriter","reason":"Draft","prefill":{}},{"app_id":"copywriter","reason":"Duplicate","prefill":{}}]}`)
		case "ambiguous":
			_, _ = io.WriteString(w, `{"match":"choices","candidates":[{"app_id":"copywriter","reason":"Draft","prefill":{}}]}`)
		default:
			_, _ = io.WriteString(w, `{"match":"none","candidates":[]}`)
		}
	}))
	defer upstream.Close()
	var err error
	f.api.Assistant, err = NewFixedClient(upstream.URL, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	recommend := func(query string, headers map[string]string) *httptest.ResponseRecorder {
		return req(f.h, "POST", "/api/assist/recommend", cookie, gpuTestJSON(t, map[string]string{"query": query}), headers)
	}
	requireEmailError(t, recommend("avatar", map[string]string{"Origin": "https://127.0.0.1:56443"}), 403, "origin_forbidden")
	w := recommend("avatar", f.origin)
	expect(t, w, 200)
	out := unpack[recommendationResult](t, w)
	if out.Match != "exact" || len(out.Candidates) != 1 || out.Candidates[0].AppID != "livetalking" {
		t.Fatal("Core did not expose the visible LiveTalking recommendation")
	}
	w = recommend("unmatched", f.origin)
	expect(t, w, 200)
	if w.Body.String() != `{"match":"none","candidates":[]}` {
		t.Fatal("unmatched requests must return a non-null empty candidate list")
	}
	for _, query := range []string{"legacy", "duplicate", "ambiguous"} {
		requireEmailError(t, recommend(query, f.origin), 503, "recommendation_unavailable")
	}
	expect(t, req(f.h, "GET", "/api/chat/capabilities", cookie, "", nil), 404)
	requireEmailError(t, req(f.h, "GET", "/api/chat/conversations", cookie, "", nil), 400, "invalid_chat_request")
	requireEmailError(t, req(f.h, "POST", "/api/chat/conversations?assistant=gpt", cookie, `{"title":"Synthetic conversation"}`, f.origin), 400, "invalid_chat_request")
	requireEmailError(t, req(f.h, "POST", "/api/chat/conversations/test/messages?assistant=gpt", cookie, `{"text":"Synthetic chat body","provider":"hopsapi"}`, f.origin), 400, "invalid_chat_request")
	if err := f.pg.Read(context.Background(), func(state *State) error {
		if len(state.Chats) != 0 || len(state.Runs) != 0 || len(state.Jobs) != 0 || len(state.Ledger) != 1 {
			return fmt.Errorf("recommendation or legacy chat produced persistent work or billing")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if upstreamCalls.Load() != 5 {
		t.Fatal("unexpected recommendation service call count")
	}
}
