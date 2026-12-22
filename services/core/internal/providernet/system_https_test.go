package providernet

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

func TestPersonalHopsSystemHTTPSPinnedDestination(t *testing.T) {
	owner := netip.MustParseAddr("43.142.18.248")
	policy, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, "hops,deepseek", owner.String()+"/32")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewApprovedSystemHTTPS(policy, owner); err != nil {
		t.Fatal(err)
	}
	if !policy.AllowsEndpoint("deepseek", "https://api.deepseek.com") || policy.AllowsEndpoint("openai", "https://api.openai.com/v1") {
		t.Fatal("approved provider catalog was not restricted to the selected subset")
	}
	const host = "hopsapi.com"
	const allowed = "1.1.1.1"
	dialed := errors.New("sentinel dial")
	for _, blocked := range []string{"127.0.0.1", "10.0.0.1", "100.100.100.200", "169.254.169.254", owner.String(), "::ffff:1.1.1.1"} {
		lookup := func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(allowed), netip.MustParseAddr(blocked)}, nil
		}
		dial := func(context.Context, string, string) (net.Conn, error) {
			return nil, dialed
		}
		if _, err := pinnedDial(lookup, dial, host, policy)(context.Background(), "tcp", host+":443"); !errors.Is(err, blockedDestination) {
			t.Fatalf("mixed answer containing %s did not fail closed: %v", blocked, err)
		}
	}
	lookup := func(_ context.Context, network, name string) ([]netip.Addr, error) {
		if network != "ip" || name != host+"." {
			t.Fatalf("unexpected lookup: %s %s", network, name)
		}
		return []netip.Addr{netip.MustParseAddr(allowed)}, nil
	}
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != allowed+":443" {
			t.Fatalf("unexpected dial: %s %s", network, address)
		}
		return nil, dialed
	}
	if _, err := pinnedDial(lookup, dial, host, policy)(context.Background(), "tcp", host+":443"); !errors.Is(err, dialed) {
		t.Fatal(err)
	}
}
