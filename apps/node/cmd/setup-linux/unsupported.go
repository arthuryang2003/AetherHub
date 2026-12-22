//go:build !linux || !amd64

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "Linux x86-64 offline setup only; no media installed")
	os.Exit(1)
}
