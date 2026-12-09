package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

var keepBrowserStores = false

var storeAccount = func() (profile string, env func(string) string, err error) {
	profile, err = defaultAccountHomeDir()
	return profile, os.Getenv, err
}

func accountCredentialStores() (stores []string, browser map[string]bool, err error) {
	profile, env, err := storeAccount()
	if err != nil {
		return nil, nil, fmt.Errorf("the account's record gives no profile folder: %w", err)
	}
	list := func(browsers bool) ([]string, error) {
		paths, err := windowsCredentialStorePaths(profile, env("APPDATA"), env("LOCALAPPDATA"), env, browsers)
		if err != nil {
			return nil, err
		}
		for i, p := range paths {
			paths[i] = filepath.Clean(p)
			if !filepath.IsAbs(paths[i]) {
				return nil, fmt.Errorf("the credential location %q is not a full path", p)
			}
		}
		return paths, nil
	}
	if stores, err = list(false); err != nil || !keepBrowserStores {
		return stores, nil, err
	}
	all, err := list(true)
	if err != nil {
		return nil, nil, err
	}
	browser = map[string]bool{}
	for _, p := range all {
		if !slices.Contains(stores, p) {
			browser[p] = true
		}
	}
	return all, browser, nil
}
