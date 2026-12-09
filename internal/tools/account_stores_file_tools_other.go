//go:build !linux || android

package tools

import "github.com/aiii-dot-id/aii-os/internal/firewall"

func (r *Registry) accountStoreRules() ([]*firewall.Rule, error) { return nil, nil }
