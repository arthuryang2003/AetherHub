package providernet

import (
	"errors"
	"net/netip"
	"strings"
)

const ApprovedPresetPolicyVersion = "approved-presets-v1"

var errEgressPolicy = errors.New("model provider egress policy is incomplete or invalid")

// EgressPolicy is immutable after construction. It supplements, and must not
// replace, independently enforced deployment egress controls.
// Its zero value does not authorize any destination.
type EgressPolicy struct {
	origins map[string]string
	denied  []netip.Prefix
}

// ParseEgressPolicy accepts exact fixed preset names and a small set of
// canonical network prefixes. It does not perform DNS or network I/O.
func ParseEgressPolicy(version, presetNames, deniedCIDRs string) (*EgressPolicy, error) {
	if version != ApprovedPresetPolicyVersion || len(presetNames) < 1 || len(presetNames) > 64 || len(deniedCIDRs) < 1 || len(deniedCIDRs) > 1536 {
		return nil, errEgressPolicy
	}
	presets, cidrs := strings.Split(presetNames, ","), strings.Split(deniedCIDRs, ",")
	if len(presets) > len(providerCatalog) || len(cidrs) > 32 {
		return nil, errEgressPolicy
	}
	policy := &EgressPolicy{origins: map[string]string{}, denied: make([]netip.Prefix, 0, len(cidrs))}
	for _, name := range presets {
		origin := fixedPresetBase(name)
		if origin == "" || policy.origins[name] != "" {
			return nil, errEgressPolicy
		}
		policy.origins[name] = origin
	}
	seen := make(map[netip.Prefix]bool, len(cidrs))
	for _, raw := range cidrs {
		p, err := netip.ParsePrefix(raw)
		if err != nil || !p.IsValid() || p.Addr().Is4In6() || p.Bits() < 1 || p.Masked() != p || p.String() != raw || seen[p] {
			return nil, errEgressPolicy
		}
		seen[p] = true
		policy.denied = append(policy.denied, p)
	}
	return policy, nil
}

// AllowsEndpoint matches only an explicit canonical base for the specified
// preset. The compatible/custom registry input never authorizes egress, even
// when its URL text equals a reviewed preset's base.
func (p *EgressPolicy) AllowsEndpoint(preset, canonicalBase string) bool {
	return p != nil && canonicalBase != "" && p.origins[preset] == canonicalBase
}

func (p *EgressPolicy) blocksAddress(ip netip.Addr) bool {
	if p == nil || len(p.denied) == 0 {
		return true
	}
	for _, prefix := range p.denied {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}
