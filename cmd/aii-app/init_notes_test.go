//go:build (darwin && !ios) || (linux && !android)

package main

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestAFirstStartsNotesReachThePersonOnceAndItsSetupTextStaysPrivate(t *testing.T) {
	if os.Getenv("AII_APP_NOTES_CHILD") == "1" {
		notesChild()
		return
	}
	r := newNotesRig(t, 0)
	out, err := r.child(t)
	if err != nil {
		t.Fatalf("the launch failed: %v\n%s", err, out)
	}

	notices := r.waitFor(t, r.notices, "DISTINCT ADVISORY 7f3", 5*time.Second)
	if n := strings.Count(notices, "DISTINCT ADVISORY 7f3"); n != 1 {
		t.Errorf("NOTE: the note was shown %d times; want exactly once\nnotices:\n%s\nlauncher:\n%s", n, notices, out)
	}
	if opened := r.read(r.opens); !strings.Contains(opened, fmt.Sprintf("127.0.0.1:%d", r.port)) {
		t.Errorf("OPEN: the page was not opened; the opener saw %q", opened)
	}
	if strings.Contains(notices, "SETUP TEXT") {
		t.Errorf("PRIVATE: init's setup text reached a notice:\n%s", notices)
	}
}

func TestAFailedFirstInitStillEndsTheLaunchWithItsWords(t *testing.T) {
	if os.Getenv("AII_APP_NOTES_CHILD") == "1" {
		notesChild()
		return
	}
	r := newNotesRig(t, 3)
	out, err := r.child(t)
	if err == nil {
		t.Fatalf("a failed init let the launch succeed:\n%s", out)
	}
	if !strings.Contains(out, "init: the slot could not be made") {
		t.Errorf("the launch did not end with init's words:\n%s", out)
	}
	if opened := r.read(r.opens); opened != "" {
		t.Errorf("a page was opened after a failed init: %q", opened)
	}
}

type notesRig struct {
	home, bin, notices, opens, mark string
	port                            int
	test                            string
}

func newNotesRig(t *testing.T, initExit int) notesRig {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	home := t.TempDir()
	r := notesRig{home: home, bin: filepath.Join(home, "bin"), notices: filepath.Join(home, "notices.log"),
		opens: filepath.Join(home, "opens.log"), mark: filepath.Join(home, "registered"), port: port, test: t.Name()}
	if err := os.MkdirAll(r.bin, 0o755); err != nil {
		t.Fatal(err)
	}
	notifier, opener := "notify-send", "xdg-open"
	if runtime.GOOS == "darwin" {
		notifier, opener = "osascript", "open"
	}
	slot := filepath.Join(home, install.Dir, install.SlotName(0))
	key := strings.Repeat("ab", 32)
	stub := "#!/bin/sh\ncase \"$1\" in\n" +
		"init)\n" +
		fmt.Sprintf("  if [ %d -ne 0 ]; then echo 'init: the slot could not be made' >&2; exit %d; fi\n", initExit, initExit) +
		"  mkdir -p '" + filepath.Join(slot, install.ConfigDirName) + "' '" + filepath.Dir(install.ServingKeyPath(slot)) + "'\n" +
		fmt.Sprintf("  printf '{\"dashboard\":{\"port\":%d,\"start_wait_seconds\":20}}' > '%s'\n", port, filepath.Join(slot, install.ConfigDirName, install.ConfigFileName)) +
		"  printf '" + key + "' > '" + install.ServingKeyPath(slot) + "'\n" +
		"  echo 'SETUP TEXT: to read the access token run aii dashboard-token'\n" +
		"  echo 'note: DISTINCT ADVISORY 7f3' >&2\n" +
		"  exit 0 ;;\n" +
		"register) : > '" + r.mark + "'; exit 0 ;;\n" +
		fmt.Sprintf("dashboard-link) echo 'http://127.0.0.1:%d/auth/link#t'; exit 0 ;;\n", port) +
		"esac\nexit 0\n"
	for name, body := range map[string]string{
		"aii":    stub,
		notifier: "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done >> '" + r.notices + "'\nprintf -- '--- notice end\\n' >> '" + r.notices + "'\n",
		opener:   "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + r.opens + "'\n",
	} {
		if err := os.WriteFile(filepath.Join(r.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r notesRig) child(t *testing.T) (string, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+r.test+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), "AII_APP_NOTES_CHILD=1", "HOME="+r.home, "SUDO_USER=",
		"PATH="+r.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AII_APP_NOTES_MARK="+r.mark, "AII_APP_NOTES_PORT="+strconv.Itoa(r.port),
		"AII_APP_NOTES_AII="+filepath.Join(r.bin, "aii"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r notesRig) read(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}

func (r notesRig) waitFor(t *testing.T, path, want string, within time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		got := r.read(path)
		if strings.Contains(got, want) || time.Now().After(deadline) {
			time.Sleep(300 * time.Millisecond)
			return r.read(path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func notesChild() {
	port, _ := strconv.Atoi(os.Getenv("AII_APP_NOTES_PORT"))
	mark := os.Getenv("AII_APP_NOTES_MARK")
	home := os.Getenv("HOME")
	slot := filepath.Join(home, install.Dir, install.SlotName(0))

	slotRunning = func(string) (bool, error) { return false, nil }
	go func() {
		for {
			if _, err := os.Stat(mark); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		raw, _ := os.ReadFile(install.ServingKeyPath(slot))
		key, _ := hex.DecodeString(strings.TrimSpace(string(raw)))
		mux := http.NewServeMux()
		mux.HandleFunc(install.ServingRoute, func(w http.ResponseWriter, req *http.Request) {
			c, _ := hex.DecodeString(req.URL.Query().Get("c"))
			fmt.Fprint(w, hex.EncodeToString(install.ServingProof(key, c)))
		})
		_ = http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", port), mux)
	}()
	if err := launch(os.Getenv("AII_APP_NOTES_AII")); err != nil {
		fmt.Fprintln(os.Stderr, "launch:", err)
		os.Exit(1)
	}
	os.Exit(0)
}
