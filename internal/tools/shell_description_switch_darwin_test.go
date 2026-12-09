//go:build darwin && !ios

package tools

import "testing"

const shellWallSentence = shellWallDescription

func forEachShellAccount(_ *testing.T, fn func(account string, walledWhenOn bool)) {
	fn("every account", true)
}
