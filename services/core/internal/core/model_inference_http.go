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
	Purpose        modelInferenceUse
	ServiceID      string
	ModelID        string
	Revision       uint64
	Key            string
	Issued         time.Time
	Messages       []providernet.Message
	Scope          string
	ConversationID string
	Authorization  modelAuthorization
}

type modelInferenceOutput struct {
	Text                string               `json:"text"`
	Usage               *modelDispatchUsage  `json:"usage,omitempty"`
	WalletPointsCharged *int64               `json:"wallet_points_charged,omitempty"`
	Billing             *modelBillingReceipt `json:"billing,omitempty"`
}

func (a *API) modelInferenceStore() *PGStore {
	if !a.modelServiceAvailable() {
		return nil
	}
	p, ok := a.Engine.Store.(*PGStore)
	namespace := modePrivate
	if a.emailMode() {
		namespace = authModeEmailCookie
	}
	if !ok || p.namespace != namespace {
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

func readModelObject(w http.ResponseWriter, body io.ReadCloser, limit int64, fields ...string) (map[string]json.RawMessage, error) {
	// Escaped Unicode/control characters can occupy 6 JSON bytes per input
	// byte. The separate decoded text/message caps are always enforced.
	raw, err := io.ReadAll(http.MaxBytesReader(w, body, limit))
	if err != nil || !utf8.Valid(raw) {
		return nil, modelServiceInvalid()
	}
	in, ok := decodeUniqueJSONObject(raw, fields)
	if !ok {
		return nil, modelServiceInvalid()
	}
	return in, nil
}

func decodeInferenceSelection(raw json.RawMessage, input *modelInferenceInput) bool {
	ref, ok := decodeUniqueJSONObject(raw, []string{"scope", "service_id", "model_id", "revision"})
	return ok && modelRequired(ref, "scope", &input.Scope) && (input.Scope == modelScopePersonal || input.Scope == modelScopePlatform) &&
		modelRequired(ref, "service_id", &input.ServiceID) && nodeOpaque(input.ServiceID, "ms_") &&
		modelRequired(ref, "model_id", &input.ModelID) && nodeOpaque(input.ModelID, "mm_") &&
		modelRequired(ref, "revision", &input.Revision) && modelRevision(input.Revision)
}

func modelInferenceDecode(w http.ResponseWriter, body io.ReadCloser, serviceID string, test bool) (modelInferenceInput, error) {
	input := modelInferenceInput{Scope: modelScopePersonal}
	fields := []string{"purpose", "model_service", "consent", "idempotency_key", "messages", "conversation_id", "authorization"}
	if test {
		fields = []string{"model_id", "revision", "consent", "idempotency_key", "text"}
	}
	in, err := readModelObject(w, body, 384*1024, fields...)
	if err != nil {
		return input, err
	}
	var consent bool
	if in["consent"] != nil && (!modelRequired(in, "consent", &consent) || !consent) {
		return input, modelConsentRequired()
	}
	if !modelRequired(in, "idempotency_key", &input.Key) {
		return input, modelServiceInvalid()
	}
	var ok bool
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
		if !decodeInferenceSelection(in["model_service"], &input) || !modelRequired(in, "purpose", &input.Purpose) {
			return input, modelServiceInvalid()
		}
		switch input.Purpose {
		case modelInferenceChat, modelInferenceCopy, modelInferenceLiveText:
		default:
			return input, modelServiceInvalid()
		}
		if in["conversation_id"] != nil && (!modelRequired(in, "conversation_id", &input.ConversationID) || !modelConversationID(input.ConversationID)) {
			return input, modelServiceInvalid()
		}
		if input.Scope == modelScopePlatform || in["authorization"] != nil {
			auth, ok := decodeUniqueJSONObject(in["authorization"], []string{"id", "price_version", "max_charge_minor"})
			if !ok || !modelRequired(auth, "id", &input.Authorization.ID) || !nodeOpaque(input.Authorization.ID, "ma_") ||
				input.ConversationID == "" || !decodeAuthorizationBudget(auth, input.Scope, &input.Authorization) {
				return input, modelAuthorizationRequired()
			}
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
	if !consent && (input.Scope == modelScopePlatform || input.Authorization.ID == "") {
		return input, modelConsentRequired()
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
	var actor ModelServiceScope
	var credential string
	maxOutput := modelShortOutputTokens
	platform := input.Scope == modelScopePlatform
	fingerprintData, _ := json.Marshal([]any{"model-request", input.Scope, input.Purpose, input.ServiceID, input.ModelID,
		input.Revision, input.ConversationID, input.Authorization.Version, input.Authorization.MaxCharge, input.Messages})
	fingerprint := a.ModelServices.cipher.dispatchFingerprint(fingerprintData)
	// A commit that fails or is ambiguous is never eligible to send. Only
	// the caller that freshly inserted and observed successful commit can send.
	ctx, stop := context.WithTimeout(c.Request.Context(), 3*time.Second)
	err := p.modelDispatchTx(ctx, true, func(tx pgx.Tx, s *State) error {
		var err error
		actor, err = a.modelServiceScope(c, s, modelScopePersonal)
		if err != nil {
			return err
		}
		at := a.Engine.now().UTC().Truncate(time.Microsecond)
		if err := p.modelDispatchAvailable(ctx, tx, actor, input.Key, input.Issued, at, fingerprint); err != nil {
			return err
		}
		sel, err := modelSelection(input, actor, a)
		if err != nil {
			return err
		}
		var rec ModelServiceRecord
		plan, rec, err = readModelInferencePlan(s, sel, input.Purpose)
		if err != nil {
			return err
		}
		if err := a.ModelServices.checkProviderOrigin(plan.Target); err != nil {
			return err
		}
		if input.Authorization.ID != "" {
			var valid bool
			err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM core_model_authorizations
				WHERE namespace=$1 AND id_digest=$2 AND session_digest=$3 AND selection_digest=$4 AND expires_at>$5)`,
				p.namespace, digest(input.Authorization.ID), digest(a.sessionToken(c.Request)),
				a.modelAuthorizationSelection(input), at).Scan(&valid)
			if err != nil {
				return err
			}
			if !valid {
				return modelAuthorizationRequired()
			}
		}
		credential, err = a.ModelServices.cipher.Open(sel.Scope, rec.ID, plan.Target, rec.Credential)
		if err != nil || !modelAPIKey(credential) {
			return problem(503, "model_credential_unavailable", "Provider credential unavailable")
		}
		if input.Purpose == modelInferenceChat && modelPlatformPreset(plan.Target.ProviderKind) {
			maxOutput = modelChatOutputTokens
		}
		if !platform {
			return p.createModelDispatch(ctx, tx, actor, plan, input.Key, input.Issued, at, fingerprint, nil)
		}
		if !modelPlatformPreset(plan.Target.ProviderKind) {
			return platformUnavailable()
		}
		price, err := a.platformPriceForPlan(ctx, p, tx, plan, input.Authorization.Version)
		if err != nil {
			return err
		}
		maxOutput, err = billedModelOutputCap(input, price.Pricing, maxOutput)
		if err != nil {
			return err
		}
		hold := modelBillingHold{price, input.Authorization.MaxCharge, at.Add(modelDispatchPending + a.ModelServices.reviewTTL)}
		return p.reserveModelBilling(ctx, tx, actor, plan, input, at, fingerprint, hold)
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
	notSent := providerCtx.Err() != nil
	if !notSent {
		raw, err = a.ModelServices.inference.Chat(providerCtx, providernet.Endpoint{Preset: plan.Target.ProviderKind, BaseURL: plan.Target.BaseURL, APIKey: credential}, providernet.ChatRequest{
			Model: plan.RemoteModel, Messages: input.Messages, MaxOutputTokens: maxOutput, PlatformBilling: platform,
		})
	}
	definitelyFailed := notSent || providerRejectedBeforeExecution(err)
	confirmed := err == nil && providerCtx.Err() == nil && validText(raw.Text, modelChatReplyBytes) && strings.TrimSpace(raw.Text) != "" && !strings.Contains(raw.Text, credential)
	cancel()
	credential = ""
	var usage *modelDispatchUsage
	// A decoded provider receipt is independent of the browser and its reply.
	// The paid cap applies to all reported output, including Gemini thoughts.
	if err == nil && (platform || confirmed) {
		usage = checkedModelDispatchUsage(raw.Usage)
		if usage != nil && (platform || plan.Target.ProviderKind != "gemini") && usage.OutputTokens > maxOutput {
			usage = nil
		}
	}

	// Best-effort terminal write is independent of a disconnected browser;
	// if it fails, the durable admitted row still fences forever (expired keys
	// fail admission even if pruned), and ages into a read-only unknown status.
	finishCtx, stopFinish := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
	defer stopFinish()
	var stored, publish bool
	var billing *modelBillingReceipt
	err = p.modelDispatchTx(finishCtx, true, func(tx pgx.Tx, s *State) error {
		scope, err := a.modelServiceScope(c, s, modelScopePersonal)
		if err == nil && scope == actor {
			if platform {
				publish = true
			} else {
				current, _, checkErr := readModelInferencePlan(s, plan.Selection, plan.Use)
				publish = checkErr == nil && current == plan
			}
		}
		// The original validated admission scopes bookkeeping even if the
		// caller revoked its session in the meantime. No output text is saved.
		if platform {
			billing, err = p.finishModelBilling(finishCtx, tx, actor, input.Key, a.Engine.now(), usage, definitelyFailed)
			stored = billing != nil
		} else {
			stored, err = p.finishModelDispatch(finishCtx, tx, actor, input.Key, a.Engine.now(), confirmed, usage)
		}
		return err
	})
	if platform && err == nil && stored && billing.Status == "released" {
		return out, problem(502, "model_connection_failed", "The provider rejected the request before execution")
	}
	if !confirmed || err != nil || !stored || !publish || c.Request.Context().Err() != nil {
		return out, modelInferenceUnknown()
	}
	if platform {
		if billing.Status != "settled" {
			return out, modelInferenceUnknown()
		}
		return modelInferenceOutput{Text: raw.Text, Usage: usage, Billing: billing}, nil
	}
	return modelInferenceOutput{Text: raw.Text, Usage: usage, WalletPointsCharged: new(int64)}, nil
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
