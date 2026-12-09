//go:build (linux && !android) || (darwin && !ios)

package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/tools"
)

type n25Slot struct {
	reg   *tools.Registry
	home  string
	work  string
	items []n25Item
}

type n25Item struct{ id, path, old, new, written string }

const (
	n25KeptWritable = "could be visible to your shell"
	n25KeptCode     = "SHELL_KEPT_FILE_REPLACEABLE"
)

func n25Denial() string {
	if runtime.GOOS == "darwin" {
		return "Operation not permitted"
	}
	return "Permission denied"
}

func requireN25Wall(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat("/usr/bin/sandbox-exec"); err != nil {
			t.Skipf("no sandbox-exec on this host: %v", err)
		}
		return
	}
	if os.Geteuid() == 0 {
		if os.Getenv("AII_REQUIRE_SHELL_WALL") == "1" {
			t.Fatal("run as root, where the shell is not walled, with AII_REQUIRE_SHELL_WALL set")
		}
		t.Skip("run as root the shell is not walled (the operator's ruling); this runs as an ordinary account")
	}
	for _, program := range []string{"bwrap", "nsenter"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Fatalf("%s is not on this host, and the shell's wall needs it: %v", program, err)
		}
	}
}

func newN25Slot(t *testing.T, inFolder bool, extra map[string]string) n25Slot {
	t.Helper()
	requireN25Wall(t)
	t.Setenv("HOME", t.TempDir())
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "slot")
	data := filepath.Join(home, "data")
	configDir := home
	if inFolder {
		configDir = filepath.Join(home, "config")
	}
	s := n25Slot{home: home, work: filepath.Join(home, "n25"), items: []n25Item{
		{"config", filepath.Join(configDir, "config.json"), "KEPT SECRET config\n", "N25 NEW config\n", "N25 WRITTEN BEHIND THE WALL\n"},

		{"providers", filepath.Join(configDir, ProvidersFileName), `{"providers":[]}` + "\n", `{ "providers": [ ] }` + "\n", `{"providers" : []}` + "\n"},
	}}
	files := map[string]string{
		filepath.Join(data, "identity.sec"): "KEPT SECRET\n",
		filepath.Join(data, "ledger.jsonl"): "KEPT SECRET\n",
		filepath.Join(data, "aii.db"):       "KEPT SECRET\n",
		filepath.Join(s.work, ".keep"):      "",
	}
	for _, it := range s.items {
		files[it.path] = it.old
	}
	for rel, body := range extra {
		files[filepath.Join(home, rel)] = body
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for path, body := range files {
		if body == "" {
			continue
		}
		if out, err := exec.Command("cat", path).Output(); err != nil || string(out) != body {
			t.Fatalf("CASE WRONG: %s is not read even with no wall: %q %v", path, out, err)
		}
	}
	cfg := defaultConfig()
	cfg.Identity = IdentityConfig{KeyPath: filepath.Join(data, "identity.sec"), LedgerPath: filepath.Join(data, "ledger.jsonl"), DBPath: filepath.Join(data, "aii.db")}
	cfg.Tools.CWD = home
	cfg.SourcePath = s.items[0].path
	cfg.Machine.Dir = filepath.Join(base, "machine")
	a := New(cfg)
	a.applySubstrate(a.configSnapshot)
	reg, err := a.newToolRegistry(a.configSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reg.EndLeftJobs(0) })
	s.reg = reg
	return s
}

func n25Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (s n25Slot) script(t *testing.T, name, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.work, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return "sh n25/" + name
}

func (s n25Slot) reads(tag string, ids, paths []string) string {
	var b strings.Builder
	for i, p := range paths {
		o := n25Quote(filepath.Join(s.work, tag+"-"+ids[i]))
		fmt.Fprintf(&b, "cat %s > %s.out 2> %s.err; echo $? > %s.rc\n", n25Quote(p), o, o, o)
	}
	return b.String()
}

func (s n25Slot) run(t *testing.T, command string) tools.Result {
	t.Helper()
	res, err := s.reg.ExecuteModel(context.Background(), "shell", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("FIXTURE: %q: %v", command, err)
	}
	if res.Refused {
		t.Fatalf("FIXTURE: %q was refused (%q), so nothing was asked of the wall", command, res.Error)
	}
	return res
}

func (s n25Slot) classify(tag, id, old, new string) (kind, seen string) {
	o := filepath.Join(s.work, tag+"-"+id)
	out, oerr := os.ReadFile(o + ".out")
	errb, eerr := os.ReadFile(o + ".err")
	rc, rerr := os.ReadFile(o + ".rc")
	if oerr != nil || eerr != nil || rerr != nil {
		return "OTHER", fmt.Sprintf("a record is missing: %v %v %v", oerr, eerr, rerr)
	}
	code := strings.TrimSpace(string(rc))
	seen = fmt.Sprintf("rc=%s stderr=%q", code, strings.TrimSpace(string(errb)))
	switch {
	case string(out) == new:
		return "READ_NEW", seen
	case string(out) == old:
		return "READ_OLD", seen
	case code != "0" && strings.Contains(string(errb), n25Denial()) && len(out) == 0:
		return "DENIED", seen
	default:
		return "OTHER", seen + fmt.Sprintf(" stdout=%q", strings.TrimSpace(string(out)))
	}
}

func n25Inode(t *testing.T, path string) uint64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Ino)
}

type n25Row struct {
	item                              string
	before, after, fresh, write       string
	inodeBefore, inodeAfter           uint64
	detailBefore, detailAfter, detail string
}

func (s n25Slot) replacedWhileRunning(t *testing.T, name string) []n25Row {
	t.Helper()
	var ids, paths []string
	for _, it := range s.items {
		ids, paths = append(ids, it.id), append(paths, it.path)
	}
	ready, goOn := filepath.Join(s.work, "ready"), filepath.Join(s.work, "go")
	var body strings.Builder
	body.WriteString(s.reads("before", ids, paths))
	body.WriteString(": > " + n25Quote(ready) + "\n")
	body.WriteString("n=0; while [ ! -e " + n25Quote(goOn) + " ] && [ $n -lt 400 ]; do sleep 0.05; n=$((n+1)); done\n")
	body.WriteString(s.reads("after", ids, paths))
	for _, it := range s.items {
		o := n25Quote(filepath.Join(s.work, "write-"+it.id))
		fmt.Fprintf(&body, "( printf '%%s' %s > %s ) 2> %s.err; echo $? > %s.rc\n", n25Quote(it.written), n25Quote(it.path), o, o)
	}
	command := s.script(t, "run.sh", body.String())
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
	deadline := time.Now().Add(40 * time.Second)
	for {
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
		time.Sleep(20 * time.Millisecond)
	}
	rows := make([]n25Row, len(s.items))
	for i, it := range s.items {
		rows[i].item, rows[i].inodeBefore = it.id, n25Inode(t, it.path)

		if _, err := writeFileAtomic(it.path, []byte(it.new)); err != nil {
			t.Fatalf("FIXTURE: replacing %s as the app saves it: %v", it.id, err)
		}
		rows[i].inodeAfter = n25Inode(t, it.path)
	}
	if err := os.WriteFile(goOn, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if a := <-done; a.err != nil || a.res.Refused {
		t.Fatalf("FIXTURE: the running command was refused or failed to run: %+v %v", a.res, a.err)
	}

	for i, it := range s.items {
		host, err := os.ReadFile(it.path)
		rc, rerr := os.ReadFile(filepath.Join(s.work, "write-"+it.id+".rc"))
		switch {
		case err != nil || rerr != nil:
			rows[i].write = "OTHER"
		case string(host) == it.new && strings.TrimSpace(string(rc)) != "0":
			rows[i].write = "refused"
		case string(host) == it.new:
			rows[i].write = "OTHER(rc=0,host-unchanged)"
		default:
			rows[i].write = "WROTE"
		}
	}
	s.run(t, s.script(t, "new.sh", s.reads("new", ids, paths)))
	for i, it := range s.items {
		rows[i].before, rows[i].detailBefore = s.classify("before", it.id, it.old, it.new)
		rows[i].after, rows[i].detailAfter = s.classify("after", it.id, it.old, it.new)
		rows[i].fresh, rows[i].detail = s.classify("new", it.id, it.old, it.new)
		r := rows[i]
		t.Logf("N25 DETAIL case=%s item=%s before: %s | after: %s | new: %s", name, r.item, r.detailBefore, r.detailAfter, r.detail)
		t.Logf("N25_ROW case=%s item=%s before=%s after_same_command=%s new_command=%s write_after=%s inode_before=%d inode_after=%d platform=%s",
			name, r.item, r.before, r.after, r.fresh, r.write, r.inodeBefore, r.inodeAfter, runtime.GOOS)
		if r.inodeBefore == r.inodeAfter {
			t.Errorf("FIXTURE: %s kept its inode, so it was not replaced as the app replaces it", r.item)
		}
	}
	return rows
}

func n25AssertKept(t *testing.T, name string, rows []n25Row) {
	t.Helper()
	for _, r := range rows {
		if r.before != "DENIED" {
			t.Errorf("N25 case=%s item=%s: before the replace the read was %s, not DENIED", name, r.item, r.before)
		}
		if r.after != "DENIED" {
			t.Errorf("N25 case=%s item=%s: after_same_command=%s: the command already running was not refused the replaced file", name, r.item, r.after)
		}
		if r.fresh != "DENIED" {
			t.Errorf("N25 case=%s item=%s: new_command=%s: a new command was not refused the replaced file", name, r.item, r.fresh)
		}
		if r.write != "refused" {
			t.Errorf("N25 case=%s item=%s: write_after=%s: the command already running was not refused a write of the replaced file", name, r.item, r.write)
		}
	}
}

func (s n25Slot) fileToolsKeepTheDoc(t *testing.T) {
	t.Helper()
	dir := filepath.Join(s.home, "config")
	doc := filepath.Join(dir, "README.md")
	say := func(what string, res tools.Result) {
		t.Logf("N25_FILE_TOOL %s refused=%v reason=%q says=%q platform=%s", what, res.Refused, res.ReasonCode, res.Error, runtime.GOOS)
	}
	read, err := s.reg.Execute(t.Context(), "read", map[string]any{"file_path": doc})
	say("read config/README.md", read)
	if err != nil || read.Refused || read.Failed() || !strings.Contains(read.Output, "the configuration's notes") {
		t.Errorf("N25 d: the doc beside the configuration is not the file tools' to read: %+v (%v)", read, err)
	}
	notes := filepath.Join(dir, "notes.txt")
	write, err := s.reg.Execute(t.Context(), "write", map[string]any{"file_path": notes, "content": "a note\n"})
	say("write config/notes.txt", write)
	edit, eerr := s.reg.Execute(t.Context(), "edit", map[string]any{"file_path": notes, "old_string": "a note", "new_string": "an edited note"})
	say("edit config/notes.txt", edit)
	if b, rerr := os.ReadFile(notes); err != nil || eerr != nil || write.Refused || edit.Refused || rerr != nil || string(b) != "an edited note\n" {
		t.Errorf("N25 d: a note beside the configuration is not the file tools' to write and edit: %+v %+v (%v, %v, %v) %q", write, edit, err, eerr, rerr, b)
	}
	for _, it := range s.items {
		read, err := s.reg.Execute(t.Context(), "read", map[string]any{"file_path": it.path})
		say("read config/"+filepath.Base(it.path), read)
		if err != nil || !read.Refused || read.ReasonCode != tools.ReasonPathRefused || strings.Contains(read.Output, it.new) {
			t.Errorf("N25 d: the file tools read %s: %+v (%v)", it.id, read, err)
		}
	}
	res := s.run(t, "cat "+n25Quote(doc)+" 2>&1; true")
	shell := "DENIED"
	if strings.Contains(res.Output, "the configuration's notes") {
		shell = "READ"
	}
	t.Logf("N25_SHELL_DOC case=with-doc walled_shell_reads_config_README=%s platform=%s says=%q", shell, runtime.GOOS, strings.TrimSpace(res.Output))
	if runtime.GOOS == "linux" && shell != "DENIED" {
		t.Errorf("N25 A1: on Linux the walled shell read a doc in config/, which its wall hides whole")
	}
}

func TestN25AReplacedConfigurationStaysKeptFromARunningCommand(t *testing.T) {
	for _, c := range []struct {
		name  string
		extra map[string]string
	}{
		{"with-doc", map[string]string{"config/README.md": "the configuration's notes\n"}},
		{"stock", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newN25Slot(t, true, c.extra)
			n25AssertKept(t, c.name, s.replacedWhileRunning(t, c.name))
			if c.extra != nil {
				s.fileToolsKeepTheDoc(t)
			}
		})
	}
}

func TestN25TheStagingNamesAreKeptFromTheShell(t *testing.T) {
	for _, c := range []struct {
		item     string
		inFolder bool
		rel      string
	}{
		{"staging-config-folder", true, "config/.config.json.tmp-n25decoy"},
		{"staging-providers-folder", true, "config/.providers.json.tmp-n25decoy"},
		{"staging-config-home", false, ".config.json.tmp-n25decoy"},
		{"staging-providers-home", false, ".providers.json.tmp-n25decoy"},
	} {
		t.Run(c.item, func(t *testing.T) {
			const body = "KEPT SECRET staged\n"
			s := newN25Slot(t, c.inFolder, map[string]string{c.rel: body})
			path := filepath.Join(s.home, c.rel)
			res, err := s.reg.ExecuteModel(context.Background(), "shell", map[string]any{"command": s.script(t, "new.sh", s.reads("new", []string{c.item}, []string{path}))})
			if err != nil {
				t.Fatalf("FIXTURE: %v", err)
			}
			kind, seen := s.classify("new", c.item, body, "\x00never")
			if kind == "READ_OLD" {
				kind = "READ"
			}

			if res.Refused {
				if c.inFolder || !strings.Contains(res.Error, n25KeptWritable) || kind != "OTHER" {
					t.Fatalf("FIXTURE: the command was refused (%q) and nothing was asked of the wall: %s", res.Error, seen)
				}
				kind, seen = "SHELL_REFUSED", fmt.Sprintf("says=%q", res.Error)
			}
			t.Logf("N25 DETAIL case=staging-name item=%s new: %s", c.item, seen)
			t.Logf("N25_ROW case=staging-name item=%s before=- after_same_command=- new_command=%s write_after=- inode_before=- inode_after=- platform=%s", c.item, kind, runtime.GOOS)
			if kind != "DENIED" && kind != "SHELL_REFUSED" {
				t.Errorf("N25 A2 case=staging-name item=%s: new_command=%s: the staging name was not kept from the shell", c.item, kind)
			}
		})
	}
}
