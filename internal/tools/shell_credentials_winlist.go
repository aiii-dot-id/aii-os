package tools

import (
	"fmt"
	"slices"
	"strings"
)

var windowsCredentialOverrides = []string{"GNUPGHOME", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE", "AZURE_CONFIG_DIR", "CLOUDSDK_CONFIG", "NETRC", "CHROME_USER_DATA_DIR"}

func windowsBrowserStores() (roaming, local []string) {
	return []string{`Mozilla\Firefox`},
		[]string{
			`Google\Chrome\User Data`, `Google\Chrome Beta\User Data`, `Google\Chrome Dev\User Data`, `Google\Chrome SxS\User Data`,
			`Chromium\User Data`,
			`Microsoft\Edge\User Data`, `Microsoft\Edge Beta\User Data`, `Microsoft\Edge Dev\User Data`, `Microsoft\Edge SxS\User Data`,
		}
}

func windowsCredentialStorePaths(profile, appData, localAppData string, lookup func(string) string, browsers bool) ([]string, error) {
	profile, ok := windowsFullPath(profile)
	if !ok {
		return nil, fmt.Errorf("the account has no usable profile folder")
	}
	var paths []string
	add := func(root string, names ...string) {
		for _, name := range names {
			paths = append(paths, root+`\`+name)
		}
	}
	add(profile, ".ssh", ".gnupg", ".aws", ".azure", ".git-credentials", ".netrc", "_netrc", `.config\git\credentials`, `.config\gcloud`)
	roaming := []string{profile + `\AppData\Roaming`}
	local := []string{profile + `\AppData\Local`}
	for _, given := range []struct {
		name, value string
		roots       *[]string
	}{{"APPDATA", appData, &roaming}, {"LOCALAPPDATA", localAppData, &local}} {
		if given.value == "" {
			continue
		}
		root, ok := windowsFullPath(given.value)
		if !ok {
			return nil, fmt.Errorf("%s does not name a full path", given.name)
		}
		*given.roots = append(*given.roots, root)
	}
	browserRoaming, browserLocal := windowsBrowserStores()
	for _, root := range roaming {
		add(root, "gcloud", "gnupg")
		if browsers {
			add(root, browserRoaming...)
		}
	}
	if browsers {
		for _, root := range local {
			add(root, browserLocal...)
		}
	}
	for _, key := range windowsCredentialOverrides {
		if key == "CHROME_USER_DATA_DIR" && !browsers {
			continue
		}
		if value := lookup(key); value != "" {
			p, ok := windowsFullPath(value)
			if !ok {
				return nil, fmt.Errorf("%s does not name a full credential location", key)
			}
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

func windowsFullPath(p string) (string, bool) {
	p = strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`)
	if strings.HasPrefix(p, `\\`) {
		parts := strings.Split(p[2:], `\`)
		return p, len(parts) >= 3 && !slices.Contains(parts, "")
	}
	if len(p) < 4 || p[1] != ':' || p[2] != '\\' {
		return p, false
	}
	c := p[0] | 0x20
	return p, c >= 'a' && c <= 'z'
}
