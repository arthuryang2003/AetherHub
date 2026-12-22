package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const liveTestBearer = "live-trial-workstation-fixture-only-1234"

func testTrial(t *testing.T, windows ...time.Duration) (*gpuFixture, string, map[string]string, *atomic.Int64) {
	t.Helper()
	f := setupGPU(t, nil)
	var clock atomic.Int64
	clock.Store(f.at.UnixNano())
	f.engine.Now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	window := trialArmWindow
	if len(windows) == 1 {
		window = windows[0]
	}
	f.api.Trial = &trialConfig{operator: "operator-a", tokenTag: digest("live-worker\x00" + liveTestBearer), armUntil: f.at.Add(window)}
	f.h = f.api.Handler()
	wh := map[string]string{"Authorization": "Bearer " + liveTestBearer, "Origin": gpuTestOrigin}
	w := req(f.h, "GET", "/api/runtime", nil, "", f.other)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"first_party_live_trial_available":false`) {
		t.Fatal("non-operator capability exposed")
	}
	w = req(f.h, "GET", "/api/runtime", nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"first_party_live_trial_available":true`) {
		t.Fatal("operator capability missing")
	}
	w = req(f.h, "POST", "/api/instances", nil, `{"app_id":"digital-human","name":"Fixture","config":{"product":"fixture","script":""}}`, f.operator)
	expect(t, w, 201)
	inst := unpack[Instance](t, w).ID
	body := `{"instance_id":"` + inst + `","mode":"live-trial","budget_points":0,"permissions":["media"],"consent":true}`
	h := map[string]string{"Authorization": f.operator["Authorization"], "Origin": gpuTestOrigin, "Idempotency-Key": "single-local-trial"}
	expect(t, req(f.h, "POST", "/api/runs", nil, strings.ReplaceAll(body, `"consent":true`, `"consent":false`), h), 400)
	expect(t, req(f.h, "POST", "/api/runs", nil, strings.ReplaceAll(body, `"budget_points":0,`, ""), h), 400)
	expect(t, req(f.h, "POST", "/api/runs", nil, body, f.other), 403)
	w = req(f.h, "POST", "/api/runs", nil, body, h)
	expect(t, w, 201)
	id := unpack[trialView](t, w).ID
	w = req(f.h, "POST", "/api/runs", nil, body, h)
	expect(t, w, 200)
	if unpack[trialView](t, w).ID != id {
		t.Fatal("idempotent create returned another trial")
	}
	h["Idempotency-Key"] = "another-slot"
	expect(t, req(f.h, "POST", "/api/runs", nil, body, h), 409)
	expect(t, req(f.h, "GET", "/api/live-trial/"+id, nil, "", f.other), 404)
	w = req(f.h, "GET", "/api/live-trial", nil, "", f.other)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatal("another tenant can see trial history")
	}
	w = req(f.h, "GET", "/api/live-trial", nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), id) {
		t.Fatal("owned history missing")
	}
	expect(t, req(f.h, "POST", "/api/live-trial/worker/claim", nil, `{}`, f.operator), 401)
	expect(t, req(f.h, "POST", "/api/live-trial/worker/claim", nil, `{}`, map[string]string{"Authorization": wh["Authorization"]}), 403)
	w = req(f.h, "POST", "/api/live-trial/worker/claim", nil, `{}`, wh)
	expect(t, w, 200)
	lease := unpack[struct {
		Token string `json:"lease_token"`
	}](t, w).Token
	expect(t, req(f.h, "POST", "/api/live-trial/worker/claim", nil, `{}`, wh), 204)
	wh["Live-Lease"] = lease
	t.Cleanup(func() {
		if err := f.store.Read(context.Background(), func(s *State) error {
			if len(s.Runs) != 0 || len(s.Ledger) != 1 || s.GPUJob != nil || s.LiveTrial == nil || s.LiveTrial.ID != id {
				t.Error("trial affected billable state or replaced durable slot")
			}
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	return f, id, wh, &clock
}

func TestLiveTrialLocalStreamIsBoundedAndSingleUse(t *testing.T) {
	f, id, wh, _ := testTrial(t)
	worker := "/api/live-trial/worker/" + id
	path := "/api/live-trial/" + id
	expect(t, req(f.h, "POST", worker+"/ready", nil, `{}`, map[string]string{"Authorization": wh["Authorization"], "Origin": gpuTestOrigin}), 404)
	expect(t, req(f.h, "POST", worker+"/ready", nil, `{}`, wh), 200)
	expect(t, req(f.h, "POST", worker+"/ready", nil, `{}`, wh), 409)
	srv := httptest.NewServer(f.h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", srv.URL+path+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", f.operator["Authorization"])
	resp, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("stream is %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	scan := bufio.NewScanner(resp.Body)
	scan.Buffer(make([]byte, 4096), trialChunkBody+1024)
	next := func(kind string, utterance int) trialEvent {
		t.Helper()
		for scan.Scan() {
			var ev trialEvent
			if e := json.Unmarshal(scan.Bytes(), &ev); e != nil {
				t.Fatal(e)
			}
			if ev.Type == kind {
				if utterance >= 0 && (ev.Utterance == nil || *ev.Utterance != utterance) {
					t.Fatalf("bad generation: %s", scan.Text())
				}
				return ev
			}
		}
		t.Fatalf("event %s missing: %v", kind, scan.Err())
		return trialEvent{}
	}
	next("reset", 0)
	next("state", -1)
	expect(t, req(f.h, "GET", path+"/stream", nil, "", f.operator), 409)
	h := map[string]string{"Authorization": f.operator["Authorization"], "Origin": gpuTestOrigin, "Idempotency-Key": "speech-1"}
	speak := `{"text":"测试一段实时中文"}`
	expect(t, req(f.h, "POST", path+"/speak", nil, speak, h), 200)
	next("reset", 1)
	expect(t, req(f.h, "POST", path+"/speak", nil, speak, h), 200)
	w := req(f.h, "GET", worker+"/command", nil, "", wh)
	expect(t, w, 200)
	command := unpack[trialCommand](t, w)
	if command.Type != "speak" || command.Utterance != 1 || command.Text != "测试一段实时中文" {
		t.Fatal("unexpected command")
	}
	// Synthetic packet checks framing/authorization only, not renderer quality.
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 320, 180)), nil); err != nil {
		t.Fatal(err)
	}
	p := trialPacket{1, 1, base64.StdEncoding.EncodeToString(jpg.Bytes()), base64.StdEncoding.EncodeToString(make([]byte, 3200)), 16000}
	bad := p
	bad.Rate = 8000
	expect(t, req(f.h, "POST", worker+"/chunk", nil, gpuTestJSON(t, bad), wh), 400)
	bad = p
	bad.Seq = 2
	expect(t, req(f.h, "POST", worker+"/chunk", nil, gpuTestJSON(t, bad), wh), 409)
	expect(t, req(f.h, "POST", worker+"/chunk", nil, gpuTestJSON(t, p), wh), 204)
	if ev := next("media", 1); ev.Seq != 1 || ev.JPEG != p.JPEG || ev.PCM != p.PCM || ev.Rate != 16000 {
		t.Fatal("media wire changed")
	}
	h["Idempotency-Key"] = "stop-speaking"
	expect(t, req(f.h, "POST", path+"/interrupt", nil, `{}`, h), 200)
	next("reset", 2)
	p.Seq = 2
	expect(t, req(f.h, "POST", worker+"/chunk", nil, gpuTestJSON(t, p), wh), 409)
	expect(t, req(f.h, "POST", worker+"/end", nil, `{"utterance":1}`, wh), 409)
	expect(t, req(f.h, "POST", path+"/stop", nil, `{}`, f.operator), 200)
	if ev := next("state", -1); ev.Status != trialStopping {
		t.Fatalf("stop state %s", ev.Status)
	}
	expect(t, req(f.h, "POST", worker+"/chunk", nil, gpuTestJSON(t, p), wh), 410)
	receipt := `{"outcome":"released","released_at":"` + f.at.Format(time.RFC3339) + `"}`
	for i := 0; i < 2; i++ {
		w = req(f.h, "POST", worker+"/receipt", nil, receipt, wh)
		expect(t, w, 200)
		v := unpack[trialView](t, w)
		if v.Status != trialStopped || v.ReleaseReportedAt == nil {
			t.Fatal("release assertion missing")
		}
	}
}

func TestLiveTrialDeadlineAndRestartNeverRearm(t *testing.T) {
	f, id, wh, clock := testTrial(t)
	worker := "/api/live-trial/worker/" + id
	expect(t, req(f.h, "POST", worker+"/ready", nil, `{}`, wh), 200)
	f.api.Trial = &trialConfig{operator: "operator-a", tokenTag: digest("live-worker\x00" + liveTestBearer), armUntil: f.at.Add(trialArmWindow)}
	f.h = f.api.Handler()
	w := req(f.h, "GET", worker+"/command", nil, "", wh)
	expect(t, w, 200)
	if unpack[trialCommand](t, w).Type != "stop" {
		t.Fatal("restart rearmed an active media lease")
	}
	expect(t, req(f.h, "POST", worker+"/ready", nil, `{}`, wh), 409)
	clock.Add(int64(trialExecution))
	step(t, f.fixture)
	clock.Add(int64(trialReceiptGrace))
	step(t, f.fixture)
	w = req(f.h, "GET", "/api/live-trial/"+id, nil, "", f.operator)
	expect(t, w, 200)
	if v := unpack[trialView](t, w); v.Status != trialReconcile || v.ReleaseReportedAt != nil {
		t.Fatal("missing receipt did not remain uncertain")
	}
	f.api.Trial = nil
	f.h = f.api.Handler()
	w = req(f.h, "GET", "/api/live-trial", nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), id) {
		t.Fatal("disabled trial history unavailable")
	}
	expect(t, req(f.h, "POST", "/api/live-trial/"+id+"/stop", nil, `{}`, f.operator), 200)
}

func TestLiveTrialAbsoluteArmCutsOffReadinessAndStillAcceptsReceipt(t *testing.T) {
	f, id, wh, clock := testTrial(t, 12*time.Second)
	deadline := f.at.Add(12 * time.Second)
	path := "/api/live-trial/" + id
	worker := "/api/live-trial/worker/" + id
	w := req(f.h, "GET", path, nil, "", f.operator)
	expect(t, w, 200)
	if got := unpack[trialView](t, w).StartupDeadline; got == nil || !got.Equal(deadline) {
		t.Fatal("startup escaped absolute cutoff")
	}
	clock.Add(int64(7 * time.Second))
	w = req(f.h, "POST", worker+"/ready", nil, `{}`, wh)
	expect(t, w, 200)
	if got := unpack[trialView](t, w).ExecutionDeadline; got == nil || !got.Equal(deadline) {
		t.Fatal("execution escaped absolute cutoff")
	}
	clock.Add(int64(5 * time.Second))
	w = req(f.h, "GET", worker+"/command", nil, "", wh)
	expect(t, w, 200)
	if got := unpack[trialCommand](t, w).Type; got != "stop" {
		t.Fatalf("expired worker received %s", got)
	}
	expect(t, req(f.h, "POST", worker+"/chunk", nil, `{}`, wh), 410)
	expect(t, req(f.h, "POST", worker+"/end", nil, `{}`, wh), 410)
	expect(t, req(f.h, "POST", worker+"/ready", nil, `{}`, wh), 409)
	claim := map[string]string{"Authorization": wh["Authorization"], "Origin": gpuTestOrigin}
	expect(t, req(f.h, "POST", "/api/live-trial/worker/claim", nil, `{}`, claim), 204)
	expect(t, req(f.h, "POST", "/api/runs", nil, `{"mode":"live-trial"}`, f.operator), 503)
	expect(t, req(f.h, "GET", "/api/apps", nil, "", nil), 200)
	w = req(f.h, "GET", "/api/runtime", nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"first_party_live_trial_available":false`) {
		t.Fatal("expired arm still advertised")
	}
	step(t, f.fixture)
	w = req(f.h, "POST", path+"/stop", nil, `{}`, f.operator)
	expect(t, w, 200)
	if got := unpack[trialView](t, w).Status; got != trialStopping {
		t.Fatalf("after cutoff got %s", got)
	}
	clock.Add(int64(trialReceiptGrace))
	step(t, f.fixture)
	w = req(f.h, "GET", path, nil, "", f.operator)
	expect(t, w, 200)
	if got := unpack[trialView](t, w).Status; got != trialReconcile {
		t.Fatalf("after grace got %s", got)
	}
	w = req(f.h, "POST", worker+"/receipt", nil, `{"outcome":"released","released_at":"`+deadline.Format(time.RFC3339)+`"}`, wh)
	expect(t, w, 200)
	if got := unpack[trialView](t, w).Status; got != trialStopped {
		t.Fatalf("post-cutoff cleanup got %s", got)
	}
}

func TestLiveTrialArmRequiresStrictShortUTCAndNeverExtendsOnBoot(t *testing.T) {
	at := time.Date(2026, 12, 22, 1, 2, 3, 0, time.UTC)
	d := at.Add(trialArmWindow)
	for _, raw := range []string{"", at.Format(trialUTCLayout), at.Add(-time.Second).Format(trialUTCLayout), d.Add(time.Second).Format(trialUTCLayout), "2026-12-22T01:02:04.001Z", "2026-12-22T01:02:04+00:00"} {
		if !trialArmDeadline(raw, at).IsZero() {
			t.Fatalf("unsafe arm window accepted: %q", raw)
		}
	}
	raw := d.Format(trialUTCLayout)
	if !trialArmDeadline(raw, at).Equal(d) || !trialArmDeadline(raw, at.Add(20*time.Second)).Equal(d) || !trialArmDeadline(raw, d).IsZero() {
		t.Fatal("boot moved or reopened the original deadline")
	}
	g := &trialConfig{armUntil: d}
	if !g.armed(at) || g.armed(d) || g.armed(at) {
		t.Fatal("closed arm reopened after local clock moved backwards")
	}
}

func TestPostgresLiveTrialPersistsAndCannotRearm(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	s, err := OpenPGStoreMode(ctx, dsn, modePrivate)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	err = s.Update(ctx, func(st *State) error {
		st.LiveTrial = &trialRun{ID: "trial_pg", Tenant: "tenant", Operator: "owner", Instance: "instance", Key: "key", Status: trialReconcile, LeaseTag: "fixture-tag", StreamOpened: true, Utterance: 2, CreatedAt: at, ArmUntil: at.Add(time.Minute)}
		return nil
	})
	s.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err = OpenPGStoreMode(ctx, dsn, modePrivate)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Read(ctx, func(st *State) error {
		j := st.LiveTrial
		if j == nil || j.Status != trialReconcile || !j.StreamOpened || j.Utterance != 2 || j.LeaseTag != "fixture-tag" || !j.CreatedAt.Equal(at) || !j.ArmUntil.Equal(at.Add(time.Minute)) {
			t.Fatal("trial state lost after reopening PG")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*State){func(st *State) { st.LiveTrial = nil }, func(st *State) { st.LiveTrial.StreamOpened = false }, func(st *State) { st.LiveTrial.LeaseTag = "another-lease" }, func(st *State) { st.LiveTrial.Utterance = 0 }, func(st *State) { st.LiveTrial.ArmUntil = st.LiveTrial.ArmUntil.Add(time.Minute) }} {
		if s.Update(ctx, func(st *State) error { mutate(st); return nil }) == nil {
			t.Fatal("durable trial guard accepted a reset")
		}
	}
}
