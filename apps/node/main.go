package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

var namePattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} _.-]{0,39}$`)
var errUsage = errors.New("use: aetherhub-node {pair --name NAME | run | status | pause | logout | forget | doctor | selftest | version}")

type deviceStart struct {
	Secret    string    `json:"device_secret"`
	UserCode  string    `json:"user_code"`
	URI       string    `json:"verification_uri"`
	ExpiresAt time.Time `json:"expires_at"`
	Interval  int       `json:"interval_seconds"`
}
type devicePoll struct {
	Status string `json:"status"`
	credential
}

type heartbeat struct {
	ID        string    `json:"node_id"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
	Interval  int       `json:"heartbeat_interval_seconds"`
}
type leaseState struct {
	ID       string    `json:"task_id"`
	Status   string    `json:"status"`
	Deadline time.Time `json:"lease_expires_at"`
}

func wait(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func performPair(ctx context.Context, api *apiClient, out io.Writer, dir, name string) error {
	err := pairWithCode(ctx, api, dir, name, version, func(code string) {
		fmt.Fprintln(out, "Open this exact site yourself, sign in, and compare the device name before approving:", verificationURI)
		fmt.Fprintln(out, "This device code expires soon. Do not share it:", code)
	})
	if err == nil {
		fmt.Fprintln(out, "Paired. Run `aetherhub-node run` to accept only the listed CPU tasks.")
	}
	return err
}

func pairWithCode(ctx context.Context, api *apiClient, dir, name, clientVersion string, showCode func(string)) error {
	if showCode == nil || runtime.GOARCH != "amd64" || (runtime.GOOS != "windows" && runtime.GOOS != "linux") || len(name) > 80 || !namePattern.MatchString(name) {
		return errUsage
	}
	if _, e := os.Lstat(filepath.Join(dir, credName)); !os.IsNotExist(e) {
		return errors.New("existing local node credential: revoke/logout before pairing")
	}
	var begin deviceStart
	stamp := time.Now()
	status, e := api.post(ctx, "/api/node/device/start", "", map[string]string{"name": name, "platform": runtime.GOOS, "arch": runtime.GOARCH, "version": clientVersion}, &begin)
	if e != nil {
		return e
	}
	if status != http.StatusCreated {
		return errClosed
	}
	if !deviceSecret.MatchString(begin.Secret) || !humanCode.MatchString(begin.UserCode) || begin.URI != verificationURI || begin.Interval != 5 ||
		!begin.ExpiresAt.After(time.Now()) || begin.ExpiresAt.After(stamp.Add(5*time.Minute+8*time.Second)) {
		return errUnconfirmed
	}
	if ctx.Err() != nil {
		return errors.New("pairing stopped; verify any approved device in My Nodes")
	}
	showCode(begin.UserCode)
	localDeadline := begin.ExpiresAt
	if x := stamp.Add(5 * time.Minute); x.Before(localDeadline) {
		localDeadline = x
	}
	local, cancel := context.WithDeadline(ctx, localDeadline)
	defer cancel()
	for wait(local, 5*time.Second) {
		var p devicePoll
		status, e = api.post(local, "/api/node/device/poll", "", map[string]string{"device_secret": begin.Secret}, &p)
		if e != nil {
			return errors.New("pairing poll unconfirmed; check My Nodes and revoke any unexpected approval before trying again")
		}
		if status == http.StatusTooManyRequests {
			continue
		} // A definitive no-consumption early response; wait full interval.
		if status != http.StatusOK {
			return errClosed
		}
		switch p.Status {
		case "pending":
			if p.NodeID != "" || p.Token != "" || !p.ExpiresAt.IsZero() {
				return errUnconfirmed
			}
		case "expired", "denied":
			return errClosed
		case "approved":
			if !p.credential.valid(time.Now()) || p.ExpiresAt.After(time.Now().Add(30*24*time.Hour+8*time.Second)) || saveCredential(dir, p.credential) != nil {
				return errors.New("paired credential could not be saved; revoke the device in My Nodes before trying again")
			}
			return nil
		default:
			return errUnconfirmed
		}
	}
	return errors.New("pairing stopped or expired; verify any approved device in My Nodes")
}

func action(ctx context.Context, api *apiClient, c credential, path string) error {
	s, e := api.post(ctx, "/api/node/"+path, c.Token, struct{}{}, nil)
	if e != nil {
		return e
	}
	if s != http.StatusNoContent && s != http.StatusOK {
		return errClosed
	}
	return nil
}

func runTask(ctx context.Context, api *apiClient, c credential) error {
	var t taskClaim
	st, e := api.post(ctx, "/api/node/task/claim", c.Token, struct{}{}, &t)
	if e != nil {
		return e
	}
	if st == http.StatusNoContent {
		return nil
	}
	if st != http.StatusOK {
		return errClosed
	}
	now := time.Now()
	if !taskID.MatchString(t.ID) || !taskLease.MatchString(t.Lease) || !t.Deadline.After(now) || t.Deadline.After(now.Add(31*time.Second)) {
		return errUnconfirmed
	}
	local, cancel := context.WithDeadline(ctx, t.Deadline)
	defer cancel()
	path := "/api/node/task/" + t.ID
	var check leaseState
	s, e := api.send(local, http.MethodGet, path, c.Token, t.Lease, nil, &check)
	if e != nil {
		return e
	}
	if s == http.StatusNotFound || s == http.StatusGone {
		return nil
	}
	if s != http.StatusOK || check.ID != t.ID {
		return errClosed
	}
	if check.Status != "LEASED" {
		return nil
	}
	if !check.Deadline.Equal(t.Deadline) || local.Err() != nil {
		return errUnconfirmed
	}
	result, e := execute(local, t)
	if local.Err() != nil {
		return nil
	}
	if e != nil {
		result = taskResult{Outcome: "failed"}
	}
	var ack leaseState
	s, e = api.send(local, http.MethodPost, path+"/complete", c.Token, t.Lease, result, &ack)
	if e != nil {
		return e
	}
	if s == http.StatusConflict || s == http.StatusGone || s == http.StatusNotFound {
		return nil
	}
	if s != http.StatusOK || ack.ID != t.ID ||
		(result.Outcome == "succeeded" && ack.Status != "SUCCEEDED") || (result.Outcome == "failed" && ack.Status != "RECONCILING") {
		return errUnconfirmed
	}
	return nil
}

var errNodePaused = errors.New("node paused by owner")

func runNode(ctx context.Context, api *apiClient, c credential, out io.Writer) error {
	path, e := sidecarPath()
	if e == nil {
		e = probeMedia(ctx, path)
	}
	if errors.Is(e, errMediaUncertain) {
		return e
	}
	capabilities := append([]string(nil), kinds...)
	if e == nil {
		capabilities = append(capabilities, gpuCapability)
	} else {
		path = ""
	}
	return runNodeWithCapabilities(ctx, api, c, out, path, capabilities)
}

func runNodeWithCapabilities(ctx context.Context, api *apiClient, c credential, out io.Writer, path string, capabilities []string) error {
	return runNodeMode(ctx, api, c, out, path, capabilities, false)
}

func runNodeMode(ctx context.Context, api *apiClient, c credential, out io.Writer, path string, capabilities []string, base bool) error {
	return runNodeProfile(ctx, api, c, out, path, capabilities, base, false)
}

func runNodeProfile(ctx context.Context, api *apiClient, c credential, out io.Writer, path string, capabilities []string, base, gpuOnly bool) error {
	if gpuOnly && (base || path == "" || len(capabilities) != 1 || capabilities[0] != gpuCapability) {
		return errMedia
	}
	if base {
		path, capabilities = "", append([]string(nil), kinds...)
	}
	if err := action(ctx, api, c, "resume"); err != nil {
		return err
	}
	if path == "" && !base {
		fmt.Fprintln(out, "LiveTalking CUDA unavailable: local sidecar probe did not pass. Only separate CPU chores are offered (no GPU fallback).")
	} else if !base && !gpuOnly {
		fmt.Fprintln(out, "LiveTalking CUDA verified locally. GPU work requires your authorized application session.")
	}
	if !base && !gpuOnly {
		fmt.Fprintln(out, "Running in the foreground; Ctrl+C requests pause. No incoming connections.")
	}
	nextBeat := time.Time{}
	beat := func(local context.Context) error {
		if time.Now().Before(nextBeat) {
			return nil
		}
		var result heartbeat
		t := time.Now()
		s, e := api.post(local, "/api/node/heartbeat", c.Token, map[string][]string{"capabilities": capabilities}, &result)
		if e != nil {
			return e
		}
		if s != http.StatusOK || result.Interval != 15 || result.ID != c.NodeID || !result.ExpiresAt.Equal(c.ExpiresAt) {
			return errClosed
		}
		if result.Status == "paused" {
			return errNodePaused
		}
		if result.Status != "online" {
			return errClosed
		}
		if nextBeat.IsZero() {
			if base {
				fmt.Fprintln(out, "Running: fixed CPU tasks only. No GPU or telemetry transmission.")
			} else if gpuOnly {
				fmt.Fprintln(out, guiCUDAOnlineLine)
			}
		}
		nextBeat = t.Add(15 * time.Second)
		return nil
	}
	for ctx.Err() == nil && c.ExpiresAt.After(time.Now()) {
		e := beat(ctx)
		if e == nil {
			claimed := false
			if !base {
				claimed, e = claimMedia(ctx, api, c, path, beat, out)
			}
			if !gpuOnly && !claimed && e == nil {
				e = runTask(ctx, api, c)
			}
		}
		if errors.Is(e, errMediaUncertain) {
			return e
		}
		if errors.Is(e, errNodePaused) {
			if base || gpuOnly {
				fmt.Fprintln(out, "Paused by account; local worker stopped.")
			} else {
				fmt.Fprintln(out, "Node was paused; worker stopped.")
			}
			return nil
		}
		if e != nil {
			if ctx.Err() != nil {
				break
			}
			return e
		}
		if !wait(ctx, 5*time.Second) {
			break
		}
	}
	if ctx.Err() != nil {
		stop, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if e := action(stop, api, c, "pause"); e != nil {
			return errors.New("stopped locally; server pause unconfirmed, verify the node in My Nodes")
		}
		if base || gpuOnly {
			fmt.Fprintln(out, "Stopped locally and server pause confirmed.")
		} else {
			fmt.Fprintln(out, "Paused.")
		}
		return nil
	}
	return errCredential
}

func selftest(out io.Writer) error {
	s := "版本验收需要在周五完成。版本验收包括测试、回滚和依赖校验。请保留测试记录。"
	sum, e := summarize(s)
	if e != nil || sum == "" {
		return errWork
	}
	for _, line := range strings.Split(sum, "\n") {
		if !strings.Contains(s, line) {
			return errWork
		}
	}
	a, e := drawFrame(context.Background(), 11)
	if e != nil || len(a) < 100 {
		return errWork
	}
	fmt.Fprintln(out, "Local CPU smoke passed: extractive summary and original PNG. No network or GPU.")
	return nil
}

// Only the tagged Windows GUI installs this entry point; the independent
// foreground/sidecar CLI remains the default build.
var guiRunner func(context.Context) error
var guiLifetimeLock func() (*os.File, error)
var guiStartupUnavailable func()

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if guiRunner != nil {
		// A Windows base executable must not fall through to the GPU-capable CLI
		// when a desktop shortcut or untrusted caller supplies arguments.
		if len(os.Args) != 1 || guiLifetimeLock == nil {
			os.Exit(2)
		}
		lock, err := guiLifetimeLock()
		if err != nil {
			if guiStartupUnavailable != nil {
				guiStartupUnavailable()
			}
			os.Exit(2)
		}
		err = guiRunner(ctx)
		_ = lock.Close()
		if err != nil {
			os.Exit(2)
		}
		return
	}
	if err := cli(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

func cli(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	if args[0] == "pair" {
		f := flag.NewFlagSet("pair", flag.ContinueOnError)
		f.SetOutput(io.Discard)
		name := f.String("name", "AetherHub workstation", "local display name")
		if f.Parse(args[1:]) != nil || f.NArg() != 0 {
			return errUsage
		}
		dir, e := privateDir()
		if e != nil {
			return e
		}
		return performPair(ctx, newAPI(), out, dir, *name)
	}
	if len(args) != 1 {
		return errUsage
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(out, "AetherHub Node", version)
		return nil
	case "selftest":
		return selftest(out)
	case "run", "status", "pause", "logout", "forget", "doctor":
	default:
		return errUsage
	}
	dir, e := privateDir()
	if e != nil {
		return e
	}
	if args[0] == "doctor" || args[0] == "run" {
		lock, e := localNodeLock(dir)
		if e != nil {
			return errors.New("another local node or GPU probe may be active; stop it before continuing")
		}
		defer lock.Close()
		if args[0] == "doctor" {
			path, e := sidecarPath()
			if e != nil {
				return e
			}
			if e = probeMedia(ctx, path); e != nil {
				return e
			}
			fmt.Fprintln(out, "LiveTalking CUDA + offline Mandarin + local process release verified. No network or cloud.")
			return nil
		}
	}
	if args[0] == "forget" {
		if e = forgetCredential(dir); e != nil {
			return e
		}
		fmt.Fprintln(out, "Local credential erased; revoke the remote node in My Nodes if it was not logged out.")
		return nil
	}
	c, e := loadCredential(dir, time.Now())
	if e != nil {
		return e
	}
	if args[0] == "status" {
		fmt.Fprintln(out, "Paired locally; credential expires", c.ExpiresAt.UTC().Format(time.RFC3339), "(offline status only)")
		return nil
	}
	api := newAPI()
	if args[0] == "run" {
		return runNode(ctx, api, c, out)
	}
	if e = action(ctx, api, c, args[0]); e != nil {
		return e
	}
	if args[0] == "logout" {
		if e = forgetCredential(dir); e != nil {
			return e
		}
		fmt.Fprintln(out, "Logged out and removed the local node credential.")
	} else {
		fmt.Fprintln(out, "Paused.")
	}
	return nil
}
