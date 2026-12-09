package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

// AII LEDGER SCREEN REPORTS AND WRITES NOTHING, on a synthetic
// ledger written as a release before the screen wrote it: a note holding a key, a clean note, and
// a note under a model stamp with a key's shape; and the same file as a closed segment. Each match
// is said by seq, type, field and kind; the one in the stamp as a field never rewritten; no line
// holds the value; the files are byte-unchanged; exit 1. A clean ledger exits 0.
func TestLedgerScreenReportsAndWritesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger.jsonl")
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	l, err := ledger.New(path)
	if err != nil {
		t.Fatal(err)
	}
	key := "sk-ant-api03-" + strings.Repeat("Ls8", 10)
	stamp := "sk-ant-api03-" + strings.Repeat("St9", 10)
	for _, p := range []map[string]any{
		{"id": "e1", "content": "pasted " + key},
		{"id": "e2", "content": "an ordinary note"},
	} {
		if _, err := l.Append(ledger.EventExperienceCreate, 3, p, kp); err != nil {
			t.Fatal(err)
		}
	}
	l.SetModelID(stamp)
	if _, err := l.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e3", "content": "a note"}, kp); err != nil {
		t.Fatal(err)
	}
	l.Close()
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	seg := filepath.Join(dir, "segment-1-3.jsonl.gz")
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(before)
	w.Close()
	if err := os.WriteFile(seg, gz.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := ledgerScreen([]string{path, seg}, &stdout, &stderr)
	want := "seq 1  experience.create  an api key in content\n" +
		"seq 3  experience.create  an api key in model_id, a field that is never rewritten\n"
	if code != 1 || stdout.String() != want+want {
		t.Fatalf("exit %d\n%s\nwant\n%s%s", code, stdout.String(), want, want)
	}
	if !strings.Contains(stderr.String(), "6 records read from 2 files; 4 matches. Nothing was changed.") {
		t.Errorf("stderr %q", stderr.String())
	}
	for _, v := range []string{"Ls8Ls8", "St9St9"} {
		if strings.Contains(stdout.String()+stderr.String(), v) {
			t.Errorf("the report holds a value")
		}
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Error("the ledger changed")
	}

	clean := filepath.Join(t.TempDir(), "ledger.jsonl")
	cl, err := ledger.New(clean)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e1", "content": "fa7b8a08ec34 at 2026-11-19T03:12:09Z"}, kp); err != nil {
		t.Fatal(err)
	}
	cl.Close()
	stdout.Reset()
	stderr.Reset()
	if code := ledgerScreen([]string{clean}, &stdout, &stderr); code != 0 || stdout.Len() != 0 {
		t.Fatalf("a clean ledger: exit %d, %q %q", code, stdout.String(), stderr.String())
	}
	if code := ledgerScreen(nil, &stdout, &stderr); code != 2 {
		t.Fatalf("no file: exit %d", code)
	}
}

// AII LEDGER SCREEN IS REACHED AS THE OPERATOR TYPES IT: through the program's own
// command table, "ledger" then "screen", not by calling the screen's function. A synthetic
// ledger holding a key's shape is reported with exit 1, as the screen itself reports it, and no
// line holds the value; and the bare "aii ledger" names the screen in its usage. Without the
// ledger command's dispatch to the screen, the first case is a usage refusal with exit 2.
func TestAiiLedgerScreenIsReachedThroughTheCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	l, err := ledger.New(path)
	if err != nil {
		t.Fatal(err)
	}
	key := "sk-ant-api03-" + strings.Repeat("Dp6", 10)
	if _, err := l.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e1", "content": "pasted " + key}, kp); err != nil {
		t.Fatal(err)
	}
	l.Close()

	var direct, directErr bytes.Buffer
	wantCode := ledgerScreen([]string{path}, &direct, &directErr)
	var stdout, stderr bytes.Buffer
	code, ok := dispatch([]string{"ledger", "screen", path}, &stdout, &stderr)
	if !ok || code != 1 || wantCode != 1 {
		t.Fatalf("aii ledger screen: handled %v, exit %d (the screen alone: %d); stderr %q", ok, code, wantCode, stderr.String())
	}
	if want := "seq 1  experience.create  an api key in content\n"; stdout.String() != want || direct.String() != want {
		t.Fatalf("aii ledger screen printed %q; the screen alone %q; want %q", stdout.String(), direct.String(), want)
	}
	if stderr.String() != directErr.String() {
		t.Errorf("standard error differs from the screen's own: %q, want %q", stderr.String(), directErr.String())
	}
	if strings.Contains(stdout.String()+stderr.String(), "Dp6Dp6") {
		t.Fatal("the report holds the value")
	}

	stdout.Reset()
	stderr.Reset()
	if code, ok := dispatch([]string{"ledger"}, &stdout, &stderr); !ok || code != 2 || !strings.Contains(stderr.String(), "usage: aii ledger screen FILE...") {
		t.Fatalf("bare aii ledger: handled %v, exit %d, usage %q", ok, code, stderr.String())
	}
}

// THE REPORT IS WHOLE OR SAYS IT IS NOT, AND NAMES ONLY THE LEDGER'S OWN TYPES:
// synthetic files, plain and compressed. A record whose type the ledger does not know (here a
// type that is itself a key's shape) is reported under "an unrecognised type", never its text; a
// line that is not a record, and a last line cut short, are said on standard error, counted, and
// exit 1 even with no match; a file of nothing but such lines does not exit 0.
func TestLedgerScreenSaysWhatItCouldNotScreen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger.jsonl")
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	l, err := ledger.New(path)
	if err != nil {
		t.Fatal(err)
	}
	key := "sk-ant-api03-" + strings.Repeat("Ut4", 10)
	if _, err := l.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e1", "content": "pasted " + key}, kp); err != nil {
		t.Fatal(err)
	}
	l.Close()
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	typeText := "sk-ant-api03-" + strings.Repeat("Ty5", 10)
	unknown := bytes.Replace(good, []byte(`"experience.create"`), []byte(`"`+typeText+`"`), 1)
	if bytes.Equal(unknown, good) {
		t.Fatal("rig: the type was not replaced")
	}
	cut := good[:len(good)/2]
	for _, c := range []struct {
		name    string
		content []byte
		stdout  string
		stderr  []string
		code    int
	}{
		{"an unknown type", unknown, "seq 1  an unrecognised type  an api key in #0\n", []string{"1 matches"}, 1},
		{"a line that is not a record", append([]byte("this is not a record\n"), good...), "seq 1  experience.create  an api key in content\n", []string{"line 1 is not a record", "1 lines were not screened"}, 1},
		{"a last line cut short", append(append([]byte(nil), good...), cut...), "seq 1  experience.create  an api key in content\n", []string{"line 2 is cut short", "1 lines were not screened"}, 1},
		{"nothing but lines not screened", append([]byte("not a record\n"), cut...), "", []string{"0 records", "2 lines were not screened"}, 1},
	} {
		for _, gz := range []bool{false, true} {
			name := filepath.Join(t.TempDir(), "ledger.jsonl")
			content := c.content
			if gz {
				name = filepath.Join(t.TempDir(), "segment-1-1.jsonl.gz")
				var b bytes.Buffer
				w := gzip.NewWriter(&b)
				w.Write(c.content)
				w.Close()
				content = b.Bytes()
			}
			if err := os.WriteFile(name, content, 0o600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			code := ledgerScreen([]string{name}, &stdout, &stderr)
			if code != c.code || stdout.String() != c.stdout {
				t.Errorf("%s (gz %v): exit %d, stdout %q", c.name, gz, code, stdout.String())
			}
			for _, w := range c.stderr {
				if !strings.Contains(stderr.String(), w) {
					t.Errorf("%s (gz %v): stderr lacks %q: %q", c.name, gz, w, stderr.String())
				}
			}
			for _, v := range []string{"Ut4Ut4", "Ty5Ty5"} {
				if strings.Contains(stdout.String()+stderr.String(), v) {
					t.Errorf("%s (gz %v): the report repeats the file's text", c.name, gz)
				}
			}
		}
	}
}
