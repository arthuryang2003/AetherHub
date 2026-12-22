package providernet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func TestApprovePresetPolicyStrictConfiguration(t *testing.T) {
	const good = "43.142.18.248/32,2606:4700:1111::/48"
	p, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, "hops,k1kn,openai,deepseek", good)
	if err != nil {
		t.Fatal(err)
	}
	for name, base := range map[string]string{"hops": "https://hopsapi.com/v1", "k1kn": "https://api.k1kn.com/openai/v1", "openai": "https://api.openai.com/v1", "deepseek": "https://api.deepseek.com"} {
		if !p.AllowsEndpoint(name, base) || p.AllowsEndpoint(name, base+"/") || p.AllowsEndpoint(name, "") || p.AllowsEndpoint("openai-compatible", base) {
			t.Fatalf("exact preset boundary violated for %s", name)
		}
	}
	var over []string
	for i := range 33 {
		over = append(over, fmt.Sprintf("43.142.19.%d/32", i))
	}
	for _, tc := range []struct{ version, presets, cidrs string }{
		{"", "hops", good}, {"v1", "hops", good}, {ApprovedPresetPolicyVersion, "", good},
		{ApprovedPresetPolicyVersion, "openai-compatible", good}, {ApprovedPresetPolicyVersion, "OpenAI", good},
		{ApprovedPresetPolicyVersion, "hops,hops", good}, {ApprovedPresetPolicyVersion, "hops, k1kn", good},
		{ApprovedPresetPolicyVersion, "hops,", good}, {ApprovedPresetPolicyVersion, "*", good},
		{ApprovedPresetPolicyVersion, "hops", ""}, {ApprovedPresetPolicyVersion, "hops", "43.142.18.248"},
		{ApprovedPresetPolicyVersion, "hops", "43.142.18.248/24"}, {ApprovedPresetPolicyVersion, "hops", "0.0.0.0/0"},
		{ApprovedPresetPolicyVersion, "hops", "::ffff:43.142.18.248/128"}, {ApprovedPresetPolicyVersion, "hops", "2606:4700:1111:0:0:0:0:0/48"},
		{ApprovedPresetPolicyVersion, "hops", "43.142.18.248/32,43.142.18.248/32"}, {ApprovedPresetPolicyVersion, "hops", "43.142.18.248/32,"},
		{ApprovedPresetPolicyVersion, "hops", " 43.142.18.248/32"}, {ApprovedPresetPolicyVersion, "hops", strings.Join(over, ",")},
	} {
		if got, err := ParseEgressPolicy(tc.version, tc.presets, tc.cidrs); got != nil || !errors.Is(err, errEgressPolicy) {
			t.Fatal("invalid policy was not safely rejected")
		}
	}
	if newClient, err := NewApproved(nil); newClient != nil || !errors.Is(err, errEgressPolicy) {
		t.Fatal("missing policy was not sealed")
	}
	p = &EgressPolicy{}
	if newClient, err := NewApproved(p); newClient != nil || !errors.Is(err, errEgressPolicy) {
		t.Fatal("empty policy was not sealed")
	}
}

func TestApprovedProviderPreflightAndAllDNSAnswers(t *testing.T) {
	p, err := ParseEgressPolicy(ApprovedPresetPolicyVersion, "hops", "43.142.18.248/32,2606:4700:1111::/48")
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewApproved(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var lookups, dials int
	var answers []netip.Addr
	c.lookup = func(_ context.Context, network, host string) ([]netip.Addr, error) {
		lookups++
		if network != "ip" || host != "hopsapi.com." {
			t.Fatalf("unexpected DNS request %q %q", network, host)
		}
		return answers, nil
	}
	c.dial = func(_ context.Context, network, address string) (net.Conn, error) {
		dials++
		if network != "tcp" || address != "43.142.18.249:443" {
			t.Fatalf("unapproved destination reached synthetic dial: %q %q", network, address)
		}
		return nil, errors.New("fixture stops before a real connection")
	}
	for _, ep := range []Endpoint{
		{Preset: "openai-compatible", BaseURL: "https://models.example.net/v1", APIKey: fixtureKey},
		{Preset: "openai-compatible", BaseURL: "https://hopsapi.com/v1", APIKey: fixtureKey},
		{Preset: "deepseek", BaseURL: "https://api.deepseek.com", APIKey: fixtureKey},
		{Preset: "hops", APIKey: fixtureKey},
	} {
		_, err := c.Check(ctx, ep)
		requireCode(t, err, "provider_origin_unapproved")
		_, err = c.Chat(ctx, ep, ChatRequest{Model: "test-model", Messages: []Message{{Role: "user", Content: "synthetic"}}, MaxOutputTokens: 5})
		requireCode(t, err, "provider_origin_unapproved")
	}
	_, err = c.Check(ctx, Endpoint{Preset: "hops", BaseURL: "https://hopsapi.com/v2", APIKey: fixtureKey})
	requireCode(t, err, "provider_invalid")
	if lookups != 0 || dials != 0 {
		t.Fatal("unapproved endpoints reached DNS or dial")
	}
	ep := Endpoint{Preset: "hops", BaseURL: "https://hopsapi.com/v1", APIKey: fixtureKey}
	good4 := netip.MustParseAddr("43.142.18.249")
	good6 := netip.MustParseAddr("2606:4700:4700::1111")
	bad4 := netip.MustParseAddr("43.142.18.248")
	bad6 := netip.MustParseAddr("2606:4700:1111:1::ffff")
	for _, set := range [][]netip.Addr{{bad4}, {good4, bad4}, {bad4, good4}, {good4, good6, bad6}, {bad6, good6}, {good4, netip.MustParseAddr("::ffff:43.142.18.249")}} {
		answers = set
		_, err := c.Check(ctx, ep)
		requireCode(t, err, "provider_unsafe")
	}
	if lookups != 6 || dials != 0 {
		t.Fatal("mixed answers attempted TCP or retried DNS")
	}
	answers = []netip.Addr{good6, good4}
	_, err = c.Chat(ctx, ep, ChatRequest{Model: "test-model", Messages: []Message{{Role: "user", Content: "synthetic"}}, MaxOutputTokens: 5})
	requireCode(t, err, "provider_unavailable")
	if lookups != 7 || dials != 1 {
		t.Fatal("approved request did not try exactly one pinned numeric synthetic dial")
	}
}
