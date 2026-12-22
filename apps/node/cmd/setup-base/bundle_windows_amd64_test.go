//go:build windows && amd64

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const syntheticTerms = "仅用于隔离测试；不得分发。\nInternal QA only; not public terms.\nInstallation does not launch the app or accept GPU work.\n"

func testBundleManifest(terms, payload []byte, profile string) []byte {
	return fmt.Appendf(nil, `{"version":"0.2.1","profile":%q,"terms_version":"fixture-1","terms_sha256":"%x","payload_sha256":"%x","payload_size":%d}`, profile, sha256.Sum256(terms), sha256.Sum256(payload), len(payload))
}

func TestBundleRejectsUnavailableAndDecline(t *testing.T) {
	if c, err := bundledCommand(nil, "install", false); !errors.Is(err, errBundleConsent) || c.bundle != nil {
		t.Fatal("decline produced an installation command")
	}
	if c, err := bundledCommand(nil, "install", true); !errors.Is(err, errBundleUnavailable) || c.bundle != nil {
		t.Fatal("invalid package did not fail closed")
	}
	for _, data := range [][]byte{nil, []byte("  \n"), {0xff}, {0xef, 0xbb, 0xbf, 'a'}, {'a', 0}, []byte("a\u202ez"), make([]byte, maxBundleTerms+1)} {
		if validTerms(data) {
			t.Fatal("invalid or unreadable terms accepted")
		}
	}
	if !validTerms([]byte(syntheticTerms)) {
		t.Fatal("bounded exact UTF-8 terms rejected")
	}
}

func TestBundleExactTermsAndPinnedInstallScratch(t *testing.T) {
	pkg := os.Getenv("SETUP_BASE_TEST_REAL_GUI")
	if pkg == "" {
		t.Skip("no separate runtime GUI candidate supplied")
	}
	payload, err := os.ReadFile(pkg)
	if err != nil {
		t.Fatal(err)
	}
	terms := []byte(syntheticTerms)
	m := testBundleManifest(terms, payload, "base")
	bundle, err := verifiedBundle(m, terms, payload)
	if err != nil || bundle.review.Version != "0.2.1" || bundle.review.TermsVersion != "fixture-1" || bundle.review.Terms != syntheticTerms || bundle.review.TermsSHA256 != fmt.Sprintf("%x", sha256.Sum256(terms)) {
		t.Fatal("exact embedded consent was not bound to exact terms", err)
	}
	modified := append([]byte(nil), payload...)
	modified[len(modified)-1] ^= 1
	for _, tc := range []struct{ m, text, exe []byte }{
		{m, append([]byte{}, terms[:len(terms)-1]...), payload},
		{m, terms, modified},
		{testBundleManifest(terms, payload, "cuda"), terms, payload},
		{append(m[:len(m):len(m)], []byte(" {}")...), terms, payload},
	} {
		if _, err := verifiedBundle(tc.m, tc.text, tc.exe); !errors.Is(err, errBundleUnavailable) {
			t.Fatal("modified inputs did not fail closed")
		}
	}
	base := t.TempDir()
	store := &testLoginStore{}
	if c, err := bundledCommand(bundle, "install", false); !errors.Is(err, errBundleConsent) || c.bundle != nil || c.termsSHA256 != "" {
		t.Fatal("decline of valid terms yielded mutation arguments")
	}
	if entries, err := os.ReadDir(base); err != nil || len(entries) != 0 || store.writes+store.drops != 0 {
		t.Fatal("unapproved operation affected clean fixture")
	}
	c, err := bundledCommand(bundle, "install", true)
	if err != nil || c.pkg != "" || c.termsSHA256 != bundle.review.TermsSHA256 {
		t.Fatal("confirmed input not pinned to embedded exact release", err)
	}
	bad := c
	bad.termsSHA256 = "changed"
	if r, _, closePackage, err := openEmbeddedPackage(bad); !errors.Is(err, errBundleConsent) || r != nil || closePackage != nil {
		t.Fatal("invalid terms binding opened bundle payload")
	}
	exe, err := applyWithLogin(base, c, store)
	if err != nil || exe != filepath.Join(base, "AetherHub", "NodeBaseApp", exeName) || store.present {
		t.Fatal("clean scratch bundled install failed", err)
	}
	assertPin(t, exe, bundle.pin)
	if _, err := applyWithLogin(base, command{operation: "uninstall"}, store); err != nil {
		t.Fatal("uninstall required irrelevant consent", err)
	}
}
