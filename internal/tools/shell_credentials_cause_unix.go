//go:build (darwin && !ios) || (linux && !android)

package tools

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type storeCause string

const (
	storeHoldsIdentity storeCause = "store-holds-the-identity"

	storeNoAccount storeCause = "no-account-entry"

	storeOtherAccount storeCause = "another-accounts-entry"

	storeNoHome storeCause = "no-absolute-home"

	storeOverrideNotAbsolute storeCause = "override-not-absolute"

	storeNotAbsolute storeCause = "store-not-absolute"

	storeNotIdentified storeCause = "store-not-identified"

	storeLinkRemovable storeCause = "link-the-shell-could-remove"

	storeUnclassified storeCause = "unclassified"
)

type storeRefusal struct {
	cause storeCause
	data  string
	err   error
}

func (e *storeRefusal) Unwrap() error { return e.err }

func (e *storeRefusal) Error() string {
	switch e.cause {
	case storeHoldsIdentity:
		return fmt.Sprintf("the operator credential location %q holds the identity's own folder", e.data)
	case storeNoAccount:
		return fmt.Sprintf("resolve the shell account: %v", e.err)
	case storeOtherAccount:
		return "account lookup did not return the shell account"
	case storeNoHome:
		return "the shell account has no usable absolute home"
	case storeOverrideNotAbsolute:
		return e.data + " does not name an absolute credential location"
	case storeNotAbsolute:
		return fmt.Sprintf("invalid operator credential location %q", e.data)
	case storeNotIdentified:
		if e.err != nil {
			return e.err.Error()
		}
		return fmt.Sprintf("cannot identify the operator credential location %q", e.data)
	case storeLinkRemovable:

		switch f := strings.Split(e.data, "\x00"); len(f) {
		case 5:
			return fmt.Sprintf(storeLinkAboveSaid, f[0], f[1], f[2], f[3]) + fmt.Sprintf(storeLinkGrantCure, f[4])
		case 4:
			return fmt.Sprintf(storeLinkAboveSaid, f[0], f[1], f[2], f[3]) + storeLinkNoOtherCure
		case 3:
			return fmt.Sprintf(storeLinkSaid, f[0], f[1], f[1], f[0]) + fmt.Sprintf(storeLinkGrantCure, f[2])
		}
		link, target, _ := strings.Cut(e.data, "\x00")
		return fmt.Sprintf(storeLinkSaid, link, target, target, link) + storeLinkNoOtherCure
	}
	if e.err != nil {
		return e.err.Error()
	}
	return "the account's credential stores could not be named"
}

const storeRefusalSaid = "the shell did not run: the account's credential stores could not be identified, and the shell runs only with them hidden: "

func (e *storeRefusal) told() string {
	if e.cause == storeLinkRemovable {

		return e.Error()
	}
	said := storeRefusalSaid + e.Error()
	if step := e.nextStep(runtime.GOOS); step != "" {
		said += ". " + step
	}
	return said
}

func (e *storeRefusal) nextStep(goos string) string {
	switch e.cause {
	case storeHoldsIdentity:
		return fmt.Sprintf("Move the identity's folder out of %s, or unset the variable that names %s.", e.data, e.data)
	case storeOverrideNotAbsolute:
		return fmt.Sprintf("Set %s to an absolute path, or unset it.", e.data)
	case storeNotAbsolute:
		return "A credential location may not be the root folder or a relative path: check the account's home and the variables that name credential locations, then start the identity again."
	case storeNotIdentified:
		return fmt.Sprintf("Fix what keeps this account from following %s to the folder it names (a link loop, or a folder it cannot read), then start the identity again.", e.data)
	}
	if goos != "linux" {
		return ""
	}
	switch e.cause {
	case storeNoAccount:
		var unknown user.UnknownUserIdError
		if errors.As(e.err, &unknown) {
			return "This account (uid " + e.data + ") " + passwdNoEntrySaid
		}
	case storeOtherAccount:
		return "Check this account's entry in /etc/passwd, then start the identity again."
	case storeNoHome:
		return passwdNoHomeStep
	}
	return ""
}

const storeLinkSaid = "the shell did not run: the credential location %s is a link to %s, and the shell may change the folder that link is in, so one command could remove or rename the link and the next could read %s. To fix it, put a real folder at %s in place of the link"

const storeLinkAboveSaid = "the shell did not run: the folder %[1]s, on the way to the credential location %[2]s, is a link to %[3]s, and the shell may change the folder that link is in, so one command could remove or rename the link and the next could read %[4]s. To fix it, put a real folder at %[1]s in place of the link"

const (
	storeLinkNoOtherCure = "."
	storeLinkGrantCure   = ", or stop granting the shell the folder %s."
)

func storeLinkRefusal(link, target string) *storeRefusal {
	return &storeRefusal{cause: storeLinkRemovable, data: link + "\x00" + target}
}

func storeLinkAboveRefusal(link, store, target, leads string) *storeRefusal {
	return &storeRefusal{cause: storeLinkRemovable, data: strings.Join([]string{link, store, target, leads}, "\x00")}
}

func (e *storeRefusal) withGrant(grant string) *storeRefusal {
	if e == nil || e.cause != storeLinkRemovable || grant == "" {
		return e
	}
	return &storeRefusal{cause: e.cause, data: e.data + "\x00" + grant, err: e.err}
}

func (l storeLink) refusal() *storeRefusal {
	if l.own {
		return storeLinkRefusal(l.at, l.target)
	}
	return storeLinkAboveRefusal(l.at, l.store, l.target, l.leads)
}

func (e *storeRefusal) saidWhole() (code string, whole bool) {
	return ReasonShellCredentialLocationLink, e.cause == storeLinkRemovable
}

type storeLink struct {
	at, target string

	leads string

	store string
	own   bool
}

const storeLinkBound = 40

func walkStorePath(path string) (final string, there bool, links []storeLink, err error) {
	final, there, at, err := walkLinks(path, storeLinkBound)
	if err != nil {
		return "", false, nil, err
	}
	for _, m := range at {
		target, _, _, err := walkLinks(m.name, storeLinkBound)
		if err != nil {
			return "", false, nil, err
		}
		links = append(links, storeLink{at: m.name, target: target, leads: final, store: path, own: m.own})
	}
	return final, there, links, nil
}

type linkMet struct {
	name string
	own  bool
}

func walkLinks(path string, bound int) (final string, there bool, at []linkMet, err error) {
	rest := strings.Split(path, "/")
	cur := "/"

	named := len(rest)
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]

		own := false
		if len(rest) < named {
			named = len(rest)
			own = !slices.ContainsFunc(rest, func(n string) bool { return n != "" && n != "." })
		}
		switch name {
		case "", ".":
			continue
		case "..":

			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		info, err := os.Lstat(next)
		if err != nil {
			if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
				return filepath.Join(append([]string{next}, rest...)...), false, at, nil
			}
			return "", false, nil, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			cur = next
			continue
		}
		if bound--; bound < 0 {
			return "", false, nil, &os.PathError{Op: "readlink", Path: next, Err: syscall.ELOOP}
		}
		to, err := os.Readlink(next)
		if err != nil {
			return "", false, nil, err
		}
		at = append(at, linkMet{name: next, own: own})

		if strings.HasPrefix(to, "/") {
			cur = "/"
		}
		rest = append(strings.Split(to, "/"), rest...)
	}
	return cur, true, at, nil
}

func (e *storeRefusal) key() string { return "stores:" + string(e.cause) + "\x00" + e.data }

type toldOnce struct {
	mu   sync.Mutex
	told map[string]bool
}

func (o *toldOnce) tell(key, category, line string) {
	o.mu.Lock()
	told := o.told[key]
	if o.told == nil {
		o.told = map[string]bool{}
	}
	o.told[key] = true
	o.mu.Unlock()
	if !told {
		logsink.Warn(category, "%s", line)
	}
}

var storesTold toldOnce

func tellStoreRefusal(err error) {
	var e *storeRefusal
	if !errors.As(err, &e) {
		e = &storeRefusal{cause: storeUnclassified, err: err}
	}
	storesTold.tell(e.key(), "shell.refusal", e.told())
}
