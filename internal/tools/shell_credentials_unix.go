//go:build (darwin && !ios) || (linux && !android)

package tools

import (
	"fmt"
	"path/filepath"
	"slices"
)

func credentialStorePaths(platform, home string, lookup func(string) string) ([]string, error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) == "/" {
		return nil, &storeRefusal{cause: storeNoHome, data: home}
	}
	var paths []string
	add := func(root string, names ...string) {
		for _, name := range names {
			paths = append(paths, filepath.Join(root, name))
		}
	}
	add(home, ".ssh", ".gnupg", ".aws", ".azure", ".git-credentials", ".netrc")
	configs := []string{filepath.Join(home, ".config")}
	data := []string{filepath.Join(home, ".local/share")}
	if v := lookup("XDG_CONFIG_HOME"); filepath.IsAbs(v) {
		configs = append(configs, v)
	}
	if v := lookup("XDG_DATA_HOME"); filepath.IsAbs(v) {
		data = append(data, v)
	}
	for _, config := range configs {
		add(config, "git/credentials", "gcloud")
	}
	switch platform {
	case "linux":
		for _, root := range data {
			add(root, "keyrings", "kwalletd")
		}
		linuxBrowserCredentialConfigDirs := []string{
			"chromium", "google-chrome", "google-chrome-beta", "google-chrome-unstable",
			"microsoft-edge", "microsoft-edge-beta", "microsoft-edge-dev", "mozilla/firefox",
		}
		for _, config := range configs {
			add(config, linuxBrowserCredentialConfigDirs...)
		}
		add(home, ".mozilla/firefox", "snap/firefox/common/.mozilla/firefox", "snap/chromium/common/chromium",
			".var/app/org.mozilla.firefox/.mozilla/firefox", ".var/app/org.chromium.Chromium/config/chromium")
	case "darwin":
		add(home, "Library/Keychains", "Library/Safari", "Library/Containers/com.apple.Safari")
		add(filepath.Join(home, "Library/Application Support"), "Google/Chrome", "Google/Chrome Beta", "Google/Chrome Dev",
			"Google/Chrome Canary", "Chromium", "Microsoft Edge", "Microsoft Edge Beta", "Microsoft Edge Dev",
			"Microsoft Edge Canary", "Firefox")
		add("/Library", "Keychains")
	default:
		return nil, fmt.Errorf("no operator credential store list for %s", platform)
	}
	for _, key := range []string{"GNUPGHOME", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE", "AZURE_CONFIG_DIR", "CLOUDSDK_CONFIG", "NETRC", "CHROME_USER_DATA_DIR"} {
		if value := lookup(key); value != "" {
			if !filepath.IsAbs(value) || filepath.Clean(value) == "/" {
				return nil, &storeRefusal{cause: storeOverrideNotAbsolute, data: key}
			}
			paths = append(paths, filepath.Clean(value))
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}
