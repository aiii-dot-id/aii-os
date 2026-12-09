package dashboard

import "testing"

// UNTIL'S DEADLINE IS THE PAGE'S OWN RUNNING TIME. Under load a page's event
// loop froze for about three seconds, and the rows it waited for were drawn on
// its first turn after the freeze, past a deadline the clock had used up while
// the page could do nothing. Here the page freezes itself
// past the deadline and its condition comes true on its first turns after, as
// the fetch did; and on an idle page and a page that keeps running long tasks of
// its own, a condition that never comes ends the wait exactly where until's
// accounting, replayed over the times it polled, says its budget is spent. The
// clock's until fails the first; an until with no bound on the time it excuses
// fails the last. None of it depends on how loaded the host is.
func TestUntilCountsThePagesOwnRunningTime(t *testing.T) {
	page := `<!doctype html><html><head></head><body>
<script type="module">
import { run, until } from '/__harness.js';

// The accounting until keeps, replayed over the times it polled: each poll
// charges the gap before it, at most 100 ms, and excuses the rest. A wait must
// end at the first poll where the condition holds or either budget is spent,
// and at no poll before it. The 1 ms margin keeps the timing of a poll itself
// from deciding the result; host load moves the polls, not the accounting.
const polled = (times, holds) => () => { times.push(performance.now()); return holds(); };
const accounting = (start, times, budget, metAtEnd) => {
  // A wait that never asked its condition would pass everything below.
  if (!times.length) return 'never polled its condition';
  let used = 0, excused = 0, last = start;
  for (let i = 0; i < times.length; i++) {
    const gap = times[i] - last;
    used += Math.min(gap, 100);
    excused += gap - Math.min(gap, 100);
    last = times[i];
    const spent = used > budget + 1 || excused > 3 * budget + 1;
    const nearlySpent = used > budget - 1 || excused > 3 * budget - 1;
    if (i < times.length - 1 && spent) return 'went on ' + (times.length - 1 - i) + ' poll(s) past a spent budget (used ' + Math.round(used) + ', excused ' + Math.round(excused) + ' of ' + budget + ')';
    if (i === times.length - 1 && !metAtEnd && !nearlySpent) return 'ended before its budget was spent (used ' + Math.round(used) + ', excused ' + Math.round(excused) + ' of ' + budget + ')';
  }
  return '';
};

run(async assert => {
  // A page frozen past its deadline whose condition comes true on its first
  // turns after the freeze, as the fetch did under load.
  let met = false;
  const frozen = [];
  const s0 = performance.now();
  const waited = until(polled(frozen, () => met), 3000);
  // The freeze is the subject: nothing on this page runs for 3.5 s, past the 3 s deadline, leaving
  // more than 5 s of the 9 s it may excuse for any stall the host adds.
  const end = performance.now() + 3500;
  while (performance.now() < end) {}
  setTimeout(() => { met = true; }, 30);
  await waited;
  assert(met, 'a frozen page lost its deadline to the freeze');
  const f = accounting(s0, frozen, 3000, true);
  assert(!f, 'the frozen wait ' + f);

  // A condition that never comes ends the wait when its budget is spent.
  const idle = [];
  const s1 = performance.now();
  await until(polled(idle, () => false), 300);
  const i1 = accounting(s1, idle, 300, false);
  assert(!i1, 'a never-met wait on an idle page ' + i1);

  // A page that keeps running long tasks of its own while the condition never
  // comes: what the waits excuse is bounded, so the wait ends within about four
  // times its deadline.
  const hog = setInterval(() => { const e = performance.now() + 600; while (performance.now() < e) {} }, 10);
  const busy = [];
  const s2 = performance.now();
  await until(polled(busy, () => false), 1000);
  clearInterval(hog);
  const b = accounting(s2, busy, 1000, false);
  assert(!b, 'a never-met condition on a busy page: the wait ' + b);
});
</script></body></html>`
	runPageInEngines(t, page, nil)
}
