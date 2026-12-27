//go:build aetherhub_node_local_endpoint && aetherhub_node_model_fixture

package nodeendpoint

import (
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestModelFixtureProfileIsolatedOriginRootAndInstance(t *testing.T) {
	const modelOrigin = "https://127.0.0.3:57643"
	if Origin != modelOrigin || VerificationURI != modelOrigin+"/?node=pair" {
		t.Fatal("model fixture profile drifted from its fixed routes")
	}
	linked := modelFixtureRootPEMBase64
	t.Cleanup(func() { modelFixtureRootPEMBase64 = linked })
	modelFixtureRootPEMBase64 = ""
	if c, err := NewClient(); c != nil || !errors.Is(err, errLocalRoot) {
		t.Fatal("model fixture without its own compiled CA did not fail closed")
	}
	first, _ := fixtureCertificates(t, "127.0.0.3")
	second, _ := fixtureCertificates(t, "127.0.0.3")
	var previous string
	for _, root := range []*x509.Certificate{first, second} {
		modelFixtureRootPEMBase64 = base64.StdEncoding.EncodeToString(fixturePublicPEM(root.Raw))
		suffix := DataSuffix()
		if !strings.HasPrefix(suffix, "ModelFixture-") || suffix == previous {
			t.Fatal("independent fixture roots shared a data namespace")
		}
		previous = suffix
		want := x509.NewCertPool()
		want.AddCert(root)
		for _, ctor := range []func() (*http.Client, error){NewClient, NewChatClient} {
			c, err := ctor()
			if err != nil {
				t.Fatal(err)
			}
			transport := c.Transport.(endpointTransport)
			if transport.host != "127.0.0.3:57643" || !transport.wire.TLSClientConfig.RootCAs.Equal(want) {
				t.Fatal("wrong model fixture authority or trust store")
			}
			route := "/api/node/heartbeat"
			if transport.chat {
				route = ChatPollPath
			}
			for _, target := range []string{modelOrigin, "https://127.0.0.2:56443", "https://deepaichain.net"} {
				req, err := http.NewRequest(http.MethodPost, target+route, strings.NewReader("{}"))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Origin", modelOrigin)
				if transport.allowed(req) != (target == modelOrigin) {
					t.Fatal("model fixture route isolation failed")
				}
			}
		}
	}
}
