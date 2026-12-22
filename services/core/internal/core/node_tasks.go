package core

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"image/png"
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
	nodeTaskSHA     = "cpu-sha256-v1"
	nodeTaskRender  = "cpu-render-v1"
	nodeTaskSummary = "cpu-summary-v1"

	nodeTaskQueued      = "QUEUED"
	nodeTaskLeased      = "LEASED"
	nodeTaskSucceeded   = "SUCCEEDED"
	nodeTaskCanceled    = "CANCELED"
	nodeTaskExpired     = "EXPIRED"
	nodeTaskReconciling = "RECONCILING"

	nodeTaskTTL            = 5 * time.Minute
	nodeTaskLeaseTTL       = 30 * time.Second
	nodeTaskHistoryTTL     = 24 * time.Hour
	nodeTaskPerNodeLimit   = 64
	nodeTaskNamespaceLimit = 256
	nodeTaskTextLimit      = 4000
	nodeTaskSummaryLimit   = 1024
	nodeTaskPNGLimit       = 64 * 1024 // Encoded bytes, not compressed wire request bytes.
)

// nodeTask is a storage record. Never use it directly as an HTTP response.
// Once work ends, discard its inputs; request and lease tags allow an exact
// operator replay or a same-machine status query without retaining secrets.
type nodeTask struct {
	ID, NodeID, Tenant, Owner, Kind, Status string
	IdempotencyKey, RequestTag, LeaseTag    string
	Challenge, Text                         string
	Seed                                    int
	CreatedAt, ExpiresAt, LeaseExpiresAt    time.Time
	Result                                  *nodeTaskResult
	Error                                   string
}

type nodeTaskResult struct {
	SHA256  string `json:"sha256,omitempty"`
	PNG     string `json:"png,omitempty"`
	Summary string `json:"summary,omitempty"`
}

type nodeTaskView struct {
	ID        string          `json:"id"`
	NodeID    string          `json:"node_id"`
	Kind      string          `json:"kind"`
	Status    string          `json:"status"`
	CreatedAt time.Time       `json:"created_at"`
	ExpiresAt time.Time       `json:"expires_at"`
	Result    *nodeTaskResult `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
}

type nodeTaskClaimView struct {
	TaskID         string    `json:"task_id"`
	Kind           string    `json:"kind"`
	LeaseToken     string    `json:"lease_token"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
	Challenge      string    `json:"challenge,omitempty"`
	Seed           *int      `json:"seed,omitempty"`
	Text           string    `json:"text,omitempty"`
}

func (t nodeTask) public() nodeTaskView {
	return nodeTaskView{ID: t.ID, NodeID: t.NodeID, Kind: t.Kind, Status: t.Status, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt, Result: t.Result, Error: t.Error}
}

func (t nodeTask) belongsTo(n nodeRecord) bool {
	return t.NodeID == n.ID && t.Tenant == n.Tenant && t.Owner == n.Owner
}

func (t *nodeTask) finish(status, reason string) {
	t.Status, t.Error = status, reason
	t.Text, t.Challenge, t.Seed = "", "", 0
}

// expire is also used on read snapshots so observing deadline state does not
// depend on a daemon, traffic from the node, or a successful database write.
func (t *nodeTask) expire(at time.Time) {
	switch t.Status {
	case nodeTaskQueued:
		if !at.Before(t.ExpiresAt) {
			t.finish(nodeTaskExpired, "queue_expired")
		}
	case nodeTaskLeased:
		if !at.Before(t.LeaseExpiresAt) || !at.Before(t.ExpiresAt) {
			t.finish(nodeTaskReconciling, "lease_expired")
		}
	}
}

func (t *nodeTask) cancel(reason string) {
	switch t.Status {
	case nodeTaskQueued:
		t.finish(nodeTaskCanceled, reason)
	case nodeTaskLeased:
		// Cancellation removes authorization for any subsequent receipt. It
		// does not imply that a disconnected machine stopped its local work.
		t.finish(nodeTaskReconciling, reason)
	}
}

func invalidateNodeTasks(s *State, nodeID string, at time.Time) {
	for id, t := range s.NodeTasks {
		if t.NodeID == nodeID {
			t.expire(at)
			t.cancel("node_unavailable")
			s.NodeTasks[id] = t
		}
	}
}

// nodeTasksDeadlineDue is a read-only scheduler hook; only a due watchdog
// result requires starting a state transaction.
func nodeTasksDeadlineDue(s *State, at time.Time) bool {
	for _, t := range s.NodeTasks {
		if !at.Before(t.ExpiresAt.Add(nodeTaskHistoryTTL)) ||
			(t.Status == nodeTaskQueued && !at.Before(t.ExpiresAt)) ||
			(t.Status == nodeTaskLeased && (!at.Before(t.LeaseExpiresAt) || !at.Before(t.ExpiresAt))) {
			return true
		}
	}
	return false
}

func sweepNodeTasks(s *State, at time.Time) {
	for id, t := range s.NodeTasks {
		if !at.Before(t.ExpiresAt.Add(nodeTaskHistoryTTL)) {
			delete(s.NodeTasks, id)
			continue
		}
		t.expire(at)
		s.NodeTasks[id] = t
	}
}

func fixedNodeTaskKind(kind string) bool {
	return kind == nodeTaskSHA || kind == nodeTaskRender || kind == nodeTaskSummary
}

func nodeCanRunTask(n nodeRecord, kind string) bool {
	if !fixedNodeTaskKind(kind) {
		return false
	}
	for _, cap := range n.Capabilities {
		if cap == kind {
			return true
		}
	}
	return false
}

func (a *API) mountNodeTasks(browser, machine *gin.RouterGroup) {
	sealed := func(c *gin.Context) {
		if !a.NodesEnabled {
			respondError(c, missing())
			return
		}
		c.Next()
	}
	browser.GET("/:id/tasks", sealed, a.nodeTaskList)
	browser.POST("/:id/tasks", sealed, a.nodeTaskCreate)
	browser.POST("/:id/tasks/:task_id/cancel", sealed, a.nodeTaskCancel)
	machine.POST("/task/claim", sealed, a.nodeTaskClaim)
	machine.GET("/task/:task_id", sealed, a.nodeTaskStatus)
	machine.POST("/task/:task_id/complete", sealed, a.nodeTaskComplete)
}

// These narrow request objects have only string values. Reject null, duplicate
// keys, non-objects, unknown fields and trailing values before any state write.
func readNodeTaskFields(c *gin.Context, limit int64, fields ...string) (map[string]string, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err == nil && utf8.Valid(body) {
		if out, ok := decodeNodeTaskFields(body, fields); ok {
			return out, true
		}
	}
	respondError(c, problem(400, "invalid_json", "Invalid task request"))
	return nil, false
}

func decodeNodeTaskFields(body []byte, allowed []string) (map[string]string, bool) {
	d := json.NewDecoder(bytes.NewReader(body))
	open, err := d.Token()
	if err != nil || open != json.Delim('{') {
		return nil, false
	}
	out := make(map[string]string, len(allowed))
	for d.More() {
		keyToken, err := d.Token()
		key, ok := keyToken.(string)
		if err != nil || !ok {
			return nil, false
		}
		found := false
		for _, v := range allowed {
			if v == key {
				found = true
				break
			}
		}
		if _, duplicate := out[key]; duplicate || !found {
			return nil, false
		}
		value, err := d.Token()
		text, ok := value.(string)
		if err != nil || !ok {
			return nil, false
		}
		out[key] = text
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') {
		return nil, false
	}
	_, err = d.Token()
	return out, err == io.EOF
}

func (a *API) nodeTaskList(c *gin.Context) {
	out := []nodeTaskView{}
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		n, err := a.ownedNode(c, s, c.Param("id"))
		if err != nil {
			return err
		}
		at := a.Engine.now()
		for _, t := range s.NodeTasks {
			if t.belongsTo(n) && at.Before(t.ExpiresAt.Add(nodeTaskHistoryTTL)) {
				t.expire(at)
				out = append(out, t.public())
			}
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	jsonOutput(c, 200, gin.H{"items": out}, err)
}

func (a *API) nodeTaskCreate(c *gin.Context) {
	in, ok := readNodeTaskFields(c, 32*1024, "kind", "text")
	if !ok {
		return
	}
	kind := in["kind"]
	text, hasText := in["text"]
	if !fixedNodeTaskKind(kind) || (kind != nodeTaskSummary && hasText) || (kind == nodeTaskSummary && !validNodeTaskInput(text)) {
		respondError(c, problem(400, "invalid_task", "Expected a supported fixed task and only its allowed input"))
		return
	}
	text = strings.TrimSpace(text)
	keys := c.Request.Header.Values("Idempotency-Key")
	if len(keys) != 1 || len(keys[0]) == 0 || !validText(keys[0], 128) || strings.TrimSpace(keys[0]) != keys[0] || strings.ContainsFunc(keys[0], unicode.IsControl) {
		respondError(c, problem(400, "invalid_idempotency_key", "One valid Idempotency-Key is required"))
		return
	}
	key := digest("node-task-idempotency\x00" + keys[0])
	requestTag := digest("node-task-request\x00" + kind + "\x00" + text)
	status := http.StatusCreated
	var out nodeTaskView
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		n, err := a.ownedNode(c, s, c.Param("id"))
		if err != nil {
			return err
		}
		at := a.Engine.now()
		sweepNodeTasks(s, at)
		count, busy := 0, false
		for _, t := range s.NodeTasks {
			if !t.belongsTo(n) {
				continue
			}
			if t.IdempotencyKey == key {
				if t.RequestTag != requestTag {
					return problem(409, "task_idempotency_conflict", "This key already identifies a different task")
				}
				status, out = http.StatusOK, t.public()
				return nil
			}
			count++
			if t.Status == nodeTaskQueued || t.Status == nodeTaskLeased {
				busy = true
			}
		}
		if !n.online(at) || !nodeCanRunTask(n, kind) {
			return problem(409, "node_task_unavailable", "This node is unavailable or does not support this task")
		}
		if busy {
			return problem(409, "node_task_busy", "This node already has a pending task")
		}
		if count >= nodeTaskPerNodeLimit || len(s.NodeTasks) >= nodeTaskNamespaceLimit {
			return problem(429, "node_task_history_full", "Task history is full; retry after older entries expire")
		}
		id, err := newID("ntask_")
		if err != nil {
			return err
		}
		t := nodeTask{ID: id, NodeID: n.ID, Tenant: n.Tenant, Owner: n.Owner, Kind: kind, Status: nodeTaskQueued, IdempotencyKey: key, RequestTag: requestTag, Text: text, CreatedAt: at, ExpiresAt: minTime(at.Add(nodeTaskTTL), n.ExpiresAt)}
		if s.NodeTasks == nil {
			s.NodeTasks = make(map[string]nodeTask)
		}
		s.NodeTasks[id], out = t, t.public()
		return nil
	})
	jsonOutput(c, status, out, err)
}

func (a *API) nodeTaskCancel(c *gin.Context) {
	if _, ok := readNodeTaskFields(c, 512); !ok {
		return
	}
	var out nodeTaskView
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		n, err := a.ownedNode(c, s, c.Param("id"))
		if err != nil {
			return err
		}
		at := a.Engine.now()
		t, ok := s.NodeTasks[c.Param("task_id")]
		if !ok || !t.belongsTo(n) || !at.Before(t.ExpiresAt.Add(nodeTaskHistoryTTL)) {
			return missing()
		}
		t.expire(at)
		t.cancel("operator_canceled")
		s.NodeTasks[t.ID], out = t, t.public()
		return nil
	})
	jsonOutput(c, 200, out, err)
}

func (a *API) nodeTaskClaim(c *gin.Context) {
	if _, ok := readNodeTaskFields(c, 512); !ok {
		return
	}
	var out *nodeTaskClaimView
	a.nodeExecGate.Lock()
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		n, err := a.currentNode(c, s)
		if err != nil {
			return err
		}
		at := a.Engine.now()
		sweepNodeTasks(s, at)
		if !n.online(at) || at.Before(n.GPUFenceUntil) || a.appSessions().Busy(n.ID) {
			return nil
		}
		var next nodeTask
		for _, t := range s.NodeTasks {
			if !t.belongsTo(n) {
				continue
			}
			if t.Status == nodeTaskLeased {
				return nil
			}
			if t.Status == nodeTaskQueued && nodeCanRunTask(n, t.Kind) && (next.ID == "" || t.CreatedAt.Before(next.CreatedAt) || (t.CreatedAt.Equal(next.CreatedAt) && t.ID < next.ID)) {
				next = t
			}
		}
		if next.ID == "" {
			return nil
		}
		lease, err := newID("nlease_")
		if err != nil {
			return err
		}
		next.Status, next.LeaseTag = nodeTaskLeased, digest("node-task-lease\x00"+lease)
		next.LeaseExpiresAt = minTime(at.Add(nodeTaskLeaseTTL), minTime(next.ExpiresAt, n.ExpiresAt))
		out = &nodeTaskClaimView{TaskID: next.ID, Kind: next.Kind, LeaseToken: lease, LeaseExpiresAt: next.LeaseExpiresAt}
		switch next.Kind {
		case nodeTaskSHA:
			var challenge [32]byte
			if _, err := rand.Read(challenge[:]); err != nil {
				return err
			}
			next.Challenge = hex.EncodeToString(challenge[:])
			out.Challenge = next.Challenge
		case nodeTaskRender:
			var seed [1]byte
			if _, err := rand.Read(seed[:]); err != nil {
				return err
			}
			next.Seed = int(seed[0])
			out.Seed = &next.Seed
		case nodeTaskSummary:
			out.Text = next.Text
		}
		s.NodeTasks[next.ID] = next
		return nil
	})
	a.nodeExecGate.Unlock()
	if err != nil {
		respondError(c, err)
		return
	}
	if out == nil {
		c.Status(http.StatusNoContent)
		return
	}
	c.JSON(200, out)
}

func nodeTaskLowerHex(v string, size int) bool {
	if len(v) != size {
		return false
	}
	for i := 0; i < len(v); i++ {
		ch := v[i]
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func (a *API) leasedNodeTask(c *gin.Context, s *State) (nodeTask, error) {
	n, err := a.currentNode(c, s)
	if err != nil {
		return nodeTask{}, err
	}
	keys := c.Request.Header.Values("Node-Lease")
	t, ok := s.NodeTasks[c.Param("task_id")]
	at := a.Engine.now()
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "nlease_") || !nodeTaskLowerHex(keys[0][7:], 48) || !ok || !t.belongsTo(n) || !at.Before(t.ExpiresAt.Add(nodeTaskHistoryTTL)) || subtle.ConstantTimeCompare([]byte(t.LeaseTag), []byte(digest("node-task-lease\x00"+keys[0]))) != 1 {
		return nodeTask{}, missing()
	}
	t.expire(at)
	if n.Paused {
		t.cancel("node_unavailable")
	}
	return t, nil
}

func (a *API) nodeTaskStatus(c *gin.Context) {
	var out nodeTask
	err := a.Engine.Store.Read(c.Request.Context(), func(s *State) error {
		var err error
		out, err = a.leasedNodeTask(c, s)
		return err
	})
	jsonOutput(c, 200, gin.H{"task_id": out.ID, "status": out.Status, "lease_expires_at": out.LeaseExpiresAt}, err)
}

func (a *API) nodeTaskComplete(c *gin.Context) {
	in, ok := readNodeTaskFields(c, nodeTaskPNGLimit+8192, "outcome", "sha256", "png", "summary")
	if !ok {
		return
	}
	var out nodeTask
	err := a.Engine.Store.Update(c.Request.Context(), func(s *State) error {
		t, err := a.leasedNodeTask(c, s)
		if err != nil {
			return err
		}
		if t.Status != nodeTaskLeased {
			return problem(409, "node_lease_inactive", "Task lease is no longer active")
		}
		result, ok := t.completion(in)
		if !ok {
			return problem(400, "invalid_task_result", "Result does not match the leased fixed task")
		}
		// Validation consumes bounded CPU time; reject if the lease ran out while
		// validating, before accepting any result into the state transaction.
		t.expire(a.Engine.now())
		if t.Status != nodeTaskLeased {
			return problem(409, "node_lease_inactive", "Task lease is no longer active")
		}
		if result == nil {
			t.finish(nodeTaskReconciling, "node_reported_failure")
		} else {
			t.finish(nodeTaskSucceeded, "")
			t.Result = result
		}
		s.NodeTasks[t.ID], out = t, t
		return nil
	})
	jsonOutput(c, 200, gin.H{"task_id": out.ID, "status": out.Status}, err)
}

func (t nodeTask) completion(in map[string]string) (*nodeTaskResult, bool) {
	switch in["outcome"] {
	case "failed":
		return nil, len(in) == 1
	case "succeeded":
		if len(in) != 2 {
			return nil, false
		}
	default:
		return nil, false
	}
	switch t.Kind {
	case nodeTaskSHA:
		challenge, err := hex.DecodeString(t.Challenge)
		if err != nil || len(challenge) != 32 || !nodeTaskLowerHex(in["sha256"], 64) {
			return nil, false
		}
		d := sha256.Sum256(challenge)
		expected := hex.EncodeToString(d[:])
		if subtle.ConstantTimeCompare([]byte(expected), []byte(in["sha256"])) != 1 {
			return nil, false
		}
		return &nodeTaskResult{SHA256: expected}, true
	case nodeTaskRender:
		value, ok := normalizeNodeTaskPNG(in["png"])
		if !ok {
			return nil, false
		}
		return &nodeTaskResult{PNG: value}, true
	case nodeTaskSummary:
		if !validNodeTaskSummary(t.Text, in["summary"]) {
			return nil, false
		}
		return &nodeTaskResult{Summary: in["summary"]}, true
	}
	return nil, false
}

func validNodeTaskInput(text string) bool {
	return validText(text, nodeTaskTextLimit) && strings.TrimSpace(text) != "" && !strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t'
	})
}

func validNodeTaskSummary(source, result string) bool {
	if !validText(result, nodeTaskSummaryLimit) || strings.ContainsFunc(result, func(r rune) bool { return unicode.IsControl(r) && r != '\n' }) {
		return false
	}
	lines := strings.Split(result, "\n")
	if len(lines) > 3 {
		return false
	}
	for _, line := range lines {
		if line == "" || line != strings.TrimSpace(line) {
			return false
		}
		i := strings.Index(source, line)
		if i < 0 {
			return false
		}
		source = source[i+len(line):]
	}
	return true
}

func normalizeNodeTaskPNG(encoded string) (string, bool) {
	if encoded == "" || len(encoded) > nodeTaskPNGLimit || strings.ContainsAny(encoded, "\r\n") {
		return "", false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || !nodeTaskPNGChunks(raw) {
		return "", false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 160 || cfg.Height != 90 {
		return "", false
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", false
	}
	var clean bytes.Buffer
	if err := png.Encode(&clean, img); err != nil || base64.StdEncoding.EncodedLen(clean.Len()) > nodeTaskPNGLimit {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(clean.Bytes()), true
}

// Allow only pixel-critical chunks and bounded standard palette transparency.
// Require the actual IEND to end the stream (Go's PNG decoder permits trailers).
func nodeTaskPNGChunks(raw []byte) bool {
	if len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
		return false
	}
	remaining := raw[8:]
	for len(remaining) >= 12 {
		size := binary.BigEndian.Uint32(remaining[:4])
		if size > uint32(len(remaining)-12) {
			return false
		}
		chunk := string(remaining[4:8])
		remaining = remaining[int(size)+12:]
		switch chunk {
		case "IHDR", "PLTE", "tRNS", "IDAT":
		case "IEND":
			return size == 0 && len(remaining) == 0
		default:
			return false
		}
	}
	return false
}
