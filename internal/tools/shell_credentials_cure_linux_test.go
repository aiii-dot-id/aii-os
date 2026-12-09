//go:build linux && !android

package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func TestOnLinuxStoppingAGrantIsACureOnlyWhereTheGrantShowsTheLinksFolderWritable(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := shellWallTemp
	shellWallTemp = []string{filepath.Join(root, "tmp")}
	t.Cleanup(func() { shellWallTemp = host })
	at := func(names ...string) string { return filepath.Join(append([]string{root}, names...)...) }
	dir := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}

	linked := func(in string) (store, target string) {
		t.Helper()
		target = dir(filepath.Join(in, "vault", "gcloud-real"))
		dir(filepath.Join(in, ".config"))
		store = filepath.Join(in, ".config", "gcloud")
		if err := os.Symlink(target, store); err != nil {
			t.Fatal(err)
		}
		return store, target
	}
	dir(at("tmp"))
	type layout struct {
		id, home, store, want string
		roots                 []string
		kept                  []*firewall.Rule
		binds                 int
		at                    string
	}
	var cases []layout
	{
		g := dir(at("one", "g"))
		store, target := linked(g)
		cases = append(cases, layout{id: "1 the grant is the effective layer", home: dir(at("one", "home")), store: store, roots: []string{g},
			want: linkRefusalGrantWant(store, target, g), binds: 1, at: g})
	}
	{
		k := dir(at("two", "kept"))
		g := dir(filepath.Join(k, "open"))
		store, target := linked(g)
		cases = append(cases, layout{id: "2 a later layer at the same path is the effective layer", home: dir(at("two", "home")), store: store, roots: []string{g},
			kept: []*firewall.Rule{{ID: "sub.n22r8", Kind: firewall.KindSubstrate, Path: k, Reason: "kept", Enforced: true, Except: []string{g}}},
			want: linkRefusalWant(store, target), binds: 2, at: g})
	}
	{
		h := dir(at("three", "home"))
		store, target := linked(h)
		cases = append(cases, layout{id: "3 the home is the effective layer", home: h, store: store, want: linkRefusalWant(store, target), binds: 1, at: h})
	}
	{
		h := dir(at("four", "home"))
		g := dir(filepath.Join(h, "sub"))
		store, target := linked(g)
		cases = append(cases, layout{id: "4 the grant is the effective layer, inside the home", home: h, store: store, roots: []string{g},
			want: linkRefusalWant(store, target), binds: 1, at: g})
	}
	{
		h := dir(at("five", "home"))
		store, target := linked(h)
		cases = append(cases, layout{id: "5 the grant is the home", home: h, store: store, roots: []string{h}, want: linkRefusalWant(store, target), binds: -1, at: h})
	}
	{
		g := dir(at("six", "g"))
		target := dir(filepath.Join(g, "dot", "config"))
		dir(filepath.Join(target, "gcloud"))
		link := filepath.Join(g, ".config")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		store := filepath.Join(link, "gcloud")
		cases = append(cases, layout{id: "6 the second form, the grant is the effective layer", home: dir(at("six", "home")), store: store, roots: []string{g},
			want: linkAboveGrantWant(link, store, target, filepath.Join(target, "gcloud"), g), binds: 1, at: g})
	}
	for _, c := range cases {
		final, there, links, err := walkStorePath(c.store)
		if err != nil || !there || len(links) != 1 {
			t.Errorf("FIXTURE %s: the walk of the store's name: final=%q there=%t links=%d err=%v", c.id, final, there, len(links), err)
			continue
		}
		plan := planLayers(c.home, shellWall{boundary: true, roots: c.roots, kept: c.kept}, []string{c.store, final}, links)
		binds := 0
		for _, l := range plan.layers {
			if l.Path == c.at && l.Source != "" && l.Write {
				binds++
			}
		}
		said := "(no refusal)"
		if plan.link != nil {
			said = plan.link.Error()
		}
		cure := "one cure"
		switch {
		case strings.Contains(said, linkCureWithdrawn):
			cure = "the withdrawn cure"
		case strings.Contains(said, "or stop granting the shell the folder"):
			cure = "stop granting"
		}
		t.Logf("N22_ROW WHICH %s: writable_binds_at_%s=%d held=%d cure=%s said=%q", c.id, strings.ReplaceAll(c.at, root, "$R"), binds, len(plan.held), cure, strings.ReplaceAll(said, root, "$R"))
		if c.binds >= 0 && binds != c.binds {
			t.Errorf("FIXTURE %s: the plan lays %d writable binds at %s, want %d: the layout is not the one this row is about", c.id, binds, c.at, c.binds)
		}
		if said != c.want {
			t.Errorf("N22 WHICH %s: the refusal is\n got: %q\nwant: %q", c.id, strings.ReplaceAll(said, root, "$R"), strings.ReplaceAll(c.want, root, "$R"))
		}
	}
}
