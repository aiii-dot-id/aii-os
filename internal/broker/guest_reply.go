package broker

import (
	"encoding/json"
	"fmt"
)

type guestReply struct {
	wire  []byte
	audit []byte
	err   error
}

const frameDetail = "the encoded answer exceeds the plugin frame budget"

func budgetGuestReply(o outcome, rec externalReceipt, reason string, persisted bool, deliveryErr error, limit int) (guestReply, error) {
	if deliveryErr == nil {
		var answer guestReply
		answer, deliveryErr = prepareGuestReply(o, rec, reason, persisted, limit)
		if deliveryErr == nil {
			return answer, nil
		}
	}
	delivered := false
	rec.DeliveryOutcome = &delivered
	rec.AuditPersisted = true
	audit, err := json.Marshal(rec)
	return guestReply{audit: audit, err: deliveryErr}, err
}

func prepareGuestReply(o outcome, rec externalReceipt, deliveryFailure string, persisted bool, limit int) (guestReply, error) {
	delivered := deliveryFailure == ""
	rec.DeliveryOutcome = &delivered
	rec.AuditPersisted = persisted
	if !delivered && o.status == statusSucceeded {
		o.status, o.reason = statusFailed, deliveryFailure
	}
	wire, err := marshalGuestReply(o, rec)
	if err != nil {
		return guestReply{}, err
	}
	if len(wire) > limit {
		delivered = false
		reason := reasonNetResponseTooBig
		if deliveryFailure != "" {
			reason = deliveryFailure
		}
		if o.status == statusSucceeded {
			if o.buffered != nil && o.buffered.kind == "http_body" && o.effect == EffectPerformed && opMutates(rec.Operation) && o.buffered.encoding != opaqueEncoding {
				reason = reasonNetEffectUnknown
			}
			o.status, o.reason = statusFailed, reason
		}
		o.operationResult = nil
		if o.buffered != nil {
			fields := map[string]any{"delivery_error": reason}
			if code, ok := o.buffered.fields["http_status"]; ok {
				fields["http_status"] = code
			}
			o.operationResult, err = json.Marshal(fields)
			if err != nil {
				return guestReply{}, err
			}
		}
		if rec.Detail == "" {
			rec.Detail = frameDetail
		}
		wire, err = marshalGuestReply(o, rec)
		if err != nil {
			return guestReply{}, err
		}
		if len(wire) > limit {

			compact := rec
			compact.Target, compact.PluginOperation, compact.PluginVersion, compact.PackageHash = "", "", "", ""
			compact.Detail = frameDetail
			wire, err = marshalGuestReply(o, compact)
			if err != nil {
				return guestReply{}, err
			}
		}
	}
	if len(wire) > limit {
		return guestReply{}, fmt.Errorf("broker: compact reply exceeds the plugin frame budget")
	}
	if o.buffered != nil && !withinBBBDomain(wire, 0) {
		return guestReply{}, fmt.Errorf("broker: buffered reply metadata outside the BBB JSON domain")
	}
	rec.AuditPersisted = true
	audit, err := json.Marshal(rec)
	if err != nil {
		return guestReply{}, err
	}
	return guestReply{wire: wire, audit: audit}, nil
}

func marshalGuestReply(o outcome, rec externalReceipt) ([]byte, error) {
	receipt, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	if o.status == statusSucceeded {
		return json.Marshal(successResult{Success: true, OK: true, Status: statusSucceeded, OperationResult: o.operationResult, ExternalReceipt: receipt})
	}
	return json.Marshal(failureResult{Status: o.status, Reason: o.reason, ReasonCode: o.reason, ReasonCodeSnake: o.reason, OperationResult: o.operationResult, ExternalReceipt: receipt})
}
