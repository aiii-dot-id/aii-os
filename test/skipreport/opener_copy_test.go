package main

import (
	"bytes"
	"fmt"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var openerDir = filepath.Join("..", "scopedecide", "opener")

func openerSources(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(openerDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if n := e.Name(); !e.IsDir() && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		t.Fatal("the opener has no source files: the copies cannot be checked")
	}
	return names
}

func constraintOf(src []byte) (string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "source.go", src, parser.PackageClauseOnly|parser.ParseComments)
	if err != nil {
		return "", fmt.Errorf("the source cannot be parsed: %v", err)
	}
	lines := strings.Split(string(src[:fset.Position(f.Package).Offset]), "\n")
	lines = lines[:len(lines)-1]
	var found []string
	for i, line := range lines {
		l := strings.TrimSpace(line)
		switch {
		case l == "":
		case constraint.IsGoBuild(l):
			if i+1 >= len(lines) || strings.TrimSpace(lines[i+1]) != "" {
				return "", fmt.Errorf("its header's %q is not followed by a blank line", l)
			}
			found = append(found, l)
		case constraint.IsPlusBuild(l):
			return "", fmt.Errorf("its header holds a // +build line, %q", l)
		case strings.HasPrefix(l, "//"):
		default:
			return "", fmt.Errorf("its header holds %q, which is not a line comment", l)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		expr, err := constraint.Parse(found[0])
		if err != nil {
			return "", fmt.Errorf("its header's %q cannot be read: %v", found[0], err)
		}
		return expr.String(), nil
	default:
		return "", fmt.Errorf("its header holds %d //go:build lines", len(found))
	}
}

func copyOf(src []byte) ([]byte, bool, error) {
	expr, err := constraintOf(src)
	if err != nil {
		return nil, false, err
	}
	if expr == "!unix" {
		return nil, false, nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "source.go", src, parser.PackageClauseOnly)
	if err != nil {
		return nil, false, fmt.Errorf("the source cannot be parsed: %v", err)
	}
	if f.Name.Name != "opener" {
		return nil, false, fmt.Errorf("the source is of package %s, not opener", f.Name.Name)
	}
	from, to := fset.Position(f.Package).Offset, fset.Position(f.Name.End()).Offset
	want := slices.Concat(src[:from], []byte("package main"), src[to:])
	switch expr {
	case "unix":
	case "":
		want = slices.Concat([]byte("//go:build unix\n\n"), want)
	default:
		return nil, false, fmt.Errorf("the source's constraint, %s, is neither unix nor !unix", expr)
	}
	return want, true, nil
}

func sameAsCopy(src, cp []byte) error {
	want, copied, err := copyOf(src)
	if err != nil {
		return err
	}
	if !copied {
		return fmt.Errorf("the source is built only off unix, and has no copy here")
	}
	if bytes.Equal(want, cp) {
		return nil
	}
	at := 0
	for at < len(want) && at < len(cp) && want[at] == cp[at] {
		at++
	}
	return fmt.Errorf("the copy differs from its source but for the package clause and its constraint at byte %d (the copy %d bytes, its source made the copy %d)", at, len(cp), len(want))
}

func TestTheOpenerCopiesAreTheOpenersFiles(t *testing.T) {
	sources := openerSources(t)
	var copied []string
	for _, name := range sources {
		src, err := os.ReadFile(filepath.Join(openerDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := copyOf(src); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		} else if !ok {
			if _, err := os.Lstat(name); !os.IsNotExist(err) {
				t.Errorf("%s is built only off unix, where this program reads without the opener, and has a copy here (%v)", name, err)
			}
			continue
		}
		copied = append(copied, name)
		cp, err := os.ReadFile(name)
		if err != nil {
			t.Errorf("%s has no copy here: %v", name, err)
			continue
		}
		if err := sameAsCopy(src, cp); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if n := e.Name(); strings.HasPrefix(n, "opener") && strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") && !slices.Contains(copied, n) && !slices.Contains(sources, n) {
			t.Errorf("%s here is a copy of no file of the opener", n)
		}
	}
}

func TestAChangedByteInACopyIsRefused(t *testing.T) {
	dir := t.TempDir()
	plantedOn := 0
	for _, name := range openerSources(t) {
		src, err := os.ReadFile(filepath.Join(openerDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := copyOf(src); err != nil || !ok {
			continue
		}
		cp, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		planted := filepath.Join(dir, name)
		check := func(b []byte) error {
			if err := os.WriteFile(planted, b, 0o600); err != nil {
				t.Fatal(err)
			}
			read, err := os.ReadFile(planted)
			if err != nil {
				t.Fatal(err)
			}
			return sameAsCopy(src, read)
		}
		if err := check(cp); err != nil {
			t.Fatalf("%s copied unchanged was refused: %v", name, err)
		}
		plantedOn++
		clause := bytes.Index(cp, []byte("package main")) + len("package ")
		for _, at := range []int{0, clause, len(cp) / 2, len(cp) - 1} {
			b := slices.Clone(cp)
			b[at] ^= 0x01
			if err := check(b); err == nil {
				t.Errorf("%s with byte %d changed was not refused", name, at)
			}
		}
		if err := check(append(slices.Clone(cp), '\n')); err == nil {
			t.Errorf("%s with one byte added was not refused", name)
		}
		if err := check(cp[:len(cp)-1]); err == nil {
			t.Errorf("%s with its last byte cut was not refused", name)
		}
	}

	if plantedOn == 0 {
		t.Fatal("no copy of the opener was planted on: every source was refused or has no copy, so nothing was asked")
	}
}

func TestACopysConstraintIsReadFromTheFileHeader(t *testing.T) {
	const copyright = "// Copyright 2026 the authors of this synthetic file.\n\n"
	const body = "package opener\n\nfunc f() {}\n"
	const bodyMain = "package main\n\nfunc f() {}\n"
	for _, c := range []struct {
		name, src, want string
		copied, refused bool
	}{
		{"a copyright header before //go:build unix", copyright + "//go:build unix\n\n" + body, copyright + "//go:build unix\n\n" + bodyMain, true, false},
		{"a copyright header before //go:build !unix", copyright + "//go:build !unix\n\n" + body, "", false, false},
		{"a copyright header before an unsupported constraint", copyright + "//go:build linux\n\n" + body, "", false, true},
		{"an untagged file", body, "//go:build unix\n\n" + bodyMain, true, false},
		{"an untagged file whose leading comment holds no directive", "// Package opener is synthetic here.\n" + body, "//go:build unix\n\n// Package opener is synthetic here.\n" + bodyMain, true, false},
		{"a directive with no blank line after it", "//go:build unix\n" + body, "", false, true},
		{"a // +build line", "// +build unix\n\n" + body, "", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, copied, err := copyOf([]byte(c.src))
			if c.refused {
				if err == nil {
					t.Fatalf("copyOf of %q: %q, copied %v, want it refused", c.src, got, copied)
				}
				return
			}
			if err != nil || copied != c.copied || string(got) != c.want {
				t.Fatalf("copyOf of %q: %q, copied %v (%v), want %q, copied %v", c.src, got, copied, err, c.want, c.copied)
			}
		})
	}
}
