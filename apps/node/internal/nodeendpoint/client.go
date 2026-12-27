// Package nodeendpoint provides the compiled-in HTTPS entrance for the node.
package nodeendpoint

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"path"
	"strings"
	"time"
)

const (
	VerificationURI = Origin + "/?node=pair"
	NodeWireLimit   = 72 << 10
	NodeTimeout     = 8 * time.Second
	ChatPollPath    = "/api/node/chat/poll"
	ChatResultPath  = "/api/node/chat/result"
	ChatPollTimeout = 20 * time.Second
)

var errRequestScope = errors.New("request outside the compiled node endpoint scope")

// NewClient returns the ordinary node HTTP client. The caller keeps its
// operation, credential, lease and response-size validation.
func NewClient() (*http.Client, error) { return profileClient(false) }

// NewChatClient returns a separate client limited to the two chat POST routes.
// The chat adapter supplies the route-specific body limits and result deadline.
func NewChatClient() (*http.Client, error) { return profileClient(true) }

func profileClient(chat bool) (*http.Client, error) {
	roots, err := profileRoots()
	if err != nil {
		return nil, err
	}
	return newClient(Origin, roots, chat), nil
}

func newClient(origin string, roots *x509.CertPool, chat bool) *http.Client {
	timeout := NodeTimeout
	if chat {
		timeout = ChatPollTimeout
	}
	dialer := &net.Dialer{Timeout: NodeTimeout}
	wire := &http.Transport{
		DialContext:            dialer.DialContext,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		TLSHandshakeTimeout:    NodeTimeout,
		MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, NextProtos: []string{"http/1.1"}},
		TLSNextProto:           map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	return &http.Client{
		Transport: endpointTransport{wire: wire, origin: origin, host: strings.TrimPrefix(origin, "https://"), chat: chat},
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type endpointTransport struct {
	wire         *http.Transport
	origin, host string
	chat         bool
}

func (t endpointTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.allowed(req) {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, errRequestScope
	}
	// Every POST uses a fresh HTTP/1.1 connection and has no replay body.
	one := req.WithContext(req.Context())
	one.GetBody = nil
	return t.wire.RoundTrip(one)
}

func (t endpointTransport) allowed(req *http.Request) bool {
	u := req.URL
	if u == nil || u.Scheme != "https" || u.Host != t.host || req.Host != t.host ||
		u.User != nil || u.Opaque != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		u.RawFragment != "" || u.RawPath != "" || req.RequestURI != "" ||
		!strings.HasPrefix(u.Path, "/api/node/") || path.Clean(u.Path) != u.Path ||
		u.EscapedPath() != u.Path || strings.ContainsRune(u.Path, '\\') ||
		!exactHeader(req.Header, "Origin", t.origin) || len(req.TransferEncoding) != 0 || len(req.Trailer) != 0 {
		return false
	}
	for name := range req.Header {
		name = strings.ToLower(name)
		if name == "cookie" || name == "cookie2" || name == "referer" || name == "host" ||
			name == "proxy-authorization" || name == "idempotency-key" || name == "x-idempotency-key" ||
			strings.HasPrefix(name, "sec-fetch-") || (t.chat && name == "node-lease") {
			return false
		}
	}
	if t.chat {
		return req.Method == http.MethodPost && (u.Path == ChatPollPath || u.Path == ChatResultPath)
	}
	if u.Path == "/api/node/chat" || strings.HasPrefix(u.Path, "/api/node/chat/") {
		return false
	}
	if req.Method == http.MethodGet {
		return (req.Body == nil || req.Body == http.NoBody) && req.ContentLength == 0
	}
	return req.Method == http.MethodPost && req.ContentLength > 0 && req.ContentLength <= NodeWireLimit
}

func exactHeader(headers http.Header, key, value string) bool {
	count := 0
	for name, values := range headers {
		if strings.EqualFold(name, key) {
			if len(values) != 1 || values[0] != value {
				return false
			}
			count++
		}
	}
	return count == 1
}
