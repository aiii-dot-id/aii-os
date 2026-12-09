package pluginfacility

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

type Observed struct {
	ID            string
	Dir           string
	Package       string
	Hash          string
	ManifestHash  string
	ArchiveSHA256 string

	Family string
}

type Policy struct {
	Revision uint64
	TrustGen uint64
	Safe     bool
	SafeWhy  string

	Allows func(Evidence) (bool, string)

	Admission AdmissionPolicy

	Hold    bool
	HoldWhy string

	RestartAttempts int
}

func (p Policy) allows(ev Evidence) (bool, string) {
	if p.Safe {
		why := p.SafeWhy
		if why == "" {
			why = "the identity is in SAFE"
		}
		return false, why
	}
	if p.Allows == nil {
		return true, ""
	}
	return p.Allows(ev)
}

func (f *Facility) servingIntent(id string, a *Activation) string {
	return intentOf(id, a.Package, a.PackageHash, a.ManifestHash, f.policy)
}

func intentOf(id, pkg, hash, manifestHash string, pol Policy) string {
	a := pol.Admission
	return fmt.Sprintf("%s|%s|%s|%s|policy-%d|trust-%d|admit-%d-%d-%d-%s|hold-%t", id, pkg, hash, manifestHash, pol.Revision, pol.TrustGen,
		a.ReserveBytes, a.BudgetBytes, a.MaxConcurrentStarts, a.DeviceReserveKey(), pol.Hold)
}

type Config struct {
	Runtime Runtime

	Capacity Capacity

	Discover func() Discovery

	Spawn func(func()) bool
	Now   func() time.Time
	Log   func(format string, args ...any)

	RetireTimeout time.Duration

	AdmissionRefresh time.Duration

	Verdicts VerdictStore

	HostBuild string

	AfterWithdrawalSelected func()

	BeforePass func()
}

const DefaultAdmissionRefresh = 5 * time.Second

type Facility struct {
	cfg Config

	mu        sync.Mutex
	ctx       context.Context
	instances map[string]*Instance
	execs     map[string]*executor
	policy    Policy
	gen       Generation
	rev       uint64
	subs      map[int]chan struct{}
	nextSub   int
	started   bool
	closed    bool
	cancel    context.CancelFunc

	held    bool
	heldWhy string

	heldStops map[Generation]*stopRecord

	unretired []string

	reserved  map[Generation]*reservation
	queue     []*admitWaiter
	admitSeq  uint64
	doorbells []chan struct{}

	scanMu          sync.Mutex
	verified        map[string]verifyMemo
	skips           []Skip
	loggedAmbiguous map[string]bool
	loggedUnlisted  string
	loggedUnread    map[string]bool

	poke chan struct{}

	checks *verdictBook
}

type reservation struct {
	gen     Generation
	id      string
	host    int64
	device  *int64
	backend string
	serving bool

	holding func() (int64, bool)
}

func (r *reservation) owes() int64 {
	if !r.serving || r.holding == nil {
		return r.host
	}
	held, known := r.holding()
	if !known || held <= 0 {
		return r.host
	}
	return max64(r.host-held, 0)
}

type admitWaiter struct {
	seq   uint64
	gen   Generation
	id    string
	voice bool

	need Prepared
}

type NeverAdmissibleError struct {
	Need, Have int64
	Remedy     string
}

func (e *NeverAdmissibleError) Error() string {
	return fmt.Sprintf("needs %s of host memory; this host can offer at most %s", humanBytes(e.Need), humanBytes(e.Have))
}

func New(cfg Config) *Facility {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = func(string, ...any) {}
	}
	f := &Facility{cfg: cfg, instances: map[string]*Instance{}, execs: map[string]*executor{},
		subs: map[int]chan struct{}{}, reserved: map[Generation]*reservation{}, poke: make(chan struct{}, 1)}
	f.checks = &verdictBook{store: cfg.Verdicts, build: cfg.HostBuild, log: cfg.Log}
	return f
}

func (f *Facility) Attach(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	f.mu.Lock()
	if f.started {
		f.mu.Unlock()
		return
	}
	if f.closed {
		f.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	f.ctx, f.cancel, f.started = ctx, cancel, true
	f.mu.Unlock()
	spawn := f.cfg.Spawn
	if spawn == nil {
		spawn = func(fn func()) bool { go fn(); return true }
	}
	if !spawn(func() { f.loop(ctx) }) {
		f.mu.Lock()
		f.started = false
		f.cancel = nil
		f.mu.Unlock()
		cancel()
		return
	}
	f.Poke("attached")
}

func (f *Facility) Observe(set []Observed, pol Policy) {
	f.observe(set, pol, nil)
}

func (f *Facility) observe(set []Observed, pol Policy, skips *[]Skip) bool {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return false
	}
	if pol.Revision < f.policy.Revision || pol.TrustGen < f.policy.TrustGen {
		cur := f.policy
		f.mu.Unlock()
		f.cfg.Log("plugins: an observation made under policy revision %d / trust %d arrived after revision %d / trust %d was in force — not applied; the scan that follows carries the current one",
			pol.Revision, pol.TrustGen, cur.Revision, cur.TrustGen)
		return false
	}
	if f.held {
		pol.Hold = true
		if pol.HoldWhy == "" {
			pol.HoldWhy = f.heldWhy
		}
	}
	if skips != nil {
		f.skips = *skips
	}
	f.policy = pol
	seen := map[string]bool{}
	for _, o := range set {
		if o.ID == "" {
			continue
		}
		seen[o.ID] = true
		inst := f.instances[o.ID]
		if inst == nil {
			inst = &Instance{ID: o.ID, Since: f.cfg.Now()}
			f.instances[o.ID] = inst
		}
		inst.Package, inst.PackageHash, inst.Dir = o.Package, o.Hash, o.Dir
		inst.ManifestHash, inst.ArchiveSHA256, inst.Family = o.ManifestHash, o.ArchiveSHA256, o.Family
		inst.Desired = Desired{Active: true, Package: o.Package, Hash: o.Hash, ManifestHash: o.ManifestHash}
	}
	for id, inst := range f.instances {
		if seen[id] {
			continue
		}

		inst.Package, inst.PackageHash = "", ""
		inst.ManifestHash, inst.ArchiveSHA256 = "", ""
		inst.Desired = Desired{}

		if a := inst.Active(); a != nil {
			a.Lease.Withdraw()
		}
	}

	f.ringDoorbellsLocked()
	stale := f.overtakenLocked()
	f.mu.Unlock()
	if len(stale) > 0 && f.cfg.AfterWithdrawalSelected != nil {
		f.cfg.AfterWithdrawalSelected()
	}
	for _, w := range stale {
		w.withdraw()
	}
	f.Poke("observed")
	return true
}

type withdrawal struct {
	e     *executor
	gen   Generation
	lease *Lease
}

func (w withdrawal) withdraw() {
	w.lease.Withdraw()
	w.e.withdraw(w.gen)
}

func (f *Facility) overtakenLocked() []withdrawal {
	var out []withdrawal
	for id, inst := range f.instances {
		e := f.execs[id]
		if e == nil {
			continue
		}
		intent := intentOf(id, inst.Package, inst.PackageHash, inst.ManifestHash, f.policy)
		for _, a := range inst.Activations {
			if (a.Role == RoleStarting || a.Role == RoleCandidate) && a.Intent != "" && a.Intent != intent {
				out = append(out, withdrawal{e: e, gen: a.Gen, lease: a.Lease})
			}
		}
	}
	return out
}

func (f *Facility) commit(id string, gen Generation) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	return f.currentLocked(id, gen)
}

func (f *Facility) currentLocked(id string, gen Generation) bool {
	inst := f.instances[id]
	if inst == nil {
		return true
	}
	act := inst.byGen(gen)
	if act == nil || act.Intent == "" {
		return true
	}
	return inst.Desired.Active && act.Intent == intentOf(id, inst.Package, inst.PackageHash, inst.ManifestHash, f.policy)
}

func (f *Facility) Hold(why string) { f.HoldStopping(why, nil) }

func (f *Facility) Unhold(stillHolds func() bool) bool {
	f.mu.Lock()
	if f.closed || !f.held || (stillHolds != nil && stillHolds()) {
		f.mu.Unlock()
		return false
	}
	f.held, f.heldWhy = false, ""
	f.policy.Hold, f.policy.HoldWhy = false, ""

	f.heldStops = nil
	f.ringDoorbellsLocked()
	f.mu.Unlock()
	f.publish()
	f.Poke("hold released")
	return true
}

func (f *Facility) Settle(id string) {
	f.mu.Lock()
	if inst := f.instances[id]; inst != nil {
		for _, a := range inst.Activations {
			a.reapAt = time.Time{}
		}
	}
	f.mu.Unlock()
	f.Poke("settle " + id)
}

func (f *Facility) Rejudge(in Input, why string) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	for _, inst := range f.instances {
		moved := false
		for _, a := range inst.Activations {
			if a.Refusal != nil && a.Role != RoleActive && a.Refusal.WaitsOn(in) {
				a.Intent = ""
				moved = true
			}
		}
		if moved {
			inst.Budget.Reset()
			inst.RetryAt = time.Time{}
		}
		if a := inst.Active(); a != nil && passedOverEarlier(a.Selection) {
			a.rejudge = true
		}
	}
	f.mu.Unlock()
	if f.cfg.Log != nil {
		f.cfg.Log("an input to the judgment changed (%s: %s) — every plugin is judged again now", in, why)
	}
	f.Poke("rejudge")
}

func passedOverEarlier(s *Selection) bool {
	if s == nil {
		return false
	}
	for _, v := range s.Sets {
		if v.Chosen {
			return false
		}
		if len(v.Reasons) > 0 {
			return true
		}
	}
	return false
}

func (f *Facility) Retry(id string) bool {

	f.checks.forget(id)
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return false
	}
	inst := f.instances[id]
	if inst != nil {

		if a := inst.Active(); a != nil && passedOverEarlier(a.Selection) {
			a.rejudge = true
		}
		inst.Budget.Reset()
		inst.RetryAt = time.Time{}
		for _, a := range inst.Activations {
			if a.Refusal != nil && a.Role != RoleActive {
				a.Intent = ""
			}
		}
		if inst.Package != "" && !inst.Desired.Active {

			inst.Desired = Desired{Active: true, Package: inst.Package, Hash: inst.PackageHash, ManifestHash: inst.ManifestHash}
		}
	}
	pkg := ""
	if inst != nil {
		pkg = inst.Package
	}
	f.mu.Unlock()
	if pkg != "" {

		f.scanMu.Lock()
		delete(f.verified, pkg)
		f.scanMu.Unlock()
	}
	f.Poke("retry " + id)
	return inst != nil
}

func (f *Facility) Poke(reason string) {
	f.mu.Lock()
	closed := f.closed
	f.mu.Unlock()
	if closed {
		return
	}
	select {
	case f.poke <- struct{}{}:
	default:
	}
}

func (f *Facility) Close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	if f.cancel != nil {
		f.cancel()
	}
	execs := make([]*executor, 0, len(f.execs))
	for _, e := range f.execs {
		execs = append(execs, e)
	}
	f.execs = map[string]*executor{}
	f.mu.Unlock()
	for _, e := range execs {
		e.Close()
	}
	for _, e := range execs {
		e.Wait()
	}
	var left []string
	for _, e := range execs {
		left = append(left, e.leftBehind()...)
	}
	sort.Strings(left)
	f.mu.Lock()
	f.unretired = left
	f.mu.Unlock()
}

func (f *Facility) Unretired() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.unretired...)
}

func (f *Facility) loop(ctx context.Context) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.poke:
		case <-timer.C:
		}
		f.pass()
		timer.Stop()
		if d := f.untilDue(); d > 0 {
			timer.Reset(d)
		}
	}
}

func (f *Facility) untilDue() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.cfg.Now()
	var next time.Time
	consider := func(t time.Time) {
		if t.IsZero() || !t.After(now) {
			return
		}
		if next.IsZero() || t.Before(next) {
			next = t
		}
	}
	for _, inst := range f.instances {

		for _, a := range inst.Activations {
			if !a.reaping && owes(a) {
				consider(a.reapAt)
			}
		}
		if !inst.Desired.Active {
			continue
		}
		consider(inst.RetryAt)
		consider(inst.Budget.Reopens(now))
	}
	if len(f.queue) > 0 {
		consider(now.Add(f.admissionRefresh()))
	}
	if next.IsZero() {
		return 0
	}
	return next.Sub(now)
}

func (f *Facility) pass() {
	type job struct {
		e *executor
		c *command
	}
	var jobs []job

	if f.cfg.BeforePass != nil {
		f.cfg.BeforePass()
	}
	f.mu.Lock()

	if f.leavingLocked() {
		f.mu.Unlock()
		return
	}
	pol := f.policy

	if len(f.queue) > 0 {
		f.ringDoorbellsLocked()
	}
	stale := f.overtakenLocked()
	for id, inst := range f.instances {
		intent := intentOf(id, inst.Package, inst.PackageHash, inst.ManifestHash, pol)
		inst.Budget.For(intent)
		inst.Budget.Max = pol.RestartAttempts
		kind, want := f.plan(inst, intent, f.cfg.Now())
		switch {
		case want && kind == cmdReadmit:

			f.gen++
			a := inst.Active()
			asked := f.servingIntent(id, a)
			inst.ReadmitFor = asked
			c := newCommand(cmdReadmit, a.Package, a.PackageHash).withActivation(f.gen, nil)
			c.intent = asked
			c.manifestHash = a.ManifestHash
			jobs = append(jobs, job{e: f.executorFor(id), c: c})
		case want && kind != cmdDeactivate:
			f.gen++
			act := NewActivation(f.gen, id, inst.Version, inst.Desired.Package, inst.Desired.Hash, f.cfg.Now())
			act.Intent = intent
			act.ManifestHash = inst.Desired.ManifestHash
			if cur := inst.Active(); cur != nil {
				act.Role = RoleCandidate
				cur.rejudge = false
			}
			inst.Activations = append(inst.Activations, act)
			c := newCommand(kind, inst.Desired.Package, inst.Desired.Hash).withActivation(act.Gen, act.Lease)
			c.manifestHash = inst.Desired.ManifestHash
			inst.Budget.Record(f.cfg.Now())
			jobs = append(jobs, job{e: f.executorFor(id), c: c})
		case want:
			f.gen++
			jobs = append(jobs, job{e: f.executorFor(id), c: newCommand(cmdDeactivate, "", "").withActivation(f.gen, nil)})
		}
	}

	type reapJob struct {
		id  string
		act *Activation
	}
	var reaps []reapJob
	now := f.cfg.Now()
	for id, inst := range f.instances {
		for _, a := range inst.Activations {
			if owes(a) && !a.reaping && !now.Before(a.reapAt) {
				a.reaping = true
				reaps = append(reaps, reapJob{id: id, act: a})
			}
		}
	}

	var forgotten []*executor
	for id, inst := range f.instances {
		if inst.Forgettable() && inst.seal() {
			if e := f.execs[id]; e != nil {
				delete(f.execs, id)
				forgotten = append(forgotten, e)
			}
			delete(f.instances, id)
			f.forgetHeldStopsLocked(id)
		}
	}
	f.mu.Unlock()

	for _, e := range forgotten {
		e.Close()
	}

	for _, w := range stale {
		w.withdraw()
	}
	for _, j := range jobs {
		if j.e != nil {
			j.e.Send(j.c)
		}
	}
	for _, r := range reaps {
		f.reap(r.id, r.act)
	}
	f.publish()
}

func (f *Facility) leavingLocked() bool {
	return f.closed || (f.ctx != nil && f.ctx.Err() != nil)
}

func owes(a *Activation) bool {
	if a.Role != RoleRetiring && a.Role != RoleRefused {
		return false
	}
	return a.Lease != nil && a.Lease.Released() && !a.Lease.Discharged()
}

func (f *Facility) reap(id string, a *Activation) {
	work := func() {

		still := func() bool {
			f.mu.Lock()
			defer f.mu.Unlock()
			return !f.leavingLocked()
		}
		ran, ret := retireOnceWhile(f.retireTimeout(), a.Lease, still)
		now := f.cfg.Now()
		f.mu.Lock()
		a.reaping = false
		if !ran || !ret.Established {
			a.reapTries++
			a.reapAt = now.Add(reapBackoff(a.reapTries))
		}
		f.mu.Unlock()
		if !ran {
			f.Poke("retirement already being asked")
			return
		}
		f.record(Event{PluginID: id, Gen: a.Gen, Kind: EventRetired, Retirement: &ret, At: now})
	}
	if !f.spawn(work) {

		f.mu.Lock()
		a.reaping = false
		f.mu.Unlock()
	}
}

func reapBackoff(tries int) time.Duration {
	if tries < 1 {
		tries = 1
	}
	if tries > 8 {
		return DefaultRetireTimeout
	}
	d := 250 * time.Millisecond << (tries - 1)
	if d > DefaultRetireTimeout {
		return DefaultRetireTimeout
	}
	return d
}

func (f *Facility) spawn(fn func()) bool {
	if f.cfg.Spawn != nil {
		return f.cfg.Spawn(fn)
	}
	go fn()
	return true
}

func (f *Facility) retireTimeout() time.Duration {
	return retireBound(f.cfg.RetireTimeout, f.cfg.Runtime)
}

type RetireBounder interface {
	RetireBound() time.Duration
}

func retireBound(own time.Duration, rt Runtime) time.Duration {
	if own <= 0 {
		own = DefaultRetireTimeout
	}
	if b, ok := rt.(RetireBounder); ok {
		own = max(own, b.RetireBound())
	}
	return own
}

func (f *Facility) admissionRefresh() time.Duration {
	if f.cfg.AdmissionRefresh > 0 {
		return f.cfg.AdmissionRefresh
	}
	return DefaultAdmissionRefresh
}

func (f *Facility) plan(inst *Instance, intent string, now time.Time) (commandKind, bool) {
	if !inst.Desired.Active {

		if inst.Active() != nil || inst.Starting() != nil || inst.Candidate() != nil {
			return cmdDeactivate, true
		}
		return "", false
	}

	if a := inst.Active(); a != nil && !a.Lease.Authorized() {
		return cmdDeactivate, true
	}

	if f.policy.Hold {
		return "", false
	}

	same := false
	if a := inst.Active(); a != nil {
		same = a.Package == inst.Desired.Package && a.PackageHash == inst.Desired.Hash && a.ManifestHash == inst.Desired.ManifestHash
		if asked := f.servingIntent(inst.ID, a); a.Intent != asked {
			switch {
			case inst.Starting() != nil || inst.Candidate() != nil:
				return "", false
			case inst.ReadmitFor != asked:
				return cmdReadmit, true
			case same:
				return "", false
			}
		}
	}
	if a := inst.Active(); a != nil && same {

		if !a.Interim && !a.rejudge {
			return "", false
		}
	}
	if inst.Starting() != nil || inst.Candidate() != nil {
		return "", false
	}

	if r := inst.LastRefusalUnder(intent); r != nil && r.Class == ClassPermanent && r.Stage != StageCancelled {
		return "", false
	}
	if now.Before(inst.RetryAt) {
		return "", false
	}
	if !inst.Budget.Admits(now) {
		return "", false
	}

	if !inst.CanAdmitCandidate() {
		return "", false
	}
	if inst.Active() != nil {
		return cmdUpdate, true
	}
	return cmdActivate, true
}

func (f *Facility) admit(ctx context.Context, gen Generation, p Prepared, waiting func(string)) (func(), string, error) {
	f.mu.Lock()
	f.admitSeq++
	w := &admitWaiter{seq: f.admitSeq, gen: gen, id: p.Evidence.ID, voice: p.Evidence.Family == "voice_interface", need: p}
	f.queue = append(f.queue, w)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		for i, q := range f.queue {
			if q == w {
				f.queue = append(f.queue[:i], f.queue[i+1:]...)
				break
			}
		}
		f.ringDoorbellsLocked()
		f.mu.Unlock()
	}()

	lastWhy, poked := "", false
	for {
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			return nil, "", errors.New("the host is stopping")
		}
		if err := ctx.Err(); err != nil {
			f.mu.Unlock()
			return nil, "", err
		}

		if !f.currentLocked(p.Evidence.ID, gen) {
			f.mu.Unlock()
			return nil, "", errSuperseded
		}
		ok, why, never := f.admissibleLocked(w, p)
		if never != nil {
			f.mu.Unlock()
			return nil, "", never
		}
		if ok {
			r := &reservation{gen: gen, id: p.Evidence.ID, host: p.HostBytes, device: p.DeviceBytes, backend: p.Backend}
			f.reserved[gen] = r
			f.mu.Unlock()
			release := func() {
				f.mu.Lock()
				delete(f.reserved, gen)
				f.ringDoorbellsLocked()
				f.mu.Unlock()
				f.Poke("reservation returned")
			}
			return release, why, nil
		}
		bell := make(chan struct{})
		f.doorbells = append(f.doorbells, bell)
		f.mu.Unlock()

		if why != lastWhy && waiting != nil {
			lastWhy = why
			waiting(why)
		}
		if !poked {

			poked = true
			f.Poke("admission waiting")
		}
		select {
		case <-bell:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
}

func (f *Facility) ringDoorbellsLocked() {
	for _, b := range f.doorbells {
		close(b)
	}
	f.doorbells = nil
}

func (f *Facility) admissibleLocked(w *admitWaiter, p Prepared) (ok bool, why string, never error) {
	w.need = p

	for _, q := range f.queue {
		if q == w {
			continue
		}
		if (q.voice && !w.voice) || (q.voice == w.voice && q.seq < w.seq) {
			if fits, _, qnever := f.fitsLocked(q.need); fits && qnever == nil {
				return false, "waiting behind " + q.id + " for admission", nil
			}
		}
	}
	return f.fitsLocked(p)
}

func (f *Facility) fitsLocked(p Prepared) (ok bool, why string, never error) {
	pol := f.policy.Admission

	var declaredHost, owedHost int64
	inFlight := 0
	for _, r := range f.reserved {
		declaredHost += r.host
		owedHost += r.owes()
		if !r.serving {
			inFlight++
		}
	}
	if pol.MaxConcurrentStarts > 0 && inFlight >= pol.MaxConcurrentStarts {
		return false, fmt.Sprintf("waiting: %d start(s) in flight, and the operator allows %d at once", inFlight, pol.MaxConcurrentStarts), nil
	}
	cap := UnknownCapacity{}.Measure()
	if f.cfg.Capacity != nil {
		cap = f.cfg.Capacity.Measure()
	}
	need := humanBytes(p.HostBytes)
	var sentence string
	switch {
	case cap.HostKnown || pol.BudgetBytes > 0:

		free := int64(-1)
		heldBack := declaredHost
		if cap.HostKnown {
			free, heldBack = cap.HostAvailable-pol.ReserveBytes-owedHost, owedHost
			if most := cap.HostTotal - pol.ReserveBytes; p.HostBytes > most {
				return false, "", &NeverAdmissibleError{Need: p.HostBytes, Have: most,
					Remedy: "This host does not have the memory this release declares it needs; install a smaller release, or add memory."}
			}
		}
		if pol.BudgetBytes > 0 {
			if p.HostBytes > pol.BudgetBytes {
				return false, "", &NeverAdmissibleError{Need: p.HostBytes, Have: pol.BudgetBytes,
					Remedy: "The operator's plugins.runtime.admission_memory_budget_bytes is below what this release declares it needs; raise the budget or install a smaller release."}
			}

			if under := pol.BudgetBytes - declaredHost; !cap.HostKnown || under < free {
				free, heldBack = under, declaredHost
			}
		}
		if p.HostBytes > free {

			if f.servingLocked(p.Evidence.ID) {
				return false, fmt.Sprintf("waiting for %s of host memory beside the release this update replaces (%s free of %s): the two do not fit together on this machine, and the update takes effect when the identity next restarts", need, humanBytes(max64(free, 0)), humanBytes(capTotal(cap, pol))), nil
			}
			return false, fmt.Sprintf("waiting for %s of host memory: %s free of %s, %s reserved by other engines", need, humanBytes(max64(free, 0)), humanBytes(capTotal(cap, pol)), humanBytes(heldBack)), nil
		}
		sentence = fmt.Sprintf("admitted (host %s; %s free after it)", need, humanBytes(free-p.HostBytes))
	default:

		if inFlight > 0 {
			return false, "waiting: host memory capacity is unknown on this platform, so one engine starts at a time (plugins.runtime.admission_memory_budget_bytes admits by size)", nil
		}
		sentence = fmt.Sprintf("admitted (host %s declared; capacity unknown on this platform — one start at a time, residency not bounded)", need)
	}
	for _, dom := range DeviceDomains(p.Backend) {

		var reservedDev int64
		starting := 0
		for _, r := range f.reserved {
			if !slices.Contains(DeviceDomains(r.backend), dom) {
				continue
			}
			if r.device != nil {
				reservedDev += *r.device
			}
			if !r.serving {
				starting++
			}
		}
		if d, known := cap.Devices[dom]; known && d.Known && p.DeviceBytes != nil {

			kept := int64(0)
			if !d.Unified {
				kept = pol.deviceReserve(dom)
			}
			if !d.Unified && d.Total > 0 {
				if most := max64(d.Total-kept, 0); *p.DeviceBytes > most {
					if *p.DeviceBytes > d.Total {
						return false, "", &NeverAdmissibleError{Need: *p.DeviceBytes, Have: d.Total,
							Remedy: fmt.Sprintf("This %s device does not have the memory this release declares it needs; install a smaller release, or use a device with more memory.", dom)}
					}
					return false, "", &NeverAdmissibleError{Need: *p.DeviceBytes, Have: most,
						Remedy: fmt.Sprintf("The operator's plugins.runtime.admission_device_reserve_bytes.%s leaves %s of %s on %s for plugins; lower the reserve to %d or less, or install a smaller release.", dom, humanBytes(most), humanBytes(d.Total), dom, d.Total-*p.DeviceBytes)}
				}
			}
			if *p.DeviceBytes > max64(d.Available-reservedDev-kept, 0) {
				if kept > 0 {
					return false, fmt.Sprintf("waiting for %s on %s: %s free, %s reserved, %s kept back by plugins.runtime.admission_device_reserve_bytes", humanBytes(*p.DeviceBytes), dom, humanBytes(d.Available), humanBytes(reservedDev), humanBytes(kept)), nil
				}
				return false, fmt.Sprintf("waiting for %s on %s: %s free, %s reserved", humanBytes(*p.DeviceBytes), dom, humanBytes(d.Available), humanBytes(reservedDev)), nil
			}
			sentence += fmt.Sprintf("; %s %s on %s", humanBytes(*p.DeviceBytes), "admitted", dom)
		} else if starting > 0 {
			return false, fmt.Sprintf("waiting: %s capacity is not measured, so one engine starts on it at a time", dom), nil
		} else {

			sentence += fmt.Sprintf("; %s capacity is not measured — one start on it at a time, residency on it not bounded", dom)
		}
	}
	return true, sentence, nil
}

func (f *Facility) servingLocked(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range f.reserved {
		if r.serving && r.id == id {
			return true
		}
	}
	return false
}

func capTotal(cap Availability, pol AdmissionPolicy) int64 {
	if cap.HostKnown {
		return cap.HostTotal
	}
	return pol.BudgetBytes
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (f *Facility) executorFor(id string) *executor {
	if e := f.execs[id]; e != nil {
		return e
	}
	if f.ctx == nil {
		return nil
	}
	e := newExecutor(id, executorDeps{
		Runtime: f.cfg.Runtime,
		NextGen: f.nextGen,
		Emit:    f.record,
		Spawn:   f.cfg.Spawn,
		Now:     f.cfg.Now,
		Allows:  f.allows,
		Admit:   f.admit,
		Commit:  func(gen Generation) bool { return f.commit(id, gen) },
		ChecksFailed: func(packageHash string) map[string]string {
			return f.checks.failedSets(id, packageHash)
		},
		Checked: func(packageHash string, c Checks) (ChecksVerdict, error) {
			return f.checks.record(f.cfg.Now(), id, packageHash, c)
		},

		RetireTimeout: f.cfg.RetireTimeout,
	}, f.ctx)
	f.execs[id] = e
	return e
}

func (f *Facility) nextGen() Generation {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gen++
	return f.gen
}

func (f *Facility) allows(ev Evidence) (bool, string) {
	f.mu.Lock()
	pol := f.policy
	f.mu.Unlock()
	return pol.allows(ev)
}

func (f *Facility) record(ev Event) {
	f.mu.Lock()
	inst := f.instances[ev.PluginID]
	if inst == nil {
		inst = &Instance{ID: ev.PluginID, Since: f.cfg.Now()}
		f.instances[ev.PluginID] = inst
	}
	act := inst.byGen(ev.Gen)
	if act != nil && ev.Checks != nil {
		act.Checks = ev.Checks
	}
	stopLine := ""
	switch ev.Kind {
	case EventStarted:
		if act == nil {

			act = NewActivation(ev.Gen, ev.PluginID, ev.Version, inst.Package, inst.PackageHash, f.cfg.Now())
			act.ManifestHash = inst.ManifestHash
			act.Intent = intentOf(ev.PluginID, inst.Package, inst.PackageHash, inst.ManifestHash, f.policy)
			inst.Activations = append(inst.Activations, act)
		}
		if act.Role == RoleStarting && inst.Active() != nil {
			act.Role = RoleCandidate
		}
	case EventPrepared:
		if act != nil {
			if ev.Selection != nil {
				act.Selection = ev.Selection
			}
			act.Interim = ev.Interim
		}
	case EventProgress:
		if act != nil && ev.Material != nil {
			act.Material = ev.Material
		}
	case EventAdmitting, EventAdmitted:
		if act != nil {
			act.Waiting, act.Admission = ev.Kind == EventAdmitting, ev.Admission
		}
	case EventActive:

		if act != nil {
			if cur := inst.Active(); cur != nil && cur.Gen > act.Gen {
				act.Retiring(nil)
				break
			}

			for _, other := range inst.Activations {
				if other != act && (other.Role == RoleActive || other.Role == RoleCandidate) {
					other.Retiring(nil)
				}
			}
			act.Role, act.Version = RoleActive, ev.Version
			act.Waiting = false
			if ev.Timings != nil {
				act.Timings = ev.Timings
			}
			if ev.Admission != nil {
				act.Admission = ev.Admission
			}
			if r := f.reserved[ev.Gen]; r != nil {
				r.serving = true
				r.holding = ev.Holding
			}
			if act.Intent == "" {
				act.Intent = intentOf(ev.PluginID, inst.Package, inst.PackageHash, inst.ManifestHash, f.policy)
			}
			inst.Verified = true
			inst.RetryAt = time.Time{}
		}
	case EventReadmitted:

		if ev.Intent == "" || ev.Intent != inst.ReadmitFor {
			break
		}
		inst.ReadmitFor = ""
		if a := inst.Active(); a != nil {
			a.Intent = ev.Intent
		}
	case EventReaskEnded:
		if ev.Intent != "" && ev.Intent == inst.ReadmitFor {
			inst.ReadmitFor = ""
		}
	case EventRefused:

		if ev.Refusal != nil && ev.Refusal.Stage == StageCrashed && (act == nil || act.Role != RoleActive) {
			f.mu.Unlock()
			return
		}
		inst.ReadmitFor = ""

		asked := ev.Intent
		if asked == "" && act != nil {
			asked = act.Intent
		}
		answers := asked == "" || asked == intentOf(ev.PluginID, inst.Package, inst.PackageHash, inst.ManifestHash, f.policy)
		if act != nil && ev.Refusal != nil && ev.Refusal.Version == "" {
			ev.Refusal.Version = act.Version
		}
		if answers && act != nil && act.Refusal == nil && ev.Refusal != nil && ev.Refusal.Stage == StageCrashed {
			for _, at := range ev.Restarts {
				inst.Budget.Record(at)
			}
		}

		if answers && ev.Refusal != nil && inst.Active() == nil {
			now := f.cfg.Now()
			inst.Budget.Hold(ev.Refusal.Stage == StageReadiness)
			if ev.Refusal.Stage == StageReadiness && !inst.Budget.Admits(now) {
				final := *ev.Refusal
				ev.Refusal = &final
				ev.Refusal.Class, ev.Refusal.WakeOn = ClassPermanent, []Input{InputPackage, InputConfig}
				ev.Refusal.Remedy = strings.TrimSpace(ev.Refusal.Remedy + fmt.Sprintf(" Its %d attempts are spent, and it is not tried again on its own.", inst.Budget.Spent(now)))
				inst.RetryAt = time.Time{}
			}
		}

		once := act != nil && act.Role == RoleCandidate && inst.Active() != nil && !inst.Active().Interim &&
			act.PackageHash == inst.Active().PackageHash && act.ManifestHash == inst.Active().ManifestHash
		if answers && ev.Refusal != nil && ev.Refusal.Class == ClassTransient && !once {
			now := f.cfg.Now()
			inst.RetryAt = now.Add(jittered(backoffFor(ev.Refusal.Stage, inst.Budget.Spent(now))))
			var window interface{ RetryAfter() time.Time }
			if errors.As(ev.Refusal.Cause, &window) && !window.RetryAfter().IsZero() {
				inst.RetryAt = window.RetryAfter()
			}
		}
		if act != nil {
			act.Refusal = ev.Refusal
			if ev.Timings != nil {
				act.Timings = ev.Timings
			}
			if act.Lease.Discharged() {
				act.Role = RoleRefused
			} else {
				act.Retiring(ev.Refusal)
			}
		}
		if answers && ev.Refusal != nil && ev.Refusal.Stage == StagePolicy {

			inst.Desired.Active = false
			inst.Desired.Skipped = ev.Refusal.Cause.Error()
		}
	case EventRetired:
		if act != nil && ev.Refusal != nil && act.Refusal != nil {
			act.Refusal = ev.Refusal
		}

		if ev.Retirement != nil && ev.Retirement.Established {
			stopLine = f.heldStopRetiredLocked(ev.Gen)
		}

		if act != nil && act.Role != RoleRefused {
			act.Retiring(act.Refusal)
			if act.Refusal != nil && act.Lease.Discharged() {
				act.Role = RoleRefused
			}
		}
	}
	inst.Since = f.cfg.Now()
	inst.Prune()

	if ev.Kind == EventActive || ev.Kind == EventRefused || ev.Kind == EventRetired {
		f.ringDoorbellsLocked()
	}

	line := describe(ev)
	quiet := false
	if ev.Kind == EventRetired && ev.Retirement != nil && !ev.Retirement.Established && act != nil {
		quiet = act.owedSaid == line
		act.owedSaid = line
	}

	if ev.Kind == EventProgress && act != nil {
		quiet = act.progressSaid == line
		act.progressSaid = line
	}
	f.mu.Unlock()
	if !quiet {
		f.cfg.Log("plugin %s: %s", ev.PluginID, line)
	}
	if stopLine != "" {
		f.cfg.Log("%s", stopLine)
	}
	f.publish()

	if ev.Kind == EventActive || ev.Kind == EventRefused || ev.Kind == EventRetired || ev.Kind == EventReaskEnded {
		f.Poke(string(ev.Kind))
	}
}

func describe(ev Event) string {
	switch ev.Kind {
	case EventRefused:
		if ev.Refusal != nil {
			return ev.Refusal.Error()
		}
	case EventPrepared:
		if ev.Selection != nil {
			if ev.Selection.Variant == "" {
				return "no component set fits this host"
			}
			s := "prepared component set " + ev.Selection.Variant
			if ev.Selection.Kept {
				s += " (kept)"
			}
			if ev.Selection.Better != "" {
				s += ", serving while " + ev.Selection.Better + " arrives"
			}
			return s
		}
	case EventProgress:
		if ev.Material != nil {
			return fmt.Sprintf("preparing — %d of %d files present", ev.Material.FilesPresent, ev.Material.FilesTotal)
		}
	case EventRetired:
		if ev.Retirement != nil && !ev.Retirement.Established {
			return fmt.Sprintf("retiring — not yet established: %v", ev.Retirement.Residue)
		}
	case EventAdmitting:
		if ev.Admission != nil {
			return "admitting — " + ev.Admission.Sentence
		}
	case EventAdmitted:
		if ev.Admission != nil {
			return ev.Admission.Sentence
		}
	case EventActive:
		if ev.Admission != nil {
			return "active — " + ev.Admission.Sentence
		}
	}
	return string(ev.Kind)
}

type InstanceView struct {
	ID       string
	Version  string
	State    State
	Since    time.Time
	Refusal  *Refusal
	Material *MaterialStatus

	RetryAt time.Time
	Residue []string

	Admission string

	CleanupAt time.Time

	Held string

	HeldStop      HeldStopState
	HeldStopError string

	Wanted bool

	Installed bool
	Dir       string

	Package string

	ArchiveSHA256 string

	RefusedForGood bool

	Family string

	Activations []ActivationView
}

type ActivationView struct {
	Gen     Generation
	Role    Role
	Version string

	Package string
	Since   time.Time
	Timings map[Stage]time.Duration
	Refusal *Refusal

	Selection *Selection

	Checks *ChecksVerdict
}

type Snapshot struct {
	Revision  uint64
	Instances []InstanceView

	Skips []Skip
}

func (f *Facility) Snapshot() Snapshot {
	f.mu.Lock()
	skips := append([]Skip(nil), f.skips...)
	out := Snapshot{Skips: skips, Revision: f.rev}
	leases := map[string][]*Lease{}
	for _, inst := range f.instances {
		v := InstanceView{ID: inst.ID, Version: inst.Version, State: inst.State(), Since: inst.Since, Wanted: inst.Desired.Active, Installed: inst.Package != "", Dir: inst.Dir, Family: inst.Family,
			RetryAt: inst.RetryAt, Refusal: copyRefusal(inst.LastRefusal()), Package: inst.Package, ArchiveSHA256: inst.ArchiveSHA256}
		if inst.Package != "" {
			r := inst.LastRefusalUnder(intentOf(inst.ID, inst.Package, inst.PackageHash, inst.ManifestHash, f.policy))
			v.RefusedForGood = r != nil && r.Class == ClassPermanent && r.Stage != StageCancelled && r.Stage != StagePolicy
		}
		for _, a := range inst.Activations {
			v.Activations = append(v.Activations, ActivationView{Gen: a.Gen, Role: a.Role, Version: a.Version, Package: a.Package, Since: a.Started,
				Timings: copyTimings(a.Timings), Refusal: copyRefusal(a.Refusal), Selection: copySelection(a.Selection), Checks: copyChecks(a.Checks)})

			if a.Admission != nil && (a.Role == RoleStarting || a.Role == RoleCandidate || (v.Admission == "" && a.Role == RoleActive)) {
				v.Admission = a.Admission.Sentence
			}
			if a.Material != nil {
				v.Material = copyMaterial(a.Material)
			}
			if !a.reaping && !a.reapAt.IsZero() && (v.CleanupAt.IsZero() || a.reapAt.Before(v.CleanupAt)) {
				v.CleanupAt = a.reapAt
			}
			if a.Version != "" {
				v.Version = a.Version
			}
			if a.Lease != nil {
				leases[inst.ID] = append(leases[inst.ID], a.Lease)
			}
		}
		if f.policy.Hold && inst.Desired.Active {
			if a := inst.Active(); a == nil || a.Package != inst.Desired.Package || a.PackageHash != inst.Desired.Hash || a.ManifestHash != inst.Desired.ManifestHash {
				v.Held = f.policy.HoldWhy
				if v.Held == "" {
					v.Held = "the host is holding still"
				}
			}
		}
		v.HeldStop, v.HeldStopError = f.heldStopOfLocked(inst.ID)
		out.Instances = append(out.Instances, v)
	}
	f.mu.Unlock()

	for i := range out.Instances {
		for _, l := range leases[out.Instances[i].ID] {
			out.Instances[i].Residue = append(out.Instances[i].Residue, l.Residue()...)
		}
	}
	sort.Slice(out.Instances, func(i, j int) bool { return out.Instances[i].ID < out.Instances[j].ID })
	return out
}

func copyRefusal(r *Refusal) *Refusal {
	if r == nil {
		return nil
	}
	c := *r
	c.WakeOn = append([]Input(nil), r.WakeOn...)
	return &c
}

func copyMaterial(m *MaterialStatus) *MaterialStatus {
	if m == nil {
		return nil
	}
	c := *m
	return &c
}

func (f *Facility) Subscribe() (<-chan struct{}, func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.nextSub
	f.nextSub++
	ch := make(chan struct{}, 1)
	f.subs[id] = ch
	return ch, func() {
		f.mu.Lock()
		delete(f.subs, id)
		f.mu.Unlock()
	}
}

func (f *Facility) publish() {
	f.mu.Lock()
	f.rev++
	chans := make([]chan struct{}, 0, len(f.subs))
	for _, ch := range f.subs {
		chans = append(chans, ch)
	}
	f.mu.Unlock()
	for _, ch := range chans {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
