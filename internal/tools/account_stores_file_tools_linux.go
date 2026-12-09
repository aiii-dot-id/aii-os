//go:build linux && !android

package tools

import "github.com/aiii-dot-id/aii-os/internal/firewall"

func (r *Registry) accountStoreRules() ([]*firewall.Rule, error) {
	if r.shell == nil {
		return nil, nil
	}
	places, err := r.shell.holderState().storePlaces(r.shell.sandbox)
	if err != nil {
		return nil, err
	}
	rules := make([]*firewall.Rule, 0, len(places))
	for _, p := range places {
		rules = append(rules, &firewall.Rule{
			ID:       "account-credential-store:" + p,
			Kind:     firewall.KindSubstrate,
			Path:     p,
			Reason:   "an account credential store the shell's wall hides (N22)",
			Enforced: true,
		})
	}
	return rules, nil
}
