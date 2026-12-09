package firewall

import "slices"

type UnnamedClass uint8

const (
	Named UnnamedClass = iota
	UnnamedOtherSlots
	UnnamedProcessTable
	UnnamedUpdateFiles
	UnnamedStartFiles
	UnnamedProviderTable
	UnnamedMachineService

	UnnamedUnforeseen
)

func (c UnnamedClass) Label() string {
	switch c {
	case UnnamedOtherSlots:
		return "other identities' slots"
	case UnnamedProcessTable:
		return "process table"
	case UnnamedUpdateFiles:
		return "program update files"
	case UnnamedStartFiles:
		return "login start files"
	case UnnamedProviderTable:
		return "provider table"
	case UnnamedMachineService:
		return "machine service link and stores"
	case Named:
		return ""
	}

	return "places beside the home"
}

func (p *Policy) OuterUnchecked() error {
	p.mu.RLock()
	class := p.outerUnnamed
	p.mu.RUnlock()
	if class == Named {
		return nil
	}
	return &UncheckedError{
		Places: []string{"sub.outer"},
		Reason: "the host could not check the " + class.Label() + " while naming the places beside the home, so it cannot tell any path apart from them until your operator repairs that",
		Class:  class,
	}
}

func (p *Policy) NamedFor(roots []string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()

	return p.published > 0 && p.rooted && p.outerUnnamed == Named && slices.Equal(p.roots, roots)
}

func (p *Policy) NamedRoots() (roots []string, ok bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return slices.Clone(p.roots), p.rooted
}

func (p *Policy) Begun() uint64 { return p.tickets.Load() }

func (p *Policy) AnsweredSince(since uint64, roots []string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.looked > since && p.rooted && slices.Equal(p.roots, roots)
}

func (p *Policy) NameInTurn(arrived uint64, roots func() []string, name func()) {
	p.turn.Lock()
	defer p.turn.Unlock()
	if p.AnsweredSince(arrived, roots()) {
		return
	}
	name()
}

func (p *Policy) Unnamed() UnnamedClass {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.outerUnnamed
}
