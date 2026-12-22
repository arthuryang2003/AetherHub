//go:build !windows || !amd64

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "AetherHub setup is available only for Windows x64.")
	os.Exit(1)
}
