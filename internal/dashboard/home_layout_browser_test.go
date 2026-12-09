package dashboard

import "testing"

const homeLayoutJS = homeReaderJS + `
async function run() {
  const long = Array.from({ length: 40 }, (_, i) => 'Line ' + (i + 1) + ' of a long note, set out so it fills more than a screen.').join(' ');
  held.recorded.push(row(1, 'operator', 'What can you do?'), row(2, 'resident', 'A great deal.'));
  await open();
  S.go('chat'); await serve(); await tick();
  say({ type: 'identity', identity: { beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '', note: { text: long, written_at: new Date().toISOString(), claims: [], not_succeeded: [] } } });
  const later = Date.now() + 3600000;
  say({ type: 'work', work: { live: [{ description: 'Reading the grant letter' }], queued: 0, alarms: [{ id: 'a1', message: 'Call your sister', due_at: later }] } }); await tick();
  await until(() => document.querySelector('#chat-note > a.chat-head__note-link'), 5000);
  const link = document.querySelector('#chat-note > a.chat-head__note-link'), thread = $('thread');
  const reply = document.querySelector('.composer-row.c-reply__box').getBoundingClientRect();
  check(!/Call your sister/.test(document.body.innerText), 'their alarm is said on the conversation\'s page: ' + JSON.stringify(($('chat-head') || {}).innerText));
  check(!document.querySelector('#chat-note details, #chat-note .c-note'), 'an expanding or inline note is rendered on chat');
  check(!($('chat-note').textContent || '').includes('Line 1 of a long note'), 'note body text is rendered inline on chat');
  check(link && link.getAttribute('href') === '#/note' && link.textContent === 'A note from Mira', 'compact link text/href wrong: ' + (link && link.outerHTML));
  const n = link.getBoundingClientRect(), th = thread.getBoundingClientRect();
  check(n.bottom <= th.top + 0.5, 'the note link does not stand above the thread: ' + [n.bottom, th.top].map(Math.round));
  check(Math.abs(n.left - reply.left) <= 1 && n.right <= reply.right + 1, 'the note link does not align with the conversation\'s column: ' + Math.round(n.left) + ' to ' + Math.round(n.right) + ', the reply box ' + Math.round(reply.left) + ' to ' + Math.round(reply.right));
  check(n.top < reply.top, 'the note link is not on the first screen');
  check(n.height <= 48, 'the note link is not compact: height ' + Math.round(n.height));
  check(th.height >= innerHeight * 0.4, 'the thread has no room under the compact note link at ' + innerWidth + ': ' + Math.round(th.height) + ' of ' + innerHeight);
  check(!document.body.innerText.includes('Reading the grant letter') && !$('chat-work'), 'what is under way is listed beside the conversation');
  // Saving is slow: its line starts where the reply box starts, on the screen.
  $('msg-input').value = 'And what should I call you?'; $('msg-input').dispatchEvent(new Event('input', { bubbles: true }));
  $('send-btn').click(); await tick();
  say({ type: 'chat_ack', request_id: sent.filter(f => f.type === 'chat').at(-1).request_id, message: 'accepted' });
  await until(() => /Still saving/.test((document.querySelector('#chat-pending summary') || {}).textContent || ''), 5000).catch(() => {});
  const line = document.querySelector('#chat-pending summary'), boxC = document.querySelector('.composer-row.c-reply__box');
  check(line && /Still saving/.test(line.textContent), 'the slow line is not there: ' + (line && line.textContent));
  check(line && Math.abs(line.getBoundingClientRect().left - boxC.getBoundingClientRect().left) <= 1, 'the slow line starts at ' + (line && Math.round(line.getBoundingClientRect().left)) + ', the reply box at ' + Math.round(boxC.getBoundingClientRect().left));
  done();
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`

const homeNoteCompactLinkJS = homeReaderJS + `
async function run() {
  const written = CASE === 'seen' ? new Date(Date.now() - 3600000).toISOString() : new Date().toISOString();
  held.recorded.push(row(1, 'operator', 'Hello'), row(2, 'resident', 'Hi.'));
  await open();
  S.go('chat'); await serve(); await tick();
  say({ type: 'identity', identity: { beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '', note: { text: 'Good morning.', written_at: written, claims: [], not_succeeded: [] } } });
  await until(() => document.querySelector('#chat-note > a.chat-head__note-link'), 5000);
  const link = document.querySelector('#chat-note > a.chat-head__note-link');
  check(link && link.textContent === 'A note from Mira' && link.getAttribute('href') === '#/note', 'compact link wrong: ' + (link && link.outerHTML));
  check(!document.querySelector('#chat-note details, #chat-note .c-note'), 'inline expansion appeared on chat');
  say({ type: 'identity', identity: { beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '', note: { text: 'Good morning.', written_at: written, claims: [], not_succeeded: [] } } }); await tick();
  check(document.querySelector('#chat-note > a.chat-head__note-link') === link, 'the compact link was recreated from nothing on redraw');
  link.click();
  await until(() => S.view === 'note' && document.querySelector('#view-note .c-note .c-note__voice'), 5000);
  check(S.view === 'note' && document.querySelector('#view-note .c-note').textContent.includes('Good morning.'), 'clicking compact link did not open note page');
  done();
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`

func TestWhatTheConversationsHeadSaysStandsWhereItCanBeRead(t *testing.T) {
	for _, size := range [][2]int{{1280, 800}, {390, 844}} {
		runRealPageAtSize(t, statusFakeSocketJS, homeLayoutJS, homeStyles, size[0], size[1])
	}
}

const aMinuteAgoJS = `try { localStorage.setItem('aii.lastSeenAt', String(Date.now() - 60000)); localStorage.removeItem('aii.view'); } catch (e) {}
`

func TestANoteShowsOnlyACompactLinkOnChatAndOpensItsOwnPage(t *testing.T) {
	for _, c := range []string{"new", "seen"} {
		t.Run(c, func(t *testing.T) {
			runRealPage(t, aMinuteAgoJS+statusFakeSocketJS, "const CASE = '"+c+"';\n"+homeNoteCompactLinkJS, homeStyles)
		})
	}
}
