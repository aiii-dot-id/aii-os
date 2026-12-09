import { S } from '../../../state.js';
import WSHELL from '../../../strings/shell.js';
import W from '../../../strings/settings-technical-forms.js';
import WT from '../../../strings/settings-technical.js';
import WACCESS from '../../../strings/settings-access.js';
import WPEOPLE from '../../../strings/settings-people.js';
import WAPP from '../../../strings/settings-app.js';

const R = W.reflection;
export const REFLECTION_GROUPS = [
  [R.groupWhen, [['agency.rhythm_seconds', 'cadence'], ['cognition.consolidate_spacing_seconds', 'spacing'], ['cognition.self_model_every_minutes', 'portraitEvery'], ['cognition.identity_review_every_minutes', 'reviewEvery']]],
  [R.groupPass, [['cognition.consolidate_batch', 'experiencesPerPass'], ['cognition.consolidate_max_ops', 'changesPerPass'], ['cognition.facility_max_output_tokens', 'facilityMaxOutput'], ['agency.outcome_window', 'outcomeWindow'], ['agency.tool_outcome_min', 'toolPatternAt'], ['agency.tool_outcome_window', 'toolPatternWait'], ['prompt.dream_conversation_max_chars', 'dreamReads'], ['prompt.tensions_max_chars', 'contradictionsShown'], ['prompt.excerpt_chars', 'quotedMax']]],
  [R.groupPortrait, [['cognition.self_model_evidence_rows', 'portraitRecent'], ['cognition.self_model_spoken_rows', 'portraitOthers'], ['prompt.self_model_max_tokens', 'portraitMax']]],
  [R.groupRides, [['prompt.charter_max_tokens', 'charterMax'], ['prompt.ring2_evidence_max_chars', 'evidenceShown'], ['prompt.ring3_max_chars', 'workingTruthMax'], ['prompt.surfacing_max_chars', 'dreamNoteMax'], ['prompt.operator_beliefs_max_chars', 'aboutYouShown'], ['prompt.brief_max_chars', 'briefMax'], ['prompt.ring3_recent_experiences', 'recentInTruth'], ['prompt.work_card_beliefs', 'beliefsOnWork'], ['prompt.alarm_firings', 'alarmsListed']]],
];

const L = W.limits;
export const LIMIT_GROUPS = [
  [L.groupTurn, [['agency.turn_token_budget', 'turnTokens'], ['agency.turn_seconds_local', 'turnSecondsLocal'], ['agency.tool_schema_refusals', 'toolsLeftOut'], ['agency.turn_checkpoint_calls', 'checkpointCalls'], ['agency.turn_checkpoint_slack', 'checkpointSlack'], ['agency.turn_checkpoint_grace_rounds', 'graceRounds'], ['agency.max_turn_continuations', 'continuations'], ['agency.continuation_wall_seconds', 'continuationWall'], ['agency.alarm_wall_seconds', 'alarmWall'], ['agency.harvest_wall_seconds', 'harvestWall'], ['agency.max_tool_rounds', 'maxRounds'], ['agency.max_tool_calls', 'maxToolCalls']]],
  [L.groupHelpers, [['agency.subagent_max_tool_rounds', 'helperRounds'], ['agency.subagent_max_tool_calls', 'helperCalls'], ['agency.subagent_max_legs', 'helperLegs'], ['agency.subagent_wall_seconds', 'helperWall'], ['agency.subagent_wall_seconds_local', 'helperWallLocal']]],
  [L.groupKept, [['agency.work_line_max_chars', 'workLineMax'], ['prompt.standing_max_chars', 'standingStateMax'], ['prompt.playbook_max_bytes', 'playbookShown'], ['record.tool_result_runes', 'toolResultKept'], ['prompt.max_tool_result_chars', 'toolResultShown']]],
  [L.groupProvider, [['llm.timeout_seconds', 'requestTimeout'], ['llm.retries', 'retries'], ['llm.retry_backoff_ms', 'retryPause'], ['llm.model_list_timeout_seconds', 'discoverTimeout'], ['llm.model_list_cache_seconds', 'providerAnswerStands']]],
  [L.groupPlugins, [['tools.webfetch_max_bytes', 'webFetchMax'], ['plugins.context_providers', 'pluginsRead'], ['plugins.context_timeout_ms', 'pluginContextTime'], ['plugins.runtime.stop_ms', 'pluginStopTime'], ['plugins.runtime.hand_over_ms', 'pluginUpdateWait'], ['plugins.runtime.session_control_ms', 'speechControlWait'], ['plugins.runtime.restart_attempts', 'pluginRestarts'], ['plugins.runtime.disk_floor_percent', 'pluginDiskFloorPercent'], ['plugins.runtime.disk_floor_cap_mb', 'pluginDiskFloorCap']]],
  [L.groupUpdates, [['updates.check_interval_minutes', 'updateCheckMinutes']]],
];

export const seesName = () => {
  const name = (S.identityExists && S.stats && S.stats.name) || '';
  return name ? WT.sees.replace(/\{name\}/g, () => name) : WT.seesNoName;
};

export const TABLE = new Map([
  ...REFLECTION_GROUPS.flatMap(([, rows]) => rows.map(([key, word]) => [key, { word: W.reflection[word], panel: 'reflection' }])),
  ...LIMIT_GROUPS.flatMap(([, rows]) => rows.map(([key, word]) => [key, { word: W.limits[word], panel: 'limits' }])),
  ['prompt.max_tokens', { word: W.limits.promptBudget, panel: 'limits' }],
  ['prompt.recent_turns', { word: W.limits.recentTurns, panel: 'limits' }],
  ['witness_server.url', { word: W.verification.server, panel: 'verification' }],
  ['witness_server.interval_events', { word: W.verification.interval, panel: 'verification' }],
  ['logs.dir', { word: W.logsForm.folder, panel: 'logs' }],
  ['logs.max_backups', { word: W.logsForm.keep, panel: 'logs' }],
  ['logs.compress_days', { word: W.logsForm.compressAfter, panel: 'logs' }],
  ['logs.max_bytes', { word: W.logsForm.rollAt, panel: 'logs' }],
  ['logs.max_total_bytes', { word: W.logsForm.keepUnder, panel: 'logs' }],
  ['cognition.morning_brief_at', { word: W.reflection.briefAt, panel: 'reflection' }],
]);
const PANEL_NAMES = { reflection: W.panels.reflection, limits: W.panels.limits, verification: W.panels.verification, logs: WT.logs };
const BLOCKS = [[/^identity\.db_/, 'technical/storage', W.panels.storage], [/^agency\.roles/, 'technical/helpers', W.panels.helpers],
  [/^witness_server\./, 'technical/verification', W.panels.verification], [/^logs\./, 'technical/logs', WT.logs],
  [/^dashboard\.sent_requests\./, 'technical/sent', seesName], [/^llm\./, 'substrate', WSHELL.model], [/^speech\./, 'speech', W.groups.speech],
  [/^(dashboard|certificate)\./, 'dashboard', WACCESS.title], [/^contacts/, 'messages', WPEOPLE.title], [/^updates\./, 'updates', WAPP.title]];

export function settingName(key) {
  const known = TABLE.get(key);
  const place = placeOf(key);
  if (!place) return { words: known ? known.word : '', page: '' };
  const tab = place.address.startsWith('technical/') ? WT.title || 'Technical' : '';
  return { words: known ? known.word : '', page: 'Settings → ' + (tab ? tab + ' → ' : '') + place.label };
}
export function placeOf(key) {
  const known = TABLE.get(key);
  if (known) return { address: 'technical/' + known.panel, label: PANEL_NAMES[known.panel] };
  const block = BLOCKS.find(([re]) => re.test(key));
  if (!block) return null;
  if (block[1] === 'technical/helpers' && !S.config?.agency?.roles?.length) return null;
  return { address: block[1], label: typeof block[2] === 'function' ? block[2]() : block[2] };
}
