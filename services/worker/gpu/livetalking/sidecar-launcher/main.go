// aetherhub-media launches the fixed, package-local LiveTalking entrypoint.
// Node must place this process in its OS cleanup boundary before sending BOOT.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func plainFile(root string, parts ...string) (string, error) {
	p := filepath.Join(append([]string{root}, parts...)...)
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("dependency escapes package")
	}
	st, err := os.Stat(real)
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("missing package dependency")
	}
	return real, nil
}

func run() error {
	if len(os.Args) != 2 || (os.Args[1] != "probe" && os.Args[1] != "run") {
		return fmt.Errorf("expected probe or run")
	}
	if err := configureContainment(); err != nil {
		return err
	}
	me, err := os.Executable()
	if err != nil {
		return err
	}
	me, err = filepath.EvalSymlinks(me)
	if err != nil {
		return err
	}
	root := filepath.Dir(me)
	var python string
	switch runtime.GOOS {
	case "windows":
		python, err = plainFile(root, "python", "python.exe")
	case "linux":
		python, err = plainFile(root, "python", "bin", "python3")
	default:
		return fmt.Errorf("unsupported package platform")
	}
	if err != nil {
		return err
	}
	entry, err := plainFile(root, "engine", "sidecar.py")
	if err != nil {
		return err
	}
	cmd := exec.Command(python, "-I", "-u", "-B", entry, os.Args[1])
	cmd.Dir = root
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Keep secrets, provider config, Python hooks and linker overrides out.
	keys := []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR"}
	cmd.Env = []string{"PATH=" + filepath.Join(root, "renderer")}
	for _, k := range keys {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	return cmd.Run() // no detachment; Node owns the entire process tree
}

func main() {
	if run() != nil {
		fmt.Fprintln(os.Stderr, "Local media sidecar could not start or finish")
		os.Exit(2)
	}
}
