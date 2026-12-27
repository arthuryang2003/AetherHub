// The operator uses this helper with a password over stdin. It prints only a bcrypt hash.
package main

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/crypto/bcrypt"
)

func main() {
	password, err := io.ReadAll(io.LimitReader(os.Stdin, 73))
	if err != nil || len(password) < 16 || len(password) > 72 {
		fmt.Fprintln(os.Stderr, "password must be 16–72 bytes")
		os.Exit(2)
	}
	hash, err := bcrypt.GenerateFromPassword(password, 12)
	if err != nil {
		fmt.Fprintln(os.Stderr, "password hashing failed")
		os.Exit(1)
	}
	fmt.Println(string(hash))
}
