package mobile

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "aii-mobile-test-roots-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "mobile TestMain: mkdirtemp: %v\n", err)
		os.Exit(1)
	}
	home := filepath.Join(root, "home")
	xdg := filepath.Join(root, "xdg")
	appdata := filepath.Join(root, "appdata")
	localappdata := filepath.Join(root, "localappdata")
	claude := filepath.Join(root, "claude")
	codex := filepath.Join(root, "codex")
	for _, d := range []string{home, xdg, appdata, localappdata} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fmt.Fprintf(os.Stderr, "mobile TestMain: mkdir %s: %v\n", d, err)
			_ = os.RemoveAll(root)
			os.Exit(1)
		}
	}
	for k, v := range map[string]string{
		"HOME":              home,
		"USERPROFILE":       home,
		"XDG_CONFIG_HOME":   xdg,
		"APPDATA":           appdata,
		"LOCALAPPDATA":      localappdata,
		"CLAUDE_CONFIG_DIR": claude,
		"CODEX_HOME":        codex,
	} {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintf(os.Stderr, "mobile TestMain: setenv %s: %v\n", k, err)
			_ = os.RemoveAll(root)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(root)
	os.Exit(code)
}
