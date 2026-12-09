//go:build !windows

package install

import (
	"io/fs"
	"os"
	"testing"
)

func TestARouteOpenToAllOnlyInsideALinkTargetIsUnseenByTheAnswer(t *testing.T) {
	euid := uint32(os.Geteuid())
	tree := map[string]spelledEntry{
		"/":        {0, fs.ModeDir | 0o755},
		"/sec":     {0, fs.ModeDir | 0o755},
		"/sec/rt":  {0, fs.ModeSymlink | 0o777},
		"/open":    {0, fs.ModeDir | 0o777},
		"/open/l2": {0, fs.ModeSymlink | 0o777},
		"/fin":     {0, fs.ModeDir | 0o755},
		"/fin/rt":  {euid, fs.ModeDir | 0o700},
	}
	if got, err := answerSpelled("/sec/rt", "/fin/rt", tree); got != RuntimeDirOwn || err != nil {
		t.Errorf("XDG_RUNTIME_DIR=/sec/rt (root's link -> /open/l2, /open root's 0777 not sticky, -> /fin/rt this account's 700): answer %d (%v); want %d, RuntimeDirOwn: the answer holds no link's target, so its safety rests on the use being carried", got, err, RuntimeDirOwn)
	}
}
