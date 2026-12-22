// Package ollama provides a deliberately unwired, opt-in adapter for a trusted
// local Ollama daemon. It does not establish daemon identity or model provenance.
package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	loopbackAddr = "127.0.0.1:11434"
	chatPath     = "/api/chat"
	chatURL      = "http://" + loopbackAddr + chatPath

	dialTimeout      = 2 * time.Second
	requestTimeout   = 30 * time.Second
	maxMessages      = 64
	maxMessageBytes  = 32 << 10
	maxRequestBytes  = 128 << 10
	maxResponseBytes = 1 << 20
	maxOutputTokens  = 1024
)

var (
	modelName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}:[a-z0-9][a-z0-9_.-]{0,63}$`)
	cloudName = regexp.MustCompile(`(^|[-_.:])cloud($|[-_.:])`)
)

// Config gives the operator explicit opt-in and a single exact local model.
// Enabled must stay false until a separately approved caller verifies the
// deployment assumptions in this package's README.
type Config struct {
	Enabled bool
	Model   string
}

// Role is a text-only role. Chat checks roles and message order before I/O.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

type Message struct {
	Role    Role   `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	Model    string
	Messages []Message
}

type ChatResult struct {
	Model   string
	Message Message
}

// Code classifies a failure without carrying prompt, response, or transport text.
type Code string

const (
	CodeDisabled             Code = "disabled"
	CodeInvalidConfiguration Code = "invalid_configuration"
	CodeInvalidRequest       Code = "invalid_request"
	CodeModelNotAllowed      Code = "model_not_allowed"
	CodeCanceled             Code = "canceled"
	CodeTimeout              Code = "timeout"
	CodeUnavailable          Code = "unavailable"
	CodeHTTPStatus           Code = "http_status"
	CodeResponseTooLarge     Code = "response_too_large"
	CodeInvalidResponse      Code = "invalid_response"
)

// Error deliberately contains only a stable classification and (for non-200
// HTTP responses) the status code. Daemon bodies and raw network errors never escape.
type Error struct {
	Code       Code
	HTTPStatus int
}

func (e *Error) Error() string { return "ollama: " + string(e.Code) }

func (e *Error) Is(target error) bool {
	return (e.Code == CodeCanceled && target == context.Canceled) ||
		(e.Code == CodeTimeout && target == context.DeadlineExceeded)
}

type Client struct {
	model string
	http  *http.Client
}

// New validates configuration without making network requests, reading the
// environment, launching a process, or interacting with an Ollama installation.
func New(config Config) (*Client, error) {
	return newClient(config, nil)
}

// The RoundTripper override is package-private and used only by tests.
func newClient(config Config, transport http.RoundTripper) (*Client, error) {
	if !config.Enabled {
		return nil, &Error{Code: CodeDisabled}
	}
	if !modelName.MatchString(config.Model) || cloudName.MatchString(config.Model) {
		return nil, &Error{Code: CodeInvalidConfiguration}
	}
	if transport == nil {
		transport = localTransport()
	}
	return &Client{
		model: config.Model,
		http: &http.Client{
			Transport: transport,
			Timeout:   requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func localTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: dialTimeout}
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            fixedDialContext(dialer.DialContext),
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxConnsPerHost:        4,
		ResponseHeaderTimeout:  requestTimeout,
		MaxResponseHeaderBytes: 16 << 10,
	}
}

func fixedDialContext(dial func(context.Context, string, string) (net.Conn, error)) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != loopbackAddr || network != "tcp" {
			return nil, &Error{Code: CodeInvalidRequest}
		}
		return dial(ctx, "tcp4", loopbackAddr)
	}
}

// Chat performs a single non-streaming text chat. It never retries, switches
// models, invokes tools, or follows redirects. Caller cancellation is preserved.
func (c *Client) Chat(ctx context.Context, input ChatRequest) (ChatResult, error) {
	if c == nil || c.http == nil {
		return ChatResult{}, &Error{Code: CodeDisabled}
	}
	if ctx == nil {
		return ChatResult{}, &Error{Code: CodeInvalidRequest}
	}
	if err := ctx.Err(); err != nil {
		return ChatResult{}, transportError(err)
	}
	if input.Model != c.model {
		return ChatResult{}, &Error{Code: CodeModelNotAllowed}
	}
	if !validMessages(input.Messages) {
		return ChatResult{}, &Error{Code: CodeInvalidRequest}
	}
	wire := chatInput{Model: c.model, Messages: input.Messages, Options: chatOptions{NumPredict: maxOutputTokens}}
	body, err := json.Marshal(wire)
	if err != nil || len(body) > maxRequestBytes {
		return ChatResult{}, &Error{Code: CodeInvalidRequest}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, chatURL, bytes.NewReader(body))
	if err != nil {
		return ChatResult{}, &Error{Code: CodeInvalidRequest}
	}
	// bytes.Reader gives Net/HTTP a replayable GetBody by default. Do not
	// permit replay even if a future transport were to reuse connections.
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	res, err := c.http.Do(req)
	if err != nil {
		return ChatResult{}, transportError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ChatResult{}, &Error{Code: CodeHTTPStatus, HTTPStatus: res.StatusCode}
	}
	if res.ContentLength > maxResponseBytes {
		return ChatResult{}, &Error{Code: CodeResponseTooLarge}
	}
	encodings := res.Header.Values("Content-Encoding")
	if len(encodings) > 1 || (len(encodings) == 1 && !strings.EqualFold(strings.TrimSpace(encodings[0]), "identity")) {
		return ChatResult{}, &Error{Code: CodeInvalidResponse}
	}
	mediaType, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return ChatResult{}, &Error{Code: CodeInvalidResponse}
	}
	body, err = io.ReadAll(io.LimitReader(res.Body, maxResponseBytes+1))
	if err != nil {
		return ChatResult{}, transportError(err)
	}
	if len(body) > maxResponseBytes {
		return ChatResult{}, &Error{Code: CodeResponseTooLarge}
	}
	var output chatOutput
	if !utf8.Valid(body) || json.Unmarshal(body, &output) != nil || !output.Done || output.Model != c.model ||
		output.Error != "" || output.Message.Role != RoleAssistant || strings.TrimSpace(output.Message.Content) == "" ||
		len(output.Message.ToolCalls) != 0 || len(output.Message.Images) != 0 {
		return ChatResult{}, &Error{Code: CodeInvalidResponse}
	}
	return ChatResult{Model: output.Model, Message: Message{Role: output.Message.Role, Content: output.Message.Content}}, nil
}

type chatInput struct {
	Model    string      `json:"model"`
	Messages []Message   `json:"messages"`
	Stream   bool        `json:"stream"`
	Think    bool        `json:"think"`
	Options  chatOptions `json:"options"`
}

type chatOptions struct {
	NumPredict int `json:"num_predict"`
}

type chatOutput struct {
	Model   string `json:"model"`
	Done    bool   `json:"done"`
	Error   string `json:"error"`
	Message struct {
		Role      Role              `json:"role"`
		Content   string            `json:"content"`
		ToolCalls []json.RawMessage `json:"tool_calls"`
		Images    []json.RawMessage `json:"images"`
	} `json:"message"`
}

func validMessages(messages []Message) bool {
	if len(messages) == 0 || len(messages) > maxMessages || messages[len(messages)-1].Role != RoleUser {
		return false
	}
	total := 0
	expected := RoleUser
	for i, message := range messages {
		total += len(message.Content)
		if len(message.Content) > maxMessageBytes || total > maxRequestBytes ||
			!utf8.ValidString(message.Content) || strings.TrimSpace(message.Content) == "" {
			return false
		}
		if i == 0 && message.Role == RoleSystem {
			continue
		}
		if message.Role != expected {
			return false
		}
		if expected == RoleUser {
			expected = RoleAssistant
		} else {
			expected = RoleUser
		}
	}
	return true
}

func transportError(err error) *Error {
	if errors.Is(err, context.Canceled) {
		return &Error{Code: CodeCanceled}
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return &Error{Code: CodeTimeout}
	}
	return &Error{Code: CodeUnavailable}
}
