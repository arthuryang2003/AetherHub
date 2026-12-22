package core

import (
	"context"
	"errors"
	"strings"
	"time"
)

const modelSuccessfulPoints int64 = 7
const modelBudgetMinimum = modelSuccessfulPoints + 1

type modelProviderConfig struct {
	adapter       HopsProvider
	model         string
	dailyLimit    int
	requestPrefix string
	displayName   string
}

func isExternalModelMode(mode string) bool { return mode == "hopsapi" || mode == "k1kn" }

func (e *Engine) modelProvider(mode string) modelProviderConfig {
	switch mode {
	case "hopsapi":
		limit := e.HopsDailyLimit
		if limit <= 0 {
			limit = 10
		}
		return modelProviderConfig{e.Hops, e.HopsModel, min(limit, 50), "hops-", "HopsAPI"}
	case "k1kn":
		limit := e.K1KNDailyLimit
		if limit <= 0 {
			limit = 1
		}
		return modelProviderConfig{e.K1KN, e.K1KNModel, min(limit, 50), "k1kn-", "K1KN"}
	}
	return modelProviderConfig{}
}

func (p modelProviderConfig) available() bool { return p.adapter != nil && p.model != "" }

func validModelInput(cfg Config) bool {
	return strings.TrimSpace(cfg.Product) != "" && validConfig(cfg) && len(cfg.Product) <= 480 && len(cfg.Product)+len(cfg.Script) <= 2400
}

func (e *Engine) startModelRun(ctx context.Context, id, jobKey, token string) error {
	var cfg Config
	var provider modelProviderConfig
	var chatProvider ChatModelProvider
	var history []ChatMessage
	var requestID, mode string
	err := e.Store.Update(ctx, func(s *State) error {
		job, ok := s.Jobs[jobKey]
		if !ok || job.Lease != token {
			return nil
		}
		r, ok := s.Runs[id]
		if !ok || r.terminal() {
			delete(s.Jobs, jobKey)
			return nil
		}
		at := e.now()
		mode, provider = r.Mode, e.modelProvider(r.Mode)
		if !r.ProviderDispatchedAt.IsZero() {
			// A crashed worker might have reached the remote service. The durable
			// dispatch marker means this run may never issue a second request.
			markModelUncertain(s, &r, at, provider.displayName)
			delete(s.Jobs, jobKey)
			s.Runs[id] = r
			return nil
		}
		if r.Status != preparing {
			delete(s.Jobs, jobKey)
			return nil
		}
		usedToday := modelQuota(s, mode, at, false)
		failure := ""
		fence := e.providerAccess(mode)
		switch {
		case (r.PublicProviderRun || e.publicModelMode) && (!r.PublicProviderRun || !e.publicModelMode || !fence.live(at) || r.ProviderActor == "" || r.ProviderActor != fence.owner):
			failure = "The public model owner or UTC activation fence no longer authorizes this task"
		case !provider.available() || r.ProviderModel != provider.model:
			failure = "The configured model is no longer available"
		case usedToday >= provider.dailyLimit:
			failure = "Daily model request limit reached"
		case len(r.Permissions) != 1 || !contains(r.Permissions, "model") || (r.ChatID == "" && (r.AppID != "copywriter" || !validModelInput(r.Config))):
			failure = "This run is not authorized for the selected model provider"
		}
		if failure == "" && r.ChatID != "" {
			var ok bool
			chatProvider, ok = provider.adapter.(ChatModelProvider)
			if !ok {
				failure = "The configured provider no longer supports chat"
			} else if h, err := chatHistory(s, r); err != nil {
				failure = "The chat conversation no longer authorizes this request"
			} else {
				history = h
			}
		}
		if failure == "" {
			r.Status = running
			idempotencyID := provider.requestPrefix + r.ID
			if r.Budget < modelBudgetMinimum || !reserveUsage(&r, idempotencyID, modelSuccessfulPoints) {
				failure = "The run budget cannot cover this model call"
			} else {
				cfg, requestID = r.Config, idempotencyID
				r.ProviderRequestID, r.ProviderDispatchedAt, r.UpdatedAt = idempotencyID, at, at
				r.KeyExpires = at.Add(30 * time.Second)
				s.log(id, "One "+provider.displayName+" dispatch authorized; maximum point cost reserved.", at)
			}
		}
		if failure != "" {
			r.StopTarget, r.Error = failed, failure
			finish(s, &r, at)
			delete(s.Jobs, jobKey)
		}
		s.Runs[id] = r
		return nil
	})
	if err != nil || requestID == "" {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	var result HopsCompletion
	var callErr error
	if chatProvider != nil {
		result, callErr = chatProvider.CompleteChat(callCtx, requestID, history)
	} else {
		result, callErr = provider.adapter.Complete(callCtx, requestID, cfg)
	}
	cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	} // reclaiming the lease will mark this uncertain
	return e.Store.Update(ctx, func(s *State) error {
		r, ok := s.Runs[id]
		if !ok || r.ProviderRequestID != requestID || r.Mode != mode || r.terminal() || r.Holds[requestID] <= 0 {
			return nil
		}
		at := e.now()
		if callErr == nil && (result.Source != mode || !validText(result.Text, 64*1024) || strings.TrimSpace(result.Text) == "" || !validText(result.ProviderID, 128) || result.ProviderID == "" || result.PromptTokens <= 0 || result.CompletionTokens <= 0 || result.CompletionTokens > 256) {
			callErr = errors.New("invalid model completion")
		}
		if callErr != nil && !errors.Is(callErr, ErrHopsRejected) {
			markModelUncertain(s, &r, at, provider.displayName)
		} else {
			receipt := UsageReceipt{OccurredAt: at}
			if callErr == nil {
				receipt.Amount, receipt.ProviderID = modelSuccessfulPoints, result.ProviderID
				if !result.OccurredAt.IsZero() && !result.OccurredAt.Before(r.ProviderDispatchedAt.Truncate(time.Second)) && !result.OccurredAt.After(at) {
					receipt.OccurredAt = result.OccurredAt
				}
				r.ProviderPromptTokens, r.ProviderCompletionTokens = result.PromptTokens, result.CompletionTokens
			}
			if err := settleUsage(s, &r, requestID, receipt, at); err != nil {
				return err
			}
			if r.StopAt.IsZero() {
				if callErr == nil {
					r.StopTarget = succeeded
					if r.ChatID == "" || canReadRun(s, r, r.Tenant, r.ProviderActor) {
						r.Result = &result.RunResult
					}
				} else {
					r.StopTarget, r.Error = failed, "The model provider rejected the request before completion"
				}
			} else if r.StopTarget == "" || r.StopTarget == failed {
				r.StopTarget = failed
				if callErr == nil {
					r.Error = "Model receipt confirmed after this run was closed to new work"
				}
			}
			finish(s, &r, at)
			delete(s.Jobs, "stop:"+id)
		}
		delete(s.Jobs, jobKey)
		s.Runs[id] = r
		return nil
	})
}

func markModelUncertain(s *State, r *Run, at time.Time, providerName string) {
	message := providerName + " outcome unknown; no automatic retry"
	if r.Status != reconciling || r.Error != message {
		s.log(r.ID, "Model dispatch has no definitive receipt. The usage hold is retained for operator reconciliation; no automatic retry.", at)
	}
	if r.StopAt.IsZero() {
		r.StopAt = at
	}
	if r.StopTarget == "" {
		r.StopTarget = failed
	}
	r.KeyHash, r.Status, r.Error, r.UpdatedAt = "", reconciling, message, at
	// No worker polling can infer charge from an ambiguous OpenAI-compatible
	// response. Retain the request ID and hold without manufacturing a receipt.
	delete(s.Jobs, "stop:"+r.ID)
}
