package core

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const (
	nodePairTTL           = 5 * time.Minute
	nodePollInterval      = 5 * time.Second
	nodeTokenTTL          = 30 * 24 * time.Hour
	nodeHeartbeatInterval = 15 * time.Second
	nodeOnlineTTL         = 45 * time.Second
	nodePairCap           = 64
	nodePerOwner          = 8
)

var nodeVersion = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}(-[a-z0-9][a-z0-9.-]{0,23})?$`)

const nodeCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

var nodeCodeBase32 = base32.NewEncoding(nodeCodeAlphabet).WithPadding(base32.NoPadding)

type nodePairing struct {
	CodeTag, Name, Platform, Arch, Version, Tenant, Owner, Status string
	ExpiresAt, NextPoll                                           time.Time
}
type nodeRecord struct {
	ID, Tenant, Owner, Name, Platform, Arch, Version, TokenTag string
	CreatedAt, LastSeenAt, ExpiresAt, RevokedAt                time.Time
	Paused                                                     bool
	Capabilities                                               []string
	GPUFenceID                                                 string    `json:",omitempty"`
	GPUFenceUntil                                              time.Time `json:",omitempty"`
}

func (n nodeRecord) online(at time.Time) bool { return n.status(at) == "online" }
func (n nodeRecord) status(at time.Time) string {
	switch {
	case !n.RevokedAt.IsZero():
		return "revoked"
	case !at.Before(n.ExpiresAt):
		return "expired"
	case n.Paused:
		return "paused"
	case n.LastSeenAt.IsZero() || !at.Before(n.LastSeenAt.Add(nodeOnlineTTL)):
		return "offline"
	default:
		return "online"
	}
}

type nodeView struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Platform     string     `json:"platform"`
	Arch         string     `json:"arch"`
	Version      string     `json:"version"`
	Status       string     `json:"status"`
	LastSeenAt   *time.Time `json:"last_seen_at,omitempty"`
	ExpiresAt    time.Time  `json:"expires_at"`
	Capabilities []string   `json:"capabilities"`
	Busy         bool       `json:"busy"`
}

func (n nodeRecord) view(at time.Time) nodeView {
	return nodeView{n.ID, n.Name, n.Platform, n.Arch, n.Version, n.status(at), timePointer(n.LastSeenAt), n.ExpiresAt, append([]string{}, n.Capabilities...), false}
}
func loadNodeAccess(accounts *accountSet, publicBearer bool) (bool, string, error) {
	flag, owner := os.Getenv("CORE_NODE_ENABLED"), os.Getenv("CORE_NODE_OPERATOR_USERNAME")
	if flag == "" || flag == "0" {
		if owner != "" {
			return false, "", errors.New("node operator configured without explicitly enabling nodes")
		}
		return false, "", nil
	}
	if flag != "1" || !publicBearer || accounts == nil {
		return false, "", errors.New("node pairing requires CORE_NODE_ENABLED=1 and verified public accounts")
	}
	if _, ok := accounts.users[owner]; !ok {
		return false, "", errors.New("node operator must be a file-provisioned account")
	}
	return true, owner, nil
}
func nodeOpaque(raw, prefix string) bool {
	if !strings.HasPrefix(raw, prefix) || len(raw) != len(prefix)+48 {
		return false
	}
	for _, c := range raw[len(prefix):] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func nodeUserCode() (string, error) {
	var raw [7]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	text := nodeCodeBase32.EncodeToString(raw[:])[:10]
	return text[:5] + "-" + text[5:], nil
}
func normalizeNodeUserCode(raw string) string {
	raw = strings.ToUpper(strings.TrimSpace(raw))
	if len(raw) != 11 || raw[5] != '-' {
		return ""
	}
	for i, c := range raw {
		if i != 5 && !strings.ContainsRune(nodeCodeAlphabet, c) {
			return ""
		}
	}
	return raw
}
func nodeTag(scope, raw string) string { return digest("node-" + scope + "\x00" + raw) }
func (a *API) nodeAccountAllowed(s *State, user, tenant string) bool {
	if !a.NodesEnabled || !a.publicAccounts() || a.PrivateAccounts == nil || user == "" || tenant == "" {
		return false
	}
	if file, ok := a.PrivateAccounts.users[user]; ok {
		return user == a.NodeOperator && file.Tenant == tenant
	}
	member, ok := s.Registered[user]
	return ok && member.RevokedAt.IsZero() && member.Username == user && member.Tenant == tenant
}
func (a *API) nodeOperator(c *gin.Context, s *State) bool {
	return a.nodeAccountAllowed(s, c.GetString(usernameKey), tenantOf(c))
}
func (a *API) mountNodes(r *gin.Engine, secured *gin.RouterGroup) {
	browser := secured.Group("/nodes")
	browser.GET("/capabilities", a.nodeCapabilities)
	browser.GET("", a.nodeList)
	browser.POST("/pair/inspect", func(c *gin.Context) { a.nodePairAction(c, "inspect") })
	browser.POST("/pair/approve", func(c *gin.Context) { a.nodePairAction(c, "approve") })
	browser.POST("/pair/cancel", func(c *gin.Context) { a.nodePairAction(c, "cancel") })
	browser.POST("/:id/revoke", a.nodeRevoke)
	// Public discovery returns metadata only. Bytes require public account consent.
	r.GET("/api/node/downloads", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		out := gin.H{"downloads": a.nodeDownloadViews()}
		if a.emailMode() {
			out["internal_test_only"] = true
		}
		c.JSON(200, out)
	})
	secured.GET("/node/downloads/windows/terms", a.windowsTerms)
	secured.POST("/node/downloads/windows/consent", a.windowsConsent)
	secured.GET("/node/downloads/windows", a.serveApprovedWindows)
	machine := r.Group("/api/node", a.nodeTransport)
	machine.POST("/device/start", a.nodePairStart)
	machine.POST("/device/poll", a.nodePairPoll)
	for _, kind := range []string{"heartbeat", "pause", "resume", "logout"} {
		kind := kind
		machine.POST("/"+kind, func(c *gin.Context) { a.nodeActivity(c, kind) })
	}
	a.mountNodeTasks(browser, machine)
	a.mountAppSessions(secured, machine)
	if a.emailMode() {
		a.mountChatHistory(secured, machine)
	}
}
func (a *API) nodeCapabilities(c *gin.Context) {
	can, canDownload := false, false
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if e := a.checkStoredActor(c, s); e != nil {
			return e
		}
		can = a.nodeOperator(c, s)
		canDownload = can
		if a.emailMode() {
			canDownload = a.internalWindowsEligible(c, s)
		}
		return nil
	})
	gpuPlatforms := []string{}
	if can && !a.NodeGPUSuspended {
		gpuPlatforms = append(gpuPlatforms, "windows")
		if !a.NodeGPUWindowsOnly {
			gpuPlatforms = append(gpuPlatforms, "linux")
		}
	}
	out := gin.H{"pairing_available": can, "tasks_available": can, "task_kinds": []string{"cpu-summary-v1", "cpu-render-v1", "cpu-sha256-v1"}, "gpu_platforms": gpuPlatforms, "downloads": a.nodeDownloadViewsFor(canDownload)}
	if a.emailMode() {
		out["internal_test_only"] = true
	}
	jsonOutput(c, 200, out, err)
}
func (a *API) nodeList(c *gin.Context) {
	items := []nodeView{}
	e := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		if err := a.checkStoredActor(c, s); err != nil {
			return err
		}
		if !a.nodeOperator(c, s) {
			return nil
		}
		at := a.Engine.now()
		for _, n := range s.Nodes {
			if n.Owner == c.GetString(usernameKey) && n.Tenant == tenantOf(c) {
				view := n.view(at)
				if !a.gpuNodeProtocol(n) {
					view.Capabilities = view.Capabilities[:0]
					for _, cap := range n.Capabilities {
						if cap != ownedLiveTalkingCapability {
							view.Capabilities = append(view.Capabilities, cap)
						}
					}
				}
				view.Busy = nodeHasCPUWork(s, n, at) || at.Before(n.GPUFenceUntil) || a.appSessions().Busy(n.ID)
				items = append(items, view)
			}
		}
		return nil
	})
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	jsonOutput(c, 200, gin.H{"items": items}, e)
}
func (a *API) ownedNode(c *gin.Context, s *State, id string) (nodeRecord, error) {
	if err := a.checkStoredActor(c, s); err != nil {
		return nodeRecord{}, err
	}
	n, ok := s.Nodes[id]
	if !ok || !a.nodeOperator(c, s) || n.Tenant != tenantOf(c) || n.Owner != c.GetString(usernameKey) {
		return nodeRecord{}, missing()
	}
	return n, nil
}
func (a *API) nodeTransport(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	deny := func(status int, code, text string) { respondError(c, problem(status, code, text)); c.Abort() }
	if !a.NodesEnabled || !a.publicAccounts() {
		deny(503, "nodes_unavailable", "Node pairing is not enabled")
		return
	}
	h := c.Request.Header
	if len(h.Values("Cookie")) > 0 || len(h.Values("Sec-Fetch-Site")) > 0 || len(h.Values("Sec-Fetch-Mode")) > 0 || c.Request.URL.RawQuery != "" {
		deny(403, "node_transport_required", "Machine transport required")
		return
	}
	origin := h.Values("Origin")
	if len(origin) != 1 || origin[0] != a.Origin {
		deny(403, "origin_forbidden", "Origin is not allowed")
		return
	}
	leaseRoute := (c.Request.Method == http.MethodGet && c.FullPath() == "/api/node/task/:task_id") || (c.Request.Method == http.MethodPost && c.FullPath() == "/api/node/task/:task_id/complete")
	leaseRoute = leaseRoute || gpuMachineLeaseRoute(c)
	if !leaseRoute && len(h.Values("Node-Lease")) > 0 {
		deny(403, "node_transport_required", "Task lease header is not allowed on this route")
		return
	}
	if c.FullPath() == "/api/node/device/start" || c.FullPath() == "/api/node/device/poll" {
		if len(h.Values("Authorization")) > 0 || len(h.Values("Node-Lease")) > 0 {
			deny(403, "node_transport_required", "Device pairing does not accept bearer or lease credentials")
			return
		}
	}
	c.Next()
}
func (a *API) currentNode(c *gin.Context, s *State) (nodeRecord, error) {
	h := c.Request.Header.Values("Authorization")
	denied := problem(401, "node_authentication_required", "A valid node credential is required")
	if len(h) != 1 || !strings.HasPrefix(h[0], "Bearer ") {
		return nodeRecord{}, denied
	}
	raw := strings.TrimPrefix(h[0], "Bearer ")
	if !nodeOpaque(raw, "nkey_") {
		return nodeRecord{}, denied
	}
	tag := nodeTag("key", raw)
	at := a.Engine.now()
	for _, n := range s.Nodes {
		if subtle.ConstantTimeCompare([]byte(n.TokenTag), []byte(tag)) == 1 && a.nodeAccountAllowed(s, n.Owner, n.Tenant) && n.RevokedAt.IsZero() && at.Before(n.ExpiresAt) {
			return n, nil
		}
	}
	return nodeRecord{}, denied
}
func (a *API) nodePairStart(c *gin.Context) {
	var in struct {
		Name     string `json:"name"`
		Platform string `json:"platform"`
		Arch     string `json:"arch"`
		Version  string `json:"version"`
	}
	if !readJSON(c, &in, 1024) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || !validText(in.Name, 160) || utf8.RuneCountInString(in.Name) > 40 || (in.Platform != "windows" && in.Platform != "linux") || in.Arch != "amd64" || !nodeVersion.MatchString(in.Version) {
		respondError(c, problem(400, "invalid_node_metadata", "Provide bounded node metadata for Windows or Linux amd64"))
		return
	}
	for _, r := range in.Name {
		if r < 32 || r == 127 {
			respondError(c, problem(400, "invalid_node_metadata", "Node name may not contain control characters"))
			return
		}
	}
	if !a.nodeStartThrottle.admit("node-device", a.Engine.now()) {
		c.Header("Retry-After", "60")
		respondError(c, problem(429, "node_device_limited", "Wait before starting another pairing"))
		return
	}
	defer a.nodeStartThrottle.release()
	secret, e := newID("ndev_")
	if e != nil {
		respondError(c, e)
		return
	}
	code, e := nodeUserCode()
	if e != nil {
		respondError(c, e)
		return
	}
	var expires time.Time
	e = a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		at := a.Engine.now()
		gcNodePairings(s, at)
		if len(s.NodePairings) >= nodePairCap {
			return problem(429, "node_device_limited", "Too many open device pairings")
		}
		tag := nodeTag("user", code)
		for _, p := range s.NodePairings {
			if p.CodeTag == tag {
				return errors.New("node pairing code collision")
			}
		}
		expires = at.Add(nodePairTTL)
		s.NodePairings[nodeTag("device", secret)] = nodePairing{CodeTag: tag, Name: in.Name, Platform: in.Platform, Arch: in.Arch, Version: in.Version, ExpiresAt: expires, Status: "pending"}
		return nil
	})
	jsonOutput(c, 201, gin.H{"device_secret": secret, "user_code": code, "verification_uri": a.Origin + "/?node=pair", "expires_at": expires, "interval_seconds": 5}, e)
}
func gcNodePairings(s *State, at time.Time) {
	for k, p := range s.NodePairings {
		if !at.Before(p.ExpiresAt) {
			delete(s.NodePairings, k)
		}
	}
}
func (a *API) nodePairPoll(c *gin.Context) {
	var in struct {
		Secret string `json:"device_secret"`
	}
	if !readJSON(c, &in, 256) {
		return
	}
	if !nodeOpaque(in.Secret, "ndev_") {
		respondError(c, problem(400, "invalid_device_secret", "Device credential is invalid"))
		return
	}
	device := nodeTag("device", in.Secret)
	out := gin.H{"status": "expired"}
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		at := a.Engine.now()
		p, ok := s.NodePairings[device]
		if !ok || !at.Before(p.ExpiresAt) {
			return nil
		}
		if p.Status == "used" {
			out["status"] = "denied"
			return nil
		}
		if p.Status == "denied" {
			out["status"] = "denied"
			return nil
		}
		if at.Before(p.NextPoll) {
			return problem(429, "node_poll_too_early", "Respect the device polling interval")
		}
		p.NextPoll = at.Add(nodePollInterval)
		s.NodePairings[device] = p
		if p.Status != "approved" {
			out["status"] = "pending"
			return nil
		}
		if !a.nodeAccountAllowed(s, p.Owner, p.Tenant) {
			out["status"] = "denied"
			p.Status = "denied"
			s.NodePairings[device] = p
			return nil
		}
		active := 0
		for k, n := range s.Nodes {
			if n.Owner == p.Owner && n.Tenant == p.Tenant && n.RevokedAt.IsZero() && at.Before(n.ExpiresAt) {
				active++
			}
			if !at.Before(n.ExpiresAt.Add(nodeTokenTTL)) {
				delete(s.Nodes, k)
			}
		}
		if active >= nodePerOwner {
			out["status"] = "denied"
			p.Status = "denied"
			s.NodePairings[device] = p
			return nil
		}
		if len(s.Nodes) >= 256 {
			return problem(429, "node_device_limited", "Node inventory limit reached")
		}
		id, e := newID("node_")
		if e != nil {
			return e
		}
		token, e := newID("nkey_")
		if e != nil {
			return e
		}
		expires := at.Add(nodeTokenTTL)
		s.Nodes[id] = nodeRecord{ID: id, Tenant: p.Tenant, Owner: p.Owner, Name: p.Name, Platform: p.Platform, Arch: p.Arch, Version: p.Version, TokenTag: nodeTag("key", token), CreatedAt: at, ExpiresAt: expires}
		p.Status = "used"
		s.NodePairings[device] = p
		out = gin.H{"status": "approved", "node_id": id, "node_token": token, "expires_at": expires}
		return nil
	})
	if err != nil {
		c.Header("Retry-After", "5")
	}
	jsonOutput(c, 200, out, err)
}
func (a *API) nodePairAction(c *gin.Context, action string) {
	if !a.NodesEnabled || !a.publicAccounts() {
		respondError(c, missing())
		return
	}
	var in struct {
		Code string `json:"user_code"`
	}
	if !readJSON(c, &in, 256) {
		return
	}
	code := normalizeNodeUserCode(in.Code)
	if !a.nodeApproveThrottle.admit(c.GetString(usernameKey), a.Engine.now()) {
		c.Header("Retry-After", "60")
		respondError(c, problem(429, "node_device_limited", "Wait before checking another pairing code"))
		return
	}
	defer a.nodeApproveThrottle.release()
	if code == "" {
		respondError(c, missing())
		return
	}
	tag := nodeTag("user", code)
	var out gin.H
	apply := func(s *State) error {
		if e := a.checkStoredActor(c, s); e != nil {
			return e
		}
		if !a.nodeOperator(c, s) {
			return missing()
		}
		at := a.Engine.now()
		for k, p := range s.NodePairings {
			if p.CodeTag != tag || !at.Before(p.ExpiresAt) || (p.Status != "pending" && p.Status != "approved") {
				continue
			}
			if p.Owner != "" && (p.Owner != c.GetString(usernameKey) || p.Tenant != tenantOf(c)) {
				return missing()
			}
			switch action {
			case "inspect":
				out = gin.H{"name": p.Name, "platform": p.Platform, "arch": p.Arch, "version": p.Version, "expires_at": p.ExpiresAt}
			case "approve", "cancel":
				p.Owner, p.Tenant = c.GetString(usernameKey), tenantOf(c)
				p.Status = "approved"
				if action == "cancel" {
					p.Status = "denied"
				}
				s.NodePairings[k] = p
				out = gin.H{"status": p.Status}
			default:
				return missing()
			}
			return nil
		}
		return missing()
	}
	var e error
	if action == "inspect" {
		e = a.Engine.Store.Read(c.Request.Context(), apply)
	} else {
		e = a.Engine.Store.Update(c.Request.Context(), apply)
	}
	jsonOutput(c, 200, out, e)
}
func (a *API) nodeRevoke(c *gin.Context) {
	if !readJSON(c, &struct{}{}, 64) {
		return
	}
	a.nodeExecGate.Lock()
	e := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		n, e := a.ownedNode(c, s, c.Param("id"))
		if e != nil {
			return e
		}
		at := a.Engine.now()
		if n.RevokedAt.IsZero() {
			n.RevokedAt = at
			s.Nodes[n.ID] = n
			invalidateNodeTasks(s, n.ID, at)
		}
		return nil
	})
	if e == nil {
		a.appSessions().RevokeNode(c.Param("id"), "node_revoked")
		a.chatRelay.invalidateNode(c.Param("id"), chatDeviceUnavailable())
	}
	a.nodeExecGate.Unlock()
	if e != nil {
		respondError(c, e)
		return
	}
	c.Status(204)
}
func (a *API) nodeActivity(c *gin.Context, kind string) {
	var caps []string
	if kind == "heartbeat" {
		in, ok := gpuRequest(c, 512, "capabilities")
		if !ok {
			return
		}
		if raw := in["capabilities"]; raw != nil && json.Unmarshal(raw, &caps) != nil {
			respondError(c, problem(400, "invalid_node_capabilities", "Expected an array of fixed node capabilities"))
			return
		}
	} else {
		if !readJSON(c, &struct{}{}, 64) {
			return
		}
	}
	seen := map[string]bool{}
	for _, v := range caps {
		if seen[v] || (v != "cpu-summary-v1" && v != "cpu-render-v1" && v != "cpu-sha256-v1" && v != ownedLiveTalkingCapability && (v != chatHistoryCapability || !a.emailMode())) {
			respondError(c, problem(400, "invalid_node_capabilities", "Unknown or repeated fixed node capability"))
			return
		}
		seen[v] = true
	}
	var out gin.H
	var invalidateID, invalidateChatID string
	a.nodeExecGate.Lock()
	e := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		n, e := a.currentNode(c, s)
		if e != nil {
			return e
		}
		at := a.Engine.now()
		wasChatAvailable := chatNodeStatus(n, at) == "available"
		switch kind {
		case "heartbeat":
			if seen[ownedLiveTalkingCapability] && !a.gpuNodeProtocol(n) {
				return problem(400, "invalid_node_capabilities", "Node platform or protocol does not support the GPU capability")
			}
			if seen[chatHistoryCapability] && !chatNodeProtocol(n) {
				return problem(400, "invalid_node_capabilities", "Node platform does not support chat history")
			}
			n.LastSeenAt = at
			n.Capabilities = append([]string{}, caps...)
		case "pause":
			n.Paused = true
			invalidateNodeTasks(s, n.ID, at)
		case "resume":
			n.Paused = false
			n.LastSeenAt = time.Time{}
		case "logout":
			n.RevokedAt = at
			invalidateNodeTasks(s, n.ID, at)
		}
		s.Nodes[n.ID] = n
		if !a.gpuNodeAvailable(n, at) {
			invalidateID = n.ID
		}
		if a.emailMode() && (!wasChatAvailable || chatNodeStatus(n, at) != "available") {
			invalidateChatID = n.ID
		}
		out = gin.H{"node_id": n.ID, "status": n.status(at), "expires_at": n.ExpiresAt, "heartbeat_interval_seconds": 15}
		if kind == "heartbeat" && a.emailMode() && seen[chatHistoryCapability] &&
			chatNodeStatus(n, at) == "available" && a.chatAccountAllowed(s, n.Owner, n.Tenant) {
			id := chatAccountID(n.Tenant, n.Owner)
			out["account_id"] = id
			out["chat_primary"] = s.ChatPrimaryDevices[id] == n.ID
		}
		return nil
	})
	if e == nil && invalidateID != "" {
		a.appSessions().RevokeNode(invalidateID, "node_unavailable")
	}
	if invalidateChatID != "" {
		a.chatRelay.invalidateNode(invalidateChatID, chatDeviceUnavailable())
	}
	a.nodeExecGate.Unlock()
	jsonOutput(c, 200, out, e)
}
