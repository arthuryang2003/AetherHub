package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This helper is compiled only into the test process, copied under a fixed test
// name, and executes only bounded synthetic output. No GPU or network.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && strings.HasPrefix(filepath.Base(os.Args[0]), "node-test-sidecar") {
		code := testSidecar(os.Args[1])
		os.Exit(code)
	}
	os.Exit(m.Run())
}

func testSidecar(mode string) int {
	fixture := filepath.Base(filepath.Dir(os.Args[0]))
	if mode == "nested" {
		time.Sleep(8 * time.Second)
		return 0
	}
	in := bufio.NewReader(os.Stdin)
	if line, err := in.ReadString('\n'); err != nil || line != "BOOT\n" {
		return 10
	}
	if mode == "probe" {
		if fixture == "unavailable" {
			fmt.Println(`{"capability":"livetalking-cuda-v1","available":false}`)
			return 0
		}
		fmt.Println(`{"capability":"livetalking-cuda-v1","available":true}`)
		return 0
	}
	if mode != "run" {
		return 11
	}
	var nested *exec.Cmd
	if fixture == "nested" || fixture == "nested-forced" {
		nested = exec.Command(os.Args[0], "nested")
		if nested.Start() != nil || os.WriteFile("nested.pid", strconv.AppendInt(nil, int64(nested.Process.Pid), 10), 0600) != nil {
			return 12
		}
	}
	fmt.Println(`{"type":"ready"}`)
	if fixture == "forced" || fixture == "nested-forced" || fixture == "bad-frame" {
		if fixture == "bad-frame" {
			fmt.Print(strings.Repeat("x", 32769))
		}
		time.Sleep(8 * time.Second)
		return 12
	}
	line, _ := in.ReadString('\n')
	if !strings.Contains(line, `"type":"stop"`) {
		return 13
	}
	if nested != nil {
		_ = nested.Process.Kill()
		_ = nested.Wait()
	}
	if fixture == "missing-reset" {
		return 0
	}
	fmt.Println(`{"type":"released"}`)
	if fixture == "duplicate-reset" {
		fmt.Println(`{"type":"released"}`)
	}
	if fixture == "nonzero-reset" {
		return 14
	}
	return 0
}

func copyFixture(t *testing.T, mode string) string {
	t.Helper()
	p, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	d := filepath.Join(t.TempDir(), mode)
	if e = os.Mkdir(d, 0700); e != nil {
		t.Fatal(e)
	}
	name := "node-test-sidecar"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(d, name)
	if e = os.WriteFile(path, data, 0700); e != nil {
		t.Fatal(e)
	}
	return path
}

func TestSidecarStrictFraming(t *testing.T) {
	for _, s := range []string{`null`, `[]`, `{"type":"released","utterance":0}`, `{"type":"released","type":"released"}`, `{"type":"released"}{}`, `{"type":"ready","available":null}`, `{"TYPE":"ready"}`, `{"type":"packet","utterance":1,"jpeg":"x","pcm":"y"}`, `{"type":"ready"}x`} {
		if _, ok := decodeMedia([]byte(s)); ok {
			t.Fatalf("accepted %q", s)
		}
	}
	for _, s := range []string{`{"type":"ready"}`, `{"type":"released"}`, `{"type":"packet","utterance":1,"jpeg":"x","pcm":"y","final":false}`, `{"capability":"livetalking-cuda-v1","available":true}`} {
		if _, ok := decodeMedia([]byte(s)); !ok {
			t.Fatalf("rejected %q", s)
		}
	}
	if _, _, e := mediaLine([]byte(`{"type":"released"}`), true); e == nil {
		t.Fatal("truncated event accepted")
	}
	if _, _, e := mediaLine([]byte("{}\r\n"), true); e == nil {
		t.Fatal("CRLF event accepted")
	}
	if _, _, e := mediaLine(append(bytes.Repeat([]byte{'x'}, 32768), '\n'), true); e == nil {
		t.Fatal("oversize line accepted")
	}
	if validSpeech("\u0085hidden") || validSpeech(strings.Repeat("中", 121)) || !validSpeech(strings.Repeat("中", 120)) {
		t.Fatal("speech bounds")
	}
}

func TestMediaOSReleaseAndReset(t *testing.T) {
	for _, x := range []string{"nested", "nonzero-reset", "missing-reset", "duplicate-reset", "bad-frame", "forced", "nested-forced"} {
		t.Run(x, func(t *testing.T) {
			if x == "nested-forced" && runtime.GOOS != "windows" {
				t.Skip("Windows Job-specific descendant kill; Linux may retain orphan zombies conservatively")
			}
			path := copyFixture(t, x)
			until := time.Now().Add(9 * time.Second)
			m, e := startMedia(path, "run", until)
			if e != nil {
				t.Fatal(e)
			}
			select {
			case p := <-m.output:
				if p.Type != "ready" {
					t.Error("wrong initial media state")
				}
			case <-m.waitDone:
				if x != "bad-frame" {
					t.Error("unexpected pre-ready exit")
				}
			case <-time.After(5 * time.Second):
				t.Error("ready timeout")
			}
			if strings.HasSuffix(x, "forced") {
				if !m.extend(time.Now().Add(400 * time.Millisecond)) {
					t.Error("could not set synthetic expiry")
				}
				select {
				case <-m.waitDone:
				case <-time.After(4 * time.Second):
					t.Error("lease watchdog did not force process exit")
				}
			}
			got := m.finish()
			if !got.empty || got.reset != (x == "nested") {
				select {
				case <-m.waitDone:
					t.Fatalf("wrong OS/reset outcome: %+v, exit=%v scanErr=%v released=%v", got, m.waitErr, m.scanErr, m.released)
				default:
					t.Fatalf("wrong OS/reset outcome: %+v with no sidecar EOF", got)
				}
			}
			if strings.HasSuffix(x, "forced") && m.extend(time.Now().Add(time.Second)) {
				t.Fatal("expired watchdog resurrected")
			}
		})
	}
}

func TestMediaProbeAndScopedEnd(t *testing.T) {
	ctx := context.Background()
	if e := probeMedia(ctx, copyFixture(t, "valid")); e != nil {
		t.Fatal(e)
	}
	if e := probeMedia(ctx, copyFixture(t, "unavailable")); !errors.Is(e, errMedia) {
		t.Fatal("failed probe was accepted", e)
	}
	for _, x := range []string{"nested", "forced"} {
		t.Run(x, func(t *testing.T) {
			path := copyFixture(t, x)
			c := testCred()
			api := fixtureAPI()
			lease := "ngpu_" + strings.Repeat("c", 48)
			id := "aps_" + strings.Repeat("d", 32)
			var out bytes.Buffer
			var sequence []string
			api.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
				step := filepath.Base(r.URL.Path)
				sequence = append(sequence, step)
				if r.Header.Get("Origin") != origin || r.Header.Get("Authorization") != "Bearer "+c.Token || r.GetBody != nil {
					t.Fatal("GPU authorization scope")
				}
				if step == "claim" {
					if r.Header.Get("Node-Lease") != "" {
						t.Fatal("claim leaked previous lease")
					}
					return mockResp(200, fmt.Sprintf(`{"session_id":%q,"app_id":"livetalking","capability":%q,"lease":%q,"lease_ms":10000,"generation":1}`, id, gpuCapability, lease)), nil
				}
				if r.Header.Get("Node-Lease") != lease {
					t.Fatal("GPU lease absent")
				}
				switch step {
				case "command":
					if len(sequence) > 2 {
						return mockResp(410, `{}`), nil
					}
					return mockResp(200, `{"lease_ms":10000,"generation":1}`), nil
				case "ready":
					return mockResp(204, ""), nil
				case "end":
					body, _ := io.ReadAll(r.Body)
					why := `{"reason":"stopped"}`
					if x == "forced" {
						why = `{"reason":"failed"}`
					}
					if string(body) != why || !strings.Contains(out.String(), "owned process tree empty") {
						t.Fatalf("end before local evidence or invalid reason: %s", body)
					}
					return mockResp(204, ""), nil
				default:
					t.Fatal("unexpected GPU route", step)
					return nil, errClosed
				}
			})
			handled, e := claimMedia(ctx, api, c, path, func(context.Context) error { return nil }, &out)
			if !handled || (e != nil) != (x == "forced") || strings.Join(sequence, ",") != "claim,command,ready,command,end" {
				t.Fatalf("bad flow: %v %v %v", handled, e, sequence)
			}
			if strings.Contains(out.String(), "CUDA reset reported") != (x == "nested") {
				t.Fatal("false graceful reset")
			}
		})
	}
}

func TestLocalWorkerLock(t *testing.T) {
	d := t.TempDir()
	first, e := localNodeLock(d)
	if e != nil {
		t.Fatal(e)
	}
	if other, e := localNodeLock(d); e == nil {
		other.Close()
		first.Close()
		t.Fatal("second local worker obtained lock")
	}
	first.Close()
	last, e := localNodeLock(d)
	if e != nil {
		t.Fatal(e)
	}
	last.Close()
}
