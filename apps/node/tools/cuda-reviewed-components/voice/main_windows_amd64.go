//go:build windows && amd64 && aetherhub_cuda_review_components

// Private source-built alternative preserving Windows voice check/speak CLI.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

//go:embed voice-runtime.sha256
var runtimeManifest string

const dataDir = "espeak-runtime"
const inputMax = 600
const maxWave = 3 << 20

func systemRoot() (string, error) {
	p := syscall.NewLazyDLL("kernel32.dll").NewProc("GetWindowsDirectoryW")
	var path [260]uint16
	n, _, e := p.Call(uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	if n == 0 || n >= uintptr(len(path)) {
		return "", e
	}
	return syscall.UTF16ToString(path[:n]), nil
}

func openHeld(path string, directory bool) (*os.File, error) {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	share := uint32(syscall.FILE_SHARE_READ)
	if directory {
		share |= syscall.FILE_SHARE_WRITE
	}
	h, err := syscall.CreateFile(ptr, syscall.GENERIC_READ, share, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	var info syscall.ByHandleFileInformation
	err = syscall.GetFileInformationByHandle(h, &info)
	kind, kindErr := syscall.GetFileType(h)
	if err != nil || kindErr != nil || kind != syscall.FILE_TYPE_DISK || info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory || (!directory && info.NumberOfLinks != 1) {
		_ = f.Close()
		return nil, errors.New("unsafe offline voice path")
	}
	return f, nil
}

func holdRuntime(root string) (close func(), retErr error) {
	if !filepath.IsAbs(root) || len(filepath.VolumeName(root)) != 2 || filepath.Clean(root) != root {
		return nil, errors.New("invalid offline voice volume")
	}
	var held []*os.File
	closeAll := func() {
		for i := len(held) - 1; i >= 0; i-- {
			_ = held[i].Close()
		}
	}
	defer func() {
		if retErr != nil {
			closeAll()
		}
	}()
	parts := []string{root}
	for p := filepath.Dir(root); p != root; p = filepath.Dir(p) {
		parts = append(parts, p)
		if filepath.Dir(p) == p {
			break
		}
	}
	for i := len(parts) - 1; i >= 0; i-- {
		f, err := openHeld(parts[i], true)
		if err != nil {
			return nil, err
		}
		held = append(held, f)
	}
	wanted, dirs := map[string]string{}, map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(runtimeManifest, "\n"), "\n") {
		pin, name, ok := strings.Cut(line, "  ")
		if !ok || len(pin) != 64 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:") || wanted[name] != "" {
			return nil, errors.New("invalid offline voice inventory")
		}
		wanted[name] = pin
		for parent := filepath.ToSlash(filepath.Dir(name)); parent != "."; parent = filepath.ToSlash(filepath.Dir(parent)) {
			dirs[parent] = true
		}
	}
	if len(wanted) > 32 || wanted["espeak-ng.exe"] == "" || wanted["espeak-ng-data/cmn_dict"] == "" {
		return nil, errors.New("missing offline voice pin")
	}
	seen := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		dir := entry.IsDir()
		if (dir && !dirs[rel]) || (!dir && wanted[rel] == "") {
			return errors.New("unexpected offline voice entry")
		}
		f, err := openHeld(path, dir)
		if err != nil {
			return err
		}
		held = append(held, f)
		if dir {
			return nil
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, (16<<20)+1))
		if err != nil || n <= 0 || n > 16<<20 || fmt.Sprintf("%x", h.Sum(nil)) != wanted[rel] {
			return errors.New("offline voice digest mismatch")
		}
		seen++
		return nil
	})
	if err != nil || seen != len(wanted) {
		return nil, errors.New("offline voice inventory incomplete")
	}
	return closeAll, nil
}

type boundedOutput struct {
	bytes.Buffer
	limit int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errors.New("offline voice output too large")
	}
	return b.Buffer.Write(p)
}

func invoke(exe, data, win string, input []byte, limit int, args ...string) ([]byte, error) {
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, exe, args...)
	// eSpeak 1.52 uses narrow CRT paths. Use an ASCII-relative data argument in
	// the exact verified fixed directory rather than passing a Unicode user path.
	cmd.Dir = data
	cmd.Env = []string{"SystemRoot=" + win, "WINDIR=" + win, "PATH=" + filepath.Join(win, "System32"), "ESPEAK_DATA_PATH=."}
	cmd.Stdin = bytes.NewReader(input)
	output := &boundedOutput{limit: limit}
	cmd.Stdout = output
	cmd.WaitDelay = 200 * time.Millisecond
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return nil, errors.New("offline Mandarin process failed")
	}
	return output.Bytes(), nil
}

func textFromInput() ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(os.Stdin, inputMax+1))
	if err != nil || len(data) > inputMax || !utf8.Valid(data) || strings.TrimSpace(string(data)) == "" || utf8.RuneCount(data) > 120 {
		return nil, errors.New("invalid plain text")
	}
	for _, r := range string(data) {
		if unicode.IsControl(r) {
			return nil, errors.New("invalid plain text")
		}
	}
	return data, nil
}

func boundedWave(data []byte) error {
	if len(data) < 46 || string(data[:4]) != "RIFF" || string(data[8:16]) != "WAVEfmt " ||
		binary.LittleEndian.Uint32(data[16:20]) != 16 || binary.LittleEndian.Uint16(data[20:22]) != 1 ||
		binary.LittleEndian.Uint16(data[22:24]) != 1 || binary.LittleEndian.Uint16(data[34:36]) != 16 || string(data[36:40]) != "data" {
		return errors.New("unexpected offline WAV format")
	}
	rate := int(binary.LittleEndian.Uint32(data[24:28]))
	payload := len(data) - 44
	if rate < 16000 || rate > 48000 || payload&1 != 0 || payload > rate*2*12 || binary.LittleEndian.Uint16(data[32:34]) != 2 || binary.LittleEndian.Uint32(data[28:32]) != uint32(rate*2) {
		return errors.New("offline WAV bounds failed")
	}
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
	binary.LittleEndian.PutUint32(data[40:44], uint32(payload))
	return nil
}

func run(mode string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	win, err := systemRoot()
	if err != nil {
		return err
	}
	root := filepath.Join(filepath.Dir(self), dataDir)
	closeAll, err := holdRuntime(root)
	if err != nil {
		return err
	}
	defer closeAll()
	exe := filepath.Join(root, "espeak-ng.exe")
	path := "--path=."
	if mode == "check" {
		reply, err := invoke(exe, root, win, nil, 32768, path, "--voices=cmn")
		if err != nil || !bytes.Contains(reply, []byte("cmn")) {
			return errors.New("offline Mandarin voice unavailable")
		}
		_, err = os.Stdout.WriteString("{\"voice\":\"espeak-ng-cmn\",\"available\":true}\n")
		return err
	}
	input, err := textFromInput()
	if err != nil {
		return err
	}
	wave, err := invoke(exe, root, win, input, maxWave, path, "--stdin", "-b", "1", "-v", "cmn", "-s", "155", "--stdout")
	if err != nil {
		return err
	}
	if err = boundedWave(wave); err != nil {
		return err
	}
	_, err = os.Stdout.Write(wave)
	return err
}

func main() {
	if len(os.Args) != 2 || (os.Args[1] != "check" && os.Args[1] != "speak") {
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		os.Exit(5)
	}
}
