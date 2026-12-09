package audio

import (
	"errors"
	"testing"
)

func TestRetiringEndpointFollowsItsLastHoldAndPreservesReplacement(t *testing.T) {
	p := NewPlane()
	original := &Endpoint{ID: "page-speaker", Sink: NewCaptureSink(mono16k)}
	if err := p.Register(original); err != nil {
		t.Fatal(err)
	}
	bind := func() *Binding {
		t.Helper()
		b, err := p.BindOutput("same-session", original.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first, second := bind(), bind()
	p.Retire(original)
	if err := p.Unregister(original.ID); !errors.Is(err, ErrEndpointBusy) {
		t.Fatalf("bound unregister = %v", err)
	}
	if _, err := p.BindOutput("same-session", original.ID, true); !errors.Is(err, ErrEndpointBusy) {
		t.Fatalf("new hold on retiring endpoint = %v", err)
	}
	second.Release()
	if eps := p.Endpoints(); len(eps) != 1 || eps[0].BoundTo != "same-session" {
		t.Fatalf("first binding lost its endpoint: %+v", eps)
	}
	first.Release()
	if eps := p.Endpoints(); len(eps) != 0 {
		t.Fatalf("retired endpoint survived the last release: %+v", eps)
	}
	next := &Endpoint{ID: original.ID, Sink: NewCaptureSink(mono16k)}
	if err := p.Register(next); err != nil {
		t.Fatal(err)
	}

	p.Retire(original)
	first.Release()
	if eps := p.Endpoints(); len(eps) != 1 || eps[0].ID != next.ID || eps[0].BoundTo != "" {
		t.Fatalf("replacement changed: %+v", eps)
	}
	p.Retire(next)
	if len(p.Endpoints()) != 0 {
		t.Fatal("unbound retirement was not immediate")
	}
}
