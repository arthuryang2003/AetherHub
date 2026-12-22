//go:build !windows || !amd64

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "AetherHub Node Base Setup only supports Windows x64.")
	os.Exit(1)
}
