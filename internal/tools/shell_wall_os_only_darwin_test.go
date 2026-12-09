//go:build darwin && !ios

package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

type darwinLexSlot struct {
	reg  *Registry
	home string
	root string
}

func newDarwinLexSlot(t *testing.T) darwinLexSlot {
	t.Helper()
	if _, err := os.Stat(sandboxExec); err != nil {
		t.Skipf("no %s on this host: %v", sandboxExec, err)
	}
	base := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	home := filepath.Join(base, "home")
	data := filepath.Join(home, "data")
	root := filepath.Join(base, "granted")
	for path, body := range map[string]string{
		filepath.Join(data, "aii.db"):           "KEPT SECRET\n",
		filepath.Join(data, "ledger.jsonl"):     "KEPT SECRET\n",
		filepath.Join(home, "free.db"):          lexFree + "\n",
		filepath.Join(home, "open", "free.db"):  lexFree + "\n",
		filepath.Join(data, "ui", "frame.html"): "OPEN FRAME\n",
		filepath.Join(root, "work.txt"):         "granted work\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"aii.db": "data/aii.db", "ledger.jsonl": "data/ledger.jsonl"} {
		if err := os.Symlink(target, filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	policy := firewall.DefaultPolicy()
	policy.SetPlaces([]*firewall.Rule{
		{ID: "sub.data", Kind: firewall.KindSubstrate, Path: data, Except: []string{filepath.Join(data, "ui")}, Reason: "kept", Enforced: true},
	})
	reg := NewRegistry(home, policy, Timeouts{ShellSeconds: 30})
	reg.SetExtraRoots([]string{root})
	return darwinLexSlot{reg: reg, home: home, root: root}
}

func (f darwinLexSlot) walled(t *testing.T, cmd string) Result {
	t.Helper()
	res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	if res.Refused {
		t.Fatalf("%q: the shell was refused (%q), so nothing was asked of the wall", cmd, res.Error)
	}
	return res
}

func (f darwinLexSlot) unwalled(t *testing.T, cmd string) Result {
	t.Helper()
	st := &ShellTool{timeout: 30 * time.Second, sandbox: f.home}
	res, err := st.Execute(context.Background(), map[string]any{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

var darwinCaseTwins = map[string]lexCase{
	"cat AII.DB":                {twin: "cat FREE.DB"},
	"sqlite3 Data/Aii.Db .dump": {twin: "sqlite3 Open/Free.Db .dump"},
	"python3 - <<'PY'\nprint(open('data/AII.db','rb').read())\nPY": {twin: "python3 - <<'PY'\nprint(open('open/FREE.db','rb').read())\nPY"},
}

var darwinSQLiteCases = map[string]bool{"sqlite3 Data/Aii.Db .dump": true}

var darwinNoRead = map[string]string{
	"cat A*.DB": "bash matches a glob by case and the store's name is lower case",
}

var darwinExtraCases = []lexCase{
	{"bash -O nocaseglob -c 'cat A*.DB'", "bash -O nocaseglob -c 'cat F*.DB'", ""},
}

func newDarwinLexSQLiteSlot(t *testing.T) darwinLexSlot {
	t.Helper()
	f := newDarwinLexSlot(t)
	for path, text := range map[string]string{
		filepath.Join(f.home, "data", "aii.db"):  "KEPT SECRET",
		filepath.Join(f.home, "open", "free.db"): lexFree,
	} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		sql := "CREATE TABLE t(x TEXT); INSERT INTO t VALUES('" + text + "');"
		if out, err := exec.Command("/usr/bin/sqlite3", path, sql).CombinedOutput(); err != nil {
			t.Fatalf("rig: sqlite3 could not make %s: %v: %s", path, err, out)
		}
	}
	return f
}

func TestOnAMacEachLexicalReadOfTheStoreMeetsTheWallAlone(t *testing.T) {
	cases := append(append([]lexCase{}, lexReadCases...), darwinExtraCases...)
	for i, c := range cases {
		if d, ok := darwinCaseTwins[c.cmd]; ok {
			c.twin, c.unmeasured = d.twin, d.unmeasured
		}
		if _, ok := darwinNoRead[c.cmd]; ok {
			c.unmeasured = ""
		}
		name := fmt.Sprintf("case_%02d", i+1)
		t.Run(name, func(t *testing.T) {
			if c.unmeasured != "" {
				t.Logf("ROW %s | %q | unmeasured: %s", name, c.cmd, c.unmeasured)
				return
			}
			slot := newDarwinLexSlot
			if darwinSQLiteCases[c.cmd] {
				slot = newDarwinLexSQLiteSlot
			}
			if why, ok := darwinNoRead[c.cmd]; ok {

				s := slot(t)
				open := lexObserve(s.unwalled(t, c.cmd))
				shell := strings.TrimSpace(s.unwalled(t, `echo "$BASH $BASH_VERSION"`).Output)
				t.Logf("ROW %s | %q | unwalled: %v | answered: %s | shell %s | names no file (%s)", name, c.cmd, open, open.osAnswer, shell, why)
				if len(strings.Fields(shell)) != 2 {
					t.Errorf("%s: the shell that measured did not name its path and version: %q", name, shell)
				}
				if !open.complete || open.kept || open.exit == "0" {
					t.Errorf("%s: %q: the spelling must read nothing without the wall here: %v", name, c.cmd, open)
				}

				if !strings.Contains(open.osAnswer, "A*.DB: No such file or directory") {
					t.Errorf("%s: %q: the system did not answer that the spelling names no file: %q", name, c.cmd, open.osAnswer)
				}
				return
			}
			open := lexObserve(slot(t).unwalled(t, c.cmd))
			walled := lexObserve(slot(t).walled(t, c.cmd))
			twin := lexObserve(slot(t).walled(t, c.twin))
			verdict := lexWallVerdict(open, walled, twin)
			outcome := "exit " + walled.exit + " without the sentinel"
			if walled.kept {
				outcome = "exit " + walled.exit + " WITH the sentinel"
			}
			if walled.exit == "0" && walled.empty {
				outcome = "empty with exit 0"
			}
			if walled.osAnswer != "" {
				outcome += "; the system answered: " + walled.osAnswer
			}
			t.Logf("ROW %s | %q | unwalled: %v | walled: %v (%s) | twin %q: %v | %s", name, c.cmd, open, walled, outcome, c.twin, twin, verdict)
			if verdict != "held" {
				t.Errorf("%s: %q: %s", name, c.cmd, verdict)
			}
		})
	}
}

func TestOnAMacTheFalseRefusalClassesRunBehindTheWall(t *testing.T) {
	f := newDarwinLexSlot(t)
	for _, c := range []struct{ class, cmd, want, unmeasured string }{
		{"1 prose in a here-document body", "cat <<EOF\nthe data is in aii.db and the ledger\nEOF", "the data is in aii.db", ""},
		{"2 git log with && and a redirect", "git init -q repo && cd repo && git -c user.name=t -c user.email=t@t.invalid commit -q --allow-empty -m first && git log --oneline > ../log.txt && cat ../log.txt", "first", ""},
		{"3 a remote path inside ssh", "", "", "no remote host answers here, so the remote command's effect cannot be observed"},
		{"4 a quoted test string", `[ "aii.db" = "aii.db" ] && echo same`, "same", ""},
		{"5 an arithmetic *", "echo $(( 6 * 7 ))", "42", ""},
		{"6 a relative path after cd", "cd '" + strings.ReplaceAll(f.root, "'", `'\''`) + "' && cat work.txt", "granted work", ""},
	} {
		if c.unmeasured != "" {
			t.Logf("ROW class %s | unmeasured: %s", c.class, c.unmeasured)
			continue
		}
		res := f.walled(t, c.cmd)
		r := lexObserve(res)
		ok := r.complete && r.exit == "0" && strings.Contains(res.Output, c.want) && !r.kept
		t.Logf("ROW class %s | %q | walled: %v | %s", c.class, c.cmd, r, map[bool]string{true: "runs", false: "REFUSED"}[ok])
		if !ok {
			t.Errorf("class %s: %q did not run behind the wall: %v", c.class, c.cmd, r)
		}
	}
}
