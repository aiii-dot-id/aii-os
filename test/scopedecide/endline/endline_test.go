package endline

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	run  = "2049:131074"
	pkgA = "./internal/app"
	pkgB = "./internal/tools"
)

func TestAListPassesOnlyWithItsOwnClosingLine(t *testing.T) {
	names := []string{"TestA", "TestB/sub", "TestA"}
	raw, err := Format(run, pkgA, "stay", names)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Parse(raw, run, pkgA, "stay"); err != nil || !slices.Equal(got, names) {
		t.Fatalf("a whole list: %v, %v", got, err)
	}
	empty, err := Format(run, pkgA, "browser", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(empty) != "# end "+run+" "+pkgA+" browser 0 e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\n" {
		t.Fatalf("an empty list is %q", empty)
	}
	if got, err := Parse(empty, run, pkgA, "browser"); err != nil || len(got) != 0 {
		t.Fatalf("an empty list with its line: %v, %v", got, err)
	}
	for _, c := range []struct {
		name string
		raw  string
		want string
	}{
		{"replaced by an empty file", "", "has no closing line"},
		{"without its line", "TestA\nTestB/sub\nTestA\n", "is not its closing line"},
		{"cut short", strings.TrimSuffix(string(raw), "\n"), "cut short"},
		{"cut inside a name", "TestA\nTes", "cut short"},
		{"of another run", strings.Replace(string(raw), run, "2049:9", 1), "names run 2049:9"},
		{"a name lost", strings.Replace(string(raw), "TestB/sub\n", "", 1), "do not match the digest"},
		{"a name added", "TestC\n" + string(raw), "do not match the digest"},
		{"a count that lies", strings.Replace(string(raw), " 3 ", " 2 ", 1), "says 2"},
		{"a count that is not a number", strings.Replace(string(raw), " 3 ", " 03 ", 1), "not a number"},
		{"a line with extra spaces", strings.Replace(string(raw), "# end ", "# end  ", 1), "is not its closing line"},
		{"an older line without package and role", "TestA\n# end " + run + " 1 0000\n", "is not its closing line"},
		{"an empty name above the line", "\n" + string(raw), "do not match the digest"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, err := Parse([]byte(c.raw), run, pkgA, "stay"); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Parse gave %v, %v; want a refusal saying %q", got, err, c.want)
			}
		})
	}
}

func TestAListIsOnlyItsOwnPackagesAndRoles(t *testing.T) {
	empty, err := Format(run, pkgA, "browser", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Parse(empty, run, pkgA, "browser"); err != nil || len(got) != 0 {
		t.Fatalf("A's own empty selection: %v, %v", got, err)
	}
	if got, err := Parse(empty, run, pkgB, "browser"); err == nil || !strings.Contains(err.Error(), "names package "+pkgA+", not "+pkgB) {
		t.Fatalf("A's empty selection read as B's: %v, %v; want a refusal naming both packages", got, err)
	}
	stay, err := Format(run, pkgA, "stay", []string{"TestA"})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Parse(stay, run, pkgA, "browser"); err == nil || !strings.Contains(err.Error(), "names role stay, not browser") {
		t.Fatalf("A's stay list read as its browser list: %v, %v; want a refusal naming both roles", got, err)
	}
}

func TestAListHoldsOnlyNames(t *testing.T) {
	for _, bad := range []string{"", "#comment", "two\nlines", "cr\r"} {
		if _, err := Format(run, pkgA, "stay", []string{bad}); err == nil {
			t.Errorf("Format took %q as a name", bad)
		}
	}
	for _, f := range [][3]string{{"", pkgA, "stay"}, {"a b", pkgA, "stay"}, {run, "", "stay"}, {run, "./a b", "stay"}, {run, pkgA, ""}, {run, pkgA, "two words"},
		{run, "./a\vb", "stay"}, {run, pkgA, "form\ffeed"}, {"2049:\u00a01", pkgA, "stay"}, {run, pkgA, "next\u0085line"}, {run, pkgA, "wide\u3000space"}} {
		if _, err := Format(f[0], f[1], f[2], nil); err == nil {
			t.Errorf("Format took run %q, package %q, role %q", f[0], f[1], f[2])
		}
		if _, err := Parse([]byte("# end x y z 0 00\n"), f[0], f[1], f[2]); err == nil {
			t.Errorf("Parse took run %q, package %q, role %q", f[0], f[1], f[2])
		}
	}
}

func TestFormatWritesOnlyWhatParseReads(t *testing.T) {
	for _, f := range [][3]string{{run, pkgA, "stay"}, {run, "-", "logs"}, {"1:2", "./a/b_c-d.e", "shard-12.tests"}, {run, "./ünïcode", "rôle"}} {
		raw, err := Format(f[0], f[1], f[2], []string{"TestA", "TestA with a space"})
		if err != nil {
			t.Fatalf("Format %q: %v", f, err)
		}
		if got, err := Parse(raw, f[0], f[1], f[2]); err != nil || len(got) != 2 {
			t.Fatalf("Parse of what Format wrote for %q: %v, %v", f, got, err)
		}
	}
}

func TestWriteFileAndReadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "1.tests")
	if _, err := WriteFile(p, run, "-", "shard-1.tests", []string{"TestX"}); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadFile(p, run, "-", "shard-1.tests"); err != nil || !slices.Equal(got, []string{"TestX"}) {
		t.Fatalf("read back: %v, %v", got, err)
	}
	if _, err := WriteFile(p, run, "-", "shard-1.tests", nil); err == nil {
		t.Fatal("WriteFile wrote over a list that exists")
	}
	if _, err := ReadFile(filepath.Join(dir, "gone"), run, "-", "shard-1.tests"); err == nil {
		t.Fatal("ReadFile read a list that is gone")
	}
	if err := os.WriteFile(filepath.Join(dir, "empty"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(filepath.Join(dir, "empty"), run, "-", "shard-1.tests"); err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "empty")) {
		t.Fatalf("ReadFile of an empty file: %v", err)
	}
}
