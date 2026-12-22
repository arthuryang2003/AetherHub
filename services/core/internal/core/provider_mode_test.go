package core

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExternalProvidersRouteAndCountIndependently(t *testing.T) {
	f := setup(t, nil)
	a := login(t, f.h, "merchant-a")
	i := instance(t, f.h, a, "copywriter")
	w := start(f.h, a, i, "k1kn", "k1kn-unconfigured", "8", `["model"]`)
	expect(t, w, http.StatusServiceUnavailable)
	if !strings.Contains(w.Body.String(), `"code":"k1kn_unavailable"`) {
		t.Fatal(w.Body.String())
	}
	calls := map[string]int{}
	provider := func(mode, prefix string) HopsProvider {
		return hopsFixture(func(_ context.Context, id string, _ Config) (HopsCompletion, error) {
			calls[mode]++
			if !strings.HasPrefix(id, prefix+"run_") {
				t.Errorf("wrong %s id: %s", mode, id)
			}
			return HopsCompletion{RunResult: RunResult{Text: "Fixture useful", Source: mode}, ProviderID: "fixture_" + mode, OccurredAt: f.at, PromptTokens: 20, CompletionTokens: 4}, nil
		})
	}
	f.engine.Hops, f.engine.HopsModel, f.engine.HopsDailyLimit = provider("hopsapi", "hops-"), "hops-test", 1
	f.engine.K1KN, f.engine.K1KNModel, f.engine.K1KNDailyLimit = provider("k1kn", "k1kn-"), "k1kn-test", 1
	expect(t, start(f.h, a, i, "k1kn", "no-consent", "8", `[]`), http.StatusForbidden)
	for _, mode := range []string{"hopsapi", "k1kn", "hopsapi", "k1kn"} {
		key, model := mode, mode+"-test"
		want, points := succeeded, int64(7)
		if mode == "hopsapi" {
			model = "hops-test"
		}
		if calls[mode] > 0 {
			key += "-daily"
			want = failed
			points = 0
		}
		w = start(f.h, a, i, mode, key, "8", `["model"]`)
		expect(t, w, http.StatusCreated)
		r := unpack[runView](t, w)
		if r.ProviderModel != model {
			t.Fatalf("wrong pinned model %+v", r)
		}
		step(t, f)
		r = unpack[runView](t, req(f.h, "GET", "/api/runs/"+r.ID, a, "", nil))
		if r.Status != want || r.Spent != points || (want == succeeded && (r.Result == nil || r.Result.Source != mode)) {
			t.Fatalf("unexpected %s settlement %+v", mode, r)
		}
	}
	if calls["hopsapi"] != 1 || calls["k1kn"] != 1 {
		t.Fatalf("unexpected dispatch counts %+v", calls)
	}
	balance(t, f.h, a, 9986, 9986)
}

func TestProviderCredentialFilesScopedToPrivateRoles(t *testing.T) {
	t.Setenv("CORE_MODE", modePrivate)
	t.Setenv("DATABASE_URL", "postgresql://preview.local/example")
	t.Setenv("HOPSAPI_API_KEY_FILE", "")
	t.Setenv("HOPSAPI_MODEL", "")
	t.Setenv("K1KN_API_KEY_FILE", "")
	t.Setenv("K1KN_MODEL", "")
	file := filepath.Join(t.TempDir(), "k1kn.key")
	// Synthetic local fixture value; no HTTP request is made in this test.
	if err := os.WriteFile(file, []byte("test-fixture-credential-only"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("K1KN_API_KEY_FILE", file)
	t.Setenv("K1KN_MODEL", "compatible-test")
	t.Setenv("K1KN_DAILY_MAX_REQUESTS", "1")
	cfg, err := loadCoreConfig("worker")
	if err != nil || cfg.k1kn == nil || cfg.hops != nil || cfg.k1knDailyLimit != 1 || cfg.k1knModel != "compatible-test" {
		t.Fatalf("invalid worker provider config (error=%v)", err)
	}
	cfg, err = loadCoreConfig("gateway")
	if err != nil || cfg.k1kn != nil {
		t.Fatalf("gateway loaded model credential (error=%v)", err)
	}
	t.Setenv("HOPSAPI_API_KEY_FILE", file)
	t.Setenv("HOPSAPI_MODEL", "other-test")
	if _, err = loadCoreConfig("worker"); err == nil || !strings.Contains(err.Error(), "separate credential files") {
		t.Fatal("accepted shared provider credential file")
	}
	t.Setenv("CORE_MODE", modeDemo)
	cfg, err = loadCoreConfig("worker")
	if err != nil || cfg.k1kn != nil || cfg.hops != nil {
		t.Fatalf("demo worker loaded model credential (error=%v)", err)
	}
}
