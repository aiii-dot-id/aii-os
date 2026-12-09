package app

import (
	"encoding/json"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"maps"
	"slices"
	"sort"
	"strings"
)

func requiredCredentialOptions(credential string) []string {
	if credential == "" {
		return nil
	}
	for _, e := range embeddedRegistry().Providers {
		if e.Credential != credential || len(e.CredentialOptions) == 0 {
			continue
		}
		names := make([]string, 0, len(e.CredentialOptions))
		for k := range e.CredentialOptions {
			names = append(names, k)
		}
		sort.Strings(names)
		return names
	}
	return nil
}

func missingCredentialOptions(credential string, opts map[string]string) []string {
	var missing []string
	for _, name := range requiredCredentialOptions(credential) {
		set := strings.TrimSpace(opts[name]) != ""
		if !set && strings.HasPrefix(strings.ToLower(name), "header_") {

			for k, v := range opts {
				set = set || strings.EqualFold(k, name) && strings.TrimSpace(v) != ""
			}
		}
		if !set {
			missing = append(missing, name)
		}
	}
	return missing
}

func fillEmbeddedCatalogueAuthors(reg *providerRegistry) {
	shipped := make(map[string]string)
	for _, e := range embeddedRegistry().Providers {
		if e.CatalogueAuthor != "" {
			shipped[e.Name] = e.CatalogueAuthor
		}
	}
	for i := range reg.Providers {
		e := &reg.Providers[i]
		if e.CatalogueAuthor != "" {
			continue
		}
		if a, ok := shipped[e.Name]; ok {
			e.CatalogueAuthor = a
			reg.lentTo(e.Name).author = true
		}
	}
}

func fillEmbeddedCapabilitySources(reg *providerRegistry) {
	for i := range reg.Providers {
		e := &reg.Providers[i]
		shipped := entryNamed(embeddedRegistry(), e.Name)
		if shipped == nil {
			continue
		}
		if e.CapabilityList == nil && shipped.CapabilityList != nil && sameOrigin(capabilityListAt(*shipped.CapabilityList, "m"), e.URL) {
			list := *shipped.CapabilityList
			e.CapabilityList = &list
			reg.lentTo(e.Name).list = true
		}
		if e.CapabilityCatalogue == nil && shipped.CapabilityCatalogue != nil && !e.Local {
			catalogue := *shipped.CapabilityCatalogue
			if reg.ModelCatalogueURL != nil {
				catalogue = *reg.ModelCatalogueURL
			}
			e.CapabilityCatalogue = &catalogue
			reg.lentTo(e.Name).catalogue = true
		}
	}
}

func validateCapabilitySources(e providerEntry) error {
	if c := e.CapabilityCatalogue; c != nil && *c != "" {
		if e.Local {
			return fmt.Errorf("provider %q is local, so its model names never go to a public catalogue: remove its capability_catalogue %q", e.Name, *c)
		}
		if !validProviderURL(*c) {
			return fmt.Errorf("provider %q has capability_catalogue %q, which is not an http(s) address", e.Name, *c)
		}
	}
	if l := e.CapabilityList; l != nil && *l != "" {
		if at := capabilityListAt(*l, "m"); !validProviderURL(at) {
			return fmt.Errorf("provider %q has capability_list %q, which is not an http(s) address", e.Name, *l)
		}
		if !sameOrigin(capabilityListAt(*l, "m"), e.URL) {
			return fmt.Errorf("provider %q has capability_list %q away from its own address %q; its credential goes only there", e.Name, *l, e.URL)
		}
	}
	return nil
}

func fillEmbeddedVendorKeyEnv(reg *providerRegistry) {
	for i := range reg.Providers {
		e := &reg.Providers[i]
		if e.VendorKeyEnv != "" {
			continue
		}
		if env, _, atHome := vendorsKey(e.Name, e.URL); atHome {
			e.VendorKeyEnv = env
			reg.lentTo(e.Name).keyEnv = true
		}
	}
}

func vendorKeyEnvOwner(env string) string {
	if env == "" {
		return ""
	}
	for _, e := range embeddedRegistry().Providers {
		if e.VendorKeyEnv == env {
			return e.Name
		}
	}
	return ""
}

func fillEmbeddedRoute(reg *providerRegistry) {
	for _, shipped := range embeddedRegistry().Providers {
		for _, former := range shipped.Formerly {
			for i := range reg.Providers {
				e := &reg.Providers[i]
				apiType := e.APIType
				if apiType == "" {
					apiType = "openai"
				}
				if e.Name != shipped.Name || e.Credential != "" || apiType != former.APIType || e.URL != former.URL {
					continue
				}
				lent := lentRoute{fromType: apiType, fromURL: e.URL, toType: shipped.APIType, toURL: shipped.URL}
				e.APIType, e.URL = shipped.APIType, shipped.URL
				if e.ContextLength == 0 {
					e.ContextLength, lent.context = shipped.ContextLength, shipped.ContextLength
				}
				if e.MaxOutputTokens == 0 {
					e.MaxOutputTokens, lent.output = shipped.MaxOutputTokens, shipped.MaxOutputTokens
				}

				if e.Cache != nil && llm.ValidateCachePolicy(*e.Cache, llm.DialectFor(shipped.APIType), false) != nil {
					lent.cache, e.Cache = e.Cache, nil
				}
				reg.lentTo(e.Name).route = lent
			}
		}
	}
}

func (r *providerRegistry) movedRouteNote(name string) string {
	l := r.lent[name]
	if l == nil || l.route.toURL == "" {
		return ""
	}
	rt := l.route
	note := fmt.Sprintf("provider %q: providers.json states the route an earlier release shipped (api_type %q at %s), which cannot serve this provider's models; it is served by api_type %q at %s for this run, and the file is left as it is", name, rt.fromType, rt.fromURL, rt.toType, rt.toURL)
	if rt.context != 0 || rt.output != 0 {
		note += fmt.Sprintf("; the file states no window or output allocation, so that route's are used (%d and %d tokens)", rt.context, rt.output)
	}
	if rt.cache != nil {
		note += "; the entry's cache setting is not carried, because that route takes none"
	}
	return note + ". To state a route of your own, set API TYPE and the endpoint on the provider's card."
}

func fillEmbeddedEffortLevels(reg *providerRegistry) {
	base := embeddedRegistry()
	eff := reg.effective()
	shipped := make(map[string][]string, len(base.Providers))
	for _, e := range base.Providers {
		if len(e.EffortLevels) > 0 {

			shipped[e.Name] = slices.Clone(e.EffortLevels)
		}
	}
	for i := range reg.Providers {
		e := &reg.Providers[i]
		if len(e.EffortLevels) > 0 {
			continue
		}
		levels, ok := shipped[e.Name]
		if !ok {

			levels, ok = eff.dialectFloor(e.APIType)
		}
		if ok {
			e.EffortLevels = levels
			reg.lentTo(e.Name).effort = true
		}
	}
}

func fillEmbeddedCredentialOptions(reg *providerRegistry) {

	base := embeddedRegistry()

	shipped := make(map[string]map[string]string, len(base.Providers))
	for _, e := range base.Providers {
		if e.Credential != "" && len(e.CredentialOptions) > 0 {
			if _, seen := shipped[e.Credential]; !seen {
				shipped[e.Credential] = e.CredentialOptions
			}
		}
	}
	for i := range reg.Providers {
		e := &reg.Providers[i]
		if e.Credential == "" {
			continue
		}
		defaults, ok := shipped[e.Credential]
		if !ok {
			continue
		}
		if e.CredentialOptions == nil {
			e.CredentialOptions = make(map[string]string, len(defaults))
		}
		for k, v := range defaults {
			if !setsOption(e.CredentialOptions, reg.lentTo(e.Name).options, k) {
				e.CredentialOptions[k] = v

				reg.lentTo(e.Name).option(k, v)
			}
		}
	}

	for _, shippedEntry := range base.Providers {
		shippedVersion := shippedEntry.CredentialOptions["client_version"]
		if shippedVersion == "" || len(shippedEntry.CredentialOptionFormats) == 0 {
			continue
		}
		for i := range reg.Providers {
			e := &reg.Providers[i]
			if e.Credential != shippedEntry.Credential {
				continue
			}
			if e.CredentialOptions == nil {
				e.CredentialOptions = map[string]string{}
			}
			ver := e.CredentialOptions["client_version"]
			if ver == shippedVersion {
				reg.lentTo(e.Name).option("client_version", ver)
			}
			formats := shippedEntry.CredentialOptionFormats
			if e.CredentialOptionFormats != nil {
				formats = e.CredentialOptionFormats
			}
			for key, format := range formats {
				value := strings.ReplaceAll(format, "{client_version}", ver)
				lent := reg.lentTo(e.Name)
				if applyCredentialFormat(e.CredentialOptions, lent.options, key, value) {

					name := key
					if strings.HasPrefix(strings.ToLower(key), "header_") {
						name = strings.ToLower(key)
					}
					if _, shipped := shippedEntry.CredentialOptionFormats[name]; shipped {
						e.differingFormatOptions = append(e.differingFormatOptions, name)
					}
				}
				lent.option(key, value)
			}
			slices.Sort(e.differingFormatOptions)
			e.differingFormatOptions = slices.Compact(e.differingFormatOptions)
		}
	}
}

func applyCredentialFormat(options, lent map[string]string, key, value string) bool {
	changed := false
	header := strings.HasPrefix(strings.ToLower(key), "header_")
	for k, before := range options {
		if k != key && !(header && strings.EqualFold(k, key)) {
			continue
		}
		if _, borrowed := lent[k]; !borrowed && before != value {
			changed = true
		}
		if k != key {
			delete(options, k)
		}
	}
	options[key] = value
	return changed
}

func entryHeaders(e providerEntry) map[string]string {
	out := map[string]string{}
	shipped := embeddedRegistry().Providers
	named := false
	for _, s := range shipped {
		if s.Name == e.Name && s.Credential == "" {
			maps.Copy(out, s.Headers)
			named = true
			break
		}
	}
	if !named {
		first := true
		for _, s := range shipped {
			if s.Credential != "" || s.APIType != e.APIType {
				continue
			}
			if first {
				maps.Copy(out, s.Headers)
				first = false
				continue
			}
			for k, v := range out {
				if s.Headers[k] != v {
					delete(out, k)
				}
			}
		}
	}
	for k, v := range e.Headers {
		for have := range out {
			if strings.EqualFold(have, k) {
				delete(out, have)
			}
		}
		out[k] = v
	}
	return out
}

func catalogueHeaders(e providerEntry) map[string]string {
	out := map[string]string{}
	for _, s := range embeddedRegistry().Providers {
		if s.Name == e.Name && s.Credential == "" {
			maps.Copy(out, s.CapabilityCatalogueHeaders)
			break
		}
	}
	for k, v := range e.CapabilityCatalogueHeaders {
		for have := range out {
			if strings.EqualFold(have, k) {
				delete(out, have)
			}
		}
		out[k] = v
	}
	return out
}

func embeddedRegistry() *providerRegistry {
	embedOnce.Do(func() {
		if err := json.Unmarshal(embeddedProviders, &embedReg); err != nil {

			embedReg = providerRegistry{}
		}
		foldImages(embedReg.ModelCapabilities)
	})
	return &embedReg
}
