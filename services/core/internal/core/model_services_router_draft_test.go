package core

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aetherhub/core/internal/providernet"
)

type draftChatMock func(context.Context, providernet.Endpoint, providernet.ChatRequest) (providernet.ChatResponse, error)

func (f draftChatMock) Chat(ctx context.Context, ep providernet.Endpoint, req providernet.ChatRequest) (providernet.ChatResponse, error) {
	return f(ctx, ep, req)
}

const draftRouterCredential = "sk-fixture-draft-router-not-secret"

func draftRouterID(c string) string { return "mi_" + strings.Repeat(c, 48) }

func draftRouterFixture(t *testing.T) (*draftModelRouter, modelInferenceSelection, func(), func()) {
	t.Helper()
	f := setupGPU(t, nil)
	f.api.ModelServices = &modelServicesConfig{cipher: registryCipher(t, strings.Repeat("ab", 32))}
	f.h = f.api.Handler()
	path := "/api/model-services"
	w := req(f.h, "POST", path, nil, `{"name":"Draft fixture","provider_kind":"openai-compatible","base_url":"https://reviewed.example.net/v1","api_key":"`+draftRouterCredential+`"}`, f.operator)
	expect(t, w, 201)
	id := unpack[modelServiceProjection](t, w).ID
	path += "/" + id
	w = req(f.h, "POST", path+"/models", nil, `{"revision":1,"name":"Fixture","model":"approved-model"}`, f.operator)
	expect(t, w, 201)
	m := unpack[modelServiceProjection](t, w).Models[0].ID
	expect(t, req(f.h, "PUT", "/api/model-services/default", nil, `{"service_id":"`+id+`","model_id":"`+m+`"}`, f.operator), 200)
	httpReq := httptest.NewRequest("GET", "/api/model-services", nil)
	httpReq.Header.Set("Authorization", f.operator["Authorization"])
	tag := digest(f.api.sessionToken(httpReq))
	var scope ModelServiceScope
	if err := f.store.Read(context.Background(), func(s *State) error {
		scope = s.ModelServices[id].Scope
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return &draftModelRouter{store: f.store, cipher: f.api.ModelServices.cipher, authorize: func(s *State, scope ModelServiceScope) bool {
			sess, ok := s.Sessions[tag]
			return ok && f.api.validStoredSession(s, sess, f.api.Engine.now()) && scope == (ModelServiceScope{Kind: modelScopePersonal, OwnerID: sess.Username, TenantID: sess.Tenant})
		}}, modelInferenceSelection{Scope: scope, ServiceID: id, ModelID: m, ReviewedRevision: 2}, func() {
			expect(t, req(f.h, "PATCH", path+"/models/"+m, nil, `{"revision":2,"enabled":false}`, f.operator), 200)
		}, func() {
			if err := f.store.Update(context.Background(), func(s *State) error { delete(s.Sessions, tag); return nil }); err != nil {
				t.Fatal(err)
			}
		}
}

func TestDraftModelRouterReviewedPersonalModelAndNoLedger(t *testing.T) {
	ctx := context.Background()
	r, sel, disable, _ := draftRouterFixture(t)
	plan, err := r.plan(ctx, sel, modelInferenceChat)
	if err != nil || plan.RemoteModel != "approved-model" || plan.CredentialRevision != 1 || plan.Target.BaseURL != "https://reviewed.example.net/v1" {
		t.Fatalf("wrong approved plan: %v", err)
	}
	for _, change := range []func(*modelInferenceSelection){
		func(s *modelInferenceSelection) { s.Scope.OwnerID = "same-tenant-other-user" },
		func(s *modelInferenceSelection) { s.Scope.TenantID = "unrelated-tenant" },
		func(s *modelInferenceSelection) { s.Scope.Kind = modelScopePlatform },
		func(s *modelInferenceSelection) { s.ServiceID = "" },
		func(s *modelInferenceSelection) { s.ModelID = "" },
		func(s *modelInferenceSelection) { s.ReviewedRevision-- },
	} {
		wrong := sel
		change(&wrong)
		if _, err := r.plan(ctx, wrong, modelInferenceChat); err == nil {
			t.Fatal("resolved an unreviewed, cross-account, or implicit default selection")
		}
	}
	calls := 0
	r.network = draftChatMock(func(ctx context.Context, ep providernet.Endpoint, req providernet.ChatRequest) (providernet.ChatResponse, error) {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 12*time.Second || ep.Preset != "openai-compatible" || ep.BaseURL != "https://reviewed.example.net/v1" || ep.APIKey != draftRouterCredential || req.Model != "approved-model" || req.MaxOutputTokens != 600 || len(req.Messages) != 4 || req.Messages[0].Role != "system" || req.Messages[3].Content != "reviewed query" {
			t.Fatal("unexpected transport scope, request, or deadline")
		}
		return providernet.ChatResponse{Text: "offline result", Usage: &providernet.Usage{InputTokens: 11, OutputTokens: 9, TotalTokens: 20}}, nil
	})
	turns := []providernet.Message{{Role: "user", Content: "prior"}, {Role: "assistant", Content: "prior answer"}, {Role: "user", Content: "reviewed query"}}
	consent := draftModelConsent{AcceptOutboundBYOK: true, ReviewedPlan: plan, IdempotencyKey: draftRouterID("1")}
	if _, err := r.dispatch(ctx, plan, draftModelConsent{ReviewedPlan: plan, IdempotencyKey: consent.IdempotencyKey}, turns); err == nil {
		t.Fatal("missing consent accepted")
	}
	for _, tamper := range []func(*modelInferencePlan){
		func(p *modelInferencePlan) { p.Target.BaseURL = "https://unreviewed.example.net/v1" },
		func(p *modelInferencePlan) { p.RemoteModel = "unreviewed" },
		func(p *modelInferencePlan) { p.CredentialRevision++ },
		func(p *modelInferencePlan) { p.Use = modelInferenceCopy },
	} {
		wrong := plan
		tamper(&wrong)
		if _, err := r.dispatch(ctx, wrong, consent, turns); err == nil {
			t.Fatal("consent was usable for a modified plan")
		}
	}
	wrong := plan
	wrong.Target.BaseURL = "https://unreviewed.example.net/v1"
	if _, err := r.dispatch(ctx, wrong, draftModelConsent{AcceptOutboundBYOK: true, ReviewedPlan: wrong, IdempotencyKey: consent.IdempotencyKey}, turns); err == nil {
		t.Fatal("forged consent could replace stored plan")
	}
	if _, err := r.dispatch(ctx, plan, consent, []providernet.Message{{Role: "system", Content: "must not pass"}}); err == nil || calls != 0 {
		t.Fatal("invalid admission reached provider")
	}
	got, err := r.dispatch(ctx, plan, consent, turns)
	if err != nil || got.Text != "offline result" || !got.ProviderReportedUsage || got.ReportedInputTokens != 11 || got.ReportedOutputTokens != 9 || got.WalletPointsCharged != 0 || calls != 1 {
		t.Fatalf("bad BYOK receipt: %+v err=%v calls=%d", got, err, calls)
	}
	if _, err := r.dispatch(ctx, plan, consent, turns); err == nil || calls != 1 {
		t.Fatal("duplicate execution or fallback")
	}
	disable()
	if _, err := r.plan(ctx, sel, modelInferenceChat); err == nil {
		t.Fatal("old reviewed revision accepted after disable")
	}
	sel.ReviewedRevision++
	if _, err := r.plan(ctx, sel, modelInferenceChat); err == nil {
		t.Fatal("disabled model resolved")
	}
	if err := r.store.Read(ctx, func(s *State) error {
		if len(s.Ledger) != 1 || len(s.Runs) != 0 {
			return errors.New("draft touched ledger or run history")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDraftModelRouterUnknownOutcomeSingleDispatchAndRevocation(t *testing.T) {
	ctx := context.Background()
	r, sel, _, revoke := draftRouterFixture(t)
	plan, err := r.plan(ctx, sel, modelInferenceTest)
	if err != nil {
		t.Fatal(err)
	}
	turns := []providernet.Message{{Role: "user", Content: "synthetic"}}
	consent := draftModelConsent{AcceptOutboundBYOK: true, ReviewedPlan: plan, IdempotencyKey: draftRouterID("2")}
	var calls atomic.Int32
	started := make(chan struct{}, 1)
	r.network = draftChatMock(func(ctx context.Context, ep providernet.Endpoint, _ providernet.ChatRequest) (providernet.ChatResponse, error) {
		calls.Add(1)
		started <- struct{}{}
		<-ctx.Done()
		return providernet.ChatResponse{}, errors.New("synthetic leaked marker " + ep.APIKey)
	})
	active, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := r.dispatch(active, plan, consent, turns); done <- err }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first mock dispatch never began")
	}
	second, stopSecond := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stopSecond()
	if _, err := r.dispatch(second, plan, consent, turns); err == nil || calls.Load() != 1 {
		t.Fatal("same-key concurrent dispatch reached mock")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || strings.Contains(err.Error(), draftRouterCredential) || strings.Contains(err.Error(), "leaked marker") {
			t.Fatal("ambiguous cancellation was reported as success or leaked upstream details")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("mock did not receive cancellation")
	}
	if _, err := r.dispatch(ctx, plan, consent, turns); err == nil || calls.Load() != 1 {
		t.Fatal("ambiguous provider outcome was replayed")
	}
	r.network = draftChatMock(func(context.Context, providernet.Endpoint, providernet.ChatRequest) (providernet.ChatResponse, error) {
		calls.Add(1)
		return providernet.ChatResponse{Text: "text", Usage: &providernet.Usage{InputTokens: 10, OutputTokens: 601, TotalTokens: 611}}, nil
	})
	consent.IdempotencyKey = draftRouterID("3")
	if got, err := r.dispatch(ctx, plan, consent, turns); err != nil || got.ProviderReportedUsage || got.WalletPointsCharged != 0 {
		t.Fatal("untrustworthy provider usage was treated as billable")
	}
	r.network = draftChatMock(func(_ context.Context, ep providernet.Endpoint, _ providernet.ChatRequest) (providernet.ChatResponse, error) {
		return providernet.ChatResponse{Text: "provider echo " + ep.APIKey}, nil
	})
	consent.IdempotencyKey = draftRouterID("4")
	if got, err := r.dispatch(ctx, plan, consent, turns); err == nil || got != (draftModelReceipt{}) || strings.Contains(err.Error(), draftRouterCredential) {
		t.Fatal("provider reply exposed mock credential")
	}
	r.network = draftChatMock(func(context.Context, providernet.Endpoint, providernet.ChatRequest) (providernet.ChatResponse, error) {
		calls.Add(1)
		revoke()
		return providernet.ChatResponse{Text: "must not survive revocation"}, nil
	})
	consent.IdempotencyKey = draftRouterID("5")
	if got, err := r.dispatch(ctx, plan, consent, turns); err == nil || got != (draftModelReceipt{}) {
		t.Fatal("result of a revoked session was published")
	}
	consent.IdempotencyKey = draftRouterID("6")
	if _, err := r.dispatch(ctx, plan, consent, turns); err == nil || calls.Load() != 3 {
		t.Fatal("revoked session dispatched")
	}
}
