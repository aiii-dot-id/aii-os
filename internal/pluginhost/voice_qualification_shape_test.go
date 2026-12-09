//go:build (linux && !android) || (darwin && !ios) || windows

package pluginhost

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The record the Windows voice qualification writes, made by its own
// writers from fixed values, byte for byte. aii-release-tools keeps a copy
// of this file as the accepted case of the cut's checker, with this
// commit and its sha256: a change here changes that copy.
// AII_UPDATE_QUALIFICATION_RECORD=1 rewrites it.
const qualificationRecordFixture = "testdata/voice-qualification-record.json"

// qualificationRowsFile is the one list of the record's rows.
const qualificationRowsFile = "testdata/voice-qualification-rows.txt"

func qualificationRowList(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(qualificationRowsFile)
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			rows = append(rows, line)
		}
	}
	return rows
}

func TestTheQualificationRecordKeepsTheShapeTheCutReads(t *testing.T) {
	started := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	record := qualificationRecord("id.aiii.voice-9.9.9.aiiospkg", "id.aiii.voice", "9.9.9",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "9.9.9", "windows/amd64", started)
	rows := []map[string]any{selftestRow(true)}
	for _, j := range voiceJourneys {
		for _, mode := range voiceModes {
			rows = append(rows, journeyRow(rowName(mode, j.name), expectedSet(mode == "budget"), true, "tier 3, "+expectedSet(mode == "budget")+", passed", 1.5))
		}
	}
	var made []string
	for _, r := range rows {
		made = append(made, r["row"].(string))
	}
	if listed := qualificationRowList(t); strings.Join(made, "\n") != strings.Join(listed, "\n") {
		t.Fatalf("the writer makes the rows %v and %s lists %v: a journey and the row list change together, in one commit (the cut reads the list)", made, qualificationRowsFile, listed)
	}
	dir := t.TempDir()
	if err := writeQualification(dir, record, rows, true, started.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "qualification.json"))
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AII_UPDATE_QUALIFICATION_RECORD") == "1" {
		if err := os.WriteFile(qualificationRecordFixture, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(qualificationRecordFixture)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the qualification record's bytes changed; the cut's checker in aii-release-tools reads this shape, and its copy of %s must be remade from this writer:\n%s", qualificationRecordFixture, got)
	}
	sum := sha256.Sum256(got)
	t.Logf("%s sha256 %s", qualificationRecordFixture, hex.EncodeToString(sum[:]))
}
