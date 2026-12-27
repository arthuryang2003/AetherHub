package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBaseForgetAndExplicitLocalRebindScratch(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir, err := privateDirNamed(endpointDirectory(guiProfileDirectory))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, credName)
	c := testCred()
	if err := saveCredential(dir, c); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "keep-this.txt")
	if err := os.WriteFile(other, []byte("unrelated fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := guiForgetLocal(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled action should not touch the file")
	}
	lock, err := localNodeLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	blocked := guiForgetLocal(context.Background())
	_ = lock.Close()
	if !errors.Is(blocked, errBaseBusy) {
		t.Fatal("active worker did not prevent local removal", blocked)
	}
	if got, err := loadCredential(dir, time.Now()); err != nil || got != c {
		t.Fatal("unapproved removal changed the fixture credential")
	}
	if err := guiForgetLocal(context.Background()); err != nil {
		t.Fatal("explicit local removal failed", err)
	}
	if got, err := guiLocalStatus(); err != nil || got != "unpaired" {
		t.Fatal("local status not refreshed after removal")
	}
	if got, err := os.ReadFile(other); err != nil || string(got) != "unrelated fixture" {
		t.Fatal("local removal affected an unrelated file")
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old fixture path still exists after removal")
	}
	// A new pairing requires a separate explicit approval; simulate only its
	// authenticated DPAPI commit, never call a remote pairing endpoint in QA.
	c.Token = "nkey_0123456789abcdef0123456789abcdef0123456789abcdef"
	if err := saveCredential(dir, c); err != nil {
		t.Fatal("new separately approved credential could not be stored", err)
	}
	if got, err := loadCredential(dir, time.Now()); err != nil || got != c {
		t.Fatal("new synthetic credential could not be read")
	}
}

func TestBaseForgetInvalidCredentialButNotOtherObjects(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir, err := privateDirNamed(endpointDirectory(guiProfileDirectory))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, credName)
	if err := os.WriteFile(p, []byte("damaged credential fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if status, err := guiLocalStatus(); status != "" || !errors.Is(err, errCredential) {
		t.Fatal("corrupt data appeared paired")
	}
	if err := guiForgetLocal(context.Background()); err != nil {
		t.Fatal("corrupt data could not be explicitly removed", err)
	}
	if err := guiForgetLocal(context.Background()); err != nil {
		t.Fatal("exact absence is not idempotent", err)
	}
	if err := os.Mkdir(p, 0700); err != nil {
		t.Fatal(err)
	}
	if err := guiForgetLocal(context.Background()); !errors.Is(err, errCredential) {
		t.Fatal("unexpected directory accepted for removal", err)
	}
	if i, err := os.Stat(p); err != nil || !i.IsDir() {
		t.Fatal("unrelated directory removed", err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other-node-file.txt")
	if err := os.WriteFile(other, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, p); err != nil {
		t.Fatal("hardlink fixture unavailable", err)
	}
	if err := guiForgetLocal(context.Background()); !errors.Is(err, errCredential) {
		t.Fatal("hardlink accepted for removal", err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "keep me" {
		t.Fatal("refused object was changed")
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "keep me" {
		t.Fatal("linked name was changed")
	}
}
