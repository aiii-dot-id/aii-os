package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/bbb"
)

type rpcError struct {
	Code    int        `json:"code"`
	Message string     `json:"message"`
	Data    *errorData `json:"data,omitempty"`
}

type errorData struct {
	ReasonCode string `json:"reasonCode"`
	DeniedAt   string `json:"denied_at,omitempty"`
}

type invokeParams struct {
	AcceptResultEncoding string          `json:"accept_result_encoding"`
	Operation            string          `json:"operation"`
	PluginOperation      string          `json:"plugin_operation"`
	Target               json.RawMessage `json:"target"`
	Arguments            json.RawMessage `json:"arguments"`
	WorkDoneToken        json.RawMessage `json:"work_done_token"`
	Grant                json.RawMessage `json:"grant"`
	ParentRuntimeCallID  string          `json:"parent_runtime_call_id"`
}

type externalReceipt struct {
	Success          bool   `json:"success"`
	TransportOutcome bool   `json:"transport_outcome"`
	ProtocolStatus   *int   `json:"protocol_status"`
	OperationOutcome bool   `json:"operation_outcome"`
	DeliveryOutcome  *bool  `json:"delivery_outcome,omitempty"`
	AuditPersisted   bool   `json:"audit_persisted"`
	HostAuthored     bool   `json:"host_authored"`
	ID               string `json:"id"`
	Timestamp        string `json:"timestamp"`
	PluginID         string `json:"plugin_id"`
	PluginVersion    string `json:"plugin_version,omitempty"`
	PackageHash      string `json:"package_hash,omitempty"`
	Tier             string `json:"tier"`
	Operation        string `json:"operation"`
	PluginOperation  string `json:"plugin_operation,omitempty"`
	Target           string `json:"target"`
	Detail           string `json:"detail,omitempty"`

	Method string `json:"method,omitempty"`
	Effect string `json:"effect,omitempty"`
}

func KnownEffects(s string) bool {
	switch s {
	case "", EffectsReadInternal, EffectsReadExternal, EffectsWriteLocal, EffectsWriteExternal, EffectsExec:
		return true
	}
	return false
}

func IsReadEffect(effects string) bool {
	return effects == EffectsReadInternal || effects == EffectsReadExternal
}

func (b *Binding) InvokeRefused(operation, detail, effect string) {
	if b == nil || b.host == nil {
		return
	}
	now := time.Now().UTC()
	rec := externalReceipt{
		TransportOutcome: true, AuditPersisted: true, HostAuthored: true,
		ID:              fmt.Sprintf("invoke-%d-%d", now.UnixNano(), b.host.counter.Add(1)),
		Timestamp:       now.Format(time.RFC3339Nano),
		PluginID:        b.pluginID,
		PluginVersion:   b.release.Version,
		PackageHash:     b.release.PackageHash,
		Tier:            b.tier.String(),
		Operation:       opInvokeResult,
		PluginOperation: operation,
		Detail:          detail,
		Effect:          effect,
	}

	raw, err := json.Marshal(rec)
	if err == nil {
		err = b.host.cfg.Store.AppendPluginReceipt(rec.ID, b.pluginID, opInvokeResult, "", false, raw)
	}
	if err != nil {
		logsink.Error("broker.error", "%s: the receipt of a refused %s answer was not recorded: %v", b.pluginID, operation, err)
	}
}

type successResult struct {
	Success         bool            `json:"success"`
	OK              bool            `json:"ok"`
	Status          string          `json:"status"`
	OperationResult json.RawMessage `json:"operation_result"`
	ExternalReceipt json.RawMessage `json:"external_receipt"`
}

type failureResult struct {
	Success         bool            `json:"success"`
	OK              bool            `json:"ok"`
	Status          string          `json:"status"`
	Reason          string          `json:"reason"`
	ReasonCode      string          `json:"reasonCode"`
	ReasonCodeSnake string          `json:"reason_code"`
	OperationResult json.RawMessage `json:"operation_result,omitempty"`
	ExternalReceipt json.RawMessage `json:"external_receipt"`
}

type outcome struct {
	buffered        *bufferedPayload
	status          string
	reason          string
	operationResult json.RawMessage
	transportOK     bool
	protocolStatus  *int
	detail          string
	method          string
	effect          string
}

func (b *Binding) Dispatch(ctx context.Context, method string, params []byte) ([]byte, error) {

	if b == nil {
		return errorReply(rpcForbidden, "this plugin holds no capability binding",
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}

	pol := b.host.snapshot()
	if b.host.afterSnapshot != nil {
		b.host.afterSnapshot()
	}

	if b.grant(pol).isEmpty() && !asksSettings(method, params) {
		return errorReply(rpcForbidden,
			fmt.Sprintf("no capability is granted to plugin %s; invoke-call denied", b.pluginID),
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}
	if b.closed.Load() {

		return errorReply(rpcForbidden, "this plugin's activation has ended",
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}
	if overhead := bbb.ReplyFrameOverhead(ctx); overhead > 0 {
		if overhead >= bbb.MaxControlFrameBytes {
			return nil, fmt.Errorf("broker: transport envelope leaves no room for the result")
		}
		b = &Binding{activationState: b.activationState, replyOverhead: overhead}
	}
	reply, err := b.dispatch(ctx, method, params, pol)
	if err != nil {
		return nil, err
	}
	if len(reply) > bbb.MaxControlFrameBytes-b.replyOverhead {

		return nil, fmt.Errorf("broker: produced a %d-byte reply over the %d-byte plugin frame ceiling", len(reply), bbb.MaxControlFrameBytes-b.replyOverhead)
	}
	return reply, nil
}

func (b *Binding) dispatch(ctx context.Context, method string, params []byte, pol policySnapshot) ([]byte, error) {
	if method != methodInvokeCall {

		return errorReply(rpcForbidden, fmt.Sprintf("no %s surface in the step-4 broker; denied", method),
			&errorData{ReasonCode: reasonPolicyDeny})
	}

	var p invokeParams
	if err := json.Unmarshal(params, &p); err != nil {
		return errorReply(-32602, "params must be a JSON object", nil)
	}
	if p.Operation == "" {

		return errorReply(-32602, "operation (string) required", nil)
	}
	if len(p.Grant) > 0 {

		return errorReply(-32602, "grant is retired; invoke.call evaluates capability per request", nil)
	}
	if len(p.WorkDoneToken) > 0 {

		return errorReply(-32602, "work_done_token requires negotiated rpc.cancel capability", nil)
	}

	if sc := b.scope.Load(); sc != nil && sc.Validation && !answersChecks(p.Operation) {
		return errorReply(rpcForbidden,
			fmt.Sprintf("operation %s is one of its publisher's checks, which read nothing of the identity's and write nothing; %s is refused during one", sc.Operation, p.Operation),
			&errorData{ReasonCode: reasonValidationDeny, DeniedAt: deniedAtCapEval})
	}

	if sc := b.scope.Load(); sc != nil && sc.ContextRead && !operations[p.Operation].contextRead {
		return errorReply(rpcForbidden, "predecision context permits local inspection only; "+p.Operation+" is refused",
			&errorData{ReasonCode: "CONTEXT_READ_ONLY", DeniedAt: deniedAtCapEval})
	}

	if !passesSAFEGate(p.Operation) && b.host.cfg.InSAFE != nil && b.host.cfg.InSAFE() {
		return errorReply(rpcForbidden,
			fmt.Sprintf("this identity is in SAFE; %s is refused while it holds", p.Operation),
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}

	if b.grant(pol).ReadOnly && opMutates(p.Operation) {
		return errorReply(rpcForbidden,
			fmt.Sprintf("plugin %s is granted read only; %s writes", b.pluginID, p.Operation),
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}

	if usesStorage(p.Operation) {
		var finish func()
		var admitted bool
		ctx, finish, admitted = b.admitStorage(ctx)
		if !admitted {
			return errorReply(rpcForbidden, "this plugin's storage is retiring or being cleared",
				&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
		}
		defer finish()
		began := time.Now()
		defer func() { b.noteSlowStorage(p.Operation, time.Since(began)) }()
	}

	switch p.Operation {
	case opInteractionQuery, opInteractionRead:
		return b.dispatchInteraction(ctx, p, b.grant(pol))
	case opKVPut, opKVGet, opKVDelete, opKVList:
		return b.dispatchKV(ctx, p, b.grant(pol))
	case opMemoryRemember, opMemoryRecall:
		return b.dispatchMemory(ctx, p, b.grant(pol))
	case opEmbeddingsCreate:
		return b.dispatchEmbeddings(ctx, p, b.grant(pol))
	case opSettingsGet:
		return b.dispatchSettings(p)
	case opToolsPublish, opToolsWithdraw:
		return b.dispatchTools(p, b.grant(pol))
	case opHTTPGet, opHTTPPost, opHTTPPut, opHTTPPatch, opHTTPDelete:
		return b.dispatchHTTP(ctx, p, pol)
	case opHTTPRead:
		return b.dispatchHTTPRead(p)
	case opHTTPClose:
		return b.dispatchHTTPClose(p)
	case opFSList, opFSRead, opFSWrite, opFSDelete, opFSPublish:
		return b.dispatchFS(p, pol)
	case opVoiceObserve:
		return b.dispatchVoiceObserve(ctx, p, b.grant(pol))
	default:

		return errorReply(rpcForbidden,
			fmt.Sprintf("operation %q is not allowed for any capability this broker serves", p.Operation),
			&errorData{ReasonCode: reasonOpNotAllowed, DeniedAt: deniedAtCapEval})
	}
}

func errorReply(code int, message string, data *errorData) ([]byte, error) {
	raw, err := json.Marshal(rpcError{Code: code, Message: message, Data: data})
	if err != nil {
		return nil, fmt.Errorf("broker: encode error reply: %w", err)
	}
	return raw, nil
}

func (b *Binding) resultReply(operation, pluginOperation, target string, o outcome) ([]byte, error) {

	var deliveryFailure string
	var deliveryErr error
	if o.buffered != nil {
		deliveryFailure, deliveryErr = o.buffered.prepare(operation, &o)
	} else if len(o.operationResult) > maxOperationResultBytes {
		deliveryFailure = reasonNetResponseTooBig
		o.detail = fmt.Sprintf("encoded result of %d bytes exceeds the plugin frame budget", len(o.operationResult))
		o.operationResult = nil
	}
	now := time.Now().UTC()
	rec := externalReceipt{
		Success:          o.status == statusSucceeded,
		TransportOutcome: o.transportOK,
		ProtocolStatus:   o.protocolStatus,
		OperationOutcome: o.status == statusSucceeded,
		AuditPersisted:   true,
		HostAuthored:     true,

		ID:              fmt.Sprintf("invoke-%d-%d", now.UnixNano(), b.host.counter.Add(1)),
		Timestamp:       now.Format(time.RFC3339Nano),
		PluginID:        b.pluginID,
		PluginVersion:   b.release.Version,
		PackageHash:     b.release.PackageHash,
		Tier:            b.tier.String(),
		Operation:       operation,
		PluginOperation: pluginOperation,
		Target:          target,
		Detail:          o.detail,
		Method:          o.method,
		Effect:          o.effect,
	}

	limit := bbb.MaxControlFrameBytes - b.replyOverhead
	pending, err := budgetGuestReply(o, rec, deliveryFailure, false, deliveryErr, limit)
	if err != nil {
		return nil, err
	}
	saved, err := budgetGuestReply(o, rec, deliveryFailure, true, deliveryErr, limit)
	if err != nil {
		return nil, err
	}

	if later := b.host.cfg.Later; later != nil && answersFirst(operation) && b.host.holdReceipt() {
		queuedAudit := pending.audit
		if later(func() {
			defer b.host.inflightReceipts.Add(-1)
			if err := b.host.cfg.Store.AppendPluginReceipt(rec.ID, b.pluginID, operation, target, rec.Success, queuedAudit); err != nil {
				logsink.Error("broker.error", "%s: the receipt of a %s answer was not recorded: %v", b.pluginID, operation, err)
			}
		}) {
			return pending.wire, pending.err
		}
		b.host.inflightReceipts.Add(-1)
	}
	if err := b.host.cfg.Store.AppendPluginReceipt(rec.ID, b.pluginID, operation, target, rec.Success, saved.audit); err != nil {
		return pending.wire, pending.err
	}
	return saved.wire, saved.err
}
