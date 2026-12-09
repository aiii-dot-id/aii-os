//go:build !unix

package test

import "os"

func devIno(os.FileInfo) (string, bool) { return "", false }
