package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type VoiceObserver interface {
	Observe(VoiceObservation) error
}

type VoiceObservation struct {
	PluginID string

	Text string

	Speaker string

	SpeakerScore float64
}

func (b *Binding) voiceRings(capability string, g Grant) ([]byte, bool) {
	if !b.envelopeHas(capability) {
		r, _ := errorReply(rpcForbidden,
			fmt.Sprintf("%s is not in plugin %s's signed capability envelope", capability, b.pluginID),
			&errorData{ReasonCode: reasonNotInEnvelope, DeniedAt: deniedAtCapEval})
		return r, false
	}
	if !g.Voice {
		r, _ := errorReply(rpcForbidden,
			fmt.Sprintf("voice is not granted to plugin %s; the operator grants it in plugins.grants", b.pluginID),
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
		return r, false
	}
	if r, denied := b.scopeDenies(opVoiceObserve, capability); denied {
		return r, false
	}
	return nil, true
}

func (b *Binding) dispatchVoiceObserve(_ context.Context, p invokeParams, g Grant) ([]byte, error) {
	if r, ok := b.voiceRings(capVoiceObserve, g); !ok {
		return r, nil
	}
	if b.host.cfg.Voice == nil {
		return errorReply(rpcForbidden,
			"this host accepts no voice observations",
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}

	if b.host.cfg.InSAFE != nil && b.host.cfg.InSAFE() {
		return errorReply(rpcForbidden,
			"this identity is in SAFE; nothing heard is recorded while it holds",
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}

	var args struct {
		Text    string `json:"text"`
		Speaker string `json:"speaker"`

		SpeakerScore float64 `json:"speaker_score"`
	}
	if len(p.Arguments) > 0 {

		dec := json.NewDecoder(bytes.NewReader(p.Arguments))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
				status: statusDenied, reason: reasonTargetInvalid,
				detail: "voice.observe takes exactly {text, speaker, speaker_score}: " + err.Error() +
					" — a voice plugin proposes what it heard and never decides what it means, so there is no field here for a role, a confidence, or an is_operator"})
		}
	}
	if strings.TrimSpace(args.Text) == "" {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
			status: statusDenied, reason: reasonTargetInvalid,
			detail: "voice.observe requires arguments.text — an utterance with no words is not an observation"})
	}

	if len(args.Text) > maxUtteranceBytes {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
			status: statusDenied, reason: reasonTargetInvalid,
			detail: fmt.Sprintf("voice.observe text is %d bytes; the limit is %d — an utterance is speech, not a payload",
				len(args.Text), maxUtteranceBytes)})
	}
	if len(args.Speaker) > maxSpeakerLabelBytes {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
			status: statusDenied, reason: reasonTargetInvalid,
			detail: fmt.Sprintf("voice.observe speaker label is %d bytes; the limit is %d — a label names a voice, it does not carry one",
				len(args.Speaker), maxSpeakerLabelBytes)})
	}

	if args.SpeakerScore < 0 || args.SpeakerScore > 1 {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
			status: statusDenied, reason: reasonTargetInvalid,
			detail: fmt.Sprintf("voice.observe speaker_score %v is outside 0..1 — a score is a confidence, and one that is not is not evidence",
				args.SpeakerScore)})
	}
	if err := b.host.cfg.Voice.Observe(VoiceObservation{
		PluginID:     b.pluginID,
		Text:         args.Text,
		Speaker:      args.Speaker,
		SpeakerScore: args.SpeakerScore,
	}); err != nil {
		return b.resultReply(p.Operation, p.PluginOperation, args.Speaker, outcome{
			status: statusFailed, reason: reasonPolicyDeny, detail: err.Error()})
	}
	return b.resultReply(p.Operation, p.PluginOperation, args.Speaker, outcome{
		status: statusSucceeded, operationResult: []byte(`{"recorded":true}`)})
}
