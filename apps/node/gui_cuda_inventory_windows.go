//go:build windows && aetherhub_node_gui && aetherhub_node_internal_cuda

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// Canonical manifest of activated seed and the five SHA-pinned archives from
// the maintained setup. Each line is lowercase SHA-256, two spaces, then the
// case-sensitive slash path relative to local-media; bytewise path sort, LF.
// The installer-authored python313._pth is included. No proof file from the
// installation directory, mutable config, or executable probe is trusted.
const cudaInventorySHA = "04af77c43fddffafedeba0fa40cd275430b7ad8fc93fbe7695afe74b83879fbf"
const cudaInventoryFiles = 1098

func prepareCUDAMedia(ctx context.Context) (string, func(), error) {
	self, err := os.Executable()
	if err != nil || !filepath.IsAbs(self) || filepath.Base(self) != "AetherHubNode-InternalCUDA.exe" {
		return "", nil, errMedia
	}
	root := filepath.Join(filepath.Dir(self), "local-media")
	release, err := verifyCUDAInventory(ctx, root, cudaInventorySHA, cudaInventoryFiles)
	if err != nil {
		return "", nil, err
	}
	return filepath.Join(root, "aetherhub-media.exe"), release, nil
}

func openCUDAItem(path string, directory bool) (*os.File, int64, error) {
	// Walk callers hold every parent and reject aliases before this exact open.
	// Extended local path syntax avoids Win32 legacy/MAX_PATH normalization.
	p, err := syscall.UTF16PtrFromString(`\\?\` + path)
	if err != nil {
		return nil, 0, errMedia
	}
	var share uint32 = syscall.FILE_SHARE_READ
	if directory {
		share |= syscall.FILE_SHARE_WRITE
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, share, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, 0, errMedia
	}
	var info syscall.ByHandleFileInformation
	kind, ke := syscall.GetFileType(h)
	if ke != nil || kind != syscall.FILE_TYPE_DISK || syscall.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || (!directory && info.NumberOfLinks != 1) {
		_ = syscall.CloseHandle(h)
		return nil, 0, errMedia
	}
	return os.NewFile(uintptr(h), path), int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow), nil
}

func safeCUDAComponent(value string) bool {
	if len(value) == 0 || len(value) > 120 || value[0] == ' ' || strings.HasSuffix(value, " ") || strings.HasSuffix(value, ".") {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-+@,=() ", c)) {
			return false
		}
	}
	return true
}

func verifyCUDAInventory(ctx context.Context, root, pin string, count int) (closeAll func(), retErr error) {
	if filepath.Base(root) != "local-media" || len(pin) != 64 || count < 1 || count > 3500 {
		return nil, errMedia
	}
	parents, err := holdCredentialParents(root)
	if err != nil {
		return nil, errMedia
	}
	var held []*os.File
	release := func() {
		for i := len(held) - 1; i >= 0; i-- {
			_ = held[i].Close()
		}
		parents()
	}
	defer func() {
		if retErr != nil {
			release()
		}
	}()
	files := make(map[string]string, count)
	seen := make(map[string]bool, count)
	var aggregateBytes int64
	buf := make([]byte, 256<<10)
	var visit func(string, string, int) error
	visit = func(dir, rel string, depth int) error {
		if depth > 20 || ctx.Err() != nil {
			return errMedia
		}
		reader, err := os.Open(dir)
		if err != nil {
			return errMedia
		}
		defer reader.Close()
		for {
			entries, readErr := reader.ReadDir(32)
			for _, item := range entries {
				if ctx.Err() != nil || len(seen) >= 4096 || !safeCUDAComponent(item.Name()) {
					return errMedia
				}
				name := rel + item.Name()
				fold := strings.ToLower(name)
				if seen[fold] || len(name) > 255 {
					return errMedia
				}
				seen[fold] = true
				path := filepath.Join(dir, item.Name())
				f, size, err := openCUDAItem(path, item.IsDir())
				if err != nil {
					return err
				}
				held = append(held, f)
				if item.IsDir() {
					if err := visit(path, name+"/", depth+1); err != nil {
						return err
					}
					continue
				}
				if size < 0 || size > 100<<20 || size > (320<<20)-aggregateBytes || len(files) == count {
					return errMedia
				}
				aggregateBytes += size
				fileHash := sha256.New()
				for remaining := size; remaining > 0; {
					if ctx.Err() != nil {
						return errMedia
					}
					n := min(int64(len(buf)), remaining)
					if _, err := io.ReadFull(f, buf[:n]); err != nil {
						return errMedia
					}
					_, _ = fileHash.Write(buf[:n])
					remaining -= n
				}
				files[name] = fmt.Sprintf("%x", fileHash.Sum(nil))
			}
			if readErr == io.EOF {
				return nil
			}
			if readErr != nil || len(entries) == 0 {
				return errMedia
			}
		}
	}
	if err := visit(root, "", 0); err != nil || ctx.Err() != nil || len(files) != count || files["aetherhub-media.exe"] == "" {
		return nil, errMedia
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	manifest := sha256.New()
	for _, name := range names {
		fmt.Fprintf(manifest, "%s  %s\n", files[name], name)
	}
	if fmt.Sprintf("%x", manifest.Sum(nil)) != pin {
		return nil, errMedia
	}
	// Preserve verified original files read-only for the entire probe / worker.
	// The setup creates this tree with a protected, private per-user DACL.
	return release, nil
}
