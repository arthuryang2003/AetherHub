package core

// Test-only predecessor of the durable router; intentionally has no service entry point.
import (
	"aetherhub/core/internal/providernet"
	"context"
	"strings"
	"sync"
	"time"
)

type draftModelConsent struct {
	AcceptOutboundBYOK bool
	ReviewedPlan       modelInferencePlan
	IdempotencyKey     string // opaque mi_ token; never user input or a provider key
}

type draftModelRouter struct {
	store   Store
	cipher  *ModelServiceCipher
	network modelInferenceNetwork
	// The test fixture binds this to one verified session, not to request fields.
	// A mounted route must derive auth from the exact durable session record.
	authorize func(*State, ModelServiceScope) bool

	// This bounded, process-local fence is sufficient only for isolated tests.
	// Public dispatch must use a durable authoritative admission/receipt before
	// mounting a route; in particular this map cannot prove restart idempotency.
	mu        sync.Mutex
	attempted map[string]bool
	perScope  map[ModelServiceScope]int
}

type draftModelReceipt struct {
	Text                  string
	ReportedInputTokens   int
	ReportedOutputTokens  int
	ProviderReportedUsage bool
	WalletPointsCharged   int64 // BYOK does not charge the AetherHub wallet
}

func (r *draftModelRouter) plan(ctx context.Context, selection modelInferenceSelection, use modelInferenceUse) (modelInferencePlan, error) {
	if r.store == nil || r.authorize == nil {
		return modelInferencePlan{}, problem(503, "model_inference_unavailable", "Provider inference is not enabled")
	}
	var out modelInferencePlan
	err := r.store.Read(ctx, func(s *State) error {
		if !selection.Scope.valid() || !r.authorize(s, selection.Scope) {
			return missing()
		}
		var e error
		out, _, e = readModelInferencePlan(s, selection, use)
		return e
	})
	return out, err
}

func (r *draftModelRouter) once(scope ModelServiceScope, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := scope.Key() + "\x00" + key
	if r.attempted[k] {
		return problem(409, "model_dispatch_used", "This inference attempt cannot be replayed")
	}
	if len(r.attempted) >= 1024 || r.perScope[scope] >= 16 {
		return problem(429, "model_dispatch_limited", "Inference attempt limit reached")
	}
	if r.attempted == nil {
		r.attempted = map[string]bool{}
		r.perScope = map[ModelServiceScope]int{}
	}
	r.attempted[k] = true
	r.perScope[scope]++
	return nil
}

func (r *draftModelRouter) dispatch(ctx context.Context, plan modelInferencePlan, consent draftModelConsent, turns []providernet.Message) (draftModelReceipt, error) {
	if r.store == nil || r.cipher == nil || r.network == nil || r.authorize == nil {
		return draftModelReceipt{}, problem(503, "model_inference_unavailable", "Provider inference is not enabled")
	}
	if !consent.AcceptOutboundBYOK || consent.ReviewedPlan != plan || !nodeOpaque(consent.IdempotencyKey, "mi_") {
		return draftModelReceipt{}, problem(400, "model_consent_required", "Explicit provider consent and an idempotency key are required")
	}
	messages, ok := modelInferenceMessages(plan.Use, turns)
	if !ok {
		return draftModelReceipt{}, modelServiceInvalid()
	}
	var credential string
	err := r.store.Read(ctx, func(s *State) error {
		if !plan.Selection.Scope.valid() || !r.authorize(s, plan.Selection.Scope) {
			return missing()
		}
		current, rec, err := readModelInferencePlan(s, plan.Selection, plan.Use)
		if err != nil {
			return err
		}
		if current != plan {
			return modelRevisionConflict()
		}
		credential, err = r.cipher.Open(current.Selection.Scope, rec.ID, current.Target, rec.Credential)
		if err != nil {
			return problem(503, "model_credential_unavailable", "Provider credential unavailable")
		}
		return nil
	})
	if err != nil {
		return draftModelReceipt{}, err
	}
	if err = ctx.Err(); err != nil {
		return draftModelReceipt{}, err
	}
	if err = r.once(plan.Selection.Scope, consent.IdempotencyKey); err != nil {
		return draftModelReceipt{}, err
	}
	// Once admitted, failure/timeout is ambiguous, never a retry or fallback.
	deadline, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	result, err := r.network.Chat(deadline, providernet.Endpoint{Preset: plan.Target.ProviderKind, BaseURL: plan.Target.BaseURL, APIKey: credential}, providernet.ChatRequest{Model: plan.RemoteModel, Messages: messages, MaxOutputTokens: 600})
	if err != nil || deadline.Err() != nil || !validText(result.Text, 8000) || strings.TrimSpace(result.Text) == "" || strings.Contains(result.Text, credential) {
		return draftModelReceipt{}, problem(502, "model_inference_failed", "Provider outcome was not confirmed; this attempt cannot be retried")
	}
	// A request already dispatched cannot be unsent, but never return its
	// answer after a known change/revocation. This read is not an admission
	// transaction and cannot solve races across processes or store restarts.
	if err = r.store.Read(deadline, func(s *State) error {
		if !r.authorize(s, plan.Selection.Scope) {
			return missing()
		}
		current, _, e := readModelInferencePlan(s, plan.Selection, plan.Use)
		if e != nil {
			return e
		}
		if current != plan {
			return modelRevisionConflict()
		}
		return nil
	}); err != nil || deadline.Err() != nil {
		return draftModelReceipt{}, problem(502, "model_inference_failed", "Provider outcome was not confirmed; this attempt cannot be retried")
	}
	out := draftModelReceipt{Text: result.Text}
	if u := result.Usage; u != nil && u.InputTokens >= 0 && u.InputTokens <= 1_000_000 && u.OutputTokens >= 0 && u.OutputTokens <= 600 && u.TotalTokens == u.InputTokens+u.OutputTokens {
		out.ProviderReportedUsage = true
		out.ReportedInputTokens = u.InputTokens
		out.ReportedOutputTokens = u.OutputTokens
	}
	return out, nil
}
