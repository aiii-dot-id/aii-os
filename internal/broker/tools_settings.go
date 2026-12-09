package broker

import (
	"encoding/json"
	"fmt"
	"strings"
)

func asksSettings(method string, params []byte) bool {
	if method != methodInvokeCall {
		return false
	}
	var p struct {
		Operation string `json:"operation"`
		Target    struct {
			Root string `json:"root"`
		} `json:"target"`
	}
	if json.Unmarshal(params, &p) != nil {
		return false
	}

	return p.Operation == opSettingsGet || (strings.HasPrefix(p.Operation, "fs.") && p.Target.Root == PrivateRoot)
}

type PublishedTool struct {
	Name                string         `json:"name"`
	Summary             string         `json:"summary"`
	Input               map[string]any `json:"input"`
	Effects             string         `json:"effects"`
	Capabilities        []string       `json:"capabilities"`
	Family              string         `json:"family,omitempty"`
	OperatorConfirms    bool           `json:"operator_confirms,omitempty"`
	UnconfirmedByDesign string         `json:"unconfirmed_by_design,omitempty"`
}

type Publisher interface {
	PublishTool(spec PublishedTool) (registryName string, err error)
	WithdrawTool(name string) error
}

func (b *Binding) SetPublisher(p Publisher) {
	if b == nil {
		return
	}
	b.publisher = p
}

func (b *Binding) dispatchTools(p invokeParams, grant Grant) ([]byte, error) {
	if !b.tier.PublisherProven() {
		return errorReply(rpcForbidden,
			fmt.Sprintf("tier %s holds no %s ceiling (a plugin below a publisher-proven tier cannot grow the identity's tools)", b.tier, capToolsPublish),
			&errorData{ReasonCode: reasonTierDenied, DeniedAt: deniedAtCapEval})
	}
	if !b.envelopeHas(capToolsPublish) {
		return errorReply(rpcForbidden, capToolsPublish+" is not in the signed capability envelope",
			&errorData{ReasonCode: reasonNotInEnvelope, DeniedAt: deniedAtCapEval})
	}
	if !grant.Tools {
		return errorReply(rpcForbidden, fmt.Sprintf("no operator grant lets plugin %s publish tools (plugins.grants.%s.tools)", b.pluginID, b.pluginID),
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
	}
	if r, denied := b.scopeDenies(p.Operation, capToolsPublish); denied {
		return r, nil
	}
	if b.publisher == nil {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{status: statusDenied, reason: reasonPolicyDeny, detail: "this activation publishes no tools"})
	}
	if p.Operation == opToolsWithdraw {
		var target struct {
			Name string `json:"name"`
		}
		if len(p.Target) > 0 {
			_ = json.Unmarshal(p.Target, &target)
		}
		if target.Name == "" {
			return b.resultReply(p.Operation, p.PluginOperation, "", outcome{status: statusDenied, reason: reasonTargetInvalid, detail: "tools.withdraw requires target.name"})
		}
		if err := b.publisher.WithdrawTool(target.Name); err != nil {
			return b.resultReply(p.Operation, p.PluginOperation, target.Name, outcome{status: statusFailed, reason: reasonTargetInvalid, transportOK: true, detail: err.Error()})
		}
		or, _ := json.Marshal(map[string]any{"name": target.Name, "withdrawn": true})
		return b.resultReply(p.Operation, p.PluginOperation, target.Name, outcome{status: statusSucceeded, transportOK: true, operationResult: or})
	}
	var spec PublishedTool
	if len(p.Arguments) == 0 {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{status: statusDenied, reason: reasonArgumentInvalid, detail: "tools.publish requires arguments {name, summary, input, effects, capabilities}"})
	}
	if err := json.Unmarshal(p.Arguments, &spec); err != nil {
		return b.resultReply(p.Operation, p.PluginOperation, "", outcome{status: statusDenied, reason: reasonArgumentInvalid, detail: "arguments must be a published tool: " + err.Error()})
	}
	registryName, err := b.publisher.PublishTool(spec)
	if err != nil {
		return b.resultReply(p.Operation, p.PluginOperation, spec.Name, outcome{status: statusDenied, reason: reasonArgumentInvalid, detail: err.Error()})
	}
	or, _ := json.Marshal(map[string]any{"name": spec.Name, "tool": registryName, "published": true})
	return b.resultReply(p.Operation, p.PluginOperation, spec.Name, outcome{status: statusSucceeded, transportOK: true, operationResult: or})
}

func (b *Binding) SetSettings(fn func() map[string]any) {
	if b == nil {
		return
	}
	b.settings = fn
}

func (b *Binding) SetDeclaredSettings(fn func() map[string]any) {
	if b == nil {
		return
	}
	b.declared = fn
}

func (b *Binding) dispatchSettings(p invokeParams) ([]byte, error) {
	if denial, denied := b.scopeDenies(opSettingsGet, ""); denied {
		return denial, nil
	}
	source := b.settings
	if sc := b.scope.Load(); sc != nil && sc.Validation {
		source = b.declared
	}
	values := map[string]any{}
	if source != nil {
		if got := source(); got != nil {
			values = got
		}
	}
	or, err := json.Marshal(map[string]any{"values": values})
	if err != nil {
		return nil, fmt.Errorf("broker: settings.get encode: %w", err)
	}
	return b.resultReply(p.Operation, p.PluginOperation, "", outcome{
		status: statusSucceeded, transportOK: true, operationResult: or})
}
