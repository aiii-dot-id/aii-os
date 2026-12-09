package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/store"
)

func (b *Binding) dispatchKVList(p invokeParams) ([]byte, error) {
	var target struct {
		Prefix string `json:"prefix"`
	}
	if len(p.Target) > 0 {
		if err := json.Unmarshal(p.Target, &target); err != nil {
			return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
				status: statusDenied, reason: reasonTargetInvalid, detail: "target must be an object"})
		}
	}
	if len(target.Prefix) > b.host.cfg.maxKVKeyBytes() || strings.ContainsRune(target.Prefix, 0) {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
			status: statusDenied, reason: reasonTargetInvalid,
			detail: fmt.Sprintf("kv.list target.prefix must be at most %d bytes without NUL", b.host.cfg.maxKVKeyBytes())})
	}
	limit := b.host.cfg.maxKVKeys()
	var args struct {
		Limit int `json:"limit"`
	}
	if len(p.Arguments) > 0 {
		if err := json.Unmarshal(p.Arguments, &args); err != nil {
			return b.resultReply(p.Operation, p.PluginOperation, target.Prefix, outcome{
				status: statusDenied, reason: reasonArgumentInvalid, detail: "arguments must be an object"})
		}
	}
	if args.Limit > 0 && args.Limit < limit {
		limit = args.Limit
	}
	keys, truncated, err := b.host.cfg.Store.PluginKVList(b.storageScope(), target.Prefix, limit)
	if err != nil {
		return nil, fmt.Errorf("broker: kv.list: %w", err)
	}
	if keys == nil {
		keys = []string{}
	}
	or, _ := json.Marshal(map[string]any{"prefix": target.Prefix, "keys": keys, "truncated": truncated})
	return b.resultReply(p.Operation, p.PluginOperation, target.Prefix, outcome{
		status: statusSucceeded, transportOK: true, operationResult: or})
}

func (b *Binding) dispatchKV(_ context.Context, p invokeParams, g Grant) ([]byte, error) {

	if !b.envelopeHas(capRing4KV) {
		return errorReply(rpcForbidden,
			fmt.Sprintf("%s is not in plugin %s's signed capability envelope", capRing4KV, b.pluginID),
			&errorData{ReasonCode: reasonNotInEnvelope, DeniedAt: deniedAtCapEval})
	}
	if !g.KV {
		return errorReply(rpcForbidden,
			fmt.Sprintf("kv is not granted to plugin %s; the operator grants storage in plugins.grants", b.pluginID),
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}
	if r, denied := b.scopeDenies(p.Operation, capRing4KV); denied {
		return r, nil
	}
	if p.Operation == opKVList {
		return b.dispatchKVList(p)
	}

	var target struct {
		Key string `json:"key"`
	}
	if len(p.Target) > 0 {
		if err := json.Unmarshal(p.Target, &target); err != nil {
			return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
				status: statusDenied, reason: reasonTargetInvalid, detail: "target must be an object"})
		}
	}
	key := target.Key
	if key == "" || len(key) > b.host.cfg.maxKVKeyBytes() || strings.ContainsRune(key, 0) {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
			status: statusDenied, reason: reasonTargetInvalid,
			detail: fmt.Sprintf("kv target.key must be 1..%d bytes without NUL", b.host.cfg.maxKVKeyBytes())})
	}

	temp := !b.tier.PublisherProven()
	st := b.host.cfg.Store

	switch p.Operation {
	case opKVPut:
		var args struct {
			Value *string `json:"value"`
		}
		if len(p.Arguments) > 0 {
			if err := json.Unmarshal(p.Arguments, &args); err != nil {
				return b.resultReply(p.Operation, p.PluginOperation, key, outcome{
					status: statusDenied, reason: reasonArgumentInvalid, detail: "arguments must be an object"})
			}
		}
		if args.Value == nil {
			return b.resultReply(p.Operation, p.PluginOperation, key, outcome{
				status: statusDenied, reason: reasonArgumentInvalid, detail: "kv.put requires arguments.value (string)"})
		}
		if len(*args.Value) > b.host.cfg.maxKVValueBytes() {
			return b.resultReply(p.Operation, p.PluginOperation, key, outcome{
				status: statusFailed, reason: reasonKVValueTooLarge,
				detail: fmt.Sprintf("value of %d bytes exceeds the %d-byte ceiling", len(*args.Value), b.host.cfg.maxKVValueBytes())})
		}
		err := st.PluginKVPut(b.storageScope(), key, *args.Value, temp, b.host.cfg.maxKVKeys(), b.host.cfg.maxKVTotalBytes())
		if errors.Is(err, store.ErrPluginKVQuota) {
			return b.resultReply(p.Operation, p.PluginOperation, key, outcome{
				status: statusFailed, reason: reasonKVQuotaExceeded, detail: err.Error()})
		}
		if err != nil {
			return nil, fmt.Errorf("broker: kv.put: %w", err)
		}
		scope := "persistent"
		if temp {
			scope = "temp"
		}
		or, _ := json.Marshal(map[string]any{"stored": true, "key": key, "value_bytes": len(*args.Value), "scope": scope})
		return b.resultReply(p.Operation, p.PluginOperation, key, outcome{
			status: statusSucceeded, transportOK: true, operationResult: or})

	case opKVGet:
		value, found, err := st.PluginKVGet(b.storageScope(), key)
		if err != nil {
			return nil, fmt.Errorf("broker: kv.get: %w", err)
		}
		if !found {
			return b.resultReply(p.Operation, p.PluginOperation, key, outcome{
				status: statusFailed, reason: reasonKVNotFound, transportOK: true})
		}
		fields := map[string]any{"key": key, "value": value}
		or, merr := json.Marshal(fields)
		if merr != nil {
			return nil, fmt.Errorf("broker: kv.get encode: %w", merr)
		}
		return b.resultReply(p.Operation, p.PluginOperation, key, outcome{
			status: statusSucceeded, transportOK: true, buffered: &bufferedPayload{kind: "kv_value", encoding: p.AcceptResultEncoding, fields: fields, data: []byte(value)}, operationResult: or})

	default:
		deleted, err := st.PluginKVDelete(b.storageScope(), key, temp)
		if err != nil {
			return nil, fmt.Errorf("broker: kv.delete: %w", err)
		}
		or, _ := json.Marshal(map[string]any{"deleted": deleted, "key": key})
		return b.resultReply(p.Operation, p.PluginOperation, key, outcome{
			status: statusSucceeded, transportOK: true, operationResult: or})
	}
}
