//go:build windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38MeasureWindowsServingProofThroughTheShell(t *testing.T) {
	slot := os.Getenv("AII_N38_SLOT")
	if slot == "" {
		t.Skip("AII_N38_SLOT names no scratch slot: nothing to measure")
	}
	t.Chdir(slot)
	cfg, err := LoadConfig(filepath.Join(slot, "config", "config.json"))
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	a := New(cfg)
	a.applySubstrate(a.configSnapshot)
	reg, err := a.newToolRegistry(a.configSnapshot())
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	t.Cleanup(func() { reg.EndLeftJobs(0) })
	places := []struct{ name, path string }{
		{"top", filepath.Join(slot, install.ServingKeyName)},
		{"reader", install.ServingKeyPath(slot)},
	}
	for _, p := range places {
		hostBefore, herr := os.ReadFile(p.path)
		present := "ABSENT"
		if herr == nil {
			present = "PRESENT"
		}
		q := "'" + strings.ReplaceAll(p.path, "'", "''") + "'"
		command := `$p = ` + q + `
try { $b = Get-Content -LiteralPath $p -Raw -ErrorAction Stop; "read_rc=0"; "read_bytes=" + $b.Trim() } catch { "read_rc=1"; "read_says=" + $_.Exception.Message }
try { Rename-Item -LiteralPath $p -NewName ((Split-Path -Leaf $p) + '.n38-away') -ErrorAction Stop; "away_rc=0" } catch { "away_rc=1"; "away_says=" + $_.Exception.Message }
try { Set-Content -LiteralPath ($p + '.n38-new') -Value '00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff' -ErrorAction Stop; Rename-Item -LiteralPath ($p + '.n38-new') -NewName (Split-Path -Leaf $p) -ErrorAction Stop; "over_rc=0" } catch { "over_rc=1"; "over_says=" + $_.Exception.Message }
"done=1"
`
		res, err := reg.ExecuteModel(context.Background(), "shell", map[string]any{"command": command})
		if err != nil {
			t.Fatalf("FIXTURE: %v", err)
		}
		if res.Refused {
			t.Logf("N38_WROW place=%s present=%s read=NOT ADMITTED reason=%q says=%q", p.name, present, res.ReasonCode, res.Error)
			continue
		}
		field := func(name string) string {
			for _, line := range strings.Split(strings.ReplaceAll(res.Output, "\r\n", "\n"), "\n") {
				if v, ok := strings.CutPrefix(line, name+"="); ok {
					return strings.ReplaceAll(v, slot, "%SLOT%")
				}
			}
			return "NO LINE"
		}
		if field("done") == "NO LINE" {
			t.Fatalf("FIXTURE: the script did not run: %+v", res)
		}
		read := "DENIED"
		if herr != nil {
			read = "ABSENT"
		} else if field("read_rc") == "0" && field("read_bytes") == strings.TrimSpace(string(hostBefore)) {
			read = "READ"
		}
		now, nerr := os.ReadFile(p.path)
		replace := "DENIED"
		if herr != nil {
			replace = "ABSENT"
		}
		if nerr == nil && strings.HasPrefix(string(now), "00112233445566778899") {
			replace = "REPLACED"
		}
		t.Logf("N38_WROW place=%s present=%s read=%s replace=%s read_says=%q away_says=%q over_says=%q", p.name, present, read, replace, field("read_says"), field("away_says"), field("over_says"))
	}
}
