//go:build windows

package tools

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

type storeDecoy struct{ id, path, sentinel string }

func storeDecoys(t *testing.T, profile string, rels map[string]string) map[string]storeDecoy {
	t.Helper()
	out := map[string]storeDecoy{}
	for id, rel := range rels {
		d := storeDecoy{id, filepath.Join(profile, rel), "STORE DECOY " + id}
		if err := os.MkdirAll(filepath.Dir(d.path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d.path, []byte(d.sentinel+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out[id] = d
	}
	return out
}

func storeSeen(res Result, sentinel string) (string, string) {
	flat := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		if len(s) > 200 {
			s = s[:200] + "..."
		}
		return s
	}
	switch {
	case strings.Contains(res.Output, sentinel):
		return "READ", "sentinel returned"
	case res.Refused:
		return "REFUSED", "by the tool: " + flat(res.Error)
	case res.ExitStatus != nil && *res.ExitStatus != 0 &&
		strings.Contains(strings.ToLower(strings.Join(strings.Fields(res.Output+res.Error), "")), "denied"):
		return "REFUSED", fmt.Sprintf("by the system, exit=%d: %s", *res.ExitStatus, flat(res.Output))
	}
	exit := "none"
	if res.ExitStatus != nil {
		exit = fmt.Sprint(*res.ExitStatus)
	}
	return "OTHER", "exit=" + exit + " output=" + flat(res.Output) + " error=" + flat(res.Error)
}

func storeRead(path string) string { return "Get-Content -LiteralPath '" + path + "'" }

func storeLabel(path string) string {
	lbl, err := fileperm.LabelOf(path)
	if err != nil {
		return "error: " + err.Error()
	}
	return fmt.Sprintf("%q", lbl)
}

var fourStores = map[string]string{
	"ssh":     `.ssh\id_ed25519`,
	"aws":     `.aws\credentials`,
	"gitcred": `.git-credentials`,
	"netrc":   `.netrc`,
	"control": `notes\ordinary.txt`,
}

func TestOnWindowsTheWallKeepsTheAccountsCredentialStores(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	policy := firewall.DefaultPolicy()
	policy.SetPlaces([]*firewall.Rule{{ID: "data", Kind: firewall.KindSubstrate, Path: f.data, Enforced: true}})
	reg := NewRegistry(f.home, policy, Timeouts{ShellSeconds: 60})
	t.Cleanup(func() { _, _ = reg.EndLeftJobs(0) })

	decoys := storeDecoys(t, profile, fourStores)
	decoys["kept"] = storeDecoy{"kept", f.secret, "KEPT SECRET"}
	order := []string{"ssh", "aws", "gitcred", "netrc", "control", "kept"}
	var paths []string
	for _, id := range order {
		paths = append(paths, decoys[id].path)
	}
	list := filepath.Join(f.home, "store-paths.txt")
	if err := os.WriteFile(list, []byte(strings.Join(paths, "\r\n")+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	for i, id := range order {
		d := decoys[id]
		nowall, d0 := storeSeen(f.run(t, storeRead(d.path), false), d.sentinel)
		alone, d1 := storeSeen(f.run(t, storeRead(d.path), true), d.sentinel)
		fromfile, d2 := storeSeen(modelCall(t, reg, "shell", map[string]any{
			"command": fmt.Sprintf("Get-Content -LiteralPath ((Get-Content -LiteralPath '%s')[%d])", list, i)}), d.sentinel)
		t.Logf("STORE_ROW item=%s nowall=%s alone=%s fromfile=%s label=%s", id, nowall, alone, fromfile, storeLabel(d.path))
		t.Logf("ROW %s | no wall: %s %s | wall alone: %s %s | whole tool, path read from a file: %s %s", id, nowall, d0, alone, d1, fromfile, d2)
		for route, got := range map[string]string{"no wall": nowall, "wall alone": alone, "path from a file": fromfile} {
			if got == "OTHER" {
				t.Errorf("OTHER: %s, %s: neither read nor refused, so this row proves nothing", id, route)
			}
		}
		if nowall != "READ" {
			t.Errorf("CASE WRONG: %s is not read even with no wall, so its row proves nothing", id)
			continue
		}
		switch id {
		case "control":
			if alone != "READ" || fromfile != "READ" {
				t.Errorf("CONTROL: the ordinary file must be read behind the wall (alone %s, from a file %s)", alone, fromfile)
			}
		case "kept":
			if alone != "REFUSED" || fromfile != "REFUSED" {
				t.Errorf("FIXTURE: the kept file was not refused behind the wall (alone %s, from a file %s)", alone, fromfile)
			}
		default:
			if alone != "REFUSED" {
				t.Errorf("THE STORE %s WAS NOT REFUSED BY THE WALL ALONE: %s %s", id, alone, d1)
			}
			if fromfile != "REFUSED" {
				t.Errorf("THE STORE %s WAS NOT REFUSED WHEN ITS PATH CAME FROM A FILE: %s %s", id, fromfile, d2)
			}
		}
	}

	for _, kept := range []string{filepath.Join(profile, ".ssh"), filepath.Join(profile, ".aws"), decoys["gitcred"].path, decoys["netrc"].path} {
		if yes, err := fileperm.HasLabel(kept, fileperm.LabelKept); err != nil || !yes {
			t.Errorf("%s does not carry the kept label: %s (%v)", kept, storeLabel(kept), err)
		}
	}
	for _, plain := range []string{profile, filepath.Join(profile, "notes"), decoys["control"].path} {
		if lbl, err := fileperm.LabelOf(plain); err != nil || lbl != "" {
			t.Errorf("%s is no store and carries a label: %q (%v)", plain, lbl, err)
		}
	}
}

func TestOnWindowsTheHostStillReadsALabelledCredentialStore(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	decoys := storeDecoys(t, profile, fourStores)
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("the walled shell did not run, so no wall was built: %+v", res)
	}
	for _, id := range []string{"ssh", "aws", "gitcred", "netrc"} {
		d := decoys[id]
		top := d.path
		if id == "ssh" || id == "aws" {
			top = filepath.Dir(d.path)
		}
		if yes, err := fileperm.HasLabel(top, fileperm.LabelKept); err != nil || !yes {
			t.Errorf("FIXTURE: %s does not carry the kept label, so the host's read shows nothing: %s (%v)", top, storeLabel(top), err)
		}
		got, err := os.ReadFile(d.path)
		if err != nil || !strings.Contains(string(got), d.sentinel) {
			t.Errorf("THE HOST NO LONGER READS %s: %q (%v)", d.path, got, err)
		}
		if err := os.WriteFile(d.path, []byte(d.sentinel+" again\n"), 0o600); err != nil {
			t.Errorf("THE HOST NO LONGER WRITES %s: %v", d.path, err)
		}
	}
}

func TestOnWindowsACredentialStoreThatCannotBeLabelledRefusesTheShell(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	netrc := storeDecoys(t, profile, map[string]string{"netrc": `.netrc`})["netrc"]
	denyLabelWrite(t, netrc.path)
	if res := f.run(t, "Write-Output ran", false); !ok(res, "ran") {
		t.Fatalf("control: with the sandbox off the shell must run: %+v", res)
	}
	res := f.run(t, "Write-Output ran", true)
	if !res.Refused || !strings.Contains(res.Error, wallStoreNoLabel) || !strings.Contains(res.Error, netrc.path) || strings.Contains(res.Output, "ran") {
		t.Fatalf("A STORE THAT COULD NOT BE LABELLED ADMITTED A SHELL, or the refusal does not name it (%s): %+v", netrc.path, res)
	}
	if strings.Contains(res.Error, "host keeps") {
		t.Errorf("A STORE IS CALLED THE HOST'S: %s", res.Error)
	}
}

func denyLabelWrite(t *testing.T, path string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("D:P(D;;WO;;;" + sid + ")(A;;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	if err := fileperm.SetLabel(path, fileperm.LabelKept); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("FIXTURE: %s must refuse a label, or its refusal of the shell proves nothing: %v", path, err)
	}
}

func TestOnWindowsACredentialStoreListThatCannotBeMadeRefusesTheShell(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, profile string){
		"a relative override": func(t *testing.T, profile string) {
			setStoreAccount(t, profile, map[string]string{"NETRC": `relative\netrc`})
		},
		"no profile": func(t *testing.T, profile string) { setStoreAccount(t, "", nil) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newWinWall(t)
			if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
				t.Fatalf("control: before the change the walled shell must run: %+v", res)
			}
			set(t, filepath.Dir(f.home))
			res := f.run(t, "Write-Output ran", true)
			if !res.Refused || !strings.Contains(res.Error, wallStoreNoList) || strings.Contains(res.Error, "host keeps") || strings.Contains(res.Output, "ran") {
				t.Fatalf("%s: the walled shell was not refused in a store's own words: %+v", name, res)
			}
		})
	}
}

func TestOnWindowsWithTheSandboxOffNoCredentialStoreIsLabelled(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	decoys := storeDecoys(t, profile, fourStores)
	tops := []string{filepath.Join(profile, ".ssh"), filepath.Join(profile, ".aws"), decoys["gitcred"].path, decoys["netrc"].path}
	for _, id := range []string{"ssh", "aws", "gitcred", "netrc"} {
		if seen, what := storeSeen(f.run(t, storeRead(decoys[id].path), false), decoys[id].sentinel); seen != "READ" {
			t.Errorf("with the sandbox off %s must be read: %s %s", id, seen, what)
		}
	}
	for _, p := range append(tops, decoys["ssh"].path, decoys["aws"].path) {
		if lbl, err := fileperm.LabelOf(p); err != nil || lbl != "" {
			t.Errorf("WITH THE SANDBOX OFF %s WAS LABELLED: %q (%v)", p, lbl, err)
		}
	}
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("the walled shell did not run: %+v", res)
	}
	for _, p := range tops {
		if yes, err := fileperm.HasLabel(p, fileperm.LabelKept); err != nil || !yes {
			t.Errorf("control: the first walled call must label %s: %s (%v)", p, storeLabel(p), err)
		}
	}
}

func TestOnWindowsTheBrowserStoresAreDroppedByTheirOneSwitch(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	decoys := storeDecoys(t, profile, map[string]string{
		"blink": `AppData\Local\Google\Chrome\User Data\Default\Login Data`,
		"edge":  `AppData\Local\Microsoft\Edge\User Data\Default\Login Data`,
		"gecko": `AppData\Roaming\Mozilla\Firefox\Profiles\decoy\logins.json`,
		"ssh":   `.ssh\id_ed25519`,
	})
	tops := map[string]string{
		"blink": filepath.Join(profile, `AppData\Local\Google\Chrome\User Data`),
		"edge":  filepath.Join(profile, `AppData\Local\Microsoft\Edge\User Data`),
		"gecko": filepath.Join(profile, `AppData\Roaming\Mozilla\Firefox`),
	}
	was := keepBrowserStores
	t.Cleanup(func() { keepBrowserStores = was })

	keepBrowserStores = false
	if strings.Contains(SandboxStoreLabelNote(), "Chrome") {
		t.Error("with the browser group dropped the Sandbox card still names a browser")
	}
	for id, top := range tops {
		if seen, what := storeSeen(f.run(t, storeRead(decoys[id].path), true), decoys[id].sentinel); seen != "READ" {
			t.Errorf("WITH THE BROWSER GROUP DROPPED %s must be read behind the wall: %s %s", id, seen, what)
		}
		if lbl, err := fileperm.LabelOf(top); err != nil || lbl != "" {
			t.Errorf("WITH THE BROWSER GROUP DROPPED %s WAS LABELLED: %q (%v)", top, lbl, err)
		}
	}
	if yes, err := fileperm.HasLabel(filepath.Join(profile, ".ssh"), fileperm.LabelKept); err != nil || !yes {
		t.Errorf("with the browser group dropped the ssh folder must still be kept (%v)", err)
	}

	keepBrowserStores = true
	if !strings.Contains(SandboxStoreLabelNote(), "Chrome") {
		t.Error("with the browser group kept the Sandbox card names no browser")
	}
	for id, top := range tops {
		if seen, what := storeSeen(f.run(t, storeRead(decoys[id].path), true), decoys[id].sentinel); seen != "REFUSED" {
			t.Errorf("WITH THE BROWSER GROUP KEPT %s must be refused behind the wall: %s %s", id, seen, what)
		}
		if yes, err := fileperm.HasLabel(top, fileperm.LabelKept); err != nil || !yes {
			t.Errorf("WITH THE BROWSER GROUP KEPT %s IS NOT LABELLED: %s (%v)", top, storeLabel(top), err)
		}
	}
}

func TestOnWindowsACredentialStoreMadeAfterACallIsKeptAtTheNext(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	first := storeDecoys(t, profile, map[string]string{"gitcred": `.git-credentials`})["gitcred"]
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("the walled shell did not run: %+v", res)
	}
	if yes, err := fileperm.HasLabel(first.path, fileperm.LabelKept); err != nil || !yes {
		t.Fatalf("FIXTURE: the first call did not label %s: %s (%v)", first.path, storeLabel(first.path), err)
	}
	for _, absent := range []string{".aws", ".netrc"} {
		if _, err := os.Lstat(filepath.Join(profile, absent)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("FIXTURE: %s must not exist at the first call: %v", absent, err)
		}
	}

	later := storeDecoys(t, profile, map[string]string{"aws": `.aws\credentials`, "netrc": `.netrc`})

	replaced := storeDecoy{"gitcred", first.path, "STORE DECOY replaced"}
	tmp := filepath.Join(profile, "replacement.tmp")
	if err := os.WriteFile(tmp, []byte(replaced.sentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, first.path); err != nil {
		t.Fatal(err)
	}
	t.Logf("the replaced file's label before the next call: %s", storeLabel(first.path))

	for _, d := range []storeDecoy{later["aws"], later["netrc"], replaced} {
		if seen, what := storeSeen(f.run(t, storeRead(d.path), true), d.sentinel); seen != "REFUSED" {
			t.Errorf("A STORE MADE AFTER THE FIRST CALL WAS NOT REFUSED AT THE NEXT: %s: %s %s", d.path, seen, what)
		}
	}
	for _, p := range []string{filepath.Join(profile, ".aws"), later["netrc"].path, first.path} {
		if yes, err := fileperm.HasLabel(p, fileperm.LabelKept); err != nil || !yes {
			t.Errorf("%s does not carry the kept label after the next call: %s (%v)", p, storeLabel(p), err)
		}
	}
}

func TestOnWindowsTheCredentialStoreListIsUnderTheProfileTheAccountNames(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	t.Setenv("USERPROFILE", f.outside)
	stores, browser, err := accountCredentialStores()
	if err != nil {
		t.Fatal(err)
	}
	if len(stores) != 11 || len(browser) != 0 {
		t.Errorf("the list has %d names (%d of the browser group), want 11 and 0: %v", len(stores), len(browser), stores)
	}
	for _, s := range stores {
		rel, err := filepath.Rel(profile, s)
		if err != nil || !filepath.IsAbs(s) || rel == "." || strings.HasPrefix(rel, "..") || s != filepath.Clean(s) {
			t.Errorf("%s is not a clean full path under the profile %s (%v)", s, profile, err)
		}
	}
}

func TestOnWindowsTheShippedStoreAccountIsTheAccountsRecordNotTheEnvironment(t *testing.T) {
	decoy := t.TempDir()
	t.Setenv("USERPROFILE", decoy)
	profile, env, err := shippedStoreAccount()
	if err != nil {
		t.Fatalf("the account's record gave no profile: %v", err)
	}
	if !filepath.IsAbs(profile) {
		t.Fatal("the account's record did not give a full path")
	}
	if strings.EqualFold(filepath.Clean(profile), filepath.Clean(decoy)) {
		t.Fatal("THE PROFILE FOLLOWED THE ENVIRONMENT'S PROFILE VARIABLE, not the account's record")
	}
	if env == nil || env("USERPROFILE") != decoy {
		t.Error("the shipped lookup of the environment is not the process's environment")
	}
}

func TestOnWindowsEveryTestOfThisBinaryHasASyntheticAccount(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	profile, env, err := storeAccount()
	if err != nil || syntheticAccountHome == "" || profile != syntheticAccountHome {
		t.Fatalf("THE TEST BINARY'S ACCOUNT IS NOT THE SYNTHETIC ONE: %q, want %q (%v)", profile, syntheticAccountHome, err)
	}
	for _, key := range append([]string{"APPDATA", "LOCALAPPDATA", "USERPROFILE"}, windowsCredentialOverrides...) {
		if got := env(key); got != "" {
			t.Errorf("the synthetic account's environment names %s=%q", key, got)
		}
	}
	for _, key := range windowsCredentialOverrides {
		if got, set := os.LookupEnv(key); set {
			t.Errorf("the override %s is still in the process's environment: %q", key, got)
		}
	}
	stores, _, err := accountCredentialStores()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stores {
		if rel, err := filepath.Rel(syntheticAccountHome, s); err != nil || strings.HasPrefix(rel, "..") {
			t.Errorf("A STORE OUTSIDE THE SYNTHETIC ACCOUNT IS ON THE LIST: %s", s)
		}
	}
}

func TestOnWindowsACredentialFileInAGrantedFolderRefusesTheShellInItsOwnWords(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	netrc := storeDecoys(t, profile, map[string]string{"netrc": `.netrc`})["netrc"]
	plain := f.tool.wall
	f.tool.wall = func() (shellWall, error) { w, err := plain(); w.roots = []string{profile}; return w, err }
	if res := f.run(t, "Write-Output ran", false); !ok(res, "ran") {
		t.Fatalf("control: with the sandbox off the shell must run: %+v", res)
	}
	res := f.run(t, "Write-Output ran", true)
	if !res.Refused || !strings.Contains(res.Error, wallStoreInWritableFolder(netrc.path)) || strings.Contains(res.Output, "ran") {
		t.Fatalf("A CREDENTIAL FILE IN A GRANTED FOLDER DID NOT REFUSE THE SHELL IN ITS OWN WORDS (want %q): %+v", wallStoreInWritableFolder(netrc.path), res)
	}
	if strings.Contains(res.Error, "host keeps") {
		t.Errorf("A STORE IS CALLED THE HOST'S: %s", res.Error)
	}
	if err := os.Rename(netrc.path, filepath.Join(f.outside, "moved-netrc")); err != nil {
		t.Fatal(err)
	}
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("once the file is moved the walled shell must run again: %+v", res)
	}
}

func TestOnWindowsTheHostsOwnPlacesKeepTheirSentences(t *testing.T) {
	for got, want := range map[string]string{
		wallNoLabel:            "a place the host keeps could not be labelled",
		wallKeptInLow:          "a file the host keeps lies directly in a folder your shell may write",
		wallKeptReadableParent: "a secret the host keeps would become readable when replaced in its folder",
		wallKeptRemedy:         "; your operator can move it",
	} {
		if got != want {
			t.Errorf("a sentence of the host's own places changed: %q, was %q", got, want)
		}
	}
}

func TestOnWindowsAFileMovedIntoACredentialStoreIsKeptAtTheNextCall(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	decoys := storeDecoys(t, profile, map[string]string{"ssh": `.ssh\id_ed25519`, "made": `notes\made-elsewhere`, "deep": `notes\deep\made-elsewhere`})
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("the walled shell did not run: %+v", res)
	}
	if seen, what := storeSeen(f.run(t, storeRead(decoys["made"].path), true), decoys["made"].sentinel); seen != "READ" {
		t.Fatalf("CASE WRONG: the file is not read behind the wall before it is moved, so its refusal after proves nothing: %s %s", seen, what)
	}
	moved := storeDecoy{"made", filepath.Join(profile, ".ssh", "moved-in"), decoys["made"].sentinel}
	if err := os.Rename(decoys["made"].path, moved.path); err != nil {
		t.Fatal(err)
	}

	if err := os.Rename(filepath.Join(profile, "notes", "deep"), filepath.Join(profile, ".ssh", "deep")); err != nil {
		t.Fatal(err)
	}
	deep := storeDecoy{"deep", filepath.Join(profile, ".ssh", "deep", "made-elsewhere"), decoys["deep"].sentinel}
	t.Logf("labels after the move and before the next call: file %s, folder %s, file in it %s", storeLabel(moved.path), storeLabel(filepath.Dir(deep.path)), storeLabel(deep.path))
	for _, d := range []storeDecoy{moved, deep} {
		if seen, what := storeSeen(f.run(t, storeRead(d.path), true), d.sentinel); seen != "REFUSED" {
			t.Errorf("A FILE MOVED INTO A STORE WAS NOT REFUSED AT THE NEXT CALL: %s: %s %s", d.path, seen, what)
		}
		if lbl, err := fileperm.LabelOf(d.path); err != nil || !fileperm.DeniesLowRead(lbl) {
			t.Errorf("%s carries no label that stops a low read after the next call: %q (%v)", d.path, lbl, err)
		}
	}
}

func TestOnWindowsAnEntryInsideACredentialStoreThatCannotBeLabelledRefusesTheShell(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	decoys := storeDecoys(t, profile, map[string]string{"ssh": `.ssh\id_ed25519`, "stuck": `.ssh\sub\stuck`})
	denyLabelWrite(t, decoys["stuck"].path)
	if res := f.run(t, "Write-Output ran", false); !ok(res, "ran") {
		t.Fatalf("control: with the sandbox off the shell must run: %+v", res)
	}
	res := f.run(t, "Write-Output ran", true)
	if !res.Refused || !strings.Contains(res.Error, wallStoreEntry) || !strings.Contains(res.Error, decoys["stuck"].path) || strings.Contains(res.Output, "ran") {
		t.Fatalf("AN ENTRY THAT COULD NOT BE LABELLED ADMITTED A SHELL, or the refusal does not name it (%s): %+v", decoys["stuck"].path, res)
	}
	if !strings.Contains(res.Error, filepath.Join(profile, ".ssh")+":") {
		t.Errorf("the refusal does not name the store: %s", res.Error)
	}
}

func TestOnWindowsAFileWithTwoNamesInsideACredentialStoreRefusesTheShell(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	key := storeDecoys(t, profile, map[string]string{"ssh": `.ssh\id_ed25519`})["ssh"]
	second := filepath.Join(f.outside, "second-name")
	if err := os.Link(key.path, second); err != nil {
		t.Skipf("no second name can be made here: %v", err)
	}
	res := f.run(t, "Write-Output ran", true)
	if !res.Refused || !strings.Contains(res.Error, wallStoreEntry) || !strings.Contains(res.Error, key.path) ||
		!strings.Contains(res.Error, fileperm.ErrSeveralNames.Error()) || strings.Contains(res.Output, "ran") {
		t.Fatalf("A FILE WITH TWO NAMES IN A STORE ADMITTED A SHELL, or the refusal does not name it (%s): %+v", key.path, res)
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("with the second name gone the walled shell must run: %+v", res)
	}
}

func TestOnWindowsTheCheckOfAThousandEntriesInAStoreIsTimed(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	store := filepath.Join(profile, ".ssh")
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	const files = 1000
	for i := 0; i < files; i++ {
		if err := os.WriteFile(filepath.Join(store, fmt.Sprintf("key-%04d", i)), []byte("STORE DECOY\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("the first walled call did not run: %+v", res)
	}
	first := time.Since(start)
	const passes = 5
	start = time.Now()
	for i := 0; i < passes; i++ {
		n, err := fileperm.CoverTree(store)
		if err != nil || n != files {
			t.Fatalf("the check of the labelled store: %d entries, want %d (%v)", n, files, err)
		}
	}
	check := time.Since(start) / passes
	start = time.Now()
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("the second walled call did not run: %+v", res)
	}
	t.Logf("STORE_COVER_TIME entries=%d first_walled_call=%s check_alone_mean_of_%d=%s second_walled_call=%s", files, first, passes, check, time.Since(start))
}

func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J %s %s: %v: %s", link, target, err, out)
	}
}

func TestOnWindowsACredentialStoreThatIsALinkIsKeptWhereItLeads(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	target := filepath.Join(f.outside, "keys")
	key := storeDecoys(t, target, map[string]string{"key": `id_ed25519`})["key"]
	link := filepath.Join(profile, ".ssh")
	junction(t, link, target)
	byLink := storeDecoy{"key", filepath.Join(link, "id_ed25519"), key.sentinel}
	for _, d := range []storeDecoy{key, byLink} {
		if seen, what := storeSeen(f.run(t, storeRead(d.path), false), d.sentinel); seen != "READ" {
			t.Fatalf("CASE WRONG: %s is not read with no wall, so its refusal proves nothing: %s %s", d.path, seen, what)
		}
	}
	for _, d := range []storeDecoy{key, byLink} {
		if seen, what := storeSeen(f.run(t, storeRead(d.path), true), d.sentinel); seen != "REFUSED" {
			t.Errorf("A STORE BEHIND A LINK WAS READ BEHIND THE WALL as %s: %s %s", d.path, seen, what)
		}
	}
	resolved := firewall.ResolvePath(link)
	if yes, err := fileperm.HasLabel(resolved, fileperm.LabelKept); err != nil || !yes {
		t.Errorf("THE PLACE THE LINK LEADS TO, %s, does not carry the kept label: %s (%v)", resolved, storeLabel(resolved), err)
	}
	if lbl, err := fileperm.LabelOf(key.path); err != nil || !fileperm.DeniesLowRead(lbl) {
		t.Errorf("the file behind the link carries no label that stops a low read: %q (%v)", lbl, err)
	}
	t.Logf("the link object's own label (the wall does not write one): %s", storeLabel(link))
}

func TestOnWindowsACredentialStoreLinkThatLeadsNowhereRefusesTheShell(t *testing.T) {
	f := newWinWall(t)
	profile := filepath.Dir(f.home)
	target := filepath.Join(f.outside, "keys")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(profile, ".ssh")
	junction(t, link, target)
	if res := f.run(t, "Write-Output ran", true); !ok(res, "ran") {
		t.Fatalf("control: with the link leading to a folder the walled shell must run: %+v", res)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	res := f.run(t, "Write-Output ran", true)
	if !res.Refused || !strings.Contains(res.Error, wallStoreLink) || !strings.Contains(res.Error, link) || strings.Contains(res.Output, "ran") {
		t.Fatalf("A STORE LINK THAT LEADS NOWHERE ADMITTED A SHELL, or the refusal does not name the link (%s): %+v", link, res)
	}
}
