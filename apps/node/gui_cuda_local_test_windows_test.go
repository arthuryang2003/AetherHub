//go:build windows && amd64 && aetherhub_node_gui && aetherhub_node_internal_cuda && aetherhub_node_cuda_local_test

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalTestCUDAOriginAndTLS(t *testing.T) {
	const wantOrigin = "https://43.142.18.248:18443"
	if guiApprovalURL != wantOrigin+"/?node=pair" || verificationURI != guiApprovalURL || guiPairVersion != "0.2.0" {
		t.Fatal("reviewed approval URL and pairing version must not change")
	}
	api := baseAPI()
	transport := api.http.Transport.(*http.Transport)
	cfg := transport.TLSClientConfig
	if transport.Proxy != nil || cfg == nil || cfg.RootCAs != nil || cfg.InsecureSkipVerify || cfg.ServerName != "" || cfg.MinVersion < tls.VersionTLS12 || cfg.VerifyConnection != nil || cfg.VerifyPeerCertificate != nil {
		t.Fatal("expected direct transport using OS trust and standard host verification")
	}
	if api.http.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("GUI allowed an HTTP redirect")
	}
	api.http.Transport = fixtureHTTP(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != wantOrigin+"/api/node/device/start" {
			t.Fatalf("unexpected GUI API URL %s", r.URL)
		}
		return mockResp(http.StatusServiceUnavailable, ""), nil
	})
	if status, err := api.post(context.Background(), "/api/node/device/start", "", struct{}{}, nil); err != nil || status != http.StatusServiceUnavailable {
		t.Fatal("mocked pairing request did not use the expected transport", status, err)
	}
}

func TestLocalTestCUDAIsolatesCredentialsAndLifecycle(t *testing.T) {
	if !guiCUDAProfile || !strings.Contains(guiWindowCaption, "UNSIGNED LOCAL TEST") || !strings.Contains(guiWindowCaption, "DO NOT DISTRIBUTE") || guiCUDAExecutable != "AetherHubNode-CUDA-UnsignedLocalTest.exe" {
		t.Fatal("incorrect CUDA local-test identity")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	base, err := privateDir()
	if err != nil {
		t.Fatal(err)
	}
	baseLock, err := lockWindowsNodeFile(base, "base-lifecycle.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer baseLock.Close()
	localLock, err := guiAcquireLifetime()
	if err != nil {
		t.Fatal("test profile shared the installed lifecycle lock", err)
	}
	defer localLock.Close()
	if filepath.Base(filepath.Dir(localLock.Name())) != "AetherHubNodeCUDALocalTest" {
		t.Fatal("test lifecycle lock is not in the isolated profile")
	}
	other, err := guiAcquireLifetime()
	if other != nil {
		_ = other.Close()
	}
	if !errors.Is(err, errBaseBusy) {
		t.Fatal("test profile lifecycle lock must still be exclusive")
	}
	installed, err := privateDirNamed("AetherHubNodeInternalCUDA")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{base, installed} {
		if err := saveCredential(dir, testCred()); err != nil {
			t.Fatal(err)
		}
	}
	if status, err := guiLocalStatus(); err != nil || status != "unpaired" {
		t.Fatal("borrowed a credential from another profile", status, err)
	}
	local, err := privateDirNamed(guiProfileDirectory)
	if err != nil || saveCredential(local, testCred()) != nil {
		t.Fatal("could not prepare the isolated fixture credential", err)
	}
	if err := guiRunCUDA(context.Background(), io.Discard); !errors.Is(err, errCUDAPreflight) || !errors.Is(err, errMedia) {
		t.Fatal("standalone executable was not gated on verified CUDA media", err)
	}
	if err := guiForgetLocal(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(local, credName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("test credential was not removed", err)
	}
	for _, dir := range []string{base, installed} {
		if _, err := loadCredential(dir, time.Now()); err != nil {
			t.Fatal("forget changed another profile's credential", err)
		}
	}
}
