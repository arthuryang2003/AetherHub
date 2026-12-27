package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const chatPrimaryDeviceHeader = "X-Chat-Primary-Device"

type chatPrimaryView struct {
	NodeID *string `json:"node_id"`
	Status string  `json:"status"`
}

func (a *API) mountChatHistory(browser, machine *gin.RouterGroup) {
	chat := browser.Group("/chat")
	chat.GET("/primary-device", a.chatPrimaryDevice)
	chat.PUT("/primary-device", a.chatPrimaryDevice)
	chat.DELETE("/primary-device", a.chatPrimaryDevice)
	chat.GET("/conversations", a.chatHistoryOperation(chatOpList))
	chat.POST("/conversations", a.chatHistoryOperation(chatOpCreate))
	chat.GET("/conversations/:id", a.chatHistoryOperation(chatOpGet))
	chat.PATCH("/conversations/:id", a.chatHistoryOperation(chatOpRename))
	chat.DELETE("/conversations/:id", a.chatHistoryOperation(chatOpDelete))
	chat.POST("/conversations/:id/messages", a.chatHistoryOperation(chatOpAppend))
	nodeChat := machine.Group("/chat", chatMachineTransport)
	nodeChat.POST("/poll", a.chatNodePoll)
	nodeChat.POST("/result", a.chatNodeResult)
}

func chatAccountID(tenant, username string) string {
	return "cha_" + digest("chat-history-v1\x00"+tenant+"\x00"+username)
}

func chatNodeProtocol(n nodeRecord) bool {
	return n.Platform == "windows" && n.Arch == "amd64"
}

func chatNodeStatus(n nodeRecord, at time.Time) string {
	status := n.status(at)
	if status != "online" {
		return status
	}
	if n.TokenTag == "" || !chatNodeProtocol(n) || !slices.Contains(n.Capabilities, chatHistoryCapability) {
		return "disabled"
	}
	return "available"
}

func (a *API) chatAccountAllowed(s *State, username, tenant string) bool {
	entry, ok := a.activeAccount(s, username)
	return ok && entry.Tenant == tenant && a.nodeAccountAllowed(s, username, tenant)
}

func (a *API) chatBrowserActor(c *gin.Context, s *State) (string, error) {
	if err := a.checkStoredActor(c, s); err != nil {
		return "", err
	}
	if !a.NodesEnabled {
		return "", problem(503, "nodes_unavailable", "Node pairing is not enabled")
	}
	user, tenant := c.GetString(usernameKey), tenantOf(c)
	if !a.chatAccountAllowed(s, user, tenant) {
		return "", missing()
	}
	return chatAccountID(tenant, user), nil
}

func chatBoundNode(s *State, accountID string) (nodeRecord, string) {
	nodeID := s.ChatPrimaryDevices[accountID]
	n := s.Nodes[nodeID]
	if n.ID != nodeID || chatAccountID(n.Tenant, n.Owner) != accountID {
		return nodeRecord{}, nodeID
	}
	return n, nodeID
}

func chatStateError(err error) error {
	var p *apiError
	if err == nil || errors.As(err, &p) {
		return err
	}
	return problem(503, "chat_relay_unavailable", "Chat history authorization is unavailable")
}

func (a *API) readChatState(ctx context.Context, read func(*State) error) error {
	bounded, cancel := context.WithTimeout(ctx, chatStateTimeout)
	defer cancel()
	return chatStateError(a.Engine.Store.Read(bounded, read))
}

func (a *API) chatPrimaryDevice(c *gin.Context) {
	if c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || len(c.Request.Header.Values("Node-Lease")) != 0 {
		respondError(c, chatBadRequest())
		return
	}
	method := c.Request.Method
	var requested string
	if method == http.MethodPut {
		obj, err := chatReadObject(c, 512, chatBadRequest(), "node_id")
		if err == nil && (json.Unmarshal(obj["node_id"], &requested) != nil || !nodeOpaque(requested, "node_")) {
			err = chatBadRequest()
		}
		if err != nil {
			respondError(c, err)
			return
		}
	} else if c.Request.ContentLength != 0 {
		respondError(c, chatBadRequest())
		return
	}
	var view chatPrimaryView
	var previous string
	readOrChange := func(s *State) error {
		id, err := a.chatBrowserActor(c, s)
		if err != nil {
			return err
		}
		current, bound := chatBoundNode(s, id)
		at := a.Engine.now()
		switch method {
		case http.MethodPut:
			n, err := a.ownedNode(c, s, requested)
			if err != nil {
				return err
			}
			if chatNodeStatus(n, at) != "available" {
				return problem(409, "chat_device_not_eligible", "Choose an online Windows device with chat history enabled")
			}
			if bound != requested {
				previous = bound
				s.ChatPrimaryDevices[id] = requested
			}
			view = chatPrimaryView{NodeID: &requested, Status: "available"}
		case http.MethodDelete:
			previous = bound
			delete(s.ChatPrimaryDevices, id)
		default:
			view = chatPrimaryView{Status: "unbound"}
			if bound != "" {
				view = chatPrimaryView{NodeID: &bound, Status: "revoked"}
				if current.ID != "" {
					view.Status = chatNodeStatus(current, at)
				}
			}
		}
		return nil
	}
	if method == http.MethodGet {
		err := a.readChatState(c.Request.Context(), readOrChange)
		if err != nil {
			respondError(c, err)
			return
		}
		c.Header(chatPrimaryDeviceHeader, "required")
		c.JSON(http.StatusOK, view)
		return
	}
	a.nodeExecGate.Lock()
	ctx, cancel := context.WithTimeout(c.Request.Context(), chatStateTimeout)
	err := chatStateError(a.Engine.Store.Update(ctx, readOrChange))
	cancel()
	if previous != "" {
		// A failed commit response can also mean the store committed before the
		// connection failed. Invalidate the old relay either way.
		cause := err
		if cause == nil {
			cause = chatPrimaryChanged()
		}
		a.chatRelay.invalidateNode(previous, cause)
	}
	a.nodeExecGate.Unlock()
	if err != nil {
		respondError(c, err)
	} else if method == http.MethodDelete {
		c.Status(http.StatusNoContent)
	} else {
		c.Header(chatPrimaryDeviceHeader, "required")
		c.JSON(http.StatusOK, view)
	}
}

func (a *API) startChatOperation(c *gin.Context, cmd chatHistoryCommand) (*chatRelayJob, context.CancelFunc, error) {
	a.nodeExecGate.Lock()
	defer a.nodeExecGate.Unlock()
	var node nodeRecord
	var at time.Time
	sessionTag := digest(a.sessionToken(c.Request))
	err := a.readChatState(c.Request.Context(), func(s *State) error {
		id, err := a.chatBrowserActor(c, s)
		if err != nil {
			return err
		}
		n, bound := chatBoundNode(s, id)
		if bound == "" {
			return problem(409, "chat_primary_required", "Choose a primary device to access chat history")
		}
		// Compare the browser's confirmed device with the same binding used to enqueue.
		confirmed := c.Request.Header.Values(chatPrimaryDeviceHeader)
		if len(confirmed) != 1 || !nodeOpaque(confirmed[0], "node_") || confirmed[0] != bound {
			return chatPrimaryChanged()
		}
		at = a.Engine.now()
		if n.ID == "" || chatNodeStatus(n, at) != "available" {
			return chatDeviceUnavailable()
		}
		node = n
		cmd.AccountID = id
		cmd.ExpiresAt = chatFirstDeadline(at.Add(chatOperationTimeout), n.ExpiresAt,
			n.LastSeenAt.Add(nodeOnlineTTL), s.Sessions[sessionTag].Expires)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	cmd.RequestID, err = newID("chreq_")
	if err != nil {
		return nil, nil, chatStateError(err)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), cmd.ExpiresAt.Sub(a.Engine.now()))
	job := &chatRelayJob{cmd: cmd, nodeID: node.ID, nodeTag: node.TokenTag, sessionTag: sessionTag, ctx: ctx, ready: make(chan struct{})}
	if !job.active(a.Engine.now()) {
		cancel()
		return nil, nil, chatTimedOut()
	}
	if err := a.chatRelay.enqueue(job); err != nil {
		cancel()
		return nil, nil, err
	}
	return job, cancel, nil
}

func chatFirstDeadline(first time.Time, deadlines ...time.Time) time.Time {
	for _, candidate := range deadlines {
		if candidate.Before(first) {
			first = candidate
		}
	}
	return first
}

func (a *API) chatJobAllowed(s *State, j *chatRelayJob, at time.Time) error {
	session, ok := s.Sessions[j.sessionTag]
	if !ok || !a.validStoredSession(s, session, at) || chatAccountID(session.Tenant, session.Username) != j.cmd.AccountID ||
		!a.chatAccountAllowed(s, session.Username, session.Tenant) {
		return chatSignedOut()
	}
	n, bound := chatBoundNode(s, j.cmd.AccountID)
	if j.nodeID != bound {
		return chatPrimaryChanged()
	}
	if n.ID == "" || n.TokenTag != j.nodeTag || chatNodeStatus(n, at) != "available" {
		return chatDeviceUnavailable()
	}
	return nil
}

func (a *API) chatHistoryOperation(operation string) gin.HandlerFunc {
	return func(c *gin.Context) {
		count := a.chatRelay.browserBodies.Add(1)
		defer a.chatRelay.browserBodies.Add(-1)
		if count > chatRelayLimit {
			respondError(c, chatBusy())
			return
		}
		cmd, err := parseChatBrowserCommand(c, operation)
		if err != nil {
			respondError(c, err)
			return
		}
		job, cancel, err := a.startChatOperation(c, cmd)
		if err != nil {
			respondError(c, err)
			return
		}
		defer cancel()
		select {
		case <-job.ready:
		case <-job.ctx.Done():
		}
		a.nodeExecGate.Lock()
		defer a.nodeExecGate.Unlock()
		defer a.chatRelay.remove(job)
		if c.Request.Context().Err() != nil {
			return
		}
		err = a.readChatState(c.Request.Context(), func(s *State) error {
			return a.chatJobAllowed(s, job, a.Engine.now())
		})
		if err == nil {
			switch {
			case !job.resolved || job.ctx.Err() != nil || !a.Engine.now().Before(job.cmd.ExpiresAt):
				err = chatTimedOut()
			default:
				err = job.err
			}
		}
		if err != nil {
			respondError(c, err)
			return
		}
		switch operation {
		case chatOpDelete:
			c.Status(http.StatusNoContent)
		case chatOpCreate:
			writeChatResponse(c, http.StatusCreated, job.result)
		default:
			writeChatResponse(c, http.StatusOK, job.result)
		}
	}
}

// Flush the authorized response before allowing an authorization change to
// complete. A slow peer may hold the execution gate only for a bounded write.
func writeChatResponse(c *gin.Context, status int, body any) {
	controller := http.NewResponseController(c.Writer)
	if controller.SetWriteDeadline(time.Now().Add(time.Second)) == nil {
		defer controller.SetWriteDeadline(time.Time{})
	}
	c.JSON(status, body)
	c.Writer.Flush()
}

func chatMachineTransport(c *gin.Context) {
	for name := range c.Request.Header {
		if strings.HasPrefix(strings.ToLower(name), "sec-fetch-") {
			respondError(c, problem(403, "node_transport_required", "Machine transport required"))
			return
		}
	}
	if c.Request.URL.ForceQuery {
		respondError(c, problem(403, "node_transport_required", "Machine transport required"))
		return
	}
	c.Next()
}

func (a *API) chatMachineNode(c *gin.Context, s *State, at time.Time) (nodeRecord, error) {
	n, err := a.currentNode(c, s)
	if err != nil {
		return nodeRecord{}, err
	}
	id := chatAccountID(n.Tenant, n.Owner)
	if !a.chatAccountAllowed(s, n.Owner, n.Tenant) || s.ChatPrimaryDevices[id] != n.ID {
		return nodeRecord{}, missing()
	}
	if chatNodeStatus(n, at) != "available" {
		return nodeRecord{}, chatDeviceUnavailable()
	}
	return n, nil
}

func (a *API) chatNodePoll(c *gin.Context) {
	obj, err := chatReadObject(c, 128, chatBadRequest(), "wait_seconds")
	wait := int(chatPollWait / time.Second)
	if err == nil && obj["wait_seconds"] != nil &&
		(json.Unmarshal(obj["wait_seconds"], &wait) != nil || wait < 0 || wait > int(chatPollWait/time.Second)) {
		err = chatBadRequest()
	}
	if err != nil {
		respondError(c, err)
		return
	}
	var nodeID string
	var poll *chatRelayPoll
	var timer *time.Timer
	defer func() {
		if poll != nil {
			timer.Stop()
			a.nodeExecGate.Lock()
			if a.chatRelay.polls[nodeID] == poll {
				delete(a.chatRelay.polls, nodeID)
			}
			a.nodeExecGate.Unlock()
		}
	}()
	timedOut := false
	for c.Request.Context().Err() == nil {
		a.nodeExecGate.Lock()
		done := func() bool {
			defer a.nodeExecGate.Unlock()
			var node nodeRecord
			var at time.Time
			var job *chatRelayJob
			err = a.readChatState(c.Request.Context(), func(s *State) error {
				at = a.Engine.now()
				var err error
				node, err = a.chatMachineNode(c, s, at)
				if err != nil {
					return err
				}
				active := a.chatRelay.polls[node.ID]
				if poll != nil && active != poll {
					return missing()
				}
				if poll == nil && active != nil {
					return problem(409, "chat_poll_active", "A poll is already active for this device")
				}
				if !timedOut {
					for job = a.chatRelay.claim(node, at); job != nil; job = a.chatRelay.claim(node, at) {
						err := a.chatJobAllowed(s, job, at)
						if err == nil {
							break
						}
						job.resolve(nil, err)
					}
				}
				return nil
			})
			if err == nil && c.Request.Context().Err() == nil && job != nil && job.active(a.Engine.now()) {
				job.claimed = true
				writeChatResponse(c, http.StatusOK, job.cmd)
				return true
			}
			if err == nil && wait > 0 && poll == nil {
				nodeID = node.ID
				poll, err = a.chatRelay.addPoll(nodeID)
				if err == nil {
					end := chatFirstDeadline(at.Add(time.Duration(wait)*time.Second), node.ExpiresAt, node.LastSeenAt.Add(nodeOnlineTTL))
					timer = time.NewTimer(end.Sub(a.Engine.now()))
				}
			}
			return false
		}()
		if done {
			return
		}
		if err != nil {
			if c.Request.Context().Err() == nil {
				respondError(c, err)
			}
			return
		}
		if wait == 0 || timedOut {
			c.Status(http.StatusNoContent)
			return
		}
		select {
		case <-c.Request.Context().Done():
			return
		case <-timer.C:
			timedOut = true
		case <-poll.wake:
		}
	}
}

func (a *API) chatNodeResult(c *gin.Context) {
	count := a.chatRelay.resultBodies.Add(1)
	defer a.chatRelay.resultBodies.Add(-1)
	if count > chatResultReaders {
		respondError(c, chatBusy())
		return
	}
	obj, err := chatReadObject(c, chatResultBodyLimit, chatBadResult(), "request_id", "result", "error")
	var requestID string
	if err == nil && (json.Unmarshal(obj["request_id"], &requestID) != nil || !nodeOpaque(requestID, "chreq_") ||
		((obj["result"] == nil) == (obj["error"] == nil))) {
		err = chatBadResult()
	}
	if err != nil {
		respondError(c, err)
		return
	}
	a.nodeExecGate.Lock()
	defer a.nodeExecGate.Unlock()
	var job *chatRelayJob
	err = a.readChatState(c.Request.Context(), func(s *State) error {
		at := a.Engine.now()
		n, err := a.chatMachineNode(c, s, at)
		if err != nil {
			return err
		}
		job = a.chatRelay.claimed(n, requestID, at)
		if job == nil {
			return chatRequestGone()
		}
		if err := a.chatJobAllowed(s, job, at); err != nil {
			job.resolve(nil, err)
			return chatRequestGone()
		}
		return nil
	})
	if err != nil {
		respondError(c, err)
		return
	}
	var result any
	var resultErr error
	var ok bool
	if obj["error"] != nil {
		resultErr, ok = chatNodeFailure(obj["error"], job.cmd.Operation)
	} else {
		result, ok = normalizeChatResult(job.cmd, obj["result"])
	}
	if !ok {
		respondError(c, chatBadResult())
		return
	}
	if !job.active(a.Engine.now()) || c.Request.Context().Err() != nil {
		respondError(c, chatRequestGone())
		return
	}
	job.resolve(result, resultErr)
	a.chatRelay.signal(job.nodeID)
	c.Status(http.StatusNoContent)
}
