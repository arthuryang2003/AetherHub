package providernet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const fixtureKey = "test-local-synthetic-no-provider"

// All resolver answers and public-looking address tokens in this file are
// fixtures; the only real socket path for TLS tests is ephemeral loopback.
const fixtureHost = "api.k1kn.com"

func fixturePolicy(t *testing.T) *EgressPolicy {
	t.Helper()
	p, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, "k1kn,openai,deepseek,gemini,hops", "43.142.18.248/32")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code || err.Error() != code || errors.Unwrap(err) != nil {
		t.Fatalf("expected sanitized %s, got %v", code, err)
	}
}

func TestEndpointPolicy(t *testing.T) {
	want := map[string]string{"openai": "https://api.openai.com/v1", "gemini": "https://generativelanguage.googleapis.com/v1beta", "deepseek": "https://api.deepseek.com", "hops": "https://hopsapi.com/v1", "k1kn": "https://api.k1kn.com/openai/v1"}
	for preset, canonical := range want {
		for _, s := range []string{"", canonical} {
			if got, e := ValidateEndpoint(preset, s); e != nil || got != canonical {
				t.Fatalf("preset %s: %q %v", preset, got, e)
			}
		}
		_, e := ValidateEndpoint(preset, "https://other.example.com/v1")
		requireCode(t, e, "provider_invalid")
	}
	for raw, canonical := range map[string]string{
		"https://MODEL.Example.com:443/":      "https://model.example.com/v1",
		"https://model.example.com/v2/":       "https://model.example.com/v2",
		"https://model.example.com/openai/v1": "https://model.example.com/openai/v1",
	} {
		if got, e := ValidateEndpoint("openai-compatible", raw); e != nil || got != canonical {
			t.Fatalf("valid base: %q %v", got, e)
		}
	}
	for _, raw := range []string{
		"http://model.example.com", "https://model.example.com:444", "https://model.example.com:0443", "https://model.example.com:",
		"https://model.example.com?", "https://model.example.com#", "https://model.example.com/v1?q=1", "https://test@model.example.com/v1",
		"https://model.example.com/v1/chat/completions", "https://model.example.com/admin", "https://model.example.com/api/../v1", "https://model.example.com/%76%31", "https://model.example.com//v1", "https://model.example.com/v1//", "https://model.example.com./v1", "https://model.example.com\\v1", "https://模型.example.com/v1",
		"https://127.0.0.1", "https://2130706433", "https://[::1]", "https://service", "https://service.local", "https://device.home.arpa", "https://router.internal",
	} {
		_, e := ValidateEndpoint("openai-compatible", raw)
		requireCode(t, e, "provider_invalid")
	}
	_, e := ValidateEndpoint("ollama", "https://model.example.com/v1")
	requireCode(t, e, "provider_invalid")
}

func TestPinnedDialValidatesAllAnswers(t *testing.T) {
	public := netip.MustParseAddr("8.8.8.8") // only modeled; no address is contacted
	for _, raw := range []string{"0.1.2.3", "10.10.0.1", "100.64.0.1", "127.0.0.1", "169.254.169.254", "172.16.0.1", "192.0.0.1", "192.0.2.1", "192.168.0.1", "198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "::", "::1", "::ffff:8.8.8.8", "::ffff:127.0.0.1", "64:ff9b::808:808", "100::1", "2001::1", "2001:db8::1", "2002::1", "3fff::1", "fc00::1", "fe80::1%link", "ff02::1"} {
		p := pinnedDial(func(_ context.Context, netw, host string) ([]netip.Addr, error) {
			if netw != "ip" || host != fixtureHost+"." {
				t.Fatal("not the fully qualified requested host")
			}
			return []netip.Addr{public, netip.MustParseAddr(raw)}, nil
		}, func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("unsafe answer reached dial")
			return nil, nil
		}, fixtureHost, fixturePolicy(t))
		if _, e := p(context.Background(), "tcp", fixtureHost+":443"); !errors.Is(e, blockedDestination) {
			t.Errorf("unsafe %s accepted: %v", raw, e)
		}
	}
	addrCalls := 0
	p := pinnedDial(func(_ context.Context, _, _ string) ([]netip.Addr, error) {
		addrCalls++
		return []netip.Addr{netip.MustParseAddr("2606:4700:4700::1111"), public}, nil
	}, func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "8.8.8.8:443" {
			t.Fatalf("dial not pinned: %q %q", network, address)
		}
		return nil, errors.New("intentional fixture stop")
	}, fixtureHost, fixturePolicy(t))
	_, e := p(context.Background(), "tcp", fixtureHost+":443")
	if e == nil || addrCalls != 1 {
		t.Fatal("unexpected DNS/dial behavior")
	}
	_, e = p(context.Background(), "tcp", "other.fixture.example.com:443")
	if !errors.Is(e, blockedDestination) || addrCalls != 1 {
		t.Fatal("unexpected host reached resolver")
	}
}

func newFixture(t *testing.T, handler http.HandlerFunc) (*Client, *atomic.Int32) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certT := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{fixtureHost, "api.openai.com", "generativelanguage.googleapis.com", "hopsapi.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, certT, certT, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	calls := new(atomic.Int32)
	c, err := NewApproved(fixturePolicy(t))
	if err != nil {
		t.Fatal(err)
	}
	c.roots = roots
	c.lookup = func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if network != "ip" || !(host == fixtureHost+"." || host == "api.deepseek.com." || host == "api.openai.com." ||
			host == "generativelanguage.googleapis.com." || host == "hopsapi.com.") {
			return nil, errors.New("unexpected fixture DNS")
		}
		return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
	}
	c.dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		calls.Add(1)
		if network != "tcp" || address != "8.8.8.8:443" {
			return nil, errors.New("nonpinned fixture dial")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return c, calls
}

func fixtureEndpoint() Endpoint {
	return Endpoint{Preset: "k1kn", BaseURL: "https://" + fixtureHost + "/openai/v1", APIKey: fixtureKey}
}

func TestMetadataAndChatRealLocalTLS(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	chat := ChatRequest{Model: "owned:model", Messages: []Message{{Role: "user", Content: "fixture only"}}, MaxOutputTokens: 12}
	c, calls := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Proto != "HTTP/1.1" || r.TLS == nil || r.TLS.ServerName != r.Host || r.Header.Get("Authorization") != "Bearer "+fixtureKey || r.URL.RawQuery != "" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("unexpected transport behavior")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/openai/v1/models":
			if r.Method != "GET" {
				t.Error("metadata not a GET")
			}
			fmt.Fprint(w, `{"data":[{"id":"zeta"},{"id":"alpha"},{"id":"zeta","owned_by":"not returned"}]}`)
		case "/openai/v1/chat/completions", "/v1/chat/completions":
			var b map[string]json.RawMessage
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&b) != nil || len(b) != 4 || string(b["stream"]) != "false" {
				t.Error("chat envelope invalid")
			}
			field := "max_tokens"
			if r.Host == "api.openai.com" {
				field = "max_completion_tokens"
			}
			if string(b[field]) != "12" {
				t.Error("missing exact output cap")
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"fixture output"}}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
		default:
			t.Error("unexpected fixed URL suffix")
		}
	})
	out, e := c.Check(context.Background(), fixtureEndpoint())
	if e != nil || out.Status != "reachable" || !reflect.DeepEqual(out.Models, []string{"alpha", "zeta"}) || out.LatencyMillis < 0 {
		t.Fatalf("metadata failed: %v %v", out, e)
	}
	e = c.CheckModel(context.Background(), fixtureEndpoint(), "missing")
	requireCode(t, e, "provider_model_unlisted")
	for _, ep := range []Endpoint{fixtureEndpoint(), {Preset: "openai", BaseURL: "https://api.openai.com/v1", APIKey: fixtureKey}} {
		r, e := c.Chat(context.Background(), ep, chat)
		if e != nil || r.Text != "fixture output" || r.FinishReason != "stop" || r.Usage == nil || r.Usage.TotalTokens != 5 {
			t.Fatalf("completion failed: %#v %v", r, e)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("expected one fresh dial per operation, got %d", calls.Load())
	}
}

func TestFailuresNeverRetryOrLeak(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body, code string
	}{
		{"redirect", 302, fixtureKey, "provider_redirect"}, {"unauthorized", 401, fixtureKey, "provider_auth"}, {"rate", 429, fixtureKey, "provider_rate_limited"}, {"unavailable", 503, fixtureKey, "provider_unavailable"},
		{"echo", 200, `{"data":[{"id":"` + fixtureKey + `"}]}`, "provider_bad_response"}, {"duplicate", 200, `{"data":[],"DATA":[]}`, "provider_bad_response"},
		{"whitespace", 200, "   ", "provider_bad_response"}, {"nonobject", 200, `[]`, "provider_bad_response"}, {"multiple", 200, `{"data":[]} {}`, "provider_bad_response"},
		{"nesting", 200, `{"data":[],"ignored":` + strings.Repeat("[", 30) + "0" + strings.Repeat("]", 30) + `}`, "provider_bad_response"},
		{"big", 200, strings.Repeat(" ", maxResponse+1), "provider_bad_response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			c, dials := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Location", "https://"+fixtureHost+"/elsewhere")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			_, e := c.Check(context.Background(), fixtureEndpoint())
			requireCode(t, e, tc.code)
			if hits.Load() != 1 || dials.Load() != 1 {
				t.Fatal("unexpected retries")
			}
		})
	}
}

func TestTLSMismatchCancelAndUnsafeAnswers(t *testing.T) {
	c, dials := newFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("unsafe operation sent HTTPS request") })
	ep := Endpoint{Preset: "deepseek", BaseURL: "https://api.deepseek.com", APIKey: fixtureKey}
	_, e := c.Check(context.Background(), ep)
	requireCode(t, e, "provider_unavailable")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e = c.Check(ctx, fixtureEndpoint())
	requireCode(t, e, "provider_cancelled")
	c.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	_, e = c.Check(context.Background(), fixtureEndpoint())
	requireCode(t, e, "provider_unsafe")
	if dials.Load() != 1 {
		t.Fatal("unsafe/cancelled operation reached TCP")
	}
}

func TestBoundsAndUsage(t *testing.T) {
	c, dials := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"fixture only"}}],"usage":{"prompt_tokens":10,"completion_tokens":51,"total_tokens":61}}`)
	})
	ep := fixtureEndpoint()
	bad := ChatRequest{Model: "model", Messages: []Message{{Role: "tool", Content: "text"}}, MaxOutputTokens: 50}
	_, e := c.Chat(context.Background(), ep, bad)
	requireCode(t, e, "provider_invalid")
	bad.Messages[0] = Message{Role: "user", Content: strings.Repeat("a", maxInput+1)}
	_, e = c.Chat(context.Background(), ep, bad)
	requireCode(t, e, "provider_invalid")
	bad.Messages[0].Content = "text"
	bad.MaxOutputTokens = maxOutputTokens + 1
	_, e = c.Chat(context.Background(), ep, bad)
	requireCode(t, e, "provider_invalid")
	ep.APIKey = "fixture\r\nHeader: invalid"
	_, e = c.Check(context.Background(), ep)
	requireCode(t, e, "provider_invalid")
	if dials.Load() != 0 {
		t.Fatal("bad input reached TCP")
	}
	bad.MaxOutputTokens = 50
	_, e = c.Chat(context.Background(), fixtureEndpoint(), bad)
	requireCode(t, e, "provider_bad_response")
	if dials.Load() != 1 {
		t.Fatal("upstream response was retried")
	}
}

func TestInFlightCancellationAndUncertainPost(t *testing.T) {
	entered := make(chan struct{})
	c, dials := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			close(entered)
			<-r.Context().Done()
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error("could not close fixture connection")
			return
		}
		_ = conn.Close() // delivery happened, confirmation did not; never resubmit
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := c.Check(ctx, fixtureEndpoint()); done <- err }()
	select {
	case <-entered:
		cancel()
	case <-ctx.Done():
		t.Fatal("fixture request did not start")
	}
	select {
	case err := <-done:
		requireCode(t, err, "provider_cancelled")
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight cancellation did not reach transport")
	}
	_, err := c.Chat(context.Background(), fixtureEndpoint(), ChatRequest{Model: "fixture", Messages: []Message{{Role: "user", Content: "synthetic"}}, MaxOutputTokens: 20})
	requireCode(t, err, "provider_unavailable")
	if dials.Load() != 2 {
		t.Fatal("uncertain request was retried")
	}
}

func TestEndpointDiagnosticRedaction(t *testing.T) {
	ep := fixtureEndpoint()
	m, err := json.Marshal(ep)
	if err != nil || strings.Contains(string(m), fixtureKey) || strings.Contains(fmt.Sprintf("%+v %#v", ep, ep), fixtureKey) {
		t.Fatal("credential leaked through endpoint diagnostics")
	}
}

func TestLimiter(t *testing.T) {
	c := &Client{} // the limiter requires no resolver, dialer, or transport policy
	now := time.Now()
	for range 8 {
		if !c.begin(now) {
			t.Fatal("premature limiter")
		}
	}
	if c.begin(now.Add(2 * time.Second)) {
		t.Fatal("missing simultaneous bound")
	}
	for range 8 {
		c.done()
	}
	for range 8 {
		if !c.begin(now.Add(2 * time.Second)) {
			t.Fatal("premature limiter")
		}
		c.done()
	}
	if c.begin(now.Add(2100 * time.Millisecond)) {
		t.Fatal("missing start-rate bound")
	}
}
