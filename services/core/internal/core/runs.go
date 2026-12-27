package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const platformFee int64 = 2

type runInput struct {
	Instance     string   `json:"instance_id"`
	Budget       int64    `json:"budget_cents,omitempty"`
	BudgetPoints *int64   `json:"budget_points,omitempty"`
	Permissions  []string `json:"permissions"`
	Mode         string   `json:"mode"`
	Consent      bool     `json:"consent,omitempty"`
}

func (a *API) createRun(c *gin.Context) {
	var in runInput
	if !readJSON(c, &in, 8000) {
		return
	}
	if in.Mode == "live-trial" {
		a.admitTrial(c, in)
		return
	}
	if in.BudgetPoints != nil {
		if *in.BudgetPoints != 0 && in.Budget != 0 && in.Budget != *in.BudgetPoints {
			respondError(c, problem(400, "budget_mismatch", "Budget fields must match"))
			return
		}
		if *in.BudgetPoints != 0 {
			in.Budget = *in.BudgetPoints
		}
		in.BudgetPoints = nil
	}
	key := c.GetHeader("Idempotency-Key")
	if !validRunKey(key) || (a.emailMode() && len(c.Request.Header.Values("Idempotency-Key")) != 1) {
		respondError(c, problem(400, "idempotency_key_required", "A valid Idempotency-Key is required"))
		return
	}
	if in.Budget < 0 || (in.Mode != "copy" && in.Budget < platformFee+1) || in.Budget > maxBudget || in.Instance == "" || in.Permissions == nil || (in.Mode != "demo" && in.Mode != "live" && in.Mode != "copy" && !isExternalModelMode(in.Mode)) {
		respondError(c, problem(400, "invalid_run", "Invalid run mode, budget or permissions"))
		return
	}
	sort.Strings(in.Permissions)
	for i, p := range in.Permissions {
		if p == "" || (i > 0 && p == in.Permissions[i-1]) {
			respondError(c, problem(400, "invalid_permissions", "Invalid or repeated permission"))
			return
		}
	}
	b, _ := json.Marshal(in)
	fp := digest(string(b))
	tenant := tenantOf(c)
	index := runKeyIndex(tenant, key)
	ctx := c.Request.Context()
	var out runView
	prior := func(s *State) (bool, error) {
		p, ok := s.Idempotency[index]
		if !ok {
			return false, nil
		}
		if p.Fingerprint != fp {
			return true, problem(409, "idempotency_conflict", "Idempotency-Key was used with different input")
		}
		r, ok := s.Runs[p.RunID]
		if !ok || r.Tenant != tenant {
			return true, errors.New("invalid idempotency index")
		}
		out = r.public()
		return true, nil
	}
	var already bool
	err := a.Engine.Store.Read(ctx, func(s *State) error {
		if a.emailMode() {
			if err := a.checkStoredActor(c, s); err != nil {
				return err
			}
		}
		var err error
		already, err = prior(s)
		if err != nil || already {
			return err
		}
		i, ok := s.Instances[in.Instance]
		if !ok || i.Tenant != tenant {
			return missing()
		}
		return nil
	})
	if err != nil || already {
		jsonOutput(c, 200, out, err)
		return
	}
	if in.Mode == "live" && (a.publicAccounts() || a.Engine.Runtime == nil || !a.Engine.Runtime.Available(ctx)) {
		respondError(c, problem(503, "live_unavailable", "Live runtime is not configured or unavailable"))
		return
	}
	if a.emailMode() && in.Mode == "copy" && a.Engine.Assistant == nil {
		respondError(c, problem(503, "workflow_unavailable", "Offline workflow service is not configured"))
		return
	}
	usesExternalModel := isExternalModelMode(in.Mode)
	provider := a.Engine.modelProvider(in.Mode)
	if usesExternalModel && (a.emailMode() || !provider.available()) {
		respondError(c, problem(503, in.Mode+"_unavailable", provider.displayName+" is not configured"))
		return
	}
	actor := c.GetString(usernameKey)
	if usesExternalModel {
		if !a.isFileModelAccount(actor) {
			respondError(c, problem(403, "model_operator_required", "External model permission is not granted to this account"))
			return
		}
		if err := a.checkPublicModelAccess(in.Mode, actor, a.Engine.now()); err != nil {
			respondError(c, err)
			return
		}
	}
	id, err := newID("run_")
	if err != nil {
		respondError(c, err)
		return
	}
	status := 201
	err = a.Engine.Store.Update(ctx, func(s *State) error {
		if a.emailMode() {
			if err := a.checkStoredActor(c, s); err != nil {
				return err
			}
		}
		if ok, err := prior(s); ok {
			status = 200
			return err
		}
		i, ok := s.Instances[in.Instance]
		if !ok || i.Tenant != tenant {
			return missing()
		}
		app, ok := versionOf(i.AppID, i.Version)
		if !ok {
			return problem(409, "version_unavailable", "The pinned application version is unavailable")
		}
		if (app.Kind != "live") != (in.Mode == "copy" || usesExternalModel) || (usesExternalModel && app.ID != "copywriter") {
			return problem(400, "mode_mismatch", "Run mode is not supported by this app")
		}
		if in.Budget < app.minimumBudget(in.Mode) {
			return problem(400, "budget_below_minimum", "Budget must cover the fixed fee and shutdown reserve")
		}
		if usesExternalModel && (len(in.Permissions) != 1 || !contains(in.Permissions, "model")) {
			return problem(403, "permission_required", provider.displayName+" requires explicit consent to send task input to the model provider")
		}
		if usesExternalModel && !validModelInput(i.Config) {
			return problem(400, "invalid_"+in.Mode+"_input", "The model workflow requires a nonempty product and at most 2,400 bytes of total input")
		}
		if in.Mode == "copy" && contains(in.Permissions, "model") {
			return problem(400, "invalid_permissions", "Offline workflows do not grant external model permission")
		}
		if in.Mode == "copy" && a.Engine.Assistant != nil && !validOfflineInput(i.Config, app.Kind == "offline") {
			return problem(400, "invalid_workflow_input", "Add valid input to the instance before running")
		}
		hasMedia := false
		for _, p := range in.Permissions {
			if !contains(app.Permissions, p) {
				return problem(400, "invalid_permissions", "Permission is not declared by this app")
			}
			if p == "media" {
				hasMedia = true
			}
		}
		if in.Mode == "live" && !hasMedia {
			return problem(403, "permission_required", "Live runs require explicit media authorization")
		}
		for _, r := range s.Runs {
			if r.InstanceID == i.ID && !r.terminal() {
				return problem(409, "instance_in_use", "This instance already has a non-terminal run")
			}
		}
		budget, fee := in.Budget, app.Fee
		if in.Mode == "copy" && freeCPUApp(app.ID) {
			// Keep the original request fingerprint for retries from legacy clients.
			budget, fee = 0, 0
		} else {
			_, available := s.balance(tenant)
			if budget > available {
				return problem(409, "insufficient_balance", "Available balance is below the requested budget")
			}
		}
		at := a.Engine.now()
		r := Run{ID: id, Tenant: tenant, InstanceID: i.ID, AppID: i.AppID, Version: i.Version, Mode: in.Mode, Status: pending, Budget: budget, Permissions: in.Permissions, CreatedAt: at, UpdatedAt: at, Rate: app.Rate, Fee: fee, Config: i.Config}
		if usesExternalModel {
			if err := a.checkPublicModelAccess(in.Mode, actor, at); err != nil {
				return err
			}
			r.ProviderModel, r.ProviderActor, r.PublicProviderRun = provider.model, actor, a.publicAccounts()
		}
		s.Runs[id] = r
		s.Idempotency[index] = Idempotency{id, fp}
		s.Jobs["start:"+id] = Job{RunID: id, Due: at, Kind: "start"}
		if r.Budget > 0 {
			s.ledger(r, "freeze", r.Budget, at)
			s.log(id, "Budget frozen and run queued.", at)
		} else {
			s.log(id, "Free run queued.", at)
		}
		out = r.public()
		return nil
	})
	jsonOutput(c, status, out, err)
}
func validOfflineInput(cfg Config, sourceRequired bool) bool {
	if strings.TrimSpace(cfg.Product) == "" || len(cfg.Product) > 480 || utf8.RuneCountInString(cfg.Product) > 120 {
		return false
	}
	if sourceRequired {
		return strings.TrimSpace(cfg.Script) != "" && utf8.RuneCountInString(cfg.Script) <= 12000
	}
	return utf8.RuneCountInString(cfg.Script) <= 1500
}

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}
func (a *API) owned(ctx context.Context, tenant, id string) (r Run, err error) {
	err = a.Engine.Store.Read(ctx, func(s *State) error {
		v, ok := s.Runs[id]
		if !ok || !canReadRun(s, v, tenant, "") {
			return missing()
		}
		r = v
		return nil
	})
	return
}
func (a *API) canReadBrowserRun(c *gin.Context, s *State, r Run) bool {
	return (!a.emailMode() || r.ChatID == "") && canReadRun(s, r, tenantOf(c), c.GetString(usernameKey))
}

func (a *API) getRun(c *gin.Context) {
	var r Run
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if a.emailMode() {
			if err := a.checkStoredActor(c, s); err != nil {
				return err
			}
		}
		v, ok := s.Runs[c.Param("id")]
		if !ok || !a.canReadBrowserRun(c, s, v) {
			return missing()
		}
		r = v
		return nil
	})
	if a.emailMode() {
		jsonOutput(c, 200, runDetail{r.public(), r.Config}, err)
		return
	}
	jsonOutput(c, 200, r.public(), err)
}
func (a *API) listRuns(c *gin.Context) {
	if a.emailMode() {
		a.listRunHistory(c)
		return
	}
	out := []runView{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		for _, r := range s.Runs {
			if r.ChatID == "" && r.Tenant == tenantOf(c) {
				out = append(out, r.public())
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	jsonOutput(c, 200, gin.H{"items": out}, err)
}
func (a *API) stopRun(c *gin.Context) {
	var out runView
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		if a.emailMode() {
			if err := a.checkStoredActor(c, s); err != nil {
				return err
			}
		}
		id := c.Param("id")
		r, ok := s.Runs[id]
		if !ok || !a.canReadBrowserRun(c, s, r) {
			return missing()
		}
		at := a.Engine.now()
		meter(s, &r, at)
		requestStop(s, &r, at, stopped, "Emergency stop requested; new authorization revoked.")
		s.Runs[id] = r
		out = r.public()
		return nil
	})
	jsonOutput(c, 200, out, err)
}
func (a *API) logs(c *gin.Context) {
	out := []Log{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		id := c.Param("id")
		r, ok := s.Runs[id]
		if !ok || !a.canReadBrowserRun(c, s, r) {
			return missing()
		}
		out = append(out, s.Logs[id]...)
		return nil
	})
	jsonOutput(c, 200, gin.H{"items": out}, err)
}
func (a *API) ledger(c *gin.Context) {
	out := []ledgerView{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		for n := len(s.Ledger) - 1; n >= 0; n-- {
			l := s.Ledger[n]
			if l.Tenant == tenantOf(c) && l.Minor%pointScale == 0 {
				out = append(out, l.public())
			}
		}
		return nil
	})
	jsonOutput(c, 200, gin.H{"items": out}, err)
}
func (a *API) events(c *gin.Context) {
	ctx := c.Request.Context()
	tenant, id := tenantOf(c), c.Param("id")
	raw := a.sessionToken(c.Request)
	token := digest(raw)
	snapshot := func() ([]byte, error) {
		var out runView
		err := a.Engine.Store.Read(ctx, func(s *State) error {
			sess, ok := s.Sessions[token]
			if !ok || sess.Tenant != tenant || !a.validStoredSession(s, sess, a.Engine.now()) {
				return problem(401, "unauthenticated", "Sign in required")
			}
			r, ok := s.Runs[id]
			if !ok || !a.canReadBrowserRun(c, s, r) {
				return missing()
			}
			out = r.public()
			return nil
		})
		if err != nil {
			return nil, err
		}
		return json.Marshal(out)
	}
	last, err := snapshot()
	if err != nil {
		respondError(c, err)
		return
	}
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("X-Accel-Buffering", "no")
	c.Header("Cache-Control", "no-cache, no-store, no-transform")
	c.Status(http.StatusOK)
	send := func(v []byte) bool {
		if _, err := fmt.Fprintf(c.Writer, "event: snapshot\ndata: %s\n\n", v); err != nil {
			return false
		}
		c.Writer.Flush()
		return true
	}
	if !send(last) {
		return
	}
	changes := time.NewTicker(300 * time.Millisecond)
	defer changes.Stop()
	heartbeat := time.NewTicker(12 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(c.Writer, ": heartbeat\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		case <-changes.C:
			next, err := snapshot()
			if err != nil {
				return
			}
			if !bytes.Equal(last, next) {
				if !send(next) {
					return
				}
				last = next
			}
		}
	}
}
