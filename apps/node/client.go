package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	origin          = "https://43.142.18.248:18443"
	version         = "0.2.0"
	verificationURI = origin + "/?node=pair"
	wireLimit       = 72 << 10
)

var (
	deviceSecret   = regexp.MustCompile(`^ndev_[0-9a-f]{48}$`)
	nodeToken      = regexp.MustCompile(`^nkey_[0-9a-f]{48}$`)
	nodeID         = regexp.MustCompile(`^node_[0-9a-f]{48}$`)
	taskID         = regexp.MustCompile(`^ntask_[0-9a-f]{48}$`)
	taskLease      = regexp.MustCompile(`^nlease_[0-9a-f]{48}$`)
	gpuSessionID   = regexp.MustCompile(`^aps_[0-9a-f]{32}$`)
	gpuLease       = regexp.MustCompile(`^ngpu_[0-9a-f]{48}$`)
	humanCode      = regexp.MustCompile(`^[A-Z0-9]{5}-[A-Z0-9]{5}$`)
	errUnconfirmed = errors.New("request outcome unconfirmed; do not retry this operation automatically")
	errClosed      = errors.New("service is unavailable or device authorization is closed")
)

type apiClient struct{ http *http.Client }

func newAPI() *apiClient {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	t.DisableCompression = true
	t.ForceAttemptHTTP2 = false
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return &apiClient{&http.Client{Transport: t, Timeout: 8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func validAction(path string, credential bool) bool {
	switch path {
	case "/api/node/device/start", "/api/node/device/poll":
		return !credential
	case "/api/node/heartbeat", "/api/node/pause", "/api/node/resume", "/api/node/logout", "/api/node/task/claim", "/api/node/session/claim":
		return credential
	}
	if credential && gpuRoute(path) {
		return true
	}
	base := "/api/node/task/"
	if !credential || !strings.HasPrefix(path, base) || !strings.HasSuffix(path, "/complete") {
		return false
	}
	return taskID.MatchString(strings.TrimSuffix(strings.TrimPrefix(path, base), "/complete"))
}

func gpuRoute(path string) bool {
	const base = "/api/node/session/"
	if !strings.HasPrefix(path, base) {
		return false
	}
	id, action, ok := strings.Cut(strings.TrimPrefix(path, base), "/")
	if !ok || !gpuSessionID.MatchString(id) {
		return false
	}
	switch action {
	case "command", "ready", "chunk", "end":
		return true
	}
	return false
}

// Exact operation allowlist and numeric TLS authority. Callers cannot inject a
// URL, header, path segment, method, redirect, cookie or replayable body.
func (c *apiClient) post(ctx context.Context, path, token string, in, out any) (int, error) {
	return c.send(ctx, http.MethodPost, path, token, "", in, out)
}

func (c *apiClient) send(ctx context.Context, method, path, token, lease string, in, out any) (int, error) {
	taskScoped := strings.HasPrefix(path, "/api/node/task/") && path != "/api/node/task/claim"
	gpuScoped := gpuRoute(path)
	if token != "" && !nodeToken.MatchString(token) || (taskScoped || gpuScoped) != (lease != "") ||
		(taskScoped && !taskLease.MatchString(lease)) || (gpuScoped && !gpuLease.MatchString(lease)) {
		return 0, errClosed
	}
	var body []byte
	if method == http.MethodGet {
		if !taskScoped || token == "" || in != nil || !taskID.MatchString(strings.TrimPrefix(path, "/api/node/task/")) {
			return 0, errClosed
		}
	} else if method == http.MethodPost && validAction(path, token != "") {
		var e error
		body, e = json.Marshal(in)
		if e != nil || len(body) > wireLimit {
			return 0, errClosed
		}
	} else {
		return 0, errClosed
	}
	req, e := http.NewRequestWithContext(ctx, method, origin+path, bytes.NewReader(body))
	if e != nil {
		return 0, errClosed
	}
	req.GetBody = nil
	req.Header.Set("Origin", origin)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if lease != "" {
		req.Header.Set("Node-Lease", lease)
	}
	resp, e := c.http.Do(req)
	if e != nil {
		return 0, errUnconfirmed
	}
	defer resp.Body.Close()
	status := resp.StatusCode
	// Inspect error codes only on the one scoped media endpoint where the
	// documented stale-generation race is discard-only; other errors never replay.
	parseConflict := gpuScoped && strings.HasSuffix(path, "/chunk") && status == http.StatusConflict
	if (status >= 300 && !parseConflict) || status == http.StatusNoContent || out == nil {
		return status, nil
	}
	kind, _, e := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	enc := resp.Header.Get("Content-Encoding")
	if e != nil || kind != "application/json" || (enc != "" && !strings.EqualFold(enc, "identity")) || resp.ContentLength > wireLimit {
		return status, errUnconfirmed
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, wireLimit+1))
	if e != nil || len(raw) > wireLimit || json.Unmarshal(raw, out) != nil {
		return status, errUnconfirmed
	}
	return status, nil
}
