package browsertest

import (
	"os"
	"path/filepath"
	"strings"
)

func PrepareWindowsHome(home string) error {
	for _, dir := range []string{
		filepath.Join("AppData", "Roaming"),
		filepath.Join("AppData", "Local"),
		"tmp",
	} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func WindowsHomeEnv(home string) []string {
	return []string{
		"USERPROFILE=" + home,
		"APPDATA=" + filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA=" + filepath.Join(home, "AppData", "Local"),
		"TEMP=" + filepath.Join(home, "tmp"),
		"TMP=" + filepath.Join(home, "tmp"),
	}
}

func ReplaceEnvCaseInsensitive(parent, own []string) []string {
	if len(own) == 0 {
		return parent
	}
	replaced := map[string]bool{}
	for _, entry := range own {
		key, _, _ := strings.Cut(entry, "=")
		replaced[strings.ToUpper(key)] = true
	}
	out := make([]string, 0, len(parent)+len(own))
	for _, entry := range parent {
		if key, _, _ := strings.Cut(entry, "="); !replaced[strings.ToUpper(key)] {
			out = append(out, entry)
		}
	}
	return append(out, own...)
}
