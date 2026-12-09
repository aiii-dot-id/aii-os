//go:build (linux && !android) || (darwin && !ios) || windows

package machine

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

// The identity's disk floor crosses the link: sent
// only to a service that says it reads it, judged by the service at write
// time, kept with a pending job, and harmless to older builds either way.

// need022 is NeedParams as 0.2.2 shipped it: the members a service of that
// build reads, and no other.
type need022 struct {
	Plugin  string                 `json:"plugin"`
	Works   []pluginhost.StoreWork `json:"works"`
	Adopt   pluginhost.Adoption    `json:"adopt"`
	Damaged []string               `json:"damaged,omitempty"`
	Retry   bool                   `json:"retry,omitempty"`
}

// The hazard the capability name exists for: a 0.2.2 service reads a need
// strictly, so one that names the floor is refused whole. One that does not
// name it reads.
func TestAnOlderServiceRefusesANeedThatNamesTheFloor(t *testing.T) {
	floor := pluginhost.DiskFloor{Percent: 15, CapBytes: 2 << 30}
	with, _ := json.Marshal(NeedParams{Plugin: "org.example.p", DiskFloor: &floor})
	var old need022
	if err := decodeStrict(with, &old); err == nil {
		t.Fatalf("a 0.2.2 service read a need that names the floor: %s", with)
	}
	without, _ := json.Marshal(needFor(Speaks{Messages: []string{MsgNeed}}, NeedParams{Plugin: "org.example.p", DiskFloor: &floor}))
	if err := decodeStrict(without, &old); err != nil {
		t.Fatalf("the need sent to a service that does not name the floor: %s: %v", without, err)
	}
}

// The identity sends its floor only to a service that names it.
func TestANewIdentitySendsNoFloorToAServiceThatDoesNotSpeakIt(t *testing.T) {
	floor := pluginhost.DiskFloor{Percent: 5}
	p := NeedParams{Plugin: "org.example.p", DiskFloor: &floor}
	older := speaks()
	older.Messages = slices.DeleteFunc(older.Messages, func(m string) bool { return m == MsgNeedDiskFloor })
	if got := needFor(older, p); got.DiskFloor != nil {
		t.Fatalf("a service that does not name the floor was sent it: %+v", got.DiskFloor)
	}
	if got := needFor(speaks(), p); got.DiskFloor == nil || *got.DiskFloor != floor {
		t.Fatalf("a service that names the floor was sent %+v, want %+v", got.DiskFloor, floor)
	}
	if p.DiskFloor == nil {
		t.Fatal("needFor changed the caller's need")
	}
}

// An identity of 0.2.2 reads a hello that names the floor, and its own
// needs are covered as before: the name is one more string in a list it
// reads with json.Unmarshal, as handshakeOn does.
func TestAnOlderIdentityTakesAHelloThatNamesTheFloor(t *testing.T) {
	raw, _ := json.Marshal(helloParams{Service: "svc", Nonce: "n", Speaks: speaks(), Build: Self()})
	var hello struct {
		Service string `json:"service"`
		Nonce   string `json:"nonce"`
		Speaks  struct {
			Messages []string `json:"messages"`
			Frames   []string `json:"frames"`
		} `json:"speaks"`
		Build Build `json:"build"`
	}
	if err := json.Unmarshal(raw, &hello); err != nil || hello.Nonce == "" || hello.Service == "" {
		t.Fatalf("a 0.2.2 identity's read of the hello: %v (%s)", err, raw)
	}
	s := Speaks{Messages: hello.Speaks.Messages, Frames: hello.Speaks.Frames}
	if !slices.Contains(s.Messages, MsgNeedDiskFloor) {
		t.Fatalf("the hello does not name the floor: %s", raw)
	}
	for _, needs := range [][]string{StoreMessages, {MsgStatus}, {MsgStorePlace}, {MsgForget}, {MsgUpdateForce}} {
		if m := covers(s, "a 0.2.2 needer", needs, Build{}, Build{}); m != nil {
			t.Fatalf("a 0.2.2 needer of %v is refused by the hello: %v", needs, m)
		}
	}
}

// smallVolume is a 1 GiB volume with all of it free: under the default
// floor (15%, about 154 MB) a small model fits; under a whole-volume share
// nothing does.
func smallVolume(string) (int64, int64, error) { return 1 << 30, 1 << 30, nil }

var wholeVolume = pluginhost.DiskFloor{Percent: 100, CapBytes: 1 << 40}

// A need with no floor (an older identity's, or one sent to an older
// service) is judged by the defaults.
func TestAServiceGivenNoFloorJudgesByTheDefaults(t *testing.T) {
	slot := slotIn(t, t.TempDir(), "identity-a")
	f := newFetches()
	r := newStoreRig(t, "", f, Options{store: storeOptions{freeDisk: smallVolume}})
	l := r.link(newKey(t), slot)
	need := NeedParams{Plugin: "org.example.room", Works: []pluginhost.StoreWork{viewWork(f.model("room.bin", []byte("fits under the default floor")))}}
	l.needUntil(need, NeedPresent, 10*time.Second)
}

// A need with a floor is judged by it at write time: a share of the whole
// volume keeps the small model out, and says what stays free.
func TestAServiceGivenAFloorJudgesTheNeedByIt(t *testing.T) {
	slot := slotIn(t, t.TempDir(), "identity-a")
	f := newFetches()
	r := newStoreRig(t, "", f, Options{store: storeOptions{freeDisk: smallVolume}})
	l := r.link(newKey(t), slot)
	floor := wholeVolume
	need := NeedParams{Plugin: "org.example.room", Works: []pluginhost.StoreWork{viewWork(f.model("room.bin", []byte("kept out by the floor")))}, DiskFloor: &floor}
	res := l.needUntil(need, NeedWaiting, 10*time.Second)
	if !strings.Contains(res.Cause, "1.00 GB stays free") {
		t.Fatalf("a need under a whole-volume floor: %+v", res)
	}
	if f.total() != 0 {
		t.Fatal("a need short of room under its floor fetched")
	}
}

// A job that is pending when the service stops keeps the floor it was
// asked with: the next service, with no identity asking, judges it by
// that floor and not by the defaults.
func TestAResumedJobKeepsTheFloorItWasAskedWith(t *testing.T) {
	slot := slotIn(t, t.TempDir(), "identity-a")
	f := newFetches()
	r := newStoreRig(t, "", f, Options{store: storeOptions{freeDisk: smallVolume}})
	dir := r.dir
	l := r.link(newKey(t), slot)
	floor := wholeVolume
	work := viewWork(f.model("kept.bin", []byte("pending under its floor")))
	l.needUntil(NeedParams{Plugin: "org.example.kept", Works: []pluginhost.StoreWork{work}, DiskFloor: &floor}, NeedWaiting, 10*time.Second)
	r.close()
	st := r.diskState()
	if len(st.Pending) != 1 || st.Pending[0].DiskFloor == nil || *st.Pending[0].DiskFloor != floor {
		t.Fatalf("the stopped service's pending: %+v", st.Pending)
	}
	r2 := newStoreRig(t, dir, f, Options{store: storeOptions{freeDisk: smallVolume}})
	// Its first attempt ends short of room, saying the floor it keeps;
	// under the defaults it would have been brought.
	waitFor(t, "the resumed job's first attempt to wait for room", func() bool {
		st, ok := r2.srv.store.acq.Status(work.Entry)
		return ok && st.Phase == pluginhost.PhaseWaiting && strings.Contains(st.LastError, "1.00 GB stays free")
	})
	if r2.published(work.Entry) || f.total() != 0 {
		t.Fatal("the resumed job was judged by the defaults, not the floor it was asked with")
	}
	r2.srv.store.mu.Lock()
	got, ok := r2.srv.store.floor[work.Entry]
	r2.srv.store.mu.Unlock()
	if !ok || got != floor {
		t.Fatalf("the resumed job holds the floor %+v (%v), want %+v", got, ok, floor)
	}
}

// The name is never a method: a request whose method is need.disk_floor
// is refused as any method the service does not speak, though the hello
// lists the name.
func TestTheFloorsNameIsRefusedAsAMethod(t *testing.T) {
	slot := slotIn(t, t.TempDir(), "identity-a")
	r := newStoreRig(t, "", newFetches(), Options{})
	l := r.link(newKey(t), slot)
	if !slices.Contains(r.srv.speaks().Messages, MsgNeedDiskFloor) {
		t.Fatalf("the service's hello does not name the floor: %v", r.srv.speaks().Messages)
	}
	floor := pluginhost.DiskFloor{Percent: 15}
	_, err := l.ask(MsgNeedDiskFloor, NeedParams{Plugin: "org.example.p", DiskFloor: &floor})
	_, unknown := l.ask("open.paths", nil)
	var got, want *Refusal
	if !errors.As(err, &got) || !errors.As(unknown, &want) || got.Reason != ReasonNotSpoken || got.Reason != want.Reason ||
		strings.Replace(got.Message, MsgNeedDiskFloor, "open.paths", 1) != want.Message {
		t.Fatalf("need.disk_floor as a method: %v; a method the service does not speak: %v", err, unknown)
	}
}

// A job in hand takes the floor it is asked with now: asked again with only its floor changed, it keeps its
// job, and its pending record and the writer take the new floor, so a
// lowered floor applies at its next attempt and after a restart.
func TestAJobInHandTakesTheFloorItIsAskedWithNow(t *testing.T) {
	slot := slotIn(t, t.TempDir(), "identity-a")
	f := newFetches()
	r := newStoreRig(t, "", f, Options{store: storeOptions{freeDisk: smallVolume}})
	dir := r.dir
	l := r.link(newKey(t), slot)
	floor := wholeVolume
	work := viewWork(f.model("lowered.bin", []byte("waits, then fits")))
	need := NeedParams{Plugin: "org.example.lowered", Works: []pluginhost.StoreWork{work}, DiskFloor: &floor}
	l.needUntil(need, NeedWaiting, 10*time.Second)
	lowered := pluginhost.DiskFloor{Percent: 15, CapBytes: 2 << 30}
	need.DiskFloor = &lowered
	if _, err := l.need(need); err != nil {
		t.Fatal(err)
	}
	r.srv.store.mu.Lock()
	got := r.srv.store.floor[work.Entry]
	r.srv.store.mu.Unlock()
	if got != lowered {
		t.Fatalf("the job in hand holds the floor %+v, want the one asked now, %+v", got, lowered)
	}
	r.close()
	if st := r.diskState(); len(st.Pending) != 1 || st.Pending[0].DiskFloor == nil || *st.Pending[0].DiskFloor != lowered {
		t.Fatalf("the pending record after the floor was lowered: %+v", st.Pending)
	}
	r2 := newStoreRig(t, dir, f, Options{store: storeOptions{freeDisk: smallVolume}})
	waitFor(t, "the resumed job brought under the lowered floor", func() bool { return r2.published(work.Entry) })
}

// A floor outside the settings' bounds is refused by the writer, whichever
// client sends it, and nothing is recorded.
func TestAFloorOutsideItsBoundsIsRefusedByTheWriter(t *testing.T) {
	slot := slotIn(t, t.TempDir(), "identity-a")
	f := newFetches()
	r := newStoreRig(t, "", f, Options{store: storeOptions{freeDisk: smallVolume}})
	l := r.link(newKey(t), slot)
	for _, floor := range []pluginhost.DiskFloor{{Percent: 101}, {Percent: -1}, {CapBytes: -1}, {CapBytes: maxDiskFloorCapBytes + 1}} {
		work := viewWork(f.model("bounded.bin", []byte("never recorded")))
		_, err := l.need(NeedParams{Plugin: "org.example.bounded", Works: []pluginhost.StoreWork{work}, DiskFloor: &floor})
		if refusal(err) != ReasonBadRequest || !strings.Contains(err.Error(), "disk floor") {
			t.Errorf("a floor of %+v: %v, want a bad request naming the disk floor", floor, err)
		}
	}
	if st := r.diskState(); len(st.Pending) != 0 {
		t.Fatalf("a refused floor recorded a job: %+v", st.Pending)
	}
}

// The floor is held to the hello of the connection that sends the need,
// not to a snapshot taken before it: a client
// linked to a service that does not name it never sends it, and to one that
// does, always.
func TestTheFloorIsHeldToTheConnectionThatSendsTheNeed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		speaks bool
	}{{"a service that does not name the floor", false}, {"a service that names it", true}} {
		t.Run(tc.name, func(t *testing.T) {
			root := shortDir(t)
			dir := filepath.Join(root, "m")
			slot := slotDir(t, root, "identity-0")
			if err := ensureOwnerOnlyDir(dir); err != nil {
				t.Fatal(err)
			}
			f := newFetches()
			srv := NewServer(Options{Dir: dir, StartupSlots: startupSlots(slot), store: storeOptions{fetch: f.fetch, settleWait: -1, freeDisk: smallVolume}})
			if !tc.speaks {
				older := speaks()
				older.Messages = slices.DeleteFunc(older.Messages, func(m string) bool { return m == MsgNeedDiskFloor })
				srv.say = &older
			}
			ctx, cancel := context.WithCancel(context.Background())
			ended := make(chan struct{})
			go func() { defer close(ended); _ = srv.Serve(ctx) }()
			t.Cleanup(func() { cancel(); <-ended })
			waitLink(t, dir)
			c := runClient(t, ClientOptions{Dir: dir, Slot: slot, Key: newKey(t)})
			waitState(t, c, StateLinked)
			floor := wholeVolume
			work := viewWork(f.model("asked.bin", []byte("asked with a floor")))
			if _, err := c.Need(t.Context(), NeedParams{Plugin: "org.example.asked", Works: []pluginhost.StoreWork{work}, DiskFloor: &floor}); err != nil {
				t.Fatalf("the need: %v", err)
			}
			srv.store.mu.Lock()
			got, ok := srv.store.floor[work.Entry]
			srv.store.mu.Unlock()
			if ok != tc.speaks || (ok && got != floor) {
				t.Fatalf("the service received the floor %v (%+v); want received %v", ok, got, tc.speaks)
			}
		})
	}
}

// A need queued across a reconnect is held to the service that receives
// it: the client's
// snapshot still says it is linked to a service that names the floor, as
// it does between the end of a link and the next handshake; a need is
// asked then, and waits for a link; the next link is to a service that
// does not name it. Filtering by that snapshot, as the client once did,
// sends the floor to a service that refuses it; filtering by the sending
// connection's hello does not.
func TestANeedQueuedAcrossAReconnectIsHeldToTheServiceThatReceivesIt(t *testing.T) {
	root := shortDir(t)
	dir := filepath.Join(root, "m")
	slot := slotDir(t, root, "identity-0")
	if err := ensureOwnerOnlyDir(dir); err != nil {
		t.Fatal(err)
	}
	f := newFetches()
	c := NewClient(ClientOptions{Dir: dir, Slot: slot, Key: newKey(t), PollEvery: 50 * time.Millisecond})
	// The link that just ended was to a service that named the floor.
	c.set(func(s *Snapshot) {
		*s = Snapshot{State: StateLinked, Service: Self(), Identity: Self(), speaks: speaks()}
	})
	floor := wholeVolume
	work := viewWork(f.model("queued.bin", []byte("asked between links")))
	asked := make(chan error, 1)
	go func() {
		_, err := c.Need(t.Context(), NeedParams{Plugin: "org.example.queued", Works: []pluginhost.StoreWork{work}, DiskFloor: &floor})
		asked <- err
	}()
	// The prepared request is taken from the client's own asks channel
	// before any new link exists: whatever Need sampled,
	// it sampled under the old snapshot. It goes back to the channel once
	// the client runs, for the new link to send.
	var held ask
	select {
	case held = <-c.asks:
	case <-time.After(10 * time.Second):
		t.Fatal("the need never reached the client's asks")
	}
	// The next service does not name it.
	srv := NewServer(Options{Dir: dir, StartupSlots: startupSlots(slot), store: storeOptions{fetch: f.fetch, settleWait: -1, freeDisk: smallVolume}})
	older := speaks()
	older.Messages = slices.DeleteFunc(older.Messages, func(m string) bool { return m == MsgNeedDiskFloor })
	srv.say = &older
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); _ = srv.Serve(ctx) }()
	t.Cleanup(func() { cancel(); <-ended })
	waitLink(t, dir)
	runCtx, stopClient := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(runCtx) }()
	t.Cleanup(func() { stopClient(); <-done })
	select {
	case c.asks <- held:
	case <-time.After(10 * time.Second):
		t.Fatal("the new link never took the held request")
	}
	select {
	case err := <-asked:
		if err != nil {
			t.Fatalf("the queued need: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the queued need was never sent")
	}
	srv.store.mu.Lock()
	got, ok := srv.store.floor[work.Entry]
	srv.store.mu.Unlock()
	if ok {
		t.Fatalf("a service that does not name the floor received it (%+v): the need was held to the snapshot, not to the connection that sent it", got)
	}
}
