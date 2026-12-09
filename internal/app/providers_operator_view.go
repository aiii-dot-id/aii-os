package app

import (
	"encoding/json"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"maps"
	"slices"
	"strings"
)

type lentFacts struct {
	options                        map[string]string
	oauth                          string
	effort, author, speech, keyEnv bool
	list, catalogue                bool
	route                          lentRoute
	facts                          map[string]json.RawMessage
}

type lentRoute struct {
	fromType, fromURL string
	toType, toURL     string
	context, output   int
	cache             *llm.CachePolicy
}

func (r *providerRegistry) lentTo(name string) *lentFacts {
	if r.lent[name] == nil {
		if r.lent == nil {
			r.lent = map[string]*lentFacts{}
		}
		r.lent[name] = &lentFacts{}
	}
	return r.lent[name]
}

func setsOption(opts, lent map[string]string, key string) bool {
	header := strings.HasPrefix(strings.ToLower(key), "header_")
	for k := range opts {
		if _, wasLent := lent[k]; wasLent {
			continue
		}
		if k == key || header && strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

func (l *lentFacts) optionsOrNil() map[string]string {
	if l == nil {
		return nil
	}
	return l.options
}

func (l *lentFacts) lentFact(name string) bool {
	if l == nil {
		return false
	}
	_, ok := l.facts[name]
	return ok
}

func (l *lentFacts) option(key, value string) {
	if l.options == nil {
		l.options = map[string]string{}
	}
	l.options[key] = value
}

func cloneLent(in map[string]*lentFacts) map[string]*lentFacts {
	if in == nil {
		return nil
	}
	out := make(map[string]*lentFacts, len(in))
	for name, l := range in {
		c := *l
		c.options = maps.Clone(l.options)
		c.facts = maps.Clone(l.facts)
		out[name] = &c
	}
	return out
}

func (r *providerRegistry) operatorView() *providerRegistry {
	if len(r.lent) == 0 {
		return r
	}

	cp := *r
	cp.Providers = slices.Clone(r.Providers)
	for i := range cp.Providers {
		e := &cp.Providers[i]
		l := r.lent[e.Name]
		if l == nil {
			continue
		}
		if l.oauth != "" && e.OAuth == l.oauth {
			e.OAuth = ""
		}
		if l.effort {
			e.EffortLevels = nil
		}
		if l.author {
			e.CatalogueAuthor = ""
		}
		if l.list {
			e.CapabilityList = nil
		}
		if l.catalogue {
			e.CapabilityCatalogue = nil
		}
		if l.keyEnv {
			e.VendorKeyEnv = ""
		}
		if l.speech {
			e.Speech = nil
		}
		takeBackFacts(e, l)

		if rt := l.route; rt.toURL != "" {
			if e.APIType == rt.toType && e.URL == rt.toURL {
				e.APIType, e.URL = rt.fromType, rt.fromURL
			}
			if rt.context != 0 && e.ContextLength == rt.context {
				e.ContextLength = 0
			}
			if rt.output != 0 && e.MaxOutputTokens == rt.output {
				e.MaxOutputTokens = 0
			}
			if rt.cache != nil && e.Cache == nil {
				e.Cache = rt.cache
			}
		}
		if len(l.options) == 0 || len(e.CredentialOptions) == 0 {
			continue
		}
		kept := make(map[string]string, len(e.CredentialOptions))
		for k, v := range e.CredentialOptions {
			if lentValue, was := l.options[k]; was && lentValue == v {
				continue
			}
			kept[k] = v
		}
		if len(kept) == 0 {
			kept = nil
		}
		e.CredentialOptions = kept
	}
	return &cp
}
