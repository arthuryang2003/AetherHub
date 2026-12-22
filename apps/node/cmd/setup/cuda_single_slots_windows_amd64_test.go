//go:build windows && amd64 && aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func newCudaSlotFixture(t *testing.T) (cudaSlots, string, string, *int) {
	t.Helper()
	local := t.TempDir()
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	calls := new(int)
	s := cudaSlots{Base: filepath.Join(local, "AetherHub", "CUDA"), Release: a}
	s.Verify = func(path, release string) error {
		if release != a && release != b {
			return errors.New("no synthetic review")
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		if len(entries) != 2 || entries[0].Name() != cudaSlotWorker || entries[1].Name() != "local-media" {
			return errors.New("nonmatching synthetic slot inventory")
		}
		media := filepath.Join(path, "local-media")
		entries, err = os.ReadDir(media)
		if err != nil || len(entries) != 1 || entries[0].Name() != "engine.txt" {
			return errors.New("nonmatching synthetic media inventory")
		}
		for _, file := range []string{filepath.Join(path, cudaSlotWorker), filepath.Join(media, "engine.txt")} {
			data, err := os.ReadFile(file)
			if err != nil || string(data) != release {
				return fmt.Errorf("nonmatching synthetic hash for %q: %v", file, err)
			}
		}
		return nil
	}
	s.Prepare = func(stage string) error { return makeCudaFixture(stage, a, calls) }
	return s, a, b, calls
}

func makeCudaFixture(stage, release string, calls *int) error {
	(*calls)++
	if !strings.HasPrefix(filepath.Base(stage), ".ah-") || len(filepath.Base(stage)) != 28 {
		return errors.New("not an actual private staging path")
	}
	media := filepath.Join(stage, "local-media")
	if err := os.Mkdir(media, 0700); err != nil {
		return err
	}
	for _, path := range []string{filepath.Join(stage, cudaSlotWorker), filepath.Join(media, "engine.txt")} {
		if err := os.WriteFile(path, []byte(release), 0600); err != nil {
			return err
		}
	}
	return nil
}

func requireCudaState(t *testing.T, s cudaSlots, active, previous cudaSlotRef) {
	t.Helper()
	got, err := s.readState()
	if got != (cudaSlotState{active, previous}) || err != nil {
		t.Fatalf("record = %#v (%v), want active %#v, previous %#v", got, err, active, previous)
	}
}

func TestCudaSlotInstallUpdateRollbackUninstall(t *testing.T) {
	s, a, b, prepareCalls := newCudaSlotFixture(t)
	local := filepath.Dir(filepath.Dir(s.Base))
	first := cudaSlotRef{"A", a}
	second := cudaSlotRef{"B", b}
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	requireCudaState(t, s, first, cudaSlotRef{})
	v2 := s
	v2.Release = b
	v2.Prepare = func(stage string) error { return makeCudaFixture(stage, b, prepareCalls) }
	if err := v2.Install(); err != nil {
		t.Fatal(err)
	}
	requireCudaState(t, v2, second, first)
	if err := v2.Rollback(); err == nil {
		t.Fatal("wrong terms/release authorized rollback")
	}
	if err := s.Launch(func(string) error { t.Fatal("wrong release launched"); return nil }); err == nil {
		t.Fatal("an older installer launched the current release")
	}
	oldVerifier := s.Verify
	s.Verify = func(path, release string) error {
		if release != a {
			return errors.New("older installer deliberately has no inventory for newer release")
		}
		return oldVerifier(path, release)
	}
	if err := s.Rollback(); err != nil {
		t.Fatal(err)
	}
	requireCudaState(t, s, first, second)
	if err := s.Uninstall(); err == nil {
		t.Fatal("older installer deleted or ignored an unreviewed previous release")
	}
	requireCudaState(t, s, first, second)
	s.Verify = oldVerifier
	if err := s.Launch(func(path string) error {
		if path != filepath.Join(s.Base, "A", cudaSlotWorker) {
			return fmt.Errorf("starter used %q", path)
		}
		lock, err := cudaExclusiveFile(filepath.Join(local, "AetherHubNode"), "base-lifecycle.lock")
		if err != nil {
			return fmt.Errorf("starter retained worker lifetime lock: %w", err)
		}
		defer lock.Close()
		if err := os.WriteFile(path, []byte("would replace worker"), 0600); err == nil {
			return errors.New("exact worker wasn't pinned while invoking starter")
		}
		if lock, err := cudaExclusiveFile(s.Base, cudaSlotLock); err == nil {
			_ = lock.Close()
			return errors.New("starter did not retain CUDA transaction exclusion")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(local, "AetherHubNode", "credential")
	unrelated := filepath.Join(s.Base, "unrelated.txt")
	for _, p := range []string{credential, unrelated} {
		if err := os.WriteFile(p, []byte("retain"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Uninstall(); err != nil {
		t.Fatal(err)
	}
	requireCudaState(t, s, cudaSlotRef{}, cudaSlotRef{})
	for _, name := range []string{"A", "B"} {
		if _, err := os.Lstat(filepath.Join(s.Base, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("selected owned slot still present: %v", err)
		}
	}
	for _, p := range []string{credential, unrelated} {
		if got, err := os.ReadFile(p); err != nil || string(got) != "retain" {
			t.Fatalf("uninstall touched unrelated content: %q %v", got, err)
		}
	}
	if *prepareCalls != 2 {
		t.Fatalf("unexpected Prepare calls: %d", *prepareCalls)
	}
}

func TestCudaSlotInstallFaultsKeepActive(t *testing.T) {
	s, a, _, calls := newCudaSlotFixture(t)
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	first := cudaSlotRef{"A", a}
	cfg := filepath.Join(filepath.Dir(filepath.Dir(s.Base)), "AetherHubNode")
	// Match the runtime's plain Win32 open, rather than taking both sides of
	// the exclusion through the installer's own extended-path helper.
	p, err := syscall.UTF16PtrFromString(filepath.Join(cfg, "base-lifecycle.lock"))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock != syscall.InvalidHandle {
			_ = syscall.CloseHandle(lock)
		}
	}()
	if err := s.Install(); err == nil {
		t.Fatal("install proceeded while worker lifetime was held")
	}
	if err := syscall.CloseHandle(lock); err != nil {
		t.Fatal(err)
	}
	lock = syscall.InvalidHandle
	if *calls != 1 {
		t.Fatal("busy install unexpectedly prepared dependencies")
	}
	fault := errors.New("injected preflight fault")
	attempt := s
	checked := []string{}
	attempt.Preflight = func(path string) error {
		checked = append(checked, path)
		if strings.HasPrefix(filepath.Base(path), ".ah-") {
			return fault
		}
		return nil
	}
	if err := attempt.Install(); !errors.Is(err, fault) {
		t.Fatalf("preflight fault not propagated: %v", err)
	}
	if len(checked) != 2 || checked[0] != filepath.Join(s.Base, "B") || filepath.Dir(checked[1]) != s.Base || *calls != 1 {
		t.Fatalf("wrong live preflight paths or prepared after rejection: %q, %d", checked, *calls)
	}
	attempt = s
	attempt.Prepare = func(stage string) error {
		if err := makeCudaFixture(stage, a, calls); err != nil {
			return err
		}
		return errors.New("injected incomplete preparation")
	}
	if err := attempt.Install(); err == nil {
		t.Fatal("failure during Prepare published a slot")
	}
	requireCudaState(t, s, first, cudaSlotRef{})
	// Keep a Windows read handle denying delete to fail exactly the active
	// record's atomic replacement, not staging or final inventory verification.
	record, release, err := guarded(filepath.Join(s.Base, cudaSlotRecord), false)
	if err != nil {
		t.Fatal(err)
	}
	_ = record
	if err := s.Install(); err == nil {
		t.Fatal("blocked active record was unexpectedly replaced")
	}
	release()
	requireCudaState(t, s, first, cudaSlotRef{})
	if _, err := os.Stat(filepath.Join(s.Base, "B")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unpublished owned slot was not reclaimed: %v", err)
	}
	if err := s.Install(); err != nil {
		t.Fatalf("failed publication should allow retry: %v", err)
	}
	if err := s.Install(); err != nil {
		t.Fatalf("known inactive slot should be reusable: %v", err)
	}
	requireCudaState(t, s, first, cudaSlotRef{"B", a})
}

func TestCudaSlotRejectsUnownedOrTampered(t *testing.T) {
	s, a, _, calls := newCudaSlotFixture(t)
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	first := cudaSlotRef{"A", a}
	extra := filepath.Join(s.Base, "B")
	if err := os.Mkdir(extra, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extra, "unknown"), []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if s.Install() == nil || *calls != 1 {
		t.Fatal("would overwrite unowned inactive slot")
	}
	if got, err := os.ReadFile(filepath.Join(extra, "unknown")); err != nil || string(got) != "untouched" {
		t.Fatalf("unowned inactive content changed: %q %v", got, err)
	}
	worker := filepath.Join(s.Base, "A", cudaSlotWorker)
	outside := filepath.Join(filepath.Dir(filepath.Dir(s.Base)), "external.txt")
	if err := os.Link(worker, outside); err != nil {
		t.Fatal(err)
	}
	start := func(string) error { t.Fatal("unsafe start invoked"); return nil }
	if s.Launch(start) == nil || s.Uninstall() == nil {
		t.Fatal("hardlinked worker accepted")
	}
	if err := os.Remove(outside); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Base, "A", "unexpected"), []byte("leave"), 0600); err != nil {
		t.Fatal(err)
	}
	if s.Launch(start) == nil || s.Uninstall() == nil {
		t.Fatal("unowned extra in slot accepted")
	}
	requireCudaState(t, s, first, cudaSlotRef{})
}

func TestCudaSlotRejectsUnprotectedExistingBase(t *testing.T) {
	s, _, _, calls := newCudaSlotFixture(t)
	if err := os.MkdirAll(s.Base, 0700); err != nil {
		t.Fatal(err)
	}
	unknown := filepath.Join(s.Base, "unrelated")
	if err := os.WriteFile(unknown, []byte("retain"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Install(); err == nil || *calls != 0 {
		t.Fatal("accepted a pre-existing CUDA base without the protected private DACL")
	}
	if data, err := os.ReadFile(unknown); err != nil || string(data) != "retain" {
		t.Fatalf("changed unrelated directory content: %q, %v", data, err)
	}
}

func TestCudaSlotRefusesNoncanonicalRecords(t *testing.T) {
	r := strings.Repeat("1", 64)
	for _, invalid := range []cudaSlotState{
		{},
		{Active: cudaSlotRef{"..", r}},
		{Active: cudaSlotRef{"a", r}},
		{Active: cudaSlotRef{"A", strings.Repeat("C", 64)}},
		{Active: cudaSlotRef{"A", r}, Previous: cudaSlotRef{"A", r}},
		{Active: cudaSlotRef{"A", r}, Previous: cudaSlotRef{`A\other`, r}},
	} {
		if _, err := decodeCudaSlots(encodeCudaSlots(invalid)); err == nil {
			t.Fatalf("accepted malformed CUDA record: %#v", invalid)
		}
	}
	valid := encodeCudaSlots(cudaSlotState{Active: cudaSlotRef{"A", r}})
	for _, extra := range []string{"\n", "\x00", "\r", "  "} {
		if _, err := decodeCudaSlots(valid + extra); err == nil {
			t.Fatal("accepted trailing garbage")
		}
	}
}

func TestCudaSlotKeepsOriginAndDoesNotFallBack(t *testing.T) {
	s, a, _, calls := newCudaSlotFixture(t)
	origin := "[ZoneTransfer]\r\nZoneId=3\r\n"
	s.Prepare = func(stage string) error {
		if err := makeCudaFixture(stage, a, calls); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(stage, cudaSlotWorker)+":Zone.Identifier", []byte(origin), 0600)
	}
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(s.Base, "B", cudaSlotWorker)
	if got, err := os.ReadFile(worker + ":Zone.Identifier"); err != nil || string(got) != origin {
		t.Fatalf("Windows origin metadata changed: %q %v", got, err)
	}
	unknown := worker + ":unowned"
	if err := os.WriteFile(unknown, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if s.Launch(func(string) error { t.Fatal("should not launch a fallback"); return nil }) == nil || s.Uninstall() == nil {
		t.Fatal("active slot carrying an unowned stream was used")
	}
	if got, err := os.ReadFile(unknown); err != nil || string(got) != "keep" {
		t.Fatalf("unowned alternate data was changed: %q %v", got, err)
	}
	requireCudaState(t, s, cudaSlotRef{"B", a}, cudaSlotRef{"A", a})
	if err := s.Rollback(); err != nil {
		t.Fatalf("explicit reviewed rollback must leave the damaged other slot alone: %v", err)
	}
	requireCudaState(t, s, cudaSlotRef{"A", a}, cudaSlotRef{"B", a})
	if got, err := os.ReadFile(unknown); err != nil || string(got) != "keep" {
		t.Fatalf("rollback touched the non-selected slot: %q %v", got, err)
	}
}

func TestCudaSlotVerifiedLongPathsAtStageAndFinal(t *testing.T) {
	s, a, _, calls := newCudaSlotFixture(t)
	// Synthetic nested media path exceeds legacy MAX_PATH in both locations.
	// Never feed extended namespace paths in through the public Base field.
	rel := filepath.Join("local-media", strings.Repeat("w", 80), strings.Repeat("h", 80), strings.Repeat("l", 80)+".txt")
	// This longest relative path was measured from the approved media inventory;
	// its fixture content is synthetic and never run.
	longest := filepath.FromSlash("local-media/python/Lib/site-packages/numpy-2.5.5.dist-info/licenses/numpy/_core/src/npysort/x86-simd-sort/LICENSE.md")
	checked := map[string]int{}
	s.Preflight = func(path string) error {
		checked[path]++
		if len(syscall.StringToUTF16(filepath.Join(path, rel))) <= 260 {
			return errors.New("long-path fixture does not exercise MAX_PATH")
		}
		if len(syscall.StringToUTF16(filepath.Join(path, longest))) > 260 {
			return errors.New("longest approved relative path exceeds actual stage/final path budget")
		}
		return nil
	}
	s.Prepare = func(stage string) error {
		if checked[stage] != 1 || checked[filepath.Join(s.Base, "A")] != 1 {
			return errors.New("did not see actual staging and final path preflight")
		}
		if err := makeCudaFixture(stage, a, calls); err != nil {
			return err
		}
		for _, name := range []string{longest, rel} {
			p := filepath.Join(stage, name)
			if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
				return err
			}
			if err := os.WriteFile(p, []byte(a), 0600); err != nil {
				return err
			}
		}
		return nil
	}
	s.Verify = func(slot, release string) error {
		for _, name := range []string{longest, rel} {
			p := filepath.Join(slot, name)
			f, releaseFile, err := guarded(p, false)
			if err != nil {
				return err
			}
			defer releaseFile()
			got := make([]byte, len(release))
			if _, err := f.Read(got); err != nil || string(got) != release {
				return errors.New("long resource does not match reviewed fixture")
			}
		}
		return nil
	}
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	if err := s.Uninstall(); err != nil {
		t.Fatal(err)
	}
}

func TestCudaSlotRejectsRecordHardlinks(t *testing.T) {
	s, _, _, _ := newCudaSlotFixture(t)
	if err := s.Install(); err != nil {
		t.Fatal(err)
	}
	r := filepath.Join(s.Base, cudaSlotRecord)
	hardlink := filepath.Join(filepath.Dir(filepath.Dir(s.Base)), "external-record")
	if err := os.Link(r, hardlink); err != nil {
		t.Fatal(err)
	}
	if s.Launch(func(string) error { t.Fatal("hardlinked record launched"); return syscall.EINVAL }) == nil || s.Uninstall() == nil {
		t.Fatal("hardlinked activation record accepted")
	}
}
