//go:build !aetherhub_node_local_endpoint

package nodeendpoint

import (
	"crypto/x509"
	"errors"
	"os"
	"runtime"
)

const Origin = "https://deepaichain.net"

func DataSuffix() string { return "" }

var errRootOverride = errors.New("the default node endpoint requires system trust without a CA override")

func profileRoots() (*x509.CertPool, error) {
	if os.Getenv("SSL_CERT_FILE") != "" || os.Getenv("SSL_CERT_DIR") != "" {
		return nil, errRootOverride
	}
	if runtime.GOOS == "linux" {
		// Load the standard trust pool now. On Linux Go also recognizes the
		// environment overrides above when loading roots lazily.
		return x509.SystemCertPool()
	}
	return nil, nil
}
