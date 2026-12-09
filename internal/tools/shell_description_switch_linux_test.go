//go:build linux && !android

package tools

import "testing"

const shellWallSentence = shellWallSentenceLinux

func forEachShellAccount(t *testing.T, fn func(account string, walledWhenOn bool)) {
	prev := shellAccountRoot
	t.Cleanup(func() { shellAccountRoot = prev })
	for _, root := range []bool{false, true} {
		shellAccountRoot = func() bool { return root }
		account := "an ordinary account"
		if root {
			account = "root"
		}
		fn(account, !root)
	}
}
