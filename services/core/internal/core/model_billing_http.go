package core

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"aetherhub/core/internal/providernet"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const (
	maxModelPriceMinor    = 10_000_000
	maxModelDailyBudget   = 1_000_000_000
	maxModelDailyCalls    = 10_000
	modelAuthorizationTTL = 30 * time.Minute
)

type modelPricing struct {
	Version int64  `json:"price_version"`
	Unit    string `json:"unit"`
	Input   int64  `json:"input_minor_per_1k"`
	Output  int64  `json:"output_minor_per_1k"`
}

type modelBillingQuota struct {
	DailyCalls  int64 `json:"daily_request_limit"`
	DailyBudget int64 `json:"daily_budget_minor"`
}

type modelPriceView struct {
	Pricing modelPricing      `json:"pricing"`
	Quota   modelBillingQuota `json:"quota"`
}

type modelCatalogItem struct {
	Scope        string `json:"scope"`
	ServiceID    string `json:"service_id"`
	ModelID      string `json:"model_id"`
	Revision     uint64 `json:"revision"`
	ProviderKind string `json:"provider_kind"`
	Name         string `json:"name"`
	modelPriceView
}

func platformReviewTTL(value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	ttl, err := time.ParseDuration(value)
	if err != nil || ttl < time.Minute || ttl > 7*24*time.Hour {
		return 0, errors.New("CORE_PLATFORM_MODEL_REVIEW_TTL must be a duration from 1m to 168h")
	}
	return ttl, nil
}

func (a *API) platformInferenceAvailable() bool {
	return a.modelInferenceAvailable() && a.ModelServices.platformBilling &&
		a.ModelServices.platformOwner != "" && a.ModelServices.reviewTTL > 0
}

func platformUnavailable() error {
	return problem(503, "platform_model_unavailable", "The selected platform model is unavailable")
}

func modelPriceConflict() error {
	return problem(409, "model_price_version_conflict", "Reload the platform catalog and review the current price")
}

func (a *API) platformRegistryScope() (ModelServiceScope, bool) {
	if a.ModelServices == nil || a.PrivateAccounts == nil {
		return ModelServiceScope{}, false
	}
	owner, ok := a.PrivateAccounts.users[a.ModelServices.platformOwner]
	return ModelServiceScope{Kind: modelScopePlatform, OwnerID: owner.Username, TenantID: owner.Tenant}, ok
}

func (p *PGStore) currentModelPrice(ctx context.Context, tx pgx.Tx, serviceID, modelID string) (modelPriceView, ModelServiceCredentialTarget, string, error) {
	price := modelPriceView{Pricing: modelPricing{Unit: minorUnit}}
	var target ModelServiceCredentialTarget
	var remote string
	err := tx.QueryRow(ctx, `SELECT price_version,provider_kind,remote_model,input_minor,output_minor,daily_requests,daily_budget
		FROM core_model_prices WHERE namespace=$1 AND service_id=$2 AND model_id=$3 ORDER BY price_version DESC LIMIT 1`,
		p.namespace, serviceID, modelID).Scan(&price.Pricing.Version, &target.ProviderKind, &remote,
		&price.Pricing.Input, &price.Pricing.Output, &price.Quota.DailyCalls, &price.Quota.DailyBudget)
	return price, target, remote, err
}

func (a *API) platformPriceForPlan(ctx context.Context, p *PGStore, tx pgx.Tx, plan modelInferencePlan, version int64) (modelPriceView, error) {
	if plan.Target.ProviderKind == "gemini" && !providernet.GeminiPlatformOutputBound(plan.RemoteModel) &&
		(a.ModelServices.fixtureGeminiModel == "" || plan.RemoteModel != a.ModelServices.fixtureGeminiModel) {
		return modelPriceView{}, platformUnavailable()
	}
	price, target, remote, err := p.currentModelPrice(ctx, tx, plan.Selection.ServiceID, plan.Selection.ModelID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (target.ProviderKind != plan.Target.ProviderKind || remote != plan.RemoteModel)) {
		return price, platformUnavailable()
	}
	if err == nil && version != 0 && price.Pricing.Version != version {
		return price, modelPriceConflict()
	}
	return price, err
}

func modelPlatformPreset(kind string) bool {
	switch kind {
	case "openai", "gemini", "hops":
		return true
	default:
		return false
	}
}

func (a *API) platformModelCatalog(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	items := []modelCatalogItem{}
	if !a.platformInferenceAvailable() {
		c.JSON(200, gin.H{"available": false, "items": items})
		return
	}
	p, ctx := a.modelInferenceStore(), c.Request.Context()
	err := p.modelDispatchTx(ctx, false, func(tx pgx.Tx, s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		scope, ok := a.platformRegistryScope()
		if !ok {
			return nil
		}
		for _, rec := range s.ModelServices {
			if rec.Scope != scope || !modelPlatformPreset(rec.ProviderKind) || a.ModelServices.checkProviderOrigin(rec.CredentialTarget()) != nil {
				continue
			}
			for id, model := range rec.Models {
				selection := modelInferenceSelection{Scope: scope, ServiceID: rec.ID, ModelID: id, ReviewedRevision: rec.Revision}
				plan, _, err := readModelInferencePlan(s, selection, modelInferenceChat)
				if err != nil {
					continue
				}
				price, err := a.platformPriceForPlan(ctx, p, tx, plan, 0)
				if err != nil {
					var apiErr *apiError
					if errors.As(err, &apiErr) {
						continue
					}
					return err
				}
				items = append(items, modelCatalogItem{scope.Kind, rec.ID, id, rec.Revision, rec.ProviderKind, model.Name, price})
			}
		}
		return nil
	})
	sort.Slice(items, func(i, j int) bool {
		if items[i].ServiceID != items[j].ServiceID {
			return items[i].ServiceID < items[j].ServiceID
		}
		return items[i].ModelID < items[j].ModelID
	})
	jsonOutput(c, 200, gin.H{"available": len(items) > 0, "items": items}, modelInferenceSafeError(err))
}

func (a *API) platformModelPrice(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	p, ctx := a.modelInferenceStore(), c.Request.Context()
	if p == nil {
		respondError(c, missing())
		return
	}
	var revision uint64
	price := modelPriceView{Pricing: modelPricing{Unit: minorUnit}}
	err := p.modelDispatchTx(ctx, true, func(tx pgx.Tx, s *State) error {
		rec, err := a.modelServiceRecord(c, s, modelScopePlatform)
		if err != nil {
			return err
		}
		id := c.Param("model_id")
		model, ok := rec.Models[id]
		if !ok {
			return missing()
		}
		body, err := readModelObject(c.Writer, c.Request.Body, 8192,
			"revision", "input_minor_per_1k", "output_minor_per_1k", "daily_request_limit", "daily_budget_minor")
		if err != nil || !modelRequired(body, "revision", &revision) || !modelRevision(revision) {
			return modelServiceInvalid()
		}
		if revision != rec.Revision || rec.Revision >= maxModelRevision {
			return modelRevisionConflict()
		}
		if !modelPlatformPreset(rec.ProviderKind) || !modelRequired(body, "input_minor_per_1k", &price.Pricing.Input) ||
			!modelRequired(body, "output_minor_per_1k", &price.Pricing.Output) || price.Pricing.Input < 0 ||
			price.Pricing.Output < 0 || price.Pricing.Input > maxModelPriceMinor || price.Pricing.Output > maxModelPriceMinor ||
			price.Pricing.Input+price.Pricing.Output == 0 {
			return problem(400, "invalid_model_price", "Set bounded per-thousand-token prices with at least one positive rate")
		}
		if !modelRequired(body, "daily_request_limit", &price.Quota.DailyCalls) || !modelRequired(body, "daily_budget_minor", &price.Quota.DailyBudget) ||
			price.Quota.DailyCalls < 1 || price.Quota.DailyCalls > maxModelDailyCalls ||
			price.Quota.DailyBudget < 1 || price.Quota.DailyBudget > maxModelDailyBudget {
			return problem(400, "invalid_model_quota", "Set positive daily request and budget limits")
		}
		prior, _, _, err := p.currentModelPrice(ctx, tx, rec.ID, id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		price.Pricing.Version = prior.Pricing.Version + 1
		if _, err := tx.Exec(ctx, `INSERT INTO core_model_prices
			(namespace,service_id,model_id,price_version,provider_kind,remote_model,input_minor,output_minor,daily_requests,daily_budget)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, p.namespace, rec.ID, id, price.Pricing.Version,
			rec.ProviderKind, model.Model, price.Pricing.Input, price.Pricing.Output, price.Quota.DailyCalls, price.Quota.DailyBudget); err != nil {
			return err
		}
		revision++
		_, err = tx.Exec(ctx, `UPDATE core_model_services SET revision=$3 WHERE namespace=$1 AND id=$2`, p.namespace, rec.ID, int64(revision))
		return err
	})
	jsonOutput(c, 200, gin.H{"revision": revision, "pricing": price.Pricing, "quota": price.Quota}, modelInferenceSafeError(err))
}

type modelAuthorization struct {
	ID        string `json:"id,omitempty"`
	Version   int64  `json:"price_version"`
	MaxCharge int64  `json:"max_charge_minor"`
}

func modelAuthorizationRequired() error {
	return problem(403, "model_authorization_required", "Review and authorize this conversation model and budget")
}

func modelConsentRequired() error {
	return problem(400, "model_consent_required", "Explicit consent to send text and accept possible provider fees is required")
}

func modelRequired(in map[string]json.RawMessage, field string, out any) bool {
	raw := in[field]
	return len(raw) != 0 && string(raw) != "null" && json.Unmarshal(raw, out) == nil
}

func modelConversationID(id string) bool {
	if len(id) < 1 || len(id) > 128 {
		return false
	}
	for _, b := range []byte(id) {
		if b < '!' || b > '~' {
			return false
		}
	}
	return true
}

func modelSelection(input modelInferenceInput, actor ModelServiceScope, a *API) (modelInferenceSelection, error) {
	scope := actor
	if input.Scope == modelScopePlatform {
		var ok bool
		if scope, ok = a.platformRegistryScope(); !ok || !a.platformInferenceAvailable() {
			return modelInferenceSelection{}, platformUnavailable()
		}
	}
	return modelInferenceSelection{Scope: scope, ServiceID: input.ServiceID, ModelID: input.ModelID, ReviewedRevision: input.Revision}, nil
}

func (a *API) modelAuthorizationSelection(input modelInferenceInput) string {
	payload, _ := json.Marshal([]any{"model-authorization", input.ConversationID, input.Scope,
		input.ServiceID, input.ModelID, input.Revision, input.Authorization.Version, input.Authorization.MaxCharge})
	return a.ModelServices.cipher.dispatchFingerprint(payload)
}

func (a *API) modelInferenceAuthorize(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !a.modelInferenceAvailable() {
		respondError(c, modelInferenceUnavailable())
		return
	}
	body, err := readModelObject(c.Writer, c.Request.Body, 8192, "conversation_id", "model_service", "consent", "price_version", "max_charge_minor")
	var input modelInferenceInput
	var consent bool
	if err != nil || !decodeInferenceSelection(body["model_service"], &input) ||
		!modelRequired(body, "conversation_id", &input.ConversationID) || !modelConversationID(input.ConversationID) {
		respondError(c, modelServiceInvalid())
		return
	}
	if !modelRequired(body, "consent", &consent) || !consent {
		respondError(c, modelConsentRequired())
		return
	}
	if !decodeAuthorizationBudget(body, input.Scope, &input.Authorization) {
		respondError(c, modelAuthorizationRequired())
		return
	}
	p := a.modelInferenceStore()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	id, err := newID("ma_")
	if err != nil {
		respondError(c, modelInferenceSafeError(err))
		return
	}
	var expires time.Time
	err = p.modelDispatchTx(ctx, true, func(tx pgx.Tx, s *State) error {
		actor, err := a.modelServiceScope(c, s, modelScopePersonal)
		if err != nil {
			return err
		}
		selection, err := modelSelection(input, actor, a)
		if err != nil {
			return err
		}
		plan, _, err := readModelInferencePlan(s, selection, modelInferenceChat)
		if err != nil {
			return err
		}
		if err := a.ModelServices.checkProviderOrigin(plan.Target); err != nil {
			return err
		}
		if input.Scope == modelScopePlatform {
			if !modelPlatformPreset(plan.Target.ProviderKind) {
				return platformUnavailable()
			}
			if _, err := a.platformPriceForPlan(ctx, p, tx, plan, input.Authorization.Version); err != nil {
				return err
			}
		}
		session := digest(a.sessionToken(c.Request))
		at := a.Engine.now()
		expires = at.Add(modelAuthorizationTTL)
		if end := s.Sessions[session].Expires; end.Before(expires) {
			expires = end
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM core_model_authorizations
			WHERE namespace=$1 AND session_digest=$2 AND expires_at>$3`, p.namespace, session, at).Scan(&active); err != nil {
			return err
		}
		if active >= 64 {
			return problem(429, "model_dispatch_limited", "Too many active model authorizations")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM core_model_authorizations WHERE ctid IN (
			SELECT ctid FROM core_model_authorizations WHERE namespace=$1 AND expires_at <= $2 LIMIT 128)`, p.namespace, at); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO core_model_authorizations(namespace,id_digest,session_digest,selection_digest,expires_at)
			VALUES ($1,$2,$3,$4,$5)`, p.namespace, digest(id), session, a.modelAuthorizationSelection(input), expires)
		return err
	})
	jsonOutput(c, 201, gin.H{"id": id, "expires_at": expires}, modelInferenceSafeError(err))
}

func decodeAuthorizationBudget(in map[string]json.RawMessage, scope string, auth *modelAuthorization) bool {
	if !modelRequired(in, "max_charge_minor", &auth.MaxCharge) {
		return false
	}
	if scope == modelScopePersonal {
		return len(in["price_version"]) == 0 && auth.MaxCharge == 0
	}
	return modelRequired(in, "price_version", &auth.Version) && auth.Version > 0 &&
		auth.Version <= maxModelRevision && auth.MaxCharge > 0 && auth.MaxCharge <= maxModelDailyBudget
}
