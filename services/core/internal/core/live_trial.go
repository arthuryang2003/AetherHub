package core

import (
	"bytes"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	trialPending      = "PENDING"
	trialPreparing    = "PREPARING"
	trialRunning      = "RUNNING"
	trialStopping     = "STOPPING"
	trialStopped      = "STOPPED"
	trialReconcile    = "RECONCILING"
	trialExpired      = "EXPIRED"
	trialMaxChunks    = 300
	trialStartup      = 45 * time.Second
	trialExecution    = 30 * time.Second
	trialReceiptGrace = 5 * time.Second
	trialChunkBody    = 32 * 1024
	trialArmWindow    = 4 * time.Minute
	trialUTCLayout    = "2006-01-02T15:04:05Z"
)

type trialConfig struct {
	operator, tokenTag, gpuCredentialTag string
	armUntil                             time.Time
	armClosed                            atomic.Bool
	mu                                   sync.Mutex
	activeTag                            string
	text                                 string
	utterance, seq, chunks               int
	commandAt                            time.Time
	ended                                bool
	actionTags                           map[string]string
	stream                               chan trialEvent
}

func loadTrialConfig(accounts *accountSet, public bool) (*trialConfig, error) {
	mode, user, path := os.Getenv("CORE_LIVE_TRIAL_MODE"), os.Getenv("CORE_LIVE_TRIAL_OPERATOR_USERNAME"), os.Getenv("CORE_LIVE_TRIAL_WORKER_TOKEN_FILE")
	if mode == "" && user == "" && path == "" {
		return nil, nil
	}
	if mode != "local-workstation" || !public || accounts == nil || !filepath.IsAbs(path) {
		return nil, errors.New("LiveTalking trial requires local-workstation mode, public bearer, and an absolute worker credential path")
	}
	if _, ok := accounts.users[user]; !ok {
		return nil, errors.New("LiveTalking trial operator must be a verified private account")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 160 {
		return nil, errors.New("invalid LiveTalking trial worker credential file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("LiveTalking trial worker credential is unavailable")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 161))
	token := strings.TrimSpace(string(b))
	if err != nil || len(b) > 160 || !gpuCredentialPattern.MatchString(token) || strings.HasPrefix(token, "ab_") || strings.HasPrefix(token, "livelease_") {
		return nil, errors.New("invalid LiveTalking trial worker credential")
	}
	return &trialConfig{operator: user, tokenTag: digest("live-worker\x00" + token), gpuCredentialTag: digest("gpu-worker\x00" + token), armUntil: trialArmDeadline(os.Getenv("CORE_LIVE_TRIAL_ARM_UNTIL_UTC"), time.Now().UTC())}, nil
}

// Missing/invalid/expired admission windows do not prevent the ordinary API
// from starting. A configured worker can still submit its scoped cleanup receipt.
func trialArmDeadline(raw string, at time.Time) time.Time {
	d, err := time.Parse(trialUTCLayout, raw)
	if err != nil || d.Format(trialUTCLayout) != raw || !at.Before(d) || d.After(at.Add(trialArmWindow)) {
		return time.Time{}
	}
	return d.UTC()
}

func (g *trialConfig) armed(at time.Time) bool {
	if g == nil || g.armUntil.IsZero() || g.armClosed.Load() {
		return false
	}
	if !at.Before(g.armUntil) {
		g.armClosed.Store(true)
		return false
	}
	return true
}

func earlierTrialDeadline(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

type trialAction struct {
	Type      string `json:"type"`
	Utterance int    `json:"utterance"`
}
type trialRun struct {
	ID, Tenant, Operator, Instance, Key, Status                                               string
	CreatedAt, PendingDeadline, StartupDeadline, ExecutionDeadline, StopAt, ReleaseReportedAt time.Time
	ArmUntil, ClaimedAt                                                                       time.Time
	LeaseTag                                                                                  string
	StreamOpened                                                                              bool
	Utterance                                                                                 int
	Command                                                                                   string
	Actions                                                                                   map[string]trialAction
}

func (j *trialRun) deadlineDue(at time.Time) bool {
	if j == nil {
		return false
	}
	armDue := j.ArmUntil.IsZero() || !at.Before(j.ArmUntil)
	switch j.Status {
	case trialPending:
		return armDue || !at.Before(j.PendingDeadline)
	case trialPreparing:
		return armDue || !at.Before(j.StartupDeadline)
	case trialRunning:
		return armDue || !at.Before(j.ExecutionDeadline)
	case trialStopping:
		return !at.Before(j.StopAt.Add(trialReceiptGrace))
	}
	return false
}
func (j *trialRun) expire(at time.Time) {
	if !j.deadlineDue(at) {
		return
	}
	switch j.Status {
	case trialPending:
		j.Status = trialExpired
	case trialPreparing, trialRunning:
		j.StopAt = at
		j.Status = trialStopping
	case trialStopping:
		j.Status = trialReconcile
	}
}
func (j *trialRun) stop(at time.Time) {
	switch j.Status {
	case trialPending:
		j.Status = trialStopped
		j.StopAt = at
	case trialPreparing, trialRunning:
		j.Status = trialStopping
		j.StopAt = at
	}
}
func (j *trialRun) ownsLease(raw string) bool {
	return j.LeaseTag != "" && len(raw) == 58 && strings.HasPrefix(raw, "livelease_") && subtle.ConstantTimeCompare([]byte(j.LeaseTag), []byte(digest("live-task\x00"+raw))) == 1
}

type trialView struct {
	ID                string     `json:"id"`
	Instance          string     `json:"instance_id"`
	Mode              string     `json:"mode"`
	Status            string     `json:"status"`
	CreatedAt         time.Time  `json:"created_at"`
	StartupDeadline   *time.Time `json:"startup_deadline,omitempty"`
	ExecutionDeadline *time.Time `json:"execution_deadline,omitempty"`
	StopAt            *time.Time `json:"stop_requested_at,omitempty"`
	ReleaseReportedAt *time.Time `json:"worker_release_reported_at,omitempty"`
}

func (j *trialRun) view() trialView {
	return trialView{j.ID, j.Instance, "live-trial", j.Status, j.CreatedAt, timePointer(j.StartupDeadline), timePointer(j.ExecutionDeadline), timePointer(j.StopAt), timePointer(j.ReleaseReportedAt)}
}

type trialCommand struct {
	Type      string     `json:"type"`
	Utterance int        `json:"utterance"`
	Text      string     `json:"text,omitempty"`
	Deadline  *time.Time `json:"execution_deadline,omitempty"`
}
type trialPacket struct {
	Utterance int    `json:"utterance"`
	Seq       int    `json:"seq"`
	JPEG      string `json:"jpeg"`
	PCM       string `json:"pcm"`
	Rate      int    `json:"sample_rate"`
}

func (p trialPacket) valid() bool {
	if p.Utterance < 1 || p.Seq < 1 || p.Seq > trialMaxChunks || p.Rate != 16000 || len(p.JPEG) > base64.StdEncoding.EncodedLen(20*1024) || len(p.PCM) != base64.StdEncoding.EncodedLen(3200) {
		return false
	}
	jpg, e := base64.StdEncoding.Strict().DecodeString(p.JPEG)
	if e != nil || len(jpg) > 20*1024 || !bytes.HasSuffix(jpg, []byte{0xff, 0xd9}) {
		return false
	}
	pcm, e := base64.StdEncoding.Strict().DecodeString(p.PCM)
	if e != nil || len(pcm) != 3200 {
		return false
	}
	cfg, e := jpeg.DecodeConfig(bytes.NewReader(jpg))
	if e != nil || cfg.Width != 320 || cfg.Height != 180 {
		return false
	}
	_, e = jpeg.Decode(bytes.NewReader(jpg))
	return e == nil
}

type trialEvent struct {
	Type      string `json:"type"`
	Utterance *int   `json:"utterance,omitempty"`
	Status    string `json:"status,omitempty"`
	trialPacketEvent
}
type trialPacketEvent struct {
	Seq  int    `json:"seq,omitempty"`
	JPEG string `json:"jpeg,omitempty"`
	PCM  string `json:"pcm,omitempty"`
	Rate int    `json:"sample_rate,omitempty"`
}

func generation(kind string, id int) trialEvent { return trialEvent{Type: kind, Utterance: &id} }
func (g *trialConfig) publish(ev trialEvent) bool {
	if g.stream == nil {
		return false
	}
	select {
	case g.stream <- ev:
		return true
	default:
		return false
	}
}
func (g *trialConfig) reset(id int) {
	if g.stream == nil {
		return
	}
	for {
		select {
		case <-g.stream:
		default:
			g.publish(generation("reset", id))
			return
		}
	}
}
