package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aetherhub/core/internal/providernet"
)

func TestPersonalHopsSystemHTTPSConfig(t *testing.T) {
	key := filepath.Join(t.TempDir(), "model-master")
	if err := os.WriteFile(key, []byte(strings.Repeat("2a", 32)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, env := range os.Environ() {
		name, _, _ := strings.Cut(env, "=")
		if strings.HasPrefix(name, "CORE_MODEL_RELAY_") {
			t.Setenv(name, "")
		}
	}
	for k, v := range map[string]string{
		"CORE_MODEL_SERVICES_ENABLED": "1", "CORE_MODEL_SERVICES_TRANSPORT_ENABLED": "1",
		"CORE_MODEL_SERVICES_INFERENCE_ENABLED": "1", "CORE_MODEL_SERVICES_TRANSPORT_MODE": modelSystemHTTPS,
		"CORE_MODEL_SERVICES_EGRESS_POLICY":    providernet.ApprovedPresetPolicyVersion,
		"CORE_MODEL_SERVICES_APPROVED_PRESETS": "hops", "CORE_MODEL_SERVICES_DENIED_CIDRS": "43.142.18.248/32",
		"CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME": "", "CORE_MODEL_SERVICE_MASTER_KEY_FILE": key,
	} {
		t.Setenv(k, v)
	}
	accounts := &accountSet{}
	cfg, err := loadModelServicesConfig(accounts, true)
	if err != nil || cfg == nil || cfg.network == nil || cfg.inference == nil {
		t.Fatalf("explicit system HTTPS mode unavailable: %v", err)
	}
	if _, err := cfg.network.Check(context.Background(), providernet.Endpoint{
		Preset: "openai-compatible", BaseURL: "https://hopsapi.com/v1", APIKey: "synthetic",
	}); err == nil || err.Error() != "provider_origin_unapproved" {
		t.Fatalf("custom preset was not refused before I/O: %v", err)
	}
	if cfg, err := loadModelServicesConfig(accounts, false); cfg != nil || err == nil {
		t.Fatal("nonpublic transport unexpectedly configured")
	}
	t.Run("deployment can add a known provider", func(t *testing.T) {
		t.Setenv("CORE_MODEL_SERVICES_APPROVED_PRESETS", "hops,openai")
		if cfg, err := loadModelServicesConfig(accounts, true); err != nil || cfg == nil ||
			!cfg.egress.AllowsEndpoint("openai", "https://api.openai.com/v1") ||
			cfg.egress.AllowsEndpoint("deepseek", "https://api.deepseek.com") {
			t.Fatalf("provider allowlist was not applied: %v", err)
		}
	})
	for _, change := range []struct{ key, value string }{
		{"CORE_MODEL_SERVICES_TRANSPORT_MODE", "unknown"},
		{"CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME", "operator"},
		{"CORE_MODEL_SERVICES_APPROVED_PRESETS", "hops,unknown"},
		{"CORE_MODEL_SERVICES_DENIED_CIDRS", "192.168.0.0/16"},
		{"CORE_MODEL_RELAY_ADDR", "192.168.0.2:9443"},
	} {
		t.Run(change.key, func(t *testing.T) {
			t.Setenv(change.key, change.value)
			if cfg, err := loadModelServicesConfig(accounts, true); cfg != nil || err == nil {
				t.Fatal("invalid configuration enabled outbound requests")
			}
		})
	}
}
