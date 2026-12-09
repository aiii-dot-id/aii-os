//go:build !unix

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "scopedecide: test/run_race_scope.sh runs on a POSIX system only")
	os.Exit(2)
}
