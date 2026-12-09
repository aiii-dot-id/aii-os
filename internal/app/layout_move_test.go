package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

const oldLayoutConfig = `{
  "identity": {"key_path": "data/identity.sec", "ledger_path": "data/ledger.jsonl", "db_path": "data/aii.db"},
  "llm": {"provider": "test", "model": "m"},
  "dashboard": {"port": 0},
  "tools": {"cwd": "."}
}
`

func layOldLayout(t *testing.T, home string) map[string][]byte {
	t.Helper()
	withTestProvider(t, home, "test", "https://127.0.0.1:1", "m", "sk-x")
	providers, err := os.ReadFile(filepath.Join(home, ProvidersFileName))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		ConfigFileName:    []byte(oldLayoutConfig),
		ProvidersFileName: providers,

		ConfigFileName + configRolledBack:              []byte(`{"llm": {"model": "set aside"}}`),
		ProvidersFileName + configKeptUnder + "99.0.0": []byte(`{"providers": []}`),

		ConfigFileName + configKeptUnder + "99.0.0": []byte(`{"llm": {"model": "kept under 99.0.0"}}`),
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(home, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func startChosenByLayout(t *testing.T, home string) *App {
	t.Helper()
	moveAtStartOnThisSystem(t)
	t.Chdir(home)
	cfg, err := LoadConfig(install.ConfigPathIn(""))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MarkChosenByLayout()
	a := New(cfg)
	ring5, err := genesistest.LiveRing5()
	if err != nil {
		t.Fatal(err)
	}
	a.ring5Content = ring5
	_ = store.SeedForTest(cfg.Identity.DBPath)
	t.Cleanup(func() { stopApp(t, a) })
	if err := a.StartEmbedded(); err != nil {
		t.Fatal(err)
	}
	if !settlePlugins(a, 30*time.Second) {
		t.Fatalf("the plugins never settled: %v", inFlight(a))
	}
	return a
}

func moveAtStartOnThisSystem(t *testing.T) {
	t.Helper()
	prev := layoutMoveAtStart
	layoutMoveAtStart = true
	t.Cleanup(func() { layoutMoveAtStart = prev })
}

func bornHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	data := filepath.Join(home, "data")
	genesistest.NewRoot(t).Birth(t, genesis.BirthConfig{
		Name:       "LayoutTest",
		KeyPath:    filepath.Join(data, "identity.sec"),
		LedgerPath: filepath.Join(data, "ledger.jsonl"),
		DBPath:     filepath.Join(data, "aii.db"),
	}).Ledger.Close()
	return home
}

func checkInConfigFolder(t *testing.T, home string, want map[string][]byte) {
	t.Helper()
	for name, body := range want {
		got, err := os.ReadFile(filepath.Join(home, ConfigDirName, name))
		if err != nil || string(got) != string(body) {
			t.Errorf("%s is not in the config folder as it was: %q (%v)", name, got, err)
		}
		if _, err := os.Lstat(filepath.Join(home, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still beside the program: %v", name, err)
		}
	}
	if got := install.ConfigPathIn(home); got != filepath.Join(home, ConfigDirName, ConfigFileName) {
		t.Errorf("the layout chooses %s, not the moved file", got)
	}
	if _, err := os.Lstat(filepath.Join(home, ConfigDirName, layoutMoveRecord)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the move's record is still in the config folder: %v", err)
	}
}

func TestAnOldLayoutHomeIsMovedIntoTheConfigFolderAtStart(t *testing.T) {
	home := bornHome(t)
	want := layOldLayout(t, home)
	if err := os.WriteFile(filepath.Join(home, "notes.md"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := startChosenByLayout(t, home)

	if moved, err := ReadConfig(filepath.Join(home, ConfigDirName, ConfigFileName)); err != nil || moved.LLM.Provider != "test" || moved.Identity.LedgerPath != filepath.FromSlash("data/ledger.jsonl") {
		t.Errorf("config.json in the config folder is not the identity's: %+v %v", moved, err)
	}
	delete(want, ConfigFileName)
	if _, err := os.Lstat(filepath.Join(home, ConfigFileName)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("config.json is still beside the program: %v", err)
	}
	checkInConfigFolder(t, home, want)
	if ok, err := fileperm.IsOwnerOnlyDir(filepath.Join(home, ConfigDirName)); err != nil || !ok {
		t.Errorf("the config folder is not closed to other accounts: %v %v", ok, err)
	}
	if got, err := os.ReadFile(filepath.Join(home, "notes.md")); err != nil || string(got) != "mine" {
		t.Errorf("the home's own file was touched: %q %v", got, err)
	}
	if got := a.configSnapshot().SourcePath; got != filepath.Join(ConfigDirName, ConfigFileName) {
		t.Errorf("the configuration in force is %s, not the moved file", got)
	}
	if got := a.providersPath(); got != filepath.Join(ConfigDirName, ProvidersFileName) {
		t.Errorf("providers are read from %s, not the moved file", got)
	}
	if p := a.currentProvider(); p.Name != "test" || p.URL != "https://127.0.0.1:1" {
		t.Errorf("the identity does not run on the provider the moved providers.json names: %+v", p)
	}
	reg, err := a.loadProviders()
	if err != nil || len(reg.Providers) != 1 || reg.Providers[0].Name != "test" {
		t.Errorf("the provider registry does not read the moved providers.json: %+v %v", reg, err)
	}
	live, err := os.ReadFile(filepath.Join(home, "log", logsink.LiveName))
	if err != nil || !strings.Contains(string(live), layoutMoved) {
		t.Errorf("the operator's log does not say the move (%v):\n%s", err, live)
	}
	stopApp(t, a)

	again := startChosenByLayout(t, home)
	checkInConfigFolder(t, home, want)
	live, err = os.ReadFile(filepath.Join(home, "log", logsink.LiveName))
	if err != nil || strings.Contains(string(live), layoutMoved) {
		t.Errorf("the start after the move said it again (%v):\n%s", err, live)
	}
	if p := again.currentProvider(); p.Name != "test" {
		t.Errorf("the next start does not run on the moved providers.json: %+v", p)
	}
}

func TestAStartThatEndsAtAnyStepOfTheMoveLeavesOneLayoutWholeAndTheNextStartFinishesIt(t *testing.T) {

	var steps []string
	layoutMoveStep = func(step string) { steps = append(steps, step) }
	t.Cleanup(func() { layoutMoveStep = func(string) {} })
	rehearsal := t.TempDir()
	layOldLayout(t, rehearsal)
	if inForce, _ := moveOldLayout(filepath.Join(rehearsal, ConfigFileName)); inForce != filepath.Join(rehearsal, ConfigDirName, ConfigFileName) {
		t.Fatalf("the rehearsal did not move: %s", inForce)
	}
	if len(steps) < 4 || steps[0] != "folder" {
		t.Fatalf("the move took too few steps to stop it at each: %v", steps)
	}
	committed := false
	for _, stop := range steps {
		if stop == "committed" {
			committed = true
		}
		t.Run(stop, func(t *testing.T) {
			home := t.TempDir()
			want := layOldLayout(t, home)
			type ended struct{}
			layoutMoveStep = func(step string) {
				if step == stop {
					panic(ended{})
				}
			}
			func() {
				defer func() {
					if _, ok := recover().(ended); !ok {
						t.Fatalf("the move did not reach %q", stop)
					}
				}()
				moveOldLayout(filepath.Join(home, ConfigFileName))
			}()
			layoutMoveStep = func(string) {}

			chosen := install.ConfigPathIn(home)
			whole := func(dir string) {
				t.Helper()
				for _, name := range []string{ConfigFileName, ProvidersFileName} {
					if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != string(want[name]) {
						t.Fatalf("ENDED AT %q, %s in %s is not whole: %q (%v)", stop, name, dir, got, err)
					}
				}
			}
			if committed || stop == "committed" {
				if chosen != filepath.Join(home, ConfigDirName, ConfigFileName) {
					t.Fatalf("ended at %q, after the commit, the layout chooses %s", stop, chosen)
				}
				whole(filepath.Join(home, ConfigDirName))
			} else {
				if chosen != filepath.Join(home, ConfigFileName) {
					t.Fatalf("ended at %q, before the commit, the layout chooses %s", stop, chosen)
				}
				whole(home)
				if _, err := os.Lstat(filepath.Join(home, ConfigDirName, ConfigFileName)); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("ended at %q, before the commit, config/config.json stands: %v", stop, err)
				}
			}

			inForce, say := moveOldLayout(chosen)
			say()
			if inForce != filepath.Join(home, ConfigDirName, ConfigFileName) {
				t.Fatalf("the next start runs on %s", inForce)
			}
			checkInConfigFolder(t, home, want)
		})
	}
}

func TestAFileLeftBesideTheProgramThatIsNotItsCopyIsKeptAndSaid(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	type ended struct{}
	layoutMoveStep = func(step string) {
		if step == "committed" {
			panic(ended{})
		}
	}
	t.Cleanup(func() { layoutMoveStep = func(string) {} })
	func() {
		defer func() {
			if _, ok := recover().(ended); !ok {
				t.Fatal("the move did not reach its commit")
			}
		}()
		moveOldLayout(filepath.Join(home, ConfigFileName))
	}()
	layoutMoveStep = func(string) {}
	changed := []byte(`{"providers": [{"name": "edited after"}]}`)
	beside := filepath.Join(home, ProvidersFileName)
	if err := os.WriteFile(beside, changed, 0o600); err != nil {
		t.Fatal(err)
	}

	logs := logsink.CaptureForTest(t)
	_, say := moveOldLayout(install.ConfigPathIn(home))
	say()
	if got, err := os.ReadFile(beside); err != nil || string(got) != string(changed) {
		t.Fatalf("A FILE THAT IS NOT ITS COPY WAS REMOVED: %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(home, ConfigDirName, ProvidersFileName)); err != nil || string(got) != string(want[ProvidersFileName]) {
		t.Fatalf("the copy in force changed: %q (%v)", got, err)
	}
	folder := filepath.Join(home, ConfigDirName)
	if !logs.Contains(fmt.Sprintf(layoutResidueOne, folder, home, ProvidersFileName, folder)) || logs.Contains(layoutMoved) {
		t.Errorf("the file left is not said:\n%s", logs)
	}
	for _, name := range []string{ConfigFileName + configRolledBack, ProvidersFileName + configKeptUnder + "99.0.0"} {
		if _, err := os.Lstat(filepath.Join(home, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s, the same as its copy, is still beside the program: %v", name, err)
		}
	}
}

func TestAnOldLayoutHomeWhoseConfigFolderIsOpenIsNotMovedAndSaysWhere(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	folder := filepath.Join(home, ConfigDirName)
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, err := fileperm.IsOwnerOnlyDir(folder); err != nil || ok {
		t.Skipf("this system makes the folder closed to other accounts: %v %v", ok, err)
	}
	logs := logsink.CaptureForTest(t)
	inForce, say := moveOldLayout(filepath.Join(home, ConfigFileName))
	say()
	if inForce != filepath.Join(home, ConfigFileName) {
		t.Fatalf("a move that cannot be made changed the file in force: %s", inForce)
	}
	for name, body := range want {
		if got, err := os.ReadFile(filepath.Join(home, name)); err != nil || string(got) != string(body) {
			t.Errorf("%s beside the program changed: %q (%v)", name, got, err)
		}
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) != 0 {
		t.Errorf("the open folder was written into: %v %v", entries, err)
	}
	stays := "The identity's shell cannot run while config.json and providers.json sit directly in the identity's folder " + home + "; move both into " + folder + ", with the identity stopped."
	if !logs.Contains(stays) {
		t.Errorf("the operator is not told where the files belong:\n%s", logs)
	}
}

func TestAHomeOnTheNewLayoutIsLeftAsItIsAndNothingIsSaid(t *testing.T) {
	home := t.TempDir()
	folder := filepath.Join(home, ConfigDirName)
	if err := fileperm.MkdirOwnerOnly(folder); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{ConfigFileName, ProvidersFileName} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	logs := logsink.CaptureForTest(t)
	configPath := install.ConfigPathIn(home)
	inForce, say := moveOldLayout(configPath)
	say()
	if inForce != configPath || logs.String() != "" {
		t.Fatalf("a home on the new layout was moved or told of it: %s\n%s", inForce, logs)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 || entries[0].Name() != ConfigDirName {
		t.Fatalf("the home changed: %v %v", entries, err)
	}
}

func TestAConfigurationTheCallerNamedIsNotMoved(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	cfg := defaultConfig()
	cfg.SourcePath = filepath.Join(home, ConfigFileName)
	a := New(cfg)
	a.moveOldLayoutAtStart()()
	if got := a.configSnapshot().SourcePath; got != cfg.SourcePath {
		t.Fatalf("the named configuration was moved to %s", got)
	}
	for name, body := range want {
		if got, err := os.ReadFile(filepath.Join(home, name)); err != nil || string(got) != string(body) {
			t.Errorf("%s beside the program changed: %q (%v)", name, got, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ConfigDirName)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a config folder was made for a named configuration: %v", err)
	}
}

func TestAProvidersFileInTheConfigFolderThatDiffersIsNotReplaced(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	folder := filepath.Join(home, ConfigDirName)
	if err := fileperm.MkdirOwnerOnly(folder); err != nil {
		t.Fatal(err)
	}
	theirs := []byte(`{"providers": [{"name": "already in the config folder"}]}`)
	there := filepath.Join(folder, ProvidersFileName)
	if err := os.WriteFile(there, theirs, 0o600); err != nil {
		t.Fatal(err)
	}
	logs := logsink.CaptureForTest(t)
	inForce, say := moveOldLayout(filepath.Join(home, ConfigFileName))
	say()
	if got, err := os.ReadFile(there); err != nil || string(got) != string(theirs) {
		t.Fatalf("A PROVIDERS FILE ALREADY IN THE CONFIG FOLDER WAS REPLACED: %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(home, ProvidersFileName)); err != nil || string(got) != string(want[ProvidersFileName]) {
		t.Fatalf("THE PROVIDERS FILE BESIDE THE PROGRAM CHANGED: %q (%v)", got, err)
	}
	if inForce != filepath.Join(home, ConfigFileName) {
		t.Fatalf("the configuration in force moved to %s; want it left beside the program", inForce)
	}
	for _, n := range []string{ConfigFileName, ProvidersFileName} {
		if _, err := os.Lstat(filepath.Join(home, n)); err != nil {
			t.Fatalf("%s is no longer beside the program: %v", n, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(folder, ConfigFileName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("config.json was put into the config folder: %v", err)
	}

	if !logs.Contains(conflictLine(ProvidersFileName, home)) || logs.Contains(staysLine(home)) || logs.Contains(layoutMoved) {
		t.Fatalf("the refusal is not said, or a move is said:\n%s", logs)
	}
}

func TestOffWindowsAStartLeavesAnOldLayoutHomeAsItIs(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		t.Skip("on Windows and Linux the start moves it: TestN25AStartMovesAnOldLayoutHomeOnWindowsAndLinuxByItsOwnRule")
	}
	if layoutMoveAtStart {
		t.Fatal("the start moves an old-layout home on " + runtime.GOOS)
	}
	home := bornHome(t)
	want := layOldLayout(t, home)
	t.Chdir(home)
	cfg, err := LoadConfig(install.ConfigPathIn(""))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MarkChosenByLayout()
	a := New(cfg)
	ring5, err := genesistest.LiveRing5()
	if err != nil {
		t.Fatal(err)
	}
	a.ring5Content = ring5
	_ = store.SeedForTest(cfg.Identity.DBPath)
	t.Cleanup(func() { stopApp(t, a) })
	if err := a.StartEmbedded(); err != nil {
		t.Fatal(err)
	}
	delete(want, ConfigFileName)
	for name, body := range want {
		if got, err := os.ReadFile(filepath.Join(home, name)); err != nil || string(got) != string(body) {
			t.Errorf("%s beside the program changed: %q (%v)", name, got, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ConfigDirName, ConfigFileName)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("config.json was put into the config folder: %v", err)
	}
	if p := a.currentProvider(); p.Name != "test" {
		t.Errorf("the identity does not run on the providers.json beside the program: %+v", p)
	}
	if live, err := os.ReadFile(filepath.Join(home, "log", logsink.LiveName)); err != nil || strings.Contains(string(live), "config folder") {
		t.Errorf("a start off Windows spoke of the layout (%v):\n%s", err, live)
	}
}

func endAtCommit(t *testing.T, home string) {
	t.Helper()
	type ended struct{}
	layoutMoveStep = func(step string) {
		if step == "committed" {
			panic(ended{})
		}
	}
	defer func() { layoutMoveStep = func(string) {} }()
	func() {
		defer func() {
			if _, ok := recover().(ended); !ok {
				t.Fatal("the move did not reach its commit")
			}
		}()
		moveOldLayout(filepath.Join(home, ConfigFileName))
	}()
}

func TestAStartWithNoRecordOfAMoveRemovesNothingBesideTheProgram(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{false: "a copy", true: "the same file"}[shared], func(t *testing.T) {
			home := t.TempDir()
			folder := filepath.Join(home, ConfigDirName)
			if err := fileperm.MkdirOwnerOnly(folder); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(folder, ConfigFileName), []byte(oldLayoutConfig), 0o600); err != nil {
				t.Fatal(err)
			}
			body := []byte(`{"providers": [{"name": "in force"}]}`)
			inForce := filepath.Join(folder, ProvidersFileName)
			if err := os.WriteFile(inForce, body, 0o600); err != nil {
				t.Fatal(err)
			}
			beside := filepath.Join(home, ProvidersFileName)
			if shared {
				if err := os.Link(inForce, beside); err != nil {
					t.Skipf("no link can be made here: %v", err)
				}
			} else if err := os.WriteFile(beside, body, 0o600); err != nil {
				t.Fatal(err)
			}
			logs := logsink.CaptureForTest(t)
			_, say := moveOldLayout(filepath.Join(folder, ConfigFileName))
			say()
			for _, p := range []string{beside, inForce} {
				if got, err := os.ReadFile(p); err != nil || string(got) != string(body) {
					t.Fatalf("A START WITH NO RECORD OF A MOVE CHANGED %s: %q (%v)", p, got, err)
				}
			}
			if logs.Contains("config folder") || logs.Contains("beside the program") || logs.Contains("directly in the identity's folder") {
				t.Fatalf("a start with no record of a move spoke of one:\n%s", logs)
			}
		})
	}
}

func TestARestartAfterTheCommitKeepsAFileWhoseCopyIsTheSameFileOrMissing(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	endAtCommit(t, home)
	folder := filepath.Join(home, ConfigDirName)
	shared := filepath.Join(home, ProvidersFileName)
	if err := os.Remove(filepath.Join(folder, ProvidersFileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(shared, filepath.Join(folder, ProvidersFileName)); err != nil {
		t.Skipf("no link can be made here: %v", err)
	}
	lone := ConfigFileName + configRolledBack
	if err := os.Remove(filepath.Join(folder, lone)); err != nil {
		t.Fatal(err)
	}
	logs := logsink.CaptureForTest(t)
	_, say := moveOldLayout(install.ConfigPathIn(home))
	say()
	for _, n := range []string{ProvidersFileName, lone} {
		if got, err := os.ReadFile(filepath.Join(home, n)); err != nil || string(got) != string(want[n]) {
			t.Fatalf("A FILE WHOSE COPY IS THE SAME FILE OR MISSING WAS NOT KEPT: %s %q (%v)", n, got, err)
		}
	}
	if logs.Contains("are still beside the program") || logs.Contains("are still directly in the identity's folder") || logs.Contains("Remove them") {
		t.Errorf("a file with no copy to check it against is said as one to remove:\n%s", logs)
	}
	if !logs.Contains(fmt.Sprintf(layoutKept, home, ProvidersFileName+", "+lone, folder)) && !logs.Contains(fmt.Sprintf(layoutKept, home, lone+", "+ProvidersFileName, folder)) {
		t.Errorf("the files kept with no copy to check them against are not said with (f):\n%s", logs)
	}
	if got, err := os.ReadFile(filepath.Join(folder, ProvidersFileName)); err != nil || string(got) != string(want[ProvidersFileName]) {
		t.Fatalf("THE COPY IN FORCE CHANGED: %q (%v)", got, err)
	}
	for _, n := range []string{ProvidersFileName + configKeptUnder + "99.0.0", ConfigFileName + configKeptUnder + "99.0.0"} {
		if _, err := os.Lstat(filepath.Join(home, n)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s, the same bytes as its copy, is still beside the program: %v", n, err)
		}
	}
}

func TestNamesTheMoveFindsAreComparedWithoutCaseOnWindows(t *testing.T) {
	prev := layoutFoldCase
	layoutFoldCase = true
	t.Cleanup(func() { layoutFoldCase = prev })
	mixed := func(t *testing.T) (string, []byte) {
		home := t.TempDir()
		want := layOldLayout(t, home)
		if err := os.Rename(filepath.Join(home, ProvidersFileName), filepath.Join(home, "Providers.json")); err != nil {
			t.Fatal(err)
		}
		return home, want[ProvidersFileName]
	}
	t.Run("moved", func(t *testing.T) {
		home, body := mixed(t)
		inForce, say := moveOldLayout(filepath.Join(home, ConfigFileName))
		say()
		if inForce != filepath.Join(home, ConfigDirName, ConfigFileName) {
			t.Fatalf("the move was not made: %s", inForce)
		}
		if got, err := os.ReadFile(filepath.Join(home, ConfigDirName, "Providers.json")); err != nil || string(got) != string(body) {
			t.Fatalf("PROVIDERS.JSON IN ANOTHER CASE WAS NOT MOVED: %q (%v)", got, err)
		}
		if _, err := os.Lstat(filepath.Join(home, "Providers.json")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Providers.json is still beside the program: %v", err)
		}
	})
	t.Run("a different one in config", func(t *testing.T) {
		home, body := mixed(t)
		folder := filepath.Join(home, ConfigDirName)
		if err := fileperm.MkdirOwnerOnly(folder); err != nil {
			t.Fatal(err)
		}
		theirs := []byte(`{"providers": [{"name": "theirs"}]}`)
		if err := os.WriteFile(filepath.Join(folder, "PROVIDERS.JSON"), theirs, 0o600); err != nil {
			t.Fatal(err)
		}
		logs := logsink.CaptureForTest(t)
		inForce, say := moveOldLayout(filepath.Join(home, ConfigFileName))
		say()
		if inForce != filepath.Join(home, ConfigFileName) {
			t.Fatalf("A DIFFERENT PROVIDERS FILE IN ANOTHER CASE DID NOT STOP THE MOVE: %s", inForce)
		}
		if got, err := os.ReadFile(filepath.Join(folder, "PROVIDERS.JSON")); err != nil || string(got) != string(theirs) {
			t.Fatalf("the one in config changed: %q (%v)", got, err)
		}
		if got, err := os.ReadFile(filepath.Join(home, "Providers.json")); err != nil || string(got) != string(body) {
			t.Fatalf("the one beside the program changed: %q (%v)", got, err)
		}
		if !logs.Contains(conflictLine("Providers.json", home)) {
			t.Errorf("the conflict is not said:\n%s", logs)
		}
	})
}

func TestARenameThatCannotBeShownDurableKeepsEverythingBesideTheProgram(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	prev := layoutPublish
	layoutPublish = func(from, to string) (bool, error) {
		published, err := prev(from, to)
		return published, errors.Join(err, errors.New("the flush failed for the test"))
	}
	logs := logsink.CaptureForTest(t)
	inForce, say := moveOldLayout(filepath.Join(home, ConfigFileName))
	layoutPublish = prev
	say()
	if inForce != filepath.Join(home, ConfigDirName, ConfigFileName) {
		t.Fatalf("the rename was made and the start does not run on it: %s", inForce)
	}
	for n, body := range want {
		if n == ConfigFileName {
			continue
		}
		if got, err := os.ReadFile(filepath.Join(home, n)); err != nil || string(got) != string(body) {
			t.Fatalf("A FILE WAS REMOVED FROM BESIDE THE PROGRAM BEFORE THE RENAME WAS SHOWN DURABLE: %s %q (%v)", n, got, err)
		}
	}
	if !logs.Contains("the flush failed for the test") {
		t.Errorf("why nothing was removed is not said:\n%s", logs)
	}
	if logs.Contains(layoutMoved) || logs.Contains(layoutMovedConfigOnly) {
		t.Errorf("A MOVE NOT CONFIRMED AS SAVED SAID IT WAS MADE SO THE SHELL CAN RUN:\n%s", logs)
	}
	if !logs.Contains(fmt.Sprintf(layoutPublishedUnconfirmed, filepath.Join(home, ConfigDirName), home)) {
		t.Errorf("a move not confirmed as saved is not said with (e):\n%s", logs)
	}
	_, say = moveOldLayout(install.ConfigPathIn(home))
	say()
	delete(want, ConfigFileName)
	checkInConfigFolder(t, home, want)
}

func checkOldLayoutAsFound(t *testing.T, home string, want map[string][]byte, when string) {
	t.Helper()
	for n, body := range want {
		if got, err := os.ReadFile(filepath.Join(home, n)); err != nil || string(got) != string(body) {
			t.Fatalf("%s: %s IS NOT AS FOUND: %q (%v)", when, n, got, err)
		}
	}
	sel := install.ConfigPathIn(home)
	if sel != filepath.Join(home, ConfigFileName) {
		t.Fatalf("%s: the layout chooses %s, not the configuration beside the program", when, sel)
	}
	if got, err := os.ReadFile(sel); err != nil || string(got) != string(want[ConfigFileName]) {
		t.Fatalf("%s: THE SELECTED CONFIGURATION IS NOT ITS ORIGINAL BYTES: %q (%v)", when, got, err)
	}
	for n := range want {
		if _, err := os.Lstat(filepath.Join(home, ConfigDirName, n)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s: a copy of %s was left in the config folder: %v", when, n, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ConfigDirName, layoutMoveRecord)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: the move's record was left in the config folder: %v", when, err)
	}
}

func TestAFileTheMoveWouldTouchThatHasAnotherNameStopsItBeforeAnythingIsWritten(t *testing.T) {
	cases := []struct {
		name string
		link func(t *testing.T, home string, want map[string][]byte)
	}{
		{"a versioned copy that is another name of config.json", func(t *testing.T, home string, want map[string][]byte) {
			v := ConfigFileName + configKeptUnder + "99.0.0"
			if err := os.Remove(filepath.Join(home, v)); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(filepath.Join(home, ConfigFileName), filepath.Join(home, v)); err != nil {
				t.Skipf("no link can be made here: %v", err)
			}
			want[v] = want[ConfigFileName]
		}},
		{"config.json with another name outside the move", func(t *testing.T, home string, want map[string][]byte) {
			outside := "my-settings.txt"
			if err := os.Link(filepath.Join(home, ConfigFileName), filepath.Join(home, outside)); err != nil {
				t.Skipf("no link can be made here: %v", err)
			}
			want[outside] = want[ConfigFileName]
		}},
		{"a copy in config that is another name of its source", func(t *testing.T, home string, want map[string][]byte) {
			if err := fileperm.MkdirOwnerOnly(filepath.Join(home, ConfigDirName)); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(filepath.Join(home, ProvidersFileName), filepath.Join(home, ConfigDirName, ProvidersFileName)); err != nil {
				t.Skipf("no link can be made here: %v", err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			want := layOldLayout(t, home)
			c.link(t, home, want)
			var thereBefore []byte
			linkedThere := filepath.Join(home, ConfigDirName, ProvidersFileName)
			if b, err := os.ReadFile(linkedThere); err == nil {
				thereBefore = b
			}
			prev := layoutPublish
			reached := false
			layoutPublish = func(from, to string) (bool, error) {
				reached = true
				return false, errors.New("the publish failed for the test")
			}
			logs := logsink.CaptureForTest(t)
			inForce, say := moveOldLayout(filepath.Join(home, ConfigFileName))
			layoutPublish = prev
			say()
			if reached {
				t.Fatal("THE MOVE WROTE BEFORE IT ASKED WHETHER A FILE HAS ANOTHER NAME: the failure armed after the replace was reached")
			}
			if inForce != filepath.Join(home, ConfigFileName) {
				t.Fatalf("A MOVE OF A FILE WITH ANOTHER NAME WAS MADE: %s", inForce)
			}
			if !logs.Contains("is a second name for another file") {
				t.Errorf("the refusal is not said with (g):\n%s", logs)
			}
			if logs.Contains("cannot run while config.json") {
				t.Errorf("(b) would have the operator move a file with another name:\n%s", logs)
			}
			check := func(when string) {
				t.Helper()
				if thereBefore != nil {
					if got, err := os.ReadFile(linkedThere); err != nil || string(got) != string(thereBefore) {
						t.Fatalf("%s: THE FILE IN CONFIG WITH ANOTHER NAME CHANGED: %q (%v)", when, got, err)
					}
					if err := os.Remove(linkedThere); err != nil {
						t.Fatal(err)
					}
					defer func() {
						if err := os.Link(filepath.Join(home, ProvidersFileName), linkedThere); err != nil {
							t.Fatal(err)
						}
					}()
				}
				checkOldLayoutAsFound(t, home, want, when)
			}
			check("after the refused move")
			_, say = moveOldLayout(filepath.Join(home, ConfigFileName))
			say()
			check("after a restart")
		})
	}
}

func TestANameMadeAfterTheCommitNeverEmptiesTheConfigurationInForce(t *testing.T) {
	home := t.TempDir()
	layOldLayout(t, home)
	endAtCommit(t, home)
	folder := filepath.Join(home, ConfigDirName)
	inForce := filepath.Join(folder, ConfigFileName)
	v := ConfigFileName + configKeptUnder + "99.0.0"
	if err := os.Remove(filepath.Join(home, v)); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(inForce, filepath.Join(home, v)); err != nil {
		t.Skipf("no link can be made here: %v", err)
	}
	if err := os.WriteFile(filepath.Join(folder, v), []byte(oldLayoutConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		if got, err := os.ReadFile(inForce); err != nil || string(got) != oldLayoutConfig {
			t.Fatalf("%s: THE CONFIGURATION IN FORCE IS NOT ITS BYTES: %q (%v)", when, got, err)
		}
		if got, err := os.ReadFile(filepath.Join(home, v)); err != nil || string(got) != oldLayoutConfig {
			t.Fatalf("%s: the file with another name beside the program was not kept: %q (%v)", when, got, err)
		}
		if sel := install.ConfigPathIn(home); sel != inForce {
			t.Fatalf("%s: the layout chooses %s", when, sel)
		}
		if _, err := LoadConfig(inForce); err != nil {
			t.Fatalf("%s: the configuration in force does not load: %v", when, err)
		}
	}
	logs := logsink.CaptureForTest(t)
	_, say := moveOldLayout(install.ConfigPathIn(home))
	say()
	check("after the cleanup")
	if !logs.Contains(fmt.Sprintf(layoutKept, home, v, folder)) {
		t.Errorf("the file kept for its other name is not said with (f):\n%s", logs)
	}
	_, say = moveOldLayout(install.ConfigPathIn(home))
	say()
	check("after a restart")
}

func TestARecordPathThatIsNotAFileStopsTheMoveAndIsKept(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	folder := filepath.Join(home, ConfigDirName)
	if err := fileperm.MkdirOwnerOnly(folder); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(folder, layoutMoveRecord)
	if err := os.Mkdir(record, 0o700); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(record, "theirs.txt")
	if err := os.WriteFile(inside, []byte("not the move's"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, when := range []string{"after the refused move", "after a restart"} {
		logs := logsink.CaptureForTest(t)
		inForce, say := moveOldLayout(filepath.Join(home, ConfigFileName))
		say()
		if inForce != filepath.Join(home, ConfigFileName) {
			t.Fatalf("%s: a move was made over a record path that is a folder: %s", when, inForce)
		}
		if got, err := os.ReadFile(inside); err != nil || string(got) != "not the move's" {
			t.Fatalf("%s: THE FOLDER AT THE RECORD PATH WAS REMOVED OR CHANGED: %q (%v)", when, got, err)
		}
		for n, body := range want {
			if got, err := os.ReadFile(filepath.Join(home, n)); err != nil || string(got) != string(body) {
				t.Fatalf("%s: %s IS NOT AS FOUND: %q (%v)", when, n, got, err)
			}
			if _, err := os.Lstat(filepath.Join(folder, n)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("%s: a copy of %s was left in the config folder: %v", when, n, err)
			}
		}
		if !logs.Contains("is not a regular file") {
			t.Errorf("%s: why the move was not made is not said:\n%s", when, logs)
		}
	}
}

func TestACleanupThatCannotReadItsRecordNeverSaysTheMoveWasMade(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	endAtCommit(t, home)
	record := filepath.Join(home, ConfigDirName, layoutMoveRecord)
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(record, 0o700); err != nil {
		t.Fatal(err)
	}
	logs := logsink.CaptureForTest(t)
	_, say := moveOldLayout(install.ConfigPathIn(home))
	say()
	if logs.Contains(layoutMoved) || logs.Contains(layoutMovedConfigOnly) {
		t.Fatalf("A CLEANUP THAT COULD NOT READ ITS RECORD SAID THE MOVE WAS MADE:\n%s", logs)
	}
	if !logs.Contains(fmt.Sprintf(layoutPublishedUnconfirmed, filepath.Join(home, ConfigDirName), home)) {
		t.Errorf("a cleanup that could not read its record is not said with (e):\n%s", logs)
	}
	for n, body := range want {
		if n == ConfigFileName {
			continue
		}
		if got, err := os.ReadFile(filepath.Join(home, n)); err != nil || string(got) != string(body) {
			t.Fatalf("%s beside the program changed: %q (%v)", n, got, err)
		}
	}
}

func TestAFileWithAnotherNameThatDiffersFromItsCopyIsNeverToldToBeRemoved(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	endAtCommit(t, home)
	folder := filepath.Join(home, ConfigDirName)
	v := ProvidersFileName + configKeptUnder + "99.0.0"
	if err := os.WriteFile(filepath.Join(folder, v), []byte(`{"providers": [{"name": "changed since"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(home, v), filepath.Join(home, "elsewhere.txt")); err != nil {
		t.Skipf("no link can be made here: %v", err)
	}
	logs := logsink.CaptureForTest(t)
	_, say := moveOldLayout(install.ConfigPathIn(home))
	say()
	if got, err := os.ReadFile(filepath.Join(home, v)); err != nil || string(got) != string(want[v]) {
		t.Fatalf("THE FILE WITH ANOTHER NAME CHANGED: %q (%v)", got, err)
	}
	if logs.Contains("Remove them") {
		t.Fatalf("A FILE WITH ANOTHER NAME WAS TOLD TO BE REMOVED:\n%s", logs)
	}
	if !logs.Contains(fmt.Sprintf(layoutKept, home, v, folder)) {
		t.Errorf("the file with another name is not said with (f):\n%s", logs)
	}
}

func TestARecordThatDoesNotCheckOutWholeIsActedOnNowhere(t *testing.T) {
	bad := []byte(ProvidersFileName + configKeptUnder + "99.0.0\nnot-a-config.txt\n")
	t.Run("a restart after the commit", func(t *testing.T) {
		home := t.TempDir()
		want := layOldLayout(t, home)
		endAtCommit(t, home)
		folder := filepath.Join(home, ConfigDirName)
		record := filepath.Join(folder, layoutMoveRecord)
		if err := os.WriteFile(record, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, when := range []string{"first start", "second start"} {
			logs := logsink.CaptureForTest(t)
			_, say := moveOldLayout(install.ConfigPathIn(home))
			say()
			for n, body := range want {
				if n == ConfigFileName {
					continue
				}
				if got, err := os.ReadFile(filepath.Join(home, n)); err != nil || string(got) != string(body) {
					t.Fatalf("%s: A RECORD THAT DOES NOT CHECK OUT HAD %s ACTED ON: %q (%v)", when, n, got, err)
				}
			}
			if got, err := os.ReadFile(record); err != nil || string(got) != string(bad) {
				t.Fatalf("%s: the record's bytes were not kept: %q (%v)", when, got, err)
			}
			if logs.Contains(layoutMoved) || logs.Contains(layoutMovedConfigOnly) {
				t.Fatalf("%s: a record that does not check out was said as a finished move:\n%s", when, logs)
			}
			if !logs.Contains(fmt.Sprintf(layoutPublishedUnconfirmed, folder, home)) {
				t.Errorf("%s: not said with (e):\n%s", when, logs)
			}
		}
	})
	t.Run("a move from the old layout", func(t *testing.T) {
		home := t.TempDir()
		want := layOldLayout(t, home)
		folder := filepath.Join(home, ConfigDirName)
		if err := fileperm.MkdirOwnerOnly(folder); err != nil {
			t.Fatal(err)
		}
		record := filepath.Join(folder, layoutMoveRecord)
		if err := os.WriteFile(record, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, when := range []string{"first start", "second start"} {
			inForce, say := moveOldLayout(filepath.Join(home, ConfigFileName))
			say()
			if inForce != filepath.Join(home, ConfigFileName) {
				t.Fatalf("%s: a move was made over a record that does not check out: %s", when, inForce)
			}
			if got, err := os.ReadFile(record); err != nil || string(got) != string(bad) {
				t.Fatalf("%s: THE RECORD'S BYTES WERE REPLACED: %q (%v)", when, got, err)
			}
			for n, body := range want {
				if got, err := os.ReadFile(filepath.Join(home, n)); err != nil || string(got) != string(body) {
					t.Fatalf("%s: %s IS NOT AS FOUND: %q (%v)", when, n, got, err)
				}
			}
		}
	})
}

func TestAFileThatCannotBeInspectedKeepsTheRecordAndTheNextStartFinishes(t *testing.T) {
	home := t.TempDir()
	want := layOldLayout(t, home)
	endAtCommit(t, home)
	folder := filepath.Join(home, ConfigDirName)
	record := filepath.Join(folder, layoutMoveRecord)
	target := filepath.Join(home, ProvidersFileName)
	prev := layoutNamesOf
	failed := false
	layoutNamesOf = func(p string) (uint64, error) {
		if p == target && !failed {
			failed = true
			return 0, errors.New("the query failed once for the test")
		}
		return prev(p)
	}
	t.Cleanup(func() { layoutNamesOf = prev })
	logs := logsink.CaptureForTest(t)
	_, say := moveOldLayout(install.ConfigPathIn(home))
	say()
	if !failed {
		t.Fatal("the failing query was never reached")
	}
	if _, err := os.Lstat(record); err != nil {
		t.Fatalf("THE RECORD WAS REMOVED THOUGH A FILE COULD NOT BE INSPECTED: %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != string(want[ProvidersFileName]) {
		t.Fatalf("the file that could not be inspected changed: %q (%v)", got, err)
	}
	if logs.Contains(layoutMoved) || logs.Contains(layoutMovedConfigOnly) || !logs.Contains(fmt.Sprintf(layoutPublishedUnconfirmed, folder, home)) {
		t.Errorf("an inspection error is not said with (e) alone:\n%s", logs)
	}
	_, say = moveOldLayout(install.ConfigPathIn(home))
	say()
	delete(want, ConfigFileName)
	checkInConfigFolder(t, home, want)
}
