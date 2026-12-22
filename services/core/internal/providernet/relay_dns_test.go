package providernet

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const relayDNSFixtureSAN = "resolver.example.net"

func relayDNSFixtureResponse(query dnsmessage.Message, ip netip.Addr) dnsmessage.Message {
	q := query.Questions[0]
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: query.ID, Response: true, RecursionAvailable: true}, Questions: query.Questions}
	h := dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}
	switch {
	case ip.Is4() && q.Type == dnsmessage.TypeA:
		m.Answers = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.AResource{A: ip.As4()}}}
	case ip.Is6() && q.Type == dnsmessage.TypeAAAA:
		m.Answers = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.AAAAResource{AAAA: ip.As16()}}}
	default:
		m.Authorities = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.SOAResource{NS: dnsmessage.MustNewName("ns.hopsapi.com."), MBox: dnsmessage.MustNewName("hostmaster.hopsapi.com."), MinTTL: 60}}}
	}
	return m
}

func relayDNSFixture(t *testing.T, ip netip.Addr, alter func(*dnsmessage.Message), wrongPin bool) RelayLookup {
	t.Helper()
	ca, key, roots := relayTestCA(t)
	leaf := relayTestLeaf(t, ca, key, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, relayDNSFixtureSAN)
	serverConf := &tls.Config{Certificates: []tls.Certificate{leaf}, MinVersion: tls.VersionTLS13}
	pin := sha256.Sum256(leaf.Certificate[0])
	if wrongPin {
		pin[0] ^= 1
	}
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "10.55.0.2:853" {
			t.Error("wrong fixture DNS destination")
			return nil, errModelEgressGateway
		}
		c, s := net.Pipe()
		go func() {
			defer s.Close()
			_ = s.SetDeadline(time.Now().Add(2 * time.Second))
			server := tls.Server(s, serverConf)
			var size [2]byte
			if _, err := io.ReadFull(server, size[:]); err != nil {
				return
			}
			raw := make([]byte, binary.BigEndian.Uint16(size[:]))
			if _, err := io.ReadFull(server, raw); err != nil {
				return
			}
			var q dnsmessage.Message
			if q.Unpack(raw) != nil || len(q.Questions) != 1 || q.Questions[0].Name.String() != relayDNSName {
				t.Error("invalid fixture query")
				return
			}
			response := relayDNSFixtureResponse(q, ip)
			if alter != nil {
				alter(&response)
			}
			packet, err := response.Pack()
			if err != nil {
				t.Error(err)
				return
			}
			binary.BigEndian.PutUint16(size[:], uint16(len(packet)))
			_ = relayWrite(server, append(size[:], packet...))
		}()
		return c, nil
	}
	lookup, err := newRelayDNSLookup(netip.MustParseAddrPort("10.55.0.2:853"), relayDNSFixtureSAN, roots, pin, dial)
	if err != nil {
		t.Fatal(err)
	}
	return lookup
}

func TestRelayDNSAuthenticatesResponses(t *testing.T) {
	ip := netip.MustParseAddr("8.8.8.8")
	lookup := relayDNSFixture(t, ip, nil, false)
	a, noData, err := lookup(context.Background(), "ip4", relayDNSName)
	if err != nil || noData || len(a) != 1 || a[0] != ip {
		t.Fatalf("A fixture: %v %t %v", a, noData, err)
	}
	a, noData, err = lookup(context.Background(), "ip6", relayDNSName)
	if err != nil || !noData || len(a) != 0 {
		t.Fatalf("authenticated AAAA NODATA fixture: %v %t %v", a, noData, err)
	}
	tests := []struct {
		name     string
		family   string
		change   func(*dnsmessage.Message)
		wrongPin bool
	}{
		{"mismatch id", "ip4", func(m *dnsmessage.Message) { m.ID++ }, false},
		{"truncated", "ip4", func(m *dnsmessage.Message) { m.Truncated = true }, false},
		{"NXDOMAIN", "ip6", func(m *dnsmessage.Message) { m.RCode = dnsmessage.RCodeNameError }, false},
		{"empty without SOA", "ip6", func(m *dnsmessage.Message) { m.Authorities = nil }, false},
		{"unrelated answer", "ip4", func(m *dnsmessage.Message) { m.Answers[0].Header.Name = dnsmessage.MustNewName("other.example.net.") }, false},
		{"wrong pin", "ip4", nil, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, nodata, err := relayDNSFixture(t, ip, test.change, test.wrongPin)(context.Background(), test.family, relayDNSName)
			if err == nil || nodata || len(got) != 0 {
				t.Fatal("unsafe DNS response accepted")
			}
		})
	}
	if _, _, err := lookup(context.Background(), "ip4", "not-hops.example.net."); err == nil {
		t.Fatal("unapproved name accepted")
	}
}

func TestRelayDNSCancellationClosesSocket(t *testing.T) {
	_, _, roots := relayTestCA(t)
	connected := make(chan net.Conn, 1)
	lookup, err := newRelayDNSLookup(netip.MustParseAddrPort("10.0.0.2:853"), relayDNSFixtureSAN, roots, [32]byte{1}, func(context.Context, string, string) (net.Conn, error) {
		left, right := net.Pipe()
		connected <- right
		return left, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, _, err := lookup(ctx, "ip4", relayDNSName); done <- err }()
	peer := <-connected
	defer peer.Close()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation failure")
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not close the socket")
	}
}
