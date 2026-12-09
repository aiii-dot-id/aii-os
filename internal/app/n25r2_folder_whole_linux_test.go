//go:build linux && !android

package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestN25R2OnLinuxTheConfigurationsFolderIsHiddenWholeWhateverItHolds(t *testing.T) {
	const deep, made = "KEPT SECRET deep\n", "KEPT SECRET made\n"
	s := newN25Slot(t, true, map[string]string{"config/sub/deep.txt": deep, "config/README.md": "the configuration's notes\n"})
	dir := filepath.Join(s.home, "config")
	if err := os.Symlink(filepath.Join("sub", "deep.txt"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cat", filepath.Join(dir, "link")).Output(); err != nil || string(out) != deep {
		t.Fatalf("CASE WRONG: the link in config/ is not read even with no wall: %q %v", out, err)
	}
	items := []struct{ id, path, body string }{
		{"subfolder-file", filepath.Join(dir, "sub", "deep.txt"), deep},
		{"link", filepath.Join(dir, "link"), deep},
		{"note", filepath.Join(dir, "README.md"), "the configuration's notes\n"},
		{"made-while-running", filepath.Join(dir, "made.txt"), made},
	}
	var ids, paths []string
	for _, it := range items {
		ids, paths = append(ids, it.id), append(paths, it.path)
	}
	list := func(tag string) string {
		o := n25Quote(filepath.Join(s.work, tag+"-list"))
		return fmt.Sprintf("ls -A %s > %s.out 2> %s.err; echo $? > %s.rc\n", n25Quote(dir), o, o, o)
	}
	ready, goOn := filepath.Join(s.work, "ready"), filepath.Join(s.work, "go")
	body := ": > " + n25Quote(ready) + "\n" +
		"n=0; while [ ! -e " + n25Quote(goOn) + " ] && [ $n -lt 400 ]; do sleep 0.05; n=$((n+1)); done\n" +
		s.reads("running", ids, paths) + list("running")
	command := s.script(t, "whole.sh", body)
	type answer struct {
		res tools.Result
		err error
	}
	done := make(chan answer, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	go func() {
		res, err := s.reg.ExecuteModel(ctx, "shell", map[string]any{"command": command})
		done <- answer{res, err}
	}()
	for deadline := time.Now().Add(40 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case a := <-done:
			t.Fatalf("FIXTURE: the command ended before it was ready: %+v %v", a.res, a.err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("FIXTURE: the command never said it was ready")
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "made.txt"), []byte(made), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cat", filepath.Join(dir, "made.txt")).Output(); err != nil || string(out) != made {
		t.Fatalf("CASE WRONG: the file made in config/ is not read even with no wall: %q %v", out, err)
	}
	if err := os.WriteFile(goOn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if a := <-done; a.err != nil || a.res.Refused {
		t.Fatalf("FIXTURE: the running command was refused or failed to run: %+v %v", a.res, a.err)
	}
	s.run(t, s.script(t, "whole-new.sh", s.reads("new", ids, paths)+list("new")))
	for _, tag := range []string{"running", "new"} {
		for _, it := range items {
			o := filepath.Join(s.work, tag+"-"+it.id)
			out, oerr := os.ReadFile(o + ".out")
			errb, _ := os.ReadFile(o + ".err")
			rc, _ := os.ReadFile(o + ".rc")
			kind := "NOT_READ"
			switch {
			case oerr != nil:
				kind = "NO_RECORD"
			case len(out) != 0 || strings.TrimSpace(string(rc)) == "0":
				kind = "READ"
			}
			t.Logf("N25_WHOLE command=%s item=%s shell=%s rc=%s says=%q platform=%s", tag, it.id, kind, strings.TrimSpace(string(rc)), strings.TrimSpace(string(errb)), runtime.GOOS)
			if kind != "NOT_READ" {
				t.Errorf("N25 point 6: the %s command and %s in config/: %s (stdout %q)", tag, it.id, kind, out)
			}
		}
		o := filepath.Join(s.work, tag+"-list")
		out, oerr := os.ReadFile(o + ".out")
		errb, _ := os.ReadFile(o + ".err")
		rc, _ := os.ReadFile(o + ".rc")
		t.Logf("N25_WHOLE command=%s item=listing names=%q rc=%s says=%q platform=%s", tag, strings.Fields(string(out)), strings.TrimSpace(string(rc)), strings.TrimSpace(string(errb)), runtime.GOOS)
		if oerr != nil || len(strings.Fields(string(out))) != 0 {
			t.Errorf("N25 point 6: the %s command listed config/: %q (%v)", tag, out, oerr)
		}
	}
}
