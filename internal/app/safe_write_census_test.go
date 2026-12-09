package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"testing"
)

var safeWriteCensus = []struct {
	pattern string
	why     string
}{
	{"data/serving.key", "the dashboard's serving key, on every posture, kept in the host's data folder"},
	{".boot_completed", "the update's boot mark (the SAFE review's ruled writes)"},
	{".identity.lock", "the one-process claim; it holds no data"},
	{"aii.db.lock", "the one-process claim on the database, taken before any restore or open; it holds no data"},
	{"aii.db-wal", "SQLite's file beside the read-only mount; the database's bytes are unchanged"},
	{"aii.db-shm", "SQLite's file beside the read-only mount; the database's bytes are unchanged"},
	{"SKILLS.md", "the platform's document, seeded; an edited copy is the identity's and kept"},
	{"METHOD.md", "the platform's document, seeded; an edited copy is the identity's and kept"},
	{"seeded-docs/SKILLS.md.seedkey", "the seed's record of what it wrote"},
	{"seeded-docs/METHOD.md.seedkey", "the seed's record of what it wrote"},
	{"SKILLS.md.new", "the newer platform version beside an edited copy, which stays as it is"},
	{"METHOD.md.new", "the newer platform version beside an edited copy, which stays as it is"},
}

func homeFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		h := sha256.New()
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			h.Write(b)
		}
		h.Write([]byte(info.Mode().String()))
		rel, _ := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func censusAllows(rel string) bool {
	for _, c := range safeWriteCensus {
		if ok, _ := path.Match(c.pattern, rel); ok {
			return true
		}
	}
	return false
}

func TestASafeStartWritesOnlyWhatTheCensusNames(t *testing.T) {
	for _, tc := range safeBootCases() {
		t.Run(tc.name, func(t *testing.T) {
			holdRing5AsksOff(t)
			dir := t.TempDir()
			keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Census")
			buildPriorProjection(t, ledgerPath, dbPath)
			cfg := safebootConfig(t, dir, "Census", keyPath, ledgerPath, dbPath)
			tc.setup(t, cfg, dir, keyPath, ledgerPath, dbPath)
			before := homeFiles(t, dir)
			if _, existed := before["aii.db.lock"]; existed {
				t.Fatalf("rig: aii.db.lock already existed before SAFE start for %s", tc.name)
			}
			a := New(cfg)
			start := startLiveForTest
			if tc.noRing5 {
				start = func(a *App) error { return a.startLive() }
			}
			if err := start(a); err != nil {
				t.Fatal(err)
			}
			if _, safe := a.SafeMode(); !safe {
				stopApp(t, a)
				t.Fatal("the rig did not start into SAFE")
			}
			stopApp(t, a)
			for _, w := range censusBreaches(before, homeFiles(t, dir)) {
				t.Errorf("SAFE for %s did what the census does not name: %s", tc.name, w)
			}
			if err := checkEmptyDatabaseClaim(dbPath); err != nil {
				t.Errorf("SAFE for %s: %v", tc.name, err)
			}
		})
	}
}

func TestASafeStartLeavesTheIdentitysEditedCopyAsItIs(t *testing.T) {
	holdRing5AsksOff(t)
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Census")
	buildPriorProjection(t, ledgerPath, dbPath)
	cfg := safebootConfig(t, dir, "Census", keyPath, ledgerPath, dbPath)
	tamperChain(t, keyPath, ledgerPath)
	edited := []byte("# Skills\n\nMy own notes on how I work, written by me.\n")
	if err := os.WriteFile(filepath.Join(dir, "SKILLS.md"), edited, 0o644); err != nil {
		t.Fatal(err)
	}
	before := homeFiles(t, dir)
	if _, existed := before["aii.db.lock"]; existed {
		t.Fatal("rig: aii.db.lock already existed before SAFE start")
	}
	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	_, safe := a.SafeMode()
	stopApp(t, a)
	if !safe {
		t.Fatal("rig: the start with a broken chain is not SAFE")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "SKILLS.md")); err != nil || !bytes.Equal(got, edited) {
		t.Fatalf("A SAFE START CHANGED THE IDENTITY'S OWN SKILLS.md: %q %v", got, err)
	}
	for _, w := range censusBreaches(before, homeFiles(t, dir)) {
		t.Errorf("the start did what the census does not name: %s", w)
	}
	if err := checkEmptyDatabaseClaim(dbPath); err != nil {
		t.Errorf("SAFE edited-copy start: %v", err)
	}
}

func checkEmptyDatabaseClaim(dbPath string) error {
	claimPath := dbPath + ".lock"
	info, err := os.Lstat(claimPath)
	if err != nil {
		return fmt.Errorf("database claim %s missing: %w", claimPath, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("database claim %s is not a regular file: mode=%v", claimPath, info.Mode())
	}
	if info.Size() != 0 {
		return fmt.Errorf("database claim %s has length %d, want 0", claimPath, info.Size())
	}
	return nil
}

func TestDatabaseClaimSizeCheckRefusesMissingOrNonEmpty(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aii.db")
	claimPath := dbPath + ".lock"

	if err := checkEmptyDatabaseClaim(dbPath); err == nil {
		t.Fatal("missing claim passed checkEmptyDatabaseClaim")
	}
	if err := os.Mkdir(claimPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := checkEmptyDatabaseClaim(dbPath); err == nil {
		t.Fatal("directory claim passed checkEmptyDatabaseClaim")
	}
	if err := os.Remove(claimPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claimPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEmptyDatabaseClaim(dbPath); err == nil {
		t.Fatal("non-empty claim passed checkEmptyDatabaseClaim")
	}
	if err := os.WriteFile(claimPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkEmptyDatabaseClaim(dbPath); err != nil {
		t.Fatalf("empty regular claim failed checkEmptyDatabaseClaim: %v", err)
	}
}

func censusBreaches(before, after map[string]string) []string {
	var out []string
	for rel, sum := range after {
		was, ok := before[rel]
		switch {
		case ok && was == sum:
		case censusAllows(rel):
		case ok:
			out = append(out, "changed "+rel)
		default:
			out = append(out, "created "+rel)
		}
	}
	for rel := range before {
		if _, ok := after[rel]; !ok {
			out = append(out, "removed "+rel)
		}
	}
	sort.Strings(out)
	return out
}

func TestTheCensusSeesWhatAStartRemovedOrWrote(t *testing.T) {
	before := map[string]string{"ledger.jsonl": "a", "identity.sec": "b", "data/serving.key": "c"}
	after := map[string]string{"ledger.jsonl": "a", "data/serving.key": "d", "notes.txt": "e"}
	got := censusBreaches(before, after)
	want := []string{"created notes.txt", "removed identity.sec"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("census breaches %q, want %q (a changed serving.key is ruled)", got, want)
	}
}

func TestTheCensusRulesTheServingKeyInItsDataFolder(t *testing.T) {
	if !censusAllows("data/serving.key") {
		t.Fatal("the census does not rule data/serving.key, where the host keeps the dashboard's serving key")
	}
	if censusAllows("serving.key") {
		t.Fatal("the census still rules serving.key at the home's root, where no start writes it now")
	}
}
