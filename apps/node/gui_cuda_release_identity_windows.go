//go:build windows && amd64 && aetherhub_node_gui && aetherhub_node_cuda_release

package main

import (
	"strconv"
	"strings"
)

const (
	guiWindowCaption     = "AetherHub Node · Windows CUDA"
	guiProfileDirectory  = "AetherHubNodeCUDA"
	guiLifetimeDirectory = guiProfileDirectory
	guiCUDAExecutable    = "AetherHubNode-CUDA.exe"
)

// These are frozen by the reviewed build arguments, not environment or disk.
// A compile-only shell with no reviewed media cannot start the CUDA worker.
var cudaReleaseMediaContract string
var cudaInventorySHA, cudaInventoryFiles = cudaReleaseMediaPin()

func cudaReleaseMediaPin() (string, int) {
	value, prefixed := strings.CutPrefix(cudaReleaseMediaContract, "aetherhub-cuda-media-v1:")
	value, terminated := strings.CutSuffix(value, ":end")
	pin, count, separated := strings.Cut(value, ":")
	if !prefixed || !terminated || !separated {
		return "", 0
	}
	n, _ := strconv.Atoi(count)
	return pin, n
}
