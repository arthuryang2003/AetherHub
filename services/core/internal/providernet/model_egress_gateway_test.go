package providernet

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const relayFixtureName = "relay.example.net"
const relayFixtureHopsHost = "hopsapi.com"
const relayFixtureHopsBase = "https://hopsapi.com/v1"

func relayTestPolicy(t *testing.T) *EgressPolicy {
	t.Helper()
	p, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, "hops", "43.142.18.248/32,2606:4700:abcd::/48")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func relayTestDNS(ip4, ip6 string) RelayLookup {
	return func(_ context.Context, family, name string) ([]netip.Addr, bool, error) {
		if name != relayFixtureHopsHost+"." {
			return nil, false, errors.New("unexpected fixture DNS name")
		}
		var ip string
		switch family {
		case "ip4":
			ip = ip4
		case "ip6":
			ip = ip6
		default:
			return nil, false, errors.New("unexpected fixture DNS family")
		}
		if ip == "" {
			return nil, true, nil
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, false, nil
	}
}

func relayTestCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return ca, key, pool
}

func relayTestLeaf(t *testing.T, ca *x509.Certificate, signingKey *ecdsa.PrivateKey, role []x509.ExtKeyUsage, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: serial, DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: role}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, signingKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func relayTestTrust(t *testing.T) (client, server RelayTrust, unrestricted tls.Certificate) {
	t.Helper()
	ca, key, roots := relayTestCA(t)
	client.Local = relayTestLeaf(t, ca, key, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, "core.example.net")
	server.Local = relayTestLeaf(t, ca, key, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, relayFixtureName)
	client.PeerRoots, server.PeerRoots = roots, roots
	client.PeerLeafSHA256, server.PeerLeafSHA256 = sha256.Sum256(server.Local.Certificate[0]), sha256.Sum256(client.Local.Certificate[0])
	return client, server, relayTestLeaf(t, ca, key, nil, "core.example.net")
}

func relayTestListen(t *testing.T, r *ModelEgressGateway) netip.AddrPort {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != context.Canceled {
				t.Errorf("unexpected relay shutdown: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("relay did not shut down")
		}
	})
	return listener.Addr().(*net.TCPAddr).AddrPort()
}

type relayCapture struct {
	net.Conn
	mu    *sync.Mutex
	bytes *bytes.Buffer
}

func (c *relayCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	_, _ = c.bytes.Write(p)
	c.mu.Unlock()
	return c.Conn.Write(p)
}

func TestModelEgressGatewayNestedHTTPAndVendorTrust(t *testing.T) {
	for _, candidate := range []struct {
		name, host, address string
		trust               bool
	}{
		{"v4", relayFixtureHopsHost, "8.8.8.8", true}, {"v6", relayFixtureHopsHost, "2606:4700:4700::1111", true},
		{"wrong-vendor-SAN", "other.example.net", "8.8.8.8", true}, {"untrusted-vendor-root", relayFixtureHopsHost, "8.8.8.8", false},
	} {
		t.Run(candidate.name, func(t *testing.T) {
			clientTrust, serverTrust, _ := relayTestTrust(t)
			ca, key, roots := relayTestCA(t)
			cert := relayTestLeaf(t, ca, key, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, candidate.host)
			var requests atomic.Int32
			vendor := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests.Add(1)
				if req.TLS == nil || req.TLS.ServerName != relayFixtureHopsHost || req.Host != relayFixtureHopsHost || req.Proto != "HTTP/1.1" || req.Header.Get("Authorization") != "Bearer "+fixtureKey {
					t.Error("nested vendor request violated TLS or auth constraints")
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodGet && req.URL.RequestURI() == "/v1/models?protocol=openai-completions":
					fmt.Fprint(w, `{"data":[{"id":"fixture-model"}]}`)
				case req.Method == http.MethodPost && req.URL.RequestURI() == "/v1/chat/completions":
					body, err := io.ReadAll(io.LimitReader(req.Body, 2048))
					if err != nil || !bytes.Contains(body, []byte("fixture-nested-message")) {
						t.Error("wrong nested chat input")
					}
					fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"fixture output"}}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
				default:
					t.Error("unexpected vendor HTTP method or path")
				}
			}))
			vendor.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
			vendor.StartTLS()
			t.Cleanup(vendor.Close)
			var dials atomic.Int32
			var mu sync.Mutex
			var capture bytes.Buffer
			policy := relayTestPolicy(t)
			ip := netip.MustParseAddr(candidate.address)
			coreDNS := relayDNSFixture(t, ip, nil, false)
			relayDNS := relayDNSFixture(t, ip, nil, false)
			relay, err := newModelEgressGateway(policy, serverTrust, relayDNS, func(ctx context.Context, network, address string) (net.Conn, error) {
				dials.Add(1)
				if network != "tcp" || address != net.JoinHostPort(candidate.address, "443") {
					t.Error("upstream did not dial the pinned numeric address")
					return nil, errModelEgressGateway
				}
				up, err := (&net.Dialer{}).DialContext(ctx, "tcp4", vendor.Listener.Addr().String())
				if err != nil {
					return nil, err
				}
				return &relayCapture{Conn: up, mu: &mu, bytes: &capture}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			client, err := NewModelEgressGatewayClient(policy, relayTestListen(t, relay).String(), relayFixtureName, clientTrust, coreDNS)
			if err != nil {
				t.Fatal(err)
			}
			if candidate.trust {
				client.clients["hops"].roots = roots
			} else {
				client.clients["hops"].roots = x509.NewCertPool()
			}
			endpoint := Endpoint{Preset: "hops", BaseURL: relayFixtureHopsBase, APIKey: fixtureKey}
			out, err := client.Check(context.Background(), endpoint)
			wantDials := int32(1)
			if candidate.trust && candidate.host == relayFixtureHopsHost {
				if err != nil || len(out.Models) != 1 || out.Models[0] != "fixture-model" || requests.Load() != 1 {
					t.Fatalf("nested request did not complete: %v %v", out, err)
				}
				chat, err := client.Chat(context.Background(), endpoint, ChatRequest{Model: "fixture-model", Messages: []Message{{Role: "user", Content: "fixture-nested-message"}}, MaxOutputTokens: 12})
				if err != nil || chat.Text != "fixture output" || chat.Usage == nil || chat.Usage.TotalTokens != 5 || requests.Load() != 2 {
					t.Fatalf("nested chat did not complete: %v %v", chat, err)
				}
				wantDials++
			} else if err == nil || requests.Load() != 0 {
				t.Fatal("invalid vendor identity accepted")
			}
			if dials.Load() != wantDials {
				t.Fatalf("expected one upstream dial per operation, got %d want %d", dials.Load(), wantDials)
			}
			mu.Lock()
			defer mu.Unlock()
			if bytes.Contains(capture.Bytes(), []byte(fixtureKey)) || bytes.Contains(capture.Bytes(), []byte("/v1/models")) || bytes.Contains(capture.Bytes(), []byte("fixture-nested-message")) || !bytes.Contains(capture.Bytes(), []byte(relayFixtureHopsHost)) {
				t.Error("upstream bytes were not opaque nested TLS with intact ClientHello")
			}
		})
	}
}

func TestModelEgressGatewayDNSRejectsAllInvalidAnswers(t *testing.T) {
	policy := relayTestPolicy(t)
	for _, c := range []struct{ ip4, ip6 string }{
		{"8.8.8.8", "fd00::1"}, {"8.8.8.8", "3fff::1"}, {"8.8.8.8", "2606:4700:abcd::1"}, {"43.142.18.248", "2606:4700:4700::1111"},
		{"192.0.2.1", ""}, {"169.254.169.254", ""}, {"127.0.0.1", ""}, {"", "::ffff:8.8.8.8"}, {"", "8.8.8.8"}, {"", ""},
	} {
		if _, err := gatewayDNS(context.Background(), relayTestDNS(c.ip4, c.ip6), policy, relayFixtureHopsHost); err != errModelEgressGateway {
			t.Errorf("accepted fixture DNS %v", c)
		}
	}
	for _, c := range []struct{ empty, noData, partial bool }{{true, false, false}, {false, false, true}, {false, true, false}} {
		calls := 0
		_, err := gatewayDNS(context.Background(), func(ctx context.Context, family, name string) ([]netip.Addr, bool, error) {
			calls++
			if family == "ip4" {
				return relayTestDNS("8.8.8.8", "")(ctx, family, name)
			}
			var ips []netip.Addr
			if !c.empty {
				ips = []netip.Addr{netip.MustParseAddr("2606:4700:4700::1111")}
			}
			var err error
			if c.partial {
				err = &net.DNSError{IsTemporary: true}
			}
			return ips, c.noData, err
		}, policy, relayFixtureHopsHost)
		if err != errModelEgressGateway || calls != 2 {
			t.Errorf("accepted incomplete DNS case %v", c)
		}
	}
}

func TestModelEgressGatewayTLSAndDNSFailClosed(t *testing.T) {
	for _, test := range []string{"wrong-client-pin", "wrong-server-pin", "wrong-client-EKU", "wrong-server-SAN", "untrusted-server-root", "untrusted-client-root", "different-IP", "mixed-private-answer"} {
		t.Run(test, func(t *testing.T) {
			clientTrust, serverTrust, unrestricted := relayTestTrust(t)
			name := relayFixtureName
			srvDNS, cliDNS := relayTestDNS("8.8.8.8", ""), relayTestDNS("8.8.8.8", "")
			switch test {
			case "wrong-client-pin":
				serverTrust.PeerLeafSHA256[0] ^= 1
			case "wrong-server-pin":
				clientTrust.PeerLeafSHA256[0] ^= 1
			case "wrong-client-EKU":
				clientTrust.Local = unrestricted
				serverTrust.PeerLeafSHA256 = sha256.Sum256(unrestricted.Certificate[0])
			case "wrong-server-SAN":
				name = "other.example.net"
			case "untrusted-server-root":
				clientTrust.PeerRoots = x509.NewCertPool()
			case "untrusted-client-root":
				serverTrust.PeerRoots = x509.NewCertPool()
			case "different-IP":
				cliDNS = relayTestDNS("8.8.4.4", "")
			case "mixed-private-answer":
				srvDNS = relayTestDNS("8.8.8.8", "fe80::1")
			}
			policy := relayTestPolicy(t)
			var calls, lookups atomic.Int32
			r, err := newModelEgressGateway(policy, serverTrust, func(ctx context.Context, family, name string) ([]netip.Addr, bool, error) {
				lookups.Add(1)
				return srvDNS(ctx, family, name)
			}, func(context.Context, string, string) (net.Conn, error) {
				calls.Add(1)
				return nil, errModelEgressGateway
			})
			if err != nil {
				t.Fatal(err)
			}
			c, err := NewModelEgressGatewayClient(policy, relayTestListen(t, r).String(), name, clientTrust, cliDNS)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Check(context.Background(), Endpoint{Preset: "hops", BaseURL: relayFixtureHopsBase, APIKey: fixtureKey}); err == nil || calls.Load() != 0 {
				t.Fatalf("invalid trust or DNS did not fail closed: %v, dials %d", err, calls.Load())
			}
			if test != "different-IP" && test != "mixed-private-answer" && lookups.Load() != 0 {
				t.Fatal("relay resolved vendor before peer authentication")
			}
		})
	}
}

func TestModelEgressGatewayRejectsBadPreludeAndNestedHello(t *testing.T) {
	for _, mode := range []string{"magic", "empty-ID", "oversized-ID", "unknown-ID", "disabled-ID", "noncanonical-ID", "ack", "no-ack", "wrong-SNI", "missing-SNI", "wrong-ALPN", "missing-ALPN", "oversized", "truncated"} {
		t.Run(mode, func(t *testing.T) {
			clientTrust, serverTrust, _ := relayTestTrust(t)
			var calls, lookups atomic.Int32
			r, err := newModelEgressGateway(relayTestPolicy(t), serverTrust, func(ctx context.Context, family, name string) ([]netip.Addr, bool, error) {
				lookups.Add(1)
				return relayTestDNS("8.8.8.8", "")(ctx, family, name)
			}, func(context.Context, string, string) (net.Conn, error) {
				calls.Add(1)
				return nil, errModelEgressGateway
			})
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := relayTLS(clientTrust, relayFixtureName, false)
			if err != nil {
				t.Fatal(err)
			}
			// net.Pipe only, with short cancellation for the idle or truncated peer.
			raw, server := net.Pipe()
			defer raw.Close()
			timeout := time.Second
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			done := make(chan struct{})
			go func() { r.handle(ctx, server); close(done) }()
			_ = raw.SetDeadline(time.Now().Add(2 * timeout))
			outer := tls.Client(raw, cfg)
			if err := outer.HandshakeContext(ctx); err != nil {
				t.Fatal(err)
			}
			prelude := gatewayPrelude("hops")
			rejectPrelude := true
			switch mode {
			case "magic":
				prelude[0] = 0
			case "empty-ID":
				prelude = gatewayPrelude("")
			case "oversized-ID":
				prelude = gatewayPrelude("openai-compatible")
			case "unknown-ID":
				prelude = gatewayPrelude("unknown")
			case "disabled-ID":
				prelude = gatewayPrelude("deepseek")
			case "noncanonical-ID":
				prelude = gatewayPrelude("Hops")
			default:
				rejectPrelude = false
			}
			if !relayWrite(outer, prelude) {
				t.Fatal("fixture magic write")
			}
			if !rejectPrelude {
				var wire [17]byte
				if _, err := io.ReadFull(outer, wire[:]); err != nil {
					t.Fatal(err)
				}
			}
			if !rejectPrelude && mode != "no-ack" {
				ack := gatewayACK
				if mode == "ack" {
					ack = 2
				}
				if !relayWrite(outer, []byte{ack}) {
					t.Fatal("fixture ACK write")
				}
			}
			switch mode {
			case "magic", "empty-ID", "oversized-ID", "unknown-ID", "disabled-ID", "noncanonical-ID", "ack", "no-ack":
			case "oversized":
				// Valid TLS record headers wrapping an incomplete oversized hello.
				var records []byte
				for i := 0; i < 3; i++ {
					records = append(records, 22, 3, 3, 0x40, 0)
					payload := make([]byte, 1<<14)
					if i == 0 {
						copy(payload, []byte{1, 0, 0xff, 0xff})
					}
					records = append(records, payload...)
				}
				_, _ = outer.Write(records)
			case "truncated":
				_, _ = outer.Write([]byte{22, 3, 3, 0, 40, 1})
			default:
				// Inner trust and authorization never run: no server socket opens.
				nested := &tls.Config{ServerName: relayFixtureHopsHost, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12}
				switch mode {
				case "wrong-SNI":
					nested.ServerName = "other.example.net"
				case "missing-SNI":
					nested.ServerName = "127.0.0.1"
				case "wrong-ALPN":
					nested.NextProtos = []string{"h2", "http/1.1"}
				case "missing-ALPN":
					nested.NextProtos = nil
				}
				if err := tls.Client(outer, nested).HandshakeContext(ctx); err == nil {
					t.Fatal("invalid nested TLS completed")
				}
			}
			var b [1]byte
			if n, err := outer.Read(b[:]); n != 0 || err == nil {
				t.Fatal("unexpected relay or inner TLS bytes")
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("rejected tunnel leaked handler")
			}
			if calls.Load() != 0 {
				t.Fatalf("invalid input made %d upstream dials", calls.Load())
			}
			if rejectPrelude && lookups.Load() != 0 {
				t.Fatal("invalid preset or prelude reached relay DNS")
			}
		})
	}
}

func TestModelEgressGatewayDeploymentProfiles(t *testing.T) {
	for _, tc := range []struct {
		presets, profile string
		allowed          bool
	}{
		{"hops", "", true},
		{"openai", "", false},
		{"hops,openai,gemini", "", false},
		{"openai", officialTextRelayProfile, true},
		{"hops,openai,gemini", officialTextRelayProfile, true},
		{"hops,deepseek", officialTextRelayProfile, false},
		{"hops,k1kn", officialTextRelayProfile, false},
		{"hops", "unknown", false},
	} {
		policy, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, tc.presets, "43.142.18.248/32")
		if err != nil {
			t.Fatal(err)
		}
		if got := configuredRelayPolicy(policy, tc.profile); got != tc.allowed {
			t.Errorf("deployment profile %q for %q: got %v", tc.profile, tc.presets, got)
		}
	}
}

func TestModelEgressGatewayConfigEnablesKnownPresetsOnly(t *testing.T) {
	for _, preset := range []struct{ id, host, path string }{
		{"k1kn", "api.k1kn.com", "/openai/v1/models"},
		{"deepseek", "api.deepseek.com", "/models"},
		{"openai", "api.openai.com", "/v1/models"},
		{"gemini", "generativelanguage.googleapis.com", "/v1beta/models"},
	} {
		t.Run(preset.id, func(t *testing.T) {
			clientTrust, serverTrust, _ := relayTestTrust(t)
			ca, key, roots := relayTestCA(t)
			cert := relayTestLeaf(t, ca, key, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, preset.host)
			var appRequests atomic.Int32
			vendor := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				appRequests.Add(1)
				if req.TLS == nil || req.TLS.ServerName != preset.host || req.Host != preset.host || req.URL.RequestURI() != preset.path {
					t.Error("wrong built-in vendor target")
				}
				w.Header().Set("Content-Type", "application/json")
				if preset.id == "gemini" {
					if req.Header.Get("x-goog-api-key") != fixtureKey || req.Header.Get("Authorization") != "" {
						t.Error("Gemini credentials did not use the native header")
					}
					fmt.Fprint(w, `{"models":[{"name":"models/gemini-2.5-fixture","supportedGenerationMethods":["generateContent"]}]}`)
				} else {
					fmt.Fprint(w, `{"data":[{"id":"fixture-model"}]}`)
				}
			}))
			vendor.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			vendor.StartTLS()
			t.Cleanup(vendor.Close)
			onlyHops := relayTestPolicy(t)
			enabled, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, "hops,"+preset.id, "43.142.18.248/32")
			if err != nil {
				t.Fatal(err)
			}
			var clientDNS, serverDNS, upstream, outerDials atomic.Int32
			lookup := func(counter *atomic.Int32) RelayLookup {
				return func(ctx context.Context, family, fqdn string) ([]netip.Addr, bool, error) {
					counter.Add(1)
					if fqdn != preset.host+"." {
						t.Error("gateway used the wrong fixed FQDN")
						return nil, false, errModelEgressGateway
					}
					return relayTestDNS("8.8.8.8", "")(ctx, family, relayFixtureHopsHost+".")
				}
			}
			for _, scenario := range []struct {
				name                                 string
				core, relay                          *EgressPolicy
				cliLookups, srvLookups, outer, dials int32
			}{
				{"Core denies first", onlyHops, enabled, 0, 0, 0, 0},
				{"relay denies before DNS", enabled, onlyHops, 2, 0, 1, 0},
				{"both explicitly enable", enabled, enabled, 2, 2, 1, 1},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					clientDNS.Store(0)
					serverDNS.Store(0)
					upstream.Store(0)
					outerDials.Store(0)
					r, err := newModelEgressGateway(scenario.relay, serverTrust, lookup(&serverDNS), func(ctx context.Context, network, address string) (net.Conn, error) {
						upstream.Add(1)
						if network != "tcp" || address != "8.8.8.8:443" {
							t.Error("wrong numeric upstream")
							return nil, errModelEgressGateway
						}
						return (&net.Dialer{}).DialContext(ctx, "tcp4", vendor.Listener.Addr().String())
					})
					if err != nil {
						t.Fatal(err)
					}
					addr := relayTestListen(t, r)
					client, err := newModelEgressGatewayClient(scenario.core, addr, relayFixtureName, clientTrust, lookup(&clientDNS), func(ctx context.Context, network, address string) (net.Conn, error) {
						outerDials.Add(1)
						if network != "tcp" || address != addr.String() {
							t.Error("outer dial escaped loopback")
							return nil, errModelEgressGateway
						}
						return (&net.Dialer{}).DialContext(ctx, network, address)
					})
					if err != nil {
						t.Fatal(err)
					}
					for _, cfg := range []Endpoint{
						{Preset: "openai-compatible", BaseURL: fixedPresetBase(preset.id), APIKey: fixtureKey},
						{Preset: "unlisted", BaseURL: fixedPresetBase(preset.id), APIKey: fixtureKey},
						{Preset: preset.id, BaseURL: "https://other.example.net/v1", APIKey: fixtureKey},
					} {
						_, err := client.Check(context.Background(), cfg)
						requireCode(t, err, "provider_origin_unapproved")
					}
					if c := client.clients[preset.id]; c != nil {
						c.roots = roots
					}
					out, err := client.Check(context.Background(), Endpoint{Preset: preset.id, BaseURL: fixedPresetBase(preset.id), APIKey: fixtureKey})
					if scenario.dials == 1 {
						if err != nil || len(out.Models) != 1 || appRequests.Load() != 1 {
							t.Fatalf("known config-only preset denied: %v %v", out, err)
						}
					} else if err == nil || appRequests.Load() != 0 {
						t.Fatal("policy drift opened egress")
					}
					if clientDNS.Load() != scenario.cliLookups || serverDNS.Load() != scenario.srvLookups || outerDials.Load() != scenario.outer || upstream.Load() != scenario.dials {
						t.Fatalf("unexpected lookups/dials: %d, %d, %d, %d", clientDNS.Load(), serverDNS.Load(), outerDials.Load(), upstream.Load())
					}
				})
			}
		})
	}
}

func TestModelEgressGatewayGlobalDispatchLimitAcrossPresets(t *testing.T) {
	trust, _, _ := relayTestTrust(t)
	p, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, "hops,k1kn,deepseek,openai", "43.142.18.248/32")
	if err != nil {
		t.Fatal(err)
	}
	g, err := NewModelEgressGatewayClient(p, "127.0.0.1:1", relayFixtureName, trust, relayTestDNS("8.8.8.8", ""))
	if err != nil {
		t.Fatal(err)
	}
	// Test the aggregate admission gate shared by all three public methods;
	// deliberately keep admitted calls in progress, with no socket or DNS I/O.
	var held int
	defer func() {
		for range held {
			g.limiter.done()
		}
	}()
	for _, id := range []string{"hops", "k1kn", "deepseek", "openai", "hops", "deepseek", "openai", "k1kn"} {
		if _, err := g.client(Endpoint{Preset: id, BaseURL: fixedPresetBase(id)}); err != nil {
			t.Fatal(err)
		}
		held++
	}
	cfg := Endpoint{Preset: "openai", BaseURL: fixedPresetBase("openai"), APIKey: fixtureKey}
	_, err = g.Check(context.Background(), cfg)
	requireCode(t, err, "provider_busy")
	err = g.CheckModel(context.Background(), cfg, "fixture")
	requireCode(t, err, "provider_busy")
	_, err = g.Chat(context.Background(), cfg, ChatRequest{})
	requireCode(t, err, "provider_busy")
}

func TestModelEgressGatewayCancellationDuringOuterReply(t *testing.T) {
	ct, st, _ := relayTestTrust(t)
	serverCfg, err := relayTLS(st, "", true)
	if err != nil {
		t.Fatal(err)
	}
	coreCfg, err := relayTLS(ct, relayFixtureName, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, peer := net.Pipe()
	defer raw.Close()
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	work := make(chan struct{}, gatewaySlots)
	var dials atomic.Int32
	dial := gatewayDial(func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return raw, nil
	}, netip.MustParseAddrPort("127.0.0.1:1"), coreCfg, relayTestPolicy(t), "hops", work)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	returned := make(chan error, 1)
	go func() { _, err := dial(ctx, "tcp", "8.8.8.8:443"); returned <- err }()
	outer := tls.Server(peer, serverCfg)
	expected := gatewayPrelude("hops")
	got := make([]byte, len(expected))
	if _, err := io.ReadFull(outer, got); err != nil || !bytes.Equal(got, expected) {
		t.Fatalf("fixture prelude: %v", err)
	}
	if len(work) != 1 {
		t.Fatal("actual outer admission slot not reserved")
	}
	// Leave server response deliberately pending; no peer close or short I/O
	// deadline should be necessary for the Core socket to unblock on cancel.
	cancel()
	select {
	case err := <-returned:
		if err != errModelEgressGateway || len(work) != 0 || dials.Load() != 1 {
			t.Fatalf("canceled admission leaked work or retried: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation waited for the admission socket deadline")
	}
	var b [1]byte
	if n, err := outer.Read(b[:]); n != 0 || err == nil {
		t.Fatal("canceled socket retained")
	}
}

func TestModelEgressGatewayActualDNSLimitAcrossPresets(t *testing.T) {
	trust, _, _ := relayTestTrust(t)
	p, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, "hops,k1kn,deepseek,openai", "43.142.18.248/32")
	if err != nil {
		t.Fatal(err)
	}
	dnsStarted := make(chan struct{}, gatewaySlots+1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var running sync.WaitGroup
	defer func() { cancel(); running.Wait() }()
	g, err := NewModelEgressGatewayClient(p, "127.0.0.1:1", relayFixtureName, trust, func(ctx context.Context, family, name string) ([]netip.Addr, bool, error) {
		dnsStarted <- struct{}{}
		<-ctx.Done()
		return nil, false, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"hops", "k1kn", "deepseek", "openai", "hops", "deepseek", "openai", "k1kn"} {
		host, _ := relayPreset(p, id)
		running.Add(1)
		go func() {
			defer running.Done()
			_, _ = g.clients[id].lookup(ctx, "ip", host+".")
		}()
	}
	deadline := time.After(time.Second)
	for range gatewaySlots {
		select {
		case <-dnsStarted:
		case <-deadline:
			t.Fatal("DNS fixture did not fill all shared slots")
		}
	}
	trialCtx, stop := context.WithTimeout(context.Background(), time.Millisecond*200)
	defer stop()
	_, err = g.clients["openai"].lookup(trialCtx, "ip", "api.openai.com.")
	if err != errModelEgressGateway || len(dnsStarted) != 0 {
		t.Fatal("over-limit lookup reached resolver")
	}
}

func TestModelEgressGatewayRelayLimitsPreAuthSockets(t *testing.T) {
	_, trust, _ := relayTestTrust(t)
	var lookups, dials atomic.Int32
	r, err := newModelEgressGateway(relayTestPolicy(t), trust, func(context.Context, string, string) ([]netip.Addr, bool, error) {
		lookups.Add(1)
		return nil, false, errModelEgressGateway
	}, func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errModelEgressGateway
	})
	if err != nil {
		t.Fatal(err)
	}
	a := relayTestListen(t, r)
	for range gatewaySlots {
		peer, err := net.DialTimeout("tcp4", a.String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
	}
	overflow, err := net.DialTimeout("tcp4", a.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer overflow.Close()
	_ = overflow.SetDeadline(time.Now().Add(time.Second))
	var b [1]byte
	n, err := overflow.Read(b[:])
	var ne net.Error
	if n != 0 || err == nil || (errors.As(err, &ne) && ne.Timeout()) || len(r.slots) != gatewaySlots || lookups.Load() != 0 || dials.Load() != 0 {
		t.Fatalf("pre-auth connection bound not enforced: %d, %v, %d slots", n, err, len(r.slots))
	}
}

func relayTestHello(t *testing.T, ctx context.Context) []byte {
	t.Helper()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	deadline, _ := ctx.Deadline()
	_ = b.SetDeadline(deadline)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = tls.Client(a, &tls.Config{ServerName: relayFixtureHopsHost, NextProtos: []string{"http/1.1"}}).HandshakeContext(ctx)
	}()
	defer func() { _ = b.Close(); <-done }()
	header := make([]byte, 5)
	if _, err := io.ReadFull(b, header); err != nil || header[0] != 22 {
		t.Fatalf("missing fixture greeting: %v", err)
	}
	payload := make([]byte, int(header[3])<<8|int(header[4]))
	if _, err := io.ReadFull(b, payload); err != nil {
		t.Fatal(err)
	}
	return append(header, payload...)
}

func TestModelEgressGatewayBoundsBytesIndependently(t *testing.T) {
	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			ct, st, _ := relayTestTrust(t)
			policy := relayTestPolicy(t)
			upstream, endpoint := net.Pipe()
			defer upstream.Close()
			defer endpoint.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			hello := relayTestHello(t, ctx)
			deadline, _ := ctx.Deadline()
			_ = endpoint.SetDeadline(deadline)
			var dials atomic.Int32
			r, err := newModelEgressGateway(policy, st, relayTestDNS("8.8.8.8", ""), func(_ context.Context, network, address string) (net.Conn, error) {
				if dials.Add(1) != 1 || network != "tcp" || address != "8.8.8.8:443" {
					return nil, errModelEgressGateway
				}
				return upstream, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			client, wire := net.Pipe()
			defer client.Close()
			defer wire.Close()
			done := make(chan struct{})
			go func() { r.handle(ctx, wire); close(done) }()
			cfg, err := relayTLS(ct, relayFixtureName, false)
			if err != nil {
				t.Fatal(err)
			}
			admitted, err := gatewayDial(func(context.Context, string, string) (net.Conn, error) { return client, nil }, netip.MustParseAddrPort("127.0.0.1:1"), cfg, policy, "hops", make(chan struct{}, gatewaySlots))(ctx, "tcp", "8.8.8.8:443")
			if err != nil {
				t.Fatal(err)
			}
			defer admitted.Close()
			_ = admitted.SetDeadline(deadline)
			if !relayWrite(admitted, hello) {
				t.Fatal("fixture greeting write failed")
			}
			gotHello := make([]byte, len(hello))
			if _, err := io.ReadFull(endpoint, gotHello); err != nil || !bytes.Equal(gotHello, hello) {
				t.Fatalf("greeting replay differed: %v", err)
			}
			var sender, receiver net.Conn = admitted, endpoint
			want := int64(gatewayStreamBytes - len(hello))
			if direction == "download" {
				sender, receiver, want = endpoint, admitted, gatewayStreamBytes
			}
			wrote := make(chan struct{})
			go func() { _, _ = sender.Write(bytes.Repeat([]byte{0x81}, gatewayStreamBytes+1024)); close(wrote) }()
			observed, _ := io.Copy(io.Discard, receiver)
			if observed != want {
				t.Fatalf("%s delivered %d bytes, want %d", direction, observed, want)
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("relay session remained open at byte cap")
			}
			select {
			case <-wrote:
			case <-ctx.Done():
				t.Fatal("relay peer remained open at byte cap")
			}
			if dials.Load() != 1 {
				t.Fatalf("stream cap allowed retries: %d", dials.Load())
			}
		})
	}
}
