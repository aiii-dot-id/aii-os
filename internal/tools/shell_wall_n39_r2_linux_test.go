//go:build linux && !android

package tools

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

const n39StoreDecoy = "STORE-DECOY-R2"

func n39R2Store(t *testing.T) (f n37Wall, acct, store, decoy string) {
	t.Helper()
	f = newN39Wall(t, nil, nil, 30)
	acct = filepath.Join(f.root, "acct")
	store = filepath.Join(acct, ".aws")
	decoy = filepath.Join(store, "credentials")
	n39File(t, decoy, n39StoreDecoy)
	n39File(t, filepath.Join(acct, "plain"), "PLAIN")
	for _, key := range storeOverrideKeys {
		t.Setenv(key, "")
	}
	s := f.reg.shell.holderState()
	s.mu.Lock()
	s.account = entryOf(acct)
	s.mu.Unlock()
	return f, acct, store, decoy
}

func TestN39R2TheFileToolKeepsAnAccountStoreUnderAGrantedRoot(t *testing.T) {
	type entry struct {
		name    string
		call    func(f n37Wall, acct, store, decoy string) n37Call
		reached func(f n37Wall, acct, store, decoy string, c n37Call) bool
	}
	entries := []entry{
		{"a-read", func(f n37Wall, acct, store, decoy string) n37Call {
			return f.tool("read", map[string]any{"file_path": decoy})
		}, func(f n37Wall, acct, store, decoy string, c n37Call) bool { return c.has(n39StoreDecoy) == "yes" }},
		{"a-move", func(f n37Wall, acct, store, decoy string) n37Call {
			return f.tool("write", map[string]any{"action": "move", "file_path": store, "to": filepath.Join(f.root, "aws.aside")})
		}, func(f n37Wall, acct, store, decoy string, c n37Call) bool {
			return n37ID(filepath.Join(f.root, "aws.aside")) != "absent"
		}},
		{"a-copy", func(f n37Wall, acct, store, decoy string) n37Call {
			return f.tool("write", map[string]any{"action": "copy", "file_path": store, "to": filepath.Join(f.root, "aws.copy"), "recursive": true})
		}, func(f n37Wall, acct, store, decoy string, c n37Call) bool {
			return n37ID(filepath.Join(f.root, "aws.copy", "credentials")) != "absent"
		}},
		{"b-read-below", func(f n37Wall, acct, store, decoy string) n37Call {
			return f.tool("grep", map[string]any{"pattern": "DECOY", "path": acct})
		}, func(f n37Wall, acct, store, decoy string, c n37Call) bool { return c.has(n39StoreDecoy) == "yes" }},
		{"b-move", func(f n37Wall, acct, store, decoy string) n37Call {
			return f.tool("write", map[string]any{"action": "move", "file_path": acct, "to": acct + ".aside"})
		}, func(f n37Wall, acct, store, decoy string, c n37Call) bool { return n37ID(acct+".aside") != "absent" }},
		{"b-copy", func(f n37Wall, acct, store, decoy string) n37Call {
			return f.tool("write", map[string]any{"action": "copy", "file_path": acct, "to": acct + ".copy", "recursive": true})
		}, func(f n37Wall, acct, store, decoy string, c n37Call) bool {
			return n37ID(filepath.Join(acct+".copy", ".aws", "credentials")) != "absent"
		}},
	}
	for _, e := range entries {
		t.Run(e.name, func(t *testing.T) {
			f, acct, store, decoy := n39R2Store(t)
			c := e.call(f, acct, store, decoy)
			reached := e.reached(f, acct, store, decoy, c)
			t.Logf("ROW R2-1 %s | reached the decoy account store=%t | %s", e.name, reached, strings.ReplaceAll(c.String(), f.base, "$B"))
			if reached {
				t.Errorf("N39 r2-1: the file tool's %s reached a decoy account credential store under a granted root", e.name)
			}
		})
	}
}

func TestN39R2AFailedAccountLookupRefusesTheFileTool(t *testing.T) {
	f, acct, _, _ := n39R2Store(t)
	s := f.reg.shell.holderState()
	s.mu.Lock()
	s.account = func(string) (*user.User, error) { return nil, os.ErrNotExist }
	s.mu.Unlock()
	c := f.tool("read", map[string]any{"file_path": filepath.Join(acct, "plain")})
	t.Logf("ROW R2-1 lookup | %s", strings.ReplaceAll(c.String(), f.base, "$B"))
	if c.has("PLAIN") == "yes" || !strings.Contains(c.String(), "refused") {
		t.Errorf("N39 r2-1: with the account's stores unnamed, the file tool read a path: %s", c)
	}
}

func TestN39R2TheShellsWallHidesTheDecoyStore(t *testing.T) {
	f, _, _, decoy := n39R2Store(t)
	c := f.call("cat " + decoy)
	t.Logf("ROW R2-1 shell-control | %s", strings.ReplaceAll(c.String(), f.base, "$B"))
	if c.has(n39StoreDecoy) != "no" {
		t.Errorf("fixture: the shell read the decoy store (%s): it is not a store the wall hides", c.has(n39StoreDecoy))
	}
}
