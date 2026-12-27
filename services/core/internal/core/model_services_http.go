package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"aetherhub/core/internal/providernet"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const (
	modelScopePersonal       = "personal"
	modelScopePlatform       = "platform"
	maxModelServices         = 1024
	maxModelServicesPerScope = 12
	maxModelsPerService      = 32
	maxModelRevision         = (1 << 53) - 1 // exact in browsers and stores
	modelSystemHTTPS         = "system-https-v1"
	modelPublicIngressIP     = "43.142.18.248" // deployment policy must deny this sensitive platform address
)

type modelServiceNetwork interface {
	Check(context.Context, providernet.Endpoint) (providernet.Connection, error)
}

type modelServiceOutbound interface {
	modelServiceNetwork
	modelInferenceNetwork
}

type modelServicesConfig struct {
	cipher             *ModelServiceCipher
	platformOwner      string
	egress             *providernet.EgressPolicy
	network            modelServiceNetwork   // nil is sealed; metadata only
	inference          modelInferenceNetwork // independently default-off personal BYOK
	platformBilling    bool
	reviewTTL          time.Duration
	acceptKey          func(string) bool // optional additional restriction for the isolated fixture
	fixtureGeminiModel string            // set only by the isolated in-process fixture
}

func loadModelServicesConfig(accounts *accountSet, public bool) (*modelServicesConfig, error) {
	enabled := os.Getenv("CORE_MODEL_SERVICES_ENABLED")
	transport := os.Getenv("CORE_MODEL_SERVICES_TRANSPORT_ENABLED")
	inference := os.Getenv("CORE_MODEL_SERVICES_INFERENCE_ENABLED")
	platform := os.Getenv("CORE_PLATFORM_MODEL_BILLING_ENABLED")
	for _, flag := range []string{enabled, transport, inference, platform} {
		if flag != "" && flag != "0" && flag != "1" {
			return nil, errors.New("model service flags must be 0 or 1")
		}
	}
	activeOutbound := transport == "1" || inference == "1"
	mode := os.Getenv("CORE_MODEL_SERVICES_TRANSPORT_MODE")
	reviewTTL, err := platformReviewTTL(os.Getenv("CORE_PLATFORM_MODEL_REVIEW_TTL"))
	if err != nil {
		return nil, err
	}
	if platform == "1" && (enabled != "1" || inference != "1" || reviewTTL == 0 || mode != "") {
		return nil, errors.New("platform billing requires registry inference, approved relay transport and an explicit review TTL")
	}
	if mode != "" && (mode != modelSystemHTTPS || !activeOutbound) {
		return nil, errors.New("invalid model service transport mode")
	}
	if enabled != "1" && activeOutbound {
		return nil, errors.New("model service outbound access requires the registry")
	}
	version, approved, denied := os.Getenv("CORE_MODEL_SERVICES_EGRESS_POLICY"), os.Getenv("CORE_MODEL_SERVICES_APPROVED_PRESETS"), os.Getenv("CORE_MODEL_SERVICES_DENIED_CIDRS")
	var egress *providernet.EgressPolicy
	if activeOutbound || version != "" || approved != "" || denied != "" {
		var err error
		egress, err = providernet.ParseEgressPolicy(version, approved, denied)
		if err != nil {
			return nil, err
		}
	}
	if enabled != "1" {
		return nil, nil
	}
	if accounts == nil || !public {
		return nil, errors.New("model services require verified public accounts")
	}
	owner := os.Getenv("CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME")
	if platform == "1" && owner == "" {
		return nil, errors.New("platform billing requires a file-provisioned registry administrator")
	}
	if mode == modelSystemHTTPS {
		if owner != "" {
			return nil, errors.New("system HTTPS is limited to personal model services")
		}
		for _, env := range os.Environ() {
			name, value, _ := strings.Cut(env, "=")
			if strings.HasPrefix(name, "CORE_MODEL_RELAY_") && value != "" {
				return nil, errors.New("system HTTPS cannot be combined with model relay settings")
			}
		}
	}
	if owner != "" {
		if _, ok := accounts.users[owner]; !ok {
			return nil, errors.New("platform model service owner must be a file account")
		}
	}
	cipher, err := LoadModelServiceCipher(os.Getenv("CORE_MODEL_SERVICE_MASTER_KEY_FILE"))
	if err != nil {
		return nil, err
	}
	cfg := &modelServicesConfig{cipher: cipher, platformOwner: owner, egress: egress, platformBilling: platform == "1", reviewTTL: reviewTTL}
	if activeOutbound {
		var client modelServiceOutbound
		var err error
		if mode == modelSystemHTTPS {
			client, err = providernet.NewApprovedSystemHTTPS(egress, netip.MustParseAddr(modelPublicIngressIP))
		} else {
			client, err = providernet.LoadCoreModelRelay(egress)
		}
		if err != nil {
			return nil, err
		}
		if transport == "1" {
			cfg.network = client
		}
		if inference == "1" {
			cfg.inference = client
		}
	}
	return cfg, nil
}

func validateStoredModelCredentials(ctx context.Context, store Store, cipher *ModelServiceCipher) error {
	return store.Read(ctx, func(s *State) error {
		for _, rec := range s.ModelServices {
			if _, err := cipher.Open(rec.Scope, rec.ID, rec.CredentialTarget(), rec.Credential); err != nil {
				return err
			}
		}
		return nil
	})
}

type modelServiceProjection struct {
	ID                   string            `json:"id"`
	Name                 string            `json:"name"`
	ProviderKind         string            `json:"provider_kind"`
	BaseURL              string            `json:"base_url"`
	Scope                string            `json:"scope"`
	CredentialConfigured bool              `json:"credential_configured"`
	Revision             uint64            `json:"revision"`
	Models               []modelProjection `json:"models"`
	Enabled              bool              `json:"enabled"`
}

type modelProjection struct {
	ID      string             `json:"id"`
	Model   string             `json:"model"`
	Name    string             `json:"name"`
	Enabled bool               `json:"enabled"`
	Pricing *modelPricing      `json:"pricing,omitempty"`
	Quota   *modelBillingQuota `json:"quota,omitempty"`
}

type modelServiceReference struct {
	ServiceID string `json:"service_id"`
	ModelID   string `json:"model_id"`
}

type modelServiceChoice struct {
	Scope string `json:"scope"`
	modelServiceReference
}

func modelServicePublic(rec ModelServiceRecord) modelServiceProjection {
	out := modelServiceProjection{ID: rec.ID, Name: rec.Name, ProviderKind: rec.ProviderKind, BaseURL: rec.BaseURL, Scope: rec.Scope.Kind, CredentialConfigured: rec.Credential.Configured(), Revision: rec.Revision, Models: []modelProjection{}, Enabled: rec.Enabled}
	for _, m := range rec.Models {
		out.Models = append(out.Models, modelProjection{ID: m.ID, Model: m.Model, Name: m.Name, Enabled: m.Enabled})
	}
	sort.Slice(out.Models, func(i, j int) bool { return out.Models[i].ID < out.Models[j].ID })
	return out
}

func (a *API) mountModelServices(secured *gin.RouterGroup) {
	secured.POST("/model-inference", a.modelServiceBrowserOnly, func(c *gin.Context) { a.modelInferenceSubmit(c, "", false) })
	secured.POST("/model-inference/authorizations", a.modelServiceBrowserOnly, a.modelInferenceAuthorize)
	secured.GET("/model-inference/:key", a.modelServiceBrowserOnly, a.modelInferenceStatus)
	secured.GET("/platform/model-catalog", a.modelServiceBrowserOnly, a.platformModelCatalog)
	secured.PUT("/platform/model-services/:id/models/:model_id/pricing", a.modelServiceBrowserOnly, a.platformModelPrice)
	for _, entry := range []struct{ path, scope string }{{"/model-services", modelScopePersonal}, {"/platform/model-services", modelScopePlatform}} {
		scope := entry.scope
		g := secured.Group(entry.path, a.modelServiceBrowserOnly)
		g.GET("", func(c *gin.Context) { a.modelServicesList(c, scope) })
		g.POST("", func(c *gin.Context) { a.modelServiceWrite(c, scope, true) })
		g.PUT("/default", func(c *gin.Context) { a.modelServiceDefault(c, scope, false) })
		g.DELETE("/default", func(c *gin.Context) { a.modelServiceDefault(c, scope, true) })
		g.GET("/:id", func(c *gin.Context) { a.modelServiceDetail(c, scope) })
		g.PATCH("/:id", func(c *gin.Context) { a.modelServiceWrite(c, scope, false) })
		g.DELETE("/:id", func(c *gin.Context) { a.modelServiceDelete(c, scope) })
		g.POST("/:id/models", func(c *gin.Context) { a.modelServiceModel(c, scope, "create") })
		g.PATCH("/:id/models/:model_id", func(c *gin.Context) { a.modelServiceModel(c, scope, "update") })
		g.DELETE("/:id/models/:model_id", func(c *gin.Context) { a.modelServiceModel(c, scope, "delete") })
		g.POST("/:id/connection", func(c *gin.Context) { a.modelServiceProbe(c, scope) })
		g.POST("/:id/models/refresh", func(c *gin.Context) { a.modelServiceProbe(c, scope) })
		g.POST("/:id/test", func(c *gin.Context) { a.modelServiceTest(c, scope) })
		g.GET("/:id/usage", func(c *gin.Context) { a.modelInferenceUsage(c, scope) })
	}
}

func (a *API) modelServiceBrowserOnly(c *gin.Context) {
	if c.Request.URL.RawQuery != "" || len(c.Request.Header.Values("Node-Lease")) != 0 || (!a.emailMode() && len(c.Request.Header.Values("Cookie")) != 0) {
		respondError(c, problem(400, "invalid_model_service_request", "Only the verified browser session is accepted"))
		return
	}
	c.Next()
}

func (a *API) modelServiceScope(c *gin.Context, s *State, kind string) (ModelServiceScope, error) {
	if !a.publicAccounts() || a.PrivateAccounts == nil {
		return ModelServiceScope{}, missing()
	}
	if err := a.checkStoredActor(c, s); err != nil {
		return ModelServiceScope{}, err
	}
	username := c.GetString(usernameKey)
	if kind == modelScopePlatform {
		if a.ModelServices == nil || a.ModelServices.platformOwner == "" || username != a.ModelServices.platformOwner {
			return ModelServiceScope{}, missing()
		}
		if account, ok := a.PrivateAccounts.users[username]; !ok || account.Tenant != tenantOf(c) {
			return ModelServiceScope{}, missing()
		}
	}
	return ModelServiceScope{Kind: kind, OwnerID: username, TenantID: tenantOf(c)}, nil
}

func (m *modelServicesConfig) checkProviderOrigin(plan ModelServiceCredentialTarget) error {
	// Only ready-to-mount real transports are built by the config loader and
	// always carry the policy. Tests may inject their own in-process stubs.
	if m.egress != nil && !m.egress.AllowsEndpoint(plan.ProviderKind, plan.BaseURL) {
		return problem(409, "model_provider_origin_unapproved", "This provider can be stored, but its origin is not approved for outbound calls")
	}
	return nil
}

func (a *API) modelServiceAvailable() bool {
	return a.ModelServices != nil && a.ModelServices.cipher != nil && a.publicAccounts() && a.PrivateAccounts != nil
}

func (a *API) modelServiceRecord(c *gin.Context, s *State, kind string) (ModelServiceRecord, error) {
	scope, err := a.modelServiceScope(c, s, kind)
	if err != nil {
		return ModelServiceRecord{}, err
	}
	if !a.modelServiceAvailable() {
		return ModelServiceRecord{}, missing()
	}
	id := c.Param("id")
	rec, ok := s.ModelServices[id]
	if !ok || rec.Scope != scope || rec.ID != id {
		return ModelServiceRecord{}, missing()
	}
	return rec, nil
}

func (a *API) modelServicesList(c *gin.Context, kind string) {
	out := gin.H{"available": false, "transport_available": false, "inference_available": false, "platform_manage_available": false, "items": []modelServiceProjection{}}
	err := a.readModelRegistry(c, kind, func(s *State, tx pgx.Tx) error {
		scope, err := a.modelServiceScope(c, s, kind)
		if err != nil || !a.modelServiceAvailable() {
			return err
		}
		out["available"], out["transport_available"] = true, a.ModelServices.network != nil && (kind == modelScopePersonal || a.platformInferenceAvailable())
		out["inference_available"] = kind == modelScopePersonal && a.modelInferenceAvailable()
		_, platformErr := a.modelServiceScope(c, s, modelScopePlatform)
		out["platform_manage_available"] = platformErr == nil
		list := []modelServiceProjection{}
		for _, r := range s.ModelServices {
			if r.Scope == scope {
				item, err := a.modelServiceWithPrices(c.Request.Context(), tx, r)
				if err != nil {
					return err
				}
				list = append(list, item)
			}
		}
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		out["items"] = list
		if def, ok := s.ModelServiceDefaults[scope.Key()]; ok && modelReferenceEnabled(s, scope, def.ServiceID, def.ModelID) {
			out["default"] = modelServiceReference{def.ServiceID, def.ModelID}
		}
		return nil
	})
	jsonOutput(c, 200, out, modelInferenceSafeError(err))
}

func (a *API) modelServiceDetail(c *gin.Context, kind string) {
	var out any
	err := a.readModelRegistry(c, kind, func(s *State, tx pgx.Tx) error {
		rec, err := a.modelServiceRecord(c, s, kind)
		if err != nil {
			return err
		}
		out, err = a.modelServiceWithPrices(c.Request.Context(), tx, rec)
		return err
	})
	jsonOutput(c, 200, out, modelInferenceSafeError(err))
}

func (a *API) readModelRegistry(c *gin.Context, kind string, read func(*State, pgx.Tx) error) error {
	ctx := c.Request.Context()
	if p := a.modelInferenceStore(); kind == modelScopePlatform && p != nil {
		return p.modelDispatchTx(ctx, false, func(tx pgx.Tx, s *State) error { return read(s, tx) })
	}
	return a.Engine.Store.Read(ctx, func(s *State) error { return read(s, nil) })
}

func (a *API) modelServiceWithPrices(ctx context.Context, tx pgx.Tx, rec ModelServiceRecord) (modelServiceProjection, error) {
	out := modelServicePublic(rec)
	if tx == nil {
		return out, nil
	}
	p := a.modelInferenceStore()
	for i := range out.Models {
		model := &out.Models[i]
		price, target, remote, err := p.currentModelPrice(ctx, tx, rec.ID, model.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return out, err
		}
		if target.ProviderKind == rec.ProviderKind && remote == model.Model {
			model.Pricing, model.Quota = &price.Pricing, &price.Quota
		}
	}
	return out, nil
}

func modelMutationBody(c *gin.Context, allowed ...string) (map[string]json.RawMessage, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	if err == nil && utf8.Valid(body) {
		if values, ok := decodeUniqueJSONObject(body, allowed); ok {
			return values, true
		}
	}
	respondError(c, modelServiceInvalid())
	return nil, false
}

func modelServiceInvalid() error {
	return problem(400, "invalid_model_service_request", "Invalid model service request")
}

func modelText(s string, bytes, chars int) bool {
	return validText(s, bytes) && utf8.RuneCountInString(s) <= chars && s != "" && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

func modelUpstreamID(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for _, b := range []byte(s) {
		if (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && (b < '0' || b > '9') && !strings.ContainsRune("-_.:/", rune(b)) {
			return false
		}
	}
	return true
}

func modelAPIKey(s string) bool {
	if len(s) < 8 || len(s) > 1024 {
		return false
	}
	for _, b := range []byte(s) {
		if b < 0x21 || b > 0x7e {
			return false
		}
	}
	return true
}

func modelServiceEndpoint(kind, base string) (string, error) {
	switch kind {
	case "openai", "gemini", "deepseek", "hops", "k1kn":
		if base != "" {
			return "", modelServiceInvalid()
		}
	case "openai-compatible":
		if base == "" {
			return "", modelServiceInvalid()
		}
	default:
		return "", modelServiceInvalid()
	}
	canonical, err := providernet.ValidateEndpoint(kind, base)
	if err != nil {
		return "", modelServiceInvalid()
	}
	return canonical, nil
}

func modelField(in map[string]json.RawMessage, k string, out any) bool {
	return in[k] == nil || json.Unmarshal(in[k], out) == nil
}

func modelRevision(rev uint64) bool { return rev > 0 && rev <= maxModelRevision }
func modelRevisionConflict() error {
	return problem(409, "model_revision_conflict", "Model service was modified; reload before trying again")
}

func modelIfMatch(c *gin.Context) (uint64, bool) {
	v := c.Request.Header.Values("If-Match")
	if len(v) != 1 || len(v[0]) < 3 || v[0][0] != '"' || v[0][len(v[0])-1] != '"' {
		respondError(c, modelServiceInvalid())
		return 0, false
	}
	part := v[0][1 : len(v[0])-1]
	n, err := strconv.ParseUint(part, 10, 64)
	if err != nil || strconv.FormatUint(n, 10) != part || !modelRevision(n) {
		respondError(c, modelServiceInvalid())
		return 0, false
	}
	return n, true
}

func (a *API) modelServiceWrite(c *gin.Context, kind string, create bool) {
	if !a.modelServiceAvailable() {
		respondError(c, missing())
		return
	}
	in, ok := modelMutationBody(c, "name", "provider_kind", "base_url", "api_key", "enabled", "revision")
	if !ok {
		return
	}
	var name, provider, base, key string
	var revision uint64
	enabled := true
	if !modelField(in, "name", &name) || !modelField(in, "provider_kind", &provider) || !modelField(in, "base_url", &base) || !modelField(in, "api_key", &key) || !modelField(in, "enabled", &enabled) || !modelField(in, "revision", &revision) || (in["name"] != nil && !modelText(name, 320, 80)) || (in["api_key"] != nil && !modelAPIKey(key)) || len(base) > 400 || (!create && !modelRevision(revision)) || (create && (in["revision"] != nil || in["name"] == nil || in["provider_kind"] == nil || in["api_key"] == nil)) || (!create && len(in) < 2) {
		respondError(c, modelServiceInvalid())
		return
	}
	var out modelServiceProjection
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		scope, err := a.modelServiceScope(c, s, kind)
		if err != nil {
			return err
		}
		var rec ModelServiceRecord
		if create {
			count := 0
			for _, r := range s.ModelServices {
				if r.Scope == scope {
					count++
				}
			}
			if len(s.ModelServices) >= maxModelServices || count >= maxModelServicesPerScope {
				return problem(409, "model_service_limit", "Model service limit reached")
			}
			id, e := newID("ms_")
			if e != nil {
				return e
			}
			if _, exists := s.ModelServices[id]; exists {
				return errors.New("model service identifier collision")
			}
			canonical, e := modelServiceEndpoint(provider, base)
			if e != nil {
				return e
			}
			if provider != "openai-compatible" && in["base_url"] != nil {
				return modelServiceInvalid()
			}
			rec = ModelServiceRecord{ID: id, Scope: scope, Name: name, ProviderKind: provider, BaseURL: canonical, Enabled: enabled, Revision: 1, Models: map[string]ModelServiceModelRecord{}}
		} else {
			rec, err = a.modelServiceRecord(c, s, kind)
			if err != nil {
				return err
			}
			if rec.Revision != revision || rec.Revision >= maxModelRevision {
				return modelRevisionConflict()
			}
			if in["provider_kind"] == nil {
				provider = rec.ProviderKind
			}
			if in["provider_kind"] != nil || in["base_url"] != nil {
				if provider != "openai-compatible" && in["base_url"] != nil {
					return modelServiceInvalid()
				}
				if provider == "openai-compatible" && in["base_url"] == nil && provider == rec.ProviderKind {
					base = rec.BaseURL
				}
				canonical, e := modelServiceEndpoint(provider, base)
				if e != nil {
					return e
				}
				if (canonical != rec.BaseURL || provider != rec.ProviderKind) && in["api_key"] == nil {
					return problem(400, "model_credential_required", "Changing provider endpoint requires a new API key")
				}
				if canonical != rec.BaseURL || provider != rec.ProviderKind {
					clearModelDefault(s, scope, rec.ID, "")
				}
				rec.ProviderKind, rec.BaseURL = provider, canonical
			}
			if in["name"] != nil {
				rec.Name = name
			}
			if in["enabled"] != nil {
				rec.Enabled = enabled
			}
			rec.Revision++
		}
		if in["api_key"] != nil {
			if strings.Contains(rec.Name, key) || strings.Contains(rec.BaseURL, key) ||
				(a.ModelServices.acceptKey != nil && !a.ModelServices.acceptKey(key)) {
				return modelServiceInvalid()
			}
			credential, e := a.ModelServices.cipher.Seal(scope, rec.ID, rec.Revision, rec.CredentialTarget(), key)
			if e != nil {
				return e
			}
			rec.Credential = credential
		}
		if !rec.Enabled {
			clearModelDefault(s, scope, rec.ID, "")
		}
		s.ModelServices[rec.ID], out = rec, modelServicePublic(rec)
		return nil
	})
	status := 200
	if create {
		status = 201
	}
	jsonOutput(c, status, out, err)
}

func clearModelDefault(s *State, scope ModelServiceScope, serviceID, modelID string) {
	key := scope.Key()
	if prior, ok := s.ModelServiceDefaults[key]; ok && prior.ServiceID == serviceID && (modelID == "" || modelID == prior.ModelID) {
		delete(s.ModelServiceDefaults, key)
	}
}

func modelReferenceEnabled(s *State, scope ModelServiceScope, serviceID, modelID string) bool {
	service, ok := s.ModelServices[serviceID]
	if !ok || service.Scope != scope || !service.Enabled || !service.Credential.Configured() {
		return false
	}
	model, ok := service.Models[modelID]
	return ok && model.Enabled
}

func (a *API) modelServiceDefault(c *gin.Context, kind string, remove bool) {
	if !a.modelServiceAvailable() {
		respondError(c, missing())
		return
	}
	var choice modelServiceReference
	if !remove {
		in, ok := modelMutationBody(c, "service_id", "model_id")
		if !ok {
			return
		}
		if !modelField(in, "service_id", &choice.ServiceID) || !modelField(in, "model_id", &choice.ModelID) || !nodeOpaque(choice.ServiceID, "ms_") || !nodeOpaque(choice.ModelID, "mm_") {
			respondError(c, modelServiceInvalid())
			return
		}
	}
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		scope, err := a.modelServiceScope(c, s, kind)
		if err != nil {
			return err
		}
		if remove {
			delete(s.ModelServiceDefaults, scope.Key())
			return nil
		}
		if !modelReferenceEnabled(s, scope, choice.ServiceID, choice.ModelID) {
			return missing()
		}
		s.ModelServiceDefaults[scope.Key()] = ModelServiceDefaultRecord{Scope: scope, ServiceID: choice.ServiceID, ModelID: choice.ModelID}
		return nil
	})
	if err != nil {
		respondError(c, err)
		return
	}
	if remove {
		c.Status(204)
		return
	}
	c.JSON(200, choice)
}

func (a *API) modelServiceDelete(c *gin.Context, kind string) {
	rev, ok := modelIfMatch(c)
	if !ok {
		return
	}
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		rec, err := a.modelServiceRecord(c, s, kind)
		if err != nil {
			return err
		}
		if rec.Revision != rev {
			return modelRevisionConflict()
		}
		clearModelDefault(s, rec.Scope, rec.ID, "")
		delete(s.ModelServices, rec.ID)
		return nil
	})
	if err != nil {
		respondError(c, err)
		return
	}
	c.Status(204)
}

func (a *API) modelServiceModel(c *gin.Context, kind, action string) {
	var rev uint64
	var id, remote, name string
	var in map[string]json.RawMessage
	enabled := true
	if action == "delete" {
		var ok bool
		rev, ok = modelIfMatch(c)
		if !ok {
			return
		}
	} else {
		var ok bool
		in, ok = modelMutationBody(c, "revision", "model", "name", "enabled")
		if !ok {
			return
		}
		if !modelField(in, "revision", &rev) || !modelRevision(rev) || !modelField(in, "model", &remote) || !modelField(in, "name", &name) || !modelField(in, "enabled", &enabled) || (in["model"] != nil && !modelUpstreamID(remote)) || (in["name"] != nil && !modelText(name, 320, 80)) || (action == "create" && (in["model"] == nil || in["name"] == nil)) || len(in) < 2 {
			respondError(c, modelServiceInvalid())
			return
		}
	}
	if action != "create" {
		id = c.Param("model_id")
	}
	var out modelServiceProjection
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		rec, err := a.modelServiceRecord(c, s, kind)
		if err != nil {
			return err
		}
		if rec.Revision != rev || rec.Revision >= maxModelRevision {
			return modelRevisionConflict()
		}
		m, exists := rec.Models[id]
		if action == "create" {
			if len(rec.Models) >= maxModelsPerService {
				return problem(409, "model_service_limit", "Models per service limit reached")
			}
			id, err = newID("mm_")
			if err != nil {
				return err
			}
			if _, ok := rec.Models[id]; ok {
				return errors.New("model identifier collision")
			}
			m = ModelServiceModelRecord{ID: id, Enabled: true}
		} else if !exists {
			return missing()
		}
		rec.Revision++
		if action == "delete" {
			delete(rec.Models, id)
			clearModelDefault(s, rec.Scope, rec.ID, id)
		} else {
			if in["model"] != nil {
				if !providernet.ValidTextModelID(rec.ProviderKind, remote) {
					return modelServiceInvalid()
				}
				for priorID, prior := range rec.Models {
					if priorID != id && prior.Model == remote {
						return problem(409, "model_duplicate", "That model is already registered")
					}
				}
				if m.Model != remote {
					clearModelDefault(s, rec.Scope, rec.ID, id)
				}
				m.Model = remote
			}
			if in["name"] != nil {
				m.Name = name
			}
			if in["enabled"] != nil {
				m.Enabled = enabled
			}
			m.Revision = rec.Revision
			if rec.Models == nil {
				rec.Models = map[string]ModelServiceModelRecord{}
			}
			rec.Models[id] = m
			if !m.Enabled {
				clearModelDefault(s, rec.Scope, rec.ID, id)
			}
		}
		s.ModelServices[rec.ID], out = rec, modelServicePublic(rec)
		return nil
	})
	if err != nil {
		respondError(c, err)
		return
	}
	if action == "delete" {
		c.Status(204)
		return
	}
	status := 200
	if action == "create" {
		status = 201
	}
	c.JSON(status, out)
}

func (a *API) modelServiceTest(c *gin.Context, kind string) {
	if kind == modelScopePersonal {
		a.modelInferenceSubmit(c, c.Param("id"), true)
		return
	}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error { _, err := a.modelServiceRecord(c, s, kind); return err })
	if err == nil {
		err = modelInferenceUnavailable()
	}
	respondError(c, err)
}

func (a *API) modelServiceProbe(c *gin.Context, kind string) {
	c.Header("Cache-Control", "no-store")
	in, ok := modelMutationBody(c, "revision", "consent")
	if !ok {
		return
	}
	var reviewedRevision uint64
	var consent bool
	if !modelField(in, "revision", &reviewedRevision) || (in["revision"] != nil && !modelRevision(reviewedRevision)) || !modelField(in, "consent", &consent) {
		respondError(c, modelServiceInvalid())
		return
	}
	var snapshot ModelServiceRecord
	ctx, stop := context.WithTimeout(c.Request.Context(), 3*time.Second)
	validate := func(s *State) error {
		rec, err := a.modelServiceRecord(c, s, kind)
		if err != nil {
			return err
		}
		if (kind == modelScopePlatform && !a.platformInferenceAvailable()) || a.ModelServices.network == nil || !rec.Enabled || !rec.Credential.Configured() {
			return problem(503, "model_transport_unavailable", "Provider connection checks are not available")
		}
		if !consent {
			return problem(400, "model_consent_required", "Explicit consent to contact the provider models endpoint is required")
		}
		if reviewedRevision != rec.Revision {
			return modelRevisionConflict()
		}
		canonical, err := providernet.ValidateEndpoint(rec.ProviderKind, rec.BaseURL)
		if err != nil || canonical != rec.BaseURL || rec.ProviderKind == "" {
			return modelServiceInvalid()
		}
		if err := a.ModelServices.checkProviderOrigin(rec.CredentialTarget()); err != nil {
			return err
		}
		snapshot = rec
		return nil
	}
	var err error
	if p := a.modelInferenceStore(); p != nil {
		err = p.modelDispatchTx(ctx, true, func(_ pgx.Tx, s *State) error { return validate(s) })
	} else {
		err = a.Engine.Store.Read(ctx, validate)
	}
	stop()
	if err != nil {
		respondError(c, err)
		return
	}
	if !a.modelProbeGuard.admit(snapshot.Scope.Key(), a.Engine.now()) {
		c.Header("Retry-After", "60")
		respondError(c, problem(429, "model_probe_limited", "Too many provider checks; wait before trying again"))
		return
	}
	defer a.modelProbeGuard.release()
	key, err := a.ModelServices.cipher.Open(snapshot.Scope, snapshot.ID, snapshot.CredentialTarget(), snapshot.Credential)
	if err != nil {
		respondError(c, problem(503, "model_credential_unavailable", "Provider credential unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 8*time.Second)
	defer cancel()
	res, err := a.ModelServices.network.Check(ctx, providernet.Endpoint{Preset: snapshot.ProviderKind, BaseURL: snapshot.BaseURL, APIKey: key})
	if err != nil || ctx.Err() != nil {
		respondError(c, problem(502, "model_connection_failed", "Could not reach or verify the provider models endpoint"))
		return
	}
	// No state writes or secret projection. Reject late results if configuration or the browser account changed.
	if err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		r, e := a.modelServiceRecord(c, s, kind)
		if e != nil {
			return e
		}
		if r.Revision != snapshot.Revision {
			return modelRevisionConflict()
		}
		return nil
	}); err != nil {
		respondError(c, err)
		return
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, v := range res.Models {
		if modelUpstreamID(v) && !seen[v] && !strings.Contains(v, key) && len(ids) < 128 {
			seen[v] = true
			ids = append(ids, v)
		}
	}
	c.JSON(200, gin.H{"status": "reachable", "latency_ms": max(int64(0), min(int64(8000), res.LatencyMillis)), "models": ids})
}
