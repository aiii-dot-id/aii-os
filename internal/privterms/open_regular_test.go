package privterms

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOpenWorktreeRegularAndScanEntry(t *testing.T) {
	terms, err := Parse("word:Zorvath\nsub:/srv/never-real/\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	root := t.TempDir()
	files := map[string][]byte{
		"clean.txt":        []byte("hello world\n"),
		"sub/note.txt":     []byte("mentioned Zorvath here\n"),
		"bin/data.bin":     []byte("ELF\x00Zorvath\n"),
		"docs/internal.md": []byte("docs mention Zorvath\n"),
	}
	for rel, data := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("MkdirAll %s: %v", rel, err)
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			t.Fatalf("WriteFile %s: %v", rel, err)
		}
	}

	rootFS, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer rootFS.Close()

	f, isSym, err := openWorktreeRegular(rootFS, "clean.txt", "clean.txt")
	if err != nil || isSym || f == nil {
		t.Fatalf("openWorktreeRegular(clean.txt) = (%v, %v, %v); want regular file", f, isSym, err)
	}
	gotBytes, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(gotBytes) != "hello world\n" {
		t.Fatalf("read clean.txt = (%q, %v); want hello world", string(gotBytes), err)
	}

	hostPrivate := RepoID(ProfileHost, SidePrivate)
	var rep Report
	if err := scanWorktreeEntry(rootFS, hostPrivate, "sub/note.txt", ProfilePublic, terms, &rep); err != nil {
		t.Fatalf("scanWorktreeEntry(sub/note.txt): %v", err)
	}
	if rep.BlobsChecked != 1 || len(rep.CheckedPaths) != 1 || rep.CheckedPaths[0] != "sub/note.txt" {
		t.Fatalf("unexpected report counts for sub/note.txt: %+v", rep)
	}
	if len(rep.Findings) != 1 || rep.Findings[0] != "sub/note.txt:1 contains private term #1 (word)" {
		t.Fatalf("unexpected findings: %q", rep.Findings)
	}
	if strings.Contains(rep.Findings[0], "Zorvath") {
		t.Fatalf("finding echoed term: %s", rep.Findings[0])
	}

	var binRep Report
	if err := scanWorktreeEntry(rootFS, hostPrivate, "bin/data.bin", ProfilePublic, terms, &binRep); err != nil {
		t.Fatalf("scanWorktreeEntry(bin/data.bin): %v", err)
	}
	if binRep.BlobsBinary != 1 || binRep.BlobsChecked != 0 || len(binRep.Findings) != 0 {
		t.Fatalf("unexpected binary report: %+v", binRep)
	}

	if df, dsym, derr := openWorktreeRegular(rootFS, "sub", "sub"); !errors.Is(derr, errWorktreeDir) || df != nil || dsym {
		t.Fatalf("openWorktreeRegular(sub) = (%v, %v, %v); want errWorktreeDir", df, dsym, derr)
	}
	var dirRep Report
	if err := scanWorktreeEntry(rootFS, hostPrivate, "sub", ProfilePublic, terms, &dirRep); err == nil || !strings.Contains(err.Error(), "unscanned directory/gitlink") {
		t.Fatalf("scanWorktreeEntry(sub) err = %v; want unscanned directory/gitlink refusal", err)
	}
	if dirRep.Gitlinks != 1 {
		t.Fatalf("expected Gitlinks=1, got %d", dirRep.Gitlinks)
	}

	if mf, msym, merr := openWorktreeRegular(rootFS, "absent.txt", "absent.txt"); !errors.Is(merr, os.ErrNotExist) || mf != nil || msym {
		t.Fatalf("openWorktreeRegular(absent.txt) = (%v, %v, %v); want os.ErrNotExist", mf, msym, merr)
	}
	var missRep Report
	if err := scanWorktreeEntry(rootFS, hostPrivate, "absent.txt", ProfilePublic, terms, &missRep); err != nil || missRep.EntriesTotal != 0 {
		t.Fatalf("scanWorktreeEntry(absent.txt) = err %v, total %d; want nil, 0", err, missRep.EntriesTotal)
	}

	var hostDocsRep Report
	if err := scanWorktreeEntry(rootFS, hostPrivate, "docs/internal.md", ProfileHost, terms, &hostDocsRep); err != nil {
		t.Fatalf("scanWorktreeEntry(docs/internal.md host): %v", err)
	}
	if hostDocsRep.BlobsExcluded != 1 || hostDocsRep.BlobsChecked != 0 || len(hostDocsRep.Findings) != 0 {
		t.Fatalf("unexpected ProfileHost docs report: %+v", hostDocsRep)
	}
	var pubDocsRep Report
	if err := scanWorktreeEntry(rootFS, RepoID(ProfileHost, SidePublic), "docs/internal.md", ProfilePublic, terms, &pubDocsRep); err != nil {
		t.Fatalf("scanWorktreeEntry(docs/internal.md public): %v", err)
	}
	if pubDocsRep.BlobsChecked != 1 || len(pubDocsRep.Findings) != 1 {
		t.Fatalf("unexpected ProfilePublic docs report: %+v", pubDocsRep)
	}

	for _, bad := range []string{"", "/abs.txt", "../escape.txt", "sub/../clean.txt", "sub/./clean.txt"} {
		if err := validateRelPath(bad); err == nil {
			t.Errorf("validateRelPath(%q) succeeded, want refusal", bad)
		}
	}
	bsErr := validateRelPath(`sub\clean.txt`)
	if runtime.GOOS == "windows" {
		if bsErr == nil || !strings.Contains(bsErr.Error(), "unsupported backslash") {
			t.Fatalf("validateRelPath backslash on Windows = %v; want unsupported backslash refusal", bsErr)
		}
	} else if bsErr != nil {
		t.Fatalf("validateRelPath backslash on Unix = %v; want nil", bsErr)
	}
}

func TestParseAndScopedAllowWithoutGit(t *testing.T) {
	terms, err := Parse("# comment\nword:Zorvath\nsub:/srv/never-real/\nallow:internal/x/x.go:Zorvath\nallow-repo:sdk:private:cmd/a.go:Zorvath\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if terms.AllowCount() != 2 {
		t.Fatalf("AllowCount() = %d; want 2", terms.AllowCount())
	}
	content := []byte("line1 Zorvath\nline2 /srv/never-real/x\n")
	hostPriv := RepoID(ProfileHost, SidePrivate)
	hostPub := RepoID(ProfileHost, SidePublic)
	sdkPriv := RepoID("sdk", SidePrivate)
	sdkPub := RepoID("sdk", SidePublic)

	if got := terms.Scan(hostPriv, "internal/x/x.go", content); len(got) != 1 || !strings.Contains(got[0], "#2 (sub)") {
		t.Fatalf("host:private allowed path findings = %q; want only #2 (sub)", got)
	}
	if got := terms.Scan(hostPub, "internal/x/x.go", content); len(got) != 2 {
		t.Fatalf("host:public should not inherit host:private allow: %q", got)
	}
	if got := terms.Scan(sdkPriv, "cmd/a.go", content); len(got) != 1 || !strings.Contains(got[0], "#2 (sub)") {
		t.Fatalf("sdk:private allowed path findings = %q; want only #2 (sub)", got)
	}
	if got := terms.Scan(sdkPub, "cmd/a.go", content); len(got) != 2 {
		t.Fatalf("sdk:public should not inherit sdk:private allow: %q", got)
	}
	if !IsBinary([]byte("abc\x00def")) || IsBinary([]byte("plain text\n")) {
		t.Fatalf("IsBinary classification mismatch")
	}

	badCases := []struct {
		name    string
		input   string
		wantSub string
	}{
		{
			name:    "empty_file_rejected_by_empty_matcher_rule",
			input:   "",
			wantSub: "the terms file lists no term",
		},
		{
			name:    "allow_only_without_terms_rejected_by_empty_matcher_rule",
			input:   "allow-repo:sdk:private:x.go:Zorvath\n",
			wantSub: "the terms file lists no term",
		},
		{
			name:    "unknown_directive_with_term_present",
			input:   "word:Zorvath\nunknown:Zorvath\n",
			wantSub: "unknown kind (word, sub, allow or allow-repo)",
		},
		{
			name:    "malformed_allow_with_term_present",
			input:   "word:Zorvath\nallow:onlypath\n",
			wantSub: "an allow line is allow:<path>:<term>",
		},
		{
			name:    "invalid_allow_repo_side_with_term_present",
			input:   "word:Zorvath\nallow-repo:sdk:bogus:x.go:Zorvath\n",
			wantSub: `an allow-repo side must be "private" or "public"`,
		},
	}
	for _, tc := range badCases {
		if _, err := Parse(tc.input); err == nil {
			t.Errorf("%s: Parse succeeded, want error containing %q", tc.name, tc.wantSub)
		} else {
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("%s: Parse error = %q; want substring %q", tc.name, err.Error(), tc.wantSub)
			}
			if strings.Contains(err.Error(), "Zorvath") {
				t.Errorf("%s: Parse error echoed term: %v", tc.name, err)
			}
		}
	}

	manifestPath := filepath.Join(t.TempDir(), ManifestFileName)
	manifestJSON := `{"host":{"repo":"/tmp/host"},"tools":{"repo":"/tmp/tools"}}`
	if err := os.WriteFile(manifestPath, []byte(manifestJSON), 0o600); err != nil {
		t.Fatalf("WriteFile manifest: %v", err)
	}
	if _, err := LoadManifest(manifestPath); err == nil || !strings.Contains(err.Error(), `defines reserved key "tools"`) {
		t.Fatalf("LoadManifest reserved tools key err = %v; want reserved key refusal", err)
	}
}
