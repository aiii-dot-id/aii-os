
import { patchChildren, afterMorph } from '../dom.js';

export function providerModels(provider) {
  return ((provider && provider.models) || []).filter(Boolean);
}

export function fillModelPicker(select, provider, preferred) {
  const models = providerModels(provider);
  const current = preferred == null ? ((provider && provider.default_model) || '') : preferred;
  if (current && !models.includes(current)) models.unshift(current);
  const opts = models.map(value => {
    const option = document.createElement('option');
    option.value = value;
    option.textContent = value;
    if (value === current) option.setAttribute('selected', '');
    return option;
  });
  patchChildren(select, ...opts);
  afterMorph(select, () => { if (document.activeElement !== select && select.value !== current) select.value = current; });
}
