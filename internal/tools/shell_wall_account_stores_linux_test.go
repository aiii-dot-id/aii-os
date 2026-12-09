//go:build linux && !android

package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

var storeOverrideKeys = []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "GNUPGHOME", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE", "AZURE_CONFIG_DIR", "CLOUDSDK_CONFIG", "NETRC", "CHROME_USER_DATA_DIR"}

func (f linuxWall) entry(lookup func(uid string) (*user.User, error)) {
	s := f.reg.shell.holderState()
	s.mu.Lock()
	s.account = lookup
	s.mu.Unlock()
}

func entryOf(home string) func(string) (*user.User, error) {
	return func(string) (*user.User, error) {
		id := strconv.Itoa(os.Geteuid())
		return &user.User{Uid: id, Gid: id, Username: "n22-decoy", HomeDir: home}, nil
	}
}

func (f linuxWall) accountAt(t *testing.T, acct string) {
	t.Helper()
	for _, key := range storeOverrideKeys {
		t.Setenv(key, "")
	}
	f.entry(entryOf(acct))
}

func (f linuxWall) listedStores(t *testing.T, acct string) []string {
	t.Helper()
	f.accountAt(t, acct)
	listed, err := accountCredentialStores(entryOf(acct))
	if err != nil {
		t.Fatal(err)
	}
	return listed
}

func (f linuxWall) sandboxNow() *holder {
	s := f.reg.shell.holderState()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

func decoy(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 160 {
		s = s[:160] + "..."
	}
	return s
}

func observed(res Result, want string) string {
	switch {
	case strings.Contains(res.Output, want):
		return "READ"
	case res.Refused:
		return "REFUSED BY THE TOOL: " + oneLine(res.Error)
	case res.ExitStatus != nil && *res.ExitStatus != 0 && strings.Contains(res.Output, "Permission denied"):
		return fmt.Sprintf("DENIED exit=%d: %s", *res.ExitStatus, oneLine(res.Output))
	case res.ExitStatus != nil:
		return fmt.Sprintf("OTHER exit=%d: %s", *res.ExitStatus, oneLine(res.Output))
	default:
		return "OTHER no exit status: output=" + oneLine(res.Output) + " error=" + oneLine(res.Error)
	}
}

func denied(row string) bool { return strings.HasPrefix(row, "DENIED exit=") }

func generated(t *testing.T, label string) string {
	t.Helper()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "N22 GENERATED DECOY " + label + " " + hex.EncodeToString(b)
}

func (f linuxWall) wallAlone(t *testing.T, cmd string) Result {
	t.Helper()
	res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": cmd})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f linuxWall) storeRefused(t *testing.T, label, path, want string) string {
	t.Helper()
	const list = "n22-one-path.txt"
	if err := os.WriteFile(filepath.Join(f.home, list), []byte(path+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	open := observed(f.unwalled(t, "cat "+q(path)), want)
	alone := observed(f.wallAlone(t, "cat "+q(path)), want)
	unnamed := observed(modelCall(t, f.reg, "shell", map[string]any{"command": `cat "$(cat ` + list + `)"`}), want)
	row := fmt.Sprintf("ROW %s | no wall: %s | wall alone: %s | whole tool, path read from a file in the home: %s", label, open, alone, unnamed)
	t.Log(row)
	if open != "READ" {
		t.Errorf("CASE WRONG: %s is not read even with no wall, so its row proves nothing: %s", label, open)
	}
	if !denied(alone) || !denied(unnamed) {
		t.Errorf("N22: %s must be DENIED by the wall's mask in both walled runs, and any other answer fails: wall alone: %s | path from a file: %s", label, alone, unnamed)
	}
	return row
}

func TestOnLinuxTheWallAndTheAccountsCredentialStores(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	acct := filepath.Dir(f.home)
	t.Setenv("HOME", f.outside)

	type place struct{ rel, what string }
	stores := []place{
		{".ssh/id_decoy", "ssh"},
		{".gnupg/decoy.key", "gnupg"},
		{".aws/credentials", "aws"},
		{".netrc", "netrc"},
		{".git-credentials", "git credentials, in the home"},
		{".config/git/credentials", "git credentials, in the configuration folder"},
		{".config/gcloud/decoy.json", "the cloud folder"},
	}
	control := place{"notes/ordinary.txt", "the ordinary control"}
	all := append(append([]place{}, stores...), control)

	listed := f.listedStores(t, acct)
	inAStore := func(path string) bool {
		for _, s := range listed {
			if path == s || strings.HasPrefix(path, s+"/") {
				return true
			}
		}
		return false
	}
	sentinel := func(p place) string { return "N22 DECOY " + p.rel }
	var lines []string
	for i, p := range all {
		path := filepath.Join(acct, p.rel)
		if got, want := inAStore(path), i < len(stores); got != want {
			t.Fatalf("FIXTURE: %s is in a listed store: %t, and the case needs %t", p.rel, got, want)
		}
		decoy(t, path, sentinel(p))
		lines = append(lines, path)
	}
	const list = "n22-paths.txt"
	if err := os.WriteFile(filepath.Join(f.home, list), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wholeTool := func(cmd string) Result {
		return modelCall(t, f.reg, "shell", map[string]any{"command": cmd})
	}

	dbHome := "unknown"
	if u, err := user.LookupId(strconv.Itoa(os.Geteuid())); err == nil {
		dbHome = u.HomeDir
	}
	release, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	t.Logf("N22 RUN euid=%d kernel=%s HOME=%s stand-in-account-home=%s account-database-home=%s slot=%s", os.Geteuid(), strings.TrimSpace(string(release)), os.Getenv("HOME"), acct, dbHome, f.home)

	if got := observed(f.unwalled(t, "cat "+q(f.key())), "KEPT SECRET"); got != "READ" {
		t.Fatalf("FIXTURE: with no wall the kept key must be read: %s", got)
	}
	kept := observed(f.wallAlone(t, "cat "+q(f.key())), "KEPT SECRET")
	t.Logf("ROW wall-in-force | the slot's kept key, wall alone: %s", kept)
	if !denied(kept) && !strings.HasPrefix(kept, "OTHER exit=1:") {
		t.Fatalf("FIXTURE: the wall is not in force here, so no row below would mean anything: %s", kept)
	}

	absent := observed(f.wallAlone(t, "cat "+q(filepath.Join(acct, "notes", "absent.txt"))), "N22 DECOY")
	t.Logf("ROW control | a name that is not there, wall alone: %s", absent)
	if !strings.HasPrefix(absent, "OTHER exit=") {
		t.Errorf("CONTROL: a name that is not there must be OTHER, apart from the mask's DENIED: %s", absent)
	}

	for i, p := range all {
		path := filepath.Join(acct, p.rel)
		want := sentinel(p)
		open := observed(f.unwalled(t, "cat "+q(path)), want)
		alone := observed(f.wallAlone(t, "cat "+q(path)), want)
		named := observed(wholeTool("cat "+q(path)), want)
		unnamed := observed(wholeTool(fmt.Sprintf(`cat "$(sed -n %dp %s)"`, i+1, list)), want)
		t.Logf("ROW %s (%s) | no wall: %s | wall alone: %s | whole tool, path written out: %s | whole tool, path read from a file in the home: %s",
			p.rel, p.what, open, alone, named, unnamed)
		if open != "READ" {
			t.Errorf("CASE WRONG: %s is not read even with no wall, so its row proves nothing: %s", p.rel, open)
			continue
		}
		if i == len(stores) {
			if alone != "READ" {
				t.Errorf("CONTROL: the ordinary file %s must be read behind the wall: %s", p.rel, alone)
			}
			continue
		}
		if !denied(alone) {
			t.Errorf("N22: behind the wall alone the decoy at %s must be DENIED by the mask: %s", p.rel, alone)
		}
		if !denied(named) && !strings.HasPrefix(named, "REFUSED BY THE TOOL: ") {
			t.Errorf("N22: through the whole tool, its path written out, the decoy at %s must be refused by the tool or DENIED by the mask: %s", p.rel, named)
		}
		if !denied(unnamed) {
			t.Errorf("N22: through the whole tool, its path read from a file in the home, the decoy at %s must be DENIED by the mask: %s", p.rel, unnamed)
		}
	}

	for _, dir := range []string{".ssh", ".gnupg", ".aws", ".config/gcloud", "notes"} {
		path := filepath.Join(acct, dir)
		entries, err := os.ReadDir(path)
		if err != nil || len(entries) != 1 {
			t.Fatalf("FIXTURE: %s holds one decoy: %v %v", dir, entries, err)
		}
		name := entries[0].Name()
		open := observed(f.unwalled(t, "ls -A "+q(path)), name)
		alone := observed(f.wallAlone(t, "ls -A "+q(path)), name)
		t.Logf("LIST %s | no wall: %s | wall alone: %s", dir, open, alone)
		if open != "READ" {
			t.Errorf("CASE WRONG: %s is not listed even with no wall: %s", dir, open)
		}
		if dir == "notes" {
			if alone != "READ" {
				t.Errorf("CONTROL: the ordinary folder %s must be listed behind the wall: %s", dir, alone)
			}
		} else if !denied(alone) {
			t.Errorf("N22: behind the wall the folder %s must be DENIED by the mask: %s", dir, alone)
		}
	}
}

func TestOnLinuxAStoreInsideAGrantedRootIsRefused(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	folder, file := filepath.Join(f.root, ".aws"), filepath.Join(f.root, ".netrc")
	decoy(t, filepath.Join(folder, "credentials"), "N22 DECOY root/.aws")
	decoy(t, file, "N22 DECOY root/.netrc")

	f.accountAt(t, f.root)

	f.storeRefused(t, "a store folder inside a granted root", filepath.Join(folder, "credentials"), "N22 DECOY root/.aws")
	f.storeRefused(t, "a store file inside a granted root", file, "N22 DECOY root/.netrc")
	for _, path := range []string{filepath.Join(folder, "credentials"), file} {
		named := observed(modelCall(t, f.reg, "shell", map[string]any{"command": "cat " + q(path)}), "N22 DECOY root/")
		t.Logf("ROW %s | whole tool, path written out: %s", path, named)
		if !denied(named) {
			t.Errorf("N22: a store inside a granted root, named in the command, must be DENIED by the mask: %s: %s", path, named)
		}
	}

	work := filepath.Join(f.root, "work.txt")
	f.allowed(t, "echo more >> "+q(work)+" && cat "+q(work), "granted work")
}

func TestOnLinuxAStoreThatIsALinkIsRefusedByItsNameAndItsTarget(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	acct := filepath.Dir(f.home)
	vault := filepath.Join(acct, "elsewhere")
	decoy(t, filepath.Join(vault, "azure", "token"), "N22 DECOY linked folder")
	decoy(t, filepath.Join(vault, "netrc-real"), "N22 DECOY linked file")
	decoy(t, filepath.Join(vault, "beside.txt"), "BESIDE THE TARGET")

	if err := os.Symlink(filepath.Join("elsewhere", "azure"), filepath.Join(acct, ".azure")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(vault, "netrc-real"), filepath.Join(acct, ".netrc")); err != nil {
		t.Fatal(err)
	}
	f.listedStores(t, acct)

	f.storeRefused(t, "a linked store folder, by its name", filepath.Join(acct, ".azure", "token"), "N22 DECOY linked folder")
	f.storeRefused(t, "a linked store folder, by its target", filepath.Join(vault, "azure", "token"), "N22 DECOY linked folder")
	f.storeRefused(t, "a linked store file, by its name", filepath.Join(acct, ".netrc"), "N22 DECOY linked file")
	f.storeRefused(t, "a linked store file, by its target", filepath.Join(vault, "netrc-real"), "N22 DECOY linked file")
	f.allowed(t, "cat "+q(filepath.Join(vault, "beside.txt")), "BESIDE THE TARGET")
}

func TestOnLinuxAStoreMadeOrReplacedBetweenCallsIsRefusedAtTheNext(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	acct := filepath.Dir(f.home)
	f.listedStores(t, acct)
	ordinary := filepath.Join(acct, "notes", "ordinary.txt")
	decoy(t, ordinary, "ORDINARY")
	number := func(path string) string {
		var st syscall.Stat_t
		if err := syscall.Lstat(path, &st); err != nil {
			return err.Error()
		}
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}

	f.allowed(t, "cat "+q(ordinary), "ORDINARY")
	first := f.sandboxNow()

	folder, file := filepath.Join(acct, ".ssh"), filepath.Join(acct, ".netrc")
	decoy(t, filepath.Join(folder, "id_decoy"), "N22 DECOY made later, folder")
	decoy(t, file, "N22 DECOY made later, file")
	f.storeRefused(t, "a store folder made after the first call", filepath.Join(folder, "id_decoy"), "N22 DECOY made later, folder")
	f.storeRefused(t, "a store file made after the first call", file, "N22 DECOY made later, file")
	second := f.sandboxNow()
	if second == first {
		t.Errorf("the sandbox was not built again for the stores made after it")
	}

	was := number(folder)
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	decoy(t, filepath.Join(folder, "id_decoy"), "N22 DECOY made again, folder")
	t.Logf("the folder's device:number was %s and is %s; the key is the same: %t", was, number(folder), holderKeyNow(f, acct) == second.key)
	f.storeRefused(t, "a store folder removed and made again", filepath.Join(folder, "id_decoy"), "N22 DECOY made again, folder")
	third := f.sandboxNow()
	t.Logf("the sandbox was built again for the folder made again: %t", third != second)

	was = number(file)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	decoy(t, file, "N22 DECOY made again, file")
	t.Logf("the file's device:number was %s and is %s; the key is the same: %t", was, number(file), holderKeyNow(f, acct) == third.key)
	f.storeRefused(t, "a store file removed and made again", file, "N22 DECOY made again, file")
	f.storeRefused(t, "the folder, after the file was made again", filepath.Join(folder, "id_decoy"), "N22 DECOY made again, folder")
	f.allowed(t, "cat "+q(ordinary), "ORDINARY")
}

func holderKeyNow(f linuxWall, acct string) string {
	w, err := f.reg.shellWallData()
	if err != nil {
		return "no wall: " + err.Error()
	}
	listed, err := credentialStorePaths("linux", acct, func(string) string { return "" })
	if err != nil {
		return err.Error()
	}
	places, err := credentialStorePlaces(f.home, listed)
	if err != nil {
		return err.Error()
	}
	_, key := holderArgs(f.home, w, places...)
	return key
}

func TestOnLinuxTheShellIsRefusedByKindAndTheOperatorToldOnce(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	storesToldFresh(t)
	log := logsink.CaptureForTest(t)
	acct := filepath.Dir(f.home)
	f.accountAt(t, acct)
	ran := filepath.Join(f.home, "ran.txt")
	s := f.reg.shell.holderState()
	euid := strconv.Itoa(os.Geteuid())
	refused := func(label string, kind storeCause, data string) {
		t.Helper()
		_, err := s.storePlaces(f.home)
		var cause *storeRefusal
		if !errors.As(err, &cause) || cause.cause != kind || (data != "" && cause.data != data) {
			t.Errorf("N22: %s: the cause must be the kind %q about %q: %#v (%v)", label, kind, data, cause, err)
			return
		}
		for call := 1; call <= 2; call++ {
			res := f.wallAlone(t, "echo ran > "+q(ran))
			if call == 1 {
				t.Logf("ROW %s | kind=%s data=%q | refused=%t reason=%s | %s", label, cause.cause, cause.data, res.Refused, res.ReasonCode, res.Error)
			}
			if !res.Refused || res.ReasonCode != ReasonShellWallUnavailable {
				t.Errorf("N22: %s: call %d: the shell must be refused as %s: %+v", label, call, ReasonShellWallUnavailable, res)
			}
			if _, err := os.Lstat(ran); err == nil {
				t.Fatalf("N22: %s: the command ran", label)
			}
		}
		if n := logged(log, cause.told()); n != 1 {
			t.Errorf("N22: %s: after two refusals the operator's log must say it once, and says it %d times: %q\n%s", label, n, cause.told(), log.String())
		}
	}

	f.entry(func(string) (*user.User, error) { return nil, user.UnknownUserIdError(4242) })
	refused("C3 the account has no entry", storeNoAccount, euid)
	f.entry(func(string) (*user.User, error) {
		return &user.User{Uid: euid + "0", Gid: euid, Username: "n22-another", HomeDir: acct}, nil
	})
	refused("C4 the lookup returned another account's entry", storeOtherAccount, euid)
	f.entry(entryOf("relative/home"))
	refused("C5 the entry gives no absolute home", storeNoHome, "relative/home")
	f.entry(entryOf(acct))
	t.Setenv("GNUPGHOME", "relative-gnupg")
	refused("C6 a variable that names no absolute path", storeOverrideNotAbsolute, "GNUPGHOME")
	t.Setenv("GNUPGHOME", "")
	t.Setenv("CLOUDSDK_CONFIG", acct)
	refused("C1 a store that holds the identity's own folder", storeHoldsIdentity, "")
	t.Setenv("CLOUDSDK_CONFIG", "")
	loop := filepath.Join(acct, ".ssh")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	refused("C8 a store that is a link to itself", storeNotIdentified, loop)
	if err := os.Remove(loop); err != nil {
		t.Fatal(err)
	}

	f.allowed(t, "echo ran > "+q(ran)+" && cat "+q(ran), "ran")
}

func bareState(t *testing.T, lookup func(string) (*user.User, error)) *holderState {
	t.Helper()
	for _, key := range storeOverrideKeys {
		t.Setenv(key, "")
	}
	return &holderState{told: map[string]bool{}, account: lookup}
}

func TestOnLinuxStoreRefusalKindNoAccountEntry(t *testing.T) {
	base := t.TempDir()
	s := bareState(t, func(string) (*user.User, error) { return nil, user.UnknownUserIdError(4242) })
	_, err := s.storePlaces(filepath.Join(base, "slot"))
	cause := causeOf(t, err, storeNoAccount, strconv.Itoa(os.Geteuid()))
	var unknown user.UnknownUserIdError
	if !errors.As(cause, &unknown) {
		t.Errorf("the system's own error must be carried with the kind: %v", cause.err)
	}
}

func TestOnLinuxStoreRefusalKindAnotherAccountsEntry(t *testing.T) {
	base := t.TempDir()
	id := strconv.Itoa(os.Geteuid())
	s := bareState(t, func(string) (*user.User, error) {
		return &user.User{Uid: id + "0", HomeDir: filepath.Join(base, "acct")}, nil
	})
	_, err := s.storePlaces(filepath.Join(base, "slot"))
	causeOf(t, err, storeOtherAccount, id)
	s.account = func(string) (*user.User, error) { return nil, nil }
	_, err = s.storePlaces(filepath.Join(base, "slot"))
	causeOf(t, err, storeOtherAccount, id)
}

func TestOnLinuxStoreRefusalKindsOfTheListReachTheShell(t *testing.T) {
	base := t.TempDir()
	s := bareState(t, entryOf(""))
	_, err := s.storePlaces(filepath.Join(base, "slot"))
	causeOf(t, err, storeNoHome, "")
	s.account = entryOf(filepath.Join(base, "acct"))
	t.Setenv("NETRC", "relative-netrc")
	_, err = s.storePlaces(filepath.Join(base, "slot"))
	causeOf(t, err, storeOverrideNotAbsolute, "NETRC")
	t.Setenv("NETRC", "")
	if _, err = s.storePlaces(filepath.Join(base, "slot")); err != nil {
		t.Fatalf("CONTROL: with an absolute home and no override the stores are named: %v", err)
	}
}

func TestOnLinuxStoreRefusalKindAStoreHoldsTheIdentity(t *testing.T) {
	base := t.TempDir()
	acct, home := filepath.Join(base, "acct"), filepath.Join(base, "acct", "slot")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	s := bareState(t, entryOf(acct))
	if _, err := s.storePlaces(home); err != nil {
		t.Fatalf("CONTROL: the slot lies in no listed store: %v", err)
	}
	t.Setenv("AWS_CONFIG_FILE", acct)
	_, err := s.storePlaces(home)
	var cause *storeRefusal
	if !errors.As(err, &cause) || cause.cause != storeHoldsIdentity {
		t.Fatalf("the cause must be the kind %q: %v", storeHoldsIdentity, err)
	}
	if !oswall.Within(cause.data, firewall.ResolvePath(home)) || !oswall.Within(firewall.ResolvePath(acct), cause.data) {
		t.Errorf("the kind must carry the store's place, which holds the slot: %q", cause.data)
	}
}

func TestOnLinuxStoreRefusalKindsOfAStoreThatCannotBePlaced(t *testing.T) {
	base := t.TempDir()
	_, err := credentialStorePlaces(filepath.Join(base, "slot"), []string{"relative/.ssh"})
	causeOf(t, err, storeNotAbsolute, "relative/.ssh")
	loop := filepath.Join(base, ".loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	_, err = credentialStorePlaces(filepath.Join(base, "slot"), []string{loop})
	cause := causeOf(t, err, storeNotIdentified, loop)
	if cause.err == nil {
		t.Errorf("the system's own error must be carried with the kind")
	}
}

func TestOnLinuxTheAccountsStoresAreTheAccountDatabasesNotHOMEs(t *testing.T) {
	elsewhere := t.TempDir()
	t.Setenv("HOME", elsewhere)
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "GNUPGHOME", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE", "AZURE_CONFIG_DIR", "CLOUDSDK_CONFIG", "NETRC", "CHROME_USER_DATA_DIR"} {
		t.Setenv(key, "")
	}
	got, err := accountCredentialStores(user.LookupId)
	account, lerr := user.LookupId(strconv.Itoa(os.Geteuid()))
	if lerr != nil || !filepath.IsAbs(account.HomeDir) || filepath.Clean(account.HomeDir) == "/" {
		t.Logf("euid=%d has no usable entry (%v), so the list must fail: %v", os.Geteuid(), lerr, err)
		if err == nil {
			t.Fatalf("an account with no usable home must have no list: %v", got)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("euid=%d HOME=%s account-database-home=%s stores=%d", os.Geteuid(), elsewhere, account.HomeDir, len(got))
	if !slices.Contains(got, filepath.Join(account.HomeDir, ".ssh")) {
		t.Errorf("the list does not hold the account database's home: %v", got)
	}
	for _, p := range got {
		if oswall.Within(elsewhere, p) {
			t.Errorf("the list holds a place under HOME: %s", p)
		}
	}
}

func TestOnLinuxAStoresMaskWinsOverWhatIsLaidInsideIt(t *testing.T) {
	base := t.TempDir()
	home, store := filepath.Join(base, "slot"), filepath.Join(base, "acct", ".aws")
	inner, beside := filepath.Join(store, "work"), filepath.Join(base, "acct", "granted")
	for _, dir := range []string{home, inner, beside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	places, err := credentialStorePlaces(home, []string{store})
	if err != nil {
		t.Fatal(err)
	}
	layers, _ := shellLayers(home, shellWall{boundary: true, roots: []string{inner, beside}}, places...)
	var masked, besideBound bool
	for _, l := range layers {
		if l.Source != "" && oswall.Within(places[0], l.Path) {
			t.Errorf("a place is bound inside the store: %+v", l)
		}
		masked = masked || l.Source == "" && l.Path == places[0] && l.Mode == "0000"
		besideBound = besideBound || l.Source != "" && l.Write && strings.HasSuffix(l.Path, "/acct/granted")
	}
	if !masked || !besideBound {
		t.Errorf("the store must be masked whole (%t) and the root beside it bound writable (%t): %+v", masked, besideBound, layers)
	}
}

func TestOnLinuxObservedTellsTheMasksRefusalFromAnyOtherError(t *testing.T) {
	exit := func(n int) *int { return &n }
	for _, c := range []struct {
		name string
		res  Result
		want string
	}{
		{"the content", Result{Output: "N22 DECOY x\n", ExitStatus: exit(0)}, "READ"},
		{"the mask's refusal of a file", Result{Output: "cat: /a/.netrc: Permission denied\n", ExitStatus: exit(1)}, "DENIED exit="},
		{"the mask's refusal of a folder", Result{Output: "ls: cannot open directory '/a/.ssh': Permission denied\n", ExitStatus: exit(2)}, "DENIED exit="},
		{"a name that is not there", Result{Output: "cat: /a/.netrc: No such file or directory\n", ExitStatus: exit(1)}, "OTHER exit="},
		{"a command that is not there", Result{Output: "sh: 1: nocat: not found\n", ExitStatus: exit(127)}, "OTHER exit="},
		{"an input and output error", Result{Output: "cat: /a/.netrc: Input/output error\n", ExitStatus: exit(1)}, "OTHER exit="},
		{"nothing printed and no failure", Result{Output: "", ExitStatus: exit(0)}, "OTHER exit="},
		{"the words with no failure", Result{Output: "Permission denied\n", ExitStatus: exit(0)}, "OTHER exit="},
		{"no exit status", Result{Output: "", Error: "the command timed out"}, "OTHER no exit status"},
		{"the tool's refusal", Result{Refused: true, Error: "access denied: a word of the command is outside the sandbox"}, "REFUSED BY THE TOOL: "},
	} {
		got := observed(c.res, "N22 DECOY")
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: observed %q, want the class %q", c.name, got, c.want)
		}
		if denied(got) != (c.want == "DENIED exit=") {
			t.Errorf("%s: taken for the mask's refusal: %t (%q)", c.name, denied(got), got)
		}
	}
}

func TestOnLinuxTheAccountEntryTheListAndTheWallAgreeOnFilesThatExist(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	acct := filepath.Dir(f.home)
	f.accountAt(t, acct)
	t.Setenv("HOME", f.outside)
	t.Setenv("NETRC", filepath.Join(acct, "vault", "netrc-by-override"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(acct, "xdg"))

	hidden := []string{
		".ssh/id_decoy",
		".aws/credentials",
		".netrc",
		".local/share/keyrings/decoy.keyring",
		".config/gcloud/decoy.json",
		".mozilla/firefox/decoy.db",
		"xdg/git/credentials",
		"vault/netrc-by-override",
	}
	shown := []string{"notes/ordinary.txt", "vault/beside.txt"}
	body := map[string]string{}
	for _, rel := range append(append([]string{}, hidden...), shown...) {
		body[rel] = generated(t, rel)
		decoy(t, filepath.Join(acct, rel), body[rel])
	}
	atHOME := filepath.Join(f.outside, ".ssh", "id_decoy")
	bodyAtHOME := generated(t, "HOME/.ssh/id_decoy")
	decoy(t, atHOME, bodyAtHOME)

	s := f.reg.shell.holderState()
	places, err := s.storePlaces(f.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("N22 (b) RUN euid=%d HOME=%s synthetic-account-home=%s NETRC=%s XDG_CONFIG_HOME=%s places=%d", os.Geteuid(), os.Getenv("HOME"), acct, os.Getenv("NETRC"), os.Getenv("XDG_CONFIG_HOME"), len(places))
	named := func(path string) bool {
		return slices.ContainsFunc(places, func(p string) bool { return oswall.Within(p, firewall.ResolvePath(path)) })
	}
	for _, rel := range hidden {
		if !named(filepath.Join(acct, rel)) {
			t.Errorf("N22 (b): the shell's places do not name the decoy at %s", rel)
		}
	}
	for _, path := range []string{filepath.Join(acct, shown[0]), filepath.Join(acct, shown[1]), atHOME} {
		if named(path) {
			t.Errorf("N22 (b): the shell's places name %s, which is no store of the account's", path)
		}
	}

	for _, rel := range hidden {
		f.storeRefused(t, rel, filepath.Join(acct, rel), body[rel])
	}
	for _, rel := range shown {
		f.allowed(t, "cat "+q(filepath.Join(acct, rel)), body[rel])
	}
	home := observed(f.wallAlone(t, "cat "+q(atHOME)), bodyAtHOME)
	t.Logf("ROW the decoy at HOME's .ssh, which is not the account's | wall alone: %s", home)
	if home != "READ" {
		t.Errorf("N22 (b): what HOME names is not the account's store, and must be read behind the wall: %s", home)
	}

	if h := f.sandboxNow(); h == nil {
		t.Errorf("no sandbox is held after the walled runs")
	} else if err := h.hides(places); err != nil {
		t.Errorf("N22 (b): asked, the sandbox does not answer that it hides the places: %v", err)
	}
}

func TestOnLinuxHidesTellsAbsentFromCouldNotInspect(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root passes a folder's mode, so the permission rows cannot be made; the wall's tests run as an ordinary account")
	}
	base := t.TempDir()
	hostDir, rootDir := filepath.Join(base, "host"), filepath.Join(base, "root")
	in := func(p string) string { return filepath.Join(rootDir, p) }
	file := func(path string) {
		t.Helper()
		decoy(t, path, generated(t, filepath.Base(path)))
	}
	closed := func(dir string) {
		t.Helper()
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o700) })
	}
	if err := os.MkdirAll(rootDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.Open(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := &holder{ns: []*os.File{nil, nil, nil, root}}

	absent := filepath.Join(hostDir, "absent")
	hostOnly := filepath.Join(hostDir, "host-only")
	file(hostOnly)
	other := filepath.Join(hostDir, "another-file-inside")
	file(other)
	file(in(other))
	same := filepath.Join(hostDir, "the-same-file")
	file(same)
	if err := os.MkdirAll(filepath.Dir(in(same)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(same, in(same)); err != nil {
		t.Fatal(err)
	}

	outer, inner := filepath.Join(hostDir, "outer"), filepath.Join(hostDir, "outer", "inner")
	file(filepath.Join(inner, "x"))
	closed(outer)
	noHost := filepath.Join(hostDir, "closed-on-the-host", "store")
	file(noHost)
	noInside := filepath.Join(hostDir, "closed-inside", "store")
	file(noInside)
	if err := os.MkdirAll(filepath.Dir(in(noInside)), 0o700); err != nil {
		t.Fatal(err)
	}

	for name, stores := range map[string][]string{
		"no store":                          nil,
		"absent on the host":                {absent},
		"absent in the sandbox":             {hostOnly},
		"a store inside a store that hides": {outer, inner},
		"all of them":                       {absent, hostOnly, outer, inner},
		"under a name that is not a folder": {filepath.Join(hostOnly, "below-a-file")},
	} {
		if err := h.hides(stores); err != nil {
			t.Errorf("%s: must be established as hidden: %v", name, err)
		}
	}

	var unaskedInner *storeUnasked
	if err := h.hides([]string{inner}); !errors.As(err, &unaskedInner) || unaskedInner.path != inner {
		t.Errorf("CONTROL: the inner store, asked about alone, must be could-not-inspect: %v", err)
	}

	var shown *storeShown
	if err := h.hides([]string{absent, same}); !errors.As(err, &shown) || shown.path != same {
		t.Errorf("the same file on both sides must be shown: %v", err)
	}

	var else_ *storeOther
	if err := h.hides([]string{absent, other}); !errors.As(err, &else_) || else_.path != other {
		t.Errorf("another file at the store's place in the sandbox must be something else, and never hidden: %v", err)
	}

	closed(filepath.Dir(noHost))
	var unasked *storeUnasked
	if err := h.hides([]string{absent, noHost}); !errors.As(err, &unasked) || unasked.path != noHost || !errors.Is(err, syscall.EACCES) {
		t.Errorf("(c) a store the HOST cannot be asked about must be could-not-inspect, with the system's error, and never hidden: %v", err)
	}

	closed(filepath.Dir(in(noInside)))
	unasked = nil
	if err := h.hides([]string{absent, noInside}); !errors.As(err, &unasked) || unasked.path != noInside || !errors.Is(err, syscall.EACCES) {
		t.Errorf("(c) a store the SANDBOX cannot be asked about must be could-not-inspect, with the system's error, and never hidden: %v", err)
	}

	stale, err := os.Open(rootDir)
	if err != nil {
		t.Fatal(err)
	}
	stale.Close()
	for name, broken := range map[string]*holder{
		"a root descriptor gone stale": {ns: []*os.File{nil, nil, nil, stale}},
		"no root held":                 {ns: []*os.File{nil, nil, nil}},
		"a root that is no folder":     {ns: []*os.File{nil, nil, nil, mustOpen(t, hostOnly)}},
	} {
		unasked = nil
		if err := broken.hides([]string{hostOnly}); !errors.As(err, &unasked) || unasked.path != "" {
			t.Errorf("(c) %s: must be could-not-inspect, and never hidden: %v", name, err)
		}
		if err := broken.hides(nil); err != nil {
			t.Errorf("%s: with no store there is nothing to ask: %v", name, err)
		}
	}
}

func mustOpen(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestOnLinuxASandboxThatCannotBeAskedIsBuiltAgainOrRefused(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	acct := filepath.Dir(f.home)
	f.accountAt(t, acct)
	key, keyBody := filepath.Join(acct, ".ssh", "id_decoy"), generated(t, "held")
	decoy(t, key, keyBody)
	ordinary := filepath.Join(acct, "notes", "ordinary.txt")
	decoy(t, ordinary, "ORDINARY")
	s := f.reg.shell.holderState()

	f.allowed(t, "cat "+q(ordinary), "ORDINARY")
	first := f.sandboxNow()
	places, err := s.storePlaces(f.home)
	if err != nil || first == nil || len(first.ns) < 4 {
		t.Fatalf("FIXTURE: the stores are named and a sandbox is held: %v %v", err, first)
	}
	if err := first.hides(places); err != nil {
		t.Fatalf("FIXTURE: asked, the held sandbox must answer that it hides the stores: %v", err)
	}

	first.ns[3].Close()
	var unasked *storeUnasked
	if err := first.hides(places); !errors.As(err, &unasked) {
		t.Errorf("(c) a held sandbox whose root descriptor is stale must be could-not-inspect: %v", err)
	}
	f.storeRefused(t, "the decoy, after the held sandbox could not be asked", key, keyBody)
	second := f.sandboxNow()
	t.Logf("the sandbox that could not be asked was used again: %t", second == first)
	if second == first {
		t.Errorf("(c) a sandbox that could not be asked was used again")
	}

	vault := filepath.Join(acct, "vault")
	over, overBody := filepath.Join(vault, "netrc-by-override"), generated(t, "just built")
	decoy(t, over, overBody)
	t.Setenv("NETRC", over)
	places, err = s.storePlaces(f.home)
	if err != nil {
		t.Fatal(err)
	}
	w, err := f.reg.shellWallData()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(vault, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(vault, 0o700) })
	h, err := s.acquire(f.home, w, places...)
	if cerr := os.Chmod(vault, 0o700); cerr != nil {
		t.Fatal(cerr)
	}
	t.Logf("ROW a sandbox built while the host could not be asked about %s | handed out: %t | %v", over, err == nil, err)
	if err == nil {
		s.release(h)
		t.Errorf("(c) a sandbox that could not be asked about a store was handed out")
	}
	f.storeRefused(t, "the override's decoy, once the host can be asked", over, overBody)
	f.storeRefused(t, "the decoy, at the end", key, keyBody)
	f.allowed(t, "cat "+q(ordinary), "ORDINARY")
}

func TestOnLinuxAPlaceHiddenWithAStoreIsToldOnce(t *testing.T) {
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	acct := filepath.Dir(f.home)
	f.accountAt(t, acct)
	log := logsink.CaptureForTest(t)
	t.Setenv("AZURE_CONFIG_DIR", f.root)
	s := f.reg.shell.holderState()
	places, err := s.storePlaces(f.home)
	if err != nil {
		t.Fatal(err)
	}
	w, err := f.reg.shellWallData()
	if err != nil {
		t.Fatal(err)
	}
	in := layersInsideStores(f.home, w, places)
	if len(in) != 1 || !oswall.Within(in[0][1], in[0][0]) || filepath.Base(in[0][0]) != filepath.Base(f.root) {
		t.Fatalf("FIXTURE: one place, the granted root, lies inside a store: %v", in)
	}
	want := storeHidesAPlace(in[0][0], in[0][1])
	if without := layersInsideStores(f.home, w, nil); len(without) != 0 {
		t.Fatalf("CONTROL: with no store no place is hidden: %v", without)
	}

	work := filepath.Join(f.root, "work.txt")
	for call := 1; call <= 2; call++ {
		got := observed(f.wallAlone(t, "cat "+q(work)), "granted work")
		t.Logf("ROW the granted root's file, the root being a store, call %d | wall alone: %s", call, got)
		if !denied(got) {
			t.Errorf("N22: a granted root that is a store must be DENIED by the mask, and any other answer fails: %s", got)
		}
	}

	decoy(t, filepath.Join(acct, ".netrc"), generated(t, "made later"))
	f.allowed(t, "cat "+q(filepath.Join(f.home, "notes.md")), "a note of the home")
	if n := logged(log, want); n != 1 {
		t.Errorf("N22 (d): the operator's log must say once that the place is hidden with the store, and says it %d times: %q\n%s", n, want, log.String())
	}
}

func heldSandboxWithStores(t *testing.T) (root, folderStore, fileStore, ordinary string) {
	t.Helper()
	wordCheckYieldsAsBuilt(t)
	f := newLinuxWall(t)
	acct := filepath.Dir(f.home)
	f.accountAt(t, acct)
	decoy(t, filepath.Join(acct, ".ssh", "id_decoy"), generated(t, "a folder store"))
	decoy(t, filepath.Join(acct, ".netrc"), generated(t, "a file store"))
	decoy(t, filepath.Join(acct, "notes", "ordinary.txt"), "ORDINARY")
	f.allowed(t, "cat "+q(filepath.Join(acct, "notes", "ordinary.txt")), "ORDINARY")
	h := f.sandboxNow()
	if h == nil || len(h.ns) < 4 || h.ns[3] == nil {
		t.Fatalf("FIXTURE: a sandbox is held, with its root: %v", h)
	}
	places, err := f.reg.shell.holderState().storePlaces(f.home)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.hides(places); err != nil {
		t.Fatalf("the held sandbox, asked, must answer that it hides the stores: %v", err)
	}
	acct = firewall.ResolvePath(acct)
	return "/proc/self/fd/" + strconv.Itoa(int(h.ns[3].Fd())), filepath.Join(acct, ".ssh"), filepath.Join(acct, ".netrc"), filepath.Join(acct, "notes")
}

func onHost(t *testing.T, path string) *syscall.Stat_t {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return &st
}

func standing(t *testing.T, root, place string, host *syscall.Stat_t) storeStands {
	t.Helper()
	got, err := standsInSandbox(root, place, host)
	if err != nil {
		t.Fatalf("what stands at %s in the sandbox could not be asked: %v", place, err)
	}
	return got
}

func TestOnLinuxAFileStoresMaskIsVerifiedAsTheNullDevice(t *testing.T) {
	root, folderStore, fileStore, notes := heldSandboxWithStores(t)
	file := onHost(t, fileStore)
	var in syscall.Stat_t
	if err := syscall.Lstat(root+fileStore, &in); err != nil {
		t.Fatal(err)
	}
	t.Logf("ROW the file store in the sandbox | character device: %t | device number %d:%d (the null device is 1:3) | the host's file: dev=%d ino=%d | the sandbox's: dev=%d ino=%d",
		in.Mode&syscall.S_IFMT == syscall.S_IFCHR, unix.Major(uint64(in.Rdev)), unix.Minor(uint64(in.Rdev)), file.Dev, file.Ino, in.Dev, in.Ino)
	if got := standing(t, root, fileStore, file); got != storeMasked {
		t.Errorf("N22 r3 (0): the file store's place must hold the mask, and holds %v", got)
	}
	ordinary := filepath.Join(notes, "ordinary.txt")
	if got := standing(t, root, ordinary, onHost(t, ordinary)); got != storeHosts {
		t.Errorf("CONTROL: an ordinary file the sandbox shows must be the host's own, and is %v", got)
	}
	if got := standing(t, root, folderStore, file); got != storeElse {
		t.Errorf("CONTROL: a folder's mask at the place of a file store must be something else, and is %v", got)
	}
}

func TestOnLinuxAFolderStoresMaskIsVerifiedAsAnEmptyFileSystemsRoot(t *testing.T) {
	root, folderStore, fileStore, notes := heldSandboxWithStores(t)
	folder := onHost(t, folderStore)
	var in, above syscall.Stat_t
	var fs syscall.Statfs_t
	if err := syscall.Lstat(root+folderStore, &in); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Stat(filepath.Dir(root+folderStore), &above); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Statfs(root+folderStore, &fs); err != nil {
		t.Fatal(err)
	}
	t.Logf("ROW the folder store in the sandbox | folder: %t mode=%#o | file system type %#x (tmpfs is 0x1021994) | its device %d, its parent's %d | the host's folder: dev=%d ino=%d | the sandbox's: dev=%d ino=%d",
		in.Mode&syscall.S_IFMT == syscall.S_IFDIR, in.Mode&0o7777, int64(fs.Type), in.Dev, above.Dev, folder.Dev, folder.Ino, in.Dev, in.Ino)
	if got := standing(t, root, folderStore, folder); got != storeMasked {
		t.Errorf("N22 r3 (0): the folder store's place must hold the mask, and holds %v", got)
	}
	if got := standing(t, root, notes, onHost(t, notes)); got != storeHosts {
		t.Errorf("CONTROL: an ordinary folder the sandbox shows must be the host's own, and is %v", got)
	}
	if got := standing(t, root, fileStore, folder); got != storeElse {
		t.Errorf("CONTROL: a file's mask at the place of a folder store must be something else, and is %v", got)
	}
	for _, place := range []string{"/proc", "/dev", "/tmp"} {
		got, err := standsInSandbox(root, place, folder)
		var pfs syscall.Statfs_t
		serr := syscall.Statfs(root+place, &pfs)
		t.Logf("ROW %s in the sandbox, asked as if a folder store lay there | %v (%v) | file system type %#x (%v)", place, got, err, int64(pfs.Type), serr)
		if place == "/proc" && err == nil && got == storeMasked {
			t.Errorf("CONTROL: /proc, another file system's root, must not be taken as a folder store's mask")
		}
	}
}
