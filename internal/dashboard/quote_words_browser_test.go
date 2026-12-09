package dashboard

import "testing"

// quoteWordsJS runs on the shipped page: the quote's words and the reply box, as the
// note's and the beliefs' Quote use them.
const quoteWordsJS = `
import { report, until } from '/__harness.js';
import { quoteWords, putInReply } from '/views/identity/page.js';
import WC from '/strings/chat.js';
async function run() {
  const bad = [];
  const same = (what, got, want) => { if (got !== want) bad.push(what + ': ' + JSON.stringify(got) + ', not ' + JSON.stringify(want)); };
  same('a plain name', quoteWords(WC.quotePrefix, 'Mira', 'I shipped the parser.'), 'Mira, about "I shipped the parser.": ');
  same('a name holding $& and {statement}', quoteWords(WC.quotePrefix, 'A$&B {statement}', 'It is $1 and {name}.'), 'A$&B {statement}, about "It is $1 and {name}.": ');
  same('no name', quoteWords(WC.quotePrefix, '', 'S'), 'about "S": ');
  let input = document.getElementById('msg-input');
  if (!input) { input = document.createElement('textarea'); input.id = 'msg-input'; document.body.appendChild(input); }
  for (const [draft, want] of [['', 'Q'], ['A draft of mine.', 'A draft of mine.\nQ'], ['  ', '  \nQ'], ['\n\n', '\n\nQ'], ['\t', '\t\nQ']]) {
    input.value = draft; putInReply('Q'); same('a draft of ' + JSON.stringify(draft), input.value, want);
  }
  input.value = '';
  report(bad.length ? 'FAIL: ' + bad.join('; ') : 'OK');
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`

// A QUOTE KEEPS THE NAME AND THE DRAFT AS THEY ARE WRITTEN. The
// name and the belief are filled into the quote in one pass, so a display name holding $&
// or {statement} is not mangled; and a draft in the reply box is kept whatever it holds,
// spaces and blank lines included, with the quote on a line after it.
func TestAQuoteKeepsTheNameAndTheDraftAsWritten(t *testing.T) {
	page, modules := topTasksPage(t)
	m := map[string][]byte{}
	for k, v := range modules {
		m[k] = v
	}
	m["/__measure.js"] = []byte(quoteWordsJS)
	runPageInEnginesAtSizeWithHeaders(t, page, m, map[string]string{"Content-Security-Policy": uiCSP}, 1280, 900)
}
