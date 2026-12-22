//go:build windows && amd64 && aetherhub_setup_gui && aetherhub_setup_bundle

package main

import _ "embed"

// Bundled inputs are generated into a clean, isolated source tree, never into
// the repository or legacy package. See the documented exact pack procedure.

//go:embed bundle/bundle.json
var embeddedBundleJSON []byte

//go:embed bundle/windows-terms.txt
var embeddedBundleTerms []byte

//go:embed bundle/AetherHubNode.exe
var embeddedBundlePayload []byte

func init() {
	isSetupBundle = true
	currentBundle, _ = verifiedBundle(embeddedBundleJSON, embeddedBundleTerms, embeddedBundlePayload)
}
