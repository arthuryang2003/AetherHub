package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBaseMetricsBoundsAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		before, after cpuTimes
		want          uint64
		ok            bool
	}{
		{cpuTimes{100, 200, 150}, cpuTimes{150, 275, 175}, 50, true},
		{cpuTimes{}, cpuTimes{50, 50, 0}, 0, true},
		{cpuTimes{}, cpuTimes{0, math.MaxUint64, 0}, 100, true},
		{cpuTimes{}, cpuTimes{0, math.MaxUint64, 1}, 0, false},
		{cpuTimes{}, cpuTimes{30, 25, 12}, 0, false},
		{cpuTimes{100, 200, 150}, cpuTimes{99, 275, 175}, 0, false},
		{cpuTimes{}, cpuTimes{}, 0, false},
	} {
		if p, ok := activeCPUPercent(tc.before, tc.after); p != tc.want || ok != tc.ok {
			t.Fatalf("invalid CPU percentage/validity: got %d, %t", p, ok)
		}
	}
	calls := 0
	cpu := func() (cpuTimes, bool) {
		calls++
		return cpuTimes{5 * uint64(calls), 7 * uint64(calls), 3 * uint64(calls)}, true
	}
	memory := func() (uint64, uint64, bool) { return 128, 512, true }
	text, err := localMeasurements(context.Background(), cpu, memory, time.Millisecond)
	if err != nil || text != "CPU: 50%\nRAM available: 128 MiB\nRAM total: 512 MiB" || calls != 2 {
		t.Fatalf("unexpected valid metric rendering: %q %v", text, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	text, err = localMeasurements(ctx, func() (cpuTimes, bool) { cancel(); return cpuTimes{}, true }, func() (uint64, uint64, bool) {
		t.Fatal("canceled preview accessed further metrics")
		return 0, 0, false
	}, time.Second)
	if text != "" || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled preview leaked a partial result")
	}
	text, err = localMeasurements(context.Background(), func() (cpuTimes, bool) { return cpuTimes{}, false }, func() (uint64, uint64, bool) {
		return 513, 512, true
	}, time.Second)
	if err != nil || text != "CPU: unavailable\nRAM available: unavailable\nRAM total: unavailable" {
		t.Fatal("unsupported measurements appeared as real ones")
	}
}

func TestBaseMetricsWindowsAPIs(t *testing.T) {
	if os.Getenv("AETHER_NODE_TEST_REAL_LOCAL_METRICS") != "1" {
		t.Skip("explicit local preview test flag absent")
	}
	text, err := guiLocalMeasurements(context.Background())
	if err != nil || !strings.HasPrefix(text, "CPU: ") || !strings.Contains(text, "\nRAM total: ") || strings.Contains(text, "RAM total: unavailable") {
		t.Fatal("Windows physical memory preview was not available")
	}
}

func TestBaseCPUOnlyNetworkLifecycle(t *testing.T) {
	for _, mode := range []string{"local stop", "paused", "lease claim closed"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			api := fixtureAPI()
			c := testCred()
			var requested []string
			api.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
				requested = append(requested, r.URL.Path)
				if r.URL.Scheme != "https" || r.Header.Get("Authorization") != "Bearer "+c.Token || r.GetBody != nil {
					t.Fatal("TLS machine credential/replay guard missing")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				switch r.URL.Path {
				case "/api/node/resume", "/api/node/pause":
					if string(body) != "{}" || r.Context().Err() != nil {
						t.Fatal("unbounded or unusable resume/pause envelope")
					}
					return mockResp(http.StatusNoContent, ""), nil
				case "/api/node/heartbeat":
					var beat map[string][]string
					if err := json.Unmarshal(body, &beat); err != nil || len(beat) != 1 || !reflect.DeepEqual(beat["capabilities"], kinds) {
						t.Fatal("base sent non-CPU capability, guessed transport, or telemetry")
					}
					status := "online"
					if mode == "paused" {
						status = "paused"
					}
					ack, _ := json.Marshal(heartbeat{ID: c.NodeID, Status: status, ExpiresAt: c.ExpiresAt, Interval: 15})
					return mockResp(http.StatusOK, string(ack)), nil
				case "/api/node/task/claim":
					if mode == "local stop" {
						cancel()
						return mockResp(http.StatusNoContent, ""), nil
					}
					return mockResp(http.StatusForbidden, "{}"), nil
				default:
					t.Fatal("base accessed GPU, an unapproved endpoint, or a duplicate claim")
					return nil, errClosed
				}
			})
			var out bytes.Buffer
			// A caller must not be able to pass an unsafe capability or sidecar
			// path into base mode even inside the package.
			err := runNodeMode(ctx, api, c, &out, "not-accessed.exe", []string{gpuCapability}, true)
			want := []string{"/api/node/resume", "/api/node/heartbeat"}
			switch mode {
			case "local stop":
				want = append(want, "/api/node/task/claim", "/api/node/pause")
				if err != nil || !strings.Contains(out.String(), "server pause confirmed") {
					t.Fatal("base failed to stop with confirmation")
				}
			case "paused":
				if err != nil || !strings.Contains(out.String(), "Paused by account") || strings.Contains(out.String(), "Running:") {
					t.Fatal("base accepted work during account pause")
				}
			default:
				want = append(want, "/api/node/task/claim")
				if !errors.Is(err, errClosed) || strings.Contains(out.String(), "server pause confirmed") {
					t.Fatal("base misreported unconfirmed closure or retried work")
				}
			}
			if !reflect.DeepEqual(want, requested) {
				t.Fatal("unexpected request sequence", requested)
			}
		})
	}
}

func TestBaseLifecycleLockAndOfflineStatus(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if status, err := guiLocalStatus(); err != nil || status != "unpaired" {
		t.Fatal("fresh base state was not unpaired")
	}
	if err := guiRun(context.Background(), true, io.Discard); !errors.Is(err, errBaseTelemetryUnavailable) {
		t.Fatal("unimplemented telemetry accepted")
	}
	lock, err := guiAcquireLifetime()
	if err != nil {
		t.Fatal(err)
	}
	if other, err := guiAcquireLifetime(); !errors.Is(err, errBaseBusy) {
		if other != nil {
			_ = other.Close()
		}
		_ = lock.Close()
		t.Fatal("second lifetime operation was not refused")
	}
	_ = lock.Close()
	lock, err = guiAcquireLifetime()
	if err != nil {
		t.Fatal("released lifetime lock was not reusable")
	}
	defer lock.Close()
	dir, err := privateDirNamed(endpointDirectory(guiProfileDirectory))
	if err != nil || saveCredential(dir, testCred()) != nil {
		t.Fatal("fixture credential was not saved")
	}
	if status, err := guiLocalStatus(); err != nil || status != "paired" {
		t.Fatal("valid DPAPI local token was not recognized")
	}
}

func TestBaseFixedTaskReceiptsAndCancellation(t *testing.T) {
	for _, trial := range []struct {
		name, kind, leaseStatus string
		mismatch                bool
	}{
		{name: "Chinese summary", kind: kindSummary, leaseStatus: "LEASED"},
		{name: "fixed render", kind: kindRender, leaseStatus: "LEASED"},
		{name: "canceled lease before local execution", kind: kindSummary, leaseStatus: "RECONCILING"},
		{name: "reject different receipt ID", kind: kindRender, leaseStatus: "LEASED", mismatch: true},
	} {
		t.Run(trial.name, func(t *testing.T) {
			api, cred := fixtureAPI(), testCred()
			input, seed := "安排评审会议。整理数据并核对合计。", 7
			id := "ntask_" + strings.Repeat("a", 48)
			lease := "nlease_" + strings.Repeat("b", 48)
			claim := taskClaim{ID: id, Lease: lease, Kind: trial.kind, Deadline: time.Now().UTC().Add(20 * time.Second)}
			if trial.kind == kindSummary {
				claim.Text = &input
			} else {
				claim.Seed = &seed
			}
			jsonResponse := func(value any) *http.Response {
				body, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				return mockResp(http.StatusOK, string(body))
			}
			path := "/api/node/task/" + id
			var calls []string
			api.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
				calls = append(calls, r.Method+" "+r.URL.Path)
				if r.Header.Get("Authorization") != "Bearer "+cred.Token {
					t.Fatal("missing scoped device credential")
				}
				if r.URL.Path != "/api/node/task/claim" && r.Header.Get("Node-Lease") != lease {
					t.Fatal("task ID or lease changed before completion")
				}
				switch r.URL.Path {
				case "/api/node/task/claim":
					return jsonResponse(claim), nil
				case path:
					return jsonResponse(leaseState{ID: id, Deadline: claim.Deadline, Status: trial.leaseStatus}), nil
				case path + "/complete":
					var got taskResult
					want, err := execute(r.Context(), claim)
					if err != nil || json.NewDecoder(r.Body).Decode(&got) != nil || want.Outcome != "succeeded" || got != want {
						t.Fatal("incorrect fixed task output")
					}
					ackID := id
					if trial.mismatch {
						ackID = "ntask_" + strings.Repeat("c", 48)
					}
					return jsonResponse(leaseState{ID: ackID, Status: "SUCCEEDED"}), nil
				default:
					t.Fatal("unexpected fixed task path")
					return nil, errClosed
				}
			})
			var output bytes.Buffer
			err := runTask(context.Background(), api, cred, &output)
			if (trial.mismatch && !errors.Is(err, errUnconfirmed)) || (!trial.mismatch && err != nil) {
				t.Fatalf("unexpected task outcome: %v", err)
			}
			wantCalls := []string{"POST /api/node/task/claim", "GET " + path}
			if trial.leaseStatus == "LEASED" {
				wantCalls = append(wantCalls, "POST "+path+"/complete")
			}
			if !reflect.DeepEqual(calls, wantCalls) {
				t.Fatalf("inconsistent task path or work after cancellation: %v", calls)
			}
			wantOutput := "CPU task claimed: " + id + "\n"
			if trial.leaseStatus == "LEASED" && !trial.mismatch {
				wantOutput += "CPU task receipt: " + id + " SUCCEEDED\n"
			}
			if output.String() != wantOutput {
				t.Fatal("console must report only the claim and confirmed receipt IDs")
			}
		})
	}
}
