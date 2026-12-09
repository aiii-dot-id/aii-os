import { S } from '../../state.js';
import { $, copyText, fill } from '../../util.js';

export { copyText };
export const linkTo = hash => location.origin + location.pathname + hash;
export const showAddress = hash => { try { history.replaceState(null, '', hash); } catch (err) { } };
export const goTo = hash => { location.hash = hash; };

export const quoteWords = (prefix, name, statement) =>
  fill(name ? prefix : String(prefix).replace('{name}, ', ''), { name, statement: String(statement || '') });

export function putInReply(text) {
  const input = $('msg-input');
  if (!input) return;
  const draft = input.value;
  input.value = draft.length ? draft + (draft.endsWith('\n') ? '' : '\n') + text : text;
  input.dispatchEvent(new Event('input', { bubbles: true }));
  S.go?.('chat');
  input.focus();
  input.setSelectionRange(input.value.length, input.value.length);
}
