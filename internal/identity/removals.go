package identity

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/llm/wire"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

type tellingWriter interface {
	AppendTelling(ledger.EventType, int, any, string) (*ledger.Event, []secretscreen.Hit, error)
}

type removals struct {
	mu   sync.Mutex
	hits []secretscreen.Hit
}

type removalsKey struct{}

func withRemovals(ctx context.Context) (context.Context, *removals) {
	if _, ok := ctx.Value(removalsKey{}).(*removals); ok {
		return ctx, nil
	}
	r := &removals{}
	return context.WithValue(ctx, removalsKey{}, r), r
}

func (r *removals) add(hits []secretscreen.Hit) {
	if r == nil || len(hits) == 0 {
		return
	}
	r.mu.Lock()
	r.hits = append(r.hits, hits...)
	r.mu.Unlock()
}

func (r *removals) tell(out string, err error) (string, error) {
	if r == nil {
		return out, err
	}
	r.mu.Lock()
	hits := append([]secretscreen.Hit(nil), r.hits...)
	r.mu.Unlock()
	if len(hits) == 0 {
		return out, err
	}
	said := make([]string, len(hits))
	for i, h := range hits {
		said[i] = secretscreen.Sentence(h)
	}
	words := strings.Join(said, " ")
	if err != nil {
		return out, fmt.Errorf("%w\n\n%s", err, words)
	}
	if out == "" {
		return words, nil
	}
	return out + "\n\n" + words, nil
}

type WrittenLedgerSeq struct {
	mu  sync.Mutex
	seq uint64
}

type writtenLedgerSeqKey struct{}

func WithWrittenLedgerSeq(ctx context.Context) (context.Context, *WrittenLedgerSeq) {
	if w, ok := ctx.Value(writtenLedgerSeqKey{}).(*WrittenLedgerSeq); ok {
		return ctx, w
	}
	w := &WrittenLedgerSeq{}
	return context.WithValue(ctx, writtenLedgerSeqKey{}, w), w
}

func (w *WrittenLedgerSeq) Record(seq uint64) {
	if w == nil || seq == 0 {
		return
	}
	w.mu.Lock()
	if w.seq == 0 {
		w.seq = seq
	}
	w.mu.Unlock()
}

func (w *WrittenLedgerSeq) Seq() uint64 {
	if w == nil {
		return 0
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seq
}

func (e *Engine) append(ctx context.Context, eventType ledger.EventType, ring int, payload any) (*ledger.Event, error) {
	model := wire.ModelIDFromContext(ctx)
	var (
		evt *ledger.Event
		err error
	)
	if w, ok := e.ledger.(tellingWriter); ok {
		var hits []secretscreen.Hit
		evt, hits, err = w.AppendTelling(eventType, ring, payload, model)
		if r, ok := ctx.Value(removalsKey{}).(*removals); ok {
			r.add(hits)
		}
	} else {
		evt, err = e.ledger.Append(eventType, ring, payload, model)
	}

	if evt != nil && evt.Seq > 0 {
		if w, ok := ctx.Value(writtenLedgerSeqKey{}).(*WrittenLedgerSeq); ok {
			w.Record(evt.Seq)
		}
	}
	return evt, err
}
