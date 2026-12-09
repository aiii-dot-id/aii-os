package app

import (
	"fmt"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/logsink"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

var grantFields = []string{"kv", "memory", "interactions", "voice", "embeddings", "tools", "files", "read_only"}

func setGrantField(g *broker.Grant, field string, on bool) bool {
	switch field {
	case "kv":
		g.KV = on
	case "interactions":
		g.Interactions = on
	case "memory":
		g.Memory = on
	case "voice":
		g.Voice = on
	case "embeddings":
		g.Embeddings = on
	case "tools":
		g.Tools = on
	case "files":
		g.Files = on
	case "read_only":
		g.ReadOnly = on
	default:
		return false
	}
	return true
}

func grantEmpty(g broker.Grant) bool {
	return g.IsAllEmpty()
}

func applyPluginGrantFor(c *configChange, key string, v any) error {
	return applyPluginGrantTo(c.cfg, key, v, c)
}

func applyPluginGrantTo(cfg *Config, key string, v any, c *configChange) error {
	rest := strings.TrimPrefix(key, "plugins.grants.")
	dot := strings.LastIndexByte(rest, '.')
	if dot <= 0 || dot == len(rest)-1 {
		return fmt.Errorf("%s: want plugins.grants.<plugin id>.<%s>", key, strings.Join(grantFields, "|"))
	}
	id, field := rest[:dot], rest[dot+1:]
	if field == "auto_confirm" {

		return standingListRefused(key)
	}
	on, ok := v.(bool)
	if !ok {
		return fmt.Errorf("%s: want a boolean", key)
	}
	var probe broker.Grant
	if !setGrantField(&probe, field, on) {
		return fmt.Errorf("%s: %q is not a grant the page sets (%s); hosts and credential_handles are granted by a key pasted on the plugin's card or an account chosen on it, or in the config file, and local in the config file; folders are the identity's sandbox (tools.extra_roots, Settings → Plugins and permissions)", key, field, strings.Join(grantFields, ", "))
	}
	if c != nil {
		c.markPluginTouched(id)
		target, hasTarget, err := c.expectSubjectCheck(id, c.requirePluginExpectSubject)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if hasTarget {
			c.prepareGrantBase(id, target, true)
			c.recordGrantCommitTarget(id, target)
		}
	}
	next := make(map[string]broker.Grant, len(cfg.Plugins.Grants)+1)
	for pid, g := range cfg.Plugins.Grants {
		next[pid] = g
	}
	g := next[id]
	setGrantField(&g, field, on)
	if grantEmpty(g) {
		delete(next, id)
	} else {
		next[id] = g
	}
	if len(next) == 0 {
		next = nil
	}
	cfg.Plugins.Grants = next
	return nil
}

func standingListRefused(key string) error {
	return fmt.Errorf("%s is not set through the settings door: a standing confirmation is given by Always on a plugin's act and taken back by revoke on the plugin's card, one at a time. This page and the running program are different versions. Reload the page.", key)
}

func (a *App) publishGrants(cfg Config) {
	a.replacePolicy()
	logsink.Info("config.decision", "plugin grants applied live -> %d grant(s)", len(cfg.Plugins.Grants))
}

func pluginGrantView(g broker.Grant) dashboard.PluginGrantsView {
	v := dashboard.PluginGrantsView{Listed: true, KV: g.KV, Memory: g.Memory, Interactions: g.Interactions, Voice: g.Voice, Embeddings: g.Embeddings, Tools: g.Tools, Files: g.Files,
		Hosts: append([]string(nil), g.Hosts...), Handles: append([]string(nil), g.CredentialHandles...),
		Local: append([]string(nil), g.Local...), PlaintextCredentials: g.PlaintextCredentials,
		AutoConfirm: append([]string(nil), g.AutoConfirm...), ReadOnly: g.ReadOnly}
	return v
}
