package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"aetherhub/core/internal/providernet"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

type modelInferenceInput struct {
	Purpose   modelInferenceUse
	ServiceID string
	ModelID   string
	Revision  uint64
	Key       string
	Issued    time.Time
	Messages  []providernet.Message
}

type modelInferenceOutput struct {
	Text                string              `json:"text"`
	Usage               *modelDispatchUsage `json:"usage,omitempty"`
	WalletPointsCharged int64               `json:"wallet_points_charged"`
}

func (a *API) modelInferenceStore() *PGStore {
	if !a.modelServiceAvailable() {
		return nil
	}
	p, ok := a.Engine.Store.(*PGStore)
	if !ok || p.namespace != "private" {
		return nil
	}
	return p
}

func (a *API) modelInferenceAvailable() bool {
	return a.modelInferenceStore() != nil && a.ModelServices.inference != nil
}

func modelInferenceUnavailable() error {
	return problem(503, "model_inference_unavailable", "Provider inference is not enabled")
}

func modelInferenceUnknown() error {
	return problem(502, "model_inference_outcome_unknown", "The provider outcome is unknown; check the attempt without resending")
}

func modelInferenceSafeError(err error) error {
	var userError *apiError
	if err == nil || errors.As(err, &userError) {
		return err
	}
	// A driver/transaction error can include SQL or connection diagnostics.
	// Do not pass it to the generic error logger or the browser.
	return problem(503, "model_dispatch_storage_unavailable", "Provider attempt storage is temporarily unavailable")
}

func modelInferenceDecode(w http.ResponseWriter, body io.ReadCloser, serviceID string, test bool) (modelInferenceInput, error) {
	var input modelInferenceInput
	// Escaped Unicode/control characters can occupy 6 JSON bytes per input
	// byte. The separate decoded text/message caps are always enforced.
	raw, err := io.ReadAll(http.MaxBytesReader(w, body, 80*1024))
	if err != nil || !utf8.Valid(raw) {
		return input, modelServiceInvalid()
	}
	fields := []string{"purpose", "model_service", "consent", "idempotency_key", "messages"}
	if test {
		fields = []string{"model_id", "revision", "consent", "idempotency_key", "text"}
	}
	in, ok := decodeUniqueJSONObject(raw, fields)
	if !ok {
		return input, modelServiceInvalid()
	}
	var consent bool
	if !modelField(in, "consent", &consent) || !consent {
		return input, problem(400, "model_consent_required", "Explicit consent to send text and accept possible provider fees is required")
	}
	if !modelField(in, "idempotency_key", &input.Key) {
		return input, modelServiceInvalid()
	}
	input.Issued, ok = modelDispatchKeyTime(input.Key)
	if !ok {
		return input, problem(400, "invalid_model_dispatch_key", "Inference attempt identifier is expired or invalid")
	}
	if test {
		var text string
		if !modelField(in, "model_id", &input.ModelID) || !modelField(in, "revision", &input.Revision) || !modelField(in, "text", &text) {
			return input, modelServiceInvalid()
		}
		input.Purpose, input.ServiceID = modelInferenceTest, serviceID
		input.Messages = []providernet.Message{{Role: "user", Content: text}}
	} else {
		var scope string
		ref, ok := decodeUniqueJSONObject(in["model_service"], []string{"scope", "service_id", "model_id", "revision"})
		if !ok || !modelField(ref, "scope", &scope) || scope != modelScopePersonal || !modelField(ref, "service_id", &input.ServiceID) || !modelField(ref, "model_id", &input.ModelID) || !modelField(ref, "revision", &input.Revision) || !modelField(in, "purpose", &input.Purpose) {
			return input, modelServiceInvalid()
		}
		switch input.Purpose {
		case modelInferenceChat, modelInferenceCopy, modelInferenceLiveText:
		default:
			return input, modelServiceInvalid()
		}
		var records []json.RawMessage
		if err := json.Unmarshal(in["messages"], &records); err != nil || len(records) < 1 || len(records) > 9 {
			return input, modelServiceInvalid()
		}
		for _, raw := range records {
			m, ok := decodeUniqueJSONObject(raw, []string{"role", "content"})
			var turn providernet.Message
			if !ok || !modelField(m, "role", &turn.Role) || !modelField(m, "content", &turn.Content) {
				return input, modelServiceInvalid()
			}
			input.Messages = append(input.Messages, turn)
		}
	}
	if !nodeOpaque(input.ServiceID, "ms_") || !nodeOpaque(input.ModelID, "mm_") || !modelRevision(input.Revision) {
		return input, modelServiceInvalid()
	}
	input.Messages, ok = modelInferenceMessages(input.Purpose, input.Messages)
	if !ok {
		return input, modelServiceInvalid()
	}
	return input, nil
}

func (a *API) modelInferenceSubmit(c *gin.Context, serviceID string, test bool) {
	c.Header("Cache-Control", "no-store")
	p := a.modelInferenceStore()
	if p == nil || a.ModelServices.inference == nil {
		respondError(c, modelInferenceUnavailable())
		return
	}
	input, err := modelInferenceDecode(c.Writer, c.Request.Body, serviceID, test)
	if err != nil {
		respondError(c, err)
		return
	}
	out, err := a.runModelInference(c, p, input)
	jsonOutput(c, 200, out, modelInferenceSafeError(err))
}

func (a *API) runModelInference(c *gin.Context, p *PGStore, input modelInferenceInput) (modelInferenceOutput, error) {
	var out modelInferenceOutput
	var plan modelInferencePlan
	var credential string
	// A commit that fails or is ambiguous is never eligible to send. Only
	// the caller that freshly inserted and observed successful commit can send.
	ctx, stop := context.WithTimeout(c.Request.Context(), 3*time.Second)
	err := p.modelDispatchTx(ctx, true, func(tx pgx.Tx, s *State) error {
		scope, err := a.modelServiceScope(c, s, modelScopePersonal)
		if err != nil {
			return err
		}
		sel := modelInferenceSelection{Scope: scope, ServiceID: input.ServiceID, ModelID: input.ModelID, ReviewedRevision: input.Revision}
		var rec ModelServiceRecord
		plan, rec, err = readModelInferencePlan(s, sel, input.Purpose)
		if err != nil {
			return err
		}
		if err := a.ModelServices.checkProviderOrigin(plan.Target); err != nil {
			return err
		}
		credential, err = a.ModelServices.cipher.Open(scope, rec.ID, plan.Target, rec.Credential)
		if err != nil || !modelAPIKey(credential) {
			return problem(503, "model_credential_unavailable", "Provider credential unavailable")
		}
		return p.insertModelDispatch(ctx, tx, plan, input.Key, input.Issued, a.Engine.now())
	})
	stop()
	if err != nil {
		return out, err
	}

	// No network in the transaction, no fallback, retry, or usage of a default.
	// A request already admitted at the serialization point can finish while
	// a signout/config change occurs but its answer may then not be published.
	providerCtx, cancel := context.WithTimeout(c.Request.Context(), modelDispatchTimeout)
	var raw providernet.ChatResponse
	if providerCtx.Err() == nil {
		raw, err = a.ModelServices.inference.Chat(providerCtx, providernet.Endpoint{Preset: plan.Target.ProviderKind, BaseURL: plan.Target.BaseURL, APIKey: credential}, providernet.ChatRequest{Model: plan.RemoteModel, Messages: input.Messages, MaxOutputTokens: 600})
	}
	confirmed := err == nil && providerCtx.Err() == nil && validText(raw.Text, 8000) && strings.TrimSpace(raw.Text) != "" && !strings.Contains(raw.Text, credential)
	cancel()
	credential = ""
	var usage *modelDispatchUsage
	if confirmed {
		usage = checkedModelDispatchUsage(raw.Usage)
	}

	// Best-effort terminal write is independent of a disconnected browser;
	// if it fails, the durable admitted row still fences forever (expired keys
	// fail admission even if pruned), and ages into a read-only unknown status.
	finishCtx, stopFinish := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
	defer stopFinish()
	var stored, publish bool
	err = p.modelDispatchTx(finishCtx, true, func(tx pgx.Tx, s *State) error {
		scope, err := a.modelServiceScope(c, s, modelScopePersonal)
		if err == nil && scope == plan.Selection.Scope {
			current, _, checkErr := readModelInferencePlan(s, plan.Selection, plan.Use)
			publish = checkErr == nil && current == plan
		}
		// The original validated admission scopes bookkeeping even if the
		// caller revoked its session in the meantime. No output text is saved.
		stored, err = p.finishModelDispatch(finishCtx, tx, plan.Selection.Scope, input.Key, a.Engine.now(), confirmed, usage)
		return err
	})
	if !confirmed || err != nil || !stored || !publish || c.Request.Context().Err() != nil {
		return out, modelInferenceUnknown()
	}
	return modelInferenceOutput{Text: raw.Text, Usage: usage}, nil
}

func (a *API) modelInferenceStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	p := a.modelInferenceStore()
	if p == nil {
		respondError(c, modelInferenceUnavailable())
		return
	}
	key := c.Param("key")
	if _, ok := modelDispatchKeyTime(key); !ok {
		respondError(c, missing())
		return
	}
	var out modelDispatchStatus
	ctx := c.Request.Context()
	err := p.modelDispatchTx(ctx, false, func(tx pgx.Tx, s *State) error {
		scope, err := a.modelServiceScope(c, s, modelScopePersonal)
		if err != nil {
			return err
		}
		out, err = p.getModelDispatchStatus(ctx, tx, scope, key, a.Engine.now())
		return err
	})
	jsonOutput(c, 200, out, modelInferenceSafeError(err))
}

func (a *API) modelInferenceUsage(c *gin.Context, kind string) {
	c.Header("Cache-Control", "no-store")
	ctx := c.Request.Context()
	items := []modelDispatchHistoryItem{}
	var err error
	if p := a.modelInferenceStore(); p != nil && kind == modelScopePersonal {
		err = p.modelDispatchTx(ctx, false, func(tx pgx.Tx, s *State) error {
			rec, err := a.modelServiceRecord(c, s, kind)
			if err != nil {
				return err
			}
			items, err = p.getModelDispatchUsage(ctx, tx, rec.Scope, rec.ID, a.Engine.now())
			return err
		})
	} else {
		err = a.Engine.Store.Read(ctx, func(s *State) error { _, err := a.modelServiceRecord(c, s, kind); return err })
	}
	jsonOutput(c, 200, gin.H{"items": items}, modelInferenceSafeError(err))
}
