//go:build windows

package main

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestAFirstStartsNotesReachThePersonOnceOnWindows(t *testing.T) {
	if os.Getenv("AII_APP_NOTES_CHILD") == "1" {
		notesChildWindows()
		return
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	notices, opens := filepath.Join(home, "notices.log"), filepath.Join(home, "opens.log")
	slot := filepath.Join(home, install.Dir, install.SlotName(0))
	cfgDir := filepath.Join(slot, install.ConfigDirName)
	key := strings.Repeat("ab", 32)
	aii := "@echo off\r\n" +
		"if \"%1\"==\"init\" goto init\r\n" +
		"if \"%1\"==\"dashboard-link\" goto link\r\n" +
		"exit /b 0\r\n" +
		":init\r\n" +
		"mkdir \"" + cfgDir + "\"\r\n" +
		fmt.Sprintf("echo {\"dashboard\":{\"port\":%d,\"start_wait_seconds\":20}}> \"%s\"\r\n", port, filepath.Join(cfgDir, install.ConfigFileName)) +
		"echo " + key + "> \"" + install.ServingKeyPath(slot) + "\"\r\n" +
		"echo SETUP TEXT: to read the access token run aii dashboard-token\r\n" +
		"echo note: DISTINCT ADVISORY 7f3 1>&2\r\n" +
		"exit /b 0\r\n" +
		":link\r\n" +
		fmt.Sprintf("echo http://127.0.0.1:%d/auth/link#t\r\n", port) +
		"exit /b 0\r\n"
	for name, body := range map[string]string{
		"aii.bat":        aii,
		"powershell.bat": "@echo off\r\n>> \"" + notices + "\" echo %AII_BOX_TEXT%\r\n>> \"" + notices + "\" echo --- notice end\r\n",
		"rundll32.bat":   "@echo off\r\n>> \"" + opens + "\" echo %*\r\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), "AII_APP_NOTES_CHILD=1", "USERPROFILE="+home, "HOME="+home,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AII_APP_NOTES_PORT="+strconv.Itoa(port), "AII_APP_NOTES_AII="+filepath.Join(bin, "aii.bat"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the launch failed: %v\n%s", err, out)
	}
	read := func(p string) string { raw, _ := os.ReadFile(p); return string(raw) }
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(read(notices), "DISTINCT ADVISORY 7f3") && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	got := read(notices)
	if n := strings.Count(got, "DISTINCT ADVISORY 7f3"); n != 1 {
		t.Errorf("NOTE: the note was shown %d times; want exactly once\nnotices:\n%s\nlauncher:\n%s", n, got, out)
	}
	if opened := read(opens); !strings.Contains(opened, fmt.Sprintf("127.0.0.1:%d", port)) {
		t.Errorf("OPEN: the page was not opened; the opener saw %q", opened)
	}
	if strings.Contains(got, "SETUP TEXT") {
		t.Errorf("PRIVATE: init's setup text reached a message box:\n%s", got)
	}
}

func notesChildWindows() {
	port, _ := strconv.Atoi(os.Getenv("AII_APP_NOTES_PORT"))
	slot := filepath.Join(os.Getenv("USERPROFILE"), install.Dir, install.SlotName(0))
	go func() {
		mux := http.NewServeMux()
		mux.HandleFunc(install.ServingRoute, func(w http.ResponseWriter, req *http.Request) {
			raw, _ := os.ReadFile(install.ServingKeyPath(slot))
			key, _ := hex.DecodeString(strings.TrimSpace(string(raw)))
			c, _ := hex.DecodeString(req.URL.Query().Get("c"))
			fmt.Fprint(w, hex.EncodeToString(install.ServingProof(key, c)))
		})
		_ = http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", port), mux)
	}()
	if err := launchWith(os.Getenv("AII_APP_NOTES_AII"), false, ""); err != nil {
		fmt.Fprintln(os.Stderr, "launch:", err)
		os.Exit(1)
	}
	os.Exit(0)
}
