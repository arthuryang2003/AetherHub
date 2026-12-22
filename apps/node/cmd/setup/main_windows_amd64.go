package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
)

type options struct {
	offline, msi     string
	download, accept bool
}

func parseOptions(args []string, out io.Writer) (options, error) {
	var o options
	f := flag.NewFlagSet("aetherhub-setup", flag.ContinueOnError)
	f.SetOutput(out)
	f.StringVar(&o.offline, "offline", "", "flat directory containing the exact assets listed below; no network")
	f.BoolVar(&o.download, "download", false, "show sizes and fixed origins for the Python and wheel downloads")
	if !windowsSystemSpeech {
		f.StringVar(&o.msi, "msi", "", "official espeak-ng.msi obtained separately (historical private QA only)")
	}
	f.BoolVar(&o.accept, "accept", false, "explicitly consent to the listed Python downloads")
	f.Usage = func() {
		fmt.Fprintln(out, "Windows x64 first install only. Extract the installer into your own writable local Windows directory. Do not run as administrator.")
		a := append([]asset{}, pythonAssets...)
		if windowsSystemSpeech {
			fmt.Fprintln(out, "Usage: aetherhub-setup -offline DIR | aetherhub-setup -download [-accept]")
			fmt.Fprintln(out, "Speech requires a locally installed Windows zh-CN voice. Setup neither downloads nor installs a voice.")
		} else {
			fmt.Fprintln(out, "Usage: aetherhub-setup -offline DIR | aetherhub-setup -download [-msi PATH -accept]")
			a = append(a, voiceMSI)
		}
		fmt.Fprintln(out, "No existing local-media/ is replaced; no GPU probe or system dependency installation.")
		f.PrintDefaults()
		for _, a := range a {
			fmt.Fprintf(out, "  %s  %d bytes  SHA-256 %s\n    %s\n", a.name, a.size, a.sha, a.url)
		}
	}
	if err := f.Parse(args); err != nil {
		return o, err
	}
	if f.NArg() != 0 || o.download == (o.offline != "") || (!o.download && (o.accept || o.msi != "")) || (!windowsSystemSpeech && o.accept && o.msi == "") {
		return o, fmt.Errorf("select exactly one of -offline or -download; use -help for exact flags and filenames")
	}
	return o, nil
}

func nameSet(paths []string) map[string]bool {
	out := make(map[string]bool)
	for _, path := range paths {
		out[path] = false
		for n := strings.LastIndex(path, "/"); n >= 0; n = strings.LastIndex(path, "/") {
			path = path[:n]
			out[path] = true
		}
	}
	return out
}

// Read only prescribed objects. Bound each enumeration by remaining paths and
// reject extra entries, case aliases, hardlinks, and all reparse points.
func checkTree(root string, allowed map[string]bool) error {
	seen := 0
	var visit func(string) error
	visit = func(prefix string) error {
		var path = root
		if prefix != "" {
			path = filepath.Join(root, filepath.FromSlash(prefix))
		}
		dir, closeDir, err := guarded(path, true)
		if err != nil {
			return err
		}
		defer closeDir()
		entries, err := dir.ReadDir(len(allowed) + 1)
		if err != nil && err != io.EOF {
			return err
		}
		for _, entry := range entries {
			n := entry.Name()
			if prefix != "" {
				n = prefix + "/" + n
			}
			wantDir, ok := allowed[n]
			if !ok || !safeRelative(n) {
				return fmt.Errorf("unexpected item %q", n)
			}
			seen++
			if wantDir {
				if err := visit(n); err != nil {
					return err
				}
			} else {
				_, closeFile, err := guarded(filepath.Join(root, filepath.FromSlash(n)), false)
				if err != nil {
					return err
				}
				closeFile()
			}
		}
		return nil
	}
	if err := visit(""); err != nil {
		return err
	}
	if seen != len(allowed) {
		return fmt.Errorf("incomplete directory inventory")
	}
	return nil
}

func stageSeed(root, stage, work string) error {
	if err := checkTree(root, nameSet(append(append([]string{}, seedInventory...), manifestName))); err != nil {
		return err
	}
	f, done, err := guarded(filepath.Join(root, manifestName), false)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(f, 8193))
	done()
	if err != nil {
		return err
	}
	seed, err := parseSeedManifest(raw, seedManifestSHA)
	if err != nil {
		return err
	}
	var total int64
	for _, item := range seed {
		err = func() error {
			from, closeFile, err := guarded(filepath.Join(root, filepath.FromSlash(item.name)), false)
			if err != nil {
				return err
			}
			defer closeFile()
			info, err := from.Stat()
			if err != nil {
				return err
			}
			size := info.Size()
			if size <= 0 || size > 16<<20 || total+size > 32<<20 {
				return fmt.Errorf("invalid seed file size")
			}
			total += size
			dst := filepath.Join(stage, filepath.FromSlash(item.name))
			if item.name == "extract_espeak_windows.py" {
				dst = filepath.Join(work, item.name)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
				return err
			}
			return assetDigest(dst, from, asset{name: item.name, size: size, sha: item.digest})
		}()
		if err != nil {
			return fmt.Errorf("%s: %w", item.name, err)
		}
	}
	return nil
}

func acquireOffline(path, dst string, a asset) error {
	f, closeFile, err := guarded(path, false)
	if err != nil {
		return err
	}
	defer closeFile()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() != a.size {
		return fmt.Errorf("expected %d bytes, got %d", a.size, fi.Size())
	}
	return assetDigest(dst, f, a)
}

func checkPrerequisites(system string) error {
	required := []string{"ucrtbase.dll", "msvcp140.dll", "vcruntime140.dll", "vcruntime140_1.dll"}
	if !windowsSystemSpeech {
		required = append(required, "expand.exe")
	}
	for _, name := range required {
		// OS-provided files can legitimately be WinSxS hard links. These
		// paths are not media inputs and are never copied or overwritten.
		info, err := os.Lstat(filepath.Join(system, name))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("Windows x64 system prerequisite unavailable (%s); setup does not install Microsoft VC++ v14 x64/UCRT", name)
		}
	}
	return nil
}

// Only the authenticated Python interpreter and exact helper are executed.
// The Windows paths are OS-derived, not taken from the caller's environment.
func runPython(python, work, root, system string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, append([]string{"-I", "-B"}, args...)...)
	cmd.Dir = work
	cmd.Env = []string{"SystemRoot=" + root, "WINDIR=" + root, "PATH=" + system, "TEMP=" + work, "TMP=" + work}
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Run(); err != nil {
		return err
	}
	return ctx.Err()
}

// Bound the physical package root before writing anything. The native wheel
// loader and Windows cabinet tool may fail at legacy path limits even when
// Go can create longer paths. Keep room for the private stage and wheel DLLs.
const maxBundleUTF16 = 140

func checkBundleLength(bundle string) error {
	if len(utf16.Encode([]rune(bundle))) > maxBundleUTF16 {
		return fmt.Errorf("installer folder is too deep (maximum %d UTF-16 characters); extract the authenticated archive into a shorter user-owned local folder", maxBundleUTF16)
	}
	return nil
}

func checkPython(python, work, root, system string) error {
	const smoke = `import importlib, io, sys
for name, code in (("numpy", 61), ("cv2", 62), ("PIL.Image", 63), ("tqdm", 64)):
    try:
        importlib.import_module(name)
    except Exception:
        sys.exit(code)
try:
    from PIL import Image
    Image.new("RGB", (2, 2)).save(io.BytesIO(), "JPEG")
except Exception:
    sys.exit(65)
`
	const systemVoiceSmoke = `import importlib, sys
for name, code in (("numpy", 61), ("cv2", 62), ("colorama", 63), ("tqdm", 64)):
    try:
        importlib.import_module(name)
    except Exception:
        sys.exit(code)
try:
    import cv2, numpy
    frame = numpy.zeros((180, 320, 3), dtype=numpy.uint8)
    frame[20:40,:,1]=255
    ok, jpeg = cv2.imencode(".jpg", frame, [cv2.IMWRITE_JPEG_QUALITY, 78])
    assert ok and 100 < jpeg.size <= 20480
    assert jpeg.tobytes().startswith(b"\xff\xd8") and jpeg.tobytes().endswith(b"\xff\xd9")
except Exception:
    sys.exit(65)
`
	check, color := smoke, "Pillow"
	if windowsSystemSpeech {
		check, color = systemVoiceSmoke, "Colorama"
	}
	if err := runPython(python, work, root, system, "-c", check); err != nil {
		stage := "startup"
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if name, ok := map[int]string{61: "NumPy", 62: "OpenCV", 63: color, 64: "tqdm", 65: "JPEG"}[exit.ExitCode()]; ok {
				stage = name
			}
		}
		return fmt.Errorf("isolated Python/wheel functional check failed (%s): %w", stage, err)
	}
	return nil
}

func install(bundle string, opts options, log io.Writer) error {
	return installWithOrigin(bundle, opts, log, nil)
}

// Only the separate bundled CUDA GUI supplies originPolicy. It is applied to
// the exact prepared private media tree before executing the Python smoke.
func installWithOrigin(bundle string, opts options, log io.Writer, originPolicy func(string) error) (retErr error) {
	if err := checkBundleLength(bundle); err != nil {
		return err
	}
	if opts.download && !opts.accept {
		return fmt.Errorf("explicit download consent is required")
	}
	if !validDigest(seedManifestSHA) {
		return fmt.Errorf("installer is not bound to an approved media-kit manifest")
	}
	_, closeBundle, err := guarded(bundle, true)
	if err != nil {
		return err
	}
	defer closeBundle()
	if err := localACLVolume(bundle); err != nil {
		return err
	}
	active := filepath.Join(bundle, "local-media")
	if _, err := os.Lstat(active); !os.IsNotExist(err) {
		return fmt.Errorf("local-media already exists or cannot be checked; no replacement attempted")
	}
	var msi string
	if opts.offline != "" {
		paths := []string{}
		if !windowsSystemSpeech {
			paths = append(paths, voiceMSI.name)
		}
		for _, a := range pythonAssets {
			paths = append(paths, a.name)
		}
		if err := checkTree(opts.offline, nameSet(paths)); err != nil {
			return fmt.Errorf("offline inputs: %w", err)
		}
		if !windowsSystemSpeech {
			msi = filepath.Join(opts.offline, voiceMSI.name)
		}
	} else if !windowsSystemSpeech {
		msi = opts.msi
		if filepath.Base(msi) != voiceMSI.name {
			return fmt.Errorf("-msi must identify official %s", voiceMSI.name)
		}
	}
	root, system, err := systemPaths()
	if err != nil {
		return err
	}
	if err := checkPrerequisites(system); err != nil {
		return err
	}

	stage, err := privateStage(bundle)
	if err != nil {
		return fmt.Errorf("create private staging directory: %w", err)
	}
	defer func() {
		if err := os.RemoveAll(stage); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("remove private installer staging %q: %w", stage, err))
		}
	}()
	_, closeStage, err := guarded(stage, true)
	if err != nil {
		return err
	}
	defer closeStage()
	work, kit := filepath.Join(stage, "w"), filepath.Join(stage, "k")
	for _, dir := range []string{work, kit} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	if err := stageSeed(filepath.Join(bundle, "media-kit"), kit, work); err != nil {
		return fmt.Errorf("verify bundled media-kit: %w", err)
	}
	var msiCopy string
	if !windowsSystemSpeech {
		msiCopy = filepath.Join(work, voiceMSI.name)
		if err := acquireOffline(msi, msiCopy, voiceMSI); err != nil {
			return fmt.Errorf("verify user-supplied eSpeak MSI: %w", err)
		}
	}

	pyDir := filepath.Join(kit, "python")
	site := filepath.Join(pyDir, "Lib", "site-packages")
	plan := &archivePlan{}
	for i, a := range pythonAssets {
		fmt.Fprintf(log, "Verifying %s (%d bytes)\n", a.name, a.size)
		dst := filepath.Join(work, a.name)
		if opts.download {
			err = downloadAsset(a, dst)
		} else {
			err = acquireOffline(filepath.Join(opts.offline, a.name), dst, a)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", a.name, err)
		}
		target := pyDir
		if i > 0 {
			target = site
		}
		if err := unpackArchive(dst, target, i > 0, plan); err != nil {
			return fmt.Errorf("unpack %s: %w", a.name, err)
		}
		if err := os.Remove(dst); err != nil {
			return err
		}
	}
	// Keep embedded CPython isolated; do not import site or process .pth from wheels.
	pythonBase := "python" + pythonABIVersion
	if err := os.WriteFile(filepath.Join(pyDir, pythonBase+"._pth"), []byte(pythonBase+".zip\n.\nLib/site-packages\n"), 0600); err != nil {
		return err
	}
	if originPolicy != nil {
		if err := originPolicy(kit); err != nil {
			return fmt.Errorf("preserve Windows origin policy before dependency smoke: %w", err)
		}
	}
	python := filepath.Join(pyDir, "python.exe")
	if err := checkPython(python, work, root, system); err != nil {
		return err
	}
	if !windowsSystemSpeech {
		voice := filepath.Join(kit, "voice")
		if err := runPython(python, work, root, system, filepath.Join(work, "extract_espeak_windows.py"), msiCopy, voice); err != nil {
			return fmt.Errorf("read-only eSpeak extraction failed: %w", err)
		}
		for _, item := range []string{"espeak-ng.exe", "libespeak-ng.dll", "espeak-ng-data/cmn_dict", "espeak-ng-data/phondata", "espeak-ng-data/phonindex", "espeak-ng-data/phontab", "espeak-ng-data/lang/sit/cmn"} {
			_, closeFile, err := guarded(filepath.Join(voice, filepath.FromSlash(item)), false)
			if err != nil {
				return fmt.Errorf("required verified voice file missing: %s: %w", item, err)
			}
			closeFile()
		}
	}
	if err := os.RemoveAll(work); err != nil {
		return fmt.Errorf("cleanup before activation: %w", err)
	}
	if err := activateNew(kit, active); err != nil {
		return fmt.Errorf("activate new local-media (no replacement): %w", err)
	}
	fmt.Fprintln(log, "Installed local-media. Run the Node doctor separately to verify NVIDIA sm_86 and runtime readiness.")
	return nil
}

func run(args []string, out io.Writer) error {
	opts, err := parseOptions(args, out)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	if opts.download {
		var notice strings.Builder
		fmt.Fprintf(&notice, "Setup would download exactly %d asset bytes from www.python.org and files.pythonhosted.org.\n", downloadBytes())
		for _, a := range pythonAssets {
			fmt.Fprintf(&notice, "  %s: %d bytes\n", a.name, a.size)
		}
		acceptHint := "-download -accept"
		if windowsSystemSpeech {
			fmt.Fprintln(&notice, "Uses a compatible local Windows zh-CN voice; no voice files are downloaded or redistributed.")
		} else {
			fmt.Fprintf(&notice, "Obtain %s separately (%d bytes): %s\n", voiceMSI.name, voiceMSI.size, voiceMSI.url)
			acceptHint = "-download -msi PATH -accept"
		}
		if !opts.accept {
			fmt.Fprintf(&notice, "No files downloaded. To proceed, re-run with %s.\n", acceptHint)
		}
		if n, err := io.WriteString(out, notice.String()); err != nil || n != notice.Len() {
			return fmt.Errorf("could not display download notice")
		}
		if !opts.accept {
			return nil
		}
	}
	for _, p := range []*string{&opts.offline, &opts.msi} {
		if *p != "" {
			*p, err = filepath.Abs(*p)
			if err != nil {
				return err
			}
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return install(filepath.Dir(exe), opts, out)
}

func main() { setupEntry() }

func setupCLI() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "Setup:", err)
		os.Exit(1)
	}
}
