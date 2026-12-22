package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxArchiveEntries = 18000
	maxArchiveBytes   = 300 << 20
	maxArchiveFile    = 80 << 20
)

// Use an intentionally narrow portable subset; reject Win32 aliases, device
// names, stream syntax, backslashes, and paths altered by normalization.
func safeRelative(name string) bool {
	if len(name) == 0 || len(name) > 240 {
		return false
	}
	parts := strings.Split(name, "/")
	if len(parts) > 20 {
		return false
	}
	for _, p := range parts {
		if len(p) == 0 || len(p) > 120 || p[0] == ' ' || p[len(p)-1] == ' ' || p[len(p)-1] == '.' {
			return false
		}
		for _, c := range p {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-+@,=() ", c)) {
				return false
			}
		}
		base, _, _ := strings.Cut(p, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "COM0", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT0", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
			return false
		}
	}
	return true
}

type archiveName struct {
	name          string
	dir, explicit bool
}
type archivePlan struct {
	names   map[string]archiveName
	entries int
	bytes   uint64
}

func (p *archivePlan) add(name string, dir bool) error {
	if p.names == nil {
		p.names = make(map[string]archiveName)
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		part := strings.Join(parts[:i+1], "/")
		key := strings.ToLower(part)
		explicit := i == len(parts)-1
		isDir := !explicit || dir
		if prev, ok := p.names[key]; ok && (prev.name != part || !prev.dir || !isDir || prev.explicit && explicit) {
			return fmt.Errorf("conflicting archive path %q", part)
		}
		old := p.names[key]
		p.names[key] = archiveName{part, isDir, explicit || old.explicit}
		if len(p.names) > maxArchiveEntries {
			return fmt.Errorf("too many archive paths")
		}
	}
	return nil
}

// Extract only to a new directory inside the installer-owned private stage.
// Wheels are pinned Windows wheels with direct site-packages layouts; a wheel
// requiring relocation is not accepted by this installer.
func unpackArchive(src, dest string, wheel bool, p *archivePlan) error {
	z, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) == 0 || len(z.File) > maxArchiveEntries-p.entries {
		return fmt.Errorf("archive entry limit")
	}
	p.entries += len(z.File)
	for _, f := range z.File {
		dir := strings.HasSuffix(f.Name, "/")
		name := strings.TrimSuffix(f.Name, "/")
		if !safeRelative(name) || f.NonUTF8 || f.Flags&1 != 0 || f.Method != zip.Store && f.Method != zip.Deflate || (dir && (f.Mode().Type() != os.ModeDir || f.UncompressedSize64 != 0)) || (!dir && !f.Mode().IsRegular()) {
			return fmt.Errorf("invalid archive entry %q", f.Name)
		}
		first, _, _ := strings.Cut(strings.ToLower(name), "/")
		if wheel && (strings.HasSuffix(first, ".data") || strings.HasSuffix(first, ".pth")) {
			return fmt.Errorf("unsupported wheel layout %q", name)
		}
		if !allowedExpandedMember(filepath.Base(src), name, f.UncompressedSize64, wheel, dir) || f.UncompressedSize64 > maxArchiveBytes-p.bytes {
			return fmt.Errorf("archive expansion limit")
		}
		p.bytes += f.UncompressedSize64
		if err := p.add(name, dir); err != nil {
			return err
		}
	}
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		out := filepath.Join(dest, filepath.FromSlash(name))
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(out, 0700); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out), 0700); err != nil {
			return err
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		err = writeExact(out, r, int64(f.UncompressedSize64))
		closeErr := r.Close()
		if err != nil {
			return fmt.Errorf("archive file %q: %w", name, err)
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func allowedExpandedMember(archive, name string, size uint64, wheel, dir bool) bool {
	if size <= maxArchiveFile {
		return true
	}
	// The already SHA-verified maintained OpenCV wheel has exactly one
	// larger native module. Do not raise generic or aggregate limits.
	return windowsSystemSpeech && wheel && !dir && archive == "opencv_python_headless-5.1.0.95-cp37-abi3-win_amd64.whl" && name == "cv2/cv2.pyd" && size == 90035200
}

func writeExact(dst string, src io.Reader, size int64) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(src, size+1))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n != size {
		err = fmt.Errorf("unexpected length: got %d, expected %d", n, size)
	}
	if err != nil {
		_ = os.Remove(dst)
	}
	return err
}
