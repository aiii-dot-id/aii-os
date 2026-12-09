package browsertest

import "os"

func ChromeTempParent() string {
	if d := os.Getenv(ChromeTempRootEnv); d != "" {
		return d
	}
	return chromeTempRoot()
}

func ChromeTemp(root string) (string, error) {
	return os.MkdirTemp(root, "aiic")
}
