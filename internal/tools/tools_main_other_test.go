//go:build !windows

package tools

func syntheticStoreAccount() func() { return func() {} }
