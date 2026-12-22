package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPublicLiveTalkingTrialDisabledWithoutRunLedgerOrUpstream(t *testing.T) {
	f := setupGPU(t, nil)
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(500)
	}))
	t.Cleanup(server.Close)
	client, err := NewFixedClient(server.URL, "loopback-fixture")
	if err != nil {
		t.Fatal(err)
	}
	f.engine.Runtime, f.api.Studio = client, client
	f.h = f.api.Handler()
	w := req(f.h, "GET", "/api/runtime", nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"first_party_live_trial_available":false`) {
		t.Fatal("real trial availability must be explicitly false")
	}
	w = req(f.h, "POST", "/api/instances", nil, `{"app_id":"digital-human","name":"Fixture","config":{"product":"fixture","script":""}}`, f.operator)
	expect(t, w, 201)
	id := unpack[Instance](t, w).ID
	h := map[string]string{"Authorization": f.operator["Authorization"], "Origin": gpuTestOrigin, "Idempotency-Key": "disabled-live-trial"}
	w = req(f.h, "POST", "/api/runs", nil, `{"instance_id":"`+id+`","mode":"live-trial","budget_points":0,"permissions":["media"]}`, h)
	expect(t, w, 503)
	if !strings.Contains(w.Body.String(), `"first_party_live_trial_unavailable"`) {
		t.Fatalf("disabled trial returned wrong error: %s", w.Body)
	}
	if err := f.store.Read(context.Background(), func(s *State) error {
		if len(s.Runs) != 0 || len(s.Ledger) != 1 || len(s.Idempotency) != 0 || s.GPUJob != nil {
			t.Fatal("disabled trial mutated run, GPU, idempotency, or ledger state")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h["Idempotency-Key"] = "fixture-demo-for-ice-ownership"
	w = req(f.h, "POST", "/api/runs", nil, `{"instance_id":"`+id+`","mode":"demo","budget_points":18,"permissions":["media"]}`, h)
	expect(t, w, 201)
	media := "/api/runs/" + unpack[runView](t, w).ID + "/media/"
	expect(t, req(f.h, "GET", media+"ice", nil, "", nil), 401)
	expect(t, req(f.h, "GET", media+"ice", nil, "", f.other), 404)
	w = req(f.h, "GET", media+"ice", nil, "", f.operator)
	expect(t, w, 503)
	if !strings.Contains(w.Body.String(), `"first_party_live_trial_unavailable"`) || strings.Contains(w.Body.String(), "ice_servers") {
		t.Fatalf("unexpected ICE response: %s", w.Body)
	}
	expect(t, req(f.h, "POST", media+"offer", nil, `{"sdp":"no-real-sdp","type":"offer"}`, f.operator), 503)
	if calls.Load() != 0 {
		t.Fatal("public trial or media request reached upstream")
	}
}
