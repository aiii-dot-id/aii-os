package dashboard

import "testing"

const notePageU1JS = homeReaderJS + `
async function run() {
  held.recorded.push(row(1, 'operator', 'Hello'), row(2, 'resident', 'Good morning.'));
  await open();
  S.go('chat'); await serve(); await tick();

  const written = at(7, 15);
  const text = 'Good morning. I shipped the parser. The backup ran cleanly. I shipped the parser.';
  say({
    type: 'identity',
    identity: {
      beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
      note: {
        text,
        written_at: written,
        unchecked: 0,
        not_succeeded: [],
        not_succeeded_more: 0,
        claims: [
          { sentence: 'I shipped the parser.', entries: ['9007199254740993'], outcomes: [] },
          { sentence: 'The backup ran cleanly.', entries: ['42'], outcomes: [] },
          { sentence: 'I shipped the parser.', entries: ['12', '13'], outcomes: [] },
        ],
      },
    },
  });
  await until(() => ($('chat-note') && ($('chat-note').textContent || '').includes('A note from Mira')), 5000);
  await tick();

  const chatView = $('view-chat');
  const chatNote = $('chat-note');
  const expandingOnChat = chatView.querySelector('details.chat-head__note, #chat-note details, #chat-note .c-note');
  const chatWhereMatches = ((chatNote && chatNote.textContent) || '').match(/Where this comes from/g) || [];
  check(!expandingOnChat, 'expanding/inline note still rendered on #view-chat: ' + (expandingOnChat ? expandingOnChat.tagName + '.' + expandingOnChat.className : ''));
  check(chatWhereMatches.length === 0, 'provenance still rendered on #view-chat (Where this comes from count=' + chatWhereMatches.length + ')');
  check(!((chatNote && chatNote.textContent) || '').includes('I shipped the parser.'), 'note body text still rendered inline on #view-chat');

  const link = chatNote && chatNote.querySelector(':scope > a.chat-head__note-link');
  check(link && link.getAttribute('href') === '#/note' && link.textContent.trim() === 'A note from Mira',
    'chat page does not show compact "A note from Mira" link to #/note (got ' + JSON.stringify(chatNote ? chatNote.innerHTML.slice(0, 140) : '') + ')');

  if (!link) {
    const mainWhereCount = (document.querySelectorAll('#view-chat .c-note__where') || []).length;
    check(mainWhereCount === 1, 'multi-claim note repeats "Where this comes from" ' + mainWhereCount + ' times (want 1 single section at the end)');
    return done();
  }

  link.click();
  await until(() => S.view === 'note' && document.querySelector('#view-note .c-note .c-note__voice'), 5000);
  await tick();

  const noteView = $('view-note');
  const art = noteView && noteView.querySelector('.c-note');
  check(art && art.dataset.state === 'note', 'note page did not render the note article');

  const voice = [...art.querySelectorAll('.c-note__voice')].map(e => e.textContent).join('');
  check(voice === text, 'note text was altered on #/note: ' + JSON.stringify(voice));

  const bodyWhere = art.querySelectorAll('.c-note__body .c-note__where');
  check(bodyWhere.length === 0, 'provenance still repeats inline inside .c-note__body: count=' + bodyWhere.length);

  const whereSections = art.querySelectorAll('.c-note__where');
  const whereTextCount = ((art.textContent || '').match(/Where this comes from/g) || []).length;
  check(whereSections.length === 1 && whereTextCount === 1,
    'expected exactly one "Where this comes from" section on note page, got elements=' + whereSections.length + ' textCount=' + whereTextCount);

  const whereEl = whereSections[0];
  check(whereEl && art.lastElementChild === whereEl, 'the single "Where this comes from" section is not at the end of the note');

  const rows = [...(whereEl ? whereEl.querySelectorAll('.c-note__source') : [])].map(li => ({
    sentence: (li.querySelector('.c-note__source-text') || {}).textContent?.trim() || '',
    links: [...li.querySelectorAll('a')].map(a => ({ href: a.getAttribute('href'), text: a.textContent.trim() })),
  }));
  const wantRows = [
    { sentence: 'I shipped the parser.', links: [{ href: '#/identity/record/9007199254740993', text: '#9007199254740993' }] },
    { sentence: 'The backup ran cleanly.', links: [{ href: '#/identity/record/42', text: '#42' }] },
    { sentence: 'I shipped the parser.', links: [{ href: '#/identity/record/12', text: '#12' }, { href: '#/identity/record/13', text: '#13' }] },
  ];
  check(JSON.stringify(rows) === JSON.stringify(wantRows),
    'provenance rows mismatch:\ngot:  ' + JSON.stringify(rows) + '\nwant: ' + JSON.stringify(wantRows));

  const quoteBtns = [...(whereEl ? whereEl.querySelectorAll('.c-note__quote') : [])];
  check(quoteBtns.length === 3, 'expected 3 Quote buttons on entry-backed provenance rows, got ' + quoteBtns.length);
  if (quoteBtns.length) {
    $('msg-input').value = 'Keep this draft.';
    quoteBtns[0].click();
    await until(() => S.view === 'chat' && $('msg-input').value === 'Keep this draft.\nMira, about "I shipped the parser.": ', 5000);
    check(S.view === 'chat' && $('msg-input').value === 'Keep this draft.\nMira, about "I shipped the parser.": ',
      'Quote from #/note did not preserve draft and return to chat: view=' + S.view + ' val=' + JSON.stringify($('msg-input').value));
    $('msg-input').value = '';
    S.go('note');
    await until(() => S.view === 'note', 5000);
    await tick();
  }

  const back = noteView.querySelector('a.note-page__back[href="#/chat"]');
  check(!!back, 'note page lacks Back to Chat link');
  if (back) {
    back.click();
    await until(() => S.view === 'chat', 5000);
    check(S.view === 'chat', 'Back to Chat did not return to chat view');
  }
  done();
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`

const notePageU1OverlapAndOutcomesJS = homeReaderJS + `
async function run() {
  held.recorded.push(row(1, 'operator', 'Hello'), row(2, 'resident', 'Good morning.'));
  await open();
  S.go('note'); await serve(); await tick();

  const text = 'I shipped the parser and ran the backup. The email to Ola did not go out. The build finished cleanly.';
  say({
    type: 'identity',
    identity: {
      beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
      note: {
        text,
        written_at: at(7, 20),
        unchecked: 0,
        not_succeeded_more: 0,
        claims: [
          { sentence: 'I shipped the parser', entries: ['10'], outcomes: [] },
          { sentence: 'the parser and ran the backup.', entries: ['20'], outcomes: [] },
          { sentence: 'The email to Ola did not go out.', entries: [], outcomes: ['e1'] },
          { sentence: 'The build finished cleanly.', entries: [], outcomes: ['o-confirmed'] },
        ],
        not_succeeded: [
          { id: 'e1', kind: 'tool_result', outcome: 'failed', summary: 'send_email: to Ola', at: at(6, 5) },
        ],
      },
    },
  });
  await until(() => document.querySelector('#view-note .c-note[data-state="note"]'), 5000);
  await tick();

  const art = document.querySelector('#view-note .c-note');
  const voice = [...art.querySelectorAll('.c-note__voice')].map(e => e.textContent).join('');
  check(voice === text, 'note prose was altered with overlapping claims: ' + JSON.stringify(voice));

  const whereSections = art.querySelectorAll('.c-note__where');
  check(whereSections.length === 1 && art.lastElementChild === whereSections[0],
    'expected single provenance section at end, got ' + whereSections.length);

  const rows = [...whereSections[0].querySelectorAll('.c-note__source')].map(li => ({
    sentence: (li.querySelector('.c-note__source-text') || {}).textContent?.trim() || '',
    links: [...li.querySelectorAll('a')].map(a => a.getAttribute('href')),
    outcomes: [...li.querySelectorAll('.c-note__outcome')].map(o => o.textContent.trim()),
  }));
  const wantRows = [
    { sentence: 'I shipped the parser', links: ['#/identity/record/10'], outcomes: [] },
    { sentence: 'the parser and ran the backup.', links: ['#/identity/record/20'], outcomes: [] },
    { sentence: 'The email to Ola did not go out.', links: [], outcomes: ['send_email: to Ola (failed)'] },
    { sentence: 'The build finished cleanly.', links: [], outcomes: ['Recorded outcome o-confirmed'] },
  ];
  const quoteCounts = [...whereSections[0].querySelectorAll('.c-note__source')].map(li => li.querySelectorAll('.c-note__quote').length);
  check(JSON.stringify(quoteCounts) === JSON.stringify([1, 1, 0, 0]),
    'expected Quote buttons only on entry-backed provenance rows, got ' + JSON.stringify(quoteCounts));
  check(JSON.stringify(rows) === JSON.stringify(wantRows),
    'overlapping / outcome-only provenance rows mismatch:\ngot:  ' + JSON.stringify(rows) + '\nwant: ' + JSON.stringify(wantRows));
  done();
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`

const notePageU1ColdRouteJS = homeReaderJS + `
async function run() {
  held.recorded.push(row(1, 'operator', 'Hello'), row(2, 'resident', 'Good morning.'));
  await until(() => sockets.length > 0 && S.go, 5000);
  const s = sockets[sockets.length - 1];
  s.open();
  say({ type: 'status', stats: { born: true, name: 'Mira', stage: 'awakened', llm: 'test' } });
  say({ type: 'continuity', continuity: { mode: 'normal', ledger_seq: 5 } });
  S.go('note');
  await until(() => S.view === 'note' && document.querySelector('#view-note .c-note'), 5000);
  await tick();

  const art = () => document.querySelector('#view-note .c-note');
  const bodyText = () => (art() && art().textContent) || '';
  const idReqs = () => sent.filter(m => m.type === 'query' && m.query === 'identity' && m.request_id);

  // Before any identity frame arrives, #/note must show loading, NEVER "No note".
  check(art().dataset.state === 'loading', 'cold #/note before identity reply had state=' + JSON.stringify(art().dataset.state) + ' text=' + JSON.stringify(bodyText()));
  check(!/No note/i.test(bodyText()), 'cold #/note falsely said "No note" while identity read was pending: ' + JSON.stringify(bodyText()));

  if (COLD_CASE === 'delayed-note') {
    const reqID = idReqs().at(-1)?.request_id || '';
    say({
      type: 'identity',
      request_id: reqID,
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Arrived after delay.', written_at: at(8, 0), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await until(() => art().dataset.state === 'note', 5000);
    await tick();
    check(bodyText().includes('Arrived after delay.'), 'delayed note text did not render: ' + JSON.stringify(bodyText()));
    return done();
  }

  if (COLD_CASE === 'confirmed-empty') {
    const reqID = idReqs().at(-1)?.request_id || '';
    say({
      type: 'identity',
      request_id: reqID,
      identity: { beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '', note: null },
    });
    await until(() => art().dataset.state === 'none', 5000);
    await tick();
    check(bodyText().includes('No note from Mira yet.'), 'confirmed empty identity reply did not render empty state: ' + JSON.stringify(bodyText()));
    return done();
  }

  if (COLD_CASE === 'read-error') {
    const reqs = idReqs();
    check(reqs.length > 0, 'no identity query with request_id was sent on cold #/note visit');
    const reqID = reqs.at(-1).request_id;
    const reason = 'the note to the operator: the kept note cannot be read: unexpected EOF';
    say({ type: 'error', request_id: reqID, message: reason });
    await until(() => art().dataset.state === 'error', 5000);
    await tick();
    check(!/No note/i.test(bodyText()), 'read error falsely displayed "No note": ' + JSON.stringify(bodyText()));
    check(bodyText().includes(reason), 'read error reason missing from #/note: ' + JSON.stringify(bodyText()));

    // A later successful identity reply clears the error and renders the note.
    say({
      type: 'identity',
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Recovered note.', written_at: at(8, 5), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await until(() => art().dataset.state === 'note', 5000);
    await tick();
    check(bodyText().includes('Recovered note.') && !bodyText().includes(reason),
      'successful identity reply did not clear prior read error: ' + JSON.stringify(bodyText()));
    return done();
  }

  if (COLD_CASE === 'paired-empty-then-error-then-recovery') {
    const reqs = idReqs();
    check(reqs.length >= 2, 'expected at least two outstanding identity queries on cold #/note visit, got ' + reqs.length);
    const firstID = reqs[0].request_id;
    const latestID = reqs[reqs.length - 1].request_id;
    check(firstID !== latestID, 'expected distinct request_ids for outstanding identity reads');

    // 1. Earlier query settles empty.
    say({
      type: 'identity',
      request_id: firstID,
      identity: { beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '', note: null },
    });
    await until(() => art().dataset.state === 'none', 5000);
    await tick();

    // 2. Newer outstanding query returns a read error: must NOT stay on "No note yet".
    const reason = 'the note to the operator: disk read failed';
    say({ type: 'error', request_id: latestID, message: reason });
    await until(() => art().dataset.state === 'error', 5000);
    await tick();
    check(!/No note/i.test(bodyText()), 'paired read error stayed on "No note": ' + JSON.stringify(bodyText()));
    check(bodyText().includes(reason), 'paired read error reason missing: ' + JSON.stringify(bodyText()));

    // 3. Re-entering #/note sends a new identity read; while pending it must show loading, NOT "No note", then recover cleanly on success.
    S.go('chat'); await tick();
    S.go('note');
    await until(() => S.view === 'note', 5000);
    await tick();
    check(art().dataset.state === 'loading' && !/No note/i.test(bodyText()),
      'retry after read error flashed non-loading state: state=' + JSON.stringify(art().dataset.state) + ' text=' + JSON.stringify(bodyText()));
    const recoveryID = idReqs().at(-1).request_id;
    check(recoveryID !== latestID, 'retry did not issue a fresh identity query');
    say({
      type: 'identity',
      request_id: recoveryID,
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Fresh recovered note.', written_at: at(8, 10), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await until(() => art().dataset.state === 'note', 5000);
    await tick();
    check(bodyText().includes('Fresh recovered note.') && !bodyText().includes(reason),
      'recovery reply did not render note cleanly: ' + JSON.stringify(bodyText()));
    return done();
  }

  if (COLD_CASE === 'busy-refusal-does-not-block-earlier-success') {
    const reqs = idReqs();
    check(reqs.length >= 2, 'expected at least two outstanding identity queries, got ' + reqs.length);
    const firstID = reqs[0].request_id;
    const latestID = reqs[reqs.length - 1].request_id;
    check(firstID !== latestID, 'expected distinct request_ids for busy-refusal control');

    // Newer query is refused (e.g. busy queue): refusal must NOT advance the
    // applied identity sequence and block the still-in-flight earlier success.
    const reason = 'dashboard busy: too many concurrent identity reads';
    say({ type: 'error', request_id: latestID, message: reason });
    await until(() => art().dataset.state === 'error', 5000);
    await tick();

    say({
      type: 'identity',
      request_id: firstID,
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Earlier valid identity.', written_at: at(8, 12), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await tick(); await tick();
    check(art().dataset.state === 'note' && bodyText().includes('Earlier valid identity.') && !bodyText().includes(reason),
      'refusal on newer request blocked earlier valid identity reply: state=' + JSON.stringify(art().dataset.state) + ' text=' + JSON.stringify(bodyText()));
    return done();
  }

  if (COLD_CASE === 'stale-error-does-not-overwrite-newer-success') {
    const reqs = idReqs();
    check(reqs.length >= 2, 'expected at least two outstanding identity queries, got ' + reqs.length);
    const firstID = reqs[0].request_id;
    const latestID = reqs[reqs.length - 1].request_id;

    // Newer query succeeds first.
    say({
      type: 'identity',
      request_id: latestID,
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Newer settled note.', written_at: at(8, 15), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await until(() => art().dataset.state === 'note', 5000);
    await tick();

    // Late refusal for the older query must NOT overwrite the newer success.
    say({ type: 'error', request_id: firstID, message: 'stale earlier failure' });
    await tick(); await tick();
    check(art().dataset.state === 'note' && bodyText().includes('Newer settled note.') && !bodyText().includes('stale earlier failure'),
      'stale earlier error overwrote newer identity: state=' + JSON.stringify(art().dataset.state) + ' text=' + JSON.stringify(bodyText()));
    return done();
  }

  if (COLD_CASE === 'duplicate-consumed-id-cannot-overwrite-newer-identity') {
    const reqs = idReqs();
    check(reqs.length >= 2, 'expected at least two outstanding identity queries, got ' + reqs.length);
    const firstID = reqs[0].request_id;
    const latestID = reqs[reqs.length - 1].request_id;
    check(firstID !== latestID, 'expected distinct request_ids for duplicate-reply control');

    // 1. Earlier query succeeds, then newer query succeeds.
    say({
      type: 'identity',
      request_id: firstID,
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Older note.', written_at: at(8, 1), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await until(() => art().dataset.state === 'note' && bodyText().includes('Older note.'), 5000);
    say({
      type: 'identity',
      request_id: latestID,
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Current newer note.', written_at: at(8, 20), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await until(() => bodyText().includes('Current newer note.'), 5000);
    await tick();

    // 2. Duplicate reply with the older nonempty, already-consumed request_id
    //    must be ignored and MUST NOT overwrite the newer displayed identity.
    say({
      type: 'identity',
      request_id: firstID,
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Duplicate older note.', written_at: at(8, 1), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await tick(); await tick();
    check(art().dataset.state === 'note' && bodyText().includes('Current newer note.') && !bodyText().includes('Duplicate older note.'),
      'duplicate reply with consumed request_id overwrote newer identity: state=' + JSON.stringify(art().dataset.state) + ' text=' + JSON.stringify(bodyText()));

    // 3. A legitimate unsolicited ID-less identity frame must still apply.
    say({
      type: 'identity',
      identity: {
        beliefs: [], intentions: [], experiences: [], charter: '', synthesis: '',
        note: { text: 'Unsolicited ID-less push.', written_at: at(8, 25), unchecked: 0, claims: [], not_succeeded: [], not_succeeded_more: 0 },
      },
    });
    await until(() => bodyText().includes('Unsolicited ID-less push.'), 5000);
    await tick();
    check(art().dataset.state === 'note' && bodyText().includes('Unsolicited ID-less push.'),
      'legitimate ID-less identity frame did not update view: state=' + JSON.stringify(art().dataset.state) + ' text=' + JSON.stringify(bodyText()));
    return done();
  }

  check(false, 'unknown COLD_CASE: ' + COLD_CASE);
  done();
}
run().catch(e => report('FAIL: the run stopped: ' + ((e && e.message) || e)));
`

func TestNotePageU1CompactChatLinkAndSingleProvenance(t *testing.T) {
	runRealPage(t, statusFakeSocketJS, notePageU1JS, homeStyles)
}

func TestNotePageU1OverlappingClaimsAndOutcomesOnly(t *testing.T) {
	runRealPage(t, statusFakeSocketJS, notePageU1OverlapAndOutcomesJS, homeStyles)
}

func TestNotePageU1ColdRouteLifecycle(t *testing.T) {
	for _, c := range []string{
		"delayed-note",
		"confirmed-empty",
		"read-error",
		"paired-empty-then-error-then-recovery",
		"busy-refusal-does-not-block-earlier-success",
		"stale-error-does-not-overwrite-newer-success",
		"duplicate-consumed-id-cannot-overwrite-newer-identity",
	} {
		t.Run(c, func(t *testing.T) {
			runRealPage(t, statusFakeSocketJS, "const COLD_CASE = '"+c+"';\n"+notePageU1ColdRouteJS, homeStyles)
		})
	}
}
