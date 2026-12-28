//go:build !aetherhub_node_local_endpoint && !aetherhub_node_ip_test

package nodeendpoint

import (
	"errors"
	"runtime"
	"testing"
)

func TestDefaultProfileUsesFixedDomainAndSystemTrust(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	if Origin != "https://deepaichain.net" || VerificationURI != "https://deepaichain.net/?node=pair" {
		t.Fatal("unexpected default origin or pairing URI")
	}
	client, err := NewClient()
	if err != nil {
		t.Fatal(err)
	}
	transport := client.Transport.(endpointTransport)
	if transport.host != "deepaichain.net" || (transport.wire.TLSClientConfig.RootCAs != nil) != (runtime.GOOS == "linux") {
		t.Fatal("default profile supplied a custom trust pool")
	}
}

func TestDefaultProfileRejectsEnvironmentTrustOverrides(t *testing.T) {
	for _, variable := range []string{"SSL_CERT_FILE", "SSL_CERT_DIR"} {
		t.Run(variable, func(t *testing.T) {
			t.Setenv(variable, "synthetic-ca-override")
			if client, err := NewClient(); client != nil || !errors.Is(err, errRootOverride) {
				t.Fatal("default client accepted an environment trust override")
			}
			if client, err := NewChatClient(); client != nil || !errors.Is(err, errRootOverride) {
				t.Fatal("default chat client accepted an environment trust override")
			}
		})
	}
}
