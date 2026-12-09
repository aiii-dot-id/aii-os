//go:build linux || darwin

package tools

import "runtime"

func (r *Registry) LoginWorldForTest(h string) {
	r.loginWalled = func() bool { return true }
	r.loginWorldOf = func() (loginWorld, error) {
		return loginWorldFor(runtime.GOOS, h, func(string) (string, bool) { return "", false }), nil
	}
}
