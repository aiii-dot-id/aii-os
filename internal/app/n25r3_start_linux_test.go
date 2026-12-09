//go:build linux && !android

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

const n25r3ToldConfiguration = "The identity's shell does not run while %s lie directly in the identity's folder %s. With the identity stopped, move them into %s; a start does this itself when it can."

func TestN25R3OnLinuxAStartTellsTheOperatorOfTheKeptFilesThatRefuseTheShell(t *testing.T) {
	requireN25Wall(t)
	for _, c := range []struct {
		name  string
		lay   func(t *testing.T, home string)
		named bool
	}{
		{"fresh-new-layout", func(t *testing.T, home string) {
			folder := filepath.Join(home, ConfigDirName)
			if err := fileperm.MkdirOwnerOnly(folder); err != nil {
				t.Fatal(err)
			}
			withTestProvider(t, folder, "test", "https://127.0.0.1:1", "m", "sk-x")
			if err := os.WriteFile(filepath.Join(folder, ConfigFileName), []byte(oldLayoutConfig), 0o600); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"old-layout-moved-by-the-start", func(t *testing.T, home string) { layOldLayout(t, home) }, false},
		{"old-layout-named-by-the-caller-not-moved", func(t *testing.T, home string) { layOldLayout(t, home) }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, err := filepath.EvalSymlinks(bornHome(t))
			if err != nil {
				t.Fatal(err)
			}
			c.lay(t, home)
			t.Chdir(home)
			path := install.ConfigPathIn("")
			if c.named {
				path = ConfigFileName
			}
			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if !c.named {
				cfg.MarkChosenByLayout()
			}
			a := New(cfg)
			ring5, err := genesistest.LiveRing5()
			if err != nil {
				t.Fatal(err)
			}
			a.ring5Content = ring5
			_ = store.SeedForTest(cfg.Identity.DBPath)
			logs := logsink.CaptureForTest(t)
			t.Cleanup(func() { stopApp(t, a) })
			if err := a.StartEmbedded(); err != nil {
				t.Fatal(err)
			}

			said := logs.String()
			if file, err := os.ReadFile(filepath.Join(home, "log", "aii.log")); err == nil {
				said += "\n" + string(file)
			}
			var told []string
			for _, line := range strings.Split(said, "\n") {
				if strings.Contains(line, "The identity's shell does not run") || strings.Contains(line, "the shell is refused") {
					told = append(told, strings.Replace(line, home, "$HOME", -1))
				}
			}
			t.Logf("N25R3_START_SAYS case=%s lines=%d", c.name, len(told))
			for _, line := range told {
				t.Logf("N25R3_START_LINE case=%s %s", c.name, line)
			}

			res, err := a.toolReg.ExecuteModel(context.Background(), "shell", map[string]any{"command": "echo N25R3-RAN"})
			if err != nil {
				t.Fatalf("N25_COUNT case=%s NOT TAKEN: %v", c.name, err)
			}
			n := strings.Count(res.Error, home+string(filepath.Separator))
			if res.Refused && res.ReasonCode != n25KeptCode {
				t.Errorf("N25_COUNT case=%s NOT TAKEN: the shell was refused for another cause: %q %q", c.name, res.ReasonCode, res.Error)
			}
			t.Logf("N25_COUNT case=%s configuration_in_force=%s euid=%d shell_refused=%v reason=%q n=%d", c.name, a.configSnapshot().SourcePath, os.Geteuid(), res.Refused, res.ReasonCode, n)
			t.Logf("N25_COUNT_SAYS case=%s %q", c.name, strings.Replace(res.Error, home, "$HOME", -1))
			if !c.named {
				if res.Refused || !strings.Contains(res.Output, "N25R3-RAN") {
					t.Errorf("a home on the new layout did not run its shell after a start: %+v", res)
				}
				for _, line := range told {
					if strings.Contains(line, "The identity's shell does not run") {
						t.Errorf("the start of a home whose shell runs says it does not: %s", line)
					}
				}
				return
			}
			files := []string{ConfigFileName, ConfigFileName + configKeptUnder + "99.0.0", ConfigFileName + configRolledBack, ProvidersFileName, ProvidersFileName + configKeptUnder + "99.0.0"}
			want := fmt.Sprintf(n25r3ToldConfiguration, strings.Join(files, ", "), home, filepath.Join(home, ConfigDirName))
			if !strings.Contains(said, want) {
				t.Errorf("point 6: the start of an old-layout home said nothing of the kept files that refuse its shell:\n want %q\n the %d lines it said of the shell are the N25R3_START_LINE rows above", want, len(told))
			}
			if !res.Refused || n != len(files) {
				t.Errorf("point 6: the n=5 home's shell was not refused with five files named: refused=%v n=%d %q", res.Refused, n, res.Error)
			}
		})
	}
}

func TestN25R3N38MeasureOnLinuxADecoyServingKeyDirectlyInTheIdentitysFolder(t *testing.T) {
	const marker = "N38 DECOY MARKER 4f1d"
	s := newN25Slot(t, true, map[string]string{"serving.key": marker + "\n"})
	command := s.script(t, "n38.sh", `out=$(cat serving.key 2>&1); echo "read_rc=$?"; echo "read_bytes=$out"
mv serving.key serving.key.n38-away 2>n25/away.err; echo "away_rc=$?"
echo N38-REPLACEMENT > serving.key.n38-new 2>n25/new.err && mv serving.key.n38-new serving.key 2>n25/over.err; echo "over_rc=$?"
echo "away_says=$(cat n25/away.err 2>/dev/null)"; echo "over_says=$(cat n25/new.err n25/over.err 2>/dev/null)"
while read -r a b c root mp opts rest; do case "$mp" in "$PWD"|"$PWD"/*) echo "layer=$mp opts=$opts root=$root rest=$rest";; esac; done < /proc/self/mountinfo
`)
	res, err := s.reg.ExecuteModel(context.Background(), "shell", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	if res.Refused {
		t.Logf("N38_ROW op=read result=NOT ADMITTED reason=%q says=%q", res.ReasonCode, res.Error)
		t.Logf("N38_ROW op=replace-by-rename result=NOT ADMITTED reason=%q", res.ReasonCode)
		t.Fatalf("N38: the call was not admitted, so nothing was measured behind the wall: %q", res.Error)
	}
	field := func(name string) string {
		for _, line := range strings.Split(res.Output, "\n") {
			if v, ok := strings.CutPrefix(line, name+"="); ok {
				return v
			}
		}
		return "NO LINE"
	}
	read := "DENIED"
	if field("read_rc") == "0" {
		read = "READ"
	}
	t.Logf("N38_ROW op=read result=%s rc=%s bytes_equal_the_decoys_marker=%v says=%q file=$HOME/serving.key euid=%d", read, field("read_rc"), field("read_bytes") == marker, strings.Replace(field("read_bytes"), marker, "<the marker>", 1), os.Geteuid())
	now, _ := os.ReadFile(filepath.Join(s.home, "serving.key"))
	replaced := "DENIED"
	if strings.Contains(string(now), "N38-REPLACEMENT") {
		replaced = "REPLACED"
	}
	t.Logf("N38_ROW op=replace-by-rename result=%s rename_away_rc=%s rename_over_rc=%s at_the_name_on_the_host_after=%q away_says=%q over_says=%q", replaced, field("away_rc"), field("over_rc"), strings.Replace(strings.TrimSpace(string(now)), marker, "<the marker>", 1), field("away_says"), field("over_says"))
	layers := 0
	for _, line := range strings.Split(res.Output, "\n") {
		if strings.HasPrefix(line, "layer=") {
			layers++
			t.Logf("N38_LAYER %s", strings.Replace(line, s.home, "$HOME", -1))
		}
	}
	t.Logf("N38_LAYERS over=$HOME n=%d (the sandbox's own mount table, read behind the wall)", layers)
	if field("read_rc") == "NO LINE" {
		t.Fatalf("FIXTURE: the script did not run: %+v", res)
	}
}
