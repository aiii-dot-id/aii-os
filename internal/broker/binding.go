package broker

import (
	"context"
	"errors"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type Binding struct {
	*activationState

	replyOverhead int
}

type activationState struct {
	host     *Host
	pluginID string
	tier     packagefmt.Tier
	envelope []string
	release  Release

	activation string
	lifetime   context.Context
	cancel     context.CancelFunc

	lifecycleMu  sync.Mutex
	storageCalls int
	storageIdle  chan struct{}
	cleaning     chan struct{}

	scope atomic.Pointer[OperationScope]

	settings func() map[string]any
	declared func() map[string]any

	streamsMu sync.Mutex
	streams   map[string]*httpStream
	streamSeq uint64
	streamCap int

	streamsHeld int

	privateDir     string
	filesCap       int
	filesMu        sync.Mutex
	sandboxWritten int

	publisher Publisher

	closed atomic.Bool
}

func (b *Binding) storageScope() store.PluginScope {
	return store.PluginScope{PluginID: b.pluginID, Activation: b.activation}
}

func (b *Binding) ClearTempScope() error {
	return b.clearTempScope(context.Background(), false)
}

func (b *Binding) Close() error {
	return b.CloseContext(context.Background())
}

func (b *Binding) CloseContext(ctx context.Context) error {
	return b.clearTempScope(ctx, true)
}

func (b *Binding) clearTempScope(ctx context.Context, retire bool) error {
	if b == nil {
		return nil
	}
	for {
		b.lifecycleMu.Lock()
		if retire {
			b.closed.Store(true)
		}
		if done := b.cleaning; done != nil {
			b.lifecycleMu.Unlock()
			if retire {
				b.cancel()
			}
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		done := make(chan struct{})
		b.cleaning = done
		idle := b.storageIdle
		b.lifecycleMu.Unlock()
		defer func() {
			b.lifecycleMu.Lock()
			b.cleaning = nil
			close(done)
			b.lifecycleMu.Unlock()
		}()
		if retire {
			b.cancel()
			b.endStreams("closed with the activation")
		}
		if idle != nil {
			select {
			case <-idle:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.Join(b.clearTempFiles(),
			leftUnderSAFE(b.host.cfg.Store.PluginKVClearTemp(b.storageScope())),
			leftUnderSAFE(b.host.cfg.Store.PluginMemoryClearTemp(b.storageScope())))
	}
}

func leftUnderSAFE(err error) error {
	if errors.As(err, new(*store.FrozenError)) {
		return nil
	}
	return err
}

func (b *Binding) admitStorage(ctx context.Context) (context.Context, func(), bool) {
	b.lifecycleMu.Lock()
	if b.closed.Load() || b.cleaning != nil {
		b.lifecycleMu.Unlock()
		return ctx, nil, false
	}
	if b.storageCalls == 0 {
		b.storageIdle = make(chan struct{})
	}
	b.storageCalls++
	b.lifecycleMu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(b.lifetime, cancel)
	return ctx, func() {
		stop()
		cancel()
		b.lifecycleMu.Lock()
		b.storageCalls--
		if b.storageCalls == 0 {
			close(b.storageIdle)
			b.storageIdle = nil
		}
		b.lifecycleMu.Unlock()
	}, true
}

func (b *Binding) SetStreamCap(n int) {
	if b == nil {
		return
	}
	b.streamCap = n
}

func (b *Binding) PluginID() string { return b.pluginID }

type OperationScope struct {
	Operation    string
	Effects      string
	Capabilities []string
	Declared     bool
	Validation   bool

	ContextRead   bool
	WorkSession   string
	SessionReason string
	CallID        string

	DeliveredSession string
}

func (b *Binding) BeginOperation(s OperationScope) {
	if b == nil {
		return
	}
	b.scope.Store(&s)
}

func (b *Binding) EndOperation() {
	if b == nil {
		return
	}
	b.scope.Store(nil)

	b.endStreams("closed at the operation's end")
}

func (b *Binding) noteSlowStorage(operation string, took time.Duration) {
	from := b.host.cfg.SlowStorageCall
	if from <= 0 {
		from = slowStorageCallDefault
	}
	if took < from {
		return
	}
	logsink.Warn("broker.budget", "plugin %s: %s took %s on this machine's storage (said from %s: plugins.runtime.slow_storage_call_ms)", b.pluginID, operation, took.Round(time.Millisecond), from)
}
