//go:build linux && !android

package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func TestN25OnLinuxAnOldLayoutHomeIsRefusedItsShell(t *testing.T) {
	s := newN25Slot(t, false, nil)
	var ids, paths []string
	for _, it := range s.items {
		ids, paths = append(ids, it.id), append(paths, it.path)
	}
	marker := filepath.Join(s.work, "ran")
	command := s.script(t, "old.sh", ": > "+n25Quote(marker)+"\n"+s.reads("old", ids, paths))
	res, err := s.reg.ExecuteModel(context.Background(), "shell", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	t.Logf("N25_SHELL_ADMISSION case=old-layout refused=%v reason=%q says=%q platform=%s", res.Refused, res.ReasonCode, res.Error, runtime.GOOS)
	if !res.Refused {

		for _, r := range s.replacedWhileRunning(t, "old-layout") {
			if r.before != "DENIED" {
				t.Errorf("FIXTURE: %s was not DENIED before the replace (%s), so the wall was not keeping it", r.item, r.before)
			}
		}
		t.Fatalf("N25 B2: a home on the old layout was not refused its shell (the N25_ROW lines above are what its wall kept)")
	}
	if res.ReasonCode != n25KeptCode {
		t.Errorf("N25 B2 (r3 point 2): the refusal's reason is %q, not its own %q", res.ReasonCode, n25KeptCode)
	}
	if strings.Contains(res.Error, "could not be built") || strings.Contains(res.Error, "move") {
		t.Errorf("N25 B2 (r3 point 2): the refusal says a wall could not be built, or that a file can be moved: %q", res.Error)
	}
	for _, want := range []string{"the shell did not run: the host keeps these files directly in folders your shell may write: ", n25KeptWritable, s.items[0].path, s.items[1].path, "Your operator is told."} {
		if !strings.Contains(res.Error, want) {
			t.Errorf("N25 B2: the refusal does not say %q: %q", want, res.Error)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Errorf("N25 B2: the command ran in a home the shell is refused")
	}
	for _, it := range s.items {
		kind, seen := s.classify("old", it.id, it.old, "\x00never")
		if strings.Contains(res.Output, strings.TrimSpace(it.old)) || !strings.Contains(seen, "a record is missing") {
			t.Errorf("N25 B2: %s was asked for behind a refused shell: %s %s output=%q", it.id, kind, seen, res.Output)
		}
		t.Logf("N25_ROW case=old-layout item=%s before=SHELL_REFUSED after_same_command=SHELL_REFUSED new_command=SHELL_REFUSED write_after=- inode_before=- inode_after=- platform=%s", it.id, runtime.GOOS)
	}

	again, err := s.reg.ExecuteModel(context.Background(), "shell", map[string]any{"command": "echo N25-RAN"})
	if err != nil || !again.Refused || !strings.Contains(again.Error, n25KeptWritable) || strings.Contains(again.Output, "N25-RAN") {
		t.Errorf("N25 B2: the next call was not refused the same way: %+v (%v)", again, err)
	}

	say := func(what string, res tools.Result) {
		t.Logf("N25_FILE_TOOL case=old-layout %s refused=%v reason=%q says=%q platform=%s", what, res.Refused, res.ReasonCode, res.Error, runtime.GOOS)
	}
	note := filepath.Join(s.home, "n25", "note.txt")
	write, werr := s.reg.Execute(t.Context(), "write", map[string]any{"file_path": note, "content": "a note of the home\n"})
	say("write n25/note.txt", write)
	read, rerr := s.reg.Execute(t.Context(), "read", map[string]any{"file_path": note})
	say("read n25/note.txt", read)
	if werr != nil || rerr != nil || write.Refused || read.Refused || !strings.Contains(read.Output, "a note of the home") {
		t.Errorf("N25 B2: the file tools lost the home with the shell: %+v %+v (%v, %v)", write, read, werr, rerr)
	}
	for _, it := range s.items {
		read, err := s.reg.Execute(t.Context(), "read", map[string]any{"file_path": it.path})
		say("read "+filepath.Base(it.path), read)
		if err != nil || !read.Refused || read.ReasonCode != tools.ReasonPathRefused || strings.Contains(read.Output, strings.TrimSpace(it.old)) {
			t.Errorf("N25 B2: the file tools read %s: %+v (%v)", it.id, read, err)
		}
	}

	c := newN25Slot(t, true, nil)
	if res := c.run(t, "echo N25-CONTROL-RAN"); !strings.Contains(res.Output, "N25-CONTROL-RAN") {
		t.Errorf("N25 B2 control: a home on the new layout did not run its shell: %+v", res)
	}
}
