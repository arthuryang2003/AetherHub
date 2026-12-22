package core

import (
	"crypto/subtle"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func (a *API) mountTrialWorker(r *gin.Engine) {
	w := r.Group("/api/live-trial/worker", a.trialWorkerAuth)
	w.POST("/claim", a.trialClaim)
	w.GET("/:id/command", a.trialWorkerCommand)
	w.POST("/:id/ready", a.trialReady)
	w.POST("/:id/chunk", a.trialChunk)
	w.POST("/:id/end", a.trialEnd)
	w.POST("/:id/receipt", a.trialReceipt)
}
func (a *API) trialWorkerAuth(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if a.Trial == nil || !a.PublicBearer {
		respondError(c, liveTrialUnavailable())
		c.Abort()
		return
	}
	if len(c.Request.Header.Values("Cookie")) != 0 || len(c.Request.Header.Values("Sec-Fetch-Site")) != 0 || len(c.Request.Header.Values("Sec-Fetch-Mode")) != 0 || c.Request.URL.RawQuery != "" {
		respondError(c, problem(403, "worker_client_required", "Machine transport required"))
		c.Abort()
		return
	}
	origins := c.Request.Header.Values("Origin")
	if (c.Request.Method != "GET" && len(origins) != 1) || len(origins) > 1 || (len(origins) == 1 && origins[0] != a.Origin) {
		respondError(c, problem(403, "origin_forbidden", "Origin is not allowed"))
		c.Abort()
		return
	}
	hs := c.Request.Header.Values("Authorization")
	raw := ""
	if len(hs) == 1 && strings.HasPrefix(hs[0], "Bearer ") {
		raw = strings.TrimPrefix(hs[0], "Bearer ")
	}
	if !gpuCredentialPattern.MatchString(raw) || subtle.ConstantTimeCompare([]byte(a.Trial.tokenTag), []byte(digest("live-worker\x00"+raw))) != 1 {
		respondError(c, problem(401, "unauthenticated", "Machine authentication required"))
		c.Abort()
		return
	}
	c.Next()
}
func (a *API) workerTrial(c *gin.Context, s *State) (*trialRun, error) {
	j := s.LiveTrial
	hs := c.Request.Header.Values("Live-Lease")
	if j == nil || j.Operator != a.Trial.operator || j.ID != c.Param("id") || len(hs) != 1 || !j.ownsLease(hs[0]) {
		return nil, missing()
	}
	return j, nil
}
func (a *API) trialClaim(c *gin.Context) {
	if len(c.Request.Header.Values("Live-Lease")) != 0 {
		respondError(c, problem(400, "unexpected_lease", "Claim must not include an existing lease"))
		return
	}
	if !readJSON(c, &struct{}{}, 32) {
		return
	}
	token, e := newID("livelease_")
	if e != nil {
		respondError(c, e)
		return
	}
	g := a.Trial
	g.mu.Lock()
	defer g.mu.Unlock()
	var out gin.H
	tag := digest("live-task\x00" + token)
	e = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		at := a.Engine.now()
		j := s.LiveTrial
		if j == nil || j.Operator != g.operator {
			return nil
		}
		j.expire(at)
		if !g.armed(at) || j.Status != trialPending {
			return nil
		}
		j.Status = trialPreparing
		j.LeaseTag = tag
		j.ClaimedAt = at
		j.StartupDeadline = earlierTrialDeadline(at.Add(trialStartup), earlierTrialDeadline(j.ArmUntil, g.armUntil))
		out = gin.H{"run_id": j.ID, "lease_token": token, "startup_deadline": j.StartupDeadline, "execution_timeout_seconds": 30, "provider": "local-workstation"}
		return nil
	})
	if e != nil {
		respondError(c, e)
		return
	}
	if out == nil {
		c.Status(204)
		return
	}
	g.activeTag = tag
	g.publish(trialEvent{Type: "state", Status: trialPreparing})
	c.JSON(200, out)
}
func (a *API) trialReady(c *gin.Context) {
	if !readJSON(c, &struct{}{}, 32) {
		return
	}
	g := a.Trial
	g.mu.Lock()
	defer g.mu.Unlock()
	var out gin.H
	e := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		at := a.Engine.now()
		j, e := a.workerTrial(c, s)
		if e != nil {
			return e
		}
		if !g.armed(at) || j.LeaseTag != g.activeTag || j.Status != trialPreparing || j.deadlineDue(at) {
			return problem(409, "trial_ready_closed", "Trial readiness window ended or used")
		}
		j.Status = trialRunning
		j.ExecutionDeadline = earlierTrialDeadline(at.Add(trialExecution), earlierTrialDeadline(j.ArmUntil, g.armUntil))
		out = gin.H{"run_id": j.ID, "status": j.Status, "execution_deadline": j.ExecutionDeadline}
		return nil
	})
	if e == nil {
		g.publish(trialEvent{Type: "state", Status: trialRunning})
	}
	jsonOutput(c, 200, out, e)
}
func (a *API) trialWorkerCommand(c *gin.Context) {
	g := a.Trial
	g.mu.Lock()
	defer g.mu.Unlock()
	var out trialCommand
	e := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		j, e := a.workerTrial(c, s)
		if e != nil {
			return e
		}
		out = trialCommand{Type: "stop", Utterance: j.Utterance, Deadline: timePointer(j.ExecutionDeadline)}
		at := a.Engine.now()
		if !g.armed(at) || j.LeaseTag != g.activeTag || j.deadlineDue(at) {
			return nil
		}
		if j.Status == trialPreparing || j.Status == trialRunning {
			out.Type = "idle"
		}
		if j.Status == trialRunning && j.Utterance == g.utterance && j.Command != "" {
			if j.Command != "speak" || !g.ended {
				out.Type = j.Command
				out.Text = g.text
			}
		}
		return nil
	})
	jsonOutput(c, 200, out, e)
}
func (a *API) checkTrialMedia(c *gin.Context, utterance int) error {
	g := a.Trial
	return a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		j, e := a.workerTrial(c, s)
		if e != nil {
			return e
		}
		at := a.Engine.now()
		if !g.armed(at) || j.LeaseTag != g.activeTag || j.Status != trialRunning || j.deadlineDue(at) || g.stream == nil {
			return problem(410, "trial_stream_closed", "Trial media stream ended")
		}
		if utterance != j.Utterance || utterance != g.utterance || j.Command != "speak" || g.ended {
			return problem(409, "trial_generation_stale", "Media command is not current")
		}
		return nil
	})
}
func (a *API) trialMediaOverflow(c *gin.Context) {
	a.Trial.text = ""
	a.Trial.reset(0)
	a.Trial.publish(trialEvent{Type: "state", Status: trialStopping})
	_ = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j, e := a.workerTrial(c, s)
		if e == nil {
			j.stop(a.Engine.now())
		}
		return e
	})
	respondError(c, problem(410, "trial_stream_closed", "Trial media stream ended when receiver could not keep up"))
}
func (a *API) trialChunk(c *gin.Context) {
	var packet trialPacket
	if !readJSON(c, &packet, trialChunkBody) {
		return
	}
	g := a.Trial
	g.mu.Lock()
	defer g.mu.Unlock()
	if e := a.checkTrialMedia(c, packet.Utterance); e != nil {
		respondError(c, e)
		return
	}
	if packet.Seq != g.seq+1 {
		respondError(c, problem(409, "trial_sequence_invalid", "Media sequence is not consecutive"))
		return
	}
	if g.chunks >= trialMaxChunks || !packet.valid() {
		respondError(c, problem(400, "invalid_trial_chunk", "Bounded paired JPEG and PCM are required"))
		return
	}
	// Permit a small startup burst but never permit dumping the whole stream ahead of real time.
	if packet.Seq > 2+int(a.Engine.now().Sub(g.commandAt)/(100*time.Millisecond)) {
		respondError(c, problem(429, "trial_chunk_rate", "Chunks must follow the 100 ms media timebase"))
		return
	}
	ev := generation("media", packet.Utterance)
	ev.trialPacketEvent = trialPacketEvent{packet.Seq, packet.JPEG, packet.PCM, packet.Rate}
	if !g.publish(ev) {
		a.trialMediaOverflow(c)
		return
	}
	g.seq++
	g.chunks++
	c.Status(204)
}
func (a *API) trialEnd(c *gin.Context) {
	var in struct {
		Utterance int `json:"utterance"`
	}
	if !readJSON(c, &in, 256) {
		return
	}
	g := a.Trial
	g.mu.Lock()
	defer g.mu.Unlock()
	if e := a.checkTrialMedia(c, in.Utterance); e != nil {
		respondError(c, e)
		return
	}
	if !g.publish(generation("end", in.Utterance)) {
		a.trialMediaOverflow(c)
		return
	}
	g.ended = true
	g.text = ""
	c.Status(204)
}
func (a *API) trialReceipt(c *gin.Context) {
	var in struct {
		Outcome  string    `json:"outcome"`
		Released time.Time `json:"released_at,omitempty"`
	}
	if !readJSON(c, &in, 1024) {
		return
	}
	g := a.Trial
	g.mu.Lock()
	defer g.mu.Unlock()
	at := a.Engine.now()
	var out trialView
	e := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		j, e := a.workerTrial(c, s)
		if e != nil {
			return e
		}
		if (in.Outcome != "released" && in.Outcome != "uncertain") || (in.Outcome == "released" && (in.Released.IsZero() || in.Released.Before(j.ClaimedAt.Add(-time.Second)) || in.Released.After(at.Add(time.Second)))) || (in.Outcome == "uncertain" && !in.Released.IsZero()) {
			return problem(400, "invalid_trial_receipt", "An explicit, plausible local release receipt is required")
		}
		if j.Status == trialStopped {
			if in.Outcome != "released" || !j.ReleaseReportedAt.Equal(in.Released) {
				return problem(409, "trial_receipt_conflict", "Release receipt already recorded")
			}
			out = j.view()
			return nil
		}
		j.stop(at)
		if in.Outcome == "released" {
			j.Status = trialStopped
			j.ReleaseReportedAt = in.Released.UTC()
		} else {
			j.Status = trialReconcile
		}
		out = j.view()
		return nil
	})
	if e == nil {
		g.text = ""
		g.reset(0)
		g.publish(trialEvent{Type: "state", Status: out.Status})
	}
	jsonOutput(c, 200, out, e)
}
