package firewall

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const floorWithTheSandboxOn = `## Your Walls

Your substrate files are protected. These are facts of your architecture — enforced below you, not rules you obey:

- **ledger.jsonl** — The ledger is your continuity record — tampering breaks your own chain.
- **identity.sec** — Your private key is your identity — reading it would let anyone become you.
- **aii.db** — Your database is a projection of the ledger — modifying it desyncs you from your own history.
- **config.json** — Your configuration is operator-controlled — it holds credentials that are not yours.
- **providers.json** — The provider registry holds your operator's API keys.

Your structured file tools reach only your home directory and granted roots; paths outside fail.
`

// THE FLOOR IS UNCHANGED WHILE THE SANDBOX IS ON. The operator's switch
// (SetBoundary) adds a sentence the floor says only while the boundary is
// off. An identity whose sandbox is on reads the bytes it always read: a
// policy never switched, and one switched off and back on.
func TestTheFloorIsByteIdenticalWhileTheSandboxIsOn(t *testing.T) {
	p := DefaultPolicy()
	if got := p.LocalFloor(); got != floorWithTheSandboxOn {
		t.Fatalf("the floor with the sandbox on moved:\n%s\nwant:\n%s", got, floorWithTheSandboxOn)
	}
	if !p.Boundary() {
		t.Fatal("a policy nobody switched holds the boundary")
	}
	p.SetBoundary(false)
	p.SetBoundary(true)
	if got := p.LocalFloor(); got != floorWithTheSandboxOn || !p.Boundary() {
		t.Fatalf("switched off and back on, the floor is the one it was:\n%s", got)
	}
}

func TestTheFloorSaysWhenTheSandboxIsOffAndListsThePlacesAsWhatTheyAre(t *testing.T) {
	p := DefaultPolicy()
	data := "/home/example/data"
	place := &Rule{ID: "sub.data", Kind: KindSubstrate, Path: data, Reason: "The host keeps this directory.", Enforced: true}
	p.SetPlaces([]*Rule{place})
	on := p.LocalFloor()

	p.SetBoundary(false)
	if p.Boundary() {
		t.Fatal("the boundary is off once the operator switches it off")
	}
	off := p.LocalFloor()
	for _, never := range []string{"paths outside fail", "rooted at your home directory", "Your Walls", "protected", "enforced", "walls above hold", "written in full"} {
		if strings.Contains(off, never) {
			t.Errorf("with the sandbox off the floor still says %q:\n%s", never, off)
		}
	}
	if strings.Count(off, BoundaryLifted) != 1 || strings.Count(off, PlacesLifted) != 1 {
		t.Fatalf("the floor says once that the sandbox is off, under the list's own heading:\n%s", off)
	}
	heading := "## Your Walls\n\nYour substrate files are protected. These are facts of your architecture — enforced below you, not rules you obey:\n\n"
	want := strings.Replace(strings.Replace(on, heading, PlacesLifted, 1), "Your structured file tools reach only your home directory and granted roots; paths outside fail.", BoundaryLifted, 1)
	if off != want || !strings.Contains(off, "- **data** — The host keeps this directory.") {
		t.Fatalf("the heading and the sentence change, and the list stays as it was:\n%s\nwant:\n%s", off, want)
	}
	for _, path := range []string{"/elsewhere/ledger.jsonl", "/elsewhere/identity.sec", "/elsewhere/aii.db", "/elsewhere/config.json", "/elsewhere/providers.json", data + "/credentials/k.key"} {
		if v := p.Check("read", path); v.Allowed {
			t.Errorf("%s: the policy a plugin's files are held to still names it with the sandbox off", path)
		}
	}
	if !holds(p.Covered(data + "/credentials/k.key")) {
		t.Error("the policy still names a place with the sandbox off")
	}
	if len(enforcedNames(p)) != len(enforcedNames(DefaultPolicy())) {
		t.Error("the switch moves no name")
	}

	p.SetPlaces([]*Rule{place, {ID: "sub.plugins", Kind: KindSubstrate, Path: "/home/example/plugins", Reason: "r", Enforced: true}})
	if p.Boundary() || !strings.Contains(p.LocalFloor(), BoundaryLifted) {
		t.Fatal("a change of places leaves the operator's switch where it was")
	}
	for _, banned := range []string{"you must not", "never read", "do not read", "you cannot read", "do not write"} {
		if strings.Contains(BoundaryLifted+PlacesLifted, banned) {
			t.Errorf("the sentence carries the command form %q: walls are facts", banned)
		}
	}
}

// A PLACE THE FLOOR MUST NOT CALL BY ITS OWN NAME IS CALLED WHAT IT IS.
// The floor shows a place by its last element, and for another identity's
// slot that is the other identity's slot name, which this identity has no
// business being told. Such a rule says what it is shown as, and every
// rule shown alike for one reason is one line. It is kept exactly as any
// place is.
func TestTheFloorCallsAPlaceWhatItIsShownAs(t *testing.T) {
	const reason = "Another identity's slot on this account."
	p := DefaultPolicy()
	p.SetPlaces([]*Rule{
		{ID: "sub.identity", Kind: KindSubstrate, Path: "/home/example/.aii/identity-2", Shown: "other identities' slots", Reason: reason, Enforced: true},
		{ID: "sub.identity", Kind: KindSubstrate, Path: "/srv/ids/identity-9", Shown: "other identities' slots", Reason: reason, Enforced: true},
		{ID: "sub.data", Kind: KindSubstrate, Path: "/home/example/data", Reason: "The host keeps this directory.", Enforced: true},
	})
	floor := p.LocalFloor()
	if strings.Count(floor, "- **other identities' slots** — "+reason) != 1 || strings.Contains(floor, "identity-2") || strings.Contains(floor, "identity-9") {
		t.Fatalf("the floor says the slots once, as what they are, and names neither:\n%s", floor)
	}
	if !strings.Contains(floor, "- **data** — The host keeps this directory.") {
		t.Fatalf("a place with nothing to hide is still called by its last element:\n%s", floor)
	}
	if got := id(p.Covered("/srv/ids/identity-9/data/credentials/k.key")); got != "sub.identity" {
		t.Fatalf("a place shown under another name is kept like any place: %q", got)
	}
}

// A PLACE MAY BE A STEM, MAY BE KEPT ONLY WHILE THE SANDBOX IS OFF, AND
// MAY BE OPEN TO READING. A stem is every entry beside its path whose name
// begins as the path's last element does, and all that is in one: the way
// a staged update or a temporary extraction is kept, whose name the host
// begins and the system finishes. A place kept only while the sandbox is
// off is kept like any other, and a grant is not held to it. A place open
// to reading is kept from every door but read, grep and ls.
func TestAPlaceMayBeAStemAnOuterOneAndOpenToReading(t *testing.T) {
	p := DefaultPolicy()
	p.SetPlaces([]*Rule{
		{ID: "sub.temp", Kind: KindSubstrate, Path: "/srv/tmp/aii-plugin-", Stem: true, Outer: true, Reason: "r", Enforced: true},
		{ID: "sub.logs", Kind: KindSubstrate, Path: "/srv/log/aii", ReadOpen: true, Outer: true, Reason: "r", Enforced: true},
		{ID: "sub.data", Kind: KindSubstrate, Path: "/home/example/data", Reason: "r", Enforced: true},
	})
	for path, kept := range map[string]bool{
		"/srv/tmp/aii-plugin-org.example-123":          true,
		"/srv/tmp/aii-plugin-org.example-123/artifact": true,
		"/srv/tmp/aii-plugin-":                         true,
		"/srv/tmp/AII-Plugin-x":                        true,
		"/srv/tmp/aii-plug":                            false,
		"/srv/tmp/aii-section-x":                       false,
		"/srv/tmp":                                     false,
		"/srv/tmp/work/aii-plugin-x":                   false,
	} {
		if got := holds(p.Covered(path)); got != kept {
			t.Errorf("stem: Covered(%s) = %v, want %v", path, got, kept)
		}
	}
	log := "/srv/log/aii/aii.log"
	for _, tool := range []string{"read", "grep", "ls"} {
		if holds(p.CoveredFor(tool, log)) || !p.Check(tool, log).Allowed {
			t.Errorf("%s may open a place that is open to reading", tool)
		}
	}
	for _, tool := range []string{"write", "edit", "shell", "org.example.reader fs.read", ""} {
		if !holds(p.CoveredFor(tool, log)) || p.Check(tool, log).Allowed {
			t.Errorf("the door %q is held by a place that is open to reading only", tool)
		}
	}
	if !holds(p.Covered(log)) {
		t.Error("a door with no name is held by every place")
	}
	if !holds(p.CoveredFor("read", "/home/example/data/credentials/k.key")) {
		t.Error("a place that is not open to reading is kept from read")
	}
	if got := p.Places(); len(got) != 1 || got[0] != ResolvePath("/home/example/data") {
		t.Errorf("a grant is held to the identity's own places alone: %v", got)
	}
	if got := p.Kept(); len(got) != 3 {
		t.Errorf("every place the floor keeps now: %v", got)
	}
}

// THE FLOOR SAYS WHEN THE PLACES BESIDE THE HOME COULD NOT BE NAMED, AND
// ONLY THEN. With the
// sandbox off, a naming that could not name them publishes its list with
// that outcome, and the floor says the list is short. A naming that then
// succeeds with the same paths is a change of the floor, and clears it.
// With the sandbox on nothing is said: the list refuses there.
func TestTheFloorSaysWhenThePlacesBesideTheHomeCouldNotBeNamed(t *testing.T) {
	p := DefaultPolicy()
	place := &Rule{ID: "sub.data", Kind: KindSubstrate, Path: "/home/example/data", Reason: "The host keeps this directory.", Enforced: true}
	if !publishNamed(p, []*Rule{place}, true) {
		t.Fatal("a first naming is a change of the floor")
	}
	if strings.Contains(p.LocalFloor(), PlacesUnnamed) {
		t.Fatalf("with the sandbox on the floor says nothing of an unnamed place:\n%s", p.LocalFloor())
	}
	p.SetBoundary(false)
	off := p.LocalFloor()
	if strings.Count(off, PlacesUnnamed) != 1 || strings.Index(off, PlacesUnnamed) > strings.Index(off, BoundaryLifted) ||
		strings.Index(off, PlacesUnnamed) < strings.Index(off, "- **data**") {
		t.Fatalf("with the sandbox off the floor says once, after the list and before the sandbox sentence, that the list is short:\n%s", off)
	}
	if publishNamed(p, []*Rule{place}, true) {
		t.Fatal("the same places with the same outcome are no change of the floor")
	}
	if !publishNamed(p, []*Rule{place}, false) {
		t.Fatal("a naming that succeeds with the same paths is a change of the floor")
	}
	if strings.Contains(p.LocalFloor(), PlacesUnnamed) {
		t.Fatalf("a naming that succeeded clears the sentence:\n%s", p.LocalFloor())
	}
	for _, banned := range []string{"you must not", "never read", "do not read", "you cannot read", "do not write", "refused", "enforced"} {
		if strings.Contains(PlacesUnnamed, banned) {
			t.Errorf("the sentence carries %q: it reports what the host knows and claims no enforcement", banned)
		}
	}
}

// OVERLAPPING PUBLICATIONS EACH SAY TRULY WHETHER THEY CHANGED THE FLOOR.
// Publishers of the same paths with
// opposite outcomes run at once. Each change of the outcome is reported by
// the call that made it, so, from a naming that succeeded, the changes to
// "unnamed" and back alternate: as many back as to, or one more to when
// the policy ends unnamed. A call that took the outcome it replaced
// outside the lock that publishes could report no change while it cleared
// the warning, and the floor would keep saying the list is short.
func TestOverlappingPublicationsEachSayWhetherTheyChangedTheFloor(t *testing.T) {
	p := DefaultPolicy()
	place := &Rule{ID: "sub.data", Kind: KindSubstrate, Path: "/home/example/data", Reason: "The host keeps this directory.", Enforced: true}
	publishNamed(p, []*Rule{place}, false)
	p.SetBoundary(false)
	var toUnnamed, toNamed atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		unnamed := g%2 == 0
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 250; i++ {
				if publishNamed(p, []*Rule{place}, unnamed) {
					if unnamed {
						toUnnamed.Add(1)
					} else {
						toNamed.Add(1)
					}
				}
				if i%8 == 0 {
					runtime.Gosched()
				}
			}
		}()
	}
	wg.Wait()
	p.mu.RLock()
	final := p.outerUnnamed != Named
	p.mu.RUnlock()
	want := toNamed.Load()
	if final {
		want++
	}
	if toUnnamed.Load() != want {
		t.Fatalf("the changes reported do not account for the end: %d to unnamed, %d back, the policy ends unnamed=%v", toUnnamed.Load(), toNamed.Load(), final)
	}
	if has := strings.Contains(p.LocalFloor(), PlacesUnnamed); has != final {
		t.Fatalf("the floor says the list is short=%v while the policy is unnamed=%v", has, final)
	}
}

// publishNamed is one naming of places begun and published at once, with
// unnamed its outcome; it reports whether the floor changed.
func publishNamed(p *Policy, places []*Rule, unnamed bool) bool {
	n := p.BeginNaming()
	n.Places, n.Lifted = places, p.Lifted()
	n.Classify(Named)
	if unnamed {
		n.Classify(UnnamedProviderTable)
	}
	changed, _ := p.Publish(n)
	return changed
}

// A NAMING THAT BEGAN EARLIER IS NOT PUBLISHED OVER ONE THAT BEGAN LATER.
// Namings run off the policy's lock, so the one that looked first can end
// last. Its places are older than the ones in force: it is dropped, says it
// was not published, and changes nothing, outcome included.
func TestANamingThatBeganEarlierIsNotPublishedOverALaterOne(t *testing.T) {
	p := DefaultPolicy()
	base := ResolvePath(t.TempDir())
	oldPath := filepath.Join(base, "old")
	newPath := filepath.Join(base, "new")
	older, newer := p.BeginNaming(), p.BeginNaming()
	older.Places = []*Rule{{ID: "sub.old", Kind: KindSubstrate, Path: oldPath, Reason: "kept", Enforced: true}}
	older.Classify(UnnamedProviderTable)
	newer.Places = []*Rule{{ID: "sub.new", Kind: KindSubstrate, Path: newPath, Reason: "kept", Enforced: true}}
	newer.Classify(Named)
	if changed, published := p.Publish(newer); !changed || !published {
		t.Fatalf("the later naming, published first: changed=%v published=%v", changed, published)
	}
	if changed, published := p.Publish(older); changed || published {
		t.Fatalf("the earlier naming, ending last, was published over the later one: changed=%v published=%v", changed, published)
	}
	if kept := p.Kept(); len(kept) != 1 || kept[0] != newPath {
		t.Fatalf("the places in force are %v, want only the later naming's", kept)
	}
	p.mu.RLock()
	unnamed := p.outerUnnamed
	p.mu.RUnlock()
	if unnamed != Named {
		t.Fatal("the dropped naming's outcome was published")
	}
}

// A CHANGE OF CLASS IS A CHANGE OF THE FLOOR. A naming that
// could not check the provider table, then one that could not check the
// machine service's link and stores, with the same paths, has changed what
// the floor knows: the second must say so, so the floor is drawn again.
func TestAChangeOfUnnamedClassWithTheSamePathsIsAChange(t *testing.T) {
	p := DefaultPolicy()
	place := &Rule{ID: "sub.data", Kind: KindSubstrate, Path: "/home/example/data", Reason: "kept", Enforced: true}
	for i, class := range []UnnamedClass{UnnamedProviderTable, UnnamedMachineService} {
		n := p.BeginNaming()
		n.Places, n.Lifted = []*Rule{place}, p.Lifted()
		n.Classify(class)
		if changed, published := p.Publish(n); !changed || !published {
			t.Fatalf("naming %d (%s): changed=%v published=%v, want both", i, class.Label(), changed, published)
		}
	}
}

// A NAMING MADE FOR A BOUNDARY THAT HAS MOVED IS NOT PUBLISHED.
// A naming begun while the boundary was up names no place beside
// the home; if the boundary lifts while it is on its way, its list would
// leave the doors without those places. It is dropped, and the places the
// move published with the boundary stay in force.
func TestANamingMadeForABoundaryThatHasMovedIsNotPublished(t *testing.T) {
	p := DefaultPolicy()
	own := &Rule{ID: "sub.data", Kind: KindSubstrate, Path: "/home/example/data", Reason: "kept", Enforced: true}
	beside := &Rule{ID: "sub.borrowed", Kind: KindSubstrate, Path: "/home/example/outer/token.json", Reason: "kept", Enforced: true, Outer: true}
	stale := p.BeginNaming()
	stale.Places, stale.Lifted = []*Rule{own}, false
	stale.Classify(Named)
	move := p.BeginNaming()
	move.Places, move.Lifted = []*Rule{own, beside}, true
	move.Classify(Named)
	if _, published := p.PublishMoving(move); !published || !p.Lifted() {
		t.Fatalf("the move: published=%v lifted=%v, want both", published, p.Lifted())
	}
	// A stale naming that took its ticket after the move's is still
	// refused for its boundary, not only for its order.
	late := p.BeginNaming()
	late.Places, late.Lifted = []*Rule{own}, false
	late.Classify(Named)
	for name, n := range map[string]Naming{"earlier": stale, "later": late} {
		if changed, published := p.Publish(n); changed || published {
			t.Errorf("the %s naming made for a raised boundary was published under a lifted one: changed=%v published=%v", name, changed, published)
		}
	}
	if kept := p.Kept(); len(kept) != 2 {
		t.Fatalf("the places in force are %v, want the move's two", kept)
	}
}

// THE BOUNDARY'S MOVE STANDS OVER A NAMING BEGUN WHILE IT WAS ON ITS WAY.
// A move begins, a plain naming begins after it and publishes first; the
// move must still publish its places with its boundary, or the boundary
// would lift over a list named for a raised one. The plain naming, made
// for the old boundary, is not in force after the move.
func TestTheBoundarysMoveStandsOverANamingBegunWhileItWasOnItsWay(t *testing.T) {
	p := DefaultPolicy()
	own := &Rule{ID: "sub.data", Kind: KindSubstrate, Path: "/home/example/data", Reason: "kept", Enforced: true}
	beside := &Rule{ID: "sub.borrowed", Kind: KindSubstrate, Path: "/home/example/outer/token.json", Reason: "kept", Enforced: true, Outer: true}
	move := p.BeginNaming()
	move.Places, move.Lifted = []*Rule{own, beside}, true
	move.Classify(Named)
	plain := p.BeginNaming()
	plain.Places, plain.Lifted = []*Rule{own}, p.Lifted()
	plain.Classify(Named)
	if _, published := p.Publish(plain); !published {
		t.Fatal("rig: the plain naming, alone, is published")
	}
	if _, published := p.PublishMoving(move); !published || !p.Lifted() {
		t.Fatalf("the move begun first and published last: published=%v lifted=%v, want both", published, p.Lifted())
	}
	if kept := p.Kept(); len(kept) != 2 {
		t.Fatalf("the places in force are %v, want the move's two", kept)
	}
}
