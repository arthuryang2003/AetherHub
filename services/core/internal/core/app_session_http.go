package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const (
	ownedLiveTalkingApp        = "livetalking"
	ownedLiveTalkingCapability = "livetalking-cuda-v1"
	gpuControlLimit            = 4 * 1024
	gpuChunkLimit              = 88 * 1024
	// Never shorter than the 10s live lease + 5s cleanup grace. A database
	// commit/HTTP failure must not let a replacement process acquire early.
	gpuDurableFence = 17 * time.Second
)

func (a *API) appSessions() *appSessionBroker {
	a.appBrokerOnce.Do(func() {
		a.appBroker = newAppSessionBroker()
		a.appBroker.now = a.Engine.now
		if _, ok := a.Engine.Store.(*PGStore); a.emailMode() && ok {
			a.appBroker.history = make(map[string]deviceSessionSummary)
		}
	})
	return a.appBroker
}

func (a *API) ownedGPUAvailable() bool {
	return a.NodesEnabled && !a.NodeGPUSuspended && a.publicAccounts() && a.PrivateAccounts != nil && a.NodeOperator != ""
}

func (a *API) mountAppSessions(browser, machine *gin.RouterGroup) {
	if !a.ownedGPUAvailable() {
		return
	}
	browser.GET("/apps/:id/sessions", a.appSessionList)
	browser.POST("/apps/:id/sessions", a.appSessionCreate)
	browser.GET("/app-sessions/:id", a.appSessionGet)
	browser.GET("/app-sessions/:id/stream", a.appSessionStream)
	for _, action := range []string{"speak", "interrupt", "stop"} {
		action := action
		browser.POST("/app-sessions/:id/"+action, func(c *gin.Context) { a.appSessionAction(c, action) })
	}
	machine.POST("/session/claim", a.appSessionClaim)
	for _, action := range []string{"command", "ready", "chunk", "end"} {
		action := action
		machine.POST("/session/:id/"+action, func(c *gin.Context) { a.appSessionMachine(c, action) })
	}
}

func appSessionID(v string) bool {
	return strings.HasPrefix(v, "aps_") && nodeTaskLowerHex(v[4:], 32)
}

func gpuMachineLeaseRoute(c *gin.Context) bool {
	if c.Request.Method != http.MethodPost || !appSessionID(c.Param("id")) {
		return false
	}
	switch c.FullPath() {
	case "/api/node/session/:id/command", "/api/node/session/:id/ready", "/api/node/session/:id/chunk", "/api/node/session/:id/end":
		return true
	}
	return false
}

func (a *API) gpuNodeProtocol(n nodeRecord) bool {
	return !a.NodeGPUSuspended && n.Version == "0.2.0" && n.Arch == "amd64" && (n.Platform == "windows" || (!a.NodeGPUWindowsOnly && n.Platform == "linux"))
}

func (a *API) gpuNodeAvailable(n nodeRecord, at time.Time) bool {
	if !n.online(at) || n.TokenTag == "" || !a.gpuNodeProtocol(n) {
		return false
	}
	for _, cap := range n.Capabilities {
		if cap == ownedLiveTalkingCapability {
			return true
		}
	}
	return false
}

func nodeHasCPUWork(s *State, n nodeRecord, at time.Time) bool {
	for _, t := range s.NodeTasks {
		if t.belongsTo(n) {
			t.expire(at)
			if t.Status == nodeTaskLeased {
				return true
			}
		}
	}
	return false
}

func gpuRequest(c *gin.Context, max int64, fields ...string) (map[string]json.RawMessage, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, max))
	if err == nil && utf8.Valid(b) {
		if out, ok := decodeUniqueJSONObject(b, fields); ok {
			return out, true
		}
	}
	respondError(c, problem(400, "invalid_json", "Invalid application session request"))
	return nil, false
}

func decodeUniqueJSONObject(b []byte, fields []string) (map[string]json.RawMessage, bool) {
	return decodeUniqueJSONObjectNullable(b, fields, "")
}

func decodeUniqueJSONObjectNullable(b []byte, fields []string, nullable string) (map[string]json.RawMessage, bool) {
	d := json.NewDecoder(bytes.NewReader(b))
	open, err := d.Token()
	if err != nil || open != json.Delim('{') {
		return nil, false
	}
	out := make(map[string]json.RawMessage, len(fields))
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return nil, false
		}
		allowed := false
		for _, f := range fields {
			allowed = allowed || f == key
		}
		if !allowed || out[key] != nil {
			return nil, false
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || (key != nullable && bytes.Equal(raw, []byte("null"))) {
			return nil, false
		}
		out[key] = raw
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return nil, false
	}
	_, err = d.Token()
	return out, err == io.EOF
}

func gpuBrowserRequest(c *gin.Context) bool {
	if c.Request.URL.RawQuery != "" || len(c.Request.Header.Values("Node-Lease")) != 0 {
		respondError(c, problem(400, "invalid_app_session_request", "Query parameters and machine credentials are not accepted"))
		return false
	}
	return true
}

func (a *API) appSweep(s *State) {
	at := a.Engine.now()
	a.appSessions().Sweep(func(p appSessionPrincipal) bool {
		sess, ok := s.Sessions[p.CredentialID]
		return ok && sess.Tenant == p.TenantID && sess.Username == p.AccountID && a.validStoredSession(s, sess, at) && a.nodeAccountAllowed(s, p.AccountID, p.TenantID)
	}, func(id string) bool {
		n, ok := s.Nodes[id]
		return ok && a.gpuNodeAvailable(n, at) && a.nodeAccountAllowed(s, n.Owner, n.Tenant)
	})
}

func (a *API) gpuActor(c *gin.Context, s *State) (appSessionPrincipal, error) {
	if err := a.checkStoredActor(c, s); err != nil {
		return appSessionPrincipal{}, err
	}
	if !a.nodeOperator(c, s) {
		return appSessionPrincipal{}, missing()
	}
	tag := digest(a.sessionToken(c.Request))
	return appSessionPrincipal{TenantID: tenantOf(c), AccountID: c.GetString(usernameKey), CredentialID: tag, ExpiresAt: s.Sessions[tag].Expires}, nil
}

func (a *API) revokeAppSession(s Session, tag string) {
	if s.Username != "" && s.Tenant != "" {
		a.appSessions().RevokePrincipal(appSessionPrincipal{TenantID: s.Tenant, AccountID: s.Username, CredentialID: tag, ExpiresAt: s.Expires}, "browser_signed_out")
		if a.emailMode() {
			a.chatRelay.invalidate(func(j *chatRelayJob) bool { return j.sessionTag == tag }, chatSignedOut())
		}
	}
}

func gpuError(err error) error {
	var app *appSessionError
	if errors.As(err, &app) {
		return problem(app.Status, app.Code, app.Error())
	}
	return err
}

func (a *API) appSessionCreate(c *gin.Context) {
	if c.Param("id") != ownedLiveTalkingApp {
		respondError(c, missing())
		return
	}
	if !gpuBrowserRequest(c) {
		return
	}
	in, ok := gpuRequest(c, gpuControlLimit, "node_id")
	if !ok {
		return
	}
	var requested string
	if raw := in["node_id"]; raw != nil && (json.Unmarshal(raw, &requested) != nil || !nodeOpaque(requested, "node_")) {
		respondError(c, problem(400, "invalid_node_id", "Invalid device identifier"))
		return
	}
	keys := c.Request.Header.Values("Idempotency-Key")
	if len(keys) != 1 || len(keys[0]) == 0 || len(keys[0]) > 128 || strings.TrimSpace(keys[0]) != keys[0] || !validText(keys[0], 128) || strings.ContainsFunc(keys[0], unicode.IsControl) {
		respondError(c, problem(400, "idempotency_key_required", "One valid Idempotency-Key is required"))
		return
	}
	var out appSessionStatus
	code := http.StatusCreated
	a.nodeExecGate.Lock()
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		p, err := a.gpuActor(c, s)
		if err != nil {
			return err
		}
		a.appSweep(s)
		at := a.Engine.now()
		ids := make([]string, 0, len(s.Nodes))
		for _, n := range s.Nodes {
			if n.Owner != p.AccountID || n.Tenant != p.TenantID || (requested != "" && n.ID != requested) || !a.gpuNodeAvailable(n, at) {
				continue
			}
			ids = append(ids, n.ID)
		}
		sort.Strings(ids)
		blocked := make(map[string]bool)
		for _, id := range ids {
			n := s.Nodes[id]
			if nodeHasCPUWork(s, n, at) || at.Before(n.GPUFenceUntil) {
				blocked[id] = true
			}
		}
		var replay bool
		out, replay, err = a.appSessions().Create(p, keys[0], requested, ids, blocked)
		if replay {
			code = http.StatusOK
		}
		return gpuError(err)
	})
	a.nodeExecGate.Unlock()
	if pg, ok := a.Engine.Store.(*PGStore); err == nil && a.emailMode() && ok {
		err = a.appSessions().admitHistory(c.Request.Context(), pg, out.ID)
	}
	jsonOutput(c, code, out, err)
}

func (a *API) appSessionList(c *gin.Context) {
	if c.Param("id") != ownedLiveTalkingApp {
		respondError(c, missing())
		return
	}
	if !gpuBrowserRequest(c) {
		return
	}
	out := []appSessionStatus{}
	a.nodeExecGate.Lock()
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		p, err := a.gpuActor(c, s)
		if err == nil {
			a.appSweep(s)
			out = append(out, a.appSessions().List(p)...)
		}
		return err
	})
	a.nodeExecGate.Unlock()
	jsonOutput(c, 200, gin.H{"sessions": out}, err)
}

func gpuSessionPath(c *gin.Context) (string, bool) {
	id := c.Param("id")
	if !appSessionID(id) {
		respondError(c, missing())
		return "", false
	}
	return id, gpuBrowserRequest(c)
}

func (a *API) appSessionGet(c *gin.Context) {
	id, ok := gpuSessionPath(c)
	if !ok {
		return
	}
	var out appSessionStatus
	a.nodeExecGate.Lock()
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		p, err := a.gpuActor(c, s)
		if err == nil {
			a.appSweep(s)
			out, err = a.appSessions().Status(p, id)
		}
		return gpuError(err)
	})
	a.nodeExecGate.Unlock()
	jsonOutput(c, 200, out, err)
}

func (a *API) appSessionAction(c *gin.Context, action string) {
	id, ok := gpuSessionPath(c)
	if !ok {
		return
	}
	var text string
	if action == "speak" {
		in, ok := gpuRequest(c, gpuControlLimit, "text")
		if !ok {
			return
		}
		if json.Unmarshal(in["text"], &text) != nil || !validText(text, 600) || utf8.RuneCountInString(text) > 120 || strings.TrimSpace(text) == "" || strings.ContainsFunc(text, unicode.IsControl) {
			respondError(c, problem(400, "invalid_speech_text", "Speech must be nonblank, at most 120 characters and 600 UTF-8 bytes, without control characters"))
			return
		}
	} else if _, ok := gpuRequest(c, gpuControlLimit); !ok {
		return
	}
	var out appSessionStatus
	a.nodeExecGate.Lock()
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		p, err := a.gpuActor(c, s)
		if err != nil {
			return err
		}
		a.appSweep(s)
		switch action {
		case "speak":
			out, err = a.appSessions().Speak(p, id, text)
		case "interrupt":
			out, err = a.appSessions().Interrupt(p, id)
		case "stop":
			out, err = a.appSessions().Stop(p, id)
		}
		return gpuError(err)
	})
	a.nodeExecGate.Unlock()
	jsonOutput(c, 200, out, err)
}

func (a *API) appSessionStream(c *gin.Context) {
	id, ok := gpuSessionPath(c)
	if !ok {
		return
	}
	var initial appSessionEvent
	var events <-chan appSessionEvent
	var detach func()
	ctx := c.Request.Context()
	a.nodeExecGate.Lock()
	err := a.Engine.Store.Read(ctx, func(s *State) error {
		p, err := a.gpuActor(c, s)
		if err == nil {
			a.appSweep(s)
			initial, events, detach, err = a.appSessions().Attach(p, id)
		}
		return gpuError(err)
	})
	a.nodeExecGate.Unlock()
	if err != nil {
		respondError(c, err)
		return
	}
	defer detach()
	peer := http.NewResponseController(c.Writer)
	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	encoder := json.NewEncoder(c.Writer)
	write := func(ev appSessionEvent) bool {
		_ = peer.SetWriteDeadline(time.Now().Add(3 * time.Second))
		defer peer.SetWriteDeadline(time.Time{})
		return encoder.Encode(ev) == nil && peer.Flush() == nil
	}
	if !write(initial) {
		return
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	lastState, lastWrite := initial, time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok || !write(ev) {
				return
			}
			lastWrite = time.Now()
			if ev.Type == "state" {
				lastState = ev
			}
		case <-tick.C:
			a.nodeExecGate.Lock()
			err := a.Engine.Store.Read(ctx, func(s *State) error { a.appSweep(s); return nil })
			a.nodeExecGate.Unlock()
			if err != nil {
				return // local detach + missing renewal fail closed when storage is unavailable
			}
			if time.Since(lastWrite) >= 5*time.Second {
				if !write(lastState) {
					return
				}
				lastWrite = time.Now()
			}
		}
	}
}

func (a *API) appSessionClaim(c *gin.Context) {
	if _, ok := gpuRequest(c, gpuControlLimit); !ok {
		return
	}
	a.nodeExecGate.Lock()
	var nodeID, id string
	var fencedAt time.Time
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		n, err := a.currentNode(c, s)
		if err != nil {
			return err
		}
		a.appSweep(s)
		at := a.Engine.now()
		if !a.gpuNodeAvailable(n, at) || nodeHasCPUWork(s, n, at) {
			return nil
		}
		pending := a.appSessions().Pending(n.ID)
		if pending == "" || (at.Before(n.GPUFenceUntil) && n.GPUFenceID != pending) {
			return nil
		}
		n.GPUFenceID, n.GPUFenceUntil = pending, at.Add(gpuDurableFence)
		s.Nodes[n.ID] = n
		nodeID, id, fencedAt = n.ID, pending, at
		return nil
	})
	var out appSessionClaim
	var ok bool
	if err == nil && id != "" {
		if a.Engine.now().Sub(fencedAt) >= 2*time.Second {
			err = problem(503, "BROKER_UNAVAILABLE", "Application lease was not issued")
		} else {
			out, ok, err = a.appSessions().Claim(nodeID)
		}
	}
	a.nodeExecGate.Unlock()
	if err != nil {
		respondError(c, gpuError(err))
		return
	}
	if !ok || out.SessionID != id {
		c.Status(http.StatusNoContent)
		return
	}
	c.JSON(http.StatusOK, out)
}

func (a *API) appSessionMachine(c *gin.Context, action string) {
	id := c.Param("id")
	if !appSessionID(id) {
		respondError(c, missing())
		return
	}
	leases := c.Request.Header.Values("Node-Lease")
	if len(leases) != 1 || !nodeOpaque(leases[0], "ngpu_") {
		respondError(c, problem(401, "node_lease_required", "An exact application lease is required"))
		return
	}
	lease := leases[0]
	var event appSessionEvent
	var reason string
	switch action {
	case "chunk":
		in, ok := gpuRequest(c, gpuChunkLimit, "type", "generation", "seq", "data")
		if !ok {
			return
		}
		if json.Unmarshal(in["type"], &event.Type) != nil || json.Unmarshal(in["generation"], &event.Generation) != nil || json.Unmarshal(in["seq"], &event.Seq) != nil || json.Unmarshal(in["data"], &event.Data) != nil {
			respondError(c, problem(400, "invalid_media_chunk", "A typed media chunk is required"))
			return
		}
	case "end":
		in, ok := gpuRequest(c, gpuControlLimit, "reason")
		if !ok {
			return
		}
		if json.Unmarshal(in["reason"], &reason) != nil || (reason != "stopped" && reason != "failed") {
			respondError(c, problem(400, "invalid_release_receipt", "Release reason must be stopped or failed"))
			return
		}
	default:
		if _, ok := gpuRequest(c, gpuControlLimit); !ok {
			return
		}
	}
	a.nodeExecGate.Lock()
	var nodeID string
	var fencedAt time.Time
	apply := func(s *State) error {
		n, err := a.currentNode(c, s)
		if err != nil {
			return err
		}
		a.appSweep(s)
		nodeID = n.ID
		switch action {
		case "command":
			if err := a.appSessions().CanRenew(n.ID, id, lease); err != nil {
				return gpuError(err)
			}
			at := a.Engine.now()
			if n.GPUFenceID != id || !at.Before(n.GPUFenceUntil) {
				return problem(410, "APP_SESSION_ENDED", "Application lease is no longer active")
			}
			n.GPUFenceUntil = at.Add(gpuDurableFence)
			fencedAt = at
			s.Nodes[n.ID] = n
		case "ready":
			return gpuError(a.appSessions().Ready(n.ID, id, lease))
		case "chunk":
			return gpuError(a.appSessions().Chunk(n.ID, id, lease, event))
		case "end":
			if err := a.appSessions().End(n.ID, id, lease, reason); err != nil {
				return gpuError(err)
			}
			if n.GPUFenceID == id && !a.appSessions().Busy(n.ID) {
				n.GPUFenceID, n.GPUFenceUntil = "", time.Time{}
				s.Nodes[n.ID] = n
			}
		}
		return nil
	}
	var err error
	if action == "command" || action == "end" {
		err = a.Engine.Store.Update(c.Request.Context(), apply)
	} else {
		err = a.Engine.Store.Read(c.Request.Context(), apply)
	}
	var out appSessionCommandResponse
	if err == nil && action == "command" {
		if a.Engine.now().Sub(fencedAt) >= 2*time.Second {
			err = problem(503, "BROKER_UNAVAILABLE", "Application lease was not renewed")
		} else {
			out, err = a.appSessions().Command(nodeID, id, lease)
		}
	}
	a.nodeExecGate.Unlock()
	if err != nil {
		respondError(c, gpuError(err))
		return
	}
	if action == "command" {
		c.JSON(http.StatusOK, out)
		return
	}
	c.Status(http.StatusNoContent)
}
