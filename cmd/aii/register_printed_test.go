package main

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestTheCommandARegistrationNoticePrintsReachesRegisterWithItsSlot(t *testing.T) {
	said := noticeFormats(t, filepath.Join("..", "..", "internal", "app", "launchd_registration.go"),
		"launchdUnverifiedSaid", "launchdHandEditedSaid")
	const slot = "identity-3"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("SUDO_USER", "")
	if err := os.MkdirAll(filepath.Join(home, install.Dir, slot), 0o700); err != nil {
		t.Fatal(err)
	}

	servingWait = func(string) time.Duration { return 0 }
	t.Cleanup(func() { servingWait = install.ConfiguredStartWait })
	dir := filepath.Join(home, install.Dir, slot)
	initSaid := func(port int, says string) string {
		var stderr bytes.Buffer
		if code := awaitServing("init", slot, dir, port, &stderr); code != install.ExitNotServing || !strings.Contains(stderr.String(), says) {
			t.Fatalf("rig: awaitServing answered %d, not %q:\n%s", code, says, stderr.String())
		}
		return stderr.String()
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "not this identity") }))
	defer other.Close()
	otherPort := other.Listener.Addr().(*net.TCPAddr).Port
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	silentPort := l.Addr().(*net.TCPAddr).Port
	l.Close()

	run := regexp.MustCompile(`(?:run: |with:\n  )(aii [^.\n]+?)(?:\. |\.?\n|\.?$)`)
	for name, text := range map[string]string{
		"launchdUnverifiedSaid":          fmt.Sprintf(said["launchdUnverifiedSaid"], errors.New("plutil did not answer"), "/Library/LaunchAgents/kept.legacy", slot),
		"launchdHandEditedSaid":          fmt.Sprintf(said["launchdHandEditedSaid"], slot),
		"init, another program's port":   initSaid(otherPort, "another program holds the port"),
		"init, nothing answered in time": initSaid(silentPort, "did not answer on port"),
	} {
		t.Run(name, func(t *testing.T) {
			var m []string
			for _, c := range run.FindAllStringSubmatch(text, -1) {
				if strings.HasPrefix(c[1], "aii register") {
					m = c
				}
			}
			if m == nil {
				t.Fatalf("the notice prints no aii register command to run: %q", text)
			}
			words := strings.Fields(m[1])
			var reached []string
			stop := errors.New("stood in for: nothing is registered")
			registerSlot = func(s string) (bool, []string, error) {
				reached = append(reached, s)
				return false, nil, stop
			}
			t.Cleanup(func() { registerSlot = install.Register })
			var stdout, stderr bytes.Buffer
			code, ok := dispatch(words[1:], &stdout, &stderr)
			if !ok || code != 1 || !strings.Contains(stderr.String(), stop.Error()) {
				t.Fatalf("the printed command %q was not taken to Register: ok %t, exit %d\n%s", m[1], ok, code, stderr.String())
			}
			if len(reached) != 1 || reached[0] != slot {
				t.Fatalf("the printed command %q reached Register with %q; want once with %q", m[1], reached, slot)
			}
		})
	}
}

func noticeFormats(t *testing.T, path string, names ...string) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, id := range vs.Names {
			if i < len(vs.Values) {
				if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if v, err := strconv.Unquote(lit.Value); err == nil {
						out[id.Name] = v
					}
				}
			}
		}
		return true
	})
	for _, n := range names {
		if out[n] == "" {
			t.Fatalf("%s has no string constant %s", path, n)
		}
	}
	return out
}
