package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

func (a *API) trialOperator(c *gin.Context) bool {
	return a.Trial.armed(a.Engine.now()) && a.PublicBearer && c.GetString(usernameKey) == a.Trial.operator
}
func (a *API) mountTrialBrowser(r *gin.RouterGroup) {
	r.GET("/live-trial", a.trialList)
	r.GET("/live-trial/:id", a.trialStatus)
	r.GET("/live-trial/:id/stream", a.trialStream)
	r.POST("/live-trial/:id/speak", func(c *gin.Context) { a.trialControl(c, "speak") })
	r.POST("/live-trial/:id/interrupt", func(c *gin.Context) { a.trialControl(c, "interrupt") })
	r.POST("/live-trial/:id/stop", a.trialStop)
}
func trialKey(c *gin.Context) (string, error) {
	h := c.Request.Header.Values("Idempotency-Key")
	if len(h) != 1 || len(h[0]) < 1 || len(h[0]) > 128 || strings.TrimSpace(h[0]) != h[0] || strings.ContainsAny(h[0], "\r\n\t") {
		return "", problem(400, "idempotency_key_required", "A valid Idempotency-Key is required")
	}
	return digest(h[0]), nil
}
func (a *API) admitTrial(c *gin.Context, in runInput) {
	if !a.Trial.armed(a.Engine.now()) || !a.PublicBearer {
		respondError(c, liveTrialUnavailable())
		return
	}
	if !a.trialOperator(c) {
		respondError(c, problem(403, "live_trial_operator_required", "LiveTalking trial is restricted to the approved operator"))
		return
	}
	if !in.Consent || in.Budget != 0 || in.BudgetPoints == nil || *in.BudgetPoints != 0 || in.Instance == "" || len(in.Permissions) != 1 || in.Permissions[0] != "media" {
		respondError(c, problem(400, "invalid_live_trial", "Explicit consent, media permission and a zero-point digital-human instance are required"))
		return
	}
	key, err := trialKey(c)
	if err != nil {
		respondError(c, err)
		return
	}
	id, err := newID("trial_")
	if err != nil {
		respondError(c, err)
		return
	}
	tenant, user := tenantOf(c), c.GetString(usernameKey)
	var out trialView
	code := 201
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		at := a.Engine.now()
		if !a.Trial.armed(at) {
			return liveTrialUnavailable()
		}
		if j := s.LiveTrial; j != nil {
			if j.Tenant == tenant && j.Operator == user && j.Key == key && j.Instance == in.Instance {
				out = j.view()
				code = 200
				return nil
			}
			return problem(409, "live_trial_used", "The single trial slot has already been used; it does not reset")
		}
		inst, ok := s.Instances[in.Instance]
		if !ok || inst.Tenant != tenant {
			return missing()
		}
		if inst.AppID != "digital-human" {
			return problem(400, "invalid_live_trial_instance", "The trial requires a digital-human instance")
		}
		s.LiveTrial = &trialRun{ID: id, Tenant: tenant, Operator: user, Instance: in.Instance, Key: key, Status: trialPending, CreatedAt: at, ArmUntil: a.Trial.armUntil, PendingDeadline: earlierTrialDeadline(at.Add(2*time.Minute), a.Trial.armUntil)}
		out = s.LiveTrial.view()
		return nil
	})
	jsonOutput(c, code, out, err)
}
func (a *API) ownsTrialBrowser(c *gin.Context, j *trialRun) bool {
	return a.PublicBearer && j != nil && j.Tenant == tenantOf(c) && j.Operator == c.GetString(usernameKey)
}
func (a *API) trialList(c *gin.Context) {
	items := []trialView{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if a.ownsTrialBrowser(c, s.LiveTrial) {
			items = append(items, s.LiveTrial.view())
		}
		return nil
	})
	jsonOutput(c, 200, gin.H{"items": items}, err)
}
func (a *API) browserTrial(c *gin.Context, s *State) (*trialRun, error) {
	j := s.LiveTrial
	if !a.ownsTrialBrowser(c, j) || j.ID != c.Param("id") {
		return nil, missing()
	}
	return j, nil
}
func (a *API) trialStatus(c *gin.Context) {
	var out trialView
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		j, e := a.browserTrial(c, s)
		if e == nil {
			out = j.view()
		}
		return e
	})
	jsonOutput(c, 200, out, err)
}
func (a *API) trialStop(c *gin.Context) {
	if a.Trial != nil {
		a.Trial.mu.Lock()
		defer a.Trial.mu.Unlock()
	}
	var out trialView
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j, e := a.browserTrial(c, s)
		if e != nil {
			return e
		}
		j.stop(a.Engine.now())
		out = j.view()
		return nil
	})
	if err == nil && a.Trial != nil {
		a.Trial.text = ""
		a.Trial.reset(0)
		a.Trial.publish(trialEvent{Type: "state", Status: out.Status})
	}
	jsonOutput(c, 200, out, err)
}
func (a *API) trialControl(c *gin.Context, kind string) {
	if !a.trialOperator(c) {
		respondError(c, missing())
		return
	}
	key, err := trialKey(c)
	if err != nil {
		respondError(c, err)
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if !readJSON(c, &in, 2048) {
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if (kind == "speak" && (in.Text == "" || !validText(in.Text, 480) || utf8.RuneCountInString(in.Text) > 120)) || (kind == "interrupt" && in.Text != "") {
		respondError(c, problem(400, "invalid_trial_command", "Speak requires at most 120 characters; interrupt takes an empty object"))
		return
	}
	g := a.Trial
	g.mu.Lock()
	defer g.mu.Unlock()
	at := a.Engine.now()
	seq := 0
	accepted := false
	tag := digest(kind + "\x00" + in.Text)
	err = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j, e := a.browserTrial(c, s)
		if e != nil {
			return e
		}
		if old, ok := j.Actions[key]; ok {
			if old.Type != kind || g.actionTags[key] != tag {
				return problem(409, "idempotency_conflict", "Idempotency key already used")
			}
			seq = old.Utterance
			return nil
		}
		if !g.armed(a.Engine.now()) || j.Status != trialRunning || j.deadlineDue(a.Engine.now()) || j.LeaseTag != g.activeTag || g.stream == nil {
			return problem(409, "live_trial_not_running", "No active live media stream")
		}
		if len(j.Actions) >= 16 {
			return problem(429, "trial_command_limit", "Trial command limit reached")
		}
		if j.Actions == nil {
			j.Actions = map[string]trialAction{}
		}
		j.Utterance++
		j.Command = kind
		seq = j.Utterance
		accepted = true
		j.Actions[key] = trialAction{kind, seq}
		return nil
	})
	if err == nil && accepted {
		if g.actionTags == nil {
			g.actionTags = make(map[string]string)
		}
		g.actionTags[key] = tag
		g.utterance, g.text, g.seq, g.ended, g.commandAt = seq, in.Text, 0, false, at
		g.reset(seq)
	}
	jsonOutput(c, 200, gin.H{"utterance": seq}, err)
}
func (a *API) trialStream(c *gin.Context) {
	if !a.trialOperator(c) {
		respondError(c, missing())
		return
	}
	g := a.Trial
	g.mu.Lock()
	var view trialView
	var utterance int
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j, e := a.browserTrial(c, s)
		if e != nil {
			return e
		}
		if !g.armed(a.Engine.now()) || j.StreamOpened || j.deadlineDue(a.Engine.now()) || (j.Status != trialPending && j.Status != trialPreparing && j.Status != trialRunning) {
			return problem(409, "live_stream_unavailable", "Live media is single-use and does not reconnect")
		}
		j.StreamOpened = true
		view = j.view()
		utterance = j.Utterance
		return nil
	})
	if err != nil {
		g.mu.Unlock()
		respondError(c, err)
		return
	}
	ch := make(chan trialEvent, 6)
	g.stream = ch
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.stream = nil
		g.text = ""
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = a.Engine.Store.Update(ctx, func(s *State) error {
			if j := s.LiveTrial; j != nil && j.ID == view.ID {
				at := a.Engine.now()
				j.expire(at)
				j.stop(at)
			}
			return nil
		})
	}()
	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("Cache-Control", "no-store, no-transform")
	c.Header("X-Accel-Buffering", "no")
	c.Status(200)
	enc := json.NewEncoder(c.Writer)
	underlying := http.ResponseWriter(c.Writer)
	if w, ok := c.Writer.(interface{ Unwrap() http.ResponseWriter }); ok {
		underlying = w.Unwrap()
	}
	rc := http.NewResponseController(underlying)
	emit := func(v trialEvent) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if enc.Encode(v) != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !emit(generation("reset", utterance)) || !emit(trialEvent{Type: "state", Status: view.Status}) {
		return
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	token := a.sessionToken(c.Request)
	last := view.Status
	heartbeat := time.Now()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case ev := <-ch:
			if ev.Type == "media" && !g.armed(a.Engine.now()) {
				return
			}
			if !emit(ev) {
				return
			}
			if ev.Type == "state" {
				last = ev.Status
				if last == trialStopping || last == trialStopped || last == trialReconcile || last == trialExpired {
					return
				}
			}
		case <-ticker.C:
			now := a.Engine.now()
			var status string
			err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
				sess, ok := s.Sessions[digest(token)]
				if !ok || !a.validStoredSession(s, sess, now) || sess.Username != c.GetString(usernameKey) || sess.Tenant != tenantOf(c) {
					return errors.New("session revoked")
				}
				j, e := a.browserTrial(c, s)
				if e != nil {
					return e
				}
				local := *j
				local.expire(now)
				if !g.armed(now) {
					local.stop(now)
				}
				status = local.Status
				return nil
			})
			if err != nil {
				return
			}
			if status != last || time.Since(heartbeat) > 2*time.Second {
				if !emit(trialEvent{Type: "state", Status: status}) {
					return
				}
				last = status
				heartbeat = time.Now()
			}
			if status == trialStopping || status == trialStopped || status == trialReconcile || status == trialExpired {
				return
			}
		}
	}
}
