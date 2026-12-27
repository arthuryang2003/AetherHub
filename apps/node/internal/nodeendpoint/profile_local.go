//go:build aetherhub_node_local_endpoint

package nodeendpoint

import (
	"bytes"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"time"
)

var errLocalRoot = errors.New("isolated node endpoint requires its compiled public root certificate")

func compiledRootCertificate(encoded string) (*x509.Certificate, error) {
	const maxEncodedRootBytes = 16 << 10
	if len(encoded) == 0 || len(encoded) > maxEncodedRootBytes {
		return nil, errLocalRoot
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, errLocalRoot
	}
	raw = bytes.TrimSpace(raw)
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 || len(bytes.TrimSpace(rest)) != 0 ||
		bytes.Count(raw, []byte("-----BEGIN ")) != 1 || !bytes.HasPrefix(raw, []byte("-----BEGIN CERTIFICATE-----")) {
		return nil, errLocalRoot
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	now := time.Now()
	if err != nil || !cert.IsCA || !cert.BasicConstraintsValid || !bytes.Equal(cert.RawIssuer, cert.RawSubject) ||
		cert.CheckSignatureFrom(cert) != nil || now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return nil, errLocalRoot
	}
	return cert, nil
}

func profileRoots() (*x509.CertPool, error) {
	cert, err := compiledRootCertificate(compiledPublicRoot())
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return roots, nil
}
