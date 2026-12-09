package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/updates"
)

func goBinary(t *testing.T) string {
	t.Helper()
	if bin := os.Getenv("AII_GO"); bin != "" {
		return bin
	}
	bin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("the go tool is needed to list the shipped programs' modules: %v", err)
	}
	return bin
}

func repoFile(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{"..", ".."}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// WHAT SHIPS IS GENERATED FROM THE SHIPPED PROGRAMS' MODULE GRAPH, AND THE
// GRAPH OF TODAY CAN BE GENERATED. A release carried the product's own
// licence and none of the licences of what its programs are built from,
// though each of those asks that its text travel with a binary. The file
// is made at packaging time and never committed, so this is the gate's
// one look at it: every module the go tool reports for a shipped command
// on any supported target has its terms in the output, and the Go
// distribution's own are there. A dependency whose terms cannot be found
// fails here, before a release is being cut.
func TestTheThirdPartyLicencesGenerateForEveryShippedProgram(t *testing.T) {
	repo := filepath.Join("..", "..")
	mods, err := thirdPartyModules(goBinary(t), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(mods) < 10 {
		t.Fatalf("only %d third-party modules were found for the shipped programs: %+v", len(mods), mods)
	}
	out, err := generateThirdPartyLicenses(goBinary(t), repo)
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	for _, m := range mods {
		if !strings.Contains(text, licensesRule+m.Path+" "+m.Version+"\n") {
			t.Errorf("%s %s is built into a shipped program and has no section", m.Path, m.Version)
		}
	}
	for _, said := range []string{"THIRD-PARTY SOFTWARE IN AII OS", "The Go programming language: runtime and standard library", "golang.org/x/crypto ", "modernc.org/sqlite ", "github.com/tetratelabs/wazero ",
		licensesRule + "models.dev: the model capability rows of config/providers.json\nthird_party/models.dev/LICENSE\n" + licensesRule + "MIT License\n\nCopyright (c) 2025 models.dev\n"} {
		if !strings.Contains(text, said) {
			t.Errorf("the generated file does not name %q", said)
		}
	}
	// EVERY TARGET'S OWN GRAPH IS IN IT: a module only one platform's
	// programs are built from is listed for that platform's sake.
	listed := map[string]bool{}
	for _, m := range mods {
		listed[m.Path] = true
	}
	for _, target := range updates.SupportedTargets() {
		own, err := modulesForTarget(goBinary(t), repo, target.Platform, target.Arch)
		if err != nil || len(own) == 0 {
			t.Fatalf("%s/%s: %d modules, %v", target.Platform, target.Arch, len(own), err)
		}
		for _, m := range own {
			if !listed[m.Path] {
				t.Errorf("%s is built into a program shipped for %s/%s and is not listed", m.Path, target.Platform, target.Arch)
			}
		}
	}
	if !strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\n\n") || strings.Contains(text, "\r") {
		t.Error("the generated file does not end with one newline, or carries a carriage return")
	}
	// The same graph gives the same bytes: nothing of the hour or the
	// host is in the file.
	again, err := generateThirdPartyLicenses(goBinary(t), repo)
	if err != nil || !bytes.Equal(out, again) {
		t.Fatalf("two generations from one checkout differ (%v)", err)
	}
	// It is not a file of this tree.
	if _, err := os.Stat(filepath.Join(repo, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(repoFile(t, ".gitignore"), "\n/"+ThirdPartyLicensesFile+"\n") {
		t.Errorf("%s is generated at packaging time and .gitignore does not keep it out of the tree", ThirdPartyLicensesFile)
	}
}

// EVERY SUPPORTED TARGET HAS ITS PROGRAMS NAMED, so a target added to the
// release contract cannot ship programs whose modules nobody listed. And
// they are these: the list is derived from what a release installs
// (updates.ShippedPrograms) and the installer that carries it, and a
// program dropped from either is dropped from the licences too, so the
// sets are written out here once more, to be changed on purpose.
func TestEverySupportedTargetNamesItsShippedCommands(t *testing.T) {
	want := map[string][]string{
		"linux":   {"./cmd/aii", "./cmd/aii-app", "./cmd/aii-vulkan-probe"},
		"macos":   {"./cmd/aii", "./cmd/aii-app"},
		"windows": {"./cmd/aii", "./cmd/aii-app", "./cmd/aii-setup"},
	}
	for _, target := range updates.SupportedTargets() {
		got := shippedCommands(target.Platform)
		if len(got) == 0 {
			t.Errorf("no shipped commands are named for %s", target.Platform)
		}
		if !slices.Equal(got, want[target.Platform]) {
			t.Errorf("%s ships %q, want %q", target.Platform, got, want[target.Platform])
		}
		for _, command := range got {
			if fi, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(command))); err != nil || !fi.IsDir() {
				t.Errorf("%s ships %s, which is not a command of this tree (%v)", target.Platform, command, err)
			}
		}
	}
}

func TestAModuleWithNoLicenceFileStopsTheGeneration(t *testing.T) {
	with, without := t.TempDir(), t.TempDir()
	for name, body := range map[string]string{
		"LICENSE":      "Permission is hereby granted.\r\nSecond line.\r\n",
		"NOTICE":       "This product includes software by Example.\n",
		"COPYING.txt":  "copying terms\n",
		"readme.md":    "not terms",
		"license_test": "also carried: its name says licence",
	} {
		if err := os.WriteFile(filepath.Join(with, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(with, "LICENSES"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := renderThirdPartyLicenses([]byte("go terms\n"), []thirdPartyModule{{Path: "example.com/with", Version: "v1.2.3", Dir: with}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, said := range []string{
		"example.com/with v1.2.3\nLICENSE\n", "example.com/with v1.2.3\nNOTICE\n", "example.com/with v1.2.3\nCOPYING.txt\n",
		"Permission is hereby granted.\nSecond line.\n", "This product includes software by Example.", "go terms",
	} {
		if !bytes.Contains(out, []byte(said)) {
			t.Errorf("the rendering lacks %q:\n%s", said, out)
		}
	}
	if bytes.Contains(out, []byte("not terms")) || bytes.Contains(out, []byte("\r")) {
		t.Errorf("the rendering carries a file that states no terms, or a carriage return:\n%q", out)
	}
	if _, err := renderThirdPartyLicenses([]byte("go terms\n"), []thirdPartyModule{{Path: "example.com/without", Version: "v0.1.0", Dir: without}}, nil); err == nil || !strings.Contains(err.Error(), "example.com/without v0.1.0 has no licence file") {
		t.Fatalf("a module with no licence file did not stop the generation: %v", err)
	}
	if _, err := renderThirdPartyLicenses(nil, nil, nil); err == nil {
		t.Fatal("a missing licence of the Go distribution did not stop the generation")
	}
}

// EVERY ARCHIVE AND INSTALLER CARRIES THE FILE. Each line here is the
// one place a script puts it; a script that loses its line ships a
// program without the licences of what it is built from.
func TestEveryArchiveAndInstallerCarriesTheThirdPartyLicences(t *testing.T) {
	for _, c := range []struct {
		what string
		file []string
		line string
	}{
		{"the Linux update archives' generation", []string{"packaging", "archives.sh"}, "if [ \"$platform\" = linux ]; then\n  . packaging/third-party-licenses.sh\n  third_party_licenses \"$GO\"\nfi"},
		{"the Linux update archives' staging copy", []string{"packaging", "archives.sh"}, `cp THIRD_PARTY_LICENSES "$stage/THIRD_PARTY_LICENSES"`},
		{"the Linux update archives' file list", []string{"packaging", "archives.sh"}, `"$TOOL" archive-files -platform linux | tar -czf "$out/$asset" -C "$stage" -T -`},
		{"the Windows update archive, from what the installer writes", []string{"packaging", "archives.sh"}, `(cd "$staged" && "$TOOL" archive-files -platform windows | zip -q "$out/$asset" -@)`},
		{"what the Windows installer's build stages for it", []string{"packaging", "windows", "build-setup.sh"}, `cp "$payload/aii.exe" "$payload/AII OS.exe" "$payload/LICENSE" "$payload/THIRD_PARTY_LICENSES" "$staged/"`},
		{"the macOS update archive, from the bundle's programs", []string{"packaging", "archives.sh"}, `"$TOOL" archive-files -platform macos | COPYFILE_DISABLE=1 tar -czf "$out/$asset" -C "$staged" -T -`},
		{"what the macOS bundle's build stages for it", []string{"packaging", "macos", "build-dmg.sh"}, `cp LICENSE THIRD_PARTY_LICENSES "$bare/"`},
		{"every archive read back before a candidate is signed", []string{"packaging", "release.sh"}, `out=$("$TOOL" complete -dir "$CAND" -version "$VERSION" $unsigned 2>&1) || die`},
		{"the Ubuntu package's generation", []string{"packaging", "deb", "build-deb.sh"}, ". packaging/third-party-licenses.sh\nthird_party_licenses \"$GO\"\ncp THIRD_PARTY_LICENSES \"$stage/usr/share/doc/aii-os/THIRD_PARTY_LICENSES\""},
		{"the Ubuntu package's copyright file", []string{"packaging", "deb", "copyright"}, `/usr/share/doc/aii-os/THIRD_PARTY_LICENSES`},
		{"the macOS bundle", []string{"packaging", "macos", "build-dmg.sh"}, ". packaging/third-party-licenses.sh\nthird_party_licenses \"$GO\"\ncp THIRD_PARTY_LICENSES \"$app/Contents/Resources/THIRD_PARTY_LICENSES\""},
		{"the hand-off to the macOS builder", []string{"packaging", "build-all.sh"}, "    third_party_licenses \"$GO\"\n    tar -cz --exclude=.git packaging VERSION LICENSE THIRD_PARTY_LICENSES internal/pluginworker/testdata/echo.wasm"},
		{"the Windows installer's payload", []string{"packaging", "windows", "build-setup.sh"}, ". packaging/third-party-licenses.sh\nthird_party_licenses \"$GO\"\ncp THIRD_PARTY_LICENSES \"$payload/THIRD_PARTY_LICENSES\""},
		{"what the Windows installer writes", []string{"cmd", "aii-setup", "main_windows.go"}, `name == "LICENSE" || name == "THIRD_PARTY_LICENSES"`},
		{"the payload copy kept out of the tree", []string{".gitignore"}, "cmd/aii-setup/payload/THIRD_PARTY_LICENSES\n"},
		{"the shared step always generating where the source is", []string{"packaging", "third-party-licenses.sh"}, `"$1" run "$AII_BUILDVCS" ./cmd/aii-release licenses -go "$1" -o THIRD_PARTY_LICENSES || {`},
		{"the shared step refusing to go on without the file", []string{"packaging", "third-party-licenses.sh"}, `[ -s THIRD_PARTY_LICENSES ] || {`},
	} {
		if !strings.Contains(repoFile(t, c.file...), c.line) {
			t.Errorf("%s: %s lost %q", c.what, filepath.Join(c.file...), c.line)
		}
	}
	// The file list the archive lines above ask for holds both texts, for
	// every platform a release is made for (and aii-release complete
	// refuses a built archive without them).
	for _, target := range updates.SupportedTargets() {
		for _, doc := range []string{"LICENSE", ThirdPartyLicensesFile} {
			if !slices.Contains(updates.ArchiveFiles(target.Platform), doc) {
				t.Errorf("the %s update archive does not carry %s", target.Platform, doc)
			}
		}
	}
}

// DATA THE PROGRAMS CARRY CARRIES ITS LICENCE. The model capability rows of
// config/providers.json are generated from models.dev, whose MIT licence
// asks its notice to go with them: the tree's copy of that licence is in
// every THIRD_PARTY_LICENSES, after the modules', and a copy that is
// missing or empty stops the generation, as a module's missing licence
// does.
func TestTheDataTheProgramsCarryCarriesItsLicence(t *testing.T) {
	out, err := renderThirdPartyLicenses([]byte("go terms\n"), nil, []licensedData{{Title: "data: rows", File: "third_party/d/LICENSE", Text: []byte("data terms\n")}})
	if err != nil || !bytes.HasSuffix(out, []byte(licensesRule+"data: rows\nthird_party/d/LICENSE\n"+licensesRule+"data terms\n")) {
		t.Fatalf("the data's licence is not the file's last section: %v\n%s", err, out)
	}
	if _, err := renderThirdPartyLicenses([]byte("go terms\n"), nil, []licensedData{{Title: "data: rows", File: "third_party/d/LICENSE"}}); err == nil || !strings.Contains(err.Error(), "data: rows: its licence third_party/d/LICENSE is empty or was not found") {
		t.Fatalf("data with no licence did not stop the generation: %v", err)
	}
	if !slices.ContainsFunc(shippedData, func(d struct{ title, file string }) bool { return d.file == "third_party/models.dev/LICENSE" }) {
		t.Fatal("models.dev's licence is not among the shipped data's")
	}
	if text := repoFile(t, "third_party", "models.dev", "LICENSE"); !strings.HasPrefix(text, "MIT License\n\nCopyright (c) 2025 models.dev\n") {
		t.Fatalf("the tree's copy of models.dev's licence: %q", text)
	}
	// Copy notes' shapes of a secret follow gitleaks' default rules, in part.
	if !slices.ContainsFunc(shippedData, func(d struct{ title, file string }) bool { return d.file == "third_party/gitleaks/LICENSE" }) {
		t.Fatal("gitleaks' licence is not among the shipped data's")
	}
	if text := repoFile(t, "third_party", "gitleaks", "LICENSE"); !strings.HasPrefix(text, "MIT License\n\nCopyright (c) 2019 Zachary Rice\n") {
		t.Fatalf("the tree's copy of gitleaks' licence: %q", text)
	}
}

// A FACE THE PAGE CARRIES CARRIES ITS LICENCE. Every font file the
// dashboard embeds belongs to a family whose SIL Open Font License, with
// the family's copyright notice, is among the shipped data's licences, so
// a face added without one stops here rather than shipping without it.
func TestEveryFaceThePageCarriesCarriesItsLicence(t *testing.T) {
	faces, err := filepath.Glob(filepath.Join("..", "..", "internal", "dashboard", "static", "fonts", "*.woff2"))
	if err != nil || len(faces) == 0 {
		t.Fatalf("no faces found under internal/dashboard/static/fonts: %v", err)
	}
	for _, face := range faces {
		name := filepath.Base(face)
		i := slices.IndexFunc(shippedData, func(d struct{ title, file string }) bool {
			family := strings.TrimSuffix(strings.TrimPrefix(d.file, "third_party/"), "/OFL.txt")
			return strings.HasSuffix(d.file, "/OFL.txt") && strings.HasPrefix(name, family+"-")
		})
		if i < 0 {
			t.Errorf("%s: no licence of its family is among the shipped data's", name)
			continue
		}
		text := repoFile(t, strings.Split(shippedData[i].file, "/")...)
		if !strings.HasPrefix(text, "Copyright ") || !strings.Contains(text, "SIL OPEN FONT LICENSE Version 1.1 - 26 February 2007") {
			t.Errorf("%s: the tree's copy of its licence is not its notice and the SIL Open Font License 1.1: %.80q", shippedData[i].file, text)
		}
	}
}

type listedGoPackage struct {
	Dir        string
	GoFiles    []string
	CgoFiles   []string
	CFiles     []string
	CXXFiles   []string
	MFiles     []string
	HFiles     []string
	SFiles     []string
	SysoFiles  []string
	EmbedFiles []string
	Module     *struct {
		Dir string
	}
}

func resolveCanonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved, nil
	}
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
	}
}

func isWithinDir(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func copyOneSourceEntry(srcPath, dstPath string) error {
	fi, err := os.Lstat(srcPath)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		target, err := os.Readlink(srcPath)
		if err != nil {
			return err
		}
		return os.Symlink(target, dstPath)
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	return os.WriteFile(dstPath, data, 0o644)
}

// stageShippedGoSources stages only the Go source, embedded, and module files
// required by shippedCommands(platform) for goarch, derived directly from
// `go list -buildvcs=false -deps -json`. It works identically on Git checkouts
// and Git-free source archives, captures every imported repo package (including
// top-level packages such as config and local go.mod replacements such as
// third_party/pion-ice), never copies .git or non-source files inside walked
// roots, and never descends into a checkout-local destination directory.
func stageShippedGoSources(t *testing.T, goBin, src, dst, platform, goarch string) {
	t.Helper()
	absSrc, err := resolveCanonicalPath(src)
	if err != nil {
		t.Fatalf("resolve source %s: %v", src, err)
	}
	absDst, err := resolveCanonicalPath(dst)
	if err != nil {
		t.Fatalf("resolve destination %s: %v", dst, err)
	}
	env := []string{
		"GOOS=" + goosOf(platform),
		"GOARCH=" + goarch,
		"CGO_ENABLED=0",
		"GOFLAGS=-mod=readonly",
		"GOWORK=off",
	}
	args := append([]string{"list", "-buildvcs=false", "-deps", "-json"}, shippedCommands(platform)...)
	out, err := goTool(goBin, absSrc, env, args...)
	if err != nil {
		t.Fatalf("go list shipped sources in %s: %v", absSrc, err)
	}
	files := map[string]struct{}{}
	modDirs := map[string]struct{}{"": {}}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg listedGoPackage
		if err := dec.Decode(&pkg); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("decode go list json: %v", err)
		}
		if pkg.Dir == "" {
			continue
		}
		pkgDir, err := resolveCanonicalPath(pkg.Dir)
		if err != nil || !isWithinDir(pkgDir, absSrc) || isWithinDir(pkgDir, absDst) {
			continue
		}
		relDir, err := filepath.Rel(absSrc, pkgDir)
		if err != nil {
			t.Fatalf("relative package dir %s: %v", pkgDir, err)
		}
		if pkg.Module != nil && pkg.Module.Dir != "" {
			if modDir, err := resolveCanonicalPath(pkg.Module.Dir); err == nil && isWithinDir(modDir, absSrc) && !isWithinDir(modDir, absDst) {
				if relMod, err := filepath.Rel(absSrc, modDir); err == nil {
					modDirs[relMod] = struct{}{}
				}
			}
		}
		for _, list := range [][]string{
			pkg.GoFiles, pkg.CgoFiles, pkg.CFiles, pkg.CXXFiles,
			pkg.MFiles, pkg.HFiles, pkg.SFiles, pkg.SysoFiles, pkg.EmbedFiles,
		} {
			for _, name := range list {
				rel := filepath.Join(relDir, filepath.FromSlash(name))
				if isWithinDir(filepath.Join(absSrc, rel), absDst) {
					continue
				}
				files[rel] = struct{}{}
			}
		}
	}
	for relMod := range modDirs {
		for _, mf := range []string{"go.mod", "go.sum"} {
			rel := filepath.Join(relMod, mf)
			if _, err := os.Lstat(filepath.Join(absSrc, rel)); err == nil {
				files[rel] = struct{}{}
			}
		}
	}
	if err := os.MkdirAll(absDst, 0o755); err != nil {
		t.Fatalf("create destination %s: %v", absDst, err)
	}
	sorted := make([]string, 0, len(files))
	for rel := range files {
		sorted = append(sorted, rel)
	}
	slices.Sort(sorted)
	for _, rel := range sorted {
		if err := copyOneSourceEntry(filepath.Join(absSrc, rel), filepath.Join(absDst, rel)); err != nil {
			t.Fatalf("copy staged source %s: %v", rel, err)
		}
	}
}

// TestStageShippedGoSourcesGitFreeAndLocalTmpdir proves that staging from a
// real Git-free source archive preserves the full shipped program graph
// (including top-level config and its embedded files plus local third_party
// replacements), omits non-source sentinels even inside walked Go roots, and
// returns normally when the destination sits in a checkout-local TMPDIR inside
// a walked package directory.
func TestStageShippedGoSourcesGitFreeAndLocalTmpdir(t *testing.T) {
	goBin := goBinary(t)
	srcRepo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(ws, "git-free-archive")
	stageShippedGoSources(t, goBin, srcRepo, archive, "linux", "amd64")
	if _, err := os.Lstat(filepath.Join(archive, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("git-free archive unexpectedly contains .git: %v", err)
	}
	sentinels := []string{
		"untracked-root-sentinel.tmp",
		filepath.Join("cmd", "aii", "untracked-cmd-sentinel.tmp"),
		filepath.Join("internal", "app", "untracked-internal-sentinel.tmp"),
		filepath.Join("config", "untracked-config-sentinel.tmp"),
		filepath.Join("dist", "artifact.bin"),
	}
	for _, rel := range sentinels {
		p := filepath.Join(archive, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("must not copy\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(archive, "cmd", "aii", ".local-tmpdir", "staged")
	stageShippedGoSources(t, goBin, archive, dst, "linux", "amd64")

	for _, want := range []string{
		"go.mod",
		filepath.Join("config", "configdir.go"),
		filepath.Join("config", "config.json"),
		filepath.Join("config", "providers.json"),
		filepath.Join("third_party", "pion-ice", "go.mod"),
	} {
		if _, err := os.Stat(filepath.Join(dst, want)); err != nil {
			t.Fatalf("expected %s in staged Git-free copy: %v", want, err)
		}
	}
	for _, absent := range append(sentinels, filepath.Join("cmd", "aii", ".local-tmpdir"), ".git") {
		if _, err := os.Lstat(filepath.Join(dst, absent)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be absent from staged copy, got err=%v", absent, err)
		}
	}
	mods, err := modulesForTarget(goBin, dst, "linux", "amd64")
	if err != nil {
		t.Fatalf("modulesForTarget on Git-free staged copy failed: %v", err)
	}
	wantLocalReplaceDir := filepath.Join(dst, "third_party", "pion-ice")
	if !slices.ContainsFunc(mods, func(m thirdPartyModule) bool {
		return m.Path == "github.com/pion/ice/v4" && m.Dir == wantLocalReplaceDir
	}) {
		t.Fatalf("Git-free staged copy did not resolve local replace github.com/pion/ice/v4 under %s", wantLocalReplaceDir)
	}
}

// TestModulesForTargetIgnoresBrokenAncestorGit proves that modulesForTarget
// (the inner `go list -deps` invoked by packaging/third-party-licenses.sh)
// passes -buildvcs=false so a VCS-less source copy under a broken ancestor
// .git produces the exact same module list (including local go.mod replace
// directories) as the same copy before the broken ancestor exists, and
// dropping only -buildvcs=false restores Go's VCS status failure.
func TestModulesForTargetIgnoresBrokenAncestorGit(t *testing.T) {
	goBin := goBinary(t)
	srcRepo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(ws, "tree")
	stageShippedGoSources(t, goBin, srcRepo, tree, "linux", "amd64")

	cleanMods, err := modulesForTarget(goBin, tree, "linux", "amd64")
	if err != nil {
		t.Fatalf("clean-location modulesForTarget failed: %v", err)
	}
	if len(cleanMods) < 10 {
		t.Fatalf("clean-location control returned too few modules: %d", len(cleanMods))
	}
	wantLocalReplaceDir := filepath.Join(tree, "third_party", "pion-ice")
	if !slices.ContainsFunc(cleanMods, func(m thirdPartyModule) bool {
		return m.Path == "github.com/pion/ice/v4" && m.Dir == wantLocalReplaceDir
	}) {
		t.Fatalf("clean-location control did not resolve local replace github.com/pion/ice/v4 under %s", wantLocalReplaceDir)
	}
	if err := os.Mkdir(filepath.Join(ws, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("broken_ancestor_git_matches_clean_control", func(t *testing.T) {
		brokenMods, err := modulesForTarget(goBin, tree, "linux", "amd64")
		if err != nil {
			t.Fatalf("broken-ancestor modulesForTarget failed: %v", err)
		}
		if !slices.Equal(brokenMods, cleanMods) {
			t.Fatalf("broken-ancestor modules (%d) differed from clean-location control (%d)", len(brokenMods), len(cleanMods))
		}
	})

	t.Run("dropping_only_inner_buildvcs_restores_failure", func(t *testing.T) {
		src := repoFile(t, "cmd", "aii-release", "licenses.go")
		if !strings.Contains(src, `"list", "-buildvcs=false", "-deps"`) {
			t.Fatalf("cmd/aii-release/licenses.go does not pass -buildvcs=false to go list -deps")
		}
		argsWithoutFlag := append([]string{"list", "-deps", "-f", `{{with .Module}}{{if not .Main}}{{.Path}}{{"\t"}}{{.Version}}{{"\t"}}{{.Dir}}{{end}}{{end}}`}, shippedCommands("linux")...)
		_, err := goTool(goBin, tree, []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=-mod=readonly", "GOWORK=off"}, argsWithoutFlag...)
		if err == nil {
			t.Fatal("go list -deps without -buildvcs=false unexpectedly succeeded under broken ancestor .git")
		}
		if !strings.Contains(err.Error(), "error obtaining VCS status") || !strings.Contains(err.Error(), "exit status 128") {
			t.Fatalf("dropping -buildvcs=false failed for wrong reason: %v", err)
		}
	})
}
