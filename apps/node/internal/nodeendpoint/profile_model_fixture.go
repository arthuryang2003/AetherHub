//go:build aetherhub_node_local_endpoint && aetherhub_node_model_fixture

package nodeendpoint

import (
	"crypto/sha256"
	"encoding/hex"
)

const Origin = "https://127.0.0.3:57643"

// This profile has a separate link-time variable from the ordinary QA build.
var modelFixtureRootPEMBase64 string

func compiledPublicRoot() string { return modelFixtureRootPEMBase64 }

func DataSuffix() string {
	cert, err := compiledRootCertificate(compiledPublicRoot())
	if err != nil {
		return "ModelFixtureInvalidCA"
	}
	digest := sha256.Sum256(cert.Raw)
	return "ModelFixture-" + hex.EncodeToString(digest[:16])
}
