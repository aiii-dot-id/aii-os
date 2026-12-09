//go:build windows

package browsertest

const OpenFiles = 65536

func RaiseOpenFiles() string { return "" }
