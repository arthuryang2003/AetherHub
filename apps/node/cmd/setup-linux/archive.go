package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxExpanded = 768 << 20
const maxMembers = 64000
const maxMember = 112 << 20

// Paths are archive-local POSIX names, with portable ASCII only. In particular,
// there is no extraction through absolute paths, parent traversal or links.
func safeName(name string) bool {
	if len(name) == 0 || len(name) > 280 {
		return false
	}
	parts := strings.Split(name, "/")
	if len(parts) > 24 {
		return false
	}
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || len(part) > 180 {
			return false
		}
		for _, c := range part {
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("._-+(),=@ ", c)) {
				return false
			}
		}
	}
	return true
}

type member struct {
	path          string
	dir, explicit bool
}
type limits struct {
	bytes   int64
	entries int
	seen    map[string]member
}

func (l *limits) reserve(name string, size int64, isDir bool) error {
	// This one non-stripped shared ELF has its exact size recorded from
	// the reviewed Astral archive; do not raise the generic file bound.
	knownPythonELF := name == "python/lib/libpython3.12.so.1.0" && size == 212894528 && !isDir
	if !safeName(name) || size < 0 || (size > maxMember && !knownPythonELF) || l.bytes+size > maxExpanded || l.entries >= maxMembers || isDir && size != 0 {
		return fmt.Errorf("invalid member or archive limit: %q", name)
	}
	if l.seen == nil {
		l.seen = map[string]member{}
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		exact := i == len(parts)-1
		prefix := strings.Join(parts[:i+1], "/")
		key := strings.ToLower(prefix)
		dir := !exact || isDir
		old, ok := l.seen[key]
		if ok && (old.path != prefix || !old.dir || !dir || old.explicit && exact) {
			return fmt.Errorf("archive path conflict: %q", prefix)
		}
		l.seen[key] = member{prefix, dir, exact || old.explicit}
		if len(l.seen) > maxMembers {
			return fmt.Errorf("archive path limit")
		}
	}
	l.bytes += size
	l.entries++
	return nil
}

func strictCopy(path string, r io.Reader, size int64, mode os.FileMode) (err error) {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if e != nil {
		return e
	}
	defer func() {
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	n, e := io.Copy(f, io.LimitReader(r, size+1))
	if e != nil {
		return e
	}
	if n != size {
		return fmt.Errorf("unexpected member length")
	}
	return nil
}

// Extract a regular-file-only, pre-authenticated input into an empty private
// stage. Do not honor original ownership, xattrs, suid or archive symlinks.
func unzip(src, dest, logicalPrefix string, cap *limits) error {
	z, e := zip.OpenReader(src)
	if e != nil {
		return e
	}
	defer z.Close()
	if len(z.File) == 0 || len(z.File) > maxMembers-cap.entries {
		return fmt.Errorf("empty or excessive zip inventory")
	}
	for _, f := range z.File {
		n := strings.TrimSuffix(f.Name, "/")
		dir := f.FileInfo().IsDir()
		first, _, _ := strings.Cut(strings.ToLower(n), "/")
		if !safeName(n) || dir != strings.HasSuffix(f.Name, "/") || !dir && !f.Mode().IsRegular() || f.Flags&1 != 0 || f.Method != zip.Deflate && f.Method != zip.Store || strings.HasSuffix(first, ".data") || strings.HasSuffix(first, ".pth") || f.NonUTF8 || f.UncompressedSize64 > maxMember {
			return fmt.Errorf("unsupported wheel member: %q", f.Name)
		}
		if e = cap.reserve(logicalPrefix+"/"+n, int64(f.UncompressedSize64), dir); e != nil {
			return e
		}
		path := filepath.Join(dest, filepath.FromSlash(n))
		if dir {
			if e = os.MkdirAll(path, 0700); e != nil {
				return e
			}
			continue
		}
		input, e := f.Open()
		if e != nil {
			return e
		}
		e = strictCopy(path, input, int64(f.UncompressedSize64), 0600)
		ce := input.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	}
	return nil
}

// The exact Astral archive also contains optional developer tools and terminfo
// aliases. Retain only the interpreter, shared runtime, standard library and
// notices. Never open a link target; python3 is a separate copy of the fixed,
// verified python3.12 ELF. The voice archive must be entirely link-free.
func retainedPython(n string) bool {
	for _, dir := range []string{"python/lib/python3.12", "python/licenses", "python/share/licenses"} {
		if n == dir || strings.HasPrefix(n, dir+"/") {
			return true
		}
	}
	switch n {
	case "python", "python/bin", "python/bin/python3.12", "python/lib", "python/lib/libpython3.12.so.1.0", "python/share", "python/LICENSE", "python/LICENSE.txt", "python/PYTHON.json":
		return true
	}
	return false
}

func tarBundle(src, dest, root string, cap *limits) error {
	r, e := os.Open(src)
	if e != nil {
		return e
	}
	defer r.Close()
	g, e := gzip.NewReader(r)
	if e != nil {
		return e
	}
	defer g.Close()
	lr := io.LimitReader(g, maxExpanded+int64(maxMembers)*1024+65536)
	t := tar.NewReader(lr)
	var count int
	for {
		h, e := t.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		n := strings.TrimSuffix(h.Name, "/")
		if !safeName(n) || (n != root && !strings.HasPrefix(n, root+"/")) || (n == root && h.Typeflag != tar.TypeDir) {
			return fmt.Errorf("invalid tar member: %q", h.Name)
		}
		if root == "python" {
			if !retainedPython(n) {
				continue
			}
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			return fmt.Errorf("link or special tar member: %q", h.Name)
		}
		if e = cap.reserve(n, h.Size, h.Typeflag == tar.TypeDir); e != nil {
			return e
		}
		count++
		p := filepath.Join(dest, filepath.FromSlash(n))
		if h.Typeflag == tar.TypeDir {
			if e = os.MkdirAll(p, 0700); e != nil {
				return e
			}
			continue
		}
		mode := os.FileMode(0600)
		if h.Mode&0100 != 0 {
			mode = 0700
		}
		if e = strictCopy(p, t, h.Size, mode); e != nil {
			return e
		}
	}
	if count == 0 {
		return fmt.Errorf("empty tar inventory")
	}
	if root == "python" {
		p := filepath.Join(dest, "python/bin/python3.12")
		in, e := os.Open(p)
		if e != nil {
			return e
		}
		defer in.Close()
		info, e := in.Stat()
		if e != nil || !info.Mode().IsRegular() || info.Mode()&0100 == 0 {
			return fmt.Errorf("missing verified interpreter ELF")
		}
		if e = strictCopy(filepath.Join(dest, "python/bin/python3"), in, info.Size(), 0700); e != nil {
			return e
		}
	}
	// Read the final gzip trailer; only normal tar zero padding may remain.
	var rest [8192]byte
	for {
		n, e := lr.Read(rest[:])
		for _, v := range rest[:n] {
			if v != 0 {
				return fmt.Errorf("trailing archive payload")
			}
		}
		if e == io.EOF {
			return nil
		}
		if e != nil {
			return e
		}
	}
}
