package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

// FixedClient does not take client-supplied hosts, forward browser credentials,
// follow redirects, or expose upstream errors and headers to the browser.
type FixedClient struct {
	base   string
	secret string
	client *http.Client
}

func NewFixedClient(base, secret string) (*FixedClient, error) {
	base = strings.TrimRight(base, "/")
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" {
		return nil, errors.New("internal URL must be a fixed HTTP(S) origin")
	}
	return &FixedClient{base, secret, &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (u *FixedClient) call(ctx context.Context, method, path string, in any, out any) error {
	if u == nil {
		return errors.New("internal service not configured")
	}
	var reader io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if u.secret != "" {
		req.Header.Set("X-Runtime-Secret", u.secret)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return errors.New("internal service rejected request")
	}
	if out == nil {
		return nil
	}
	if resp.StatusCode == http.StatusNoContent {
		return errors.New("internal service returned no JSON")
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" {
		return errors.New("expected JSON from internal service")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024+1))
	if err != nil {
		return err
	}
	if len(data) > 512*1024 {
		return errors.New("internal service response too large")
	}
	return json.Unmarshal(data, out)
}
func (u *FixedClient) Available(ctx context.Context) bool {
	if u == nil || u.secret == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	var out struct {
		Live bool `json:"live_available"`
	}
	return u.call(ctx, http.MethodGet, "/internal/runtime", nil, &out) == nil && out.Live
}
func (u *FixedClient) Release(ctx context.Context, id string) error {
	_, err := u.ReleaseReceipt(ctx, id)
	return err
}

func (u *FixedClient) ReleaseReceipt(ctx context.Context, id string) (time.Time, error) {
	if u == nil || u.secret == "" {
		return time.Time{}, errors.New("runtime is not configured")
	}
	var out struct {
		Released   bool      `json:"released"`
		ReleasedAt time.Time `json:"released_at"`
	}
	err := u.call(ctx, http.MethodPost, "/internal/runs/"+url.PathEscape(id)+"/stop", struct{}{}, &out)
	if err != nil {
		return time.Time{}, err
	}
	if !out.Released {
		return time.Time{}, errors.New("release not confirmed")
	}
	return out.ReleasedAt, nil
}

func (u *FixedClient) runOffline(ctx context.Context, r Run) (*RunResult, error) {
	var out RunResult
	endpoint, source := "/workflow", "offline"
	payload := gin.H{"app_id": r.AppID, "product": r.Config.Product, "prompt": r.Config.Script}
	if r.AppID == "copywriter" {
		endpoint, source = "/script", "template"
		delete(payload, "app_id")
		if strings.TrimSpace(r.Config.Script) == "" {
			payload["prompt"] = "请根据商品生成一段可编辑的话术。"
		}
	}
	if err := u.call(ctx, http.MethodPost, endpoint, payload, &out); err != nil {
		return nil, err
	}
	if out.Source != source || strings.TrimSpace(out.Text) == "" || !validText(out.Text, 64*1024) {
		return nil, errors.New("invalid offline workflow response")
	}
	return &out, nil
}

func upstreamFailure() error {
	return problem(502, "upstream_unavailable", "The configured service could not complete the request")
}
func (a *API) recommend(c *gin.Context) {
	var in struct {
		Query string `json:"query"`
	}
	if !readJSON(c, &in, 14000) {
		return
	}
	in.Query = strings.TrimSpace(in.Query)
	if in.Query == "" || !validText(in.Query, 4000) || utf8.RuneCountInString(in.Query) > 1000 {
		respondError(c, problem(400, "invalid_query", "A valid query is required"))
		return
	}
	if a.emailMode() {
		a.recommendVisible(c, in.Query)
		return
	}
	var out struct {
		AppID   string `json:"app_id"`
		Reason  string `json:"reason"`
		Prefill struct {
			Name    string `json:"name"`
			Product string `json:"product"`
			Script  string `json:"script"`
		} `json:"prefill"`
	}
	if err := a.Assistant.call(c.Request.Context(), http.MethodPost, "/recommend", gin.H{"query": in.Query, "catalog": catalog}, &out); err != nil {
		respondError(c, upstreamFailure())
		return
	}
	if _, ok := appByID(out.AppID); !ok {
		respondError(c, upstreamFailure())
		return
	}
	c.JSON(200, out)
}

type recommendationCandidate struct {
	AppID   string  `json:"app_id"`
	Reason  string  `json:"reason"`
	Prefill *Config `json:"prefill"`
}

type recommendationResult struct {
	Match      string                    `json:"match"`
	Candidates []recommendationCandidate `json:"candidates"`
}

func (a *API) recommendVisible(c *gin.Context, query string) {
	type catalogEntry struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	visible := publicCatalog()
	entries := make([]catalogEntry, 0, len(visible))
	ids := make(map[string]bool, len(visible))
	for _, app := range visible {
		entries = append(entries, catalogEntry{app.ID, app.Name, app.Kind})
		ids[app.ID] = true
	}
	var out recommendationResult
	in := gin.H{"query": query, "catalog": entries, "response_format": "candidates"}
	if err := a.Assistant.call(c.Request.Context(), http.MethodPost, "/recommend", in, &out); err != nil || !out.valid(ids) {
		respondError(c, problem(503, "recommendation_unavailable", "Recommendation is unavailable"))
		return
	}
	c.JSON(200, out)
}

func (r recommendationResult) valid(visible map[string]bool) bool {
	n := len(r.Candidates)
	if r.Candidates == nil || !(r.Match == "none" && n == 0 || r.Match == "exact" && n == 1 || r.Match == "choices" && n >= 2 && n <= 3) {
		return false
	}
	seen := make(map[string]bool, n)
	for _, candidate := range r.Candidates {
		if !visible[candidate.AppID] || seen[candidate.AppID] ||
			strings.TrimSpace(candidate.Reason) == "" || !validText(candidate.Reason, 1200) ||
			candidate.Prefill == nil || !validConfig(*candidate.Prefill) {
			return false
		}
		seen[candidate.AppID] = true
	}
	return true
}

func (a *API) analyze(c *gin.Context) {
	var in struct {
		RepoURL string `json:"repo_url"`
	}
	if !readJSON(c, &in, 4000) {
		return
	}
	parsed, err := url.Parse(in.RepoURL)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, "github.com") || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || utf8.RuneCountInString(in.RepoURL) > 220 {
		respondError(c, problem(400, "invalid_repo", "A GitHub HTTPS repository URL is required"))
		return
	}
	var out struct {
		Repo       string   `json:"repo_url"`
		License    string   `json:"license"`
		Allowed    bool     `json:"allowed"`
		Duplicate  bool     `json:"duplicate"`
		Warnings   []string `json:"warnings"`
		AgentYAML  string   `json:"agent_yaml"`
		Dockerfile string   `json:"dockerfile"`
		Status     string   `json:"status"`
	}
	known := []string{}
	for _, app := range catalog {
		if app.Source != "" {
			known = append(known, app.Source)
		}
	}
	if err := a.Assistant.call(c.Request.Context(), http.MethodPost, "/analyze", gin.H{"repo_url": in.RepoURL, "known_sources": known}, &out); err != nil || out.Status != "draft" {
		respondError(c, upstreamFailure())
		return
	}
	c.JSON(200, out)
}
func (a *API) script(c *gin.Context) {
	var in struct {
		Product string `json:"product"`
		Prompt  string `json:"prompt"`
		RunID   string `json:"run_id,omitempty"`
	}
	if !readJSON(c, &in, 32000) {
		return
	}
	in.Product = strings.TrimSpace(in.Product)
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.Product == "" || !validText(in.Product, 480) || utf8.RuneCountInString(in.Product) > 120 || !validText(in.Prompt, 6000) || utf8.RuneCountInString(in.Prompt) > 1500 {
		respondError(c, problem(400, "invalid_script_input", "Product is required and the script prompt must fit the input limits"))
		return
	}
	ctx := c.Request.Context()
	tenant := tenantOf(c)
	if in.RunID != "" {
		r, err := a.owned(ctx, tenant, in.RunID)
		if err != nil {
			respondError(c, err)
			return
		}
		if r.Mode != "copy" || a.Engine.Assistant != nil {
			respondError(c, problem(409, "worker_managed_run", "Read this run's output from the run endpoint"))
			return
		}
		if !r.active() || !a.Engine.now().Before(r.KeyExpires) {
			respondError(c, problem(409, "run_inactive", "An active run is required"))
			return
		}
	}
	var out struct {
		Text   string `json:"text"`
		Source string `json:"source"`
	}
	// Deliberately omit run_id: this MVP has no verified upstream cost bound and no
	// provider reconciliation lane. Even configured K1KN credentials cannot be used here.
	prompt := in.Prompt
	if strings.TrimSpace(prompt) == "" {
		prompt = "请根据商品生成一段可编辑的话术。"
	}
	if err := a.Assistant.call(ctx, http.MethodPost, "/script", gin.H{"product": in.Product, "prompt": prompt}, &out); err != nil || out.Source != "template" || strings.TrimSpace(out.Text) == "" {
		respondError(c, upstreamFailure())
		return
	}
	if in.RunID != "" {
		err := a.Engine.Store.Update(ctx, func(s *State) error {
			r, ok := s.Runs[in.RunID]
			if !ok || r.Tenant != tenant {
				return missing()
			}
			at := a.Engine.now()
			freeCPU := r.Mode == "copy" && freeCPUApp(r.AppID)
			if !r.active() || !at.Before(r.KeyExpires) || (!freeCPU && r.Budget-r.Spent-r.held() < 1) {
				return problem(409, "run_inactive", "An active run with available budget is required")
			}
			if r.Mode == "copy" {
				// Real worker-driven tasks write their canonical result from the pinned
				// configuration. Keep the old explicit route only for legacy deployments.
				if a.Engine.Assistant != nil {
					return problem(409, "worker_managed_run", "Read this run's output from the run endpoint")
				}
				r.Result = &RunResult{Text: out.Text, Source: out.Source}
				if !freeCPU {
					if err := addSpend(s, &r, 1, at); err != nil {
						return err
					}
				}
				r.StopTarget = succeeded
				finish(s, &r, at)
				s.log(r.ID, "Template generation completed.", at)
				s.Runs[r.ID] = r
			}
			return nil
		})
		if err != nil {
			respondError(c, err)
			return
		}
	}
	c.JSON(200, out)
}
func liveTrialUnavailable() error {
	return problem(503, "first_party_live_trial_unavailable", "Verified first-party LiveTalking trial is not available")
}

func (a *API) liveTrialICE(c *gin.Context) {
	// Deny access based on the persisted browser tenant even while this future
	// route is disabled. Do not expose any upstream addresses or credentials.
	if _, err := a.owned(c.Request.Context(), tenantOf(c), c.Param("id")); err != nil {
		respondError(c, err)
		return
	}
	respondError(c, liveTrialUnavailable())
}

func (a *API) media(c *gin.Context) {
	if a.publicAccounts() {
		respondError(c, problem(503, "live_unavailable", "Live runtime is disabled on this origin"))
		return
	}
	id, action, tenant := c.Param("id"), c.Param("action"), tenantOf(c)
	var payload any
	switch action {
	case "offer":
		var in struct {
			SDP  string `json:"sdp"`
			Type string `json:"type"`
		}
		if !readJSON(c, &in, 256*1024) {
			return
		}
		if in.Type != "offer" || strings.TrimSpace(in.SDP) == "" || !validText(in.SDP, 192*1024) {
			respondError(c, problem(400, "invalid_offer", "A valid SDP offer is required"))
			return
		}
		payload = in
	case "speak":
		var in struct {
			Text string `json:"text"`
		}
		if !readJSON(c, &in, 16000) {
			return
		}
		if strings.TrimSpace(in.Text) == "" || !validText(in.Text, 8000) {
			respondError(c, problem(400, "invalid_text", "A valid script is required"))
			return
		}
		payload = in
	case "interrupt":
		var in struct{}
		if !readJSON(c, &in, 1024) {
			return
		}
		payload = in
	default:
		respondError(c, missing())
		return
	}
	if a.Studio == nil || a.Studio.secret == "" {
		respondError(c, problem(503, "live_unavailable", "Live runtime is not configured or unavailable"))
		return
	}
	parent := c.Request.Context()
	if err := a.Engine.CheckMedia(parent, tenant, id); err != nil {
		respondError(c, err)
		return
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// Cancel work already in flight when the persisted stop/revocation is observed.
	// The runtime is still responsible for tombstoning and proving the release.
	go func() {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r, err := a.owned(ctx, tenant, id)
				if err != nil || !r.active() || !a.Engine.now().Before(r.KeyExpires) {
					cancel()
					return
				}
			}
		}
	}()
	path := "/internal/runs/" + url.PathEscape(id) + "/" + action
	if action == "offer" {
		var out struct {
			SDP  string `json:"sdp"`
			Type string `json:"type"`
		}
		if err := a.Studio.call(ctx, http.MethodPost, path, payload, &out); err != nil || out.Type != "answer" || out.SDP == "" {
			respondError(c, upstreamFailure())
			return
		}
		if err := a.Engine.MarkMediaStarted(parent, tenant, id); err != nil {
			respondError(c, err)
			return
		}
		c.JSON(200, out)
		return
	}
	if err := a.Studio.call(ctx, http.MethodPost, path, payload, nil); err != nil {
		respondError(c, upstreamFailure())
		return
	}
	if err := a.Engine.CheckMedia(parent, tenant, id); err != nil {
		respondError(c, err)
		return
	}
	c.JSON(200, gin.H{"ok": true})
}
