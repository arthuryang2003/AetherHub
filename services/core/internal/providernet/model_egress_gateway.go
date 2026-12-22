package providernet

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"sync"
	"time"
)

const (
	gatewayALPN        = "aetherhub-model-gateway/1"
	gatewayMagic       = "AMG1"
	gatewayMaxPresetID = 8
	gatewayACK         = byte(1)
	gatewayAdmission   = 5 * time.Second
	gatewayLifetime    = 25 * time.Second
	gatewaySlots       = 8
	gatewayHelloBytes  = 32 << 10
	gatewayStreamBytes = 2 << 20 // per direction; includes the nested ClientHello
)

var errModelEgressGateway = errors.New("model egress gateway rejected or unavailable")

// RelayLookup is a trusted operator-supplied, context-aware DNS input. Calls
// are separately made with ip4/A and ip6/AAAA for an exact approved FQDN.
// noData means a verified successful no-address result, never NXDOMAIN,
// timeout, SERVFAIL, truncation, or a resolver's generic 'not found'. An error,
// or an ambiguous empty answer, fails closed. Core and relay need independent
// trusted resolution. No live resolver, discovery, or fallback is supplied.
// Implementations must be safe to call concurrently and honor cancellation.
type RelayLookup func(ctx context.Context, family, fqdn string) (addresses []netip.Addr, noData bool, err error)

// RelayTrust defines one outer TLS peer, both by ordinary PKI and exact leaf
// certificate SHA-256 in DER form. Configure separate outer and vendor trust.
// Local credentials are immutable after being passed to these constructors.
type RelayTrust struct {
	Local          tls.Certificate
	PeerRoots      *x509.CertPool
	PeerLeafSHA256 [sha256.Size]byte
}

func relayTLS(trust RelayTrust, name string, server bool) (*tls.Config, error) {
	if len(trust.Local.Certificate) == 0 || trust.Local.PrivateKey == nil || trust.PeerRoots == nil || trust.PeerLeafSHA256 == ([sha256.Size]byte{}) || (!server && !publicHostname(name)) {
		return nil, errModelEgressGateway
	}
	role := x509.ExtKeyUsageServerAuth
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{trust.Local}, NextProtos: []string{gatewayALPN},
		SessionTicketsDisabled: true,
	}
	if server {
		role = x509.ExtKeyUsageClientAuth
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = trust.PeerRoots.Clone()
	} else {
		cfg.RootCAs = trust.PeerRoots.Clone()
		cfg.ServerName = name
	}
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if !cs.DidResume && cs.NegotiatedProtocol == gatewayALPN && len(cs.VerifiedChains) > 0 && len(cs.PeerCertificates) > 0 {
			leaf := cs.PeerCertificates[0]
			if sha256.Sum256(leaf.Raw) == trust.PeerLeafSHA256 {
				for _, eku := range leaf.ExtKeyUsage {
					if eku == role {
						return nil
					}
				}
			}
		}
		return errModelEgressGateway
	}
	return cfg, nil
}

func relayPreset(policy *EgressPolicy, id string) (host string, ok bool) {
	base := fixedPresetBase(id)
	if len(id) == 0 || len(id) > gatewayMaxPresetID || !policy.AllowsEndpoint(id, base) {
		return "", false
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host != u.Hostname() || !publicHostname(u.Hostname()) {
		return "", false
	}
	return u.Hostname(), true
}

func validRelayPolicy(policy *EgressPolicy) bool {
	if policy == nil || len(policy.origins) == 0 || len(policy.origins) > 4 || len(policy.denied) == 0 {
		return false
	}
	for id := range policy.origins {
		if _, ok := relayPreset(policy, id); !ok {
			return false
		}
	}
	return true
}

func gatewayDNS(ctx context.Context, lookup RelayLookup, policy *EgressPolicy, host string) ([]netip.Addr, error) {
	var selected netip.Addr
	total := 0
	for _, family := range [...]string{"ip4", "ip6"} {
		if ctx.Err() != nil {
			return nil, errModelEgressGateway
		}
		ips, noData, err := lookup(ctx, family, host+".")
		if err != nil || (len(ips) == 0) != noData || len(ips) > 32-total {
			return nil, errModelEgressGateway
		}
		total += len(ips)
		for _, ip := range ips {
			if !publicAddress(ip) || policy.blocksAddress(ip) || (family == "ip4") != ip.Is4() {
				return nil, errModelEgressGateway
			}
			// Prefer IPv4, then numeric order: identical answer sets do not fail
			// merely because the independent resolvers ordered them differently.
			if !selected.IsValid() || (ip.Is4() == selected.Is4() && ip.Compare(selected) < 0) {
				selected = ip
			}
		}
	}
	if ctx.Err() != nil || !selected.IsValid() {
		return nil, errModelEgressGateway
	}
	return []netip.Addr{selected}, nil
}

// ModelEgressGatewayClient dispatches approved preset calls to isolated
// instances of the existing strict vendor client. The aggregate limiter covers
// all presets as well as each existing client's unchanged per-preset limiter.
// A separate shared gate bounds actual concurrent DNS and sockets even if
// net/http is still unwinding a canceled request. It has no direct fallback.
type ModelEgressGatewayClient struct {
	clients map[string]*Client
	limiter Client
}

func (g *ModelEgressGatewayClient) client(cfg Endpoint) (*Client, error) {
	if g == nil || g.clients == nil {
		return nil, errCode("provider_unavailable")
	}
	c := g.clients[cfg.Preset]
	if c == nil || !c.policy.AllowsEndpoint(cfg.Preset, cfg.BaseURL) {
		return nil, errCode("provider_origin_unapproved")
	}
	if !g.limiter.begin(time.Now()) {
		return nil, errCode("provider_busy")
	}
	return c, nil
}

func (g *ModelEgressGatewayClient) Check(ctx context.Context, cfg Endpoint) (Connection, error) {
	c, err := g.client(cfg)
	if err != nil {
		return Connection{}, err
	}
	defer g.limiter.done()
	return c.Check(ctx, cfg)
}

func (g *ModelEgressGatewayClient) CheckModel(ctx context.Context, cfg Endpoint, model string) error {
	c, err := g.client(cfg)
	if err != nil {
		return err
	}
	defer g.limiter.done()
	return c.CheckModel(ctx, cfg, model)
}

func (g *ModelEgressGatewayClient) Chat(ctx context.Context, cfg Endpoint, in ChatRequest) (ChatResponse, error) {
	c, err := g.client(cfg)
	if err != nil {
		return ChatResponse{}, err
	}
	defer g.limiter.done()
	return c.Chat(ctx, cfg, in)
}

// NewModelEgressGatewayClient opts in to a pinned numeric relay IP:port with
// operator-provided trust and policy, never model request configuration.
// Vendor TLS and fixed HTTP path enforcement remain in Client.transport. This
// constructor is deliberately not wired into Core or deployment defaults.
func NewModelEgressGatewayClient(policy *EgressPolicy, relayAddress, relayName string, trust RelayTrust, lookup RelayLookup) (*ModelEgressGatewayClient, error) {
	addr, err := netip.ParseAddrPort(relayAddress)
	if err != nil || addr.String() != relayAddress || addr.Addr().Is4In6() || addr.Addr().Zone() != "" || addr.Port() == 0 || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() {
		return nil, errModelEgressGateway
	}
	dialer := &net.Dialer{Timeout: gatewayAdmission}
	return newModelEgressGatewayClient(policy, addr, relayName, trust, lookup, dialer.DialContext)
}

func newModelEgressGatewayClient(policy *EgressPolicy, addr netip.AddrPort, name string, trust RelayTrust, lookup RelayLookup, outerDial dialFunc) (*ModelEgressGatewayClient, error) {
	if !validRelayPolicy(policy) || lookup == nil || outerDial == nil {
		return nil, errModelEgressGateway
	}
	cfg, err := relayTLS(trust, name, false)
	if err != nil {
		return nil, err
	}
	g := &ModelEgressGatewayClient{clients: make(map[string]*Client, len(policy.origins))}
	work := make(chan struct{}, gatewaySlots)
	for id, base := range policy.origins {
		host, _ := relayPreset(policy, id) // validated above
		perPreset := &EgressPolicy{origins: map[string]string{id: base}, denied: policy.denied}
		g.clients[id] = &Client{policy: perPreset, lookup: func(ctx context.Context, network, fqdn string) ([]netip.Addr, error) {
			if network != "ip" || fqdn != host+"." || ctx.Err() != nil || !claimGatewaySlot(work) {
				return nil, errModelEgressGateway
			}
			defer func() { <-work }()
			ctx, cancel := context.WithTimeout(ctx, gatewayAdmission)
			defer cancel()
			return gatewayDNS(ctx, lookup, policy, host)
		}, dial: gatewayDial(outerDial, addr, cfg, policy, id, work)}
	}
	return g, nil
}

func gatewayPrelude(id string) []byte {
	return append(append([]byte(gatewayMagic), byte(len(id))), id...)
}

func claimGatewaySlot(slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		return false
	}
}

// gatewayConn owns one actual Core work slot until socket close. An independent
// absolute timer also releases an abandoned conn, not the request limiter.
type gatewayConn struct {
	net.Conn
	raw    net.Conn
	slots  chan struct{}
	cancel context.CancelFunc
	once   sync.Once
}

func (c *gatewayConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.raw.Close()
		c.cancel()
		<-c.slots
	})
	return err
}

func gatewayDial(outerDial dialFunc, addr netip.AddrPort, cfg *tls.Config, policy *EgressPolicy, id string, work chan struct{}) dialFunc {
	return func(ctx context.Context, network, destination string) (net.Conn, error) {
		target, err := netip.ParseAddrPort(destination)
		if err != nil || network != "tcp" || target.Port() != 443 || !publicAddress(target.Addr()) || policy.blocksAddress(target.Addr()) || ctx.Err() != nil || !claimGatewaySlot(work) {
			return nil, errModelEgressGateway
		}
		transferred := false
		defer func() {
			if !transferred {
				<-work
			}
		}()
		expires := time.Now().Add(gatewayLifetime)
		ctx, cancel := context.WithTimeout(ctx, gatewayAdmission)
		defer cancel()
		raw, err := outerDial(ctx, "tcp", addr.String())
		if err != nil {
			return nil, errModelEgressGateway
		}
		defer func() {
			if !transferred {
				_ = raw.Close()
			}
		}()
		stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
		defer stop()
		deadline, _ := ctx.Deadline()
		if raw.SetDeadline(deadline) != nil {
			return nil, errModelEgressGateway
		}
		outer := tls.Client(raw, cfg)
		if outer.HandshakeContext(ctx) != nil || !relayWrite(outer, gatewayPrelude(id)) {
			return nil, errModelEgressGateway
		}
		var response [17]byte
		if _, err := io.ReadFull(outer, response[:]); err != nil || response != relayIP(target.Addr()) || ctx.Err() != nil || !relayWrite(outer, []byte{gatewayACK}) || raw.SetDeadline(expires) != nil || !stop() || ctx.Err() != nil {
			return nil, errModelEgressGateway
		}
		lifetime, closeLifetime := context.WithDeadline(context.Background(), expires)
		conn := &gatewayConn{Conn: outer, raw: raw, cancel: closeLifetime, slots: work}
		transferred = true
		context.AfterFunc(lifetime, func() { _ = conn.Close() })
		return conn, nil
	}
}

func relayIP(ip netip.Addr) [17]byte {
	// Explicit family with a canonical 16-byte address (mapped encoding for v4).
	var wire [17]byte
	wire[0] = 6
	if ip.Is4() {
		wire[0] = 4
	}
	value := ip.As16()
	copy(wire[1:], value[:])
	return wire
}

func relayWrite(w io.Writer, data []byte) bool {
	n, err := w.Write(data)
	return err == nil && n == len(data)
}

// ModelEgressGateway owns accepted sockets, not listener construction or network rules.
// Its bounds are per instance; use one per isolated service.
type ModelEgressGateway struct {
	policy   *EgressPolicy
	lookup   RelayLookup
	upstream dialFunc
	tls      *tls.Config
	slots    chan struct{}
}

func NewModelEgressGateway(policy *EgressPolicy, trust RelayTrust, lookup RelayLookup) (*ModelEgressGateway, error) {
	dialer := &net.Dialer{Timeout: gatewayAdmission}
	return newModelEgressGateway(policy, trust, lookup, dialer.DialContext)
}

func newModelEgressGateway(policy *EgressPolicy, trust RelayTrust, lookup RelayLookup, upstream dialFunc) (*ModelEgressGateway, error) {
	if !validRelayPolicy(policy) || lookup == nil || upstream == nil {
		return nil, errModelEgressGateway
	}
	cfg, err := relayTLS(trust, "", true)
	if err != nil {
		return nil, err
	}
	return &ModelEgressGateway{policy: policy, lookup: lookup, upstream: upstream, tls: cfg, slots: make(chan struct{}, gatewaySlots)}, nil
}

// Serve takes ownership of the supplied TCP listener. Cancellation closes
// listener and accepted sockets; saturated connections close before handshake.
func (r *ModelEgressGateway) Serve(ctx context.Context, listener net.Listener) error {
	if r == nil || r.tls == nil || listener == nil {
		return errModelEgressGateway
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	var active sync.WaitGroup
	defer func() {
		cancel()
		stop()
		_ = listener.Close()
		active.Wait()
	}()
	for {
		raw, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errModelEgressGateway
		}
		if claimGatewaySlot(r.slots) {
			active.Add(1)
			go func(raw net.Conn) {
				defer active.Done()
				defer func() { <-r.slots }()
				r.handle(ctx, raw)
			}(raw)
		} else {
			_ = raw.Close()
		}
	}
}

func (r *ModelEgressGateway) handle(ctx context.Context, raw net.Conn) {
	defer raw.Close()
	ctx, finish := context.WithTimeout(ctx, gatewayLifetime)
	defer finish()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	admit, cancel := context.WithTimeout(ctx, gatewayAdmission)
	defer cancel()
	deadline, _ := admit.Deadline()
	if raw.SetDeadline(deadline) != nil {
		return
	}
	outer := tls.Server(raw, r.tls)
	var header [len(gatewayMagic) + 1]byte
	if outer.HandshakeContext(admit) != nil {
		return
	}
	if _, err := io.ReadFull(outer, header[:]); err != nil || string(header[:len(gatewayMagic)]) != gatewayMagic {
		return
	}
	size := header[len(gatewayMagic)]
	if size == 0 || size > gatewayMaxPresetID {
		return
	}
	var id [gatewayMaxPresetID]byte
	if _, err := io.ReadFull(outer, id[:size]); err != nil {
		return
	}
	host, ok := relayPreset(r.policy, string(id[:size]))
	if !ok {
		return
	}
	ips, err := gatewayDNS(admit, r.lookup, r.policy, host)
	if err != nil {
		return
	}
	wire := relayIP(ips[0])
	var ack [1]byte
	if !relayWrite(outer, wire[:]) {
		return
	}
	if _, err := io.ReadFull(outer, ack[:]); err != nil || ack[0] != gatewayACK {
		return
	}
	hello := readGatewayClientHello(admit, outer, host)
	if len(hello) == 0 || admit.Err() != nil {
		return
	}
	// One pinned numeric dial, with no address/host/port from the peer.
	up, err := r.upstream(admit, "tcp", net.JoinHostPort(ips[0].String(), "443"))
	cancel()
	if err != nil {
		return
	}
	defer up.Close()
	stopUp := context.AfterFunc(ctx, func() { _ = up.Close() })
	defer stopUp()
	deadline, _ = ctx.Deadline()
	if raw.SetDeadline(deadline) != nil || up.SetDeadline(deadline) != nil || !relayWrite(up, hello) {
		return
	}
	// No half-close or additional tunnel requests: first EOF/error/limit closes
	// both directions. Close the raw transport to unblock both TLS operations.
	done := make(chan struct{})
	go func() {
		_, _ = io.CopyN(up, outer, gatewayStreamBytes-int64(len(hello)))
		_ = raw.Close()
		_ = up.Close()
		close(done)
	}()
	_, _ = io.CopyN(outer, up, gatewayStreamBytes)
	_ = raw.Close()
	_ = up.Close()
	<-done
}

var errStopNestedHello = errors.New("nested hello parsed; do not negotiate")

type relayHelloRecorder struct {
	net.Conn
	data []byte
}

func (r *relayHelloRecorder) Read(p []byte) (int, error) {
	left := gatewayHelloBytes - len(r.data)
	if left <= 0 {
		return 0, errModelEgressGateway
	}
	n, err := r.Conn.Read(p[:min(len(p), left)])
	r.data = append(r.data, p[:n]...)
	return n, err
}

func (*relayHelloRecorder) Write([]byte) (int, error) { return 0, errModelEgressGateway }
func (*relayHelloRecorder) Close() error              { return nil }

func readGatewayClientHello(ctx context.Context, outer net.Conn, host string) []byte {
	recorder := &relayHelloRecorder{Conn: outer}
	parser := tls.Server(recorder, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(info *tls.ClientHelloInfo) (*tls.Config, error) {
			if info.ServerName == host && len(info.SupportedProtos) == 1 && info.SupportedProtos[0] == "http/1.1" {
				for _, version := range info.SupportedVersions {
					if version == tls.VersionTLS12 || version == tls.VersionTLS13 {
						return nil, errStopNestedHello
					}
				}
			}
			return nil, errModelEgressGateway
		},
	})
	if err := parser.HandshakeContext(ctx); err == errStopNestedHello && ctx.Err() == nil {
		return recorder.data
	}
	return nil
}
