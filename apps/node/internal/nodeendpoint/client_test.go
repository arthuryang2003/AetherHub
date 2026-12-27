package nodeendpoint

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixtureCertificates(t *testing.T, ip string) (*x509.Certificate, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	start, end := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	root := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: start, NotAfter: end,
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	root, err = x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), NotBefore: start, NotAfter: end,
		IPAddresses: []net.IP{net.ParseIP(ip)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, root, &leafKey.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return root, tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

func endpointFixture(t *testing.T, ip string, handler http.HandlerFunc) (string, *x509.Certificate) {
	t.Helper()
	root, leaf := fixtureCertificates(t, ip)
	server := httptest.NewUnstartedServer(handler)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server.URL, root
}

func postRequest(t *testing.T, origin, suffix, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, origin+suffix, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", origin)
	return req
}

func TestFixedHTTPSClientScopeAndNoRedirect(t *testing.T) {
	var hits atomic.Int32
	origin, root := endpointFixture(t, "127.0.0.1", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.ProtoMajor != 1 || r.TLS == nil || r.TLS.Version < tls.VersionTLS12 || !r.Close ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Accept-Encoding") != "" {
			t.Error("unexpected HTTP wire settings")
		}
		if r.URL.Path == ChatPollPath {
			http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "synthetic"})
			w.Header().Set("Location", ChatResultPath)
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	roots := x509.NewCertPool()
	roots.AddCert(root)
	ordinary, chat := newClient(origin, roots, false), newClient(origin, roots, true)
	if ordinary.Timeout != 8*time.Second || chat.Timeout != 20*time.Second || ordinary.Jar != nil || chat.Jar != nil {
		t.Fatal("client profiles changed")
	}
	for _, c := range []*http.Client{ordinary, chat} {
		wire := c.Transport.(endpointTransport).wire
		if wire.Proxy != nil || wire.TLSClientConfig.InsecureSkipVerify || wire.ForceAttemptHTTP2 || wire.TLSNextProto == nil {
			t.Fatal("unexpected connection policy")
		}
	}
	for _, tc := range []struct {
		name, suffix string
		change       func(*http.Request)
	}{
		{"HTTP", ChatPollPath, func(r *http.Request) { r.URL.Scheme = "http" }},
		{"authority", ChatPollPath, func(r *http.Request) { r.URL.Host = "127.0.0.3:1" }},
		{"Host override", ChatPollPath, func(r *http.Request) { r.Host = "127.0.0.3:1" }},
		{"credentials in URL", ChatPollPath, func(r *http.Request) { r.URL.User = url.User("fixture") }},
		{"method", ChatPollPath, func(r *http.Request) { r.Method = http.MethodGet }},
		{"query", ChatPollPath + "?x=1", nil},
		{"empty query", ChatPollPath + "?", nil},
		{"fragment", ChatPollPath + "#x", nil},
		{"escaped path", "/api/node/chat/%70oll", nil},
		{"noncanonical path", "/api/node/chat/../chat/poll", nil},
		{"ordinary route", "/api/node/heartbeat", nil},
		{"wrong Origin", ChatPollPath, func(r *http.Request) { r.Header.Set("Origin", origin+"/") }},
		{"extra Origin", ChatPollPath, func(r *http.Request) { r.Header["origin"] = []string{origin} }},
		{"cookie", ChatPollPath, func(r *http.Request) { r.Header.Set("Cookie", "fixture=synthetic") }},
		{"browser header", ChatPollPath, func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "cors") }},
		{"lease", ChatPollPath, func(r *http.Request) { r.Header.Set("Node-Lease", "synthetic") }},
		{"idempotency", ChatPollPath, func(r *http.Request) { r.Header["Idempotency-Key"] = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := postRequest(t, origin, tc.suffix, "{}")
			if tc.change != nil {
				tc.change(req)
			}
			resp, err := chat.Do(req)
			if resp != nil {
				resp.Body.Close()
			}
			if !errors.Is(err, errRequestScope) {
				t.Fatal("request outside scope was not rejected")
			}
		})
	}
	for _, req := range []*http.Request{
		postRequest(t, origin, ChatPollPath, "{}"),
		postRequest(t, origin, "/api/node/heartbeat", strings.Repeat("a", NodeWireLimit+1)),
	} {
		if resp, err := ordinary.Do(req); !errors.Is(err, errRequestScope) {
			if resp != nil {
				resp.Body.Close()
			}
			t.Fatal("ordinary client exceeded its scope")
		}
	}
	for _, tc := range []struct {
		client *http.Client
		path   string
		status int
	}{
		{chat, ChatPollPath, http.StatusTemporaryRedirect},
		{chat, ChatResultPath, http.StatusNoContent},
		{ordinary, "/api/node/heartbeat", http.StatusNoContent},
	} {
		resp, err := tc.client.Do(postRequest(t, origin, tc.path, "{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatal("unexpected response status")
		}
	}
	if hits.Load() != 3 {
		t.Fatal("blocked request or redirect reached the server")
	}
}

func TestLoopbackTLSRejectsWrongRootAndWrongIP(t *testing.T) {
	for _, wrongName := range []bool{false, true} {
		ip := "127.0.0.1"
		if wrongName {
			ip = "127.0.0.2"
		}
		origin, root := endpointFixture(t, ip, func(http.ResponseWriter, *http.Request) {
			t.Error("rejected TLS connection reached HTTP handler")
		})
		if !wrongName {
			root, _ = fixtureCertificates(t, ip)
		}
		roots := x509.NewCertPool()
		roots.AddCert(root)
		resp, err := newClient(origin, roots, true).Do(postRequest(t, origin, ChatPollPath, "{}"))
		if resp != nil {
			resp.Body.Close()
		}
		var verification *tls.CertificateVerificationError
		if !errors.As(err, &verification) {
			t.Fatal("TLS did not reject wrong root or IP")
		}
	}
}

func fixturePublicPEM(cert []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})
}
