#!/bin/sh
# test/native-suite.sh TIMEOUT — the whole suite, as `go test -json` on
# stdout, with its heaviest packages split into parts, every part from one
# queue, at most one per CPU at a time. Run by test/native-run.sh on each
# host from the archived tree's root.
#
# ONE PACKAGE WAS THE RUN. A plain `go test ./...` runs packages side by
# side, but each package's tests one after another in one process: on the
# Windows guest internal/app alone took 49 of the run's 93 minutes while
# its eight CPUs stood mostly idle (cut a, 2026-11-08). Here each heavy
# package's tests are listed for this platform (go test -list) and dealt
# round-robin into parts, each its own `go test -run '^(A|B|…)$'`. The
# heavy list is the packages the race scope shards on Linux (sharded_packages in
# test/run_race_scope.sh), so their tests already run beside each other,
# plus two that are slow only on Windows: internal/tools and ./test. Left
# out, internal/dashboard ran alone for 44 minutes on Linux and 36 on the
# Mac (cut e). Fuzz seed corpora and examples are listed with the tests,
# so a heavy package's run them as before.
#
# AND NO MORE AT ONCE THAN THE MACHINE HAS CPUS, as `go test ./...` runs no
# more packages at once than that. Started all together, the parts were
# some forty-five test processes on the guest's eight CPUs, and two of its
# timing tests ran out of time (a 200 ms hardware probe, the update drill's
# wait; cut g, 2026-11-08) that pass at the go command's own pace. So every
# part, the heavy packages' first and then each other package whole, waits
# in one queue (xargs -P) for one of AII_NATIVE_JOBS places, by default
# the CPUs. Every test still runs once, on this platform, and every event
# is in the output: the skip report (test/skipreport) reads it as before.
#
# The exit is the first non-zero of the parts', in the queue's order, or 0.
#
# PRE-BUILT, WHERE THE MACHINE HAS NO GO: AII_NATIVE_PREBUILT names the
# folder test/nativeprebuilt built on another machine, with its
# packages.txt (import path, folder, test binary, what is left out) and its
# bin/, and its parts.txt (each part's name, package and run pattern, dealt
# there). Every package with tests is listed first (-test.list), one at a
# time, then the plan's parts run from one queue as above, each its binary
# from its package's own folder with -test.v=test2json, its run and its
# skip patterns. What the suite prints is each listing and part framed
# whole, "NATIVE_PART NAME KIND PACKAGE rc=N bytes=M sha256=HEX", its bytes,
# then "\nNATIVE_PART_END NAME": test/nativeprebuilt convert reads them
# back into `go test -json` events and refuses a frame that is not whole.
# --one FOLDER TIMEOUT RUN runs one part of one package alone, framed as
# "dedicated" (the Windows voice qualification, test/native-run.sh), and
# exits with its status.
set -u
if [ -n "${AII_NATIVE_PREBUILT:-}" ]; then
	root=$(pwd)
	pb=$AII_NATIVE_PREBUILT
	case "$pb" in /*) ;; *) pb=$root/$pb ;; esac
	# frame NAME KIND PACKAGE DIR: a part's bytes and status, whole, or a
	# line that is no frame (the reader refuses the run) and status 2.
	frame() {
		code=$(cat "$4/$1.rc" 2>/dev/null) && bytes=$(wc -c < "$4/$1.out" | tr -d ' ') && sum=$(sha256sum < "$4/$1.out" | cut -c1-64) ||
			{ echo "native-suite: part $1 could not be read"; return 2; }
		printf 'NATIVE_PART %s %s %s rc=%s bytes=%s sha256=%s\n' "$1" "$2" "$3" "$code" "$bytes" "$sum" && cat "$4/$1.out" && printf '\nNATIVE_PART_END %s\n' "$1" ||
			{ echo "native-suite: part $1 could not be written"; return 2; }
		return 0
	}
	# runbin DIR NAME TIMEOUT: one part, its folder, binary, run and skip
	# patterns read from DIR/NAME.*; its exit recorded, not returned.
	runbin() {
		{ rel=$(cat "$1/$2.dir") && exe=$(cat "$1/$2.exe"); } || { echo 2 > "$1/$2.rc"; : > "$1/$2.out"; return 0; }
		set -- "$1" "$2" -test.v=test2json -test.paniconexit0 -test.count=1 -test.timeout "$3"
		if [ -f "$1/$2.run" ]; then set -- "$@" -test.run "$(cat "$1/$2.run")"; fi
		if [ -f "$1/$2.skip" ]; then set -- "$@" -test.skip "$(cat "$1/$2.skip")"; fi
		d=$1 n=$2; shift 2
		(cd "$root/$rel" && "$pb/bin/$exe" "$@") > "$d/$n.out" 2>&1
		echo $? > "$d/$n.rc"
	}
	if [ "${1:-}" = --part ]; then
		runbin "$2" "$4" "$3"
		exit 0
	fi
	plan_rows=$pb/packages.txt
	[ -f "$plan_rows" ] && [ -r "$plan_rows" ] || { echo "native-suite: no plan at $plan_rows: the pre-built suite is not known"; exit 2; }
	out=$(mktemp -d) || { echo "native-suite: no folder for the parts could be made" >&2; exit 2; }
	[ -n "$out" ] && [ -d "$out" ] || { echo "native-suite: no folder for the parts could be made" >&2; exit 2; }
	# put NAME PACKAGE-ROW-FIELDS...: one part's files, or the suite stops.
	put() { # NAME FOLDER EXE [RUN]
		{ printf '%s\n' "$2" > "$out/$1.dir" && printf '%s\n' "$3" > "$out/$1.exe" && { [ $# -lt 4 ] || printf '%s\n' "$4" > "$out/$1.run"; } &&
			{ [ "$skip" = - ] || printf '%s\n' "$skip" > "$out/$1.skip"; }; } || { echo "native-suite: part $1 could not be made" >&2; rm -rf "$out"; exit 2; }
	}
	if [ "${1:-}" = --one ]; then
		want=$2 timeout=$3
		row=$(awk -F'\t' -v w="$want" '$2 == w' "$plan_rows")
		[ "$(printf '%s\n' "$row" | grep -c .)" = 1 ] || { echo "native-suite: $want is not one package of the plan"; rm -rf "$out"; exit 2; }
		pkg=$(printf '%s' "$row" | cut -f1) exe=$(printf '%s' "$row" | cut -f3) skip=-
		[ "$exe" != - ] || { echo "native-suite: $want has no test binary"; rm -rf "$out"; exit 2; }
		put dedicated "$want" "$exe" "$4"
		runbin "$out" dedicated "$timeout"
		frame dedicated run "$pkg" "$out"; fr=$?
		code=$(cat "$out/dedicated.rc" 2>/dev/null) || code=2
		rm -rf "$out"
		[ "$fr" = 0 ] || exit 2
		exit "$code"
	fi
	timeout=${1:?the timeout for each part, e.g. 90m}
	jobs=${AII_NATIVE_JOBS:-$(nproc 2>/dev/null || echo 4)}
	case "$jobs" in ''|*[!0-9]*|0) echo "AII_NATIVE_JOBS must be a positive whole number, not '$jobs'" >&2; rm -rf "$out"; exit 2 ;; esac
	parts_rows=$pb/parts.txt
	[ -f "$parts_rows" ] && [ -r "$parts_rows" ] || { echo "native-suite: no parts at $parts_rows: the pre-built suite is not known"; rm -rf "$out"; exit 2; }
	queue=$out/queue lists=""
	: > "$queue" || { echo "native-suite: the queue could not be started" >&2; rm -rf "$out"; exit 2; }
	n=0 rc=0
	tab=$(printf '\t')
	while IFS=$tab read -r pkg rel exe skip; do
		[ "$exe" != - ] && [ "$skip" != '*' ] || continue
		n=$((n + 1))
		# The listing: every test the binary has, before any part of it runs.
		printf '%s\n' "$rel" > "$out/l$n.dir" && printf '%s\n' "$pkg" > "$out/l$n.pkg" || { echo "native-suite: the listing of $pkg could not be made" >&2; rm -rf "$out"; exit 2; }
		(cd "$root/$rel" && "$pb/bin/$exe" -test.list '^(Test|Fuzz|Example)') > "$out/l$n.out" 2>&1
		echo $? > "$out/l$n.rc"
		lists="$lists l$n"
	done < "$plan_rows"
	# The parts are the plan's, dealt where it was built: each its name, its
	# package's folder, binary and skip pattern, and its run pattern.
	awk -F'\t' -v OFS='\t' 'NR == FNR { row[$1] = $2 OFS $3 OFS $4; next } ($2 in row) { print $1, $2, row[$2], $3; next } { exit 1 }' "$plan_rows" "$parts_rows" > "$out/parts" ||
		{ echo "native-suite: a part of $parts_rows is of no package of the plan" >&2; rm -rf "$out"; exit 2; }
	while IFS=$tab read -r name pkg rel exe skip run; do
		if [ "$run" = - ]; then put "$name" "$rel" "$exe"; else put "$name" "$rel" "$exe" "$run"; fi
		printf '%s\n' "$pkg" > "$out/$name.pkg" && printf '%s\n' "$name" >> "$queue" || { echo "native-suite: part $name could not be made" >&2; rm -rf "$out"; exit 2; }
	done < "$out/parts"
	[ -n "$lists" ] || { echo "native-suite: the plan runs no package"; rm -rf "$out"; exit 2; }
	xargs -P "$jobs" -n 1 sh "$0" --part "$out" "$timeout" < "$queue"
	dispatched=$?
	for name in $lists; do
		frame "$name" list "$(cat "$out/$name.pkg")" "$out" || rc=2
		[ "$(cat "$out/$name.rc" 2>/dev/null)" = 0 ] || rc=2
	done
	while read -r name; do
		frame "$name" run "$(cat "$out/$name.pkg")" "$out" || rc=2
		code=$(cat "$out/$name.rc" 2>/dev/null) || code=2
		if [ "$code" != 0 ] && [ "$rc" = 0 ]; then rc=$code; fi
	done < "$queue"
	if [ "$dispatched" != 0 ]; then
		echo "native-suite: the queue's dispatch ended $dispatched: not every part is known to have run"
		rc=2
	fi
	rm -rf "$out"
	exit "$rc"
fi
if [ "${1:-}" = --part ]; then
	# --part DIR TIMEOUT NAME: one part of the queue, its package in
	# DIR/NAME.pkg and its -run pattern, if any, in DIR/NAME.run. Its exit is
	# recorded, not returned, so xargs runs every part.
	dir=$2 timeout=$3 name=$4
	# A part whose package or pattern cannot be read runs nothing and says 2.
	pkg=$(cat "$dir/$name.pkg") || { echo 2 > "$dir/$name.rc"; exit 0; }
	if [ -f "$dir/$name.run" ]; then
		run=$(cat "$dir/$name.run") || { echo 2 > "$dir/$name.rc"; exit 0; }
		go test -count=1 -timeout "$timeout" -json -run "$run" "$pkg" > "$dir/$name.json" 2>&1
	else
		go test -count=1 -timeout "$timeout" -json "$pkg" > "$dir/$name.json" 2>&1
	fi
	echo $? > "$dir/$name.rc"
	exit 0
fi
timeout=${1:?the timeout for each part, e.g. 90m}
shards=${AII_NATIVE_SHARDS:-4}
case "$shards" in ''|*[!0-9]*|0) echo "AII_NATIVE_SHARDS must be a positive whole number, not '$shards'" >&2; exit 2 ;; esac
jobs=${AII_NATIVE_JOBS:-$(nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 4)}
case "$jobs" in ''|*[!0-9]*|0) echo "AII_NATIVE_JOBS must be a positive whole number, not '$jobs'" >&2; exit 2 ;; esac
heavy=${AII_NATIVE_HEAVY:-./internal/app ./internal/dashboard ./internal/identity ./internal/store ./internal/pluginhost ./internal/updates ./internal/witness ./internal/plugincatalog ./internal/memory ./internal/tools ./test}
# The parts' folder is made, and is a folder, before anything is written:
# with no folder, every name below would be a name at /.
out=$(mktemp -d) || { echo "native-suite: no folder for the parts could be made" >&2; exit 2; }
[ -n "$out" ] && [ -d "$out" ] || { echo "native-suite: no folder for the parts could be made" >&2; exit 2; }
queue=$out/queue
: > "$queue" || { echo "native-suite: the queue could not be started" >&2; exit 2; }
add() { # NAME PKG [RUN]: one part at the end of the queue, and of the plan this shell holds, or the suite stops
	{ printf '%s\n' "$2" > "$out/$1.pkg" && { [ $# -lt 3 ] || printf '%s\n' "$3" > "$out/$1.run"; } && printf '%s\n' "$1" >> "$queue"; } ||
		{ echo "native-suite: part $1 could not be queued" >&2; exit 2; }
	plan="$plan $1"
}
plan=""
skip=""
n=0
for pkg in $heavy; do
	path=$(go list "$pkg") || { echo "native-suite: $pkg is not a package here" >&2; exit 2; }
	skip="$skip $path"
	n=$((n + 1))
	# The listing's own exit is kept: a listing that failed part way may
	# still have printed names, and dealing out only those would leave the
	# rest of the package unrun with nothing to say so.
	go test -list '^(Test|Fuzz|Example)' "$pkg" > "$out/list.out" 2> "$out/list.err"
	listed=$?
	# So is the exit of the grep that reads it: 1 is a listing of no test, and
	# 2, a read that failed, may have given part of the names.
	names=$(grep -E '^(Test|Fuzz|Example)' "$out/list.out")
	grepped=$?
	if [ "$listed" != 0 ] || [ "$grepped" != 0 ] || [ -z "$names" ]; then
		# A listing that failed, or listed nothing (a build failure says why
		# in its own run): the package runs whole, and its failure is its own.
		add "h$n-whole" "$pkg"
		continue
	fi
	# Each step of the dealing keeps its exit: a part that could not be made
	# would leave its tests unrun, so the suite stops instead.
	printf '%s\n' "$names" > "$out/names" || { echo "native-suite: the tests of $pkg could not be dealt into parts" >&2; exit 2; }
	i=0
	while [ "$i" -lt "$shards" ]; do
		awk -v n="$shards" -v k="$i" '(NR-1)%n==k' "$out/names" > "$out/dealt" || { echo "native-suite: the tests of $pkg could not be dealt into parts" >&2; exit 2; }
		re=$(paste -sd'|' "$out/dealt") || { echo "native-suite: the tests of $pkg could not be dealt into parts" >&2; exit 2; }
		[ -z "$re" ] || add "h$n-$i" "$pkg" "^($re)\$"
		i=$((i + 1))
	done
done
n=0
# The packages to run are known only from a listing that ended 0: one cut
# short would leave the packages after it unrun, and the suite would pass.
go list ./... > "$out/packages" || { echo "native-suite: go list ./... did not end 0: the packages to run are not known" >&2; exit 2; }
packages=$(cat "$out/packages") || { echo "native-suite: the list of packages could not be read" >&2; exit 2; }
for p in $packages; do
	case " $skip " in *" $p "*) continue ;; esac
	n=$((n + 1))
	add "p$n" "$p"
done
xargs -P "$jobs" -n 1 sh "$0" --part "$out" "$timeout" < "$queue"
dispatched=$?
rc=0
# A part counts only as its output and its status, each read: one that
# cannot be read is no evidence, and the suite does not pass. The
# parts collected are the plan this shell queued, every one of them, not a
# read of the queue after its dispatch (which can come back short and look
# whole); and the queue that was dispatched must read back as that plan.
# A status is one number from 0 to 255.
unread=0
for name in $plan; do
	if ! cat "$out/$name.json"; then
		echo "native-suite: part $name's output could not be read" >&2
		unread=1
	fi
	if ! code=$(cat "$out/$name.rc" 2>/dev/null); then
		echo "native-suite: part $name's status could not be read" >&2
		unread=1
		code=2
	fi
	case "$code" in
	[0-9] | [1-9][0-9] | 1[0-9][0-9] | 2[0-4][0-9] | 25[0-5]) ;;
	*) echo "native-suite: part $name's status is not one number from 0 to 255" >&2; unread=1; code=2 ;;
	esac
	if [ "$code" != 0 ] && [ "$rc" = 0 ]; then
		rc=$code
	fi
done
for name in $plan; do printf '%s\n' "$name"; done > "$out/plan" && cmp -s "$out/plan" "$queue" ||
	{ echo "native-suite: the queue that was dispatched does not read back as the plan: the collection is not known to be whole" >&2; unread=1; }
if [ "$dispatched" != 0 ]; then
	echo "native-suite: the queue's dispatch ended $dispatched: not every part is known to have run" >&2
	rc=2
fi
[ "$unread" = 0 ] || rc=2
rm -rf "$out"
exit "$rc"
