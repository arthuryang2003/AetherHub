//go:build windows && aetherhub_node_local_endpoint && !aetherhub_node_model_fixture

package main

import (
	"context"
	"os"
	"testing"
)

func TestMainLocalEndpointMissingRootCloses(t *testing.T) {
	if origin != "https://127.0.0.2:56443" || verificationURI != guiApprovalURL {
		t.Fatal("local approval or machine endpoint drifted")
	}
	api := baseAPI()
	if os.Getenv("AETHER_FIXTURE_VALID_ROOT") == "1" {
		// The separate valid-root build exercises this same constructor.
		if api.startErr != nil || api.http == nil || api.http.Timeout.Seconds() != 8 {
			t.Fatal("valid local constructor did not preserve the ordinary timeout")
		}
		return
	}
	if status, err := api.post(context.Background(), "/api/node/device/start", "", struct{}{}, nil); err == nil || err != api.startErr || status != 0 || api.http != nil {
		t.Fatal("missing or invalid root did not fail closed through the main API")
	}
}
