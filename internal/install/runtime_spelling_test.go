//go:build !windows

package install

import (
	"errors"
	"io/fs"
	"os"
	"testing"
)

type spelledEntry struct {
	uid  uint32
	mode fs.FileMode
}

func answerSpelled(rt, real string, tree map[string]spelledEntry) (RuntimeDirAnswer, error) {
	euid := uint32(os.Geteuid())
	owner := func(string) (uint32, error) { return euid, nil }
	resolve := func(string) (string, error) { return real, nil }
	above := func(d string) (uint32, fs.FileMode, error) {
		e, ok := tree[d]
		if !ok {
			return 0, 0, errors.New("no such entry in the test's tree: " + d)
		}
		return e.uid, e.mode, nil
	}
	return runtimeDirAnswerOf(rt, euid, owner, resolve, above)
}

func wellPlaced() map[string]spelledEntry {
	euid := uint32(os.Geteuid())
	return map[string]spelledEntry{
		"/":        {0, fs.ModeDir | 0o755},
		"/good":    {0, fs.ModeDir | 0o755},
		"/good/rt": {euid, fs.ModeDir | 0o700},
	}
}

func TestARuntimeFolderSpelledUnderAFolderOfAnotherAccountIsRefusedThoughItResolvesWellPlaced(t *testing.T) {
	euid := uint32(os.Geteuid())
	tree := wellPlaced()
	tree["/open"] = spelledEntry{euid + 1, fs.ModeDir | 0o755}
	tree["/open/rt"] = spelledEntry{euid, fs.ModeSymlink | 0o777}
	got, err := answerSpelled("/open/rt", "/good/rt", tree)
	if got != RuntimeDirExposed {
		t.Errorf("XDG_RUNTIME_DIR=/open/rt (a link to /good/rt; /open uid %d, not root, not this account %d): answer %d (%v); want %d, RuntimeDirExposed: the spelling the link is placed through can be changed by another account", euid+1, euid, got, err, RuntimeDirExposed)
	}
}

func TestARuntimeFolderSpelledAsALinkOfAnotherAccountInAStickyFolderIsRefused(t *testing.T) {
	euid := uint32(os.Geteuid())
	tree := wellPlaced()
	tree["/tmp"] = spelledEntry{0, fs.ModeDir | fs.ModeSticky | 0o777}
	tree["/tmp/rt"] = spelledEntry{euid + 1, fs.ModeSymlink | 0o777}
	got, err := answerSpelled("/tmp/rt", "/good/rt", tree)
	if got != RuntimeDirExposed {
		t.Errorf("XDG_RUNTIME_DIR=/tmp/rt (a link of uid %d in a 1777 folder, to /good/rt): answer %d (%v); want %d, RuntimeDirExposed", euid+1, got, err, RuntimeDirExposed)
	}
}

func TestTheStockRunUserSpellingIsStillTheAccountsOwn(t *testing.T) {
	euid := uint32(os.Geteuid())
	tree := map[string]spelledEntry{
		"/":              {0, fs.ModeDir | 0o755},
		"/run":           {0, fs.ModeDir | 0o755},
		"/run/user":      {0, fs.ModeDir | 0o755},
		"/run/user/1000": {euid, fs.ModeDir | 0o700},
	}
	if got, err := answerSpelled("/run/user/1000", "/run/user/1000", tree); got != RuntimeDirOwn || err != nil {
		t.Errorf("XDG_RUNTIME_DIR=/run/user/1000 (stock modes): answer %d (%v); want %d, RuntimeDirOwn", got, err, RuntimeDirOwn)
	}
}

func TestARootLinkInTheSpellingInAFolderOfRootsIsStillTheAccountsOwn(t *testing.T) {
	euid := uint32(os.Geteuid())
	tree := map[string]spelledEntry{
		"/":                  {0, fs.ModeDir | 0o755},
		"/var":               {0, fs.ModeDir | 0o755},
		"/var/run":           {0, fs.ModeSymlink | 0o777},
		"/var/run/user":      {0, fs.ModeDir | 0o755},
		"/var/run/user/1000": {euid, fs.ModeDir | 0o700},
		"/run":               {0, fs.ModeDir | 0o755},
		"/run/user":          {0, fs.ModeDir | 0o755},
		"/run/user/1000":     {euid, fs.ModeDir | 0o700},
	}
	if got, err := answerSpelled("/var/run/user/1000", "/run/user/1000", tree); got != RuntimeDirOwn || err != nil {
		t.Errorf("XDG_RUNTIME_DIR=/var/run/user/1000 (/var/run a link of root's to /run): answer %d (%v); want %d, RuntimeDirOwn", got, err, RuntimeDirOwn)
	}
}

func TestAWellSpelledLinkToARuntimeFolderUnderAFolderOpenToAllIsStillRefused(t *testing.T) {
	euid := uint32(os.Geteuid())
	tree := map[string]spelledEntry{
		"/":        {0, fs.ModeDir | 0o755},
		"/good":    {0, fs.ModeDir | 0o755},
		"/good/rt": {euid, fs.ModeSymlink | 0o777},
		"/open":    {0, fs.ModeDir | 0o777},
		"/open/rt": {euid, fs.ModeDir | 0o700},
	}
	if got, err := answerSpelled("/good/rt", "/open/rt", tree); got != RuntimeDirExposed {
		t.Errorf("XDG_RUNTIME_DIR=/good/rt (a link to /open/rt; /open 0777 not sticky): answer %d (%v); want %d, RuntimeDirExposed", got, err, RuntimeDirExposed)
	}
}

func TestAResolvedRuntimeFolderOfThisAccountOpenToAllWithoutStickyIsNotTheAccountsOwn(t *testing.T) {
	euid := uint32(os.Geteuid())
	tree := wellPlaced()
	tree["/good/rt"] = spelledEntry{euid, fs.ModeDir | 0o777}
	got, err := answerSpelled("/good/rt", "/good/rt", tree)
	if got == RuntimeDirOwn {
		t.Errorf("XDG_RUNTIME_DIR=/good/rt (this account's %d, mode 0777, not sticky): answer %d (%v), RuntimeDirOwn; want not Own: any account can write into it", euid, got, err)
	}
}

func TestAResolvedRuntimePathThatIsARegularFileOfThisAccountIsNotTheAccountsOwn(t *testing.T) {
	euid := uint32(os.Geteuid())
	tree := wellPlaced()
	tree["/good/rt"] = spelledEntry{euid, 0o600}
	got, err := answerSpelled("/good/rt", "/good/rt", tree)
	if got == RuntimeDirOwn {
		t.Errorf("XDG_RUNTIME_DIR=/good/rt (this account's %d regular file, mode 0600): answer %d (%v), RuntimeDirOwn; want not Own: it is not a directory", euid, got, err)
	}
}
