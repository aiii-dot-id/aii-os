package pluginhost

import (
	"errors"
	"testing"
)

func TestAnAdmittedOpenWhoseFormatTheHostRefusesIsAFormatFault(t *testing.T) {
	const sent = "/home/someone/private.pcm"
	p := newCheckProbe(t, "fmt-1")
	done := make(chan error, 1)
	go func() { done <- p.v.OpenWithAudio(p.ctx, "fmt-1", p.b, nil) }()
	id := p.read("speech.session.open")
	p.reply(id, `{"accepted":true,"audio":{"format":"`+sent+`","input":{"rate":16000,"channels":1},"output":{"rate":16000,"channels":1}}}`)
	var refused *FormatRefusedError
	if err := <-done; !errors.As(err, &refused) {
		t.Fatalf("an admission with a format the host cannot carry is a typed refusal: %v", err)
	}
	o := p.v.OutcomeFor("fmt-1")
	if kind, faulted := o.HostFaultKind(); !faulted || kind != FaultFormat {
		t.Fatalf("the refused admission's host fault is %q (faulted %v), want %q", kind, faulted, FaultFormat)
	}
	p.read("speech.session.close")
}
