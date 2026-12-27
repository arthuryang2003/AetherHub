package providernet

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxResponse     = 512 << 10
	maxInput        = 64 << 10
	maxText         = 64 << 10
	maxModels       = 512
	maxOutputTokens = 4096
	requestTimeout  = 90 * time.Second
)

// Error is safe to return/log as a code. It intentionally does not unwrap any
// transport, URL, response, credential or request text.
type Error struct{ Code string }

func (e *Error) Error() string   { return e.Code }
func errCode(code string) *Error { return &Error{Code: code} }

// Endpoint is an internal request object, never a persistence or browser DTO.
type Endpoint struct {
	Preset  string
	BaseURL string
	APIKey  string `json:"-"`
}

func (Endpoint) String() string   { return "providernet.Endpoint(redacted)" }
func (Endpoint) GoString() string { return "providernet.Endpoint(redacted)" }

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type ChatRequest struct {
	Model           string
	Messages        []Message
	MaxOutputTokens int
	PlatformBilling bool
}
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}
type ChatResponse struct {
	Text         string
	FinishReason string
	Usage        *Usage // reported by provider; not a verified billing receipt
}
type Connection struct {
	Models        []string `json:"models"`
	LatencyMillis int64    `json:"latency_ms"`
	Status        string   `json:"status"` // reachable, not proof that a key is valid
}

// Client is created once per server. Its local global limiter is a secondary
// bound, not a replacement for account/tenant limits at the HTTP layer.
type Client struct {
	lookup  lookupFunc
	dial    dialFunc
	roots   *x509.CertPool // nil in production: OS trust store only
	policy  *EgressPolicy
	mu      sync.Mutex
	started []time.Time
	active  int
}

// NewApproved constructs the bounded HTTPS transport. A missing or empty policy
// never creates a client which can contact a provider.
func NewApproved(policy *EgressPolicy) (*Client, error) {
	if policy == nil || len(policy.origins) == 0 || len(policy.denied) == 0 {
		return nil, errEgressPolicy
	}
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	return &Client{lookup: net.DefaultResolver.LookupNetIP, dial: dialer.DialContext, policy: policy}, nil
}

// NewApprovedSystemHTTPS uses the deployment's approved provider allowlist,
// existing system resolver and trust roots. It is not a relay fallback.
func NewApprovedSystemHTTPS(policy *EgressPolicy, publicIngress netip.Addr) (*Client, error) {
	if policy == nil || !publicAddress(publicIngress) || !policy.blocksAddress(publicIngress) {
		return nil, errEgressPolicy
	}
	return NewApproved(policy)
}

func (c *Client) begin(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := 0
	for i < len(c.started) && now.Sub(c.started[i]) >= time.Second {
		i++
	}
	c.started = c.started[i:]
	if c.active >= 8 || len(c.started) >= 8 {
		return false
	}
	c.started = append(c.started, now)
	c.active++
	return true
}
func (c *Client) done() { c.mu.Lock(); c.active--; c.mu.Unlock() }

func validKey(key string) bool {
	if len(key) < 1 || len(key) > 1024 {
		return false
	}
	for i := range len(key) {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}
func validModel(model string) bool {
	if len(model) < 1 || len(model) > 200 {
		return false
	}
	for i := range len(model) {
		b := model[i]
		if !word(b) && !strings.ContainsRune("-_.:/", rune(b)) {
			return false
		}
	}
	return true
}

// ValidTextModelID checks a provider's identifier syntax without contacting it.
func ValidTextModelID(preset, model string) bool {
	if preset == "gemini" {
		return geminiModelID(model) != ""
	}
	return validModel(model)
}

func (c *Client) transport(ctx context.Context, cfg Endpoint, method, suffix string, payload []byte) ([]byte, error) {
	base, err := ValidateEndpoint(cfg.Preset, cfg.BaseURL)
	if err != nil || !validKey(cfg.APIKey) {
		return nil, errCode("provider_invalid")
	}
	if ctx.Err() != nil {
		return nil, transportError(ctx.Err())
	}
	if c == nil || c.lookup == nil || c.dial == nil || c.policy == nil {
		return nil, errCode("provider_unavailable")
	}
	if !c.policy.AllowsEndpoint(cfg.Preset, cfg.BaseURL) || cfg.BaseURL != base {
		return nil, errCode("provider_origin_unapproved")
	}
	if !c.begin(time.Now()) {
		return nil, errCode("provider_busy")
	}
	defer c.done()
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, base+suffix, bytes.NewReader(payload))
	if err != nil {
		return nil, errCode("provider_invalid")
	}
	request.GetBody = nil // do not authorize a body replay
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Accept-Encoding", "identity")
	if cfg.Preset == "gemini" {
		request.Header.Set("x-goog-api-key", cfg.APIKey)
	} else {
		request.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	request.Header.Set("User-Agent", "AetherHub-Model-Service/1")
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Close = true
	u, _ := url.Parse(base) // already validated
	host := u.Hostname()
	tr := &http.Transport{
		DialContext:            pinnedDial(c.lookup, c.dial, host, c.policy),
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, RootCAs: c.roots, NextProtos: []string{"http/1.1"}},
		TLSNextProto:           map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableKeepAlives:      true,
		DisableCompression:     true,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  80 * time.Second,
		MaxResponseHeaderBytes: 16 << 10,
	}
	defer tr.CloseIdleConnections()
	cli := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cli.Do(request)
	if err != nil {
		return nil, transportError(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, errCode("provider_auth")
	case resp.StatusCode == 429:
		return nil, errCode("provider_rate_limited")
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, errCode("provider_redirect")
	case resp.StatusCode == 400 || resp.StatusCode == 402 || resp.StatusCode == 404 ||
		resp.StatusCode == 413 || resp.StatusCode == 422:
		return nil, errCode("provider_rejected")
	default:
		return nil, errCode("provider_unavailable")
	}
	ct, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	ce := resp.Header.Get("Content-Encoding")
	if err != nil || ct != "application/json" || (ce != "" && !strings.EqualFold(ce, "identity")) || resp.ContentLength > maxResponse {
		return nil, errCode("provider_bad_response")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, transportError(err)
	}
	if len(data) > maxResponse || !utf8.Valid(data) {
		return nil, errCode("provider_bad_response")
	}
	return data, nil
}

func transportError(err error) error {
	var ne net.Error
	switch {
	case errors.Is(err, blockedDestination):
		return errCode("provider_unsafe")
	case errors.Is(err, context.Canceled):
		return errCode("provider_cancelled")
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return errCode("provider_timeout")
	default:
		return errCode("provider_unavailable")
	}
}

// Check requests metadata only. No generation, pagination, retries, or vendor
// response/details are exposed. Return only actual validated model identifiers.
func (c *Client) Check(ctx context.Context, cfg Endpoint) (Connection, error) {
	start := time.Now()
	path := "/models"
	if cfg.Preset == "hops" {
		path += "?protocol=openai-completions"
	}
	data, err := c.transport(ctx, cfg, http.MethodGet, path, nil)
	if err != nil {
		return Connection{}, err
	}
	if cfg.Preset == "gemini" {
		return geminiModels(data, cfg.APIKey, start)
	}
	var wire struct {
		Data *[]struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if !strictResponse(data, &wire) || wire.Data == nil || len(*wire.Data) > maxModels {
		return Connection{}, errCode("provider_bad_response")
	}
	models := make([]string, 0, len(*wire.Data))
	seen := map[string]bool{}
	for _, m := range *wire.Data {
		if !validModel(m.ID) || strings.Contains(m.ID, cfg.APIKey) {
			return Connection{}, errCode("provider_bad_response")
		}
		if !seen[m.ID] {
			seen[m.ID] = true
			models = append(models, m.ID)
		}
	}
	sort.Strings(models)
	return Connection{Models: models, LatencyMillis: time.Since(start).Milliseconds(), Status: "reachable"}, nil
}

func (c *Client) CheckModel(ctx context.Context, cfg Endpoint, model string) error {
	if cfg.Preset == "gemini" {
		model = geminiModelID(model)
	}
	if !validModel(model) {
		return errCode("provider_invalid")
	}
	out, err := c.Check(ctx, cfg)
	if err != nil {
		return err
	}
	i := sort.SearchStrings(out.Models, model)
	if i == len(out.Models) || out.Models[i] != model {
		return errCode("provider_model_unlisted")
	}
	return nil
}

func (c *Client) Chat(ctx context.Context, cfg Endpoint, in ChatRequest) (ChatResponse, error) {
	if !validModel(in.Model) || in.MaxOutputTokens < 1 || in.MaxOutputTokens > maxOutputTokens || len(in.Messages) < 1 || len(in.Messages) > 32 {
		return ChatResponse{}, errCode("provider_invalid")
	}
	total := 0
	for _, msg := range in.Messages {
		total += len(msg.Content)
		if total > maxInput || (msg.Role != "user" && msg.Role != "system" && msg.Role != "assistant") || !validText(msg.Content) {
			return ChatResponse{}, errCode("provider_invalid")
		}
	}
	if in.Messages[len(in.Messages)-1].Role != "user" {
		return ChatResponse{}, errCode("provider_invalid")
	}
	if cfg.Preset == "gemini" {
		return c.geminiChat(ctx, cfg, in)
	}
	body := struct {
		Model               string    `json:"model"`
		Messages            []Message `json:"messages"`
		MaxTokens           int       `json:"max_tokens,omitempty"`
		MaxCompletionTokens int       `json:"max_completion_tokens,omitempty"`
		Stream              bool      `json:"stream"`
	}{Model: in.Model, Messages: in.Messages}
	if cfg.Preset == "openai" {
		body.MaxCompletionTokens = in.MaxOutputTokens
	} else {
		body.MaxTokens = in.MaxOutputTokens
	}
	payload, err := json.Marshal(body)
	if err != nil || len(payload) > 400<<10 {
		return ChatResponse{}, errCode("provider_invalid")
	}
	data, err := c.transport(ctx, cfg, http.MethodPost, "/chat/completions", payload)
	if err != nil {
		return ChatResponse{}, err
	}
	var wire struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Role         string            `json:"role"`
				Content      string            `json:"content"`
				Refusal      string            `json:"refusal"`
				ToolCalls    []json.RawMessage `json:"tool_calls"`
				FunctionCall *json.RawMessage  `json:"function_call"`
			} `json:"message"`
		} `json:"choices"`
		Usage json.RawMessage `json:"usage"`
	}
	if !strictResponse(data, &wire) || len(wire.Choices) != 1 {
		return ChatResponse{}, errCode("provider_bad_response")
	}
	choice := wire.Choices[0]
	msg := choice.Message
	if (choice.FinishReason != "stop" && choice.FinishReason != "length") || msg.Role != "assistant" || msg.Refusal != "" || len(msg.ToolCalls) != 0 || msg.FunctionCall != nil || len(msg.Content) > maxText || !validText(msg.Content) || strings.Contains(msg.Content, cfg.APIKey) {
		return ChatResponse{}, errCode("provider_bad_response")
	}
	out := ChatResponse{Text: msg.Content, FinishReason: choice.FinishReason}
	if len(wire.Usage) != 0 && string(wire.Usage) != "null" {
		var u struct {
			Input  *int `json:"prompt_tokens"`
			Output *int `json:"completion_tokens"`
			Total  *int `json:"total_tokens"`
		}
		if !strictResponse(wire.Usage, &u) || u.Input == nil || u.Output == nil || u.Total == nil ||
			*u.Input < 0 || *u.Input > 1_000_000 || *u.Output < 0 || *u.Output > in.MaxOutputTokens || *u.Total != *u.Input+*u.Output {
			// The reviewed text APIs can report a valid reply without coherent
			// usage. BYOK may return that reply, while billing requires usage.
			if cfg.Preset == "openai" || cfg.Preset == "hops" {
				return out, nil
			}
			return ChatResponse{}, errCode("provider_bad_response")
		}
		out.Usage = &Usage{InputTokens: *u.Input, OutputTokens: *u.Output, TotalTokens: *u.Total}
	}
	return out, nil
}

func validText(s string) bool {
	if !utf8.ValidString(s) || strings.TrimSpace(s) == "" {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

// Reject duplicate/case-conflicting keys at all depths before Go's fallback
// case-insensitive field binding. Terminate at a small depth and one JSON value.
func strictResponse(data []byte, dst any) bool {
	data = bytes.Trim(data, " \t\r\n")
	if len(data) == 0 || data[0] != '{' {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if !oneValue(d, 0) {
		return false
	}
	if _, err := d.Token(); err != io.EOF {
		return false
	}
	return json.Unmarshal(data, dst) == nil
}

func oneValue(d *json.Decoder, depth int) bool {
	if depth > 24 {
		return false
	}
	t, err := d.Token()
	if err != nil {
		return false
	}
	switch t {
	case json.Delim('{'):
		seen := map[string]struct{}{}
		for d.More() {
			k, e := d.Token()
			key, ok := k.(string)
			if e != nil || !ok {
				return false
			}
			key = strings.ToLower(key)
			if _, ok = seen[key]; ok {
				return false
			}
			seen[key] = struct{}{}
			if !oneValue(d, depth+1) {
				return false
			}
		}
		t, err = d.Token()
		return err == nil && t == json.Delim('}')
	case json.Delim('['):
		for d.More() {
			if !oneValue(d, depth+1) {
				return false
			}
		}
		t, err = d.Token()
		return err == nil && t == json.Delim(']')
	default:
		return true
	}
}
