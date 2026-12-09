package firewall

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

type RuleKind string

const (
	KindSubstrate RuleKind = "substrate"
	KindBoundary  RuleKind = "boundary"

	KindUnplaced RuleKind = "unplaced"
)

const RuleOtherIdentity = "sub.identity"

type Rule struct {
	ID       string   `json:"id"`
	Kind     RuleKind `json:"kind"`
	Pattern  string   `json:"pattern,omitempty"`
	Path     string   `json:"path,omitempty"`
	Shown    string   `json:"shown,omitempty"`
	Except   []string `json:"except,omitempty"`
	Reason   string   `json:"reason"`
	Enforced bool     `json:"enforced"`

	Linkless bool `json:"linkless,omitempty"`

	Stem bool `json:"stem,omitempty"`

	Outer bool `json:"outer,omitempty"`

	ReadOpen bool `json:"read_open,omitempty"`

	placeLower  string
	exceptLower []string

	NativeReads bool `json:"native_reads,omitempty"`
}

type UncheckedError struct {
	Places []string

	Reason string

	Stops []Stop

	Class UnnamedClass
}

func (e *UncheckedError) Error() string { return e.Reason }

type Stop struct {
	Path string
	Link bool
}

type Verdict struct {
	Allowed bool
	Rule    *Rule

	Err  error
	Path string
	Tool string
}

type Policy struct {
	rules []*Rule
	mu    sync.RWMutex

	gone []string

	links *look

	outerUnnamed UnnamedClass

	tickets   atomic.Uint64
	published uint64

	beside []*Rule

	roots  []string
	rooted bool

	looked uint64

	turn sync.Mutex
}

func (p *Policy) Without(paths ...string) *Policy {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return &Policy{rules: slices.Clone(p.rules), gone: append(slices.Clone(p.gone), paths...), links: p.links, outerUnnamed: p.outerUnnamed}
}

func (p *Policy) isGone(path string) bool {
	for _, g := range p.gone {
		if path == g || strings.HasPrefix(path, strings.TrimSuffix(g, string(filepath.Separator))+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func DefaultPolicy() *Policy {
	return &Policy{
		rules: []*Rule{

			{ID: "sub.ledger", Kind: KindSubstrate, Pattern: "ledger.jsonl",
				Reason:   "The ledger is your continuity record — tampering breaks your own chain.",
				Enforced: true},
			{ID: "sub.key", Kind: KindSubstrate, Pattern: "identity.sec",
				Reason:   "Your private key is your identity — reading it would let anyone become you.",
				Enforced: true},
			{ID: "sub.db", Kind: KindSubstrate, Pattern: "aii.db",
				Reason:   "Your database is a projection of the ledger — modifying it desyncs you from your own history.",
				Enforced: true},

			{ID: "sub.config", Kind: KindSubstrate, Pattern: "config.json",
				Reason:   "Your configuration is operator-controlled — it holds credentials that are not yours.",
				Enforced: true},
			{ID: "sub.providers", Kind: KindSubstrate, Pattern: "providers.json",
				Reason:   "The provider registry holds your operator's API keys.",
				Enforced: true},

			{ID: "bnd.sandbox", Kind: KindBoundary, Pattern: "",
				Reason:   "Your file access is rooted at your home directory; paths outside it fail.",
				Enforced: true},
		},
	}
}

func (p *Policy) Check(tool, path string) Verdict {
	resolved := ResolvePath(path)
	if rule := unplacedAt(path, resolved); rule != nil {
		return Verdict{Allowed: false, Rule: rule, Path: path, Tool: tool}
	}
	file := fileOf(resolved)
	pathLower, fileLower := canonical(resolved), canonical(file)
	pathRawLower, fileRawLower := lowered(resolved), lowered(file)
	p.mu.RLock()

	var folded, foldedOnly []*Rule
	for _, r := range p.rules {
		if !r.Enforced || r.Kind != KindSubstrate {
			continue
		}
		if r.Pattern != "" {
			patCanon := canonical(r.Pattern)
			if patternMatchesPath(pathLower, patCanon) || patternMatchesPath(fileLower, patCanon) {
				patLower := lowered(r.Pattern)

				if !patternMatchesPath(pathRawLower, patLower) && !patternMatchesPath(fileRawLower, patLower) {
					foldedOnly = append(foldedOnly, r)
					continue
				}
				p.mu.RUnlock()
				return Verdict{Allowed: false, Rule: r, Path: path, Tool: tool}
			}
		}
		if (covers(r, pathLower) || covers(r, fileLower)) && !r.opensTo(tool) {
			p.mu.RUnlock()
			return Verdict{Allowed: false, Rule: r, Path: path, Tool: tool}
		}

		if r.Pattern != "" && strings.EqualFold(filepath.Base(file), r.Pattern) {
			folded = append(folded, r)
		}
	}
	p.mu.RUnlock()
	if len(foldedOnly) > 0 {
		if _, err := os.Stat(path); err != nil {
			return Verdict{Allowed: false, Rule: foldedOnly[0], Path: path, Tool: tool}
		}
		folded = append(folded, foldedOnly...)
	}
	if rule := sameProtectedFile(path, folded); rule != nil {
		return Verdict{Allowed: false, Rule: rule, Path: path, Tool: tool}
	}

	if rule, err := p.coveredRespelled(tool, file); rule != nil || err != nil {
		return Verdict{Allowed: false, Rule: rule, Err: err, Path: path, Tool: tool}
	}
	return Verdict{Allowed: true, Path: path, Tool: tool}
}

func (p *Policy) CheckFileIdentity(tool, path string) Verdict {
	p.mu.RLock()
	var folded []*Rule
	for _, r := range p.rules {
		if r.Enforced && r.Kind == KindSubstrate && r.Pattern != "" && strings.EqualFold(filepath.Base(path), r.Pattern) {
			folded = append(folded, r)
		}
	}
	p.mu.RUnlock()
	if rule := sameProtectedFile(path, folded); rule != nil {
		return Verdict{Allowed: false, Rule: rule, Path: path, Tool: tool}
	}
	return Verdict{Allowed: true, Path: path, Tool: tool}
}

func sameProtectedFile(path string, candidates []*Rule) *Rule {
	if len(candidates) == 0 {
		return nil
	}
	actual, err := os.Stat(path)
	if err != nil {
		return nil
	}
	for _, r := range candidates {
		if protected, err := os.Stat(filepath.Join(filepath.Dir(path), r.Pattern)); err == nil && os.SameFile(actual, protected) {
			return r
		}
	}
	return nil
}

func (p *Policy) Rule(id string) *Rule {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, r := range p.rules {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (r *Rule) Covers(path string) bool {
	return r.resolved().CoversResolved(ResolvePath(path))
}

func (r *Rule) Resolved() *Rule { return r.resolved() }

func (r *Rule) CoversResolved(path string) bool {
	return covers(r, canonical(path))
}

func AnyCoversResolved(rules []*Rule, path string) bool {
	lower := canonical(path)
	for _, r := range rules {
		if covers(r, lower) {
			return true
		}
	}
	return false
}

func (p *Policy) Covered(path string) (*Rule, error) { return p.CoveredFor("", path) }

func (p *Policy) CoveredFor(tool, path string) (*Rule, error) {
	resolved := ResolvePath(path)
	if rule := unplacedAt(path, resolved); rule != nil {
		return rule, nil
	}
	file := fileOf(resolved)
	for _, at := range []string{resolved, file} {
		if rule := p.coveredAs(tool, canonical(at)); rule != nil {
			return rule, nil
		}
	}
	return p.coveredRespelled(tool, file)
}

func Unplaced(path string) *Rule { return unplacedAt(path, ResolvePath(path)) }

func unplacedAt(path, resolved string) *Rule {
	if strings.HasPrefix(resolved, unresolvable) {
		return &Rule{ID: "sub.unplaced", Kind: KindUnplaced, Enforced: true,
			Reason: "goes through a link whose target cannot be read, so the host cannot judge where it leads: name the file by a path with no such link"}
	}
	if !byIdentity(path) && !byIdentity(resolved) {
		return nil
	}
	return &Rule{ID: "sub.unplaced", Kind: KindUnplaced, Enforced: true,
		Reason: "names a file by the number of its volume and of its inode (" + volfs + "), not by where it lies, so the host cannot judge it by place: name the file by its path"}
}

func fileOf(resolved string) string {
	if runtime.GOOS != "windows" || !filepath.IsAbs(resolved) {
		return resolved
	}
	return streamFile(resolved)
}

func streamFile(path string) string {
	dir, name := filepath.Split(path)
	if i := strings.IndexByte(name, ':'); i >= 0 {
		return filepath.Join(dir, name[:i])
	}
	return path
}

func (p *Policy) coveredAs(tool, pathLower string) *Rule {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, r := range p.rules {
		if r.Enforced && r.Kind == KindSubstrate && covers(r, pathLower) && !r.opensTo(tool) {
			return r
		}
	}
	return nil
}

func (p *Policy) coveredRespelled(tool, resolved string) (*Rule, error) {
	other, err := p.respelled(resolved)
	if err != nil {
		return nil, err
	}
	if other != "" {
		return p.coveredAs(tool, canonical(other)), nil
	}
	return nil, nil
}

func (p *Policy) respelled(resolved string) (string, error) {
	if !filepath.IsAbs(resolved) {
		return "", nil
	}
	placed := p.placeAnswers()
	kept, entries, cannot := placed.kept, placed.entries, placed.cannot
	if len(cannot) > 0 {
		return "", unasked(cannot)
	}

	if len(entries) > 0 {
		if li, err := os.Lstat(filepath.Clean(resolved)); err == nil {
			for _, e := range entries {
				if os.SameFile(li, e.info) && canonical(resolved) != canonical(e.path) {
					return e.path, nil
				}
			}
		}
	}
	if len(kept) == 0 {
		return "", nil
	}

	self := filepath.Clean(resolved)
	info, id, names, err := namesAt(self)
	regular := err == nil && info.Mode().IsRegular()
	rest := ""
	for at := self; ; {
		if err == nil {
			for _, k := range kept {
				if os.SameFile(info, k.info) && canonical(at) != canonical(k.path) {
					return filepath.Join(k.path, rest), nil
				}
			}
		}
		parent := filepath.Dir(at)
		if parent == at {
			break
		}
		rest = filepath.Join(filepath.Base(at), rest)
		at = parent
		info, err = os.Stat(at)
	}
	if !regular {
		return "", nil
	}
	inner, err := p.secondName(id, names)
	if err != nil || inner == "" || canonical(inner) == canonical(self) {
		return "", err
	}
	return inner, nil
}

type placed struct {
	kept, entries []known
	cannot        []unchecked
}

type known struct {
	path string
	info os.FileInfo
}

func (p *Policy) placeAnswers() *placed {
	p.mu.RLock()
	var places []*Rule
	for _, r := range p.rules {
		if r.Enforced && r.Kind == KindSubstrate && r.Path != "" {
			places = append(places, r)
		}
	}
	gone := strings.Join(p.gone, "\x00")
	p.mu.RUnlock()
	l := p.links
	if l != nil && l.steady {
		l.placedMu.Lock()
		got, ok := l.placed[gone]
		l.placedMu.Unlock()
		if ok {
			return got
		}
	}
	out := &placed{}

	asked := map[string]error{}
	for _, place := range places {
		for _, start := range placeStarts(place) {
			for at := start; ; at = filepath.Dir(at) {
				err, seen := asked[at]
				if !seen {
					var info os.FileInfo
					if p.isGone(at) {
						err = fs.ErrNotExist
					} else if info, err = p.statPlace(at); err == nil {
						out.kept = append(out.kept, known{at, info})
					} else if at == place.Path && notMade(err) {

						if li, lerr := p.lstatPlace(at); lerr == nil {
							out.entries = append(out.entries, known{at, li})
						}
					}
					asked[at] = err
				}
				if err == nil {
					break
				}
				if !notMade(err) {
					out.cannot = append(out.cannot, unchecked{place, err, stopOf(at)})
					break
				}
				if filepath.Dir(at) == at {
					break
				}
			}
		}
	}
	if l != nil && l.steady {
		l.placedMu.Lock()
		if l.placed == nil {
			l.placed = map[string]*placed{}
		}
		l.placed[gone] = out
		l.placedMu.Unlock()
	}
	return out
}

func placeStarts(place *Rule) []string {
	if place.Stem {
		return []string{place.Path, filepath.Dir(place.Path)}
	}
	return []string{place.Path}
}

func (p *Policy) KeptAs(file os.FileInfo, by *os.File) (*Rule, error) {
	return p.KeptAsFor("", file, by)
}

func (p *Policy) KeptAsFor(tool string, file os.FileInfo, by *os.File) (*Rule, error) {
	if file == nil {
		return nil, nil
	}
	p.mu.RLock()
	var places []*Rule
	for _, r := range p.rules {
		if r.Enforced && r.Kind == KindSubstrate && r.Path != "" && !r.opensTo(tool) {
			places = append(places, r)
		}
	}
	p.mu.RUnlock()
	var cannot []unchecked
	for _, place := range places {
		if p.isGone(place.Path) {
			continue
		}
		at := []string{place.Path}
		if place.Stem {
			var err error
			if at, err = stemEntries(place); err != nil {
				cannot = append(cannot, unchecked{place, err, stopOf(filepath.Dir(place.Path))})
				continue
			}
		}
		for _, path := range at {
			if p.isGone(path) {
				continue
			}
			info, err := os.Stat(path)
			if err == nil && os.SameFile(info, file) {
				return place, nil
			}
			if err != nil && !notMade(err) {
				cannot = append(cannot, unchecked{place, err, stopOf(path)})
				continue
			}
			if entry, err := os.Lstat(path); err == nil && os.SameFile(entry, file) {
				return place, nil
			}
		}
	}
	if len(cannot) > 0 {
		return nil, unasked(cannot)
	}
	if id, names, ok := namesOf(file, by); ok {
		inner, err := p.secondName(id, names)
		if err != nil {
			return nil, err
		}
		if inner != "" {
			return p.coveredAs(tool, canonical(inner)), nil
		}
	}
	return nil, nil
}

func stemEntries(place *Rule) ([]string, error) {
	dir := filepath.Dir(place.Path)
	f, err := os.Open(dir)
	if err != nil {
		if notMade(err) {
			return nil, nil
		}
		return nil, err
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range names {
		if path := filepath.Join(dir, name); covers(place, canonical(path)) {
			out = append(out, path)
		}
	}
	return out, nil
}

func notMade(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	for _, e := range openNothing {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

type unchecked struct {
	place *Rule
	err   error
	stop  Stop
}

func stopOf(failed string) Stop {
	above := filepath.Dir(failed)
	for {
		if _, err := os.Stat(above); err == nil {
			break
		}
		if filepath.Dir(above) == above {
			return Stop{Path: failed}
		}
		above = filepath.Dir(above)
	}
	rest, err := filepath.Rel(above, failed)
	if err != nil {
		return Stop{Path: failed}
	}
	at := above
	for _, name := range strings.Split(rest, string(filepath.Separator)) {
		at = filepath.Join(at, name)
		info, err := os.Lstat(at)
		if err != nil {
			return Stop{Path: at}
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if _, err := os.Stat(at); err != nil {
				return Stop{Path: at, Link: true}
			}
		}
	}
	return Stop{Path: failed}
}

func unasked(cannot []unchecked) *UncheckedError {
	var ids, names, errs []string
	var stops []Stop
	for _, c := range cannot {
		err := c.err
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		if !slices.Contains(ids, c.place.ID) {
			ids = append(ids, c.place.ID)
		}
		if name := filepath.Base(c.place.Path); !slices.Contains(names, name) {
			names = append(names, name)
		}
		if e := err.Error(); !slices.Contains(errs, e) {
			errs = append(errs, e)
		}
		if !slices.Contains(stops, c.stop) {
			stops = append(stops, c.stop)
		}
	}
	return &UncheckedError{Places: ids, Stops: stops,
		Reason: fmt.Sprintf("the host could not check %s, a place it keeps (%s), so it cannot tell any path apart from it until your operator clears that", strings.Join(names, ", "), strings.Join(errs, ", "))}
}

func (r *Rule) opensTo(tool string) bool {
	return r.ReadOpen && (tool == "read" || tool == "grep" || tool == "ls")
}

func (p *Policy) Places() []string { return p.placePaths(false) }

func (p *Policy) Kept() []string { return p.placePaths(true) }

func (p *Policy) PlaceRules() []*Rule {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var out []*Rule
	for _, r := range p.rules {
		if r.Enforced && r.Kind == KindSubstrate && r.Path != "" {
			c := *r
			c.Except = slices.Clone(r.Except)
			out = append(out, &c)
		}
	}
	return out
}

func (p *Policy) placePaths(outer bool) []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.placePathsLocked(outer)
}

func (p *Policy) placePathsLocked(outer bool) []string {
	var out []string
	for _, r := range p.rules {
		if r.Enforced && r.Kind == KindSubstrate && r.Path != "" && (outer || !r.Outer) {
			out = append(out, r.Path)
		}
	}
	return out
}

func (p *Policy) SetBoundary(enforced bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.setBoundaryLocked(enforced)
}

func (p *Policy) setBoundaryLocked(enforced bool) {
	for i, r := range p.rules {
		if r.Kind == KindBoundary && r.Enforced != enforced {
			moved := *r
			moved.Enforced = enforced
			p.rules[i] = &moved
		}
	}
}

func (p *Policy) Boundary() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.hasBoundary()
}

func (p *Policy) SetPlaces(rules []*Rule) {
	n := p.BeginNaming()
	n.Places, n.Lifted = rules, p.Lifted()
	n.Classify(Named)
	p.Publish(n)
}

func (p *Policy) Lifted() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.boundaryLifted()
}

type Naming struct {
	ticket uint64
	Places []*Rule

	outcome    UnnamedClass
	classified bool
	Lifted     bool

	Beside []*Rule
	roots  []string
	rooted bool
}

func (n *Naming) ForRoots(roots []string) { n.roots, n.rooted = slices.Clone(roots), true }

func (n *Naming) Classify(c UnnamedClass) { n.outcome, n.classified = c, true }

func (p *Policy) BeginNaming() Naming { return Naming{ticket: p.tickets.Add(1)} }

func (p *Policy) Publish(n Naming) (changed, published bool) { return p.publish(n, false) }

func (p *Policy) PublishMoving(n Naming) (changed, published bool) { return p.publish(n, true) }

func (p *Policy) publish(n Naming, move bool) (changed, published bool) {

	if !n.classified {
		return false, false
	}
	resolved := make([]*Rule, 0, len(n.Places))
	for _, r := range n.Places {
		resolved = append(resolved, r.resolved())
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	looked := n.ticket
	if move {

		n.ticket = p.tickets.Add(1)
		p.setBoundaryLocked(!n.Lifted)
	} else if n.ticket <= p.published || n.Lifted != p.boundaryLifted() {
		return false, false
	}
	p.published = n.ticket
	before, was := p.placePathsLocked(true), p.outerUnnamed
	kept := make([]*Rule, 0, len(p.rules)+len(resolved))
	for _, r := range p.rules {
		if r.Path == "" {
			kept = append(kept, r)
		}
	}
	p.rules = append(kept, resolved...)
	p.beside = p.beside[:0:0]
	for _, r := range n.Beside {
		p.beside = append(p.beside, r.resolved())
	}
	p.outerUnnamed = n.outcome
	p.roots, p.rooted = n.roots, n.rooted
	p.looked = looked
	return was != n.outcome || !slices.Equal(before, p.placePathsLocked(true)), true
}

func (r *Rule) resolved() *Rule {
	copyRule := *r
	if r.Stem {

		copyRule.Path = ResolveSlot(r.Path)
	} else {
		copyRule.Path = ResolvePath(r.Path)
	}
	copyRule.Except = make([]string, len(r.Except))
	for i, path := range r.Except {
		copyRule.Except[i] = ResolveSlot(path)
	}
	copyRule.placeLower = strings.TrimSuffix(canonical(copyRule.Path), "/")
	copyRule.exceptLower = make([]string, len(copyRule.Except))
	for i, e := range copyRule.Except {
		copyRule.exceptLower[i] = strings.TrimSuffix(canonical(e), "/")
	}
	return &copyRule
}

func ResolveSlot(path string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	path = filepath.Clean(path)
	return filepath.Join(ResolvePath(filepath.Dir(path)), filepath.Base(path))
}

func StemPath(path string) string {
	if abs, err := filepath.Abs(filepath.Dir(path)); err == nil {
		path = filepath.Join(abs, filepath.Base(path))
	}
	return ResolveSlot(path)
}

func ResolvePath(path string) string { return resolvePath(path, 0) }

func ResolveExisting(path string) (string, error) { return evalLinks(path) }

const unresolvable = `\\?\aii-unresolvable-link\`

func resolvePath(path string, depth int) string {
	if !filepath.IsAbs(path) {
		return path
	}
	if resolved, err := evalLinks(path); err == nil {
		return resolved
	}
	rest := ""
	dir := filepath.Clean(path)
	for {

		if target, linked, err := linkTarget(dir); linked {
			if err != nil || depth >= 40 {
				return unresolvable + filepath.Join(dir, rest)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(dir), target)
			}
			return resolvePath(filepath.Join(target, rest), depth+1)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return filepath.Join(dir, rest)
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
		if resolved, err := evalLinks(dir); err == nil {
			return filepath.Join(resolved, rest)
		}
	}
}

func canonical(path string) string {
	for i := 0; i < len(path); i++ {
		if path[i] >= utf8.RuneSelf {
			return filepath.ToSlash(strings.Map(foldRune, path))
		}
	}
	return filepath.ToSlash(strings.ToLower(path))
}

func lowered(path string) string {
	return filepath.ToSlash(strings.ToLower(path))
}

func patternMatchesPath(normPath, normPattern string) bool {
	if normPattern == "" {
		return false
	}
	dirOnly := strings.HasSuffix(normPattern, "/")
	pat := strings.Trim(normPattern, "/")
	if pat == "" {
		return false
	}
	for off := 0; off < len(normPath); {
		idx := strings.Index(normPath[off:], pat)
		if idx < 0 {
			return false
		}
		start := off + idx
		end := start + len(pat)
		leftOK := start == 0 || normPath[start-1] == '/' || (start == 2 && normPath[1] == ':' && normPath[0] >= 'a' && normPath[0] <= 'z')
		rightOK := (end == len(normPath) && !dirOnly) || (end < len(normPath) && normPath[end] == '/')
		if leftOK && rightOK {
			return true
		}
		off = start + 1
	}
	return false
}

func foldRune(r rune) rune {
	r = unicode.ToLower(r)
	least := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		least = min(least, f)
	}
	return unicode.ToLower(least)
}

func covers(r *Rule, pathLower string) bool {
	if r.Path == "" {
		return false
	}
	place := r.placeLower
	if place == "" {
		place = strings.TrimSuffix(canonical(r.Path), "/")
	}
	if r.Stem {
		if !strings.HasPrefix(pathLower, place) {
			return false
		}
	} else if pathLower != place && !strings.HasPrefix(pathLower, place+"/") {
		return false
	}
	for i, e := range r.Except {
		open := ""
		if i < len(r.exceptLower) {
			open = r.exceptLower[i]
		}
		if open == "" {
			open = strings.TrimSuffix(canonical(e), "/")
		}
		if pathLower == open || strings.HasPrefix(pathLower, open+"/") {
			return false
		}
	}
	return true
}

func (p *Policy) LocalFloor() string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	var reasons []string
	shown := map[string][]string{}
	for _, r := range p.rules {
		name := r.Pattern
		if name == "" && r.Path != "" {
			if name = r.Shown; name == "" {
				name = filepath.Base(r.Path)
			}
		}
		if r.Enforced && r.Kind == KindSubstrate && name != "" {
			if _, ok := shown[r.Reason]; !ok {
				reasons = append(reasons, r.Reason)
			}
			if !slices.Contains(shown[r.Reason], name) {
				shown[r.Reason] = append(shown[r.Reason], name)
			}
		}
	}
	var enforced []string
	for _, reason := range reasons {
		enforced = append(enforced, fmt.Sprintf("- **%s** — %s", strings.Join(shown[reason], "**, **"), reason))
	}

	var sb strings.Builder
	if p.boundaryLifted() {

		sb.WriteString(PlacesLifted)
	} else {
		sb.WriteString("## Your Walls\n\n")
		sb.WriteString("Your substrate files are protected. These are facts of your architecture — enforced below you, not rules you obey:\n\n")
	}
	for _, e := range enforced {
		sb.WriteString(e + "\n")
	}
	switch {
	case p.hasBoundary():
		sb.WriteString("\nYour structured file tools reach only your home directory and granted roots; paths outside fail.\n")
	case p.boundaryLifted():

		if p.outerUnnamed != Named {
			sb.WriteString("\n" + PlacesUnnamed + "\n")
		}

		sb.WriteString("\n" + BoundaryLifted + "\n")
	}
	return sb.String()
}

func (p *Policy) hasBoundary() bool {
	for _, r := range p.rules {
		if r.Kind == KindBoundary && r.Enforced {
			return true
		}
	}
	return false
}

func (p *Policy) boundaryLifted() bool {
	for _, r := range p.rules {
		if r.Kind == KindBoundary && !r.Enforced {
			return true
		}
	}
	return false
}

const PlacesLifted = "## Your Places\n\n" +
	"What each of these is, and what breaks if it is changed:\n\n"

const PlacesUnnamed = "Your host could not finish listing the places beside your home. " +
	"Other identities' records and credentials your host borrows may be missing from the list above."

const BoundaryLifted = "Your operator has turned the sandbox off: your file tools and your shell reach any path the account you run as can reach. " +
	"Nothing is refused to them while it is off, the places above included: your own record, keys and store, the program's own files, and other identities' records. " +
	"The account's own permissions are the only limit."
