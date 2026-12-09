package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/ring"
)

// grantedOnFloor is the floor's own heading for the granted roots (loadRing5).
const grantedOnFloor = "Granted roots — "

// grantDirs makes n folders outside every home, each holding one file
// named for it, and returns them resolved, as the registry holds them.
func grantDirs(t *testing.T, n int) []string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for i := range n {
		d := filepath.Join(base, "grant-"+string(rune('a'+i)))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "in.txt"), []byte("granted "+filepath.Base(d)), 0o600); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, d)
	}
	return dirs
}

// SAFE'S SANDBOX IS FIRST BOOT'S, AND THE OPERATOR'S GRANTS ARE KEPT FOR A
// START THAT PASSES. A host runs with two folders granted and the
// sandbox switch on. SAFE is entered while it runs:
//   - the floor lists no granted root at once, with no call between (the
//     switch already on, nothing else loads Ring 5);
//   - the next read under a grant is refused, and the home is still read;
//   - the card lists the saved folders and says they are not applied.
//
// While SAFE holds, the operator adds a third folder and removes the first
// on the card, then adds a fourth by hand in config.json, which a reload
// reads: all of it is saved, none of it is applied, and no step loses an
// earlier one. A start that passes applies exactly what was saved: the
// second, third and fourth folders, as the file holds them, and not the
// first.
func TestSAFEKeepsTheGrantsAndAppliesFirstBootsRootsUntilAStartThatPasses(t *testing.T) {
	home := t.TempDir()
	data := filepath.Join(home, "data")
	genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "SafeRoots",
		KeyPath:    filepath.Join(data, "identity.sec"),
		LedgerPath: filepath.Join(data, "ledger.jsonl"),
		DBPath:     filepath.Join(data, "aii.db"),
	}).Ledger.Close()
	if err := os.WriteFile(filepath.Join(home, "notes.md"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	g := grantDirs(t, 4)
	in := func(i int) string { return filepath.Join(g[i], "in.txt") }
	t.Chdir(home)
	withProcessTable(t, "")
	machineDir := filepath.Join(t.TempDir(), "machine")
	newCfg := func() *Config {
		cfg := defaultConfig()
		cfg.Identity.KeyPath, cfg.Identity.LedgerPath, cfg.Identity.DBPath = "data/identity.sec", "data/ledger.jsonl", "data/aii.db"
		cfg.LLM = withTestProvider(t, home, "test", "https://127.0.0.1:1", "m", "sk-x")
		cfg.SourcePath = filepath.Join(home, "config.json")
		cfg.Dashboard.Port = 0
		cfg.Tools.CWD = "."
		cfg.Machine.Dir = machineDir
		return cfg
	}
	cfg := newCfg()
	cfg.Tools.ExtraRoots = []string{g[0], g[1]}
	if _, err := saveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	first := New(cfg)
	if err := startLiveForTest(first); err != nil {
		t.Fatal(err)
	}
	stopped := false
	defer func() {
		if !stopped {
			stopApp(t, first)
		}
	}()
	if out := toolRead(first, in(0)); !strings.Contains(out, "granted grant-a") {
		t.Fatalf("running, a granted folder is read: %q", out)
	}
	if floor := first.rings.GetContent(ring.Ring5); !strings.Contains(floor, grantedOnFloor) || !strings.Contains(floor, "- "+g[0]+"\n") {
		t.Fatalf("running, the floor lists the granted folders:\n%s", floor)
	}

	first.enterSafe("test: the record did not verify")
	// The floor first, before any call could load it again.
	if floor := first.rings.GetContent(ring.Ring5); strings.Contains(floor, grantedOnFloor) || strings.Contains(floor, g[0]) || strings.Contains(floor, g[1]) {
		t.Errorf("at SAFE's entry the floor lists no granted root, though the switch was already on:\n%s", floor)
	}
	for i := range 2 {
		if out := toolRead(first, in(i)); !strings.Contains(out, "access denied: outside sandbox") {
			t.Errorf("the first read under grant %d after SAFE began is refused: %q", i, out)
		}
	}
	if out := toolRead(first, "notes.md"); !strings.Contains(out, "mine") {
		t.Fatalf("SAFE's read-only surface is still the home: %q", out)
	}
	if in := first.toolReg.RootsInForce(); len(in) != 0 {
		t.Errorf("while SAFE holds the roots in force are first boot's, none: %v", in)
	}
	st, err := first.sandboxState()
	if err != nil || !slices.Equal(st.ExtraRoots, []string{g[0], g[1]}) || st.HeldWhy != sandboxHeldSafe || !strings.Contains(st.Held, "first-boot default") || !strings.Contains(st.Held, "the folders listed here are not applied") {
		t.Fatalf("the card lists the saved folders and says SAFE does not apply them: %+v %v", st, err)
	}

	// The operator's door, while SAFE holds: saved, not applied.
	if err := first.changeSandboxRoot(g[2], true); err != nil {
		t.Fatalf("a folder added in SAFE is saved: %v", err)
	}
	if err := first.changeSandboxRoot(g[0], false); err != nil {
		t.Fatalf("a folder removed in SAFE is saved: %v", err)
	}
	if out := toolRead(first, in(2)); !strings.Contains(out, "access denied: outside sandbox") {
		t.Errorf("a folder added while SAFE holds is not applied: %q", out)
	}
	if _, saved := first.toolReg.Roots(); !slices.Equal(saved, []string{g[1], g[2]}) {
		t.Errorf("the card's add and remove in SAFE are saved: %v", saved)
	}
	byHand, err := LoadConfig(filepath.Join(home, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	byHand.Tools.ExtraRoots = append(byHand.Tools.ExtraRoots, g[3])
	if _, err := saveConfig(byHand); err != nil {
		t.Fatal(err)
	}
	first.reloadConfig()
	if in := first.toolReg.RootsInForce(); len(in) != 0 {
		t.Errorf("edits and a reload in SAFE leave the roots in force first boot's: %v", in)
	}
	if _, saved := first.toolReg.Roots(); !slices.Equal(saved, []string{g[1], g[2], g[3]}) {
		t.Errorf("the saved grants after the edits and the reload: %v", saved)
	}
	if out := toolRead(first, in(3)); !strings.Contains(out, "access denied: outside sandbox") {
		t.Errorf("a folder a reload read while SAFE holds is not applied: %q", out)
	}
	if floor := first.rings.GetContent(ring.Ring5); strings.Contains(floor, grantedOnFloor) {
		t.Errorf("after an edit and a reload in SAFE the floor still lists no granted root:\n%s", floor)
	}
	stopApp(t, first)
	stopped = true

	// A start that passes applies what was saved, as the file holds it.
	saved, err := LoadConfig(filepath.Join(home, "config.json"))
	if err != nil || !slices.Equal(saved.Tools.ExtraRoots, []string{g[1], g[2], g[3]}) {
		t.Fatalf("the file holds the second, third and fourth folders: %v %v", saved.Tools.ExtraRoots, err)
	}
	next := newCfg()
	next.Tools.ExtraRoots = saved.Tools.ExtraRoots
	app := New(next)
	if err := startLiveForTest(app); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, app)
	if reason, safe := app.SafeMode(); safe {
		t.Fatalf("the restart was to pass, and began in SAFE: %s", reason)
	}
	if in := app.toolReg.RootsInForce(); !slices.Equal(in, saved.Tools.ExtraRoots) {
		t.Fatalf("a start that passes applies the saved collection whole: %v, want %v", in, saved.Tools.ExtraRoots)
	}
	for i, want := range []string{"access denied: outside sandbox", "granted grant-b", "granted grant-c", "granted grant-d"} {
		if out := toolRead(app, in(i)); !strings.Contains(out, want) {
			t.Errorf("after a start that passes, folder %d: %q, want %q", i, out, want)
		}
	}
	if floor := app.rings.GetContent(ring.Ring5); !strings.Contains(floor, "- "+g[1]+"\n") || !strings.Contains(floor, "- "+g[3]+"\n") || strings.Contains(floor, g[0]) {
		t.Errorf("after a start that passes the floor lists the saved folders:\n%s", floor)
	}
	if st, _ := app.sandboxState(); st.HeldWhy == sandboxHeldSafe || strings.Contains(st.Held, "not applied") {
		t.Errorf("out of SAFE nothing says the folders are not applied: %+v", st)
	}
}

// A SAFE START APPLIES FIRST BOOT'S ROOTS, NOT THE SAVED ONES. With a
// folder saved, read, grep and ls under it are refused, the home is still
// read, the floor lists no granted root, and the card lists the folder and
// says it is not applied.
func TestASAFEStartAppliesFirstBootsRootsNotTheSavedOnes(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "SafeStartRoots")
	g := grantDirs(t, 1)
	withProcessTable(t, "")
	cfg := safebootConfig(t, dir, "SafeStartRoots", keyPath, ledgerPath, dbPath)
	cfg.Machine.Dir = filepath.Join(t.TempDir(), "machine")
	cfg.Tools.ExtraRoots = []string{g[0]}
	a := New(cfg)
	t.Cleanup(func() { stopApp(t, a) })
	a.ring5Content = "PLATFORM POSTURE"
	if err := a.startSafeBoot(safeRecord, "test: SAFE at the start"); err != nil {
		t.Fatalf("SAFE start: %v", err)
	}
	for tool, args := range map[string]map[string]any{
		"read": {"file_path": filepath.Join(g[0], "in.txt")},
		"grep": {"pattern": "granted", "path": g[0]},
		"ls":   {"path": g[0]},
	} {
		res, err := a.toolReg.ExecuteModel(t.Context(), tool, args)
		if err != nil || !res.Refused || !strings.Contains(res.Error, "outside sandbox") {
			t.Errorf("in a SAFE start %s under a saved folder is refused as outside: %+v %v", tool, res, err)
		}
	}
	home, _ := a.toolReg.Roots()
	if err := os.WriteFile(filepath.Join(home, "notes.md"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := toolRead(a, filepath.Join(home, "notes.md")); !strings.Contains(out, "mine") {
		t.Errorf("SAFE's read-only surface is the home: %q", out)
	}
	if floor := a.rings.GetContent(ring.Ring5); strings.Contains(floor, grantedOnFloor) || strings.Contains(floor, g[0]) {
		t.Errorf("in a SAFE start the floor lists no granted root:\n%s", floor)
	}
	st, err := a.sandboxState()
	if err != nil || !slices.Equal(st.ExtraRoots, g) || st.HeldWhy != sandboxHeldSafe || !strings.Contains(st.Held, "the folders listed here are not applied") || !strings.Contains(st.Held, "They apply again at a start that passes.") {
		t.Fatalf("the card in a SAFE start lists the saved folder and says it is not applied: %+v %v", st, err)
	}
}
