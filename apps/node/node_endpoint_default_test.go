//go:build !aetherhub_node_local_endpoint && !aetherhub_node_ip_test

package main

import (
	"context"
	"testing"
)

func TestMainDefaultEndpointFailsClosedOnCAOverride(t *testing.T) {
	if origin != "https://deepaichain.net" || verificationURI != guiApprovalURL {
		t.Fatal("default approval or machine endpoint drifted")
	}
	ok := newAPI()
	if ok.startErr != nil || ok.http.Timeout.Seconds() != 8 {
		t.Fatal("default constructor failed or lost the ordinary timeout")
	}
	t.Setenv("SSL_CERT_FILE", "does-not-exist.pem")
	api := newAPI()
	if status, err := api.post(context.Background(), "/api/node/device/start", "", struct{}{}, nil); err == nil || status != 0 || api.http != nil {
		t.Fatal("CA override did not fail closed through the main API")
	}
}
