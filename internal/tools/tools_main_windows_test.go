package tools

import (
	"fmt"
	"os"
)

var syntheticAccountHome string

var shippedStoreAccount func() (string, func(string) string, error)

func syntheticStoreAccount() func() {
	dir, err := os.MkdirTemp("", "aii-tools-synthetic-account-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "no synthetic account for the tests, so none is run: %v\n", err)
		os.Exit(2)
	}
	syntheticAccountHome = dir
	shippedStoreAccount = storeAccount
	storeAccount = func() (string, func(string) string, error) {
		return dir, func(string) string { return "" }, nil
	}
	for _, key := range windowsCredentialOverrides {
		_ = os.Unsetenv(key)
	}
	return func() { _ = os.RemoveAll(dir) }
}
