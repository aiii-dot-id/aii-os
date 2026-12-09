package main

import (
	"flag"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
)

const threshold = 200
const budgetFile = "test/fnsize/baseline.tsv"

type table map[string]int

func receiver(expr ast.Expr) string {
	switch v := expr.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.StarExpr:
		return receiver(v.X)
	case *ast.IndexExpr:
		return receiver(v.X)
	case *ast.IndexListExpr:
		return receiver(v.X)
	case *ast.ParenExpr:
		return receiver(v.X)
	}
	return ""
}

const osNames = " aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos "
const archNames = " 386 amd64 amd64p32 arm armbe arm64 arm64be loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm "

func buildScope(name string, file *ast.File) (string, error) {
	d := decisions{nodes: map[string]decision{}, pairs: map[pair]string{}}
	scope := "1"
	haveModern := false
	var legacy []string
	add := func(e constraint.Expr) { scope = d.join(true, scope, d.expr(e, false)) }
	for _, group := range file.Comments {
		if group.Pos() >= file.Package {
			break
		}
		for _, line := range group.List {
			if constraint.IsGoBuild(line.Text) {
				e, err := constraint.Parse(line.Text)
				if err != nil {
					return "", err
				}
				add(e)
				haveModern = true
			} else if constraint.IsPlusBuild(line.Text) {
				legacy = append(legacy, line.Text)
			}
		}
	}
	if !haveModern {
		for _, line := range legacy {
			e, err := constraint.Parse(line)
			if err != nil {
				return "", err
			}
			add(e)
		}
	}

	parts := strings.Split(strings.TrimSuffix(path.Base(name), ".go"), "_")[1:]
	if n := len(parts); n > 0 && strings.Contains(archNames, " "+parts[n-1]+" ") {
		add(&constraint.TagExpr{Tag: parts[n-1]})
		parts = parts[:n-1]
	}
	if n := len(parts); n > 0 && strings.Contains(osNames, " "+parts[n-1]+" ") {
		add(&constraint.TagExpr{Tag: parts[n-1]})
	}
	if scope == "1" {
		return "", nil
	}
	if scope == "0" {
		return "false constraint", nil
	}
	return strings.TrimPrefix(scope, "+"), nil
}

type inventory struct {
	spans     table
	loneInits map[string]string
}

func measure(src fs.FS) (inventory, error) {
	spans := table{}
	seen := map[string]bool{}
	type initializer struct {
		place string
		size  int
	}
	initializers := map[string][]initializer{}
	err := fs.WalkDir(src, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "vendor", "third_party":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		data, err := fs.ReadFile(src, name)
		if err != nil {
			return err
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, data, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if ast.IsGenerated(file) {
			return nil
		}
		scope, err := buildScope(name, file)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		initNumber := 0
		for _, decl := range file.Decls {
			f, ok := decl.(*ast.FuncDecl)
			if !ok || f.Body == nil {
				continue
			}
			id := path.Dir(name) + ":" + file.Name.Name + "."
			if f.Recv != nil {
				id += "(" + receiver(f.Recv.List[0].Type) + ")."
			}
			id += f.Name.Name
			if scope != "" {
				id += " [" + scope + "]"
			}
			size := set.PositionFor(f.End(), false).Line - set.PositionFor(f.Pos(), false).Line + 1

			if f.Recv == nil && f.Name.Name == "init" {
				initNumber++
				initializers[id] = append(initializers[id], initializer{fmt.Sprintf("%s#%d", path.Base(name), initNumber), size})
				continue
			}
			if seen[id] && (size >= threshold || spans[id] >= threshold) {
				return fmt.Errorf("%s: ambiguous long declaration %s; give its body a named helper", name, id)
			}
			seen[id] = true
			if size >= threshold {
				spans[id] = size
			}
		}
		return nil
	})
	lone := map[string]string{}
	for id, group := range initializers {
		if len(group) == 1 {
			lone[id] = id + " " + group[0].place
		}
		for _, init := range group {
			if init.size < threshold {
				continue
			}
			key := id
			if len(group) > 1 {
				key += " " + init.place
			}
			spans[key] = init.size
		}
	}
	return inventory{spans: spans, loneInits: lone}, err
}

func (m inventory) comparableTo(other inventory) table {
	out := maps.Clone(m.spans)
	for id, place := range m.loneInits {
		if _, bothSingle := other.loneInits[id]; !bothSingle && out[id] != 0 {
			out[place] = out[id]
			delete(out, id)
		}
	}
	return out
}

func format(t table) string {
	var b strings.Builder
	for _, id := range slices.Sorted(maps.Keys(t)) {
		fmt.Fprintf(&b, "%d\t%s\n", t[id], id)
	}
	return b.String()
}

func parse(data []byte) (table, error) {
	t := table{}
	for line := range strings.Lines(string(data)) {
		n, id, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		v, err := strconv.Atoi(n)
		if !ok || err != nil || v < threshold || id == "" || t[id] != 0 {
			return nil, fmt.Errorf("invalid budget row %q", line)
		}
		t[id] = v
	}
	if format(t) != string(data) {
		return nil, fmt.Errorf("budget table is not in canonical order or format")
	}
	return t, nil
}

func compare(base, tip table) error {
	for _, id := range slices.Sorted(maps.Keys(tip)) {
		switch {
		case base[id] == 0:
			return fmt.Errorf("%s: new long function (%d lines)", id, tip[id])
		case tip[id] > base[id]:
			return fmt.Errorf("%s: grew from %d to %d lines", id, base[id], tip[id])
		}
	}
	return nil
}

func exact(budget, actual table) error {
	if err := compare(budget, actual); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(budget)) {
		if budget[id] != actual[id] {
			return fmt.Errorf("%s: stale allowance %d; lower or remove its entry", id, budget[id])
		}
	}
	return nil
}

func git(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %v: %w", args, err)
	}
	return out, nil
}

func series(root, baseRef, tipTree string) error {
	base, err := git(root, "rev-parse", "--verify", "--end-of-options", baseRef+"^{commit}")
	if err != nil {
		return err
	}
	ref := strings.TrimSpace(string(base))
	if _, err := git(root, "merge-base", "--is-ancestor", ref, "HEAD"); err != nil {
		return err
	}
	src, err := fromTree(root, tipTree)
	if err != nil {
		return err
	}
	budget, err := check(src)
	if err != nil {
		return err
	}
	entry, err := git(root, "ls-tree", ref, "--", budgetFile)
	if err != nil {
		return err
	}
	if len(entry) == 0 {
		history, err := git(root, "log", "-1", "--format=%H", ref, "--", budgetFile)
		if err != nil {
			return err
		}
		if len(history) != 0 {
			return fmt.Errorf("baseline was removed before %s", ref)
		}
		fmt.Printf("initial baseline for %s (no prior table)\n", ref)
		return nil
	}
	baseSrc, err := fromTree(root, ref)
	if err != nil {
		return err
	}
	prior, err := check(baseSrc)
	if err != nil {
		return fmt.Errorf("base %s: %w", ref, err)
	}
	if err := compare(prior.comparableTo(budget), budget.comparableTo(prior)); err != nil {
		return fmt.Errorf("series from %s: %w", ref, err)
	}
	fmt.Printf("series from %s: %d prior and %d current entries\n", ref, len(prior.spans), len(budget.spans))
	return nil
}

func check(src fs.FS) (inventory, error) {
	actual, err := measure(src)
	if err != nil {
		return inventory{}, err
	}
	raw, err := fs.ReadFile(src, budgetFile)
	if err != nil {
		return inventory{}, err
	}
	budget, err := parse(raw)
	if err != nil {
		return inventory{}, err
	}
	return actual, exact(budget, actual.spans)
}

func run() error {
	printOnly := flag.Bool("print", false, "print current function sizes from the working tree")
	base := flag.String("base", "", "series base commit or reference")
	tip := flag.String("tree", "", "source tree identified by the gate")
	flag.Parse()
	if flag.NArg() != 0 || (*base == "") != (*tip == "") || (*printOnly && *base != "") {
		return fmt.Errorf("expected -print, -base REF -tree TREE, or no options")
	}
	if *base != "" {
		return series(".", *base, *tip)
	}
	src, err := fromWorktree(".")
	if err != nil {
		return err
	}
	if *printOnly {
		t, err := measure(src)
		if err == nil {
			fmt.Print(format(t.spans))
		}
		return err
	}
	budget, err := check(src)
	if err != nil {
		return err
	}
	fmt.Printf("%d functions of %d lines or more match their source spans\n", len(budget.spans), threshold)
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
