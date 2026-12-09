package app

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/oauth"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func (a *App) activePlugin(id string) *pluginhost.ActivePlugin {
	a.pluginMu.Lock()
	defer a.pluginMu.Unlock()
	for _, p := range a.plugins {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func (a *App) applyPluginSetting(cfg *Config, key string, v any) error {
	return a.applyPluginSettingTo(cfg, key, v, nil)
}

func (a *App) applyPluginSettingFor(c *configChange, key string, v any) error {
	return a.applyPluginSettingTo(c.cfg, key, v, c)
}

func (a *App) applyPluginSettingTo(cfg *Config, key string, v any, c *configChange) error {
	rest := strings.TrimPrefix(key, "plugins.settings.")
	dot := strings.LastIndexByte(rest, '.')
	if dot <= 0 || dot == len(rest)-1 {
		return fmt.Errorf("%s: want plugins.settings.<plugin id>.<setting key>", key)
	}
	id, setting := rest[:dot], rest[dot+1:]
	if c != nil {
		c.markPluginTouched(id)
	}
	ap := a.activePlugin(id)
	var decl *pluginhost.SettingDecl
	if ap != nil {
		decl = ap.Setting(setting)
	}

	previous, _ := cfg.Plugins.Settings[id][setting].(string)
	account := asksForAccount(decl)
	if !account && previous != "" {
		if prevProf, ok := cfg.Plugins.AuthProfiles[previous]; ok && prevProf.Scheme == broker.SchemeOAuth2 {
			account = true
		}
	}

	if v == nil || v == "" {
		if cfg.Plugins.Settings == nil || cfg.Plugins.Settings[id] == nil {
			return nil
		}

		next := make(map[string]map[string]any, len(cfg.Plugins.Settings))
		for pid, vals := range cfg.Plugins.Settings {
			if pid != id {
				next[pid] = vals
				continue
			}
			kept := make(map[string]any, len(vals))
			for k, val := range vals {
				if k != setting {
					kept[k] = val
				}
			}
			if len(kept) > 0 {
				next[pid] = kept
			}
		}

		if len(next) == 0 {
			next = nil
		}
		cfg.Plugins.Settings = next
		if account && previous != "" {
			releaseAccount(cfg, id, previous)
			if c != nil {
				c.recordGrantShrinkTarget(id)
			}
		}
		return nil
	}
	if ap == nil {
		return fmt.Errorf("%s: no active plugin %q", key, id)
	}
	if decl == nil {
		return fmt.Errorf("%s: plugin %s declares no setting %q (declared: %s) — clear it by saving it empty", key, id, setting, strings.Join(pluginhost.SettingKeys(ap.Settings), ", "))
	}
	if err := pluginhost.CheckSettingValue(*decl, v); err != nil {
		return fmt.Errorf("%s: %v", key, err)
	}
	handle, _ := v.(string)
	var hosts []string
	switch {
	case account:
		hp, err := a.accountFor(cfg, ap, *decl, handle)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		hosts = hp
	case decl.Type == pluginhost.SettingSecret:
		if _, ok := cfg.Plugins.AuthProfiles[handle]; !ok {
			return fmt.Errorf("%s: %q names no credential handle in plugins.auth_profiles — a secret setting is a handle the operator configured, never a value typed here", key, handle)
		}
	}
	if account && c != nil {
		target, hasTarget, err := c.expectSubjectCheck(id, c.requirePluginExpectSubject)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if hasTarget {
			c.prepareGrantBase(id, target, true)
			c.recordGrantCommitTarget(id, target)
		}
	}

	next := make(map[string]map[string]any, len(cfg.Plugins.Settings)+1)
	for pid, vals := range cfg.Plugins.Settings {
		copied := make(map[string]any, len(vals)+1)
		for k, val := range vals {
			copied[k] = val
		}
		next[pid] = copied
	}
	if next[id] == nil {
		next[id] = map[string]any{}
	}
	next[id][setting] = v
	cfg.Plugins.Settings = next
	if account {
		grantAccount(cfg, id, setting, handle, hosts, previous)
	}
	return nil
}

func (a *App) pluginSettingsSource(id string) map[string]any {
	c := a.configSnapshot()
	vals := c.Plugins.Settings[id]
	if len(vals) == 0 {
		return nil
	}
	out := make(map[string]any, len(vals))
	for k, v := range vals {
		out[k] = v
	}
	return out
}

func (a *App) pluginViews(c *Config) []dashboard.PluginView {
	a.pluginMu.Lock()
	active := append([]*pluginhost.ActivePlugin(nil), a.plugins...)
	assets := a.assetActivationsLocked()
	a.pluginMu.Unlock()
	contracts := sync.OnceValues(a.oauthContracts)

	life := map[string]pluginfacility.InstanceView{}
	for _, v := range a.pluginFacility().Snapshot().Instances {
		life[v.ID] = v
	}
	sort.Slice(active, func(i, j int) bool { return active[i].ID < active[j].ID })
	views := make([]dashboard.PluginView, 0, len(active))
	for _, ap := range active {
		view := dashboard.PluginView{ID: ap.ID, Version: ap.Version, Tier: ap.Tier.String(), Kind: "plugin", Mode: ap.Mode, Variant: ap.VariantID, Tools: ap.Tools()}
		if a.toolReg != nil {
			for _, name := range view.Tools {
				c, err := a.toolReg.Show(name)
				if err == nil && c.Plugin == ap.ID && c.Primary {
					view.PrimaryTools = append(view.PrimaryTools, c.Operation)
				}
			}
		}
		view.Publisher, view.PublisherID, view.Family, view.Runtime, view.PackageHash = ap.Publisher, ap.PublisherID, ap.Family, ap.Runtime, ap.PackageHash
		view.Title, view.Description = ap.Title, ap.Description
		view.Operations = pluginOperationViews(a.toolReg, view.Tools)
		view.Interfaces, view.Capabilities = append([]string(nil), ap.Interfaces...), append([]string(nil), ap.Capabilities...)
		if a := ap.Accelerator; a != nil {
			view.Accelerator = &dashboard.AcceleratorView{OS: a.OS, Arch: a.Arch, Backend: a.Backend, Operators: a.Operators, RuntimeLibraries: a.RuntimeLibraries, Precision: a.Precision, Models: a.Models, MemoryBytes: a.MemoryBytes, SessionLimit: a.SessionLimit, Fallback: a.Fallback}
		}
		if r := ap.Readiness; r != nil {
			view.Readiness = &dashboard.ReadinessView{ModelsLoaded: r.ModelsLoaded, Accelerator: r.Accelerator, ProbeMS: r.ProbeMS, Differs: r.Differs}
		}
		if s := ap.Startup; s != nil {
			ms := func(d time.Duration) int64 { return int64(d / time.Millisecond) }
			view.Startup = &dashboard.StartupView{EffectiveMS: ms(s.Effective), RequestedMS: ms(s.Requested),
				CeilingMS: ms(s.Ceiling), Source: s.Source, Capped: s.Capped}
		}
		if v, ok := life[ap.ID]; ok {
			view.Lifecycle = lifecycleView(v)
		}
		view.Probes = a.probesView(ap)
		if len(ap.Models) > 0 && ap.ModelsDir != "" {
			for _, st := range ap.ModelStatuses(ap.Models) {
				view.Models = append(view.Models, dashboard.ModelView{Name: st.Name, Size: st.Size, Present: st.Present, Partial: st.Partial})
			}
		}
		values := c.Plugins.Settings[ap.ID]
		view.Grants = a.pluginGrantState(*c, ap)

		view.Applies = "next_call"
		if ap.Family == "voice_interface" {
			view.Applies = "next_session"
			view.SessionSettings = a.appliedVoiceSettings()
		}
		view.Acts = a.pendingActViews(ap.ID)
		view.Settings = a.settingViews(c, ap, contracts, nil)

		var orphans []string
		for k := range values {
			if ap.Setting(k) == nil {
				orphans = append(orphans, k)
			}
		}
		sort.Strings(orphans)
		for _, k := range orphans {
			view.Settings = append(view.Settings, dashboard.PluginSettingView{
				Key: k, Value: values[k], Undeclared: true,
				Title:       k,
				Description: "saved for an earlier release; this one does not offer it and nothing reads it",
			})
		}
		views = append(views, view)
	}

	for _, act := range assets {
		f := act.Asset
		view := dashboard.PluginView{ID: act.ID, Version: act.Version, Tier: f.Tier.String(), Kind: "asset", PackageHash: act.Hash,
			Title: f.Title, Description: f.Description, Publisher: f.Publisher, PublisherID: f.PublisherID}
		if v, ok := life[act.ID]; ok {
			view.Lifecycle = lifecycleView(v)
		}
		views = append(views, view)
	}
	sort.SliceStable(views, func(i, j int) bool { return views[i].ID < views[j].ID })
	return views
}

func (a *App) settingViews(c *Config, ap *pluginhost.ActivePlugin, contracts func() (map[string]oauth.Provider, error), belongs func(pluginhost.SettingDecl) bool) []dashboard.PluginSettingView {
	values := c.Plugins.Settings[ap.ID]
	var handles []string
	effGrant, hasEffGrant := a.effectiveGrant(*c, ap)
	if hasEffGrant {
		handles = append(handles, effGrant.CredentialHandles...)
	}
	effective := pluginhost.EffectiveSettings(ap.Settings, values)
	profiles, _ := a.credentialsDir()
	var out []dashboard.PluginSettingView
	for _, d := range ap.Settings {
		if belongs != nil && !belongs(d) {
			continue
		}
		sv := dashboard.PluginSettingView{Key: d.Key, Type: d.Type, Title: d.Title, Description: d.Description, Default: d.Default, Values: d.Values, Labels: d.Labels, Required: d.Required, Minimum: d.Minimum, Maximum: d.Maximum, Scope: d.Scope, ChoicesFrom: d.ChoicesFrom != ""}
		if d.OAuth != nil {
			sv.OAuth = &dashboard.SettingOAuthHintView{Provider: d.OAuth.Provider, Services: append([]string(nil), d.OAuth.Services...)}
		}
		if v, ok := values[d.Key]; ok {
			sv.Value = v
		}
		if e, ok := effective[d.Key]; ok {
			sv.Effective = e
		}
		sv.Invalid = pluginhost.StoredInvalid(d, values)
		if d.Type == pluginhost.SettingSecret {
			sv.Handles = append([]string(nil), handles...)
			sv.KeyKept, sv.KeyHost, sv.KeyNot = a.keyView(*c, ap, d.Key)
		}
		if asksForAccount(&d) {
			sv.Account = accountView(c, ap, d, effGrant, hasEffGrant, profiles, contracts)
		}
		sv.Models = a.settingModelsView(c, ap, d.Key)
		out = append(out, sv)
	}
	return out
}

func pluginOperationViews(reg *tools.Registry, names []string) []dashboard.PluginOperationView {
	var out []dashboard.PluginOperationView
	for _, name := range names {
		if d, ok := reg.Declared(name); ok {
			out = append(out, dashboard.PluginOperationView{Tool: name, Operation: d.Operation, Summary: d.Summary,
				Confirms: d.OperatorConfirms, Published: d.Published, UnconfirmedByDesign: d.UnconfirmedByDesign})
		}
	}
	return out
}
