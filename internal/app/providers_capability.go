package app

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type modelCapability struct {
	MaxOutputTokens int `json:"max_output_tokens,omitempty"`

	ContextLength       int      `json:"context_length,omitempty"`
	CacheRetentions     []string `json:"cache_retentions,omitzero"`
	MaxCompletionTokens *bool    `json:"max_completion_tokens,omitempty"`

	Thinking         string `json:"thinking,omitempty"`
	CacheBreakpoints *bool  `json:"cache_breakpoints,omitempty"`

	Effort []string `json:"effort"`

	Input  map[string]bool `json:"input,omitempty"`
	Output map[string]bool `json:"output,omitempty"`
	Tools  *bool           `json:"tools,omitempty"`

	Images *bool `json:"images,omitempty"`

	Source string `json:"source,omitempty"`
	AsOf   string `json:"as_of,omitempty"`

	spelled     *bool
	spelledBoth bool

	ImageTokens int `json:"image_tokens,omitempty"`

	FileTokens     int   `json:"file_tokens,omitempty"`
	ImageMaxBytes  int64 `json:"image_max_bytes,omitempty"`
	ImagesMaxBytes int64 `json:"images_max_bytes,omitempty"`
	ImageMaxSide   int   `json:"image_max_side,omitempty"`
	ImagesMaxCount int   `json:"images_max_count,omitempty"`
}

type capabilityLookup struct {
	TimeoutSeconds    int   `json:"timeout_seconds,omitempty"`
	KeepHours         int   `json:"keep_hours,omitempty"`
	CatalogueMaxBytes int64 `json:"catalogue_max_bytes,omitempty"`
}

func (r *providerRegistry) capabilityLookup() capabilityLookup {
	l := embeddedRegistry().CapabilityLookup
	if r != nil {
		mine := r.CapabilityLookup
		l.TimeoutSeconds = cmp.Or(mine.TimeoutSeconds, l.TimeoutSeconds)
		l.KeepHours = cmp.Or(mine.KeepHours, l.KeepHours)
		l.CatalogueMaxBytes = cmp.Or(mine.CatalogueMaxBytes, l.CatalogueMaxBytes)
	}
	return l
}

func (l capabilityLookup) timeout() time.Duration {
	return cmp.Or(time.Duration(l.TimeoutSeconds)*time.Second, defaultCapabilityTimeout)
}

func (l capabilityLookup) keep() time.Duration {
	return cmp.Or(time.Duration(l.KeepHours)*time.Hour, defaultCapabilityKeep)
}

func (l capabilityLookup) catalogueMaxBytes() int64 {
	return cmp.Or(l.CatalogueMaxBytes, defaultCatalogueMaxBytes)
}

func validateCapabilityLookup(l capabilityLookup) error {
	for _, b := range []struct {
		name      string
		v, lo, hi int64
	}{
		{"timeout_seconds", int64(l.TimeoutSeconds), 1, 120},
		{"keep_hours", int64(l.KeepHours), 1, 24 * 30},
		{"catalogue_max_bytes", l.CatalogueMaxBytes, 4 << 10, 16 << 20},
	} {
		if b.v != 0 && (b.v < b.lo || b.v > b.hi) {
			return fmt.Errorf("capability_lookup.%s: %d is outside %d to %d (0 or absent takes the default)", b.name, b.v, b.lo, b.hi)
		}
	}
	return nil
}

func catalogueFor(e providerEntry) string {
	if e.Local || e.CapabilityCatalogue == nil {
		return ""
	}
	return strings.TrimRight(*e.CapabilityCatalogue, "/")
}

func cloneCapabilities(in map[string]modelCapability) map[string]modelCapability {
	if in == nil {
		return nil
	}
	out := make(map[string]modelCapability, len(in))
	for k, v := range in {
		v = copyModelCapability(v)
		out[k] = v
	}
	return out
}

func cloneFloors(in map[string][]string) map[string][]string {
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}

type effectiveCaps struct {
	models map[string]modelCapability
	floors map[string][]string

	shippedEffort map[string]bool
}

func (e *effectiveCaps) effortIsShipped(model string) bool {
	return e != nil && e.shippedEffort[model]
}

func newEffectiveCaps(reg *providerRegistry) *effectiveCaps {
	base := embeddedRegistry()
	s := &effectiveCaps{
		models:        make(map[string]modelCapability, len(base.ModelCapabilities)),
		floors:        make(map[string][]string, len(base.DialectEffortFloor)),
		shippedEffort: make(map[string]bool, len(base.ModelCapabilities)),
	}
	for k, v := range base.ModelCapabilities {
		s.models[k] = copyModelCapability(v)
		s.shippedEffort[k] = len(v.Effort) > 0
	}
	for k, v := range base.DialectEffortFloor {
		s.floors[k] = v
	}
	if reg != nil {
		for k, v := range reg.ModelCapabilities {
			base := s.models[k]

			if v.CacheBreakpoints == nil {
				v.CacheBreakpoints = base.CacheBreakpoints
			}
			if v.MaxCompletionTokens == nil {
				v.MaxCompletionTokens = base.MaxCompletionTokens
			}
			if v.MaxOutputTokens == 0 {
				v.MaxOutputTokens = base.MaxOutputTokens
			}
			if v.ContextLength == 0 {
				v.ContextLength = base.ContextLength
			}
			if v.CacheRetentions == nil {
				v.CacheRetentions = base.CacheRetentions
			}
			if v.ImageTokens == 0 {
				v.ImageTokens = base.ImageTokens
			}
			if v.FileTokens == 0 {
				v.FileTokens = base.FileTokens
			}
			if v.ImageMaxBytes == 0 {
				v.ImageMaxBytes = base.ImageMaxBytes
			}
			if v.ImagesMaxBytes == 0 {
				v.ImagesMaxBytes = base.ImagesMaxBytes
			}
			if v.ImageMaxSide == 0 {
				v.ImageMaxSide = base.ImageMaxSide
			}
			if v.ImagesMaxCount == 0 {
				v.ImagesMaxCount = base.ImagesMaxCount
			}

			if v.Effort == nil {
				v.Effort = base.Effort
			} else {
				s.shippedEffort[k] = false
			}
			s.models[k] = copyModelCapability(v)
		}
		for k, v := range reg.DialectEffortFloor {
			s.floors[k] = v
		}
	}
	return s
}

func (r *providerRegistry) effective() *effectiveCaps {
	if r != nil && r.eff != nil {
		return r.eff
	}
	return newEffectiveCaps(r)
}

func (s *effectiveCaps) capabilityFor(model string) (modelCapability, bool) {
	if s == nil {
		return modelCapability{}, false
	}
	c, ok := s.models[model]
	if !ok {
		return modelCapability{}, false
	}
	return copyModelCapability(c), true
}

func (s *effectiveCaps) dialectFloor(apiType string) ([]string, bool) {
	if s == nil {
		return nil, false
	}
	levels, ok := s.floors[apiType]
	if !ok {
		return nil, false
	}

	return slices.Clone(levels), true
}

func effortLevelsFor(eff *effectiveCaps, e providerEntry, model string) []string {
	if c, ok := eff.capabilityFor(model); ok {

		return c.Effort
	}
	return e.EffortLevels
}

func thinkingShapeFor(eff *effectiveCaps, e providerEntry, model string) string {
	if e.ThinkingMode == "off" {
		return "off"
	}
	if c, ok := eff.capabilityFor(model); ok && c.Thinking != "" {
		return c.Thinking
	}
	return e.ThinkingMode
}

func (c modelCapability) cacheBreakpoints() bool {
	return c.CacheBreakpoints != nil && *c.CacheBreakpoints
}

func (c modelCapability) modernOutputLimit() bool {
	return c.MaxCompletionTokens != nil && *c.MaxCompletionTokens
}

func copyModelCapability(c modelCapability) modelCapability {
	c.Effort = slices.Clone(c.Effort)
	c.CacheRetentions = slices.Clone(c.CacheRetentions)
	if c.CacheBreakpoints != nil {
		v := *c.CacheBreakpoints
		c.CacheBreakpoints = &v
	}
	if c.MaxCompletionTokens != nil {
		v := *c.MaxCompletionTokens
		c.MaxCompletionTokens = &v
	}
	if c.Images != nil {
		v := *c.Images
		c.Images = &v
	}
	c.Input, c.Output = maps.Clone(c.Input), maps.Clone(c.Output)
	if c.Tools != nil {
		v := *c.Tools
		c.Tools = &v
	}
	return c
}

func (c modelCapability) takes(kind string) *bool {
	if v, ok := c.Input[kind]; ok {
		return &v
	}
	return nil
}

func foldImages(rows map[string]modelCapability) {
	for model, row := range rows {
		if row.Images == nil {
			continue
		}
		row.Input = maps.Clone(row.Input)
		if row.Input == nil {
			row.Input = map[string]bool{}
		}
		_, row.spelledBoth = row.Input["image"]
		row.spelled = row.Images
		row.Input["image"], row.Images = *row.Images, nil
		rows[model] = row
	}
}

func (c modelCapability) MarshalJSON() ([]byte, error) {
	type fields modelCapability
	if v, ok := c.Input["image"]; ok && c.spelled != nil && *c.spelled == v {
		images := v
		c.Images = &images
		if !c.spelledBoth {
			c.Input = maps.Clone(c.Input)
			delete(c.Input, "image")
			if len(c.Input) == 0 {
				c.Input = nil
			}
		}
	}
	return json.Marshal(fields(c))
}

func (c modelCapability) gives(kind string) *bool {
	if v, ok := c.Output[kind]; ok {
		return &v
	}
	return nil
}

func validateCapabilities(rows map[string]modelCapability) error {
	for _, model := range slices.Sorted(maps.Keys(rows)) {
		row := rows[model]
		for _, side := range []struct {
			name  string
			kinds []string
			said  map[string]bool
		}{{"input", inputKinds, row.Input}, {"output", outputKinds, row.Output}} {
			for _, kind := range slices.Sorted(maps.Keys(side.said)) {
				if !slices.Contains(side.kinds, kind) {
					return fmt.Errorf("model_capabilities[%q].%s: %q is not a kind (want %s)", model, side.name, kind, strings.Join(side.kinds, ", "))
				}
			}
		}
		if v, ok := row.Input["image"]; ok && row.Images != nil && *row.Images != v {
			return fmt.Errorf("model_capabilities[%q]: \"images\" and \"input.image\" disagree", model)
		}
	}
	return nil
}
