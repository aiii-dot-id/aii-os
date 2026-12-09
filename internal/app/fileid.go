package app

import (
	"errors"
	"io/fs"
	"time"
)

var errNotRegularPackage = errors.New("package entry is not a regular file")

const (
	siblingSettleMargin = 5 * time.Millisecond

	maxSiblingSettleWait = 3 * time.Second
)

type fileStamp struct {
	dev         uint64
	ino         uint64
	nlink       uint64
	size        int64
	mode        fs.FileMode
	mtimeNano   int64
	ctimeNano   int64
	ctimeGran   time.Duration
	hasIdentity bool
}

func (s fileStamp) ctimeSafeAt(verifiedAt time.Time) bool {
	if !s.hasIdentity || s.ctimeNano <= 0 || s.ctimeGran <= 0 {
		return false
	}
	ctime := time.Unix(0, s.ctimeNano)
	return verifiedAt.Sub(ctime) > s.ctimeGran
}

func (s fileStamp) settledForReadAt(t time.Time) bool {
	if !s.hasIdentity || s.ctimeNano <= 0 {
		return false
	}
	if s.ctimeGran <= 0 {
		return !time.Unix(0, s.ctimeNano).After(t)
	}
	return s.ctimeSafeAt(t)
}

func (s fileStamp) unknownGranSettleWait(now time.Time) (time.Duration, bool) {
	if !s.hasIdentity || s.ctimeNano <= 0 {
		return 0, false
	}
	ctime := time.Unix(0, s.ctimeNano)
	if !ctime.After(now) {
		return 0, true
	}
	wait := ctime.Sub(now) + siblingSettleMargin
	if wait > maxSiblingSettleWait {
		return 0, false
	}
	return wait, true
}

func (s fileStamp) ctimeSafeWait(now time.Time) (time.Duration, bool) {
	if !s.hasIdentity || s.ctimeNano <= 0 || s.ctimeGran <= 0 {
		return 0, false
	}
	ctime := time.Unix(0, s.ctimeNano)
	elapsed := now.Sub(ctime)
	if elapsed > s.ctimeGran {
		return 0, true
	}
	wait := s.ctimeGran - elapsed + siblingSettleMargin
	if wait > maxSiblingSettleWait {
		return 0, false
	}
	return wait, true
}
