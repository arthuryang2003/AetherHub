//go:build windows && amd64

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"unicode"
	"unicode/utf8"
)

const maxBundleTerms = 32 << 10

var errBundleUnavailable = errors.New("the embedded setup release is unavailable or failed verification")
var errBundleConsent = errors.New("explicit review of the embedded terms is required before changing the app")
var bundleVersion = regexp.MustCompile(`^(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})$`)
var bundleTermsVersion = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,63}$`)

type setupBundleReview struct {
	Version, TermsVersion, Terms, TermsSHA256, PayloadSHA256 string
	PayloadSize                                              int64
}

type setupBundle struct {
	review  setupBundleReview
	payload []byte
	pin     pin
}

var isSetupBundle bool // only the bundled, GUI-subsystem release build sets this
var currentBundle *setupBundle

func getSetupBundleReview() (setupBundleReview, bool) {
	if currentBundle == nil {
		return setupBundleReview{}, false
	}
	return currentBundle.review, true
}

func makeBundledCommand(op string, consent bool) (command, error) {
	return bundledCommand(currentBundle, op, consent)
}

func bundledCommand(b *setupBundle, op string, consent bool) (command, error) {
	if op != "install" && op != "update" && op != "rollback" {
		return command{}, errBundleUnavailable
	}
	if !consent {
		return command{}, errBundleConsent
	}
	if b == nil {
		return command{}, errBundleUnavailable
	}
	return command{operation: op, pin: b.pin, bundle: b, termsSHA256: b.review.TermsSHA256}, nil
}

func validTerms(b []byte) bool {
	if len(b) == 0 || len(b) > maxBundleTerms || !utf8.Valid(b) || bytes.HasPrefix(b, []byte{0xef, 0xbb, 0xbf}) || len(bytes.TrimSpace(b)) == 0 {
		return false
	}
	for _, r := range string(b) {
		if unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t' || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func verifiedBundle(manifest, terms, payload []byte) (*setupBundle, error) {
	var m struct {
		Version       string `json:"version"`
		Profile       string `json:"profile"`
		TermsVersion  string `json:"terms_version"`
		TermsSHA256   string `json:"terms_sha256"`
		PayloadSHA256 string `json:"payload_sha256"`
		PayloadSize   int64  `json:"payload_size"`
	}
	if len(manifest) == 0 || len(manifest) > 1024 || !validTerms(terms) {
		return nil, errBundleUnavailable
	}
	d := json.NewDecoder(bytes.NewReader(manifest))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil || d.Decode(new(any)) != io.EOF || !bundleVersion.MatchString(m.Version) || !bundleTermsVersion.MatchString(m.TermsVersion) || m.Profile != "base" ||
		!validSize(m.PayloadSize) || int64(len(payload)) != m.PayloadSize {
		return nil, errBundleUnavailable
	}
	termsHash, payloadHash := sha256.Sum256(terms), sha256.Sum256(payload)
	if m.TermsSHA256 != hex.EncodeToString(termsHash[:]) || m.PayloadSHA256 != hex.EncodeToString(payloadHash[:]) ||
		verifyGUI(bytes.NewReader(payload), m.PayloadSize) != nil {
		return nil, errBundleUnavailable
	}
	return &setupBundle{setupBundleReview{Version: m.Version, TermsVersion: m.TermsVersion, Terms: string(terms), TermsSHA256: m.TermsSHA256, PayloadSHA256: m.PayloadSHA256, PayloadSize: m.PayloadSize}, payload, pin{m.PayloadSize, payloadHash}}, nil
}

// Bundled commands never open a caller-provided package, and preserve Windows'
// origin classification from the outer setup instead of stripping it from the
// embedded app on byte-copy. The normal apply path still verifies the payload.
func openEmbeddedPackage(c command) (io.Reader, []byte, func(), error) {
	b := c.bundle
	if b == nil || c.pkg != "" || c.pin != b.pin || c.termsSHA256 == "" || c.termsSHA256 != b.review.TermsSHA256 {
		return nil, nil, nil, errBundleConsent
	}
	outer, err := os.Executable()
	if err != nil {
		return nil, nil, nil, errBundleUnavailable
	}
	_, zone, release, err := openLocalSetupFile(outer)
	if err != nil {
		return nil, nil, nil, errBundleUnavailable
	}
	return bytes.NewReader(b.payload), zone, release, nil
}
