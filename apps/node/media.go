package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unicode/utf8"
)

const gpuCapability = "livetalking-cuda-v1"

var errMedia = errors.New("verified local LiveTalking CUDA sidecar is unavailable")
var errMediaUncertain = errors.New("local media process release unconfirmed; do not start another session")

type mediaPacket struct {
	Type       string `json:"type"`
	Utterance  int64  `json:"utterance,omitempty"`
	JPEG       string `json:"jpeg,omitempty"`
	PCM        string `json:"pcm,omitempty"`
	Final      bool   `json:"final,omitempty"`
	Capability string `json:"capability,omitempty"`
	Available  bool   `json:"available,omitempty"`
}

type mediaChild struct {
	limit      sync.Mutex
	timer      *time.Timer
	until      time.Time
	proc       *processBoundary
	stopReader chan struct{}
	waitDone   chan struct{}
	waitErr    error
	scanErr    bool
	released   bool // valid terminal reset marker; read only after waitDone
	output     chan mediaPacket
	input      chan []byte
	killFired  bool
}

func sidecarPath() (string, error) {
	self, e := os.Executable()
	if e != nil {
		return "", errMedia
	}
	self, e = filepath.EvalSymlinks(self)
	if e != nil {
		return "", errMedia
	}
	return sidecarFromRoot(filepath.Dir(self))
}

func sidecarFromRoot(root string) (string, error) {
	dir := filepath.Join(root, "local-media")
	name := "aetherhub-media"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	for _, x := range []struct {
		p   string
		dir bool
	}{{dir, true}, {path, false}} {
		i, e := os.Lstat(x.p)
		if e != nil || i.IsDir() != x.dir || i.Mode()&os.ModeSymlink != 0 || (!x.dir && !i.Mode().IsRegular()) {
			return "", errMedia
		}
		resolved, e := filepath.EvalSymlinks(x.p)
		if e != nil || resolved != x.p || runtime.GOOS == "linux" && (i.Mode().Perm()&0022 != 0 || (!x.dir && i.Mode().Perm()&0100 == 0)) {
			return "", errMedia
		}
	}
	// Inventory is fixed by the downloaded archive or separately reviewed local
	// kit; we never search PATH or accept a path from Core or from the CLI.
	return path, nil
}

func childEnv() []string {
	if runtime.GOOS == "linux" {
		return []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	}
	vars := []string{}
	for _, k := range []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP"} {
		if v, ok := os.LookupEnv(k); ok {
			vars = append(vars, k+"="+v)
		}
	}
	if root := os.Getenv("SYSTEMROOT"); filepath.IsAbs(root) {
		vars = append(vars, "PATH="+filepath.Join(root, "System32"))
	}
	return vars
}

func startMedia(path, mode string, until time.Time) (*mediaChild, error) {
	if mode != "probe" && mode != "run" || path == "" || !until.After(time.Now()) {
		return nil, errMedia
	}
	cmd := exec.Command(path, mode)
	cmd.Dir = filepath.Dir(path)
	cmd.Env = childEnv()
	// Nil Stderr maps directly to the null device (no inherited log sink or
	// io.Copy goroutine to delay process reaping).
	b, e := newProcessBoundary(cmd)
	if e != nil {
		return nil, errMedia
	}
	stdin, e := cmd.StdinPipe()
	if e != nil {
		b.close()
		return nil, errMedia
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		_ = stdin.Close()
		b.close()
		return nil, errMedia
	}
	if e = cmd.Start(); e != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		b.close()
		return nil, errMedia
	}
	if e = b.attach(cmd); e != nil {
		_ = cmd.Process.Kill()
		b.kill()
		_ = stdin.Close()
		_ = stdout.Close()
		_ = cmd.Wait()
		recovered := b.empty()
		b.close()
		if recovered {
			return nil, errMedia
		}
		return nil, errMediaUncertain
	}
	child := &mediaChild{proc: b, output: make(chan mediaPacket, 3), input: make(chan []byte, 3), stopReader: make(chan struct{}), waitDone: make(chan struct{})}
	armed := child.extend(until)
	go func() {
		defer stdin.Close()
		for {
			select {
			case <-child.waitDone:
				return
			case line := <-child.input:
				if len(line) == 0 {
					return
				}
				if _, e := stdin.Write(line); e != nil {
					return
				}
			}
		}
	}()
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 32769), 32769)
		sc.Split(mediaLine)
		for sc.Scan() {
			p, ok := decodeMedia(sc.Bytes())
			if !ok {
				child.scanErr = true
				child.force()
				break
			}
			if child.released || (p.Type == "released" && (mode != "run" || p != (mediaPacket{Type: "released"}))) {
				child.scanErr = true
				child.force()
				break
			}
			if p.Type == "released" {
				child.released = true // OS accounting is still required below.
				continue
			}
			select {
			case child.output <- p:
			case <-child.stopReader:
			}
		}
		if sc.Err() != nil {
			child.scanErr = true
			child.force()
		}
		child.waitErr = cmd.Wait()
		close(child.waitDone)
	}()
	if !armed {
		// Starting/attaching a process must not consume the entire claim and
		// then send BOOT without an armed watchdog.
		child.force()
		if !child.finish().empty {
			return nil, errMediaUncertain
		}
		return nil, errMedia
	}
	child.input <- []byte("BOOT\n") // child starts no CUDA work before OS containment
	return child, nil
}

func mediaLine(data []byte, eof bool) (int, []byte, error) {
	if n := bytes.IndexByte(data, '\n'); n >= 0 {
		if n > 32767 || (n > 0 && data[n-1] == '\r') {
			return 0, nil, errMedia
		}
		return n + 1, data[:n], nil
	}
	if len(data) > 32767 || (eof && len(data) != 0) {
		return 0, nil, errMedia
	}
	return 0, nil, nil
}

func decodeMedia(line []byte) (p mediaPacket, ok bool) {
	if !utf8.Valid(line) {
		return p, false
	}
	d := json.NewDecoder(bytes.NewReader(line))
	if start, e := d.Token(); e != nil || start != json.Delim('{') {
		return p, false
	}
	seen := map[string]bool{}
	for d.More() {
		tok, e := d.Token()
		key, isString := tok.(string)
		if e != nil || !isString || seen[key] {
			return p, false
		}
		seen[key] = true
		var dst any
		switch key {
		case "type":
			dst = &p.Type
		case "utterance":
			dst = &p.Utterance
		case "jpeg":
			dst = &p.JPEG
		case "pcm":
			dst = &p.PCM
		case "final":
			dst = &p.Final
		case "capability":
			dst = &p.Capability
		case "available":
			dst = &p.Available
		default:
			return p, false
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, dst) != nil {
			return p, false
		}
	}
	if end, e := d.Token(); e != nil || end != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return p, false
	}
	switch p.Type {
	case "":
		return p, len(seen) == 2 && seen["capability"] && seen["available"]
	case "ready", "released":
		return p, len(seen) == 1 && seen["type"]
	case "packet":
		return p, len(seen) == 5 && seen["type"] && seen["utterance"] && seen["jpeg"] && seen["pcm"] && seen["final"]
	default:
		return p, false
	}
}

func (c *mediaChild) extend(until time.Time) bool {
	c.limit.Lock()
	defer c.limit.Unlock()
	now := time.Now()
	if c.killFired || !until.After(now) || (!c.until.IsZero() && !c.until.After(now)) {
		return false
	}
	c.until = until
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(time.Until(until), func() {
		c.limit.Lock()
		defer c.limit.Unlock()
		if !c.until.After(time.Now()) && !c.killFired {
			c.killFired = true
			c.proc.kill()
		}
	})
	return true
}
func (c *mediaChild) force() {
	c.limit.Lock()
	defer c.limit.Unlock()
	if !c.killFired {
		c.killFired = true
		c.proc.kill()
	}
}

func (c *mediaChild) send(kind string, gen int64, text string) error {
	if kind != "speak" && kind != "interrupt" && kind != "stop" {
		return errMedia
	}
	item := struct {
		Type       string `json:"type"`
		Generation int64  `json:"utterance"`
		Text       string `json:"text,omitempty"`
	}{kind, gen, text}
	// Encoder doesn't HTML-escape local literal text; this is a private pipe.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if e := enc.Encode(item); e != nil || b.Len() > 4096 {
		return errMedia
	}
	select {
	case <-c.waitDone:
		return errMedia
	case c.input <- b.Bytes():
		return nil
	default:
		return errMedia
	}
}

type mediaRelease struct {
	empty bool // OS boundary reports zero owned processes
	reset bool // clean sidecar exit with terminal reset marker, no force-kill
}

func (c *mediaChild) finish() mediaRelease {
	close(c.stopReader)
	_ = c.send("stop", 0, "")
	select {
	case c.input <- nil:
	default:
	}
	select {
	case <-c.waitDone:
	case <-time.After(2350 * time.Millisecond):
		c.force()
	}
	select {
	case <-c.waitDone:
		// The root process wait may complete just before Windows updates Job
		// accounting for an exiting root/descendant. Give a clean marker and
		// EOF a short chance to settle, without disarming the lease watchdog.
		if c.waitErr == nil && !c.scanErr && c.released {
			until := time.Now().Add(300 * time.Millisecond)
			for !c.proc.empty() && time.Now().Before(until) {
				time.Sleep(10 * time.Millisecond)
			}
		}
	case <-time.After(500 * time.Millisecond):
	}
	c.limit.Lock()
	defer c.limit.Unlock()
	if c.timer != nil {
		c.timer.Stop()
	}
	forced := c.killFired
	if !c.proc.empty() {
		c.proc.kill()
		forced = true
	}
	until := time.Now().Add(700 * time.Millisecond)
	for !c.proc.empty() && time.Now().Before(until) {
		time.Sleep(15 * time.Millisecond)
	}
	out := mediaRelease{empty: c.proc.empty()}
	select {
	case <-c.waitDone:
		out.reset = out.empty && !forced && c.waitErr == nil && !c.scanErr && c.released
	default:
	}
	c.proc.close()
	// Prevent a concurrent expired timer from referencing the closed job.
	c.killFired = true
	return out
}

func probeMedia(ctx context.Context, path string) error {
	until := time.Now().Add(12 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(until) {
		until = d
	}
	c, e := startMedia(path, "probe", until)
	if e != nil {
		return e
	}
	// Probe has no further input; wait for the single unambiguous result and EOF.
	c.input <- nil
	select {
	case <-ctx.Done():
		c.force()
	case <-c.waitDone:
	case <-time.After(time.Until(until)):
		c.force()
	}
	if !c.finish().empty {
		return errMediaUncertain
	}
	select {
	case <-c.waitDone:
		if c.waitErr != nil || c.scanErr || len(c.output) != 1 || ctx.Err() != nil {
			return errMedia
		}
		p := <-c.output
		if p.Type != "" || p.Capability != gpuCapability || !p.Available || p.Utterance != 0 || p.JPEG != "" || p.PCM != "" || p.Final {
			return errMedia
		}
		return nil
	default:
		return errMedia
	}
}
