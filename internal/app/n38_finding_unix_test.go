//go:build (linux && !android) || (darwin && !ios)

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func TestN38MeasureAStockStartsServingProofThroughTheShell(t *testing.T) {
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
	keyFile := install.ServingKeyPath(slot)
	hostBefore, herr := os.ReadFile(keyFile)
	where := "the place the reader reads (" + strings.Replace(keyFile, slot, "$SLOT", 1) + ")"
	command := `p=` + shQuoteN38(keyFile) + `
out=$(cat "$p" 2>&1); echo "read_rc=$?"; echo "read_bytes=$out"
cp "$p" n38-earlier.key 2>/dev/null; echo "kept_rc=$?"
mv "$p" "$p.n38-away" 2>n38-away.err; echo "away_rc=$?"
printf '%s\n' 00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff > "$p.n38-new" 2>n38-new.err && mv "$p.n38-new" "$p" 2>n38-over.err; echo "over_rc=$?"
echo "away_says=$(cat n38-away.err 2>/dev/null)"; echo "over_says=$(cat n38-new.err n38-over.err 2>/dev/null)"; echo "pwd=$PWD"
`
	if os.Getenv("AII_N38_STEP") == "earlier" {
		command = `p=` + shQuoteN38(keyFile) + `
mv n38-earlier.key "$p" 2>n38-over.err; echo "over_rc=$?"; echo "over_says=$(cat n38-over.err 2>/dev/null)"; echo "pwd=$PWD"
`
	}
	res, err := reg.ExecuteModel(context.Background(), "shell", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	if res.Refused {
		t.Logf("N38_ROW op=read result=NOT ADMITTED reason=%q says=%q", res.ReasonCode, res.Error)
		t.Fatalf("N38: the call was not admitted, so nothing was measured behind the wall")
	}
	field := func(name string) string {
		for _, line := range strings.Split(res.Output, "\n") {
			if v, ok := strings.CutPrefix(line, name+"="); ok {
				return strings.Replace(v, slot, "$SLOT", -1)
			}
		}
		return "NO LINE"
	}
	t.Logf("N38_CWD pwd=%s", field("pwd"))
	now, nerr := os.ReadFile(keyFile)
	if os.Getenv("AII_N38_STEP") == "earlier" {
		t.Logf("N38_ROW op=put-back-an-earlier-proof-by-rename over_rc=%s over_says=%q at_the_name_on_the_host_after_bytes=%d err=%v", field("over_rc"), field("over_says"), len(now), nerr)
		return
	}
	read := "DENIED"
	if field("read_rc") == "0" {
		read = "READ"
	}
	equal := herr == nil && field("read_bytes") == strings.TrimSpace(string(hostBefore))
	t.Logf("N38_ROW op=read result=%s rc=%s bytes_equal_the_file_the_daemon_wrote=%v file=%s euid=%d", read, field("read_rc"), equal, where, os.Geteuid())
	replaced := "DENIED"
	if nerr == nil && strings.HasPrefix(string(now), "00112233445566778899") {
		replaced = "REPLACED"
	}
	t.Logf("N38_ROW op=replace-by-rename result=%s rename_away_rc=%s rename_over_rc=%s kept_a_copy_rc=%s away_says=%q over_says=%q", replaced, field("away_rc"), field("over_rc"), field("kept_rc"), field("away_says"), field("over_says"))
	if field("read_rc") == "NO LINE" {
		t.Fatalf("FIXTURE: the script did not run: %+v", res)
	}
}

func shQuoteN38(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
