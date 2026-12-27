//go:build aetherhub_node_local_endpoint && !aetherhub_node_model_fixture

package nodeendpoint

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"testing"
)

func TestLocalProfileUsesOnlyCompiledPublicRoot(t *testing.T) {
	if Origin != "https://127.0.0.2:56443" || VerificationURI != "https://127.0.0.2:56443/?node=pair" {
		t.Fatal("unexpected local origin or pairing URI")
	}
	linked := localRootPEMBase64
	t.Cleanup(func() { localRootPEMBase64 = linked })
	if linked != "" {
		if _, err := NewClient(); err != nil {
			t.Fatal("linked public root was not accepted")
		}
	}

	root, leaf := fixtureCertificates(t, "127.0.0.2")
	public := fixturePublicPEM(root.Raw)
	for _, invalid := range []string{
		"", "!!!",
		base64.StdEncoding.EncodeToString(fixturePublicPEM(leaf.Certificate[0])),
		base64.StdEncoding.EncodeToString(bytes.Join([][]byte{public, public}, nil)),
		base64.StdEncoding.EncodeToString(bytes.Join([][]byte{public, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("synthetic")})}, nil)),
	} {
		localRootPEMBase64 = invalid
		if client, err := NewClient(); client != nil || !errors.Is(err, errLocalRoot) {
			t.Fatal("ordinary client accepted invalid local root input")
		}
		if client, err := NewChatClient(); client != nil || !errors.Is(err, errLocalRoot) {
			t.Fatal("chat client accepted invalid local root input")
		}
	}
	localRootPEMBase64 = base64.StdEncoding.EncodeToString(public)
	client, err := NewChatClient()
	if err != nil {
		t.Fatal(err)
	}
	transport := client.Transport.(endpointTransport)
	roots := transport.wire.TLSClientConfig.RootCAs
	want := x509.NewCertPool()
	want.AddCert(root)
	if transport.host != "127.0.0.2:56443" || roots == nil || !roots.Equal(want) {
		t.Fatal("local profile did not exclusively trust the compiled public root")
	}
}
