#!/bin/sh
# test/guards.sh — the tree-wide guards, in seconds, BEFORE A COMMIT.
#
# The gate proves a tree and takes minutes. The trap it
# cannot close is the one between gates: an author runs the tests of the
# package they changed, and the rule they broke is held by a test in a
# package they never opened — a log category declared nowhere
# (internal/logsink), a date ahead of the clock in a document
# (internal/store), a publisher taken as a value, a drill grepping prose
# (test/). Those tests are fast and read the WHOLE tree; they were simply
# never the ones at hand. Twice in one week that cost a red gate, and the
# second time it would have been a third if./test had not been run by
# habit rather than by rule.
#
# A guard joins this runner by carrying one line immediately above its
# func:        // guard:tree
# and nothing here lists names, so nothing here goes stale. The known
# guards are held to the marker by TestTheTreeGuardsCarryTheirMarker.
#
# Exit status is the verdict. It is not the gate and replaces none of it.
set -u
. "$(dirname "$0")/toolchain.sh"
cd "$(dirname "$0")/.." || exit 2

# THIS REPOSITORY'S FILES, as git lists them: tracked, and new ones not
# ignored. Walking the directory walked every other agent's worktree
# nested in this checkout too (.claude/worktrees/...), and failed this
# run over files that are not ours (2026-09-28); git does not descend
# into another worktree. A path staged and then deleted has nothing to
# read and is skipped.
own() {
	git -c core.quotePath=off ls-files --cached --others --exclude-standard -- "$1" |
		while IFS= read -r f; do
			if [ -f "$f" ]; then printf '%s\n' "$f"; fi
		done
}

fail=0
if unformatted=$(own '*.go' | tr '\n' '\0' | xargs -0 -r "$(dirname "$GO")/gofmt" -l 2>&1); then
	[ -z "$unformatted" ] || { echo "guards: gofmt: $unformatted"; fail=1; }
else
	echo "guards: gofmt failed"
	printf '%s\n' "$unformatted"
	fail=1
fi
git diff --check >/dev/null 2>&1 || { echo "guards: git diff --check reports whitespace errors"; fail=1; }

# WHAT WOULD THIS BRANCH TAKE AWAY? The revert check is the gate's, and it
# is asked here first because the fault it catches is made at commit time:
# a worktree older than main holds old copies of other sessions' files, and
# staging from it (`git add -A`, or a soft reset onto a main that has moved)
# commits their work's removal as one's own change. The gate is green on
# such a tree — the removed work's tests are removed with it. A landing on
# 2026-09-20 did exactly that and reverted four commits of another
# session; asking here is so that it is seen in seconds, before the commit
# is ever offered to a gate. The check judges a branch that sits on top of
# main, and its own words say so when this one does not.
if [ -x ./test/no_silent_revert.sh ]; then
	if out=$(./test/no_silent_revert.sh 2>&1); then
		echo "guards: ok   revert check ($(printf '%s' "$out" | tr '\n' ' ' | sed 's/ *$//'))"
	else
		echo "guards: FAIL revert check"
		printf '%s\n' "$out"
		fail=1
	fi
fi

# Resolve // guard:tree from real Go declarations in the active build,
# cross-check against `go test -list`, run each package with `-json`, and
# require a terminal PASS for every selected test name (refusing any skip,
# failure, or absent execution).
if ! "$GO" run ./test/testselect -go "$GO" -mode guards; then
	fail=1
fi
[ "$fail" = 0 ] && echo "GUARDS_PASS" || echo "GUARDS_FAIL"
exit "$fail"
