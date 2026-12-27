package core

import (
	"context"
	"slices"
	"sync/atomic"
	"time"
)

const (
	chatOperationTimeout = 20 * time.Second
	chatPollWait         = 15 * time.Second
	chatStateTimeout     = 2 * time.Second
	chatRelayLimit       = 32
	chatNodeQueueLimit   = 4
	chatPollLimit        = 64
	chatResultReaders    = 8
)

// The relay and the authoritative authorization changes share API.nodeExecGate.
// No storage transaction or execution lock is held while waiting for a peer.
type chatHistoryRelay struct {
	jobs          []*chatRelayJob
	polls         map[string]*chatRelayPoll
	browserBodies atomic.Int32
	resultBodies  atomic.Int32
}

type chatRelayPoll struct {
	wake chan struct{}
}

type chatRelayJob struct {
	cmd        chatHistoryCommand
	nodeID     string
	nodeTag    string
	sessionTag string
	ctx        context.Context
	ready      chan struct{}
	claimed    bool
	resolved   bool
	result     any
	err        error
}

func chatBusy() error {
	return problem(429, "chat_relay_busy", "Chat history is busy")
}

func chatRequestGone() error {
	return problem(404, "chat_request_gone", "Chat history request is no longer active")
}

func chatPrimaryChanged() error {
	return problem(409, "chat_primary_changed", "Primary device has changed")
}

func chatDeviceUnavailable() error {
	return problem(503, "chat_device_unavailable", "Primary device is unavailable")
}

func chatTimedOut() error {
	return problem(504, "chat_device_timeout", "Primary device did not confirm the operation")
}

func chatSignedOut() error {
	return problem(401, "unauthenticated", "Sign in required")
}

func (j *chatRelayJob) active(at time.Time) bool {
	return !j.resolved && j.ctx.Err() == nil && at.Before(j.cmd.ExpiresAt)
}

func (j *chatRelayJob) resolve(result any, err error) {
	j.result, j.err = result, err
	if !j.resolved {
		j.resolved = true
		close(j.ready)
	}
}

func (r *chatHistoryRelay) signal(nodeID string) {
	if poll := r.polls[nodeID]; poll != nil {
		select {
		case poll.wake <- struct{}{}:
		default:
		}
	}
}

func (r *chatHistoryRelay) enqueue(job *chatRelayJob) error {
	if len(r.jobs) >= chatRelayLimit {
		return chatBusy()
	}
	onNode := 0
	for _, j := range r.jobs {
		if j.nodeID == job.nodeID && !j.resolved {
			onNode++
		}
	}
	if onNode >= chatNodeQueueLimit {
		return chatBusy()
	}
	r.jobs = append(r.jobs, job)
	r.signal(job.nodeID)
	return nil
}

func (r *chatHistoryRelay) remove(job *chatRelayJob) {
	if idx := slices.Index(r.jobs, job); idx != -1 {
		r.jobs = slices.Delete(r.jobs, idx, idx+1)
		r.signal(job.nodeID)
	}
}

func (r *chatHistoryRelay) claim(n nodeRecord, at time.Time) *chatRelayJob {
	var next *chatRelayJob
	for _, j := range r.jobs {
		if j.nodeID != n.ID || j.nodeTag != n.TokenTag || !j.active(at) {
			continue
		}
		if j.claimed {
			return nil
		}
		if next == nil {
			next = j
		}
	}
	return next
}

func (r *chatHistoryRelay) claimed(n nodeRecord, requestID string, at time.Time) *chatRelayJob {
	for _, j := range r.jobs {
		if j.cmd.RequestID == requestID && j.nodeID == n.ID && j.nodeTag == n.TokenTag && j.claimed && j.active(at) {
			return j
		}
	}
	return nil
}

func (r *chatHistoryRelay) invalidate(affected func(*chatRelayJob) bool, err error) {
	for _, j := range r.jobs {
		if affected(j) {
			j.cmd.Title, j.cmd.Messages = "", nil
			j.resolve(nil, err)
			r.signal(j.nodeID)
		}
	}
}

func (r *chatHistoryRelay) invalidateNode(nodeID string, err error) {
	r.invalidate(func(j *chatRelayJob) bool { return j.nodeID == nodeID }, err)
	r.signal(nodeID)
	delete(r.polls, nodeID)
}

func (r *chatHistoryRelay) addPoll(nodeID string) (*chatRelayPoll, error) {
	if r.polls[nodeID] != nil {
		return nil, problem(409, "chat_poll_active", "A poll is already active for this device")
	}
	if len(r.polls) >= chatPollLimit {
		return nil, chatBusy()
	}
	if r.polls == nil {
		r.polls = make(map[string]*chatRelayPoll)
	}
	poll := &chatRelayPoll{wake: make(chan struct{}, 1)}
	r.polls[nodeID] = poll
	return poll, nil
}
