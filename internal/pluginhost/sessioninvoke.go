package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/supervisor"
)

const SessionOperationCeiling = 60 * time.Second

type sessionInvoker struct {
	voice   func() *VoiceSession
	ceiling time.Duration
}

func (s sessionInvoker) Invoke(ctx context.Context, frame []byte) ([]byte, error) {
	var req struct {
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(frame, &req); err != nil {
		return nil, fmt.Errorf("pluginhost: encode a resident operation: %w", err)
	}
	var v *VoiceSession
	if s.voice != nil {
		v = s.voice()
	}
	if v == nil {
		return nil, errors.New("pluginhost: this activation has no resident session lane")
	}
	if !v.Alive() {
		return nil, fmt.Errorf("%w: %s", ErrSessionDead, v.FaultReason())
	}
	ceiling := s.ceiling
	if ceiling <= 0 {
		ceiling = SessionOperationCeiling
	}
	_, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ceiling)
		defer cancel()
	}
	raw, err := v.c.ControlParams(ctx, req.Params)
	if err != nil {

		var refused *supervisor.SessionRefusedError
		if errors.As(err, &refused) {
			return json.Marshal(map[string]any{
				"jsonrpc": "2.0", "id": harnessRequestID, "error": json.RawMessage(refused.Err),
			})
		}
		if !hasDeadline && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("pluginhost: resident session operation exceeded the fixed %s ceiling: %w", ceiling, err)
		}
		return nil, err
	}
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`)
	}
	return json.Marshal(map[string]any{"jsonrpc": "2.0", "id": harnessRequestID, "result": raw})
}
