package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPairPromptTimeoutAndLegacyIsolation(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, legacyCredName)
	oldBytes := []byte("legacy fixture")
	if err := os.WriteFile(old, oldBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCredential(dir, time.Now()); !errors.Is(err, errLegacyCredential) {
		t.Fatal("legacy credential was considered eligible")
	}
	api := fixtureAPI()
	calls := 0
	expires := time.Now().UTC().Add(300 * time.Millisecond)
	api.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/node/device/start" || r.Header.Get("Origin") != origin || r.Header.Get("Authorization") != "" {
			t.Fatal("pairing used an unexpected operation or existing credential")
		}
		raw, _ := json.Marshal(deviceStart{"ndev_" + strings.Repeat("a", 48), "ABCDE-12345", verificationURI, expires, 5})
		return mockResp(http.StatusCreated, string(raw)), nil
	})
	var prompt PairingPrompt
	err := pairWithPrompt(context.Background(), api, dir, "Fixture", version, func(p PairingPrompt) { prompt = p })
	if err == nil || calls != 1 || prompt.UserCode != "ABCDE-12345" || !prompt.ExpiresAt.Equal(expires) || !prompt.LocalDeadline.Equal(expires) {
		t.Fatal("pairing deadline did not reach the UI or allowed polling after expiry")
	}
	if _, err := os.Stat(filepath.Join(dir, credName)); !os.IsNotExist(err) {
		t.Fatal("timeout created a new credential")
	}
	if raw, err := os.ReadFile(old); err != nil || string(raw) != string(oldBytes) {
		t.Fatal("legacy file was changed")
	}
}

func TestCredentialOriginEnvelopeRejectsCopiedAndLegacyRecord(t *testing.T) {
	dir := t.TempDir()
	for _, alternate := range []string{"https://43.142.18.248:18443", "", "https://other-fixture.invalid"} {
		raw, err := json.Marshal(storedCredential{credential: testCred(), Origin: alternate, Profile: filepath.Base(dir)})
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := protect(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, credName), sealed, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = loadCredential(dir, time.Now()); !errors.Is(err, errCredential) {
			t.Fatal("credential from another origin loaded under the current profile")
		}
	}
}

func TestCredentialCopiedBetweenWindowsProfilesIsRejected(t *testing.T) {
	base := t.TempDir()
	paired, other := filepath.Join(base, "paired"), filepath.Join(base, "other")
	for _, dir := range []string{paired, other} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveCredential(paired, testCred()); err != nil {
		t.Fatal(err)
	}
	buf, err := os.ReadFile(filepath.Join(paired, credName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, credName), buf, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCredential(other, time.Now()); !errors.Is(err, errCredential) {
		t.Fatal("another profile accepted a copied credential")
	}
}
