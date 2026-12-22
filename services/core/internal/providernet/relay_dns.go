package providernet

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	relayDNSName     = "hopsapi.com."
	relayDNSMaxFrame = 4096
	relayDNSTimeout  = 3 * time.Second
)

// newRelayDNSLookup only trusts the configured private recursive resolver.
// It never uses ambient DNS, a plaintext resolver, or a second destination.
func newRelayDNSLookup(address netip.AddrPort, name string, roots *x509.CertPool, pin [sha256.Size]byte, dial dialFunc) (RelayLookup, error) {
	if !address.IsValid() || !address.Addr().IsPrivate() || address.Addr().Is4In6() || address.Addr().Zone() != "" || address.Port() != 853 || !publicHostname(name) || roots == nil || pin == ([sha256.Size]byte{}) || dial == nil {
		return nil, errModelEgressGateway
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, RootCAs: roots.Clone(), ServerName: name, SessionTicketsDisabled: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.DidResume || len(cs.VerifiedChains) == 0 || len(cs.PeerCertificates) == 0 || sha256.Sum256(cs.PeerCertificates[0].Raw) != pin {
				return errModelEgressGateway
			}
			return nil
		},
	}
	return func(ctx context.Context, family, fqdn string) ([]netip.Addr, bool, error) {
		var kind dnsmessage.Type
		switch family {
		case "ip4":
			kind = dnsmessage.TypeA
		case "ip6":
			kind = dnsmessage.TypeAAAA
		default:
			return nil, false, errModelEgressGateway
		}
		if fqdn != relayDNSName || ctx.Err() != nil {
			return nil, false, errModelEgressGateway
		}
		var id [2]byte
		if _, err := rand.Read(id[:]); err != nil {
			return nil, false, errModelEgressGateway
		}
		question := dnsmessage.Question{Name: dnsmessage.MustNewName(fqdn), Type: kind, Class: dnsmessage.ClassINET}
		request := dnsmessage.Message{Header: dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true}, Questions: []dnsmessage.Question{question}}
		packet, err := request.Pack()
		if err != nil {
			return nil, false, errModelEgressGateway
		}
		ctx, cancel := context.WithTimeout(ctx, relayDNSTimeout)
		defer cancel()
		raw, err := dial(ctx, "tcp", address.String())
		if err != nil {
			return nil, false, errModelEgressGateway
		}
		defer raw.Close()
		stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
		defer stop()
		deadline, _ := ctx.Deadline()
		if raw.SetDeadline(deadline) != nil {
			return nil, false, errModelEgressGateway
		}
		conn := tls.Client(raw, cfg)
		binary.BigEndian.PutUint16(id[:], uint16(len(packet)))
		if conn.HandshakeContext(ctx) != nil || !relayWrite(conn, append(id[:], packet...)) {
			return nil, false, errModelEgressGateway
		}
		if _, err := io.ReadFull(conn, id[:]); err != nil {
			return nil, false, errModelEgressGateway
		}
		size := int(binary.BigEndian.Uint16(id[:]))
		if size < 12 || size > relayDNSMaxFrame {
			return nil, false, errModelEgressGateway
		}
		response := make([]byte, size)
		if _, err := io.ReadFull(conn, response); err != nil || ctx.Err() != nil {
			return nil, false, errModelEgressGateway
		}
		return parseRelayDNSResponse(response, request.ID, question)
	}, nil
}

func parseRelayDNSResponse(frame []byte, id uint16, question dnsmessage.Question) ([]netip.Addr, bool, error) {
	fail := func() ([]netip.Addr, bool, error) { return nil, false, errModelEgressGateway }
	var m dnsmessage.Message
	if len(frame) < 12 || len(frame) > relayDNSMaxFrame || m.Unpack(frame) != nil || m.ID != id || !m.Response || m.OpCode != 0 || m.Truncated || m.RCode != dnsmessage.RCodeSuccess || len(m.Questions) != 1 || m.Questions[0] != question || len(m.Answers) > 32 || len(m.Additionals) != 0 {
		return fail()
	}
	if len(m.Answers) == 0 {
		// Empty NOERROR alone may be a referral or an incomplete response. With
		// authenticated transport, the matching zone SOA attests negative data.
		if len(m.Authorities) != 1 {
			return fail()
		}
		soa := m.Authorities[0]
		if soa.Header.Class != dnsmessage.ClassINET || soa.Header.Name != question.Name || soa.Header.Type != dnsmessage.TypeSOA {
			return fail()
		}
		if _, ok := soa.Body.(*dnsmessage.SOAResource); !ok {
			return fail()
		}
		return nil, true, nil
	}
	if len(m.Authorities) != 0 {
		return fail()
	}
	ips := make([]netip.Addr, 0, len(m.Answers))
	for _, answer := range m.Answers {
		if answer.Header.Name != question.Name || answer.Header.Class != dnsmessage.ClassINET || answer.Header.Type != question.Type {
			return fail()
		}
		switch body := answer.Body.(type) {
		case *dnsmessage.AResource:
			if question.Type != dnsmessage.TypeA {
				return fail()
			}
			ips = append(ips, netip.AddrFrom4(body.A))
		case *dnsmessage.AAAAResource:
			if question.Type != dnsmessage.TypeAAAA {
				return fail()
			}
			ips = append(ips, netip.AddrFrom16(body.AAAA))
		default:
			return fail()
		}
	}
	return ips, false, nil
}

func loadRelayDNS(address, name string, roots *x509.CertPool, pin [sha256.Size]byte) (RelayLookup, error) {
	addr, err := netip.ParseAddrPort(address)
	if err != nil || addr.String() != address {
		return nil, errModelEgressGateway
	}
	return newRelayDNSLookup(addr, name, roots, pin, (&net.Dialer{}).DialContext)
}
