//go:build !linux || android

package tools

func (r *Registry) shellHidesConfigurationFolder() string { return "" }

func (t *ShellTool) forgetPlan() {}

func (r *Registry) ShellKeptFileLines() []string { return nil }
