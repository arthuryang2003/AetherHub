package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aetherhub/core/internal/providernet"
)

type registryMockNetwork struct {
	seen     int
	validate func(providernet.Endpoint) error
}

func (n *registryMockNetwork) Check(_ context.Context, endpoint providernet.Endpoint) (providernet.Connection, error) {
	n.seen++
	if n.validate != nil {
		if err := n.validate(endpoint); err != nil {
			return providernet.Connection{}, err
		}
	}
	return providernet.Connection{Status: "reachable", Models: []string{"model-A", "model-A", "other/" + endpoint.APIKey}, LatencyMillis: 7}, nil
}

func registryCipher(t *testing.T, keyHex string) *ModelServiceCipher {
	t.Helper()
	path := filepath.Join(t.TempDir(), "model-master")
	if err := os.WriteFile(path, []byte(keyHex+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cipher, err := LoadModelServiceCipher(path)
	if err != nil {
		t.Fatal("fixture key rejected")
	}
	return cipher
}

func TestModelServiceHTTPVersionScopeAndCredentialLifecycle(t *testing.T) {
	const key = "sk-fixture-personal-nonsecret"
	const next = "sk-fixture-rotated-nonsecret"
	const personal = "/api/model-services"
	const platform = "/api/platform/model-services"
	f := setupGPU(t, nil)
	// A distinct verified user sharing operator-a's historic tenant may not
	// see or use its personal registry, default, or platform registry.
	primary := f.api.PrivateAccounts.users["operator-a"]
	peer := primary
	peer.Username = "qa-same-tenant"
	f.api.PrivateAccounts.users[peer.Username] = peer
	f.api.ModelServices = &modelServicesConfig{cipher: registryCipher(t, strings.Repeat("ab", 32)), platformOwner: "operator-a"}
	f.h = f.api.Handler()
	w := req(f.h, "POST", "/api/session", nil, `{"username":"qa-same-tenant","password":"test-private-password"}`, map[string]string{"Origin": gpuTestOrigin})
	expect(t, w, 200)
	otherSame := map[string]string{"Origin": gpuTestOrigin, "Authorization": "Bearer " + unpack[struct {
		Token string `json:"session_token"`
	}](t, w).Token}
	create := `{"name":"Personal cloud","provider_kind":"openai","api_key":"` + key + `"}`
	expect(t, req(f.h, "POST", personal, nil, create, nil), 403)
	w = req(f.h, "POST", personal, nil, create, f.operator)
	expect(t, w, 201)
	if strings.Contains(w.Body.String(), key) || strings.Contains(w.Body.String(), "credential_envelope") {
		t.Fatal("credential escaped the safe projection")
	}
	service := unpack[modelServiceProjection](t, w)
	if !nodeOpaque(service.ID, "ms_") || service.BaseURL != "https://api.openai.com/v1" || service.Scope != modelScopePersonal || service.Revision != 1 || !service.CredentialConfigured || service.Models == nil {
		t.Fatal("invalid service record projection")
	}
	url := personal + "/" + service.ID
	for _, other := range []map[string]string{otherSame, f.other} {
		expect(t, req(f.h, "GET", url, nil, "", other), 404)
		expect(t, req(f.h, "GET", platform, nil, "", other), 404)
		w = req(f.h, "GET", personal, nil, "", other)
		expect(t, w, 200)
		if !strings.Contains(w.Body.String(), `"items":[]`) || strings.Contains(w.Body.String(), service.ID) {
			t.Fatal("cross-account service in list")
		}
	}
	expect(t, req(f.h, "POST", platform, nil, create, f.operator), 201)
	expect(t, req(f.h, "GET", platform+"/"+service.ID, nil, "", f.operator), 404)
	expect(t, req(f.h, "POST", url+"/connection", nil, `{}`, f.operator), 503)
	expect(t, req(f.h, "POST", url+"/test", nil, `{}`, f.operator), 503)
	expect(t, req(f.h, "POST", personal, nil, `{"name":"Invalid","provider_kind":"openai-compatible","base_url":"https://127.0.0.1/v1","api_key":"`+key+`"}`, f.operator), 400)
	expect(t, req(f.h, "PATCH", url, nil, `{"revision":1,"provider_kind":"deepseek"}`, f.operator), 400)
	w = req(f.h, "POST", url+"/models", nil, `{"revision":1,"name":"Model A","model":"model-A"}`, f.operator)
	expect(t, w, 201)
	model := unpack[modelServiceProjection](t, w).Models[0]
	pref := `{"service_id":"` + service.ID + `","model_id":"` + model.ID + `"}`
	expect(t, req(f.h, "PUT", personal+"/default", nil, pref, otherSame), 404)
	expect(t, req(f.h, "PUT", personal+"/default", nil, pref, f.operator), 200)
	w = req(f.h, "GET", personal, nil, "", f.operator)
	expect(t, w, 200)
	if !strings.Contains(w.Body.String(), `"default":`) || !strings.Contains(w.Body.String(), `"inference_available":false`) {
		t.Fatal("missing scoped default or sealed inference")
	}
	expect(t, req(f.h, "PATCH", url, nil, `{"revision":1,"api_key":"`+next+`"}`, f.operator), 409)
	w = req(f.h, "PATCH", url, nil, `{"revision":2,"api_key":"`+next+`"}`, f.operator)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), next) {
		t.Fatal("rotation echoed key")
	}
	mock := &registryMockNetwork{validate: func(ep providernet.Endpoint) error {
		if ep.APIKey != next || ep.Preset != "openai" || ep.BaseURL != "https://api.openai.com/v1" {
			return errors.New("wrong scoped rotated credential")
		}
		return nil
	}}
	f.api.ModelServices.network = mock
	expect(t, req(f.h, "POST", url+"/connection", nil, `{"revision":2,"consent":true}`, f.operator), 409)
	expect(t, req(f.h, "POST", url+"/connection", nil, `{"revision":3}`, f.operator), 400)
	w = req(f.h, "POST", url+"/connection", nil, `{"revision":3,"consent":true}`, f.operator)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), next) || !strings.Contains(w.Body.String(), `"models":["model-A"]`) || mock.seen != 1 {
		t.Fatal("mock metadata was redacted or counted incorrectly")
	}
	expect(t, req(f.h, "POST", url+"/test", nil, `{}`, f.operator), 503)
	if mock.seen != 1 {
		t.Fatal("sealed inference called provider")
	}
	w = req(f.h, "PATCH", url+"/models/"+model.ID, nil, `{"revision":3,"model":"model-B"}`, f.operator)
	expect(t, w, 200)
	w = req(f.h, "GET", personal, nil, "", f.operator)
	expect(t, w, 200)
	if strings.Contains(w.Body.String(), `"default":`) {
		t.Fatal("destination change retained a default")
	}
	disk, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(disk), key) || strings.Contains(string(disk), next) {
		t.Fatal("plaintext in backing store")
	}
	wrong := registryCipher(t, strings.Repeat("cd", 32))
	if validateStoredModelCredentials(context.Background(), f.store, wrong) == nil || validateStoredModelCredentials(context.Background(), f.store, f.api.ModelServices.cipher) != nil {
		t.Fatal("boot credential authentication failed open or rejected exact key")
	}
	del := map[string]string{"Authorization": f.operator["Authorization"], "Origin": gpuTestOrigin, "If-Match": `"4"`}
	expect(t, req(f.h, "DELETE", url, nil, "", del), 204)
	expect(t, req(f.h, "GET", url, nil, "", f.operator), 404)
	if err := f.store.Read(context.Background(), func(s *State) error {
		if len(s.Ledger) != 1 || len(s.ModelServices) != 1 || len(s.Runs) != 0 {
			return errors.New("registry changed billing or unrelated scope")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
