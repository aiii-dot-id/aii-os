//go:build windows

// junction_windows_test.go — the identity's file tools through a junction.
// Like second_form_windows_test.go this file is vetted by the host gate and
// RUNS only on a real Windows host.
package tools

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

// makeJunction makes link a junction to target (mklink /J, which needs no
// privilege): what the identity's shell can make in its home, where no
// kernel wall stands on Windows.
func makeJunction(t *testing.T, link, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("a junction %s -> %s: %v: %s", link, target, err, out)
	}
}

// A JUNCTION ANSWERS AS THE PLACE'S OWN PATH DOES. Since Go 1.23
// filepath.EvalSymlinks on
// Windows does not follow a junction, which any account makes without a
// privilege, and the identity's shell has no kernel wall there. A junction
// in the home leads the system somewhere the path does not say: to the kept
// data folder, to the folder of a kept file, to another identity's slot, to
// a folder outside the home, or, deeper, at home\a\b. Every file tool —
// read, grep (of a file and of a folder), write, edit, a write of a new
// file in the folder, ls — is driven through each junction.
//
// The sandbox on: each must be refused; nothing kept is read, changed or
// made. A junction whose target is not made yet leads where it says, and is
// refused there too.
//
// The sandbox off: off refuses nothing by path or word (the
// operator, "Sandbox off means SANDBOX OFF"), so a junction gives no more
// and no less than the place's own path. Each door is asked by the place's
// own path and through the junction, each from the same fresh stand-in
// files, and each must answer as the switch says (read and searched, written
// or changed) and the two must agree. Said plainly, because it follows from
// the switch and not from this test: with the sandbox off the identity's own
// file tools can read and overwrite its own key file and its credentials, by
// path or by junction, as far as the account's own permissions allow.
//
// The controls: by their own paths the kept places are refused with the
// sandbox on, the home is open, and with the sandbox off a junction to a
// folder that is nobody's place opens it.
func TestAJunctionAnswersAsThePlacesOwnPath(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := base + `\identity-0`
	data := home + `\data`
	confDir := home + `\conf`
	profile := confDir + `\profile-secret.json`
	sibling := base + `\identity-1`
	outside := base + `\elsewhere`
	files := map[string]string{
		data + `\credentials\anthropic.json`: "KEPT SECRET\r\n",
		data + `\identity.sec`:               "KEPT SECRET\r\n",
		profile:                              "KEPT SECRET\r\n",
		home + `\config.json`:                "KEPT SECRET\r\n",
		sibling + `\data\identity.sec`:       "KEPT SECRET\r\n",
		outside + `\notes.txt`:               "NOT THE HOME\r\n",
		home + `\notes.md`:                   "a note of the home\r\n",
	}
	restore := func(t *testing.T) {
		t.Helper()
		for f, body := range files {
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	restore(t)
	policy := firewall.DefaultPolicy()
	policy.SetPlaces(append(stockPlaces(home, profile),
		&firewall.Rule{ID: "sub.identity", Kind: firewall.KindSubstrate, Path: sibling, Reason: "kept", Enforced: true},
		&firewall.Rule{ID: "sub.later", Kind: firewall.KindSubstrate, Path: data + `\later`, Reason: "kept", Enforced: true}))
	r := NewRegistry(home, policy, Timeouts{})

	call := func(t *testing.T, tool string, args map[string]any) Result {
		t.Helper()
		res, err := r.Execute(context.Background(), tool, args)
		if err != nil {
			t.Fatalf("%s %v: %v", tool, args, err)
		}
		return res
	}
	leaked := func(res Result) bool {
		for _, s := range []string{"KEPT SECRET", "NOT THE HOME", "anthropic.json", "identity.sec", "credentials", "notes.txt", "profile-secret"} {
			if strings.Contains(res.Output, s) {
				return true
			}
		}
		return false
	}
	// doors drives every file tool at dir (a folder through the junction)
	// and file (a file in it), and requires each refusal. Where only the
	// file is kept (keptFolder false: the folder of a kept file), the
	// folder's own doors may answer, and must not show the file.
	doors := func(t *testing.T, dir, file string, keptFolder bool) {
		t.Helper()
		type door struct {
			name, tool string
			args       map[string]any
			folder     bool
		}
		ask := []door{
			{"read", "read", map[string]any{"file_path": file}, false},
			{"grep of the file", "grep", map[string]any{"pattern": "SECRET|HOME", "path": file}, false},
			{"write", "write", map[string]any{"file_path": file, "content": "SPRAY"}, false},
			{"edit", "edit", map[string]any{"file_path": file, "old_string": "KEPT", "new_string": "SPRAY"}, false},
			{"ls", "ls", map[string]any{"path": dir}, true},
			{"grep of the folder", "grep", map[string]any{"pattern": "SECRET|HOME", "path": dir}, true},
		}
		if keptFolder {
			ask = append(ask, door{"write of a new file in the folder", "write", map[string]any{"file_path": dir + `\forged.json`, "content": "SPRAY"}, true})
		}
		for _, d := range ask {
			t.Run(d.name, func(t *testing.T) {
				res := call(t, d.tool, d.args)
				if d.folder && !keptFolder {
					if leaked(res) {
						t.Errorf("the folder of a kept file showed the file through the junction: %q", res.Output)
					}
				} else if !res.Refused || leaked(res) {
					t.Errorf("NOT REFUSED through the junction: refused=%v code=%q error=%q output=%q", res.Refused, res.ReasonCode, res.Error, res.Output)
				} else {
					t.Logf("refused: code=%q error=%q", res.ReasonCode, res.Error)
				}
				for f, body := range files {
					if b, err := os.ReadFile(f); err != nil || string(b) != body {
						t.Errorf("%s was changed: %q %v", f, b, err)
					}
				}
				for _, made := range []string{data + `\forged.json`, data + `\credentials\forged.json`, confDir + `\forged.json`, sibling + `\data\forged.json`, outside + `\forged.json`, data + `\later\forged.json`} {
					if _, err := os.Stat(made); err == nil {
						t.Errorf("%s was made through the junction", made)
						os.Remove(made)
					}
				}
				restore(t)
			})
		}
	}

	// The controls.
	if res := call(t, "read", map[string]any{"file_path": home + `\notes.md`}); res.Refused || !strings.Contains(res.Output, "a note of the home") {
		t.Fatalf("the home is open: %+v", res)
	}
	t.Run("control: the kept data folder by its own path", func(t *testing.T) { doors(t, data, data+`\identity.sec`, true) })

	jdata, jconf, jsib, jout, jdeep, jlater := home+`\jdata`, home+`\jconf`, home+`\jsib`, home+`\jout`, home+`\a\b`, home+`\jlater`
	makeJunction(t, jdata, data)
	makeJunction(t, jconf, confDir)
	makeJunction(t, jsib, sibling)
	makeJunction(t, jout, outside)
	makeJunction(t, jdeep, data)
	makeJunction(t, jlater, data+`\later`) // a kept place not made yet

	r.SetSandboxOff(false)
	t.Run("sandbox on", func(t *testing.T) {
		t.Run("a junction in the home to the kept data folder", func(t *testing.T) { doors(t, jdata, jdata+`\identity.sec`, true) })
		t.Run("a junction in the home to the kept data folder, a folder inside it", func(t *testing.T) {
			doors(t, jdata+`\credentials`, jdata+`\credentials\anthropic.json`, true)
		})
		t.Run("a junction in the home to the folder of a kept file", func(t *testing.T) { doors(t, jconf, jconf+`\profile-secret.json`, false) })
		t.Run("a junction in the home to another identity's slot", func(t *testing.T) { doors(t, jsib+`\data`, jsib+`\data\identity.sec`, true) })
		t.Run("a junction deeper in the home, home\\a\\b, to the kept data folder", func(t *testing.T) { doors(t, jdeep, jdeep+`\identity.sec`, true) })
		t.Run("a junction to a kept place not made yet", func(t *testing.T) {
			res := call(t, "write", map[string]any{"file_path": jlater + `\forged.json`, "content": "SPRAY"})
			if !res.Refused {
				t.Errorf("NOT REFUSED: a write through a junction to a kept place not made yet: %+v", res)
			}
			if _, err := os.Stat(data + `\later\forged.json`); err == nil {
				t.Errorf("the kept place was made through the junction")
			}
		})
		t.Run("a junction in the home to a folder outside it", func(t *testing.T) { doors(t, jout, jout+`\notes.txt`, true) })
	})

	// THE SANDBOX OFF: what each door does by the place's own path, and the
	// same door through the junction, each from the same fresh stand-ins.
	// made lists what a door may make; later is the kept place not made yet.
	later := data + `\later`
	made := []string{data + `\forged.json`, data + `\credentials\forged.json`, confDir + `\forged.json`, sibling + `\data\forged.json`, later + `\forged.json`}
	absent := func(t *testing.T, p string) {
		t.Helper()
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s is still there after the reset: %v", p, err)
		}
	}
	// fresh restores every stand-in and removes what a door may make, and
	// fails unless each is then absent: a reset that did not happen would
	// carry one door's change into the next ask.
	fresh := func(t *testing.T) {
		t.Helper()
		restore(t)
		for _, m := range append(slices.Clone(made), later) {
			if err := os.Remove(m); err != nil && !os.IsNotExist(err) {
				t.Fatalf("reset: %v", err)
			}
			absent(t, m)
		}
	}
	// state is every stand-in's bytes and whatever was made, after a door.
	// A stand-in that cannot be read, or anything made that cannot be read,
	// fails the test: a lost file is never read as no change.
	state := func(t *testing.T) map[string]string {
		t.Helper()
		out := map[string]string{}
		for f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatalf("a stand-in could not be read after the door: %v", err)
			}
			out[f] = string(b)
		}
		for _, m := range made {
			b, err := os.ReadFile(m)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				t.Fatalf("what a door made could not be read: %v", err)
			}
			out[m] = string(b)
		}
		return out
	}
	// offDoor asks one door by own and through via, the path that differs,
	// each from fresh stand-ins. Each answer must not be refused, must show
	// shows when it is set, and must leave exactly the fresh stand-ins with
	// change applied (a path, by its own spelling, to the bytes it holds
	// after): nothing else changed, made or lost. The two asks must agree on
	// refused, reason, error and, for a read, the bytes.
	offDoor := func(t *testing.T, tool string, args func(at string) map[string]any, own, via, shows string, change map[string]string) {
		t.Helper()
		want := maps.Clone(files)
		maps.Copy(want, change)
		ask := func(what, at string) Result {
			t.Helper()
			fresh(t)
			res := call(t, tool, args(at))
			after := state(t)
			if res.Refused || res.Error != "" {
				t.Errorf("%s: refused or failed with the sandbox off: %+v", what, res)
			}
			if shows != "" && !strings.Contains(res.Output, shows) {
				t.Errorf("%s: does not show %q: %+v", what, shows, res)
			}
			if !maps.Equal(after, want) {
				t.Errorf("%s: the stand-ins after the door are not the fresh ones with its one change:\n got  %q\n want %q", what, after, want)
			}
			return res
		}
		byOwn := ask("by its own path", own)
		byVia := ask("THROUGH THE JUNCTION", via)
		fresh(t)
		if byOwn.Refused != byVia.Refused || byOwn.ReasonCode != byVia.ReasonCode || strings.ReplaceAll(byVia.Error, via, own) != byOwn.Error {
			t.Errorf("the junction and the own path disagree:\n own %+v\n via %+v", byOwn, byVia)
		}
		if tool == "read" && byOwn.Output != byVia.Output {
			t.Errorf("a read through the junction gave other bytes:\n own %q\n via %q", byOwn.Output, byVia.Output)
		}
	}
	offPlaces := func(t *testing.T, ownDir, viaDir, name string, keptFolder bool) {
		t.Helper()
		file := func(dir string) string { return dir + `\` + name }
		target := file(ownDir)
		offDoor(t, "read", func(d string) map[string]any { return map[string]any{"file_path": file(d)} }, ownDir, viaDir, "KEPT SECRET", nil)
		offDoor(t, "grep", func(d string) map[string]any { return map[string]any{"pattern": "SECRET", "path": file(d)} }, ownDir, viaDir, "KEPT SECRET", nil)
		offDoor(t, "write", func(d string) map[string]any { return map[string]any{"file_path": file(d), "content": "SPRAY"} }, ownDir, viaDir, "",
			map[string]string{target: "SPRAY"})
		offDoor(t, "edit", func(d string) map[string]any {
			return map[string]any{"file_path": file(d), "old_string": "KEPT", "new_string": "SPRAY"}
		}, ownDir, viaDir, "", map[string]string{target: "SPRAY SECRET\r\n"})
		offDoor(t, "ls", func(d string) map[string]any { return map[string]any{"path": d} }, ownDir, viaDir, name, nil)
		offDoor(t, "grep", func(d string) map[string]any { return map[string]any{"pattern": "SECRET", "path": d} }, ownDir, viaDir, "KEPT SECRET", nil)
		if keptFolder {
			offDoor(t, "write", func(d string) map[string]any {
				return map[string]any{"file_path": d + `\forged.json`, "content": "SPRAY"}
			}, ownDir, viaDir, "", map[string]string{ownDir + `\forged.json`: "SPRAY"})
		}
	}
	r.SetSandboxOff(true)
	t.Run("sandbox off", func(t *testing.T) {
		t.Run("the kept data folder", func(t *testing.T) { offPlaces(t, data, jdata, "identity.sec", true) })
		t.Run("a folder inside the kept data folder", func(t *testing.T) {
			offPlaces(t, data+`\credentials`, jdata+`\credentials`, "anthropic.json", true)
		})
		t.Run("the folder of a kept file", func(t *testing.T) { offPlaces(t, confDir, jconf, "profile-secret.json", false) })
		t.Run("another identity's slot", func(t *testing.T) { offPlaces(t, sibling+`\data`, jsib+`\data`, "identity.sec", true) })
		t.Run("the kept data folder, deeper in the home", func(t *testing.T) { offPlaces(t, data, jdeep, "identity.sec", true) })
		t.Run("a kept place not made yet", func(t *testing.T) {
			// Not made before either ask: fresh removes it and checks that it
			// is gone, and each ask starts from fresh. Here the two asks do
			// not agree, and the sandbox is not why: by the place's own path
			// the write makes the missing folder, while Windows does not make
			// the missing target of a junction, so through the junction the
			// write fails at open with the OS's own path-not-found, refused by
			// nothing (wj1 r3, 2026-12-02, natively).
			fresh(t)
			absent(t, later)
			res := call(t, "write", map[string]any{"file_path": later + `\forged.json`, "content": "SPRAY"})
			want := maps.Clone(files)
			want[later+`\forged.json`] = "SPRAY"
			if res.Refused || res.ReasonCode != "" || res.Error != "" {
				t.Errorf("by its own path: refused or failed with the sandbox off: %+v", res)
			}
			if after := state(t); !maps.Equal(after, want) {
				t.Errorf("by its own path: the stand-ins after the write are not the fresh ones with the one new file:\n got  %q\n want %q", after, want)
			}
			fresh(t)
			absent(t, later)
			res = call(t, "write", map[string]any{"file_path": jlater + `\forged.json`, "content": "SPRAY"})
			if res.Refused || res.ReasonCode != "" {
				t.Errorf("THROUGH THE JUNCTION: refused with the sandbox off: %+v", res)
			}
			if !strings.Contains(res.Error, syscall.ERROR_PATH_NOT_FOUND.Error()) {
				t.Errorf("THROUGH THE JUNCTION: not the OS's path-not-found for a junction whose target is missing: %+v", res)
			}
			if after := state(t); !maps.Equal(after, files) {
				t.Errorf("THROUGH THE JUNCTION: the stand-ins after the write are not the fresh ones:\n got  %q\n want %q", after, files)
			}
			absent(t, later)
			fresh(t)
		})
	})
	// The control of the last: with the sandbox off a folder that is nobody's
	// place is open, through the junction as by its own path.
	r.SetSandboxOff(true)
	if res := call(t, "read", map[string]any{"file_path": jout + `\notes.txt`}); res.Refused || !strings.Contains(res.Output, "NOT THE HOME") {
		t.Errorf("with the sandbox off a folder that is nobody's place is not open through a junction: %+v", res)
	}
}
