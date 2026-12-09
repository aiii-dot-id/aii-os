package broker

import (
	"context"
	"encoding/json"
	"fmt"
)

func (b *Binding) dispatchEmbeddings(ctx context.Context, p invokeParams, g Grant) ([]byte, error) {
	if !b.tier.PublisherProven() {
		return errorReply(rpcForbidden,
			fmt.Sprintf("tier %s holds no %s ceiling (the trust contract backs no external effects below a publisher-proven tier)", b.tier, capModelEmbeddings),
			&errorData{ReasonCode: reasonTierDenied, DeniedAt: deniedAtCapEval})
	}
	if !b.envelopeHas(capModelEmbeddings) {
		return errorReply(rpcForbidden,
			fmt.Sprintf("%s is not in plugin %s's signed capability envelope", capModelEmbeddings, b.pluginID),
			&errorData{ReasonCode: reasonNotInEnvelope, DeniedAt: deniedAtCapEval})
	}
	if !g.Embeddings {
		return errorReply(rpcForbidden,
			fmt.Sprintf("embeddings are not granted to plugin %s; the operator grants them in plugins.grants.%s.embeddings", b.pluginID, b.pluginID),
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}
	if r, denied := b.scopeDenies(p.Operation, capModelEmbeddings); denied {
		return r, nil
	}
	if b.host.cfg.Embed == nil {
		return errorReply(rpcForbidden, "this host serves no embeddings",
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}
	var args struct {
		Input []string `json:"input"`
	}
	if len(p.Arguments) > 0 {
		if err := json.Unmarshal(p.Arguments, &args); err != nil {
			return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
				status: statusDenied, reason: reasonArgumentInvalid, detail: "arguments must be an object"})
		}
	}
	if len(args.Input) == 0 {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
			status: statusDenied, reason: reasonArgumentInvalid, detail: "embeddings.create requires arguments.input, a non-empty list of strings"})
	}
	if len(args.Input) > maxEmbedInputs {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
			status: statusDenied, reason: reasonArgumentInvalid,
			detail: fmt.Sprintf("embeddings.create takes at most %d inputs per call, got %d", maxEmbedInputs, len(args.Input))})
	}
	for i, s := range args.Input {
		if s == "" || len(s) > maxEmbedInputBytes {
			return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
				status: statusDenied, reason: reasonArgumentInvalid,
				detail: fmt.Sprintf("embeddings.create input[%d] must be 1..%d bytes", i, maxEmbedInputBytes)})
		}
	}
	model, vectors, err := b.host.cfg.Embed.Embed(ctx, args.Input)
	if err != nil {
		return b.resultReply(p.Operation, p.PluginOperation, model, outcome{
			status: statusFailed, reason: reasonNetRemoteFailed, detail: "the identity's model endpoint did not answer: " + err.Error()})
	}
	if len(vectors) != len(args.Input) {
		return b.resultReply(p.Operation, p.PluginOperation, model, outcome{
			status: statusFailed, reason: reasonNetRemoteFailed,
			detail: fmt.Sprintf("the endpoint returned %d vectors for %d inputs", len(vectors), len(args.Input))})
	}
	dims := 0
	if len(vectors) > 0 {
		dims = len(vectors[0])
	}
	or, merr := json.Marshal(map[string]any{"model": model, "dimensions": dims, "vectors": vectors})
	if merr != nil {
		return nil, fmt.Errorf("broker: embeddings.create: %w", merr)
	}
	return b.resultReply(p.Operation, p.PluginOperation, model, outcome{
		status: statusSucceeded, transportOK: true, operationResult: or})
}

type Embedder interface {
	Embed(ctx context.Context, inputs []string) (model string, vectors [][]float32, err error)
}
