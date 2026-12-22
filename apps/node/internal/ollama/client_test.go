package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testModel  = "fixture:approved"
	validReply = `{"model":"fixture:approved","done":true,"message":{"role":"assistant","content":"fixture response"},"eval_count":3}`
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func clientFor(t *testing.T, rt http.RoundTripper) *Client {
	t.Helper()
	c, err := newClient(Config{Enabled: true, Model: testModel}, rt)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func basicRequest() ChatRequest {
	return ChatRequest{Model: testModel, Messages: []Message{{RoleUser, "fixture prompt"}}}
}

func expectCode(t *testing.T, err error, want Code) *Error {
	t.Helper()
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
	return typed
}

func reply(status int, contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: status, ContentLength: -1,
		Header: http.Header{"Content-Type": []string{contentType}},
		Body:   io.NopCloser(strings.NewReader(body)),
	}
}

func TestExplicitOptInAndFixedTransport(t *testing.T) {
	_, err := New(Config{Model: testModel})
	expectCode(t, err, CodeDisabled)
	for _, name := range []string{"", "bare", "Fixture:latest", "test:cloud", "test:120b-cloud", "cloud-mock:latest", " namespace:test", "name:tag\n", "org/name:tag", "localhost:11434/name:tag", "https://redacted.invalid/p:t", "name:tag?stream=true", strings.Repeat("a", 65) + ":tag"} {
		t.Run(name, func(t *testing.T) {
			_, err := New(Config{Enabled: true, Model: name})
			expectCode(t, err, CodeInvalidConfiguration)
		})
	}
	c := clientFor(t, nil)
	tr := c.http.Transport.(*http.Transport)
	if c.http.Timeout != 30*time.Second || c.http.Jar != nil || tr.Proxy != nil || !tr.DisableKeepAlives ||
		!tr.DisableCompression || tr.ResponseHeaderTimeout <= 0 || tr.MaxResponseHeaderBytes <= 0 || tr.MaxConnsPerHost <= 0 {
		t.Fatal("production HTTP safeguards not configured")
	}
	dial := fixedDialContext(func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("unexpected dial attempted")
		return nil, nil
	})
	for _, input := range []struct{ network, addr string }{
		{"tcp", "127.0.0.1:11435"}, {"tcp", "localhost:11434"}, {"tcp", "[::1]:11434"}, {"udp", loopbackAddr},
	} {
		conn, err := dial(context.Background(), input.network, input.addr)
		if conn != nil {
			_ = conn.Close()
			t.Fatal("unexpected connection")
		}
		expectCode(t, err, CodeInvalidRequest)
	}
	_, err = (&Client{}).Chat(context.Background(), basicRequest())
	expectCode(t, err, CodeDisabled)
}

func TestFixedRequestWireAndSingleCall(t *testing.T) {
	calls := 0
	c := clientFor(t, transportFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodPost || req.URL.String() != "http://127.0.0.1:11434/api/chat" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL)
		}
		if req.Header.Get("Content-Type") != "application/json" || req.Header.Get("Accept") != "application/json" ||
			req.Header.Get("Accept-Encoding") != "identity" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
			t.Fatalf("unexpected headers: %v", req.Header)
		}
		if req.GetBody != nil {
			t.Fatal("request body allows automatic replay")
		}
		defer req.Body.Close()
		payload, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(payload, &data); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			"model": `"fixture:approved"`, "stream": "false", "think": "false", "options": `{"num_predict":1024}`,
			"messages": `[{"role":"system","content":"fixture system"},{"role":"user","content":"first"},{"role":"assistant","content":"previous"},{"role":"user","content":"last"}]`,
		}
		if len(data) != len(want) {
			t.Fatalf("unexpected payload fields: %v", data)
		}
		for k, value := range want {
			if got := string(data[k]); got != value {
				t.Errorf("payload %s = %v, want %v", k, got, value)
			}
		}
		return reply(http.StatusOK, "application/json; charset=utf-8", validReply), nil
	}))
	input := ChatRequest{Model: testModel, Messages: []Message{
		{RoleSystem, "fixture system"}, {RoleUser, "first"}, {RoleAssistant, "previous"}, {RoleUser, "last"},
	}}
	result, err := c.Chat(context.Background(), input)
	if err != nil || calls != 1 || result != (ChatResult{testModel, Message{RoleAssistant, "fixture response"}}) {
		t.Fatalf("result=%+v calls=%d error=%v", result, calls, err)
	}
}

func TestPreflightNeverSends(t *testing.T) {
	c := clientFor(t, transportFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid request reached transport")
		return nil, nil
	}))
	for _, model := range []string{"", "fixture", "fixture:latest", "Fixture:approved", "fixture:approved "} {
		input := basicRequest()
		input.Model = model
		_, err := c.Chat(context.Background(), input)
		expectCode(t, err, CodeModelNotAllowed)
	}
	for name, messages := range map[string][]Message{
		"empty":           nil,
		"tool":            {{"tool", "no tool"}, {RoleUser, "text"}},
		"unknown role":    {{"developer", "text"}, {RoleUser, "text"}},
		"assistant first": {{RoleAssistant, "text"}, {RoleUser, "text"}},
		"assistant last":  {{RoleUser, "text"}, {RoleAssistant, "text"}},
		"repeated user":   {{RoleUser, "text"}, {RoleUser, "text"}},
		"late system":     {{RoleUser, "text"}, {RoleSystem, "text"}, {RoleUser, "text"}},
		"blank":           {{RoleUser, " \n\t"}},
		"bad utf8":        {{RoleUser, "\xff"}},
		"count":           make([]Message, maxMessages+1),
		"message cap":     {{RoleUser, strings.Repeat("x", maxMessageBytes+1)}},
		"encoded cap":     {{RoleUser, strings.Repeat("<", maxMessageBytes)}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := c.Chat(context.Background(), ChatRequest{Model: testModel, Messages: messages})
			expectCode(t, err, CodeInvalidRequest)
		})
	}
	t.Run("nil and canceled context", func(t *testing.T) {
		_, err := c.Chat(nil, basicRequest())
		expectCode(t, err, CodeInvalidRequest)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err = c.Chat(ctx, basicRequest())
		expectCode(t, err, CodeCanceled)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation not propagated: %v", err)
		}
	})
}

func TestFailClosedResponse(t *testing.T) {
	for _, tc := range []struct {
		name, body, contentType string
		status                  int
		declared                int64
		want                    Code
	}{
		{"daemon error", `{"error":"private daemon text"}`, "application/json", 500, -1, CodeHTTPStatus},
		{"missing model", `{"done":true,"message":{"role":"assistant","content":"text"}}`, "application/json", 200, -1, CodeInvalidResponse},
		{"model mismatch", strings.Replace(validReply, testModel, "wrong:tag", 1), "application/json", 200, -1, CodeInvalidResponse},
		{"incomplete", strings.Replace(validReply, `"done":true`, `"done":false`, 1), "application/json", 200, -1, CodeInvalidResponse},
		{"wrong role", strings.Replace(validReply, `"assistant"`, `"user"`, 1), "application/json", 200, -1, CodeInvalidResponse},
		{"blank", strings.Replace(validReply, "fixture response", " ", 1), "application/json", 200, -1, CodeInvalidResponse},
		{"tool calls", strings.Replace(validReply, `"content":`, `"tool_calls":[{}],"content":`, 1), "application/json", 200, -1, CodeInvalidResponse},
		{"images", strings.Replace(validReply, `"content":`, `"images":["fixture"],"content":`, 1), "application/json", 200, -1, CodeInvalidResponse},
		{"stream media", validReply, "application/x-ndjson", 200, -1, CodeInvalidResponse},
		{"multiple values", validReply + "\n" + validReply, "application/json", 200, -1, CodeInvalidResponse},
		{"malformed", `{"model":`, "application/json", 200, -1, CodeInvalidResponse},
		{"bad utf8", strings.Replace(validReply, "fixture response", "\xff", 1), "application/json", 200, -1, CodeInvalidResponse},
		{"success with error", strings.Replace(validReply, `"eval_count":3`, `"error":"private daemon text"`, 1), "application/json", 200, -1, CodeInvalidResponse},
		{"body exceeds cap", strings.Repeat("x", maxResponseBytes+1), "application/json", 200, -1, CodeResponseTooLarge},
		{"declared exceeds cap", validReply, "application/json", 200, maxResponseBytes + 1, CodeResponseTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := clientFor(t, transportFunc(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				calls++
				r := reply(tc.status, tc.contentType, tc.body)
				r.ContentLength = tc.declared
				return r, nil
			}))
			result, err := c.Chat(context.Background(), basicRequest())
			typed := expectCode(t, err, tc.want)
			if calls != 1 || result != (ChatResult{}) || strings.Contains(err.Error(), "private daemon text") {
				t.Fatalf("did not fail closed: calls=%d result=%+v err=%v", calls, result, err)
			}
			if tc.status != 200 && typed.HTTPStatus != tc.status {
				t.Fatalf("unexpected HTTP status: %d", typed.HTTPStatus)
			}
		})
	}
}

func TestUnsupportedResponseEncoding(t *testing.T) {
	for _, encodings := range [][]string{{"gzip"}, {"identity, gzip"}, {"identity", "identity"}, {"br"}, {""}} {
		c := clientFor(t, transportFunc(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			r := reply(http.StatusOK, "application/json", validReply)
			r.Header["Content-Encoding"] = encodings
			return r, nil
		}))
		_, err := c.Chat(context.Background(), basicRequest())
		expectCode(t, err, CodeInvalidResponse)
	}
}

func TestTransportFailuresRedactedAndTyped(t *testing.T) {
	for _, tc := range []struct {
		failure error
		code    Code
		target  error
	}{
		{errors.New("private transport detail"), CodeUnavailable, nil},
		{fmt.Errorf("private transport detail: %w", context.Canceled), CodeCanceled, context.Canceled},
		{fmt.Errorf("private transport detail: %w", context.DeadlineExceeded), CodeTimeout, context.DeadlineExceeded},
	} {
		c := clientFor(t, transportFunc(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			return nil, tc.failure
		}))
		_, err := c.Chat(context.Background(), basicRequest())
		expectCode(t, err, tc.code)
		if strings.Contains(err.Error(), "private") || errors.Is(err, tc.failure) || (tc.target != nil && !errors.Is(err, tc.target)) {
			t.Fatalf("unexpected error exposure or classification: %v", err)
		}
	}
}

// The fixture adapter translates only the fixed destination to the disposable
// server's ephemeral loopback port and never hands other addresses to a dialer.
func fixtureClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	tr := localTransport()
	tr.DialContext = fixedDialContext(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "tcp4" || addr != "127.0.0.1:11434" {
			t.Errorf("unexpected physical destination: %s %s", network, addr)
			return nil, errors.New("unexpected destination")
		}
		return (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, network, server.Listener.Addr().String())
	})
	return clientFor(t, tr)
}

func TestEphemeralFixtureSuccessAndNoRedirect(t *testing.T) {
	var calls atomic.Int32
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != http.MethodPost || r.Host != "127.0.0.1:11434" || r.URL.RequestURI() != "/api/chat" {
			t.Errorf("unexpected wire request: %s %s %s", r.Method, r.Host, r.URL.RequestURI())
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if n == 2 {
			w.Header().Set("Location", "/not-an-approved-route")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, validReply)
	})
	result, err := c.Chat(context.Background(), basicRequest())
	if err != nil || result.Message.Content != "fixture response" {
		t.Fatalf("fixture chat: %+v, %v", result, err)
	}
	_, err = c.Chat(context.Background(), basicRequest())
	typed := expectCode(t, err, CodeHTTPStatus)
	if got := calls.Load(); got != 2 || typed.HTTPStatus != http.StatusTemporaryRedirect {
		t.Fatalf("redirect was not terminal: got %d requests, status %d", got, typed.HTTPStatus)
	}
}

type signalingBody struct {
	io.ReadCloser
	started chan struct{}
}

func (b *signalingBody) Read(p []byte) (int, error) {
	select {
	case <-b.started:
	default:
		close(b.started)
	}
	return b.ReadCloser.Read(p)
}

func TestEphemeralFixtureBodyCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	c := fixtureClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":`)
		w.(http.Flusher).Flush()
		// The fixture, like a model daemon, need not observe the client's
		// cancellation. The assertion is that the client's body read returns.
		<-release
	})
	tr := c.http.Transport
	c.http.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		res, err := tr.RoundTrip(req)
		if err == nil {
			res.Body = &signalingBody{ReadCloser: res.Body, started: started}
		}
		return res, err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.Chat(ctx, basicRequest())
		done <- err
	}()
	select {
	case <-started:
		cancel()
	case <-ctx.Done():
		t.Fatal("ephemeral fixture did not start")
	}
	select {
	case err := <-done:
		expectCode(t, err, CodeCanceled)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("not context canceled: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("body read ignored cancellation")
	}
}
