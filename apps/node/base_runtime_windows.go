package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

const baseGUIVersion = "0.2.1-base"

var errBaseBusy = errors.New("a local Node operation is active or its lock is unavailable")
var errBaseTelemetryUnavailable = errors.New("remote telemetry is not supported by this release")
var desktopNode = newChatHost()

var errCUDAPreflight = errors.New("CUDA worker stopped before network startup")

func init() { guiLifetimeLock = guiAcquireLifetime }

// The base GUI speaks the existing pairing/CPU protocol. Its distinct client
// version is informational; it never probes or advertises a GPU capability.
func baseAPI() *apiClient { return newAPI() }

func guiLocalStatus() (string, error) {
	dir, err := privateDirNamed(endpointDirectory(guiProfileDirectory))
	if err != nil {
		return "", err
	}
	if _, err = os.Lstat(filepath.Join(dir, credName)); errors.Is(err, os.ErrNotExist) {
		return "unpaired", nil
	} else if err != nil {
		return "", errCredential
	}
	if _, err = loadCredential(dir, time.Now()); err != nil {
		return "", err
	}
	return "paired", nil
}

func guiPair(ctx context.Context, name string, showCode func(string)) error {
	if showCode == nil {
		return errUsage
	}
	return guiPairWithPrompt(ctx, name, func(prompt PairingPrompt) { showCode(prompt.UserCode) })
}

func guiPairWithPrompt(ctx context.Context, name string, showPrompt func(PairingPrompt)) error {
	return guiExclusive(func(dir string) error {
		if err := pairWithPrompt(ctx, baseAPI(), dir, name, guiPairVersion, showPrompt); err != nil {
			return err
		}
		desktopNode.resetIdentity()
		return nil
	})
}

// guiNeedsRePair reports an older local pairing without reading its contents.
func guiNeedsRePair() bool {
	dir, err := privateDirNamed(endpointDirectory(guiProfileDirectory))
	if err != nil {
		return false
	}
	if _, err = os.Lstat(filepath.Join(dir, credName)); !os.IsNotExist(err) {
		return false
	}
	_, err = os.Lstat(filepath.Join(dir, legacyCredName))
	return err == nil
}

func guiRunWithOptions(ctx context.Context, out io.Writer, storageOnly bool) error {
	if out == nil {
		out = io.Discard
	}
	if !storageOnly && guiCUDAProfile {
		return guiRunCUDA(ctx, out)
	}
	return guiExclusive(func(dir string) error {
		c, err := loadCredential(dir, time.Now())
		if err != nil {
			return err
		}
		return runNodeWithHost(ctx, baseAPI(), c, out, "", nil, true, false, storageOnly, desktopNode, dir)
	})
}

func guiClearChatHistory(ctx context.Context, confirmed bool) error {
	if !confirmed {
		return errChatAction
	}
	return guiExclusive(func(dir string) error {
		c, err := loadCredential(dir, time.Now())
		if err != nil {
			return err
		}
		return desktopNode.clearLocal(ctx, c, confirmed)
	})
}

func guiRun(ctx context.Context, sendTelemetry bool, out io.Writer) error {
	if sendTelemetry {
		return errBaseTelemetryUnavailable
	}
	if guiCUDAProfile {
		return errMedia
	}
	return guiRunWithOptions(ctx, out, false)
}

func guiLogout(ctx context.Context) error {
	return guiExclusive(func(dir string) error {
		c, err := loadCredential(dir, time.Now())
		if err != nil {
			return err
		}
		if err := action(ctx, baseAPI(), c, "logout"); err != nil {
			return err
		}
		if err := forgetCredential(dir); err != nil {
			return err
		}
		desktopNode.resetIdentity()
		return nil
	})
}

func guiExclusive(fn func(string) error) error {
	dir, err := privateDirNamed(endpointDirectory(guiProfileDirectory))
	if err != nil {
		return err
	}
	lock, err := localNodeLock(dir)
	if err != nil {
		return errBaseBusy
	}
	defer lock.Close()
	return fn(dir)
}

// The GUI holds this separate file exclusively, including when idle or pairing.
// Installed profiles share the existing installer lock; the standalone local
// test has its own lock. A Windows handle releases on process exit.
func guiAcquireLifetime() (*os.File, error) {
	dir, err := privateDirNamed(endpointDirectory(guiLifetimeDirectory))
	if err != nil {
		return nil, err
	}
	lock, err := lockWindowsNodeFile(dir, "base-lifecycle.lock")
	if err != nil {
		return nil, errBaseBusy
	}
	return lock, nil
}
