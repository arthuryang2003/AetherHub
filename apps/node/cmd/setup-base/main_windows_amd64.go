//go:build windows && amd64

// setup-base is the offline installer for the first-party Windows base GUI.
package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const installHelp = `AetherHub Node Base Setup (Windows x64, per-user)

  setup-base install   --package C:\path\AetherHubNode.exe --size BYTES --sha256 REVIEWED_HEX
  setup-base update    --package C:\path\AetherHubNode.exe --size BYTES --sha256 REVIEWED_HEX
  setup-base rollback  --package C:\path\AetherHubNode.exe --size BYTES --sha256 REVIEWED_HEX
  setup-base uninstall --keep-account-data

Use independently reviewed package size and SHA-256; do not derive a trust pin
from an unverified executable. Rollback requires the reviewed previous package.
Close the Node window before making changes. Setup does not launch the app.
Uninstall removes only the owned app binary. Local pairing credentials,
account settings and the remote node record are RETAINED. If desired, use the
app's explicit account/disconnect workflow first, subject to its safeguards.
Installation/update never enables startup. Uninstall removes an exact
setup-owned startup entry if present, before removing the binary. The
separately tagged GUI setup can explicitly enable/disable login launch; this
opens an idle window only. No services, downloads or third-party components.
`

type command struct {
	operation   string
	pkg         string
	pin         pin
	bundle      *setupBundle
	termsSHA256 string
}

func parse(args []string) (command, error) {
	var c command
	if len(args) == 0 {
		return c, errors.New("specify exactly one operation")
	}
	c.operation = args[0]
	fs := flag.NewFlagSet(c.operation, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var hash string
	var keep bool
	switch c.operation {
	case "install", "update", "rollback":
		fs.StringVar(&c.pkg, "package", "", "absolute offline package path")
		fs.Int64Var(&c.pin.size, "size", 0, "reviewed package size")
		fs.StringVar(&hash, "sha256", "", "independently reviewed SHA-256")
	case "uninstall":
		fs.BoolVar(&keep, "keep-account-data", false, "acknowledge retaining account data and credentials")
	default:
		return c, errors.New("unsupported operation")
	}
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		return c, errors.New("invalid arguments")
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	// The standard parser permits repeats. Reject repeats by also counting
	// the exact flags in argv (values must not start with '-', except assignment).
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !seen[name] {
			return c, errors.New("unexpected or repeated argument")
		}
		delete(seen, name)
	}
	if c.operation == "uninstall" {
		if !keep {
			return c, errors.New("uninstall requires --keep-account-data; local credentials and the remote record remain")
		}
		return c, nil
	}
	if c.pkg == "" || !validSize(c.pin.size) || len(hash) != len(c.pin.hash)*2 {
		return c, errors.New("an offline package and its independently reviewed size and SHA-256 are required")
	}
	if _, err := hex.Decode(c.pin.hash[:], []byte(hash)); err != nil {
		return c, errors.New("invalid reviewed SHA-256")
	}
	return c, nil
}

var setupGUI func() error // registered only by the tagged Windows GUI build

func main() {
	args := os.Args[1:]
	// A bundled release must never bypass its local, trusted-terms flow by
	// falling through to this package's offline development CLI.
	if isSetupBundle && (len(args) != 0 || setupGUI == nil) {
		os.Exit(2)
	}
	if len(args) == 0 && setupGUI != nil {
		if err := setupGUI(); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Print(installHelp)
		return
	}
	c, err := parse(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "AetherHub Node Base Setup:", err, "(see --help)")
		os.Exit(2)
	}
	base, err := perUserBase()
	var exe string
	if err == nil {
		exe, err = apply(base, c)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "AetherHub Node Base Setup:", err)
		os.Exit(1)
	}
	if c.operation == "uninstall" {
		fmt.Println("App removed. Local pairing credentials, account data, and the remote node record were retained.")
	} else {
		fmt.Println("Verified app installed at:", exe)
		fmt.Println("Setup did not launch the app. Open it yourself when ready.")
	}
}
