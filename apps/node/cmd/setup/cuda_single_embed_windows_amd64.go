//go:build aetherhub_maintained_windows && aetherhub_gpu_setup_gui && aetherhub_cuda_single_setup && aetherhub_cuda_single_bundle

package main

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"strings"
)

// Only the private reproducible builder stages this exact bounded inventory.
//
//go:embed single-bundle.zip
var cudaSingleArchive []byte

func init() {
	if len(cudaSingleArchive) == 0 || len(cudaSingleArchive) > 10<<20 {
		return
	}
	z, err := zip.NewReader(bytes.NewReader(cudaSingleArchive), int64(len(cudaSingleArchive)))
	if err != nil || len(z.File) != cudaEmbeddedEntryCount {
		return
	}
	var total uint64
	seen := map[string]bool{}
	for _, f := range z.File {
		name := strings.ToLower(f.Name)
		if seen[name] || !safeRelative(f.Name) || f.NonUTF8 || f.Flags&1 != 0 || !f.Mode().IsRegular() ||
			(f.Method != zip.Store && f.Method != zip.Deflate) || f.UncompressedSize64 == 0 || f.UncompressedSize64 > 8<<20 ||
			f.UncompressedSize64 > (28<<20)-total {
			return
		}
		seen[name] = true
		total += f.UncompressedSize64
	}
	cudaSingleEmbedded = z
}
