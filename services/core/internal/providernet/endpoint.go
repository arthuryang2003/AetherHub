// Package providernet makes bounded outbound requests for the explicit model-service API.
// It is not a proxy. It has no Ollama, arbitrary headers, or open URL capability.
package providernet

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

type providerProtocol string

const protocolOpenAICompatible providerProtocol = "openai-compatible"

type providerDefinition struct {
	id, canonicalBase string
	protocol          providerProtocol
}

// A deployment selects from these exact origins. Tenant input cannot add to
// the catalog. An incompatible native API requires an adapter before approval.
var providerCatalog = [...]providerDefinition{
	{"openai", "https://api.openai.com/v1", protocolOpenAICompatible},
	{"deepseek", "https://api.deepseek.com", protocolOpenAICompatible},
	{"hops", "https://hopsapi.com/v1", protocolOpenAICompatible},
	{"k1kn", "https://api.k1kn.com/openai/v1", protocolOpenAICompatible},
}

func fixedPresetBase(preset string) string {
	for _, def := range providerCatalog {
		if def.id == preset && def.protocol == protocolOpenAICompatible {
			return def.canonicalBase
		}
	}
	return ""
}

// ValidateEndpoint is pure registry address validation, not egress approval.
// Presets accept an empty base or their exact base; the registry rejects a
// caller-provided overriding base and stores the exact returned value.
func ValidateEndpoint(preset, base string) (string, error) {
	if fixed := fixedPresetBase(preset); fixed != "" {
		if base != "" && base != fixed {
			return "", errCode("provider_invalid")
		}
		return fixed, nil
	}
	if preset != "" && preset != "openai-compatible" {
		return "", errCode("provider_invalid")
	}
	if len(base) < 10 || len(base) > 384 || !strings.HasPrefix(base, "https://") || strings.ContainsAny(base, "\\%?#@") {
		return "", errCode("provider_invalid")
	}
	for i := range len(base) {
		if base[i] <= 32 || base[i] >= 127 {
			return "", errCode("provider_invalid")
		}
	}
	u, e := url.Parse(base)
	if e != nil || u.Opaque != "" || u.User != nil {
		return "", errCode("provider_invalid")
	}
	host := strings.ToLower(u.Hostname())
	if !publicHostname(host) || (strings.ToLower(u.Host) != host && strings.ToLower(u.Host) != host+":443") {
		return "", errCode("provider_invalid")
	}
	path := strings.TrimSuffix(u.Path, "/")
	if path == "" {
		path = "/v1"
	}
	// Support only reviewed version-prefix forms, not an arbitrary service
	// path. The final models/completions suffix is chosen by this package.
	switch path {
	case "/v1", "/v2", "/openai/v1", "/api/v1":
	default:
		return "", errCode("provider_invalid")
	}
	return "https://" + host + path, nil
}

func word(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' }

func publicHostname(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, s := range labels {
		if len(s) == 0 || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
			return false
		}
		for i := range len(s) {
			if !word(s[i]) && s[i] != '-' {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	// Also excludes IPv4 literals and numeric address aliases.
	if len(tld) < 2 || tld[0] < 'a' || tld[0] > 'z' {
		return false
	}
	for _, suffix := range []string{"alt", "arpa", "corp", "example", "home", "internal", "invalid", "lan", "local", "localhost", "onion", "test"} {
		if tld == suffix {
			return false
		}
	}
	return true
}

var denyRanges = prefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
	"192.0.0.0/24", "192.0.2.0/24", "192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24", "192.168.0.0/16", "192.175.48.0/24",
	"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
	"2001::/23", "2001:db8::/32", "2002::/16", "2620:4f:8000::/48", "3fff::/20",
)
var publicIPv6 = netip.MustParsePrefix("2000::/3")

func prefixes(values ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(values))
	for _, v := range values {
		out = append(out, netip.MustParsePrefix(v))
	}
	return out
}

func publicAddress(addr netip.Addr) bool {
	if addr.Zone() != "" || addr.Is4In6() || !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !publicIPv6.Contains(addr)) {
		return false
	}
	for _, p := range denyRanges {
		if p.Contains(addr) {
			return false
		}
	}
	return true
}

var blockedDestination = errors.New("provider destination rejected")

type lookupFunc func(context.Context, string, string) ([]netip.Addr, error)
type dialFunc func(context.Context, string, string) (net.Conn, error)

func pinnedDial(lookup lookupFunc, dial dialFunc, allowedHost string, policy *EgressPolicy) dialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || network != "tcp" || port != "443" || host != allowedHost || !publicHostname(host) || policy == nil || len(policy.denied) == 0 {
			return nil, blockedDestination
		}
		// Fully qualified query: the resolver cannot expand an internal search suffix.
		ips, err := lookup(ctx, "ip", host+".")
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 || len(ips) > 32 {
			return nil, blockedDestination
		}
		// Refuse any answer set containing a private/special-use or operator-
		// denied address. Never simply skip denied answers and dial another.
		selected := ips[0]
		for _, ip := range ips {
			if !publicAddress(ip) || policy.blocksAddress(ip) {
				return nil, blockedDestination
			}
			if selected.Is6() && ip.Is4() {
				selected = ip
			}
		}
		// Exactly one numeric-IP TCP dial. net/http still verifies TLS for host.
		return dial(ctx, "tcp", net.JoinHostPort(selected.String(), "443"))
	}
}
