package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type fixtureHTTP func(*http.Request) (*http.Response, error)

func (f fixtureHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func mockResp(code int, s string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(s))}
}
func fixtureAPI() *apiClient {
	return &apiClient{http: &http.Client{Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func testCred() credential {
	return credential{"node_" + strings.Repeat("a", 48), "nkey_" + strings.Repeat("b", 48), time.Now().UTC().Add(time.Hour).Truncate(time.Second)}
}

func TestScopedNoReplayTransport(t *testing.T) {
	c := fixtureAPI()
	calls := 0
	key := testCred().Token
	route := "/api/node/task/ntask_" + strings.Repeat("c", 48)
	lease := "nlease_" + strings.Repeat("e", 48)
	c.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodPost || r.URL.String() != origin+route+"/complete" || r.GetBody != nil || r.Header.Get("Cookie") != "" ||
			r.Header.Get("Origin") != origin || r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("Node-Lease") != lease {
			t.Fatal("unexpected fixed route transport")
		}
		out := mockResp(307, "{}")
		out.Header.Set("Location", "https://untrusted.invalid")
		return out, nil
	})
	if s, e := c.send(context.Background(), http.MethodPost, route+"/complete", key, lease, struct{}{}, nil); s != 307 || e != nil || calls != 1 {
		t.Fatalf("redirect policy failed %d %v %d", s, e, calls)
	}
	bad := []struct{ p, k, l string }{{"https://untrusted.invalid", key, lease}, {route + "/complete?x=1", key, lease}, {route + "/complete", key, ""},
		{"/api/node/heartbeat", key, lease}, {"/api/node/device/poll", key, ""}, {"/api/node/heartbeat", "ab_" + strings.Repeat("f", 64), ""}}
	for _, b := range bad {
		if _, e := c.send(context.Background(), http.MethodPost, b.p, b.k, b.l, struct{}{}, nil); !errors.Is(e, errClosed) {
			t.Fatalf("invalid route accepted: %s", b.p)
		}
	}
	if calls != 1 {
		t.Fatal("invalid request reached transport")
	}
}

func TestPairFaultDoesNotDiscloseOrUseArbitraryVerificationURI(t *testing.T) {
	c := fixtureAPI()
	ctx := context.Background()
	const secret = "fixture-do-not-log"
	calls := 0
	c.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/node/device/start" || r.Header.Get("Authorization") != "" {
			t.Fatal("wrong device start transport")
		}
		b, _ := json.Marshal(deviceStart{Secret: "ndev_" + strings.Repeat("e", 48), UserCode: "HELLO-WORLD", URI: "https://untrusted.invalid", ExpiresAt: time.Now().UTC().Add(time.Minute), Interval: 5})
		return mockResp(201, string(b)), nil
	})
	var out bytes.Buffer
	if e := performPair(ctx, c, &out, t.TempDir(), "Fixture 1"); !errors.Is(e, errUnconfirmed) || out.Len() != 0 || calls != 1 {
		t.Fatalf("untrusted verification URI accepted %v", e)
	}
	c.http.Transport = fixtureHTTP(func(*http.Request) (*http.Response, error) { return nil, errors.New(secret) })
	if e := performPair(ctx, c, &out, t.TempDir(), "Fixture 1"); !errors.Is(e, errUnconfirmed) || strings.Contains(e.Error(), secret) || out.Len() != 0 {
		t.Fatalf("unsafe transport error %v", e)
	}
}

func TestCredentialNativeStorage(t *testing.T) {
	d := t.TempDir()
	if e := os.Chmod(d, 0700); e != nil {
		t.Fatal(e)
	}
	c := testCred()
	if e := saveCredential(d, c); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(filepath.Join(d, credName))
	if e != nil {
		t.Fatal(e)
	}
	if runtime.GOOS == "windows" && bytes.Contains(b, []byte(c.Token)) {
		t.Fatal("DPAPI left clear token")
	}
	if runtime.GOOS == "linux" {
		fi, e := os.Stat(filepath.Join(d, credName))
		if e != nil || fi.Mode().Perm() != 0600 {
			t.Fatal("Linux credential is not private")
		}
	}
	got, e := loadCredential(d, time.Now())
	if e != nil || got != c {
		t.Fatal("could not round-trip private storage")
	}
	if e = saveCredential(d, c); !errors.Is(e, errCredential) {
		t.Fatal("attestation was overwritten")
	}
	if _, e = loadCredential(d, c.ExpiresAt.Add(time.Second)); !errors.Is(e, errCredential) {
		t.Fatal("expired credential accepted")
	}
	if e = forgetCredential(d); e != nil {
		t.Fatal(e)
	}
	if _, e = loadCredential(d, time.Now()); !errors.Is(e, errCredential) {
		t.Fatal("forgotten credential accepted")
	}
}

func TestTaskBoundedExtractionAndPNG(t *testing.T) {
	input := "短句。\r\n发行审核要求完成安全测试；发行审核要求检查回退方案。确定日期后发布。"
	summary, e := summarize(input)
	if e != nil || len(summary) > 1024 || len(strings.Split(summary, "\n")) > 3 {
		t.Fatalf("bad output %v", e)
	}
	for _, line := range strings.Split(summary, "\n") {
		i := strings.Index(input, line)
		if i < 0 || strings.TrimSpace(line) != line {
			t.Fatalf("invented or reordered output %q", line)
		}
		input = input[i+len(line):]
	}
	s := strings.Repeat("语", 1334)
	if _, e := summarize(s); !errors.Is(e, errWork) {
		t.Fatal("overlong Unicode source accepted")
	}
	if _, e := summarize("hello\x00world"); !errors.Is(e, errWork) {
		t.Fatal("control input accepted")
	}
	ctx := context.Background()
	a, e := drawFrame(ctx, 12)
	if e != nil {
		t.Fatal(e)
	}
	b, e := drawFrame(ctx, 12)
	if e != nil || a != b {
		t.Fatal("frame not deterministic")
	}
	c, e := drawFrame(ctx, 13)
	if e != nil || a == c {
		t.Fatal("seed did not produce different original frame")
	}
	imageBytes, e := base64.StdEncoding.DecodeString(a)
	if e != nil {
		t.Fatal(e)
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(imageBytes))
	if e != nil || cfg.Width != 160 || cfg.Height != 90 {
		t.Fatal("bad fixed output dimensions")
	}
	if _, e = execute(ctx, taskClaim{Kind: "shell"}); !errors.Is(e, errWork) {
		t.Fatal("unknown workload executed")
	}
	z := strings.Repeat("00", 32)
	got, e := execute(ctx, taskClaim{Kind: kindSHA, Challenge: &z})
	if e != nil || got.SHA != "66687aadf862bd776c8fc18b8e9f8e20089714856ee233b3902a591d0d5f2925" {
		t.Fatalf("functional SHA known answer failed %v", e)
	}
}

func TestTaskClaimNoReplayOnUnknownCompletion(t *testing.T) {
	c := testCred()
	api := fixtureAPI()
	calls := 0
	tid := "ntask_" + strings.Repeat("d", 48)
	lease := "nlease_" + strings.Repeat("e", 48)
	d := time.Now().UTC().Add(20 * time.Second).Truncate(time.Millisecond)
	body := func(v any) string {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	text := "这是纯文字。需完成依赖检查。"
	api.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+c.Token {
			t.Fatal("wrong auth")
		}
		switch calls {
		case 1:
			if r.URL.Path != "/api/node/task/claim" || r.Header.Get("Node-Lease") != "" {
				t.Fatal("bad claim")
			}
			return mockResp(200, body(taskClaim{ID: tid, Kind: kindSummary, Lease: lease, Deadline: d, Text: &text})), nil
		case 2:
			if r.URL.Path != "/api/node/task/"+tid || r.Method != http.MethodGet || r.Header.Get("Node-Lease") != lease {
				t.Fatal("bad lease check")
			}
			return mockResp(200, body(leaseState{ID: tid, Status: "LEASED", Deadline: d})), nil
		case 3:
			var got taskResult
			if json.NewDecoder(r.Body).Decode(&got) != nil || r.URL.Path != "/api/node/task/"+tid+"/complete" || r.Header.Get("Node-Lease") != lease || got.Summary == "" {
				t.Fatal("bad scoped result")
			}
			return nil, errors.New("fixture socket fault")
		default:
			t.Fatal("did not stop after ambiguous completion")
			return nil, nil
		}
	})
	if e := runTask(context.Background(), api, c, io.Discard); !errors.Is(e, errUnconfirmed) || calls != 3 {
		t.Fatalf("ambiguous completion retried/reclassified %v %d", e, calls)
	}
}
