package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fixtureHopsTransport func(*http.Request) (*http.Response, error)

func (f fixtureHopsTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fixtureHopsResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestHopsProviderFixedRequestAndReceipt(t *testing.T) {
	const key = "fixture-not-a-live-key"
	p := &hopsProvider{key: key, model: "fixture-model", client: &http.Client{Transport: fixtureHopsTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != hopsEndpoint || req.Method != "POST" || req.Header.Get("Authorization") != "Bearer "+key ||
			req.Header.Get("Idempotency-Key") != "request_123" || req.GetBody != nil {
			t.Fatalf("unexpected request URL, headers, or retry contract")
		}
		data, _ := io.ReadAll(req.Body)
		var in map[string]any
		if json.Unmarshal(data, &in) != nil || in["model"] != "fixture-model" || in["stream"] != false || in["max_tokens"] != float64(hopsOutputLimit) || strings.Contains(string(data), key) {
			t.Fatalf("incorrect provider input")
		}
		return fixtureHopsResponse(200, `{"id":"chat-fixture","choices":[{"finish_reason":"stop","message":{"content":"可携带的水杯 fixture-not-a-live-key"}}],"usage":{"prompt_tokens":100,"completion_tokens":12}}`), nil
	})}}
	out, err := p.Complete(context.Background(), "request_123", Config{Product: "水杯", Script: "轻便"})
	if err != nil || out.Source != "hopsapi" || out.ProviderID != "chat-fixture" || out.PromptTokens != 100 || out.CompletionTokens != 12 ||
		out.OccurredAt.IsZero() || strings.Contains(out.Text, key) || !strings.Contains(out.Text, "水杯") {
		t.Fatalf("unexpected sanitized receipt: %+v, %v", out, err)
	}
}

func TestHopsProviderUnknownNeverPretendsToRejectOrSucceed(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{429, `{"error":"fixture-private"}`}, {500, `{}`}, {200, `{"choices":[{"message":{"content":"no receipt"}}]}`},
		{200, `{"id":"truncated","choices":[{"finish_reason":"length","message":{"content":"part"}}],"usage":{"prompt_tokens":90,"completion_tokens":256}}`},
		{200, strings.Repeat("x", hopsResponseLimit+1)},
	} {
		calls := 0
		p := &hopsProvider{key: "fixture-private", model: "fixture", client: &http.Client{Transport: fixtureHopsTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return fixtureHopsResponse(tc.status, tc.body), nil
		})}}
		_, err := p.Complete(context.Background(), "request_1", Config{Product: "safe"})
		if !errors.Is(err, errHopsUnconfirmed) || calls != 1 || strings.Contains(err.Error(), p.key) {
			t.Fatalf("expected one attempt and unconfirmed result: %d, %v", calls, err)
		}
		_, err = p.Complete(context.Background(), "request_2", Config{Product: p.key})
		if !errors.Is(err, ErrHopsRejected) || calls != 1 {
			t.Fatalf("must reject secret before dispatch: %d, %v", calls, err)
		}
	}
}

func TestK1KNCompatibilityUsesDedicatedKeyAndVersionedContract(t *testing.T) {
	const upstreamBody = `{"id":"chatcmpl_fixture","object":"chat.completion","model":"test-model","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"真实结构，测试文本"}}],"usage":{"prompt_tokens":17,"completion_tokens":8,"total_tokens":25}}`
	keyFile := filepath.Join(t.TempDir(), "k1kn-key")
	const dedicatedKey = "fixture-k1kn-runtime-key"
	if err := os.WriteFile(keyFile, []byte(dedicatedKey), 0600); err != nil {
		t.Fatal(err)
	}
	configured, err := NewK1KNProvider(keyFile, "test-model")
	if err != nil {
		t.Fatal(err)
	}
	provider := configured.(*hopsProvider)
	calls := 0
	body := upstreamBody
	provider.client.Transport = fixtureHopsTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != k1knCompatEndpoint || r.Header.Get("Authorization") != "Bearer "+dedicatedKey ||
			r.Header.Get("K1KN-API-Version") != k1knCompatVersion || r.Header.Get("Idempotency-Key") != "k1kn-run_foo" {
			t.Fatal("K1KN request used wrong provider binding")
		}
		var in map[string]any
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in["max_completion_tokens"] != float64(hopsOutputLimit) || in["max_tokens"] != nil || in["stream"] != false {
			t.Fatal("K1KN wire body omitted documented completion cap")
		}
		out := fixtureHopsResponse(200, body)
		out.Header.Set("X-Request-Id", "proxy-other-request")
		return out, nil
	})
	result, err := provider.Complete(context.Background(), "k1kn-run_foo", Config{Product: "水杯"})
	if err != nil || result.Source != "k1kn" || result.ProviderID != "chatcmpl_fixture" || result.PromptTokens != 17 || result.CompletionTokens != 8 || calls != 1 {
		t.Fatalf("unexpected K1KN response: %+v %v; calls=%d", result, err, calls)
	}
	body = strings.Replace(upstreamBody, `"total_tokens":25`, `"total_tokens":26`, 1)
	_, err = provider.Complete(context.Background(), "k1kn-run_foo", Config{Product: "水杯"})
	if !errors.Is(err, errHopsUnconfirmed) || calls != 2 {
		t.Fatalf("inconsistent upstream usage must remain unconfirmed; calls=%d, %v", calls, err)
	}
}

func TestHopsProviderConfigurationAndHTTPRedirectPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("fixture-private-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewHopsProvider(path, "\r\ninvalid"); err == nil {
		t.Fatal("invalid model allowed")
	}
	if _, err := NewHopsProvider("relative-key", "fixture"); err == nil {
		t.Fatal("relative key path allowed")
	}
	configured, err := NewHopsProvider(path, "fixture-model")
	if err != nil {
		t.Fatal(err)
	}
	p := configured.(*hopsProvider)
	calls := 0
	p.client.Transport = fixtureHopsTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		out := fixtureHopsResponse(http.StatusTemporaryRedirect, "{}")
		out.Header.Set("Location", "https://example.invalid/untrusted")
		return out, nil
	})
	_, err = p.Complete(context.Background(), "request_1", Config{Product: "safe"})
	if !errors.Is(err, errHopsUnconfirmed) || calls != 1 {
		t.Fatalf("redirect must not start new call: %d, %v", calls, err)
	}
}
