package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const sessionRoute = "/api/node/session/"
const sessionCeiling = 10 * time.Minute
const maximumLeaseMS = 10000
const maximumGeneration int64 = 9007199254740991

var errSession = errors.New("local GPU session stopped; no media was substituted or retried")

type gpuClaim struct {
	ID         string `json:"session_id"`
	App        string `json:"app_id"`
	Capability string `json:"capability"`
	Lease      string `json:"lease"`
	LeaseMS    int    `json:"lease_ms"`
	Generation int64  `json:"generation"`
}
type gpuCommand struct {
	LeaseMS    int   `json:"lease_ms"`
	Generation int64 `json:"generation"`
	Command    *struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	} `json:"command,omitempty"`
}
type gpuChunk struct {
	Type       string `json:"type"`
	Generation int64  `json:"generation"`
	Seq        int    `json:"seq"`
	Data       string `json:"data"`
}
type gpuConflict struct {
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func deadlineSince(start time.Time, ms int, cap time.Time) (time.Time, bool) {
	if ms < 1 || ms > maximumLeaseMS {
		return time.Time{}, false
	}
	d := start.Add(time.Duration(ms) * time.Millisecond)
	if cap.Before(d) {
		d = cap
	}
	return d, d.After(time.Now())
}

func validSpeech(text string) bool {
	return len(text) > 0 && len(text) <= 600 && utf8.ValidString(text) && utf8.RuneCountInString(text) <= 120 && strings.TrimSpace(text) != "" &&
		strings.IndexFunc(text, unicode.IsControl) < 0
}

func validatePacket(p mediaPacket) bool {
	// Our closed, reviewed sidecar uses smaller output than Core permits. An
	// oversized or non-paired output is not a fallback or silently trimmed frame.
	if p.Type != "packet" || p.Utterance < 1 || p.Utterance > maximumGeneration || p.Capability != "" || p.Available || len(p.JPEG) > 27308 || len(p.PCM) != 4268 {
		return false
	}
	j, e := base64.StdEncoding.Strict().DecodeString(p.JPEG)
	if e != nil || len(j) > 20480 {
		return false
	}
	cfg, e := jpeg.DecodeConfig(bytes.NewReader(j))
	if e != nil || cfg.Width != 320 || cfg.Height != 180 {
		return false
	}
	a, e := base64.StdEncoding.Strict().DecodeString(p.PCM)
	return e == nil && len(a) == 3200
}

func gpuPost(ctx context.Context, api *apiClient, c credential, t gpuClaim, phase string, in, out any) (int, error) {
	return api.send(ctx, http.MethodPost, sessionRoute+t.ID+"/"+phase, c.Token, t.Lease, in, out)
}

func claimMedia(ctx context.Context, api *apiClient, c credential, path string, beat func(context.Context) error, out io.Writer) (bool, error) {
	if path == "" {
		return false, nil
	}
	var t gpuClaim
	start := time.Now()
	status, e := api.post(ctx, sessionRoute+"claim", c.Token, struct{}{}, &t)
	if e != nil {
		return false, e
	}
	if status == http.StatusNoContent {
		return false, nil
	}
	if status != http.StatusOK {
		return false, errClosed
	}
	if !gpuSessionID.MatchString(t.ID) || !gpuLease.MatchString(t.Lease) || t.App != "livetalking" || t.Capability != gpuCapability || t.Generation < 1 || t.Generation > maximumGeneration {
		return true, errUnconfirmed
	}
	cap := start.Add(sessionCeiling)
	until, ok := deadlineSince(start, t.LeaseMS, cap)
	if !ok {
		return true, errUnconfirmed
	}
	child, e := startMedia(path, "run", until)
	if e != nil {
		// A failure to confirm the actual process tree must never send a false end
		// receipt or let this worker claim a second session.
		if errors.Is(e, errMediaUncertain) {
			return true, e
		}
		return true, confirmMediaEnd(api, c, t, "failed", e)
	}
	e = driveMedia(ctx, api, c, t, child, until, cap, beat)
	release := child.finish()
	if !release.empty {
		return true, errMediaUncertain
	}
	why := "stopped"
	if release.reset {
		fmt.Fprintln(out, "Local media release: CUDA reset reported; owned process tree empty.")
	} else {
		fmt.Fprintln(out, "Local media release: owned process tree empty; graceful CUDA reset not verified.")
		if e == nil {
			e = errSession
		}
	}
	if e != nil {
		why = "failed"
	}
	return true, confirmMediaEnd(api, c, t, why, e)
}

func confirmMediaEnd(api *apiClient, c credential, t gpuClaim, why string, prior error) error {
	// Local verification is complete before sending. The only cleanup write may
	// outlast the canceled browser/worker context, but never retries or renews.
	release, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	s, e := gpuPost(release, api, c, t, "end", map[string]string{"reason": why}, nil)
	if e != nil || s != http.StatusNoContent {
		return errUnconfirmed
	}
	return prior
}

func driveMedia(ctx context.Context, api *apiClient, c credential, t gpuClaim, m *mediaChild, until, cap time.Time, beat func(context.Context) error) error {
	generation := t.Generation
	var seq int
	var active, ready bool
	var nextSend time.Time
	nextPoll := time.Now()
	startup := time.Now().Add(30 * time.Second)
	for {
		if ctx.Err() != nil || !cap.After(time.Now()) {
			return nil
		}
		if !until.After(time.Now()) || (!ready && !startup.After(time.Now())) {
			return errSession
		}
		select {
		case <-m.waitDone:
			return errSession
		default:
		}
		now := time.Now()
		if !now.Before(nextPoll) {
			local, cancel := context.WithDeadline(ctx, until)
			var cmd gpuCommand
			s, e := gpuPost(local, api, c, t, "command", struct{}{}, &cmd)
			cancel()
			if ctx.Err() != nil {
				return nil
			}
			if e != nil {
				return e
			}
			if s == http.StatusGone {
				return nil
			}
			if s != http.StatusOK {
				return errClosed
			}
			newLimit, ok := deadlineSince(now, cmd.LeaseMS, cap)
			if !ok || !m.extend(newLimit) || cmd.Generation < generation || cmd.Generation > maximumGeneration {
				return errSession
			}
			until = newLimit
			nextPoll = now.Add(time.Second)
			if cmd.Generation > generation {
				generation = cmd.Generation
				seq = 0
				active = false
				nextSend = time.Time{}
				kind, text := "interrupt", ""
				if cmd.Command != nil {
					switch cmd.Command.Type {
					case "speak":
						if !ready || !validSpeech(cmd.Command.Text) {
							return errSession
						}
						active = true
						kind, text = "speak", cmd.Command.Text
					case "interrupt":
						if cmd.Command.Text != "" {
							return errSession
						}
					default:
						return errSession
					}
				}
				if e := m.send(kind, generation, text); e != nil {
					return e
				}
			}
			// The same foreground worker is responsible for normal online state while
			// its GPU is busy; heartbeat is not a session renewal or an extra claim.
			local, cancel = context.WithDeadline(ctx, until)
			e = beat(local)
			cancel()
			if e != nil {
				if ctx.Err() != nil {
					return nil
				}
				return e
			}
		}
		if ready && time.Now().Before(nextSend) {
			if !wait(ctx, 20*time.Millisecond) {
				return nil
			}
			continue
		}
		var p mediaPacket
		select {
		case <-ctx.Done():
			return nil
		case <-m.waitDone:
			return errSession
		case p = <-m.output:
		case <-time.After(40 * time.Millisecond):
			continue
		}
		if !ready {
			if p != (mediaPacket{Type: "ready"}) {
				return errSession
			}
			local, cancel := context.WithDeadline(ctx, until)
			s, e := gpuPost(local, api, c, t, "ready", struct{}{}, nil)
			cancel()
			if ctx.Err() != nil {
				return nil
			}
			if e != nil {
				return e
			}
			if s == http.StatusGone {
				return nil
			}
			if s != http.StatusNoContent {
				return errClosed
			}
			ready = true
			nextPoll = time.Now()
			continue
		}
		if p.Type != "packet" {
			return errSession
		}
		if !active || p.Utterance != generation {
			continue
		}
		if !validatePacket(p) {
			return errSession
		}
		t0 := time.Now()
		for _, media := range []struct{ kind, data string }{{"video", p.JPEG}, {"audio", p.PCM}} {
			var conflict gpuConflict
			local, cancel := context.WithDeadline(ctx, until)
			s, e := gpuPost(local, api, c, t, "chunk", gpuChunk{Type: media.kind, Generation: generation, Seq: seq + 1, Data: media.data}, &conflict)
			cancel()
			if ctx.Err() != nil {
				return nil
			}
			if e != nil {
				return e
			}
			if s == http.StatusGone {
				return nil
			}
			if s == http.StatusConflict && conflict.Error.Code == "STALE_GENERATION" {
				// One old packet can be in flight as Core advances the generation. Drop
				// its paired audio/video and pull the authoritative next command once.
				active = false
				nextPoll = time.Now()
				break
			}
			if s != http.StatusNoContent {
				return errClosed
			}
			seq++
		}
		nextSend = t0.Add(100 * time.Millisecond)
		if p.Final {
			active = false
		}
	}
}
