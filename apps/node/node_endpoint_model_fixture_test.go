//go:build windows && aetherhub_node_local_endpoint && aetherhub_node_model_fixture

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMainModelFixtureProfile(t *testing.T) {
	if origin != "https://127.0.0.3:57643" || guiApprovalURL != origin+"/?node=pair" || verificationURI != guiApprovalURL {
		t.Fatal("model fixture main package selected the wrong address")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir, err := privateDir()
	if err != nil || !strings.HasPrefix(filepath.Base(dir), "AetherHubNodeModelFixture") {
		t.Fatal("model fixture shared another profile directory")
	}
	api := baseAPI()
	if os.Getenv("AETHER_FIXTURE_VALID_ROOT") == "1" {
		if api.startErr != nil || api.http == nil || api.http.Timeout.Seconds() != 8 ||
			!strings.HasPrefix(filepath.Base(dir), "AetherHubNodeModelFixture-") {
			t.Fatal("model fixture constructor or CA namespace was invalid")
		}
		return
	}
	if s, e := api.post(context.Background(), "/api/node/device/start", "", struct{}{}, nil); s != 0 || e == nil || api.http != nil {
		t.Fatal("model fixture with missing or wrong build root did not fail closed")
	}
}
