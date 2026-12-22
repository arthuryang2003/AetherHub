//go:build windows && aetherhub_node_gui && aetherhub_node_internal_cuda

package main

import (
	"context"
	"errors"
	"io"
	"time"
)

const (
	guiCUDAProfile   = true
	guiWindowCaption = "AetherHub Node · Windows CUDA 内部测试版"
	// Product/profile branding is independent of the exact existing Core wire gate.
	guiPairVersion      = version
	guiProfileDirectory = "AetherHubNodeInternalCUDA"
)

// Separate from pairing; this path does not construct an API client.
func guiCheckCUDA(ctx context.Context) error {
	return guiExclusive(func(string) error {
		path, closeKit, err := prepareCUDAMedia(ctx)
		if err != nil {
			return err
		}
		defer closeKit()
		return probeMedia(ctx, path)
	})
}

func guiRunCUDA(ctx context.Context, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	return guiExclusive(func(dir string) error {
		c, err := loadCredential(dir, time.Now())
		if err != nil {
			return errors.Join(errCUDAPreflight, err)
		}
		return runAfterCUDAPreflight(ctx, prepareCUDAMedia, probeMedia, func(ctx context.Context, path string) error {
			return runNodeProfile(ctx, baseAPI(), c, out, path, []string{gpuCapability}, false, true)
		})
	})
}

// No network callback can run before inventory, local probe and process cleanup
// are verified. A fresh probe is mandatory even after a successful GUI check.
func runAfterCUDAPreflight(ctx context.Context, prepare func(context.Context) (string, func(), error), probe func(context.Context, string) error, run func(context.Context, string) error) error {
	check, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := check.Err(); err != nil {
		return errors.Join(errCUDAPreflight, err)
	}
	path, closeKit, err := prepare(check)
	if err != nil {
		return errors.Join(errCUDAPreflight, err)
	}
	if closeKit == nil || path == "" {
		if closeKit != nil {
			closeKit()
		}
		return errors.Join(errCUDAPreflight, errMedia)
	}
	defer closeKit()
	if err := probe(check, path); err != nil {
		return errors.Join(errCUDAPreflight, err)
	}
	if err := check.Err(); err != nil {
		return errors.Join(errCUDAPreflight, err)
	}
	cancel()
	return run(ctx, path)
}
