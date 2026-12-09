package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const ConfigDirName = "config"

const (
	ConfigFileName    = "config.json"
	ProvidersFileName = "providers.json"
)

func ConfigPathIn(dir string) string {
	inDir := filepath.Join(dir, ConfigDirName, ConfigFileName)
	if presentOrUnreadable(inDir) || UnderAFile(inDir) {
		return inDir
	}
	if beside := filepath.Join(dir, ConfigFileName); presentOrUnreadable(beside) {
		return beside
	}
	return inDir
}

func presentOrUnreadable(path string) bool {
	_, err := os.Stat(path)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

func UnderAFile(path string) bool {
	fi, err := os.Stat(filepath.Dir(path))
	return err == nil && !fi.IsDir()
}
