//go:build unix && !android && !ios

package browsertest

func chromeTempRoot() string { return "/tmp" }
