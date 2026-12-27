package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aetherhub/core/internal/providernet"
)

// The browser is modeled by explicit HTTP calls, including the separate user
// confirmation to speak. Core, its private PGStore, and the media broker are
// real; provider I/O and the paired device's generated media are synthetic.
func TestPostgresPersonalModelOwnedLiveTalkingPipeline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dsn := pgTestDSN(t, ctx)
	open := func() *PGStore {
		t.Helper()
		p, err := OpenPGStoreMode(ctx, dsn, modePrivate)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := open()
	defer func() { p.Close() }()
	f := setupGPU(t, nil)
	// Copy only the owner login and starting balances. Pairing, customer
	// registration, model setup and all subsequent operations use PG.
	if err := f.store.Read(ctx, func(s *State) error {
		return p.Update(ctx, func(dst *State) error {
			dst.Sessions, dst.Ledger = s.Sessions, s.Ledger
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
	f.engine.Store = p

	const (
		services    = "/api/model-services"
		inference   = "/api/model-inference"
		endpoint    = "https://reviewed.example.net/v1"
		remoteModel = "fixture-owned-livetalking-model"
		prompt      = "Synthetic private request for one narration line."
		narration   = "欢迎观看合成播报。"
	)
	var calls atomic.Int32
	config := &modelServicesConfig{
		cipher: registryCipher(t, strings.Repeat("ab", 32)),
		inference: draftChatMock(func(_ context.Context, ep providernet.Endpoint, in providernet.ChatRequest) (providernet.ChatResponse, error) {
			calls.Add(1)
			if ep.Preset != "openai-compatible" || ep.BaseURL != endpoint || ep.APIKey != draftRouterCredential || in.Model != remoteModel || in.MaxOutputTokens != 600 || len(in.Messages) != 2 || in.Messages[0].Role != "system" || in.Messages[0].Content != modelInferenceSystem(modelInferenceLiveText) || in.Messages[1].Role != "user" || in.Messages[1].Content != prompt {
				return providernet.ChatResponse{}, errors.New("unexpected synthetic provider request")
			}
			return providernet.ChatResponse{Text: narration, Usage: &providernet.Usage{InputTokens: 11, OutputTokens: 9, TotalTokens: 20}}, nil
		}),
	}
	accounts := f.api.PrivateAccounts
	mount := func() {
		f.api = &API{Engine: f.engine, PrivateAccounts: accounts, PublicBearer: true, Origin: gpuTestOrigin, ModelServices: config}
		ownedGPUFixture(t, f)
	}
	mount()
	a := ownedGPUEnroll(t, f, "pipeline-member-a")
	b := ownedGPUEnroll(t, f, "pipeline-member-b")
	var ledgerBefore []Ledger
	if err := p.Read(ctx, func(s *State) error {
		ledgerBefore = append([]Ledger(nil), s.Ledger...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := req(f.h, "POST", services, nil, fmt.Sprintf(`{"name":"Synthetic narration","provider_kind":"openai-compatible","base_url":%q,"api_key":%q}`, endpoint, draftRouterCredential), a)
	expect(t, w, 201)
	svc := unpack[modelServiceProjection](t, w).ID
	servicePath := services + "/" + svc
	w = req(f.h, "POST", servicePath+"/models", nil, fmt.Sprintf(`{"revision":1,"name":"Fixture","model":%q}`, remoteModel), a)
	expect(t, w, 201)
	model := unpack[modelServiceProjection](t, w).Models[0].ID
	expect(t, req(f.h, "GET", servicePath, nil, "", b), 404)

	idA, nodeA := ownedGPUPair(t, f, a, "0.2.0")
	_, nodeB := ownedGPUPair(t, f, b, "0.2.0")
	for _, node := range []map[string]string{nodeA, nodeB} {
		expect(t, req(f.h, "POST", "/api/node/heartbeat", nil, ownedGPUHeartbeat, node), 200)
	}
	ownedGPUCreate(t, f, b, "foreign-node", idA, 409)
	session := ownedGPUCreate(t, f, a, "model-then-speak", idA, 201)
	appPath := "/api/app-sessions/" + session.ID
	nodePath := "/api/node/session/" + session.ID
	expect(t, req(f.h, "POST", "/api/node/session/claim", nil, `{}`, nodeB), 204)

	// Inspect raw machine payloads as well as decoding them: decoding alone
	// would silently discard a newly exposed credential or model field.
	noProviderDetails := func(w *httptest.ResponseRecorder) {
		t.Helper()
		for _, marker := range []string{draftRouterCredential, "api_key", endpoint, remoteModel, svc, model, prompt} {
			if strings.Contains(w.Body.String(), marker) {
				t.Fatal("provider details exposed in device response")
			}
		}
	}
	w = req(f.h, "POST", "/api/node/session/claim", nil, `{}`, nodeA)
	noProviderDetails(w)
	expect(t, w, 200)
	claim := unpack[appSessionClaim](t, w)
	if claim.SessionID != session.ID || claim.Capability != ownedLiveTalkingCapability || !nodeOpaque(claim.Lease, "ngpu_") {
		t.Fatal("paired device did not receive the matching GPU lease")
	}
	lease := ownedGPULease(nodeA, claim.Lease)
	expect(t, req(f.h, "POST", nodePath+"/command", nil, `{}`, ownedGPULease(nodeB, claim.Lease)), 404)
	expect(t, req(f.h, "GET", appPath+"/stream", nil, "", b), 404)

	key := testInferenceKey(f.engine.now(), 1)
	body := testInferenceBody(svc, model, key, string(modelInferenceLiveText), "true", 2, prompt)
	expect(t, req(f.h, "POST", inference, nil, body, b), 404)
	expect(t, req(f.h, "POST", inference, nil, body, nodeA), 401)
	noConsent := testInferenceBody(svc, model, key, string(modelInferenceLiveText), "false", 2, prompt)
	expect(t, req(f.h, "POST", inference, nil, noConsent, a), 400)
	if calls.Load() != 0 {
		t.Fatal("unapproved inference reached provider")
	}

	server := httptest.NewTLSServer(f.h)
	defer server.Close()
	streamCtx, cancelStream := context.WithTimeout(ctx, 15*time.Second)
	defer cancelStream()
	r, err := http.NewRequestWithContext(streamCtx, "GET", server.URL+appPath+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", a["Authorization"])
	stream, err := server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != 200 || !strings.HasPrefix(stream.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Fatal("missing authenticated browser media stream")
	}
	lines := bufio.NewScanner(stream.Body)
	lines.Buffer(make([]byte, 4096), 96*1024)
	next := func() appSessionEvent {
		t.Helper()
		if !lines.Scan() {
			t.Fatalf("missing media/state event: %v", lines.Err())
		}
		var out appSessionEvent
		if err := json.Unmarshal(lines.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if ev := next(); ev.Status != "STARTING" || ev.Generation != 1 {
		t.Fatal("invalid initial leased state")
	}
	expect(t, req(f.h, "POST", nodePath+"/ready", nil, `{}`, lease), 204)
	if ev := next(); ev.Status != "READY" || ev.Generation != 1 {
		t.Fatal("paired device readiness was not delivered")
	}

	w = req(f.h, "POST", inference, nil, body, a)
	noProviderDetails(w)
	expect(t, w, 200)
	generated := unpack[modelInferenceOutput](t, w)
	if generated.Text != narration || generated.Usage == nil || generated.Usage.TotalTokens != 20 || generated.WalletPointsCharged == nil || *generated.WalletPointsCharged != 0 {
		t.Fatal("unexpected model draft or usage")
	}
	expect(t, req(f.h, "POST", inference, nil, body, a), 409)
	expect(t, req(f.h, "GET", inference+"/"+key, nil, "", b), 404)
	w = req(f.h, "POST", nodePath+"/command", nil, `{}`, lease)
	noProviderDetails(w)
	expect(t, w, 200)
	if cmd := unpack[appSessionCommandResponse](t, w); cmd.Command != nil || cmd.Generation != 1 {
		t.Fatal("generating text bypassed explicit browser approval to speak")
	}

	speech := gpuTestJSON(t, map[string]string{"text": generated.Text})
	expect(t, req(f.h, "POST", appPath+"/speak", nil, speech, b), 404)
	w = req(f.h, "POST", appPath+"/speak", nil, speech, a)
	expect(t, w, 200)
	generation := unpack[appSessionStatus](t, w).Generation
	if generation != 2 || next().Generation != generation {
		t.Fatal("approved speech did not advance browser generation")
	}
	w = req(f.h, "POST", nodePath+"/command", nil, `{}`, lease)
	noProviderDetails(w)
	expect(t, w, 200)
	cmd := unpack[appSessionCommandResponse](t, w)
	if cmd.Generation != generation || cmd.Command == nil || cmd.Command.Type != "speak" || cmd.Command.Text != narration {
		t.Fatal("node did not receive the approved text command")
	}

	var frame bytes.Buffer
	if err := jpeg.Encode(&frame, image.NewGray(image.Rect(0, 0, 320, 180)), nil); err != nil {
		t.Fatal(err)
	}
	audio := appSessionEvent{Type: "audio", Generation: generation, Seq: 1, Data: "AAE="}
	video := appSessionEvent{Type: "video", Generation: generation, Seq: 2, Data: base64.StdEncoding.EncodeToString(frame.Bytes())}
	for _, sample := range []appSessionEvent{audio, video} {
		expect(t, req(f.h, "POST", nodePath+"/chunk", nil, gpuTestJSON(t, sample), lease), 204)
		if next() != sample {
			t.Fatalf("browser did not receive original synthetic %s event", sample.Type)
		}
	}
	expect(t, req(f.h, "POST", appPath+"/interrupt", nil, `{}`, a), 200)
	if ev := next(); ev.Generation != generation+1 {
		t.Fatal("interrupt did not invalidate the previous generation")
	}
	expect(t, req(f.h, "POST", nodePath+"/chunk", nil, gpuTestJSON(t, video), lease), 409)
	expect(t, req(f.h, "POST", appPath+"/stop", nil, `{}`, a), 200)
	if ev := next(); ev.Status != "STOPPED" {
		t.Fatal("explicit stop did not terminate browser stream")
	}
	expect(t, req(f.h, "POST", nodePath+"/command", nil, `{}`, lease), 410)
	expect(t, req(f.h, "POST", nodePath+"/end", nil, `{"reason":"stopped"}`, lease), 204)
	stream.Body.Close()
	server.Close()

	// Restart Core and its database connection, not just the HTTP router. Text
	// and GPU sessions are transient, while dispatch deduplication is durable.
	p.Close()
	p = open()
	f.engine.Store = p
	mount()
	expect(t, req(f.h, "GET", appPath, nil, "", a), 404)
	expect(t, req(f.h, "POST", nodePath+"/command", nil, `{}`, lease), 404)
	w = req(f.h, "GET", inference+"/"+key, nil, "", a)
	expect(t, w, 200)
	if unpack[modelDispatchStatus](t, w).Status != "confirmed" || strings.Contains(w.Body.String(), narration) {
		t.Fatal("restart lost the receipt or retained transient generated text")
	}
	expect(t, req(f.h, "POST", inference, nil, body, a), 409)
	if calls.Load() != 1 {
		t.Fatalf("expected exactly one provider call, got %d", calls.Load())
	}
	w = req(f.h, "GET", servicePath+"/usage", nil, "", a)
	expect(t, w, 200)
	history := unpack[struct {
		Items []modelDispatchHistoryItem `json:"items"`
	}](t, w).Items
	if len(history) != 1 || history[0].Purpose != modelInferenceLiveText || history[0].Source != "provider_reported" || history[0].TotalTokens != 20 || history[0].WalletPointsCharged != 0 {
		t.Fatal("expected one provider-reported narration receipt without wallet spend")
	}
	fresh := ownedGPUCreate(t, f, a, "model-then-speak", idA, 201)
	if fresh.ID == session.ID {
		t.Fatal("restart restored a stopped session instead of creating a fresh one")
	}
	freshClaim := ownedGPUClaim(t, f, nodeA)
	if freshClaim.SessionID != fresh.ID || freshClaim.Lease == claim.Lease {
		t.Fatal("node could not claim a fresh lease after confirmed stop")
	}
	expect(t, req(f.h, "POST", "/api/node/session/"+fresh.ID+"/end", nil, `{"reason":"stopped"}`, ownedGPULease(nodeA, freshClaim.Lease)), 204)
	if err := p.Read(ctx, func(s *State) error {
		if !reflect.DeepEqual(s.Ledger, ledgerBefore) {
			return errors.New("model-and-media pipeline changed the wallet ledger")
		}
		if len(s.Chats) != 0 || len(s.Runs) != 0 || len(s.Jobs) != 0 || s.Nodes[idA].GPUFenceID != "" {
			return errors.New("unexpected persisted chat/run/job or uncleared GPU fence")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
