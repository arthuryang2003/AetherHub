package chatbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"

	"aetherhub/node/internal/nodeendpoint"
)

const maxErrorResponseBytes = 4 << 10

var (
	deviceCredentialPattern = regexp.MustCompile(`^nkey_[0-9a-f]{48}$`)
	ErrInvalidRequest       = errors.New("invalid chat transport request")
	ErrUnconfirmed          = errors.New("chat request outcome unconfirmed")
	ErrRequestGone          = errors.New("chat result request is no longer active")
)

// HTTPTransport carries a single device credential to the compiled HTTPS origin.
type HTTPTransport struct {
	client *http.Client
	origin string
	token  string
}

var _ Transport = (*HTTPTransport)(nil)

// NewHTTPTransport binds the transport to the current lifecycle's device token.
func NewHTTPTransport(token string) (*HTTPTransport, error) {
	if !deviceCredentialPattern.MatchString(token) {
		return nil, ErrInactive
	}
	client, err := nodeendpoint.NewChatClient()
	if err != nil {
		return nil, err
	}
	return &HTTPTransport{client: client, origin: nodeendpoint.Origin, token: token}, nil
}

func (t *HTTPTransport) Poll(ctx context.Context, p PollRequest) ([]byte, error) {
	if p.WaitSeconds != PollWaitSeconds {
		return nil, ErrInvalidRequest
	}
	body, err := json.Marshal(p)
	if err != nil || len(body) > MaxPollRequestBytes {
		return nil, ErrInvalidRequest
	}
	ctx, cancel := context.WithTimeout(ctx, PollTimeout)
	defer cancel()
	return t.post(ctx, nodeendpoint.ChatPollPath, body)
}

func (t *HTTPTransport) Result(ctx context.Context, body []byte) error {
	if len(body) == 0 || len(body) > MaxResultBytes {
		return ErrInvalidRequest
	}
	ctx, cancel := context.WithTimeout(ctx, ResultTimeout)
	defer cancel()
	_, err := t.post(ctx, nodeendpoint.ChatResultPath, body)
	return err
}

func (t *HTTPTransport) post(ctx context.Context, route string, body []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.origin+route, bytes.NewReader(body))
	if err != nil {
		return nil, ErrInvalidRequest
	}
	req.GetBody = nil
	req.Header.Set("Authorization", "Bearer "+t.token)
	req.Header.Set("Origin", t.origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := t.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrUnconfirmed
	}
	defer resp.Body.Close()
	poll := route == nodeendpoint.ChatPollPath
	var raw []byte
	switch {
	case resp.StatusCode == http.StatusNoContent:
	case poll && resp.StatusCode == http.StatusOK:
		raw, err = readJSONResponse(resp, MaxCommandBytes)
	default:
		err = chatResponseError(resp, poll)
	}
	if ctx.Err() != nil {
		clear(raw)
		return nil, ctx.Err()
	}
	return raw, err
}

func readJSONResponse(resp *http.Response, limit int) ([]byte, error) {
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	encodings := resp.Header.Values("Content-Encoding")
	if err != nil || media != "application/json" || len(resp.Header.Values("Content-Type")) != 1 ||
		len(encodings) > 1 || (len(encodings) == 1 && !strings.EqualFold(encodings[0], "identity")) ||
		resp.ContentLength > int64(limit) {
		return nil, ErrUnconfirmed
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil || len(raw) == 0 || len(raw) > limit {
		clear(raw)
		return nil, ErrUnconfirmed
	}
	return raw, nil
}

func chatResponseError(resp *http.Response, poll bool) error {
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrInactive
	case http.StatusNotFound:
		// Core also uses 404 when this device is no longer the primary.
		if !poll && responseCode(resp) == "chat_request_gone" {
			return ErrRequestGone
		}
		return ErrInactive
	case http.StatusConflict:
		switch responseCode(resp) {
		case "chat_primary_required", "chat_primary_changed", "chat_device_not_eligible":
			return ErrInactive
		}
	case http.StatusServiceUnavailable:
		switch responseCode(resp) {
		case "chat_device_unavailable", "nodes_unavailable":
			return ErrInactive
		}
	}
	return ErrUnconfirmed
}

func responseCode(resp *http.Response) string {
	raw, err := readJSONResponse(resp, maxErrorResponseBytes)
	if err != nil {
		return ""
	}
	defer clear(raw)
	fields, ok := decodeObject(raw, 1)
	if !ok {
		return ""
	}
	problem, ok := decodeObject(fields["error"], 2)
	var code string
	if !ok || !take(problem, "code", &code) {
		return ""
	}
	return code
}
