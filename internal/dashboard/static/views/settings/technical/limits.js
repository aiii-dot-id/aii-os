import { drawForm, fieldHTML, formHTML, groupHTML, hint, moreHTML, named, say, settingHTML, settingOf } from './forms.js';
import { S } from '../../../state.js';
import W from '../../../strings/settings-technical-forms.js';
import { LIMIT_GROUPS } from './setting-names.js';
export { LIMIT_GROUPS };

const L = W.limits;
const DISK_FLOOR = new Set(['plugins.runtime.disk_floor_percent', 'plugins.runtime.disk_floor_cap_mb']);
const LOCAL_ONLY = new Set(['agency.turn_seconds_local', 'agency.subagent_wall_seconds_local']);
const localSetUp = c => (S.providers || []).some(p => p.local && (p.status === 'ok' || p.name === c.llm?.provider || (c.agency?.roles || []).some(r => r.provider === p.name)));

export function drawLimits(root) {
  const c = S.config;
  if (!c) { root.dataset.form = ''; root.textContent = W.loading; return; }
  const fields = rows => rows.filter(([key]) => !LOCAL_ONLY.has(key) || localSetUp(c)).map(([key, word]) => {
    const set = settingOf(c, key);
    const older = DISK_FLOOR.has(key) && c.plugins?.machine?.floor_not_read ? ' ' + L.pluginDiskFloorNotRead : '';
    return set ? settingHTML(set, c, named(L[word]), named((L[word + 'Hint'] || '') + older), 'applies from the next turn') : '';
  }).join('');
  const word = w => L[w];
  const kept = groupHTML(L.groupKept,
    fieldHTML({ id: 'cfg-ptokens', label: L.promptBudget, about: L.promptBudgetHint, value: c.prompt.max_tokens || '', short: true, type: 'number', unit: 'tokens', attrs: ' min="0" step="1"' }) +
    fieldHTML({ id: 'cfg-pturns', label: L.recentTurns, about: L.recentTurnsHint, value: c.prompt.recent_turns, short: true, type: 'number', attrs: ' min="0" step="1"' }) +
    fields(LIMIT_GROUPS[2][1]) + moreHTML(L.groupKept, [['prompt.max_tokens', 'promptBudget'], ...LIMIT_GROUPS[2][1]], c, word));
  drawForm(root, 'limits', formHTML('limits', say(L.heading),
    hint(L.unlimitedNote) +
    LIMIT_GROUPS.map(([title, rows], i) => i === 2 ? kept : groupHTML(title, fields(rows) + moreHTML(title, rows, c, word))).join(''), L.applies));
}
