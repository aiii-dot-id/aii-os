package firewall

import (
	"strings"
	"testing"
)

func TestAPolicyNoNamingWasPublishedToHasNamedNothing(t *testing.T) {
	p := DefaultPolicy()
	if p.NamedFor(nil) {
		t.Error("a policy no naming was published to counts as named")
	}
	left := p.BeginNaming()
	left.ForRoots([]string{"/granted"})
	if _, published := p.Publish(left); published {
		t.Error("a naming whose outcome nothing set was published")
	}
	if p.NamedFor([]string{"/granted"}) {
		t.Error("a naming whose outcome nothing set counts as named")
	}
	n := p.BeginNaming()
	n.ForRoots([]string{"/granted"})
	n.Classify(Named)
	if _, published := p.Publish(n); !published {
		t.Fatal("rig: the classified naming was not published")
	}
	if !p.NamedFor([]string{"/granted"}) {
		t.Error("a naming that named every place, published for these roots, does not count as named for them")
	}
	if p.NamedFor(nil) {
		t.Error("a naming published for other roots counts as named for none")
	}
}

func TestEveryClassARefusalCanCarryHasWords(t *testing.T) {
	for _, c := range []UnnamedClass{UnnamedUnforeseen, UnnamedUnforeseen + 1, 99} {
		if c.Label() == "" {
			t.Errorf("class %d has no label", c)
		}
		p := DefaultPolicy()
		n := p.BeginNaming()
		n.Classify(c)
		p.Publish(n)
		if err := p.OuterUnchecked(); err == nil || strings.Contains(err.Error(), "the  while") {
			t.Errorf("class %d: the refusal is %v", c, err)
		}
	}
	if Named.Label() != "" {
		t.Errorf("Named has the label %q", Named.Label())
	}
}
