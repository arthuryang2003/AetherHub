package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aetherhub/core/internal/providernet"
)

func TestModelEgressConfigRequiresCompleteApprovedPolicy(t *testing.T) {
	f := setupGPU(t, nil)
	keyFile := filepath.Join(t.TempDir(), "model-master")
	if err := os.WriteFile(keyFile, []byte(strings.Repeat("ab", 32)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CORE_MODEL_SERVICE_MASTER_KEY_FILE", keyFile)
	t.Setenv("CORE_MODEL_SERVICES_PLATFORM_OWNER_USERNAME", "")
	t.Setenv("CORE_MODEL_SERVICES_ENABLED", "1")
	t.Setenv("CORE_MODEL_SERVICES_TRANSPORT_ENABLED", "0")
	t.Setenv("CORE_MODEL_SERVICES_INFERENCE_ENABLED", "0")
	t.Setenv("CORE_MODEL_SERVICES_EGRESS_POLICY", "")
	t.Setenv("CORE_MODEL_SERVICES_APPROVED_PRESETS", "")
	t.Setenv("CORE_MODEL_SERVICES_DENIED_CIDRS", "")
	cfg, err := loadModelServicesConfig(f.api.PrivateAccounts, true)
	if err != nil || cfg == nil || cfg.network != nil || cfg.inference != nil || cfg.egress != nil {
		t.Fatal("sealed registry failed or created a transport")
	}
	for _, flag := range []string{"CORE_MODEL_SERVICES_TRANSPORT_ENABLED", "CORE_MODEL_SERVICES_INFERENCE_ENABLED"} {
		t.Run(flag, func(t *testing.T) {
			t.Setenv(flag, "1")
			if cfg, err := loadModelServicesConfig(f.api.PrivateAccounts, true); cfg != nil || err == nil {
				t.Fatal("unreviewed egress policy allowed outbound config")
			}
			t.Setenv("CORE_MODEL_SERVICES_EGRESS_POLICY", providernet.ApprovedPresetPolicyVersion)
			t.Setenv("CORE_MODEL_SERVICES_APPROVED_PRESETS", "hops,k1kn")
			t.Setenv("CORE_MODEL_SERVICES_DENIED_CIDRS", "43.142.18.248/24")
			if cfg, err := loadModelServicesConfig(f.api.PrivateAccounts, true); cfg != nil || err == nil {
				t.Fatal("noncanonical egress CIDR allowed startup")
			}
			t.Setenv("CORE_MODEL_SERVICES_DENIED_CIDRS", "43.142.18.248/32")
			cfg, err := loadModelServicesConfig(f.api.PrivateAccounts, true)
			if err != nil || cfg == nil || cfg.egress == nil {
				t.Fatalf("exact policy did not initialize: %v", err)
			}
			if (cfg.network != nil) != (flag == "CORE_MODEL_SERVICES_TRANSPORT_ENABLED") || (cfg.inference != nil) != (flag == "CORE_MODEL_SERVICES_INFERENCE_ENABLED") {
				t.Fatal("metadata and inference were not independently gated")
			}
			if cfg.checkProviderOrigin(ModelServiceCredentialTarget{ProviderKind: "hops", BaseURL: "https://hopsapi.com/v1"}) != nil || cfg.checkProviderOrigin(ModelServiceCredentialTarget{ProviderKind: "openai", BaseURL: "https://api.openai.com/v1"}) == nil {
				t.Fatal("preset subset did not apply to the reviewed exact origin")
			}
		})
	}
}

func TestModelCustomStillSavedButNeverLeavesApprovedRegistry(t *testing.T) {
	const root = "/api/model-services"
	f := setupGPU(t, nil)
	policy, err := providernet.ParseEgressPolicy(providernet.ApprovedPresetPolicyVersion, "hops", "43.142.18.248/32")
	if err != nil {
		t.Fatal(err)
	}
	mock := &registryMockNetwork{}
	f.api.ModelServices = &modelServicesConfig{cipher: registryCipher(t, strings.Repeat("ab", 32)), egress: policy, network: mock}
	f.h = f.api.Handler()
	create := func(kind string) string {
		url := ""
		if kind == "openai-compatible" {
			url = `,"base_url":"https://hopsapi.com/v1"`
		}
		w := req(f.h, "POST", root, nil, `{"name":"Synthetic supplier","provider_kind":"`+kind+`","api_key":"sk-approval-fixture"`+url+`}`, f.operator)
		expect(t, w, 201)
		return root + "/" + unpack[modelServiceProjection](t, w).ID
	}
	for _, kind := range []string{"openai-compatible", "openai"} {
		path := create(kind)
		for _, suffix := range []string{"/connection", "/models/refresh"} {
			w := req(f.h, "POST", path+suffix, nil, `{"revision":1,"consent":true}`, f.operator)
			expect(t, w, 409)
			if !strings.Contains(w.Body.String(), "model_provider_origin_unapproved") {
				t.Fatal("unapproved stored origin did not return safe denial")
			}
		}
	}
	if mock.seen != 0 {
		t.Fatal("custom or omitted preset reached provider mock")
	}
	path := create("hops")
	expect(t, req(f.h, "POST", path+"/connection", nil, `{"revision":1,"consent":true}`, f.operator), 200)
	if mock.seen != 1 {
		t.Fatal("approved exact preset not passed to fixture")
	}
}
