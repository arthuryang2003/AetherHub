package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fixture struct {
	store  Store
	engine *Engine
	h      http.Handler
	at     time.Time
	path   string
}

func setup(t *testing.T, upstream *FixedClient) *fixture {
	t.Helper()
	p := filepath.Join(t.TempDir(), "state.json")
	s, err := OpenFileStore(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	f := &fixture{store: s, path: p, at: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)}
	e := &Engine{Store: s, Now: func() time.Time { return f.at }}
	if upstream != nil {
		e.Runtime = upstream
	}
	f.engine = e
	f.h = (&API{Engine: e, Assistant: upstream, Studio: upstream, Origin: "http://localhost:3000"}).Handler()
	return f
}
func req(h http.Handler, method, path string, cookie *http.Cookie, body string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func expect(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, expected %d; body=%s", w.Code, status, w.Body.String())
	}
}
func unpack[V any](t *testing.T, w *httptest.ResponseRecorder) V {
	t.Helper()
	var v V
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode: %v: %s", err, w.Body.String())
	}
	return v
}
func login(t *testing.T, h http.Handler, name string) *http.Cookie {
	t.Helper()
	w := req(h, "POST", "/api/session", nil, `{"username":"`+name+`","password":"`+name+`-demo"}`, nil)
	expect(t, w, 200)
	c := w.Result().Cookies()
	if len(c) != 1 || !c[0].HttpOnly || c[0].SameSite != http.SameSiteLaxMode || c[0].Domain != "" {
		t.Fatalf("invalid session cookie: %v", c)
	}
	return c[0]
}
func instance(t *testing.T, h http.Handler, c *http.Cookie, app string) string {
	t.Helper()
	w := req(h, "POST", "/api/instances", c, `{"app_id":"`+app+`","name":"Merchant private instance","config":{"product":"coffee","script":"hello"}}`, nil)
	expect(t, w, 201)
	return unpack[Instance](t, w).ID
}
func start(h http.Handler, c *http.Cookie, id, mode, key, amount, perm string) *httptest.ResponseRecorder {
	return req(h, "POST", "/api/runs", c, `{"instance_id":"`+id+`","budget_cents":`+amount+`,"permissions":`+perm+`,"mode":"`+mode+`"}`, map[string]string{"Idempotency-Key": key})
}
func step(t *testing.T, f *fixture) {
	t.Helper()
	if err := f.engine.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func balance(t *testing.T, h http.Handler, c *http.Cookie, total, available int64) {
	t.Helper()
	w := req(h, "GET", "/api/session", c, "", nil)
	expect(t, w, 200)
	v := unpack[struct {
		Total     int64 `json:"balance_cents"`
		Available int64 `json:"available_cents"`
	}](t, w)
	if v.Total != total || v.Available != available {
		t.Fatalf("balance %+v, expected %d/%d", v, total, available)
	}
}

func TestIsolationSessionAndDurability(t *testing.T) {
	f := setup(t, nil)
	h := f.h
	a := login(t, h, "merchant-a")
	b := login(t, h, "merchant-b")
	expect(t, req(h, "GET", "/api/apps", nil, "", nil), 200)
	expect(t, req(h, "GET", "/api/instances", nil, "", map[string]string{"X-Tenant-ID": "merchant-a"}), 401)
	id := instance(t, h, a, "digital-human")
	expect(t, req(h, "PATCH", "/api/instances/"+id, a, `{"name":"CSRF"}`, map[string]string{"Origin": "https://other.invalid"}), 403)
	for _, m := range []string{"GET", "PATCH", "DELETE"} {
		expect(t, req(h, m, "/api/instances/"+id, b, `{"name":"intrusion"}`, nil), 404)
	}
	w := req(h, "GET", "/api/instances", b, "", nil)
	expect(t, w, 200)
	if w.Body.String() != `{"items":[]}` {
		t.Fatal(w.Body.String())
	}
	w = req(h, "PATCH", "/api/instances/"+id, a, `{"config":{"script":"changed"}}`, nil)
	expect(t, w, 200)
	v := unpack[Instance](t, w)
	if v.Config.Product != "coffee" || v.Config.Script != "changed" || v.Tenant != "" {
		t.Fatalf("unexpected patch result %+v", v)
	}
	w = start(h, a, id, "demo", "idem-a", "100", `[]`)
	expect(t, w, 201)
	run := unpack[runView](t, w)
	reopened, err := OpenFileStore(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	other := (&API{Engine: &Engine{Store: reopened, Now: f.engine.Now}, Origin: "http://localhost:3000"}).Handler()
	expect(t, req(other, "GET", "/api/runs/"+run.ID, a, "", nil), 200)
	balance(t, other, a, 10000, 9900)
	balance(t, other, b, 10000, 10000)
	for _, path := range []string{"", "/events", "/logs"} {
		expect(t, req(other, "GET", "/api/runs/"+run.ID+path, b, "", nil), 404)
	}
	expect(t, req(other, "POST", "/api/runs/"+run.ID+"/stop", b, "", nil), 404)
	expect(t, req(h, "DELETE", "/api/session", a, "", nil), 204)
	expect(t, req(other, "GET", "/api/session", a, "", nil), 401)
	data, err := os.ReadFile(f.path)
	if err != nil || bytes.Contains(data, []byte(a.Value)) {
		t.Fatalf("raw token exposed or state unreadable: %v", err)
	}
}

func TestIdempotencyConcurrentAndBudgetStop(t *testing.T) {
	f := setup(t, nil)
	h := f.h
	a := login(t, h, "merchant-a")
	id := instance(t, h, a, "digital-human")
	var wg sync.WaitGroup
	res := make(chan *httptest.ResponseRecorder, 8)
	for n := 0; n < 8; n++ {
		wg.Add(1)
		go func() { defer wg.Done(); res <- start(h, a, id, "demo", "same", "5", `["media"]`) }()
	}
	wg.Wait()
	close(res)
	created := 0
	var run string
	for w := range res {
		if w.Code == 201 {
			created++
		} else {
			expect(t, w, 200)
		}
		id := unpack[runView](t, w).ID
		if run != "" && id != run {
			t.Fatal("different run returned for same idempotency key")
		}
		run = id
	}
	if created != 1 {
		t.Fatalf("created=%d", created)
	}
	expect(t, start(h, a, id, "demo", "same", "6", `["media"]`), 409)
	expect(t, start(h, a, id, "demo", "new", "6", `["media"]`), 409)
	balance(t, h, a, 10000, 9995)
	second := instance(t, h, a, "digital-human")
	expect(t, start(h, a, second, "demo", "too-much", "9996", `[]`), 409)
	step(t, f)
	balance(t, h, a, 9998, 9995)
	key, err := f.engine.IssueRuntimeKey(context.Background(), "merchant-a", run, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	g := gateway(f.engine)
	hdr := map[string]string{"Authorization": "Bearer " + key}
	expect(t, req(g, "GET", "/v1/runs/"+run+"/authorize/media", nil, "", hdr), 204)
	expect(t, req(g, "GET", "/v1/runs/"+run+"/authorize/k1kn", nil, "", hdr), 401)
	f.at = f.at.Add(time.Minute)
	step(t, f)
	expect(t, req(g, "GET", "/v1/runs/"+run+"/authorize/media", nil, "", hdr), 401)
	v := unpack[runView](t, req(h, "GET", "/api/runs/"+run, a, "", nil))
	if v.Status != stopped || v.Spent != 5 {
		t.Fatalf("run after budget stop: %+v", v)
	}
	expect(t, req(h, "POST", "/api/runs/"+run+"/stop", a, "", nil), 200)
	step(t, f)
	balance(t, h, a, 9995, 9995)
}

func TestLiveReceiptGateAndAssistantBoundary(t *testing.T) {
	var release atomic.Bool
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Runtime-Secret") != "internal" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("incorrect credentials forwarded")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/internal/runtime":
			_, _ = io.WriteString(w, `{"live_available":true}`)
		case strings.HasSuffix(r.URL.Path, "/offer"):
			requests.Add(1)
			_, _ = io.WriteString(w, `{"sdp":"a=fake-test-answer","type":"answer"}`)
		case strings.HasSuffix(r.URL.Path, "/stop"):
			_ = json.NewEncoder(w).Encode(map[string]bool{"released": release.Load()})
		case r.URL.Path == "/script":
			var in map[string]any
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in["run_id"] != nil || in["upstream"] != nil {
				t.Errorf("script input leaked: %v", in)
			}
			_, _ = io.WriteString(w, `{"text":"Template text","source":"template"}`)
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	u, err := NewFixedClient(server.URL, "internal")
	if err != nil {
		t.Fatal(err)
	}
	f := setup(t, u)
	h := f.h
	a := login(t, h, "merchant-a")
	b := login(t, h, "merchant-b")
	id := instance(t, h, a, "digital-human")
	expect(t, start(h, a, id, "live", "no-consent", "100", `[]`), 403)
	w := start(h, a, id, "live", "live-start", "100", `["media"]`)
	expect(t, w, 201)
	run := unpack[runView](t, w).ID
	step(t, f)
	base := "/api/runs/" + run
	offer := `{"sdp":"v=0","type":"offer"}`
	expect(t, req(h, "POST", base+"/media/offer", b, offer, nil), 404)
	expect(t, req(h, "POST", base+"/media/offer", a, offer, nil), 200)
	expect(t, req(h, "POST", base+"/stop", a, "", nil), 200)
	expect(t, req(h, "POST", base+"/media/offer", a, offer, nil), 409)
	if requests.Load() != 1 {
		t.Fatal("new media request was forwarded after stop")
	}
	step(t, f)
	v := unpack[runView](t, req(h, "GET", base, a, "", nil))
	if v.Status != reconciling {
		t.Fatalf("unconfirmed stop was not reconciling: %+v", v)
	}
	balance(t, h, a, 9998, 9900)
	release.Store(true)
	f.at = f.at.Add(5 * time.Second)
	step(t, f)
	v = unpack[runView](t, req(h, "GET", base, a, "", nil))
	if v.Status != stopped || v.Error != "" {
		t.Fatalf("run after receipt: %+v", v)
	}
	balance(t, h, a, 9998, 9998)
	id = instance(t, h, a, "copywriter")
	w = start(h, a, id, "copy", "copy-start", "20", `[]`)
	expect(t, w, 201)
	copyID := unpack[runView](t, w).ID
	step(t, f)
	expect(t, req(h, "POST", "/api/assist/script", b, `{"product":"coffee","prompt":"","run_id":"`+copyID+`"}`, nil), 404)
	expect(t, req(h, "POST", "/api/assist/script", a, `{"product":"coffee","prompt":"","run_id":"`+copyID+`"}`, nil), 200)
	v = unpack[runView](t, req(h, "GET", "/api/runs/"+copyID, a, "", nil))
	if v.Status != succeeded || v.Budget != 0 || v.Spent != 0 {
		t.Fatalf("copy run not settled: %+v", v)
	}
	balance(t, h, a, 9998, 9998)
}

func TestSSEReconnectSnapshot(t *testing.T) {
	f := setup(t, nil)
	a := login(t, f.h, "merchant-a")
	id := instance(t, f.h, a, "digital-human")
	w := start(f.h, a, id, "demo", "sse-start", "30", `[]`)
	expect(t, w, 201)
	run := unpack[runView](t, w).ID
	srv := httptest.NewServer(f.h)
	defer srv.Close()
	read := func(want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		r, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/runs/"+run+"/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.AddCookie(a)
		resp, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			t.Fatalf("SSE response %d", resp.StatusCode)
		}
		s := bufio.NewScanner(resp.Body)
		if !s.Scan() || s.Text() != "event: snapshot" || !s.Scan() || !strings.Contains(s.Text(), `"status":"`+want+`"`) {
			t.Fatalf("unexpected SSE snapshot: %s, %v", s.Text(), s.Err())
		}
	}
	read(pending)
	step(t, f)
	read(running)
}

func TestFixedUpstreamDoesNotFollowRedirect(t *testing.T) {
	leak := atomic.Bool{}
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leak.Store(true) }))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, 307) }))
	defer source.Close()
	c, err := NewFixedClient(source.URL, "protected")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.call(context.Background(), "POST", "/script", struct{}{}, nil); err == nil || leak.Load() {
		t.Fatalf("redirect forwarded: %v", err)
	}
}
