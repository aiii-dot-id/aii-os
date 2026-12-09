//go:build linux && !android

package tools

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

func accountCredentialStores(lookup func(uid string) (*user.User, error)) ([]string, error) {
	id := strconv.Itoa(os.Geteuid())
	account, err := lookup(id)
	if err != nil {
		return nil, &storeRefusal{cause: storeNoAccount, data: id, err: err}
	}
	if account == nil || account.Uid != id {
		return nil, &storeRefusal{cause: storeOtherAccount, data: id}
	}
	return credentialStorePaths("linux", account.HomeDir, os.Getenv)
}

func (s *holderState) storePlan(home string) (places []string, links []storeLink, err error) {
	s.mu.Lock()
	lookup := s.account
	s.mu.Unlock()
	if lookup == nil {
		lookup = user.LookupId
	}
	stores, err := accountCredentialStores(lookup)
	if err != nil {
		return nil, nil, err
	}
	return credentialStorePlan(home, stores)
}

func (s *holderState) storePlaces(home string) ([]string, error) {
	places, _, err := s.storePlan(home)
	return places, err
}

func credentialStorePlaces(home string, stores []string) ([]string, error) {
	places, _, err := credentialStorePlan(home, stores)
	return places, err
}

func credentialStorePlan(home string, stores []string) ([]string, []storeLink, error) {
	var places []string
	var links []storeLink
	for _, store := range stores {
		if !filepath.IsAbs(store) || filepath.Clean(store) == "/" {
			return nil, nil, &storeRefusal{cause: storeNotAbsolute, data: store}
		}
		target, err := resolveCredentialTarget(store)
		if err != nil {
			return nil, nil, &storeRefusal{cause: storeNotIdentified, data: store, err: err}
		}
		final, there, met, err := walkStorePath(store)
		if err != nil {
			return nil, nil, &storeRefusal{cause: storeNotIdentified, data: store, err: err}
		}
		for _, name := range []string{firewall.ResolveSlot(store), firewall.ResolvePath(store), target, final} {
			if name == "/" || !filepath.IsAbs(name) {
				return nil, nil, &storeRefusal{cause: storeNotIdentified, data: store}
			}
			places = append(places, name)
		}

		if there {
			links = append(links, met...)
		}
	}
	slices.Sort(places)
	places = slices.Compact(places)

	home = firewall.ResolvePath(home)
	for _, p := range places {
		if oswall.Within(p, home) {
			return nil, nil, &storeRefusal{cause: storeHoldsIdentity, data: p}
		}
	}
	return places, links, nil
}

func hideCredentialStores(layers []oswall.Layer, stores []string) []oswall.Layer {
	if len(stores) == 0 {
		return layers
	}
	out := layers[:0:0]
	for _, l := range layers {
		if !slices.ContainsFunc(stores, func(s string) bool { return oswall.Within(s, l.Path) }) {
			out = append(out, l)
		}
	}
	for _, s := range stores {

		if info, err := os.Lstat(s); err == nil && info.Mode()&os.ModeSymlink != 0 {
			if _, serr := os.Stat(s); serr == nil {
				continue
			}
		}
		out = append(out, oswall.Mask(s))
	}
	return out
}

func foldersAboveStores(layers []oswall.Layer, stores []string) [][2]string {
	var above [][2]string
	asked := map[string]bool{}
	for _, s := range stores {

		if info, err := os.Lstat(s); err != nil || !(info.IsDir() || info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
			continue
		}
		for dir := filepath.Dir(s); dir != "/" && dir != "." && !asked[dir]; dir = filepath.Dir(dir) {
			asked[dir] = true
			if shownWritable(layers, dir) {
				above = append(above, [2]string{dir, s})
			}
		}
	}
	return above
}

func effectiveLayer(layers []oswall.Layer, path string) (oswall.Layer, bool) {
	laid := slices.Clone(layers)
	oswall.Sort(laid)
	for i := len(laid) - 1; i >= 0; i-- {
		if oswall.Within(laid[i].Path, path) {
			return laid[i], true
		}
	}
	return oswall.Layer{}, false
}

func shownWritable(layers []oswall.Layer, dir string) bool {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return false
	}
	l, ok := effectiveLayer(layers, dir)
	return ok && l.Path != dir && l.Source != "" && l.Write
}

func holdFoldersAboveStores(layers []oswall.Layer, stores []string) []oswall.Layer {
	layers, _ = heldAboveStores(layers, stores)
	return layers
}

func heldAboveStores(layers []oswall.Layer, stores []string) ([]oswall.Layer, [][2]string) {
	held := foldersAboveStores(layers, stores)
	for _, f := range held {
		layers = append(layers, oswall.Bind(f[0], true))
	}
	return layers, held
}

func linkTheShellCouldRemove(layers, open []oswall.Layer, links []storeLink, shown func(string) bool) *storeRefusal {
	for _, l := range links {
		if in, ok := effectiveLayer(layers, filepath.Dir(l.at)); !ok || in.Source == "" || !in.Write {
			continue
		}
		if to, ok := effectiveLayer(open, l.leads); ok && to.Source == "" || !ok && !shown(l.leads) {
			continue
		}
		return l.refusal()
	}
	return nil
}

func grantOverLink(layers []oswall.Layer, grants, own []string, dir string) string {
	in, ok := effectiveLayer(layers, dir)
	if !ok || in.Source == "" || !in.Write || !slices.Contains(grants, in.Path) || slices.Contains(own, in.Path) {
		return ""
	}
	named := 0
	for _, g := range grants {
		if g == in.Path {
			named++
		}
	}
	var rest []oswall.Layer
	laid := 0
	for _, l := range layers {
		if l.Path == in.Path && l.Source != "" && l.Write {
			laid++
			continue
		}
		rest = append(rest, l)
	}
	if laid > named {
		return ""
	}
	if still, ok := effectiveLayer(rest, dir); ok && still.Source != "" && still.Write {
		return ""
	}
	return in.Path
}

func storesHoldFolders(held [][2]string) (kind, category, line string) {
	var names []string
	for _, f := range held {
		names = append(names, f[0])
	}
	slices.Sort(names)
	names = slices.Compact(names)
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = strconv.Quote(name)
	}
	return "above-stores:" + strings.Join(names, "\x00"), "shell.decision", fmt.Sprintf("the shell cannot move, rename or remove these folders, because each holds one of this account's credential locations: %s. Files inside them are read and written as before. Renaming or hard-linking a file between the inside of one of these folders and a place outside it fails; mv still moves it, by copying.", strings.Join(quoted, ", "))
}

func layersInsideStores(home string, w shellWall, stores []string) [][2]string {
	if len(stores) == 0 {
		return nil
	}
	var inside [][2]string
	layers, _ := shellLayers(home, w)
	for _, l := range layers {
		if l.Source == "" {
			continue
		}
		for _, s := range stores {
			if oswall.Within(s, l.Path) {
				inside = append(inside, [2]string{l.Path, s})
				break
			}
		}
	}
	return inside
}

func storeHidesAPlace(place, store string) string {
	return fmt.Sprintf("the shell does not show %q: it lies inside the account's credential location %q, which the shell's wall hides whole", place, store)
}

type storeShown struct{ path string }

func (e *storeShown) Error() string {
	return fmt.Sprintf("it does not hide the operator credential location %q", e.path)
}

type storeOther struct{ path string }

func (e *storeOther) Error() string {
	return fmt.Sprintf("it has something at the operator credential location %q that is neither the host's own file or folder nor the mask that hides it", e.path)
}

type storeUnasked struct {
	path string
	err  error
}

func (e *storeUnasked) Unwrap() error { return e.err }

func (e *storeUnasked) Error() string {
	if e.path == "" {
		return fmt.Sprintf("it could not be asked whether it hides the account's credential locations: %v", e.err)
	}
	return fmt.Sprintf("it could not be asked whether it hides the operator credential location %q: %v", e.path, e.err)
}

func notThere(err error) bool { return err == syscall.ENOENT || err == syscall.ENOTDIR }

type storeStands int

const (
	storeAbsent storeStands = iota

	storeMasked

	storeHosts

	storeElse
)

func (s storeStands) String() string {
	return [...]string{"absent", "the mask", "the host's own", "something else"}[s]
}

var nullDevice = unix.Mkdev(1, 3)

func standsInSandbox(root, p string, host *syscall.Stat_t) (storeStands, error) {
	dir, base := filepath.Split(filepath.Clean(p))
	if base == "" || !filepath.IsAbs(dir) {
		return storeElse, syscall.EINVAL
	}
	rootFd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return storeElse, err
	}
	defer unix.Close(rootFd)
	under := strings.TrimLeft(dir, "/")
	if under == "" {
		under = "."
	}
	aboveFd, err := unix.Openat2(rootFd, under, &unix.OpenHow{Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_IN_ROOT})
	if err != nil {
		if notThere(err) {
			return storeAbsent, nil
		}
		return storeElse, err
	}
	defer unix.Close(aboveFd)
	fd, err := unix.Openat(aboveFd, base, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if notThere(err) {
			return storeAbsent, nil
		}
		return storeElse, err
	}
	defer unix.Close(fd)
	var inside unix.Stat_t
	if err := unix.Fstat(fd, &inside); err != nil {
		return storeElse, err
	}
	if uint64(host.Dev) == uint64(inside.Dev) && uint64(host.Ino) == uint64(inside.Ino) {
		return storeHosts, nil
	}
	switch host.Mode & syscall.S_IFMT {
	case syscall.S_IFREG:
		if inside.Mode&unix.S_IFMT == unix.S_IFCHR && uint64(inside.Rdev) == nullDevice {
			return storeMasked, nil
		}
	case syscall.S_IFDIR:
		if inside.Mode&unix.S_IFMT != unix.S_IFDIR {
			break
		}
		var fs unix.Statfs_t
		if err := unix.Fstatfs(fd, &fs); err != nil {
			return storeElse, err
		}
		var above unix.Stat_t
		if err := unix.Fstat(aboveFd, &above); err != nil {
			return storeElse, err
		}
		if fs.Type == unix.TMPFS_MAGIC && inside.Dev != above.Dev {
			return storeMasked, nil
		}
	}
	return storeElse, nil
}

func (h *holder) hides(stores []string) error {
	if len(stores) == 0 {
		return nil
	}
	if len(h.ns) < 4 || h.ns[3] == nil {
		return &storeUnasked{err: errors.New("the sandbox's root is not held")}
	}
	root := "/proc/self/fd/" + strconv.Itoa(int(h.ns[3].Fd()))
	var top syscall.Stat_t
	if err := syscall.Stat(root, &top); err != nil {
		return &storeUnasked{err: err}
	}
	if top.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return &storeUnasked{err: syscall.ENOTDIR}
	}
	for _, p := range stores {
		if slices.ContainsFunc(stores, func(s string) bool { return s != p && oswall.Within(s, p) }) {
			continue
		}
		var host syscall.Stat_t
		if err := syscall.Lstat(p, &host); err != nil {
			if notThere(err) {
				continue
			}
			return &storeUnasked{path: p, err: err}
		}
		if kind := host.Mode & syscall.S_IFMT; kind != syscall.S_IFDIR && kind != syscall.S_IFREG {
			continue
		}
		switch stands, err := standsInSandbox(root, p, &host); {
		case err != nil:
			return &storeUnasked{path: p, err: err}
		case stands == storeHosts:
			return &storeShown{path: p}
		case stands == storeElse:
			return &storeOther{path: p}
		}
	}
	return nil
}
