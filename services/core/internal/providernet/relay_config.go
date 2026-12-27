package providernet

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"io"
	"net/netip"
	"os"
	"path/filepath"
)

const relayTrustFileLimit = 64 << 10

func readRelayPEM(name string) ([]byte, error) {
	if !filepath.IsAbs(name) {
		return nil, errModelEgressGateway
	}
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > relayTrustFileLimit {
		return nil, errModelEgressGateway
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, errModelEgressGateway
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errModelEgressGateway
	}
	data, err := io.ReadAll(io.LimitReader(f, relayTrustFileLimit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, errModelEgressGateway
	}
	return data, nil
}

func loadRelayRoots(name string) (*x509.CertPool, error) {
	raw, err := readRelayPEM(name)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	count := 0
	for rest := bytes.TrimSpace(raw); len(rest) != 0; {
		if !bytes.HasPrefix(rest, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, errModelEgressGateway
		}
		block, next := pem.Decode(rest)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return nil, errModelEgressGateway
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA {
			return nil, errModelEgressGateway
		}
		roots.AddCert(cert)
		count++
		rest = bytes.TrimSpace(next)
	}
	if count == 0 {
		return nil, errModelEgressGateway
	}
	return roots, nil
}

func parseRelayPin(value string) ([sha256.Size]byte, error) {
	var pin [sha256.Size]byte
	if len(value) != hex.EncodedLen(len(pin)) {
		return pin, errModelEgressGateway
	}
	n, err := hex.Decode(pin[:], []byte(value))
	if err != nil || n != len(pin) || value != hex.EncodeToString(pin[:]) || pin == ([sha256.Size]byte{}) {
		return [sha256.Size]byte{}, errModelEgressGateway
	}
	return pin, nil
}

func privateRelayAddress(text string) (netip.AddrPort, error) {
	addr, err := netip.ParseAddrPort(text)
	if err != nil || addr.String() != text || !addr.Addr().IsPrivate() || addr.Addr().Is4In6() || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return netip.AddrPort{}, errModelEgressGateway
	}
	return addr, nil
}

func loadRelayRuntime(get func(string) string, prefix string) (RelayTrust, RelayLookup, error) {
	fail := func() (RelayTrust, RelayLookup, error) { return RelayTrust{}, nil, errModelEgressGateway }
	cert, err := readRelayPEM(get(prefix + "CERT_FILE"))
	if err != nil {
		return fail()
	}
	key, err := readRelayPEM(get(prefix + "KEY_FILE"))
	if err != nil {
		return fail()
	}
	defer clear(key)
	local, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return fail()
	}
	roots, err := loadRelayRoots(get(prefix + "PEER_CA_FILE"))
	if err != nil {
		return fail()
	}
	peerPin, err := parseRelayPin(get(prefix + "PEER_SHA256"))
	if err != nil {
		return fail()
	}
	dnsRoots, err := loadRelayRoots(get(prefix + "DNS_CA_FILE"))
	if err != nil {
		return fail()
	}
	dnsPin, err := parseRelayPin(get(prefix + "DNS_SHA256"))
	if err != nil || dnsPin == peerPin {
		return fail()
	}
	lookup, err := loadRelayDNS(get(prefix+"DNS_ADDR"), get(prefix+"DNS_NAME"), dnsRoots, dnsPin)
	if err != nil {
		return fail()
	}
	return RelayTrust{Local: local, PeerRoots: roots, PeerLeafSHA256: peerPin}, lookup, nil
}

const officialTextRelayProfile = "official-text-v1"

func configuredRelayPolicy(policy *EgressPolicy, profile string) bool {
	if !validRelayPolicy(policy) {
		return false
	}
	switch profile {
	case "":
		return len(policy.origins) == 1 && policy.AllowsEndpoint("hops", fixedPresetBase("hops"))
	case officialTextRelayProfile:
		for preset := range policy.origins {
			switch preset {
			case "openai", "gemini", "hops":
			default:
				return false
			}
		}
		return true
	default:
		return false
	}
}

// LoadCoreModelRelay uses the sole supported outbound transport. It never falls
// back to direct vendor connections and does not read user configuration.
func LoadCoreModelRelay(policy *EgressPolicy) (*ModelEgressGatewayClient, error) {
	const prefix = "CORE_MODEL_RELAY_"
	if !configuredRelayPolicy(policy, os.Getenv(prefix+"PRESET_PROFILE")) {
		return nil, errModelEgressGateway
	}
	address, err := privateRelayAddress(os.Getenv(prefix + "ADDR"))
	if err != nil {
		return nil, err
	}
	trust, lookup, err := loadRelayRuntime(os.Getenv, prefix)
	if err != nil {
		return nil, err
	}
	return NewModelEgressGatewayClient(policy, address.String(), os.Getenv(prefix+"NAME"), trust, lookup)
}

// LoadModelEgressRelay validates a separate operator policy for the listener.
// It does not bind a socket or enable any network policy.
func LoadModelEgressRelay() (*ModelEgressGateway, string, error) {
	const prefix = "RELAY_"
	address, err := privateRelayAddress(os.Getenv(prefix + "ADDR"))
	if err != nil {
		return nil, "", err
	}
	policy, err := ParseEgressPolicy(os.Getenv(prefix+"EGRESS_POLICY"), os.Getenv(prefix+"APPROVED_PRESETS"), os.Getenv(prefix+"DENIED_CIDRS"))
	if err != nil || !configuredRelayPolicy(policy, os.Getenv(prefix+"PRESET_PROFILE")) {
		return nil, "", errModelEgressGateway
	}
	trust, lookup, err := loadRelayRuntime(os.Getenv, prefix)
	if err != nil {
		return nil, "", err
	}
	gateway, err := NewModelEgressGateway(policy, trust, lookup)
	if err != nil {
		return nil, "", err
	}
	return gateway, address.String(), nil
}
