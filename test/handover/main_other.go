//go:build !unix

package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "wall":
			fmt.Println("wall: the Linux wall's stage runs on Linux only; nothing here to prove")
			os.Exit(0)
		case "unprivileged":
			fmt.Println("unprivileged: the Linux ordinary-account stage runs on Linux only; nothing here to prove")
			os.Exit(0)
		}
	}
	fmt.Fprintln(os.Stderr, "handover: the worker's modes run on a POSIX system only")
	os.Exit(2)
}
