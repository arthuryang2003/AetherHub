// Linux-only private installer scaffold. No network, root actions, package
// manager, host PATH lookup, or GPU probe. Keep the CLI disabled until all
// component acquisition paths have an approved immutable lock.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var seedManifestSHA string // linked only by reviewed Linux packer gate
var errLocked = errors.New("Linux media setup unavailable: exact package-local interpreter, wheels and eSpeak runtime must all be reviewed; nothing was activated")

type pin struct {
	name string
	size int64
	sha  string
}
type config struct {
	python pin
	wheels []pin
	voice  pin
}

// Do not populate voice or optional asset pins from user arguments or local
// unverified binaries. Media Assets owns approval of the target ABI and voice.
var reviewed = config{
	python: pin{"cpython-3.12.10+20250409-x86_64-unknown-linux-gnu-install_only.tar.gz", 66393557, "e9cf6f7da499a4400ba30ae1da8f7ef25ce97827bd8c1084717aa05438035186"},
	wheels: []pin{
		{"numpy-1.26.4-cp312-cp312-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", 17950613, "675d61ffbfa78604709862923189bad94014bef562cc35cf61d3a07bba02a7ed"},
		{"opencv_python_headless-4.10.0.84-cp37-abi3-manylinux_2_17_x86_64.manylinux2014_x86_64.whl", 49858781, "377d08a7e48a1405b5e84afcbe4798464ce7ee17081c1c23619c8b398ff18295"},
		{"pillow-11.3.0-cp312-cp312-manylinux2014_x86_64.manylinux_2_17_x86_64.whl", 7644652, "67172f2944ebba3d4a7b54f2e95c786a3a50c21b88456329314caaa28cda70f6"},
		{"tqdm-4.67.1-py3-none-any.whl", 78540, "26445eca388f82e72884e0d580d5464cd801a3ea01e63e5601bdff9ba6a48de2"},
	},
}

var seedInventory = []string{"NOTICE.md", "aetherhub-media", "engine/assets/avatar.json", "engine/engine.py", "engine/sidecar.py", "engine/upstream/LICENSE", "engine/upstream/avatars/base_avatar.py", "engine/upstream/registry.py", "engine/upstream/tts/base_tts.py", "engine/upstream/utils/image.py", "engine/upstream/utils/logger.py", "notes/LINUX.md", "notes/NODE_SIDECAR.md", "notes/UPSTREAM.md", "renderer/avatar"}

func goodSHA(s string) bool {
	_, e := hex.DecodeString(s)
	return len(s) == 64 && strings.ToLower(s) == s && e == nil
}
func (p pin) valid() bool {
	return safeName(p.name) && filepath.Base(p.name) == p.name && p.size > 0 && p.size <= maxMember && goodSHA(p.sha)
}
func (c config) files() ([]pin, error) {
	if !c.python.valid() || !c.voice.valid() || len(c.wheels) != 4 {
		return nil, errLocked
	}
	list := append([]pin{c.python}, c.wheels...)
	list = append(list, c.voice)
	seen := map[string]bool{}
	for _, p := range list {
		if !p.valid() || seen[p.name] {
			return nil, errLocked
		}
		seen[p.name] = true
	}
	return list, nil
}

// Hold each resolved ancestor via a file descriptor, never reuse a substituted
// pathname during input verification. Local ext4 only for the initial ABI.
func openLocal(path string, dir bool) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return nil, fmt.Errorf("plain absolute local path required")
	}
	fd, e := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	parts := strings.Split(path[1:], "/")
	for i, name := range parts {
		wantDir := dir || i+1 != len(parts)
		flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK
		if wantDir {
			flags |= syscall.O_DIRECTORY
		}
		next, e := syscall.Openat(fd, name, flags, 0)
		syscall.Close(fd)
		if e != nil {
			return nil, e
		}
		fd = next
	}
	f := os.NewFile(uintptr(fd), path)
	fail := func(err error) (*os.File, error) { f.Close(); return nil, err }
	var fs syscall.Statfs_t
	if e = syscall.Fstatfs(fd, &fs); e != nil || fs.Type != 0xef53 {
		return fail(fmt.Errorf("use a plain local ext4 directory, not a mount or network share"))
	}
	var st syscall.Stat_t
	if e = syscall.Fstat(fd, &st); e != nil {
		return fail(e)
	}
	if dir && st.Mode&syscall.S_IFMT != syscall.S_IFDIR || !dir && (st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1) {
		return fail(fmt.Errorf("unsafe local input"))
	}
	return f, nil
}

func copyPinned(root, target string, p pin, mode os.FileMode) error {
	f, e := openLocal(filepath.Join(root, p.name), false)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || st.Size() != p.size {
		return fmt.Errorf("unexpected pinned length for %q", p.name)
	}
	h := sha256.New()
	if e = strictCopy(target, io.TeeReader(f, h), p.size, mode); e != nil {
		return e
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != p.sha {
		_ = os.Remove(target)
		return fmt.Errorf("SHA-256 mismatch for %q", p.name)
	}
	return nil
}

func copySeed(bundle, dest string) error {
	source := filepath.Join(bundle, "media-kit")
	m, e := openLocal(filepath.Join(source, "seed.sha256"), false)
	if e != nil {
		return e
	}
	raw, e := io.ReadAll(io.LimitReader(m, 8193))
	m.Close()
	if e != nil || len(raw) > 8192 || fmt.Sprintf("%x", sha256.Sum256(raw)) != seedManifestSHA || !strings.HasSuffix(string(raw), "\n") {
		return fmt.Errorf("seed manifest does not match the pinned digest")
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != len(seedInventory) {
		return fmt.Errorf("unexpected Linux seed inventory")
	}
	for i, line := range lines {
		digest, name, ok := strings.Cut(line, "  ")
		if !ok || name != seedInventory[i] || !goodSHA(digest) {
			return fmt.Errorf("noncanonical Linux seed manifest")
		}
		f, e := openLocal(filepath.Join(source, filepath.FromSlash(name)), false)
		if e != nil {
			return e
		}
		st, e := f.Stat()
		f.Close()
		if e != nil || st.Size() < 1 || st.Size() > 8<<20 {
			return fmt.Errorf("oversize seed file")
		}
		mode := os.FileMode(0600)
		if name == "renderer/avatar" || name == "aetherhub-media" {
			mode = 0700
		}
		if e = copyPinned(source, filepath.Join(dest, filepath.FromSlash(name)), pin{name, st.Size(), digest}, mode); e != nil {
			return e
		}
	}
	return nil
}

func atomicNew(dir *os.File, old, dest string) error {
	// Ubuntu 22.04 x86-64 Linux ABI: renameat2(RENAME_NOREPLACE) on the
	// already opened native directory. Never substitute os.Rename, which can
	// replace an existing empty destination directory on Unix.
	a, e := syscall.BytePtrFromString(old)
	if e != nil {
		return e
	}
	b, e := syscall.BytePtrFromString(dest)
	if e != nil {
		return e
	}
	fd := dir.Fd()
	_, _, errno := syscall.Syscall6(316, fd, uintptr(unsafe.Pointer(a)), fd, uintptr(unsafe.Pointer(b)), 1, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func activate(bundle, offline string, c config) error {
	inputs, e := c.files()
	if e != nil {
		return e
	}
	if !goodSHA(seedManifestSHA) {
		return errLocked
	}
	dir, e := openLocal(bundle, true)
	if e != nil {
		return e
	}
	defer dir.Close()
	var di syscall.Stat_t
	if e = syscall.Fstat(int(dir.Fd()), &di); e != nil || di.Uid != uint32(os.Getuid()) || di.Mode&0077 != 0 || os.Getuid() == 0 || os.Getuid() != os.Geteuid() {
		return fmt.Errorf("setup needs a user-owned 0700 directory without elevation")
	}
	if _, e = os.Lstat(filepath.Join(bundle, "local-media")); !os.IsNotExist(e) {
		return fmt.Errorf("local-media exists or is inaccessible; no replacement")
	}
	f, e := openLocal(offline, true)
	if e != nil {
		return e
	}
	actual, e := f.Readdirnames(len(inputs) + 1)
	f.Close()
	if e != nil && e != io.EOF {
		return e
	}
	wanted := make([]string, 0, len(inputs))
	for _, p := range inputs {
		wanted = append(wanted, p.name)
	}
	sort.Strings(actual)
	sort.Strings(wanted)
	if !reflect.DeepEqual(actual, wanted) {
		return fmt.Errorf("offline source must contain exactly the pinned flat inventory")
	}
	stage, e := os.MkdirTemp(bundle, ".ah-linux-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	work := filepath.Join(stage, "work")
	kit := filepath.Join(stage, "kit")
	for _, x := range []string{work, kit} {
		if e = os.Mkdir(x, 0700); e != nil {
			return e
		}
	}
	if e = copySeed(bundle, kit); e != nil {
		return e
	}
	caps := &limits{}
	for i, p := range inputs {
		path := filepath.Join(work, p.name)
		if e = copyPinned(offline, path, p, 0600); e != nil {
			return e
		}
		switch {
		case i == 0:
			e = tarBundle(path, kit, "python", caps)
		case i == len(inputs)-1:
			e = tarBundle(path, kit, "voice", caps)
		default:
			e = unzip(path, filepath.Join(kit, "python/lib/python3.12/site-packages"), "python/lib/python3.12/site-packages", caps)
		}
		if e != nil {
			return e
		}
		if e = os.Remove(path); e != nil {
			return e
		}
	}
	for _, item := range []string{"python/bin/python3", "voice/espeak-ng", "voice/espeak-ng-data/cmn_dict", "voice/espeak-ng-data/phondata", "voice/espeak-ng-data/phonindex", "voice/espeak-ng-data/phontab", "voice/espeak-ng-data/lang/sit/cmn"} {
		f, e := openLocal(filepath.Join(kit, item), false)
		if e != nil {
			return fmt.Errorf("missing fixed package dependency: %s", item)
		}
		f.Close()
	}
	if e = checkPython(kit, work); e != nil {
		return e
	}
	return atomicNew(dir, filepath.Join(filepath.Base(stage), "kit"), "local-media")
}

func checkPython(kit, work string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	proc := exec.CommandContext(ctx, filepath.Join(kit, "python/bin/python3"), "-I", "-B", "-c", "import sys, io, os; assert all(os.path.commonpath((sys.prefix,p)) == sys.prefix for p in sys.path); import numpy, cv2, tqdm; from PIL import Image; Image.new('RGB',(2,2)).save(io.BytesIO(),'JPEG')")
	proc.Env = []string{"LANG=C.UTF-8", "LC_ALL=C.UTF-8", "PATH="}
	proc.Dir = work
	if e := proc.Run(); e != nil {
		return fmt.Errorf("isolated Python functional check failed: %w", e)
	}
	return nil
}

func run(args []string, out io.Writer) error {
	opts := flag.NewFlagSet("aetherhub-setup-linux", flag.ContinueOnError)
	opts.SetOutput(out)
	offline := opts.String("offline", "", "local directory with the six exact prereqs (no network)")
	if e := opts.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return nil
		}
		return e
	}
	if opts.NArg() != 0 || *offline == "" {
		return fmt.Errorf("expected -offline DIR; no download mode exists")
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	absolute, e := filepath.Abs(*offline)
	if e != nil {
		return e
	}
	if e = activate(filepath.Dir(exe), absolute, reviewed); e != nil {
		return e
	}
	fmt.Fprintln(out, "Installed local-media. Setup performed no GPU work; run doctor separately on an authorized compatible host.")
	return nil
}
func main() {
	if e := run(os.Args[1:], os.Stdout); e != nil {
		fmt.Fprintln(os.Stderr, "Setup:", e)
		os.Exit(1)
	}
}
