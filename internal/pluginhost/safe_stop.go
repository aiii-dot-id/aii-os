package pluginhost

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/aiii-dot-id/aii-os/internal/hold"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/supervisor"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

var testHookSafeAtDispatchCheck func(pluginID string)

type slotCall struct {
	safe atomic.Pointer[hold.Hold]
}

func (ap *ActivePlugin) Native() bool {
	return ap != nil && packagefmt.NativeRuntime(ap.Runtime)
}

func (ap *ActivePlugin) MarkStoppedBySafe(h hold.Hold) {
	if ap == nil {
		return
	}
	h = h.HostOwned()
	ap.safeStop.CompareAndSwap(nil, &h)
	if c := ap.slotCall.Load(); c != nil {
		c.safe.CompareAndSwap(nil, &h)
	}
}

func (ap *ActivePlugin) StoppedBySafe() (hold.Hold, bool) {
	if ap == nil {
		return hold.Hold{}, false
	}
	if h := ap.safeStop.Load(); h != nil {
		return *h, true
	}
	return hold.Hold{}, false
}

func (ap *ActivePlugin) TakeBackTools() {
	if ap == nil || ap.reg == nil {
		return
	}
	for _, name := range ap.Tools() {
		ap.reg.Deregister(name)
	}
}

func (ap *ActivePlugin) CloseChild(ctx context.Context) error {
	if ap == nil || ap.sup == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, ap.StopBudget())
	defer cancel()
	return ap.sup.CloseContext(ctx)
}

func (ap *ActivePlugin) beginSlotCall() (*slotCall, func()) {
	call := &slotCall{}
	if ap == nil {
		return call, func() {}
	}
	ap.slotCall.Store(call)
	return call, func() { ap.slotCall.CompareAndSwap(call, nil) }
}

func (ap *ActivePlugin) safeRefusal() (tools.Result, bool) {
	h, ok := ap.StoppedBySafe()
	if !ok {
		return tools.Result{}, false
	}
	return tools.SafeSuspendedRefusal(h), true
}

func (ap *ActivePlugin) safeEnded(call *slotCall, err error) (tools.Result, bool) {
	var h *hold.Hold
	if call != nil {
		h = call.safe.Load()
	}
	if h == nil && ap != nil {
		h = ap.safeStop.Load()
	}
	if h == nil {
		return tools.Result{}, false
	}
	var stopped *supervisor.HostStopError
	var unavailable *supervisor.UnavailableError
	switch {
	case errors.As(err, &stopped) && stopped.Dispatched:
		return tools.SafeStopped(h.Reason), true
	case errors.As(err, &stopped), errors.As(err, &unavailable), errors.Is(err, supervisor.ErrGenerationChanged):
		return tools.SafeSuspendedRefusal(*h), true
	}
	return tools.Result{}, false
}
