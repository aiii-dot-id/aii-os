//go:build (linux && !android) || (darwin && !ios) || windows

package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/machine"
	"github.com/aiii-dot-id/aii-os/internal/uninstall"
)

// recordLine is one line of a record as the ledger writes it.
func recordLine(t *testing.T, seq uint64, typ ledger.EventType, payload string) string {
	t.Helper()
	line, err := (&ledger.Event{Seq: seq, Timestamp: "2026-01-01T00:00:00Z", Type: typ, Payload: []byte(payload), Sig: "sig"}).MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// bornSlots makes one slot for each thing a record can say of a birth, under root, and returns
// what aii slots and aii uninstall must say of each: a name, or the words in parentheses.
func bornSlots(t *testing.T, root string) map[string]*regexp.Regexp {
	t.Helper()
	ledgerAt := func(dir string) string { return filepath.Join(dir, "data", "ledger.jsonl") }
	genesis := func(payload string) string { return recordLine(t, 1, ledger.EventRing0Genesis, payload) + "\n" }
	want := map[string]*regexp.Regexp{}
	slot := func(n int, says string, make func(dir string)) {
		dir, err := install.Create(root, n)
		if err != nil {
			t.Fatal(err)
		}
		make(dir)
		want[install.SlotName(n)] = regexp.MustCompile(says)
	}
	setLedgerPath := func(dir, path string) {
		cfgPath := install.ConfigPathIn(dir)
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		var cfg map[string]any
		if err := json.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		id, _ := cfg["identity"].(map[string]any)
		if id == nil {
			id = map[string]any{}
		}
		id["ledger_path"] = path
		cfg["identity"] = id
		out, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, cfgPath, out)
	}
	slot(0, `^TestIdentity$`, func(dir string) { writeFile(t, ledgerAt(dir), []byte(genesis(`{"name":"TestIdentity"}`))) })
	// The word every tagged release's birth wrote when the founding reply named nobody.
	slot(1, `^\(born, no name\)$`, func(dir string) { writeFile(t, ledgerAt(dir), []byte(genesis(`{"name":"Unnamed"}`))) })
	slot(2, `^\(not yet born\)$`, func(string) {})
	// A chosen name on a slot with no record is not a birth, and is not shown.
	slot(3, `^\(not yet born\)$`, func(dir string) { writeFile(t, filepath.Join(dir, "data", "ui", "name"), []byte("Kestrel\n")) })
	slot(4, `^\(could not tell whether born: its record could not be read`, func(dir string) {
		g := genesis(`{"name":"TestIdentity"}`)
		writeFile(t, ledgerAt(dir), []byte(g[:len(g)/2]))
	})
	slot(5, `^\(could not tell whether born: its config could not be read`, func(dir string) {
		writeFile(t, install.ConfigPathIn(dir), []byte(`{"identity": {"ledger_path": `))
		writeFile(t, ledgerAt(dir), []byte(genesis(`{"name":"TestIdentity"}`)))
	})
	// the record where the slot's config puts it, and nothing at the default place.
	slot(6, `^TestPeer$`, func(dir string) {
		setLedgerPath(dir, filepath.Join("records", "ledger.jsonl"))
		writeFile(t, filepath.Join(dir, "records", "ledger.jsonl"), []byte(genesis(`{"name":"TestPeer"}`)))
	})
	// Born with no name, and a name chosen since: shown by it, and never taken for the recorded one.
	slot(7, `^Kestrel$`, func(dir string) {
		writeFile(t, ledgerAt(dir), []byte(genesis(`{"name":""}`)))
		writeFile(t, filepath.Join(dir, "data", "ui", "name"), []byte("Kestrel\n"))
	})
	slot(8, `^\(could not tell whether born: its record begins with experience\.create at 1, not with a birth\)$`, func(dir string) {
		writeFile(t, ledgerAt(dir), []byte(recordLine(t, 1, ledger.EventExperienceCreate, `{}`)+"\n"))
	})
	// A sealed record whose birth is in its first segment, read before any tail.
	slot(9, `^Lark$`, func(dir string) {
		var seg bytes.Buffer
		gz := gzip.NewWriter(&seg)
		for _, l := range []string{recordLine(t, 1, ledger.EventRing0Genesis, `{"name":"Lark"}`), recordLine(t, 2, ledger.EventSystemWitnessed, `{}`)} {
			if _, err := gz.Write([]byte(l + "\n")); err != nil {
				t.Fatal(err)
			}
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "data", "segment-1-2.jsonl.gz"), seg.Bytes())
	})
	// A config the runtime would refuse, by its own reader: a misspelt member of
	// the identity section beside a record at the place it meant, and an unknown member anywhere.
	slot(10, `^\(could not tell whether born: its config could not be read`, func(dir string) {
		writeFile(t, install.ConfigPathIn(dir), []byte(`{"identity": {"ledger_pth": "records/ledger.jsonl"}}`))
		writeFile(t, filepath.Join(dir, "records", "ledger.jsonl"), []byte(genesis(`{"name":"TestPeer"}`)))
	})
	slot(11, `^\(could not tell whether born: its config could not be read`, func(dir string) {
		writeFile(t, install.ConfigPathIn(dir), []byte(`{"identty": {"ledger_path": "records/ledger.jsonl"}}`))
		writeFile(t, filepath.Join(dir, "records", "ledger.jsonl"), []byte(genesis(`{"name":"TestPeer"}`)))
	})
	// A byte-order mark is not content: the runtime reads past it.
	slot(12, `^TestPeer$`, func(dir string) {
		writeFile(t, install.ConfigPathIn(dir), []byte("\xef\xbb\xbf"+`{"identity": {"ledger_path": "records/ledger.jsonl"}}`))
		writeFile(t, filepath.Join(dir, "records", "ledger.jsonl"), []byte(genesis(`{"name":"TestPeer"}`)))
	})
	// a member of the wrong type, which the runtime refuses, and a key in another
	// case, which its decoder takes as the member it names.
	slot(13, `^\(could not tell whether born: its config could not be read`, func(dir string) {
		writeFile(t, install.ConfigPathIn(dir), []byte(`{"identity": {"key_path": 17}}`))
	})
	slot(14, `^TestPeer$`, func(dir string) {
		writeFile(t, install.ConfigPathIn(dir), []byte(`{"identity": {"LEDGER_PATH": "records/ledger.jsonl"}}`))
		writeFile(t, filepath.Join(dir, "records", "ledger.jsonl"), []byte(genesis(`{"name":"TestPeer"}`)))
	})
	return want
}

// AII SLOTS SAYS WHAT EACH RECORD SAYS OF ITS BIRTH. A born identity with no name is born;
// a slot is not yet born only when its record's place was read and holds nothing; a record or a
// config that could not be read says so, and why.
func TestSlotsSayWhatEachRecordSaysOfItsBirth(t *testing.T) {
	root, _ := verbHome(t)
	want := bornSlots(t, root)
	var stdout, stderr bytes.Buffer
	if code := runSlots(nil, &stdout, &stderr); code != 0 {
		t.Fatalf("slots: exit %d: %s", code, stderr.String())
	}
	line := regexp.MustCompile(`^  (\S+)\s+port \d+  (.*)$`)
	seen := map[string]bool{}
	for _, l := range strings.Split(strings.TrimRight(stdout.String(), "\n"), "\n") {
		m := line.FindStringSubmatch(l)
		if m == nil {
			t.Errorf("a line slots printed is not a slot's: %q", l)
			continue
		}
		seen[m[1]] = true
		if w := want[m[1]]; w != nil && !w.MatchString(m[2]) {
			t.Errorf("%s: slots says %q, want %s", m[1], m[2], w)
		}
	}
	for s := range want {
		if !seen[s] {
			t.Errorf("%s is not listed: %s", s, stdout.String())
		}
	}
}

// AII UNINSTALL SAYS THE SAME OF EACH BIRTH while an operator decides what to remove. The plan and the identities it lists read each slot's
// record, as aii slots does.
func TestUninstallSaysWhatEachRecordSaysOfItsBirth(t *testing.T) {
	root, _ := verbHome(t)
	want := bornSlots(t, root)
	mdir := filepath.Join(root, install.MachineDirName)
	if err := os.MkdirAll(mdir, 0o700); err != nil {
		t.Fatal(err)
	}
	saved := uninstallEnv
	uninstallEnv = func() uninstall.Env {
		return uninstall.Env{
			OwnAccount: func() error { return nil },
			Root:       func() (string, error) { return root, nil },
			MachineDir: func() (string, error) { return mdir, nil },
			StartupSlots: func() ([]install.StartupSlot, error) {
				var out []install.StartupSlot
				for s := range want {
					out = append(out, install.StartupSlot{Slot: s, Dir: filepath.Join(root, s)})
				}
				return out, nil
			},
			SlotDirs:            install.SlotDirs,
			Born:                slotBorn,
			SlotKey:             func(string) (*crypto.KeyPair, error) { return nil, os.ErrNotExist },
			SlotService:         func(string) (string, error) { return "", nil },
			SlotRunning:         func(string) (bool, error) { return false, nil },
			Unregister:          func(string) error { return nil },
			SlotGone:            func(string) error { return nil },
			Forget:              func(context.Context, string, string, *crypto.KeyPair, string) error { return nil },
			MachineRegistration: func() (string, bool, error) { return "", false, nil },
			UnregisterMachine:   func() error { return nil },
			MachineGone:         func() error { return nil },
			ServiceRuns:         func(string) (bool, error) { return false, nil },
			StorePlaces:         func(string) ([]string, error) { return nil, nil },
			StoreSize:           func(string) int64 { return 0 },
			Remove: func(dir string) (machine.Removal, error) {
				return machine.Removal{Dir: dir, Gone: true, DirGone: true}, nil
			},
			Programs:  func() []install.InstalledProgram { return nil },
			Processes: func() ([]uninstall.Process, error) { return nil, nil },
			Leftovers: func(string) []string { return nil },
			Sweep:     func() ([]string, error) { return nil, nil },
			Shortcuts: func([]install.InstalledProgram) ([]string, []uninstall.Stay) { return nil, nil },
		}
	}
	t.Cleanup(func() { uninstallEnv = saved })
	var stdout, stderr bytes.Buffer
	if code := runUninstall([]string{"-plan"}, &stdout, &stderr); code != 0 {
		t.Fatalf("uninstall -plan: exit %d: %s", code, stderr.String())
	}
	said := stdout.String()
	step := regexp.MustCompile(`(?m)^\s*\S*\s*unregister (identity-\d+) \((.*)\); its data stays$`)
	seen := map[string]bool{}
	for _, m := range step.FindAllStringSubmatch(said, -1) {
		seen[m[1]] = true
		w := want[m[1]]
		got := m[2]
		if strings.HasPrefix(w.String(), `^\(`) {
			got = "(" + got + ")"
		}
		if w != nil && !w.MatchString(got) {
			t.Errorf("%s: the plan says %q, want %s", m[1], m[2], w)
		}
	}
	for s := range want {
		if !seen[s] {
			t.Errorf("the plan does not unregister %s:\n%s", s, said)
		}
	}
	for _, unborn := range []string{"unnamed — not yet born"} {
		if strings.Contains(said, unborn) {
			t.Errorf("uninstall says %q:\n%s", unborn, said)
		}
	}
}
