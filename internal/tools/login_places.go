package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

type loginPlace struct {
	path   string
	reader string
}

type loginWorld struct {
	home   string
	places []loginPlace
}

type loginEntry struct{ rel, reader string }

var loginShellPlaces = []loginEntry{
	{".profile", "the login shell"},
	{".bash_profile", "bash"}, {".bash_login", "bash"}, {".bashrc", "bash"}, {".bash_logout", "bash"},
	{".cshrc", "csh and tcsh"}, {".tcshrc", "tcsh"}, {".login", "csh and tcsh"}, {".logout", "csh and tcsh"},
}

var loginZshPlaces = []string{".zshenv", ".zprofile", ".zshrc", ".zlogin", ".zlogout"}

var loginConfigPlaces = map[string][]loginEntry{
	"darwin": {{"fish", "fish"}, {"git", "git"}},
	"linux": {{"fish", "fish"}, {"git", "git"},
		{"autostart", "the desktop's autostart"},
		{"systemd/user", "the systemd user manager"},
		{"environment.d", "the systemd user manager"}},
}

var loginDataPlaces = map[string][]loginEntry{
	"linux": {{"systemd/user", "the systemd user manager"}},
}

var loginHomePlaces = map[string][]loginEntry{
	"darwin": {{".ssh", "ssh"}, {".gitconfig", "git"},
		{"Library/LaunchAgents", "launchd"},
		{"Library/Application Support/com.apple.backgroundtaskmanagementagent", "the login items"}},
	"linux": {{".ssh", "ssh"}, {".gitconfig", "git"},
		{".pam_environment", "the login (pam_env)"},
		{".xprofile", "the X session"}, {".xsession", "the X session"},
		{".xsessionrc", "the X session"}, {".xinitrc", "xinit"}},
}

func loginWorldFor(goos, home string, env func(string) (string, bool)) loginWorld {
	if _, listed := loginHomePlaces[goos]; !listed || home == "" {
		return loginWorld{}
	}
	w := loginWorld{home: filepath.Clean(home)}
	seen := map[string]bool{}
	add := func(dir, rel, reader string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if !seen[p] {
			seen[p] = true
			w.places = append(w.places, loginPlace{path: p, reader: reader})
		}
	}
	moved := func(name string) string {
		v, ok := env(name)
		if !ok || !filepath.IsAbs(v) {
			return ""
		}
		return filepath.Clean(v)
	}
	for _, e := range loginShellPlaces {
		add(w.home, e.rel, e.reader)
	}
	zdot := []string{w.home}
	if d := moved("ZDOTDIR"); d != "" {
		zdot = append(zdot, d)
	}
	for _, d := range zdot {
		for _, f := range loginZshPlaces {
			add(d, f, "zsh")
		}
	}
	for _, set := range []struct {
		variable, fallback string
		entries            []loginEntry
	}{
		{"XDG_CONFIG_HOME", ".config", loginConfigPlaces[goos]},
		{"XDG_DATA_HOME", ".local/share", loginDataPlaces[goos]},
	} {
		dirs := []string{filepath.Join(w.home, filepath.FromSlash(set.fallback))}
		if d := moved(set.variable); d != "" {
			dirs = append(dirs, d)
		}
		for _, d := range dirs {
			for _, e := range set.entries {
				add(d, e.rel, e.reader)
			}
		}
	}
	for _, e := range loginHomePlaces[goos] {
		add(w.home, e.rel, e.reader)
	}

	if goos == "linux" {
		if v, ok := env("SYSTEMD_UNIT_PATH"); ok {
			for _, d := range strings.Split(v, ":") {
				if filepath.IsAbs(d) {
					add(filepath.Clean(d), "", "the systemd user manager")
				}
			}
		}
	}
	return w
}

var loginWorldNow = sync.OnceValues(func() (loginWorld, error) {
	if _, listed := loginHomePlaces[runtime.GOOS]; !listed {
		return loginWorld{}, nil
	}
	uid := strconv.Itoa(os.Geteuid())
	u, err := user.LookupId(uid)
	if err != nil {
		var unknown user.UnknownUserIdError
		if runtime.GOOS == "linux" && errors.As(err, &unknown) {
			return loginWorld{}, errors.New("this account (uid " + uid + ") " + passwdNoEntrySaid)
		}
		return loginWorld{}, fmt.Errorf("the account database gives no entry for this account (uid %s): %v", uid, err)
	}
	if !filepath.IsAbs(u.HomeDir) {
		if runtime.GOOS == "linux" {
			return loginWorld{}, fmt.Errorf("this account's entry in /etc/passwd (uid %s) gives no absolute home folder: %q. %s", uid, u.HomeDir, passwdNoHomeStep)
		}
		return loginWorld{}, fmt.Errorf("the account database gives this account (uid %s) no absolute login home: %q", uid, u.HomeDir)
	}
	return loginWorldFor(runtime.GOOS, u.HomeDir, os.LookupEnv), nil
})

const (
	passwdNoEntrySaid = "has no entry in /etc/passwd. The packaged Linux build looks up accounts in /etc/passwd only, so an account known only to a directory service such as LDAP or SSSD cannot run the shell. Run the identity as an account listed in /etc/passwd."
	passwdNoHomeStep  = "Give the account an absolute home folder in /etc/passwd, then start the identity again."
)

func (w loginWorld) refusal(root string) string {

	if w.home == "" && len(w.places) == 0 {
		return ""
	}
	forms := []string{filepath.Clean(root)}
	if r := firewall.ResolvePath(root); r != forms[0] {
		if firewall.Unplaced(r) != nil {
			return "could not be checked against the places a login reads: its path cannot be resolved"
		}
		forms = append(forms, r)
	}
	lr, err := loginResolve(root, "")
	if err != nil {
		return "could not be checked against the places a login reads: its path cannot be resolved: " + err.Error()
	}
	if !slices.Contains(forms, lr) {
		forms = append(forms, lr)
	}
	for _, f := range forms {
		if w.home != "" {
			hit, err := overlapsBy(f, w.home, true)
			if err != nil {
				return "could not be checked against the places a login reads: " + err.Error()
			}
			if hit {
				return "is or holds the account's login home " + w.home
			}
		}
		for _, p := range w.places {
			hit, err := overlapsBy(f, p.path, false)
			if err != nil {
				return "could not be checked against the places a login reads: " + err.Error()
			}
			if hit {
				return "overlaps " + p.path + ", which " + p.reader + " reads without the user's act"
			}
		}
	}
	return ""
}

func (w loginWorld) unwritable() []string {
	out := make([]string, 0, 2*len(w.places))
	for _, p := range w.places {
		out = append(out, p.path)
		if r := firewall.ResolvePath(p.path); r != p.path {
			out = append(out, r)
		}
	}
	return out
}

func overlapsBy(root, place string, holdsOnly bool) (bool, error) {
	forms := []string{filepath.Clean(place)}
	if r := firewall.ResolvePath(place); r != forms[0] {
		forms = append(forms, r)
	}
	lr, err := loginResolve(place, "")
	if err != nil {
		return false, err
	}
	if !slices.Contains(forms, lr) {
		forms = append(forms, lr)
	}
	for _, p := range forms {
		hit, err := pathHolds(root, p)
		if err != nil || hit {
			return hit, err
		}
		if !holdsOnly {
			if hit, err = pathHolds(p, root); err != nil || hit {
				return hit, err
			}
		}
	}
	return false, nil
}

var loginStat = os.Stat

func absent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

var pathFold = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

func pathHolds(outer, inner string) (bool, error) { return pathHoldsBy(outer, inner, loginStat) }

func pathHoldsBy(outer, inner string, stat func(string) (os.FileInfo, error)) (bool, error) {
	oc, ic := pathNames(outer), pathNames(inner)
	if namesLead(oc, ic) {
		return true, nil
	}

	anchor, tail := filepath.Clean(outer), []string(nil)
	ai, err := stat(anchor)
	for err != nil {
		if !absent(err) {
			return false, err
		}
		up := filepath.Dir(anchor)
		if up == anchor {
			return false, nil
		}
		tail = append([]string{filepath.Base(anchor)}, tail...)
		anchor = up
		ai, err = stat(anchor)
	}
	var below []string
	for d := filepath.Clean(inner); ; d = filepath.Dir(d) {
		di, err := stat(d)
		if err == nil && os.SameFile(ai, di) {
			return namesLead(tail, below), nil
		}
		if err != nil && !absent(err) {
			return false, err
		}
		if filepath.Dir(d) == d {
			return false, nil
		}
		below = append([]string{filepath.Base(d)}, below...)
	}
}

func pathNames(p string) []string {
	p = filepath.Clean(p)
	vol := filepath.VolumeName(p)
	var names []string
	for _, n := range strings.Split(strings.TrimPrefix(p[len(vol):], string(filepath.Separator)), string(filepath.Separator)) {
		if n != "" {
			names = append(names, n)
		}
	}
	return append([]string{vol}, names...)
}

func namesLead(lead, names []string) bool {
	if len(lead) > len(names) {
		return false
	}
	for i, n := range lead {
		if n != names[i] && !(pathFold && strings.EqualFold(n, names[i])) {
			return false
		}
	}
	return true
}

type heldRoot struct{ setting, path, why string }

type rootsHeldError struct {
	held  []heldRoot
	cause error
}

const ReasonShellRootHeld = "SHELL_ROOT_HELD"

func (e *rootsHeldError) Error() string {
	if e.cause != nil {
		return "the shell did not run: the account's login home could not be named, so no folder it writes in can be checked against the places a login reads: " + e.cause.Error()
	}
	said := make([]string, 0, len(e.held))
	for _, h := range e.held {
		said = append(said, h.setting+" names "+h.path+", which "+h.why)
	}
	return "the shell did not run: " + strings.Join(said, "; ") +
		". A command there could change what runs at the account's next login, so the shell stays refused while the setting names it; the operator changes the setting"
}

func (r *Registry) shellRoots() ([]string, loginWorld, error) {
	safe := r.inSafe()
	r.regMu.RLock()
	saved := r.extraRoots
	if safe {
		saved = r.firstBoot
	}
	roots := append([]string(nil), saved...)
	r.regMu.RUnlock()
	world, err := r.loginWorld()
	if err != nil {
		return nil, loginWorld{}, &rootsHeldError{cause: err}
	}
	setting := "tools.extra_roots"
	if safe {
		setting = "first boot's tools.extra_roots"
	}
	var held []heldRoot
	if why := world.refusal(r.sandbox); why != "" {
		held = append(held, heldRoot{"tools.cwd", r.sandbox, why})
	}
	for _, root := range roots {
		if why := world.refusal(root); why != "" {
			held = append(held, heldRoot{setting, root, why})
		}
	}
	if len(held) > 0 {
		return nil, loginWorld{}, &rootsHeldError{held: held}
	}
	return roots, world, nil
}

type LoginPlaceError struct{ Path, Place, Reader string }

func (e *LoginPlaceError) Error() string {
	return e.Path + " is, is inside or contains " + e.Place + ", which " + e.Reader + " loads when the account logs in; tools do not write there while the sandbox is on"
}

func writeDoor(op string) bool {
	if op == "write" || op == "edit" {
		return true
	}
	for _, w := range []string{" fs.write", " fs.publish", " fs.delete"} {
		if strings.HasSuffix(op, w) {
			return true
		}
	}
	return false
}

func (r *Registry) loginDoorDenied(op, path string) error {
	if !writeDoor(op) || r.SandboxOff() {
		return nil
	}
	w, err := r.doorWorld()
	if err != nil {
		return fmt.Errorf("the places a login reads could not be named, so nothing is written: %v", err)
	}
	if len(w.places) == 0 {
		return nil
	}
	forms := []string{filepath.Clean(path)}
	if rp := firewall.ResolvePath(path); rp != forms[0] {
		forms = append(forms, rp)
	}
	lr, err := loginResolve(path, "")
	if err != nil {
		return fmt.Errorf("%s could not be checked against the places a login reads, so it is not written: its path cannot be resolved: %v", path, err)
	}
	if !slices.Contains(forms, lr) {
		forms = append(forms, lr)
	}
	for _, f := range forms {
		for _, p := range w.places {
			hit, err := overlapsBy(f, p.path, false)
			if err != nil {
				return fmt.Errorf("%s could not be checked against the places a login reads, so it is not written: %v", path, err)
			}
			if hit {
				return &LoginPlaceError{Path: path, Place: p.path, Reader: p.reader}
			}
		}
	}
	return nil
}

func (r *Registry) loginDoorHeldAt(op, path string, file os.FileInfo, by *os.File) error {
	if by == nil && file != nil && file.Mode()&os.ModeSymlink != 0 {
		return r.loginDoorDeniedEntry(op, path)
	}
	if err := r.loginDoorDenied(op, path); err != nil {
		return err
	}
	return r.LoginHeld(op, by)
}

func (r *Registry) LoginHeld(op string, by *os.File) error {
	if !writeDoor(op) || r.SandboxOff() || by == nil {
		return nil
	}
	if w, err := r.doorWorld(); err == nil && len(w.places) == 0 {
		return nil
	}
	at, err := OpenedAt(by)
	if err != nil {
		return err
	}
	return r.loginDoorDenied(op, at)
}

func (r *Registry) doorWorld() (loginWorld, error) {
	if r.loginWorldOf != nil {
		return r.loginWorldOf()
	}
	return loginWorldNow()
}

func OpenedAt(by *os.File) (string, error) {
	at, err := openedAt(by)
	if err != nil {
		return "", fmt.Errorf("where the opened file lies could not be asked (%v), so it is not written", pathFree(err))
	}
	held, err := by.Stat()
	if err != nil {
		return "", pathFree(err)
	}
	if there, err := os.Stat(at); err != nil || !os.SameFile(there, held) {
		return "", errors.New("the opened file is no longer where the system says it lies, so it is not written")
	}
	return at, nil
}

func (r *Registry) LoginPromise() string {
	switch {
	case loginHomePlaces[runtime.GOOS] == nil:
		return "none"
	case r.SandboxOff():
		return "off"
	case !wallKeepsPlaces():
		return "root"
	}
	return ""
}

func (r *Registry) HeldRoots() map[string]string {
	r.regMu.RLock()
	defer r.regMu.RUnlock()
	if len(r.heldExtra) == 0 {
		return nil
	}
	out := make(map[string]string, len(r.heldExtra))
	for _, h := range r.heldExtra {
		out[h.path] = h.why
	}
	return out
}

func (r *Registry) loginWorld() (loginWorld, error) {
	walled, world := wallKeepsPlaces, loginWorldNow
	if r.loginWalled != nil {
		walled = r.loginWalled
	}
	if r.loginWorldOf != nil {
		world = r.loginWorldOf
	}
	if !walled() {
		return loginWorld{}, nil
	}
	return world()
}

func loginResolve(path, stop string) (string, error) {
	vol := filepath.VolumeName(path)
	sep := string(filepath.Separator)
	names := strings.Split(strings.TrimPrefix(path[len(vol):], sep), sep)
	cur, links := vol+sep, 0
	for i := 0; i < len(names); i++ {
		name := names[i]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		if stop != "" && next == stop {
			return filepath.Join(append([]string{next}, names[i+1:]...)...), nil
		}
		fi, err := os.Lstat(next)
		if err != nil {
			if absent(err) {
				return filepath.Join(append([]string{cur}, names[i:]...)...), nil
			}
			return "", err
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		if links++; links > 40 {
			return "", fmt.Errorf("%s: more than 40 links on the way", path)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return "", err
		}
		tvol := filepath.VolumeName(target)
		tnames := strings.Split(strings.TrimPrefix(target[len(tvol):], sep), sep)
		if filepath.IsAbs(target) {
			cur = tvol + sep
		}
		names = append(tnames, names[i+1:]...)
		i = -1
	}
	return cur, nil
}

func (r *Registry) loginDoorDeniedEntry(op, path string) error {
	if !writeDoor(op) || r.SandboxOff() {
		return nil
	}
	w, err := r.doorWorld()
	if err != nil {
		return fmt.Errorf("the places a login reads could not be named, so nothing is written: %v", err)
	}
	if len(w.places) == 0 {
		return nil
	}
	dir, err := loginResolve(filepath.Dir(path), "")
	if err != nil {
		return fmt.Errorf("%s could not be checked against the places a login reads, so it is not written: its folder cannot be resolved: %v", path, err)
	}
	entry := filepath.Join(dir, filepath.Base(path))
	stat := func(p string) (os.FileInfo, error) {
		if p == entry {
			return os.Lstat(p)
		}
		if strings.HasPrefix(p, entry+string(filepath.Separator)) {
			return nil, &os.PathError{Op: "stat", Path: p, Err: syscall.ENOTDIR}
		}
		return loginStat(p)
	}
	for _, p := range w.places {
		forms := []string{filepath.Clean(p.path)}
		if rp, err := loginResolve(p.path, entry); err == nil && rp != forms[0] {
			forms = append(forms, rp)
		} else if err != nil {
			return fmt.Errorf("%s could not be checked against the places a login reads, so it is not written: %v", path, err)
		}
		for _, f := range forms {
			hit, err := pathHoldsBy(f, entry, stat)
			if err != nil {
				return fmt.Errorf("%s could not be checked against the places a login reads, so it is not written: %v", path, err)
			}
			if hit {
				return &LoginPlaceError{Path: path, Place: p.path, Reader: p.reader}
			}
		}
	}
	return nil
}
