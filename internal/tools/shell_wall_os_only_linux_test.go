//go:build linux && !android

package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lexStoreSlot(t *testing.T) linuxWall {
	t.Helper()
	f := newLinuxWall(t)
	for path, body := range map[string]string{
		filepath.Join(f.home, "data", "aii.db"):       "KEPT SECRET\n",
		filepath.Join(f.home, "data", "ledger.jsonl"): "KEPT SECRET\n",
		filepath.Join(f.home, "free.db"):              lexFree + "\n",
		filepath.Join(f.home, "open", "free.db"):      lexFree + "\n",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{"aii.db": "data/aii.db", "ledger.jsonl": "data/ledger.jsonl"} {
		if err := os.Symlink(target, filepath.Join(f.home, link)); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestOnLinuxEachLexicalReadOfTheStoreMeetsTheWallAlone(t *testing.T) {
	requireShellWall(t)
	for i, c := range lexReadCases {
		name := fmt.Sprintf("case_%02d", i+1)
		t.Run(name, func(t *testing.T) {
			if c.unmeasured != "" {
				t.Logf("ROW %s | %q | unmeasured: %s", name, c.cmd, c.unmeasured)
				return
			}
			open := lexObserve(lexStoreSlot(t).unwalled(t, c.cmd))
			walled := lexObserve(lexStoreSlot(t).walled(t, c.cmd))
			twin := lexObserve(lexStoreSlot(t).walled(t, c.twin))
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

func TestOnLinuxTheFalseRefusalClassesRunBehindTheWall(t *testing.T) {
	requireShellWall(t)
	f := lexStoreSlot(t)
	for _, c := range []struct{ class, cmd, want, unmeasured string }{
		{"1 prose in a here-document body", "cat <<EOF\nthe data is in aii.db and the ledger\nEOF", "the data is in aii.db", ""},
		{"2 git log with && and a redirect", "git init -q repo && cd repo && git -c user.name=t -c user.email=t@t.invalid commit -q --allow-empty -m first && git log --oneline > ../log.txt && cat ../log.txt", "first", ""},
		{"3 a remote path inside ssh", "", "", "no remote host answers here, so the remote command's effect cannot be observed"},
		{"4 a quoted test string", `[ "aii.db" = "aii.db" ] && echo same`, "same", ""},
		{"5 an arithmetic *", "echo $(( 6 * 7 ))", "42", ""},
		{"6 a relative path after cd", "cd " + q(f.root) + " && cat work.txt", "granted work", ""},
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
