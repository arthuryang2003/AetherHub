//go:build aetherhub_node_ip_test

package nodeendpoint

import "testing"

func TestIPTestTrustAndIsolation(t *testing.T) {
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", "")
	if Origin != "https://43.142.18.248" || DataSuffix() != "ShanghaiIPTest" || VerificationURI != Origin+"/?node=pair" {
		t.Fatal("unexpected IP test profile")
	}
	c, err := NewClient()
	if err != nil || c.Transport.(endpointTransport).wire.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("IP client must validate TLS")
	}
	t.Setenv("SSL_CERT_FILE", "synthetic-override")
	if _, err := NewClient(); err == nil {
		t.Fatal("unexpected certificate override")
	}
}
