package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const baseGUIVersion = "0.2.1-base"

var errBaseBusy = errors.New("a local Node operation is active or its lock is unavailable")
var errBaseTelemetryUnavailable = errors.New("remote telemetry is not supported by this release")
var errCUDAPreflight = errors.New("CUDA worker stopped before network startup")

func init() { guiLifetimeLock = guiAcquireLifetime }

// The base GUI speaks the existing pairing/CPU protocol. Its distinct client
// version is informational; it never probes or advertises a GPU capability.
func baseAPI() *apiClient {
	api := newAPI()
	api.http.Transport.(*http.Transport).Proxy = nil
	return api
}

func guiLocalStatus() (string, error) {
	dir, err := privateDirNamed(guiProfileDirectory)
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
	return guiExclusive(func(dir string) error {
		return pairWithCode(ctx, baseAPI(), dir, name, guiPairVersion, showCode)
	})
}

func guiRun(ctx context.Context, sendTelemetry bool, out io.Writer) error {
	// Do not send capability-guessing fields or silently accept an unsupported
	// consent setting. The explicit local-only measurement action is separate.
	if sendTelemetry {
		return errBaseTelemetryUnavailable
	}
	if guiCUDAProfile {
		return errMedia // this profile never offers CPU work
	}
	if out == nil {
		out = io.Discard
	}
	return guiExclusive(func(dir string) error {
		c, err := loadCredential(dir, time.Now())
		if err != nil {
			return err
		}
		return runNodeMode(ctx, baseAPI(), c, out, "", nil, true)
	})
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
		return forgetCredential(dir)
	})
}

func guiExclusive(fn func(string) error) error {
	dir, err := privateDirNamed(guiProfileDirectory)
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
	dir, err := privateDirNamed(guiLifetimeDirectory)
	if err != nil {
		return nil, err
	}
	lock, err := lockWindowsNodeFile(dir, "base-lifecycle.lock")
	if err != nil {
		return nil, errBaseBusy
	}
	return lock, nil
}
