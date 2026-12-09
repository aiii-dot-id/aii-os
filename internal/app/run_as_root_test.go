package app

import (
	"runtime"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/store"
)

// runsAsRootIs pins the answer to the wall's question for one test.
func runsAsRootIs(t *testing.T, root bool) {
	prev := runsAsRoot
	runsAsRoot = func() bool { return root }
	t.Cleanup(func() { runsAsRoot = prev })
}

// runAsRootNotices counts the notice's rows and its pending rows.
func runAsRootNotices(t *testing.T, st *store.Store) (rows, pending int, said string) {
	t.Helper()
	page, err := st.Notices(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range page.Rows {
		if n.ID == runAsRootNotice {
			rows++
			said = n.Content
		}
	}
	waiting, err := st.PendingNotices()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range waiting {
		if n.ID == runAsRootNotice {
			pending++
		}
	}
	return rows, pending, said
}

// run as root on Linux, the operator is told once. A boot under SAFE
// writes nothing and does not use the notice up; the next boot writes it;
// once the page has taken it, a later boot writes nothing new.
func TestAnIdentityRunAsRootTellsItsOperatorOnce(t *testing.T) {
	runsAsRootIs(t, true)
	st, err := store.NewMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	a := &App{store: st}

	a.mode.mu.Lock()
	a.mode.mode, a.mode.reason = ModeSafe, "a test's SAFE"
	a.mode.mu.Unlock()
	a.remindRunAsRoot()
	if rows, _, _ := runAsRootNotices(t, st); rows != 0 {
		t.Fatalf("a boot under SAFE wrote the notice (%d rows)", rows)
	}
	a.mode.mu.Lock()
	a.mode.mode, a.mode.reason = ModeNormal, ""
	a.mode.mu.Unlock()

	a.remindRunAsRoot()
	rows, pending, said := runAsRootNotices(t, st)
	if runtime.GOOS != "linux" {
		if rows != 0 {
			t.Fatalf("off Linux, where root keeps the wall, the notice was written (%d rows)", rows)
		}
		return
	}
	if rows != 1 || pending != 1 || said != runAsRootSaid {
		t.Fatalf("THE OPERATOR OF AN IDENTITY RUN AS ROOT WAS NOT TOLD: %d rows, %d pending, %q", rows, pending, said)
	}

	d, err := st.ClaimForPage(runAsRootNotice)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkDispatchDelivered(d, "page"); err != nil {
		t.Fatal(err)
	}
	a.remindRunAsRoot()
	if rows, pending, _ := runAsRootNotices(t, st); rows != 1 || pending != 0 {
		t.Fatalf("a later boot told the operator again: %d rows, %d pending", rows, pending)
	}
}

// An identity run as an ordinary account keeps the wall: no notice.
func TestAnIdentityRunAsAnOrdinaryAccountIsNotTold(t *testing.T) {
	runsAsRootIs(t, false)
	st, err := store.NewMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	(&App{store: st}).remindRunAsRoot()
	if rows, _, _ := runAsRootNotices(t, st); rows != 0 {
		t.Fatalf("an identity run as an ordinary account was told it runs as root (%d rows)", rows)
	}
}
