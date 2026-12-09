//go:build !unix

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "gatetmp: test/gate.sh and this program run on a POSIX system only")
	os.Exit(2)
}
