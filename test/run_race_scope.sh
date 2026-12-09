#!/usr/bin/env bash

# Run the uncached race suite without serializing the packages whose
# top-level tests dominate wall time. Each selected package is partitioned by
# top-level test name; subtests remain with their parent. Every partition is
# verified before execution so it cannot silently omit a test. The tests that
# drive a browser leave their scopes for the browser scope, which runs after
# every other scope has ended (see run_browser).

# Bash job control gives each background job its own process group on both
# Linux and macOS. Re-exec also supports callers that invoke this through sh.
if [ -z "${BASH_VERSION:-}" ]; then exec bash "$0" "$@"; fi
# The system's name, read once, with its exit checked, before anything else
# asks it: a read that failed would otherwise pass for "not Linux", and the
# runner would neither make itself a subreaper nor sweep.
os_name=$(uname -s) || { echo "test scope: the system's name could not be read" >&2; exit 1; }
# THE RUNNER OWNS WHAT IT STARTS. On Linux it
# makes itself the child subreaper of everything it starts, before anything
# else: a process of this run that loses its parent (a browser in a process
# group of its own, the child of a nested runner killed outright) is then
# reparented to the nearest runner still alive, not to init, so the sweep finds
# this run's strays by walking down from this runner and opens nothing of any
# process the run did not start. bash cannot set the attribute itself; python3
# sets it and execs this script again, keeping the pid, and the attribute
# survives execve. Without python3, or if prctl refuses, the runner stops here.
if [ "$os_name" = Linux ] && [ "${AII_RACE_SCOPE_SUBREAPER:-}" != "$$" ]; then
    command -v python3 >/dev/null 2>&1 || { echo "test scope: python3 is needed on Linux to make this runner the subreaper of what it starts; not run" >&2; exit 1; }
    AII_RACE_SCOPE_SUBREAPER=$$ exec python3 -I -c '
import ctypes, os, sys
libc = ctypes.CDLL(None, use_errno=True)
if libc.prctl(36, 1, 0, 0, 0) != 0:  # PR_SET_CHILD_SUBREAPER
    sys.exit("test scope: prctl(PR_SET_CHILD_SUBREAPER) refused: %s; not run" % os.strerror(ctypes.get_errno()))
os.execv("/bin/bash", ["bash"] + sys.argv[1:])
' "$0" "$@"
fi
set -eum

LC_ALL=C
export LC_ALL
export GOTOOLCHAIN=local

# THE ACCEPTANCE TAG IS ITS OWN SCOPE'S.
# The reference's./... and the rest scope's inventory would build
# ./test/acceptance as well if the caller's Go flags set its tag, and the
# package would then run twice in one lane. So, once the repository's root
# is known and before any toolchain call (the scopedecide bootstrap below
# included) or anything is made, the runner refuses Go flags that set the
# tag (below repo_root). It reads them as the go command does: GOFLAGS from
# the environment when that is set and not empty, otherwise the last GOFLAGS
# line of the go env file (GOENV, or the file's default place; GOENV=off has
# none). A relative GOENV names a file relative to where the go command
# runs, which is the repository's root for every call this runner makes, so
# it is read there and exported as that absolute path, one file for all of
# them. Each is split as Go splits it
# (quoted.Split: spaces, tabs, line feeds and carriage returns, a field that
# begins with a quote running to the same quote), and only the value of the
# last -tags flag counts, read as Go's tags flag reads it: a value holding a
# space or a single quote is split again the same way, any other is a comma
# list with its empty items dropped. The diagnostic names the source, never
# the flags.
go_split() { # STR: Go's quoted.Split of STR into go_split_out; 1 on an unterminated quote
	go_split_out=()
	local s=$1 ws=$' \t\n\r' q rest field
	while :; do
		s=${s#"${s%%[!$ws]*}"}
		[ -n "$s" ] || return 0
		q=${s:0:1}
		if [ "$q" = "'" ] || [ "$q" = '"' ]; then
			rest=${s:1}
			case $rest in *"$q"*) ;; *) return 1 ;; esac
			go_split_out+=("${rest%%"$q"*}")
			s=${rest#*"$q"}
			continue
		fi
		field=${s%%[$ws]*}
		go_split_out+=("$field")
		s=${s:${#field}}
	done
}
acceptance_tag_set() { # FLAGS: 0 if Go would set the acceptance tag from GOFLAGS=FLAGS, 1 if not, 2 if they do not split
	local f name value tag have=1
	local -a fields tags
	go_split "$1" || return 2
	fields=("${go_split_out[@]+"${go_split_out[@]}"}")
	tags=()
	for f in "${fields[@]+"${fields[@]}"}"; do
		case $f in -*) ;; *) continue ;; esac
		name=${f#-}
		name=${name#-}
		case $name in tags=*) value=${name#tags=} ;; *) continue ;; esac
		have=0
		tags=()
		case $value in
			*" "* | *"'"*)
				go_split "$value" || return 2
				tags=("${go_split_out[@]+"${go_split_out[@]}"}")
				;;
			*)
				# Split the whole value at commas by parameter expansion,
				# which expands no file names and stops at no line break: a
				# tag is its literal bytes, a line feed kept inside one.
				local rest=$value
				while :; do
					tag=${rest%%,*}
					[ -z "$tag" ] || tags+=("$tag")
					[ "$rest" != "${rest#*,}" ] || break
					rest=${rest#*,}
				done
				;;
		esac
	done
	[ "$have" = 0 ] || return 1
	for tag in "${tags[@]+"${tags[@]}"}"; do [ "$tag" != acceptance ] || return 0; done
	return 1
}
go_env_flags() { # FILE: the value of the go env file's last GOFLAGS line, as Go takes it; empty if none, or if that line is empty
	# The last line is chosen inside sed, before any command substitution
	# could strip a final empty value away.
	sed -n '/^GOFLAGS=/h; ${x;s/^GOFLAGS=//p;}' "$1"
}
acceptance_tag_refuse() { # SOURCE FLAGS
	local rc=0
	acceptance_tag_set "$2" || rc=$?
	case $rc in
		0) echo "test scope: GOFLAGS in $1 sets the acceptance tag; that tag is the acceptance scope's own, and ./... and the rest scope would run its package again" >&2; exit 1 ;;
		2) echo "test scope: GOFLAGS in $1 has an unterminated quote, so the build tags it sets cannot be read" >&2; exit 1 ;;
	esac
}

# Each read below that decides is an assignment of its own, so a read that
# fails ends the run here (set -e), never a test of an empty answer.
#
# A REF is one word, PATH@SHA256, that a scopedecide call printed for a list
# it wrote (the opener page, section 9.2). The runner holds it in a variable,
# captured by an assignment whose exit is read, and hands it unchanged as an
# argument to the program that reads the list; it never splits, tests or
# compares it, not even for being empty: the reader refuses an empty or
# malformed ref. A call that prints no other answer prints its ref on
# standard output (discover, seal, produced, plan, elsewhere, answered). A
# call whose standard output is its answers (shards, job) writes its one ref
# on descriptor 3:
#   { ref=$(scopedecide CALL... 3>&1 1>&4); } 4>&1
# --answered FILE SHA256, before the scope: the record of this gate's
# unprivileged stage and the digest of the bytes test/gatetmp scope judged
# complete. A release-critical test that skipped as
# root is answered only by that stage's PASS of the same package and test in
# it (test/skipreport). They are arguments, passed on unchanged to each
# child scope, never inherited from an environment; scopedecide answered
# takes the record only whole, held to that digest, ending with its stage's
# closing line, in a folder at or above this run's TMPDIR, and prints its
# ref, which the skip report reads. Whether a record was given is decided
# by the argument, never by a test of what a program printed.
answered_given=
answered_arg=
answered_sha=
if [ "${1:-}" = --answered ]; then
	[ "$#" -ge 4 ] || { echo "test scope: --answered takes a record, its digest and a scope" >&2; exit 2; }
	answered_given=1
	answered_arg=$2
	answered_sha=$3
	shift 3
fi
# Where this runner is, only to find test/scopedecide; scopedecide host then
# answers the system, the runner's folder and the repository for the run.
script_parent=$(dirname -- "$0")
script_dir=$(CDPATH= cd -- "$script_parent" && pwd)
repo_root=$(CDPATH= cd -- "$script_dir/.." && pwd)
# The acceptance tag in the caller's Go flags (the functions above).
case ${GOENV:-} in
	off) at_env= ;;
	'')
		case $(uname -s) in
			Darwin) at_env="${HOME:-}/Library/Application Support/go/env" ;;
			*) at_env="${XDG_CONFIG_HOME:-${HOME:-}/.config}/go/env" ;;
		esac
		;;
	/*) at_env=$GOENV ;;
	*)
		at_env=$repo_root/$GOENV
		GOENV=$at_env
		export GOENV
		;;
esac
if [ -n "${GOFLAGS:-}" ]; then
	acceptance_tag_refuse "the environment" "$GOFLAGS"
elif [ -n "$at_env" ] && [ -f "$at_env" ]; then
	at_flags=$(go_env_flags "$at_env") || { echo "test scope: the go env file $at_env cannot be read" >&2; exit 1; }
	acceptance_tag_refuse "the go env file $at_env" "$at_flags"
fi

# THE RUNNER'S DECISIONS ARE test/scopedecide's: what it makes, what it reads back, and what it may
# remove. AII_SCOPEDECIDE names a built copy (the gate's, this suite's
# fixtures', and a parent runner's own for its child scopes); otherwise this
# runner asks go run of./test/scopedecide until its folder is made, and
# then builds the program once into that folder, so every later call is the
# same bytes and keeps its own exit (go run makes every failure 1, and alive
# answers 3).
if [ -n "${AII_SCOPEDECIDE:-}" ]; then
	sd=$AII_SCOPEDECIDE
	scopedecide() { "$sd" "$@"; }
else
	sd=
	sd_go=${AII_GO:-}
	# The rule of scopedecide toolchain, before any compiler
	# runs: nothing at the preferred name, and the go on PATH is used; a
	# preferred go that is there and is not an executable file, or whose name
	# cannot be read (a folder above it that is not a searchable folder), is
	# refused. test cannot tell "no such name" from "cannot be read", so the
	# nearest name above that is there decides: a searchable folder means
	# nothing is at the name. A preferred go that is there is resolved ONCE,
	# its links followed, before the first compiler call, and every later
	# call (each go run, and the go build) uses that one file, as the Go
	# resolver answers with the target; a name that does not
	# resolve to an executable file is refused.
	sd_preferred=/opt/go-current/bin/go
	if [ -z "$sd_go" ]; then
		if [ -e "$sd_preferred" ] || [ -L "$sd_preferred" ]; then
			sd_resolved=$(readlink -f -- "$sd_preferred") && [ -n "$sd_resolved" ] && [ -f "$sd_resolved" ] && [ -x "$sd_resolved" ] || {
				echo "test scope: the host's Go toolchain $sd_preferred is there and does not resolve to an executable file" >&2
				exit 1
			}
			sd_go=$sd_resolved
		else
			sd_up=$sd_preferred
			while :; do
				sd_parent=$(dirname -- "$sd_up")
				if [ -e "$sd_parent" ] || [ -L "$sd_parent" ]; then
					[ -d "$sd_parent" ] && [ -x "$sd_parent" ] || { echo "test scope: the host's Go toolchain $sd_preferred cannot be read: $sd_parent is not a searchable folder" >&2; exit 1; }
					break
				fi
				[ "$sd_parent" != "$sd_up" ] || break
				sd_up=$sd_parent
			done
			sd_go=$(command -v go) || { echo "test scope: Go toolchain not found: nothing at $sd_preferred, and no go on PATH" >&2; exit 1; }
		fi
	fi
	scopedecide() { (cd "$repo_root" && "$sd_go" run ./test/scopedecide "$@"); }
fi
# GOOS, the runner's folder, the repository's root and, on Linux with
# XDG_RUNTIME_DIR unset, the caller's runtime folder (scopedecide host).
# It is asked of the runner's resolved path, never of $0: the go run above
# works from the repository's root, where a relative $0 names another file.
sd_host=$(scopedecide host "$script_dir/${0##*/}") || exit 1
host_goos=${sd_host%%	*}
sd_host=${sd_host#*	}
script_dir=${sd_host%%	*}
sd_host=${sd_host#*	}
repo_root=${sd_host%%	*}
host_runtime=${sd_host#*	}
case "$host_goos:$os_name" in
	linux:Linux | darwin:Darwin) ;;
	*) echo "test scope: the system's name ($os_name) is not the one test/scopedecide was built for ($host_goos)" >&2; exit 1 ;;
esac
answered=
if [ -n "$answered_given" ]; then
	answered=$(scopedecide answered "$answered_arg" "$answered_sha" "${TMPDIR:-/tmp}") || exit 1
fi
# Parent gates may spend minutes on other stages. Recheck immediately
# before this child allocates the browser run directory.
case "${1:-all}:$os_name" in
    browser:Linux|browser:Darwin)
        if [ "$os_name" = Linux ]; then
            [ -n "${XDG_RUNTIME_DIR:-}" ] || XDG_RUNTIME_DIR=$host_runtime
            export XDG_RUNTIME_DIR
        fi
        python3 -I -B "$script_dir/gate_space.py" browser "${TMPDIR:-/tmp}" || exit 1
        ;;
esac
scope=${1:-all}
retain_root=${AII_TEST_RETAIN_DIR:-}
case "$retain_root" in
	'' | /*) ;;
	*) retain_root="$PWD/$retain_root" ;;
esac

# THE RUNNER'S OWN FILES ARE THE OWNER'S ALONE: it works
# under umask 077, so its logs, plans, lists and retained diagnostics are
# 0600 even though run_dir is 711 for the jobs' scratch folders below it;
# each job runs under the caller's own umask (start_job).
job_umask=$(umask)
umask 077
# run_dir: made below TMPDIR, 0711, with its marker and tmp (0711), and its
# identity read from the folder made (scopedecide mkrun). The clean-up
# removes run_dir only while that name is still this folder. The
# fixed-form identity comes first, then the path, so a TMPDIR whose name
# holds a tab is read whole.
sd_made=$(scopedecide mkrun "${TMPDIR:-/tmp}") || exit 1
run_dir_id=${sd_made%%	*}
run_dir=${sd_made#*	}
if [ -z "$sd" ]; then
	sd="$run_dir/.scopedecide"
	if ! (cd "$repo_root" && "$sd_go" build -o "$sd" ./test/scopedecide); then
		echo "test scope: test/scopedecide could not be built" >&2
		scopedecide cleanup -early "$run_dir" "$run_dir_id"
		exit 1
	fi
	scopedecide() { "$sd" "$@"; }
fi
# THE GENESIS FOLDERS EARLIER RUNS LEFT. A run killed outright runs no trap, so its run_dir, and
# the genesis cache in it, stays below TMPDIR. Before anything starts, this
# run removes the genesis folder of each earlier run folder of its account
# in its own TMPDIR that scopedecide clear-left shows ended (made in another
# boot of this machine, on this local filesystem), says how many, and names
# each other one it finds with a genesis folder. It is given this run's
# folder and the identity mkrun read, and judges nothing unless that folder
# is there in the TMPDIR it opens. It reads no folder outside TMPDIR. A
# refusal, or a removal that failed, fails the run here: a cache it names is
# still on disk.
if ! scopedecide clear-left "${TMPDIR:-/tmp}" "$run_dir" "$run_dir_id" >&2; then
	scopedecide cleanup -early "$run_dir" "$run_dir_id" || true
	exit 1
fi
active_pids=
# The skip report this run builds or is handed, chosen here and nowhere
# else: a value the caller's environment carried is not this run's.
rs_bin=
reference_log=
# EACH JOB HAS A SCRATCH FOLDER OF ITS OWN, run_dir/tmp/job.N,
# mode 711 as the reference's run_dir/tmp is, and runs with TMPDIR set to it;
# the reference, one job, keeps run_dir/tmp itself. A test that leaves
# something behind therefore names its job, and a folder a test may have
# handed to another account stays below a scratch folder that root removes
# only with rmdir (cleanup).
job_seq=0
job_tmpdir_fixed=

# OWNERSHIP IS DESCENT. `all` runs this script once per scope beneath itself,
# and a self-test runs it beneath a gate; every runner is a subreaper (above),
# so a runner's descendants are all it started, at any depth, including those
# of a nested runner killed outright before its own trap could sweep, and
# nothing else: a healthy sibling's children and a concurrent run's are not
# its descendants. The runner checks here, on itself, that the attribute took:
# an orphan of its own must come to it.
# scopedecide subreaper-measured makes an orphan below itself and reads the
# orphan's parent, which must be this runner ($$); it prints the parent seen.
if ! sm_parent=$(scopedecide subreaper-measured "$$"); then
	echo "test scope: no subreaper: an orphan of this runner went to ${sm_parent:-nothing}, not to $$; strays would go to init; not run" >&2
	# Nothing has started yet: run_dir holds only what this runner made. It
	# goes only while its name is still that folder.
	scopedecide cleanup -early "$run_dir" "$run_dir_id" || true
	exit 1
fi

# How long an interrupted run lets its jobs leave on their own before it
# kills them, in seconds.
grace_seconds=${AII_RACE_SCOPE_GRACE:-2}
case "$grace_seconds" in '' | *[!0-9]*) grace_seconds=2 ;; esac
# Accepted digits are decimal seconds, including zero-padded values.
# Bash otherwise interprets a leading zero as an octal base.
grace_seconds=$((10#$grace_seconds))

# A page test starts each browser in a process group of its own, so that
# it can stop the whole tree — which also puts that tree out of reach of
# the group kill below. A shard that is killed rather than finishing (a
# package timeout, an interrupt) therefore left its browsers running for
# ever, their working directory long deleted: forty-seven of them, days
# old, were found on one build host. When this runs every shard has
# ended, so any process this runner started that is still running is a
# stray by definition. Linux only; elsewhere there is no /proc to ask,
# and on macOS the sweep does nothing (it returns at once).
# scopedecide alive PID: 0 observed running, 1 observed gone, 3 the
# observation failed. The grace loop waits on 0 and on 3 alike, so a
# read that fails never ends it early, and says so on its last tick.

# The sweep itself, in python3 because bash can neither open a pidfd nor
# poll one. It is kept in this file, not beside it, so every copy of this
# runner (the gate's fixtures stage it alone) carries the sweep it runs.
race_scope_sweep_py() {
	cat << 'PYSWEEP'
import os, select, signal, sys, time
# ROOT SECONDS: end every process ROOT started that is still running.
# ROOT is a child subreaper, so its descendants are what it started. The walk goes down from ROOT alone,
# reading /proc/<pid>/task, /proc/<pid>/task/<tid>/children and /proc/<pid>/stat; never environ or cmdline.
# IDENTITY IS (pid, start time): a parent's list is read only while its stat still shows the start time it
# was found with, read again after the list; a pid in it is owned only if its own stat names that parent;
# an owned process is signalled only through a pidfd, after its stat again shows its start time and either
# ROOT or its found parent, still the same process, as its parent. One deadline bounds the
# walks, the signals and the waits; it is checked before every read and before success.
# A READ THAT FAILS IS NOT A DEPARTURE: a process or a thread is gone only when its /proc entry
# is positively absent (ENOENT, ESRCH); any other failure, or a children file missing while its thread is
# there, leaves the walk incomplete, and an incomplete walk never succeeds. A parent still there whose task
# folder cannot be listed is a walk incomplete too, and a thread is gone only when its own lstat says ENOENT
# or ESRCH. Each read is checked against the deadline directly before it opens anything, a
# signal directly before it is sent, and a seam that fires says so on standard error.
# Seams, for test/race_scope_sweep_test.go alone; each can only refuse more or end less:
#   AII_RACE_SCOPE_SWEEP_EXTRA_CHILDREN "owner:pid,..."  numbers added to an owner's list (named, not owned)
#   AII_RACE_SCOPE_SWEEP_FAIL_READ pid    that pid's list is unreadable
#   AII_RACE_SCOPE_SWEEP_NO_SIGNAL 1      no signal is sent
#   AII_RACE_SCOPE_SWEEP_SHIFT pid        that pid's start time reads differently at every read (a replacement)
#   AII_RACE_SCOPE_SWEEP_SLOW_READ ms     each list read waits ms first
#   AII_RACE_SCOPE_SWEEP_SLOW_STAT ms     each stat read waits ms first
#   AII_RACE_SCOPE_SWEEP_STAT_FAIL pid:n  that pid's stat fails with EIO after its first n reads
#   AII_RACE_SCOPE_SWEEP_CHILDREN_ENOENT pid  that pid's children files read as missing, its threads still there
#   AII_RACE_SCOPE_SWEEP_COUNT 1          at the end, say how many opens were started after the deadline
root, seconds = int(sys.argv[1]), float(sys.argv[2])
deadline = time.monotonic() + seconds
me = os.getpid()
env = os.getenv
extra = {}
for item in filter(None, env('AII_RACE_SCOPE_SWEEP_EXTRA_CHILDREN', '').split(',')):
    o, p = item.split(':')
    extra.setdefault(int(o), []).append(int(p))
fail_read = int(env('AII_RACE_SCOPE_SWEEP_FAIL_READ') or 0)
no_signal = env('AII_RACE_SCOPE_SWEEP_NO_SIGNAL') == '1'
shift = int(env('AII_RACE_SCOPE_SWEEP_SHIFT') or 0)
slow = float(env('AII_RACE_SCOPE_SWEEP_SLOW_READ') or 0) / 1000
slow_stat = float(env('AII_RACE_SCOPE_SWEEP_SLOW_STAT') or 0) / 1000
stat_fail = tuple(int(x) for x in (env('AII_RACE_SCOPE_SWEEP_STAT_FAIL') or '0:0').split(':'))
children_enoent = int(env('AII_RACE_SCOPE_SWEEP_CHILDREN_ENOENT') or 0)
count = env('AII_RACE_SCOPE_SWEEP_COUNT') == '1'
shifts = [0]
reads = {'stat': 0, 'late': 0}


def say(m):
    print('race_scope_sweep: ' + m, file=sys.stderr)


def left():
    return deadline - time.monotonic()


class Incomplete(Exception):
    pass


def late():
    if left() <= 0:
        raise Incomplete('the deadline passed')


def opened(path, mode='r'):
    """open(path), directly after the deadline check; counts an open that starts after the deadline."""
    late()
    if left() <= 0:
        reads['late'] += 1
    return open(path, mode)


def stat(pid):
    """(state, ppid, start) of pid; FileNotFoundError/ProcessLookupError if it has gone, another OSError if it
    cannot be read, Incomplete past the deadline."""
    if slow_stat:
        time.sleep(slow_stat)
    if pid == stat_fail[0]:
        reads['stat'] += 1
        if reads['stat'] > stat_fail[1]:
            say('planted: the stat of %d fails (EIO)' % pid)
            raise OSError(5, 'planted read failure')
    with opened('/proc/%d/stat' % pid, 'rb') as f:
        raw = f.read().decode('ascii', 'replace')
    rest = raw[raw.rindex(')') + 2:].split()
    start = int(rest[19])
    if pid == shift:
        shifts[0] += 1
        start += shifts[0]
        say('planted: the start time of %d reads +%d' % (pid, shifts[0]))
    return rest[0], int(rest[1]), start


GONE = (FileNotFoundError, ProcessLookupError)


def same(pid, start):
    """True if pid is still the running process that had start time start; False if it has positively gone
    or its number is another process's now; Incomplete if that could not be read."""
    try:
        state, _, now = stat(pid)
    except GONE:
        return False
    except OSError as e:
        raise Incomplete('the stat of %d could not be read: %s' % (pid, e))
    return now == start and state != 'Z'


def children(pid):
    """The numbers in pid's children lists, or None if it has gone; Incomplete on any other failure."""
    if slow:
        time.sleep(slow)
    if pid == fail_read:
        say('planted: the children of %d are unreadable' % pid)
        raise Incomplete('the children of %d could not be read: planted' % pid)
    late()
    try:
        tasks = os.listdir('/proc/%d/task' % pid)
    except FileNotFoundError:
        return None
    except OSError as e:
        raise Incomplete('the tasks of %d could not be listed: %s' % (pid, e))
    out = []
    for tid in tasks:
        try:
            if pid == children_enoent:
                say('planted: the children file of %d/%s reads as missing' % (pid, tid))
                raise FileNotFoundError(2, 'planted: no children file')
            with opened('/proc/%d/task/%s/children' % (pid, tid)) as f:
                out += [int(x) for x in f.read().split()]
        except FileNotFoundError:
            # gone only if the thread itself is positively gone; a thread there, or one that cannot be told,
            # with no list is a list not read
            late()
            try:
                os.lstat('/proc/%d/task/%s' % (pid, tid))
            except GONE:
                continue
            except OSError as e:
                raise Incomplete('the thread %d/%s cannot be told present or gone: %s' % (pid, tid, e))
            raise Incomplete('the children of %d/%s are not readable, though the thread is there' % (pid, tid))
        except OSError as e:
            raise Incomplete('the children of %d/%s could not be read: %s' % (pid, tid, e))
    return out + extra.get(pid, [])


def walk(root_start):
    """({pid: (start, parent, parent_start)}, complete); complete is False on any unread list or the deadline."""
    owned, queue, complete = {}, [(root, root_start)], True
    while queue:
        if left() <= 0:
            return owned, False
        parent, pstart = queue.pop()
        try:
            if not same(parent, pstart):
                continue  # it has gone, or its number is another process's now: its list is not this run's
            kids = children(parent)
            if not same(parent, pstart):
                continue  # replaced while its list was read: the list is not trusted
            if kids is None:
                # its task folder could not be listed, though it is the same process still: not an empty list
                raise Incomplete('the tasks of %d could not be listed, though it is there' % parent)
        except Incomplete as e:
            say(str(e))
            complete = False
            continue
        for kid in kids or []:
            if kid in (me, root) or kid in owned:
                continue
            try:
                state, ppid, start = stat(kid)
            except GONE:
                continue
            except Incomplete as e:
                say(str(e))
                return owned, False
            except OSError as e:
                say('the stat of %d could not be read: %s' % (kid, e))
                complete = False
                continue
            if ppid != parent or state == 'Z':
                continue
            owned[kid] = (start, parent, pstart)
            queue.append((kid, start))
    return owned, complete


def main():
    rc = run()
    if count:
        say('reads started after the deadline: %d' % reads['late'])
    return rc


def run():
    try:
        root_start = stat(root)[2]
    except (OSError, Incomplete) as e:
        say('the runner %d cannot be read: %s' % (root, e))
        return 1
    while True:
        owned, complete = walk(root_start)
        if left() <= 0:
            say('the deadline passed with %s left%s' % (sorted(owned) or 'nothing', '' if complete else ' and the walk incomplete'))
            return 1
        if complete and not owned:
            return 0
        fds = {}
        for pid, (start, parent, pstart) in owned.items():
            if left() <= 0:
                break
            try:
                fd = os.pidfd_open(pid)
            except ProcessLookupError:
                continue
            try:
                state, ppid, again = stat(pid)
                ours = ppid == root or (ppid == parent and same(parent, pstart))
            except (OSError, Incomplete):
                os.close(fd)
                continue
            if again != start or state == 'Z' or not ours:
                os.close(fd)
                continue
            if left() <= 0:
                os.close(fd)
                break
            if no_signal:
                say('planted: no signal is sent to %d' % pid)
            else:
                try:
                    signal.pidfd_send_signal(fd, signal.SIGKILL)
                except ProcessLookupError:
                    os.close(fd)
                    continue
            fds[fd] = pid
        poller = select.poll()
        for fd in fds:
            poller.register(fd, select.POLLIN)
        while fds and left() > 0:
            for fd, _ in poller.poll(max(1, int(left() * 1000))):
                poller.unregister(fd)
                os.close(fd)
                del fds[fd]
        for fd in fds:
            os.close(fd)
        if fds:
            say('the deadline passed waiting for %s to end' % sorted(fds.values()))
            return 1
        if not fds and left() > 0:
            time.sleep(min(0.05, left()))  # nothing it may end this round: look again shortly


sys.exit(main())
PYSWEEP
}

sweep_strays() {
	# The runner's own descendants alone, found by walking down from it and
	# ended through a pidfd each (race_scope_sweep_py): no process's
	# environment or arguments are opened. One deadline covers the walks, the
	# signals and the waits; a walk that could not read every list, a process
	# that has not gone, or the deadline itself fails the cleanup.
	# The program is read with its exit checked and must end with its own
	# last line: an empty or cut program would exit 0 and pass for a sweep.
	# scopedecide sweep-ready: on Linux /proc must be there (1 if not), and
	# elsewhere without it there is nothing to sweep (3); the program read
	# must be whole.
	ss_program=$(race_scope_sweep_py) || { echo "test scope: the sweep could not be read" >&2; return 1; }
	ss_ready=0
	printf '%s\n' "$ss_program" | scopedecide sweep-ready || ss_ready=$?
	case $ss_ready in
		0) ;;
		3) return 0 ;;
		*) return 1 ;;
	esac
	python3 -I -B -c "$ss_program" "$$" "${AII_RACE_SCOPE_SWEEP_SECONDS:-5}"
}

# Each invocation publishes its own status and files (scopedecide retain).
# Children of a parallel scope share the root, not the capture directory.
retain_diagnostics() {
	scopedecide retain "$run_dir" "$retain_root" "$scope" "$1"
}

cleanup() {
	rc=$?
	trap - EXIT HUP INT TERM
	for pid in $active_pids; do
		kill -TERM "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
	done
	# A BOUNDED GRACE, THEN KILL, AND ONLY THEN THE REAP. The reap used to
	# come straight after the TERM, with no bound: one job that ignored it
	# held this runner in `wait` for ever, and nothing after that line —
	# the sweep included — was ever reached. A job that has exited is a
	# zombie until it is reaped and still answers kill -0, so what is
	# asked here is whether it is still RUNNING.
	cl_ticks=0
	cl_unobserved=
	while [ "$cl_ticks" -lt $((grace_seconds * 5)) ]; do
		cl_alive=
		cl_unobserved=
		for pid in $active_pids; do
			cl_rc=0
			scopedecide alive "$pid" || cl_rc=$?
			case $cl_rc in
				0) cl_alive=1 ;;
				1) ;;
				*) cl_alive=1; cl_unobserved="$cl_unobserved $pid" ;;
			esac
		done
		[ -n "$cl_alive" ] || break
		sleep 0.2
		cl_ticks=$((cl_ticks + 1))
	done
	[ -z "$cl_unobserved" ] || echo "test scope: the grace ended with jobs whose state could not be observed:$cl_unobserved" >&2
	for pid in $active_pids; do
		kill -KILL "-$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null || true
	done
	for pid in $active_pids; do
		wait "$pid" 2>/dev/null || true
	done
	# Do not delete owned temporary files while a marked process is still
	# using them. Preserve the directory and report failure if observation
	# could not establish exit. Detached observation is Linux-only.
	cleanup_complete=1
	sweep_strays || { rc=1; cleanup_complete=0; }
	if [ -n "$reference_log" ]; then cat "$reference_log" || rc=1; fi
	# RETAINED DIAGNOSTICS: when
	# AII_TEST_RETAIN_DIR names a directory, the runner's own files (its
	# discovery lists, shard plans and shard logs) are copied into a fresh
	# directory under that root before
	# the run directory goes, whatever ended the run, so a run cut short
	# still shows how far each shard got. Only the runner's files: the
	# reference lane's tmp/, where tests keep theirs, is left out. A copy
	# that fails fails the run.
	# The scope's result as it stands before retention (after the process
	# cleanup above) is written first, apart from what retention makes of
	# rc; the list is made, and checked, before any copy; a run directory
	# whose copy did not complete is kept, not deleted; and only a capture
	# that completed writes.retained-complete, its last act, so a capture
	# cut short leaves no such mark.
	retained=1
	if [ -n "$retain_root" ] && [ -d "$run_dir" ] && ! retain_diagnostics "$rc"; then
		retained=0
		echo "test scope: diagnostics not fully retained in $retain_root; $run_dir is kept" >&2
		rc=1
	fi
	# AFTER A HAND-OVER ROOT REMOVES NOTHING RECURSIVELY AT A HANDED FOLDER OR
	# ABOVE IT. A test below may
	# have handed a folder to another account, and nothing here can tell. So
	# run_dir goes only after a run that succeeded, its sweep complete and its
	# retention whole, and only once each job's scratch folder, and then
	# run_dir/tmp, has gone by rmdir; otherwise run_dir is kept, named, and
	# the run fails. scopedecide cleanup decides, in the page's order: run_dir's
	# identity, its marker, the scratch folders and tmp, the runner's own
	# files, and last its name by rmdir alone.
	scopedecide cleanup "$run_dir" "$run_dir_id" "$rc" "$cleanup_complete" "$retained" || { [ "$rc" != 0 ] || rc=1; }
	exit "$rc"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

fail() {
	echo "test scope: $*" >&2
	exit 1
}

# IN THE REPOSITORY THIS RUNNER SERVES, ITS LISTS MUST BE THERE. A copy of the
# runner in a fixture may have no release_critical.txt and no browserscope
# beside it, and says so; in the repository whose go.mod names this module, a
# list that is missing fails the run, so a lost list never passes as one that
# asked for nothing. A go.mod that cannot be read fails the run too.
# scopedecide need answers 0 (there), 3 (missing in a fixture) or 1 (missing
# here, with the reason, or go.mod unreadable).
needs() {
	nd_rc=0
	scopedecide need "$repo_root" "$@" || nd_rc=$?
	case $nd_rc in
		0 | 3) return "$nd_rc" ;;
		*) exit 1 ;;
	esac
}

validate_shard_count() {
	case "$1" in
		'' | 0 | *[!0-9]*) return 1 ;;
		*) return 0 ;;
	esac
}

# THE PLAN, ITS EXECUTION, ITS WEIGHTS AND ITS ENGINES are test/scopedecide's
# : plan deals a sealed list into shards, each
# test once, longest first by the weights file, and writes each shard's
# sealed list and its -run expression; execution holds a shard's log to its
# sealed list, each test once; weights reads a passing run's own logs;
# engines counts the browser engines' passing subtests in a sealed list of
# logs. Each reads its inputs whole and refuses a list cut short or of
# another run.

# The self-test is scopedecide self-test: the same calls asked of fixtures of
# its own, sealed for this run in run_dir, each negative case asserting its
# exact refusal.
if [ "$scope" = "self-test" ]; then
	scopedecide self-test "$run_dir" "$run_dir_id" || exit 1
	exit 0
fi
if [ "$scope" = "weights" ]; then
	shift
	scopedecide weights "$@" || fail "no weights were made"
	exit 0
fi

# SHARDS PER PACKAGE. AII_TEST_SHARDS, when set, is every package's count
# (CI sets 4: one scope per small runner). Unset, each package gets what
# its serial time and its slowest test call for on this host: measured
# 2026-09-29 on the 32-core build host, -race, before and after fresh
# stores stopped paying for their schema (store.NewForTest): app 1846s
# serial over 1312 tests, dashboard 534s / 473, store 595s with one
# 67s test, pluginhost 408s with a 47s tail, identity 164s. About two
# minutes a shard is where more shards stop paying: every shard is one more
# process on the same processors at the scope's peak, and one more run of
# the package's TestMain.
# Measured again on the gate of 2026-10-11 00:35Z (scope 600 s, a guest
# busy beside it): updates' two shards took 443 and 342 s, so it has four;
# witness (348 s) and plugincatalog (260 s) ran whole inside rest, where
# only memory (319 s) came near them, so each is partitioned in two.
# And on 2026-10-11 14:15Z (a quiet host, temp files on the disk where a
# landing's gate keeps them; scope 401 s): dashboard's five shards took 362
# to 390 s and were the stage's length, memory ran whole inside rest at
# 311 s, and pluginhost's four took 306 to 339 s. With dashboard at eight
# and nothing else changed the stage took 368 s, and memory (362 s) and
# pluginhost (353 s) were its length; with pluginhost at five and memory
# partitioned in two as well it took 357 and 360 s on two runs. Past that a
# shard added is time moved, not saved. On that disk the packages that keep
# a database wait for it (memory alone takes 10 s with its temp files in
# memory, 49 s with them on the disk, and over 300 s inside a gate), and a
# shard added anywhere makes them slower: app's twelve summed to 2,603 s
# before these three changes and 3,378 s after.
# And on 2026-10-14 01:28Z, the suite grown since (dashboard 595 tests,
# app 1,705), with the gate's read-only stages before the scope and nothing
# else on the host: app's twelve shards were 256 to 335 s, dashboard's eight
# 319 to 361 s and the stage's length, memory's two 239 and 316 s (one test
# of 267 s), and the scope 374 s; five gates of that day were 374 to 402 s.
# With app at thirteen, dashboard at ten, memory at three and the weights
# that day's gate measured, one gate ten minutes later: dashboard 322 to
# 342 s, app 253 to 315 s, store 322 s, memory 301 s, scope 355 s. The
# shards' sums rose again (dashboard 2,743 to 3,324 s): the same rule, and
# the next shard added here is likelier to move time than to save it.
# What a shard does not cost is a link: go reuses a linked test binary, and
# a second `go test` of internal/app starts in about two seconds having
# linked nothing (measured 2026-10-10; one binary built once and run by
# every shard was tried for this and saved nothing).
shards_for() {
	if [ -n "${AII_TEST_SHARDS:-}" ]; then
		echo "$AII_TEST_SHARDS"
		return
	fi
	case "$1" in
		app) echo 13 ;;
		dashboard) echo 10 ;;
		store) echo 5 ;;
		pluginhost) echo 5 ;;
		identity) echo 2 ;;
		updates) echo 4 ;;
		witness) echo 2 ;;
		plugincatalog) echo 2 ;;
		memory) echo 3 ;;
		*) echo 4 ;;
	esac
}
# A SHARD'S BUDGET MUST ONLY CATCH A HANG, never a busy machine. Go's default
# is 10m and nobody chose it; measured here on 2026-09-21, the shards of
# internal/app under -race came in at 421s, 549s and one at 600.316s — which
# failed the gate with 312 tests already passed and another session's test
# still running. Three quarters of the budget spent on the good runs is no
# budget at all: this build host also carries a Windows VM at 300% CPU and
# other agents' gates, so the slow end is the normal end.
#
# 30 minutes is about three times the slowest run observed. A genuine
# deadlock still fails — later, and having lost only time — while a loaded
# host stops producing red gates that mean nothing. Same rule as the browser
# pages: a fixed duration is a guess about a machine, so leave room where it
# must remain a duration.
shard_timeout=${AII_TEST_SHARD_TIMEOUT:-30m}
[ -z "${AII_TEST_SHARDS:-}" ] || validate_shard_count "$AII_TEST_SHARDS" || fail "AII_TEST_SHARDS must be a positive integer"

# The toolchain, resolved once so a switch mid-run cannot change compilers
# between shards: AII_GO, the host's one toolchain, or go
# on PATH, and an executable file (scopedecide toolchain).
go_bin=$(scopedecide toolchain "${AII_GO:-}") || exit 1

cd "$repo_root"

# THE RACE BUILD. Everything the runner tests is built with -race, except the
# transpiled SQLite library and its C runtime (modernc.org/sqlite/lib,
# modernc.org/libc): generated code whose races are not ours to find, and the
# largest single cost of a store-heavy test under the detector. Our code, the
# driver and database/sql — everything that reaches the library — stay
# instrumented. Measured 2026-09-29 on the 32-core build host, a 55-test sample
# of internal/store: 53.8 s with everything instrumented, 22.9 s without the
# library, 12.5 s without the library and its runtime.
#
# And except the third-party SLH-DSA library (github.com/trailofbits/go-slh-dsa
# and the packages under it): hashing in the caller's goroutine, with no
# goroutine, lock, channel or package variable of its own (v0.1.0), so a race
# in it could only be a caller's, over what it was handed; and its instrumented
# loops were over half the time of every signature a test makes. Our callers
# (internal/crypto, internal/sigenvelope, internal/packagefmt) and the standard
# library's hashes stay instrumented.
# Measured 2026-10-10 on the same host, each test alone and twice, with the
# library instrumented and without: TestAPackageThatMayNotBeASourceOfVectorsIsRefused
# (internal/pluginhost) 115.7 and 117.9 s to 48.7 and 50.1 s;
# TestAPackageThatDoesNotVerifyIsNotOffered (internal/updates) 46.1 and 46.6 s
# to 20.2 and 20.6 s.
#
# And except golang.org/x/crypto/scrypt, the passphrase derivation behind
# every escrow (internal/escrow, through filippo.io/age): salsa20/8 over a
# 256 MiB buffer and one PBKDF2 pass, in the caller's goroutine, with no
# goroutine, lock or package variable of its own, so the SLH-DSA argument
# holds word for word. Its work factor is a constant on purpose
# (escrow.WorkFactor, 2^18, pinned both ways), so every test that seals or
# opens an escrow pays a derivation at production strength: about a second
# natively, about 3.0 s instrumented in an app shard. The 30 internal/app
# tests that do so made some 130 derivations, about 400 s of a gate's app
# sum (cmd/aii, internal/continuity and internal/escrow about 150 s more).
# Measured 2026-11-03 on the same host, internal/escrow alone, GOMAXPROCS=4:
# 17.0 s with the library instrumented, 3.6 s without
# (TestASealedKeyOpensToExactlyTheBytesThatWereSealed 6.07 s to 0.95 s,
# TestTheWrongPassphraseOpensNothing 2.96 s to 0.40 s).
#
# The unsharded reference lane keeps the full
# instrumentation. One list, used by discovery and every run, so they build the
# same way and share one cache. A pattern names packages, and the last -gcflags
# whose pattern matches a package is the one it is built with, so each library
# has its own flag.
# AII_TEST_FULL_RACE=1 keeps the same exact-once plan and process ownership,
# with every dependency instrumented. Release qualification uses it when a
# sharded run is needed; the unsharded reference lane remains unchanged.
race_args=(-race)
case ${AII_TEST_FULL_RACE:-0} in
	0)
		race_args+=(-gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc=-race=false -gcflags=github.com/trailofbits/go-slh-dsa/...=-race=false -gcflags=golang.org/x/crypto/scrypt=-race=false)
		echo "race instrumentation: host (SQLite, libc, SLH-DSA and scrypt excluded)"
		;;
	1) echo "race instrumentation: full (no dependency exclusions)" ;;
	*) fail "AII_TEST_FULL_RACE must be 0 or 1" ;;
esac

start_job() {
	sj_log=$1
	shift
	if [ -n "$job_tmpdir_fixed" ]; then
		sj_tmp=$job_tmpdir_fixed
	else
		job_seq=$((job_seq + 1))
		sj_tmp="$run_dir/tmp/job.$job_seq"
		scopedecide private "$sj_tmp" 711 || exit 1
		# The runner's register of each job's scratch folder and log, the
		# log by its path below run_dir: the clean-up names it when it keeps
		# a folder, and a capture keeps the logs it names, with their
		# records, and no other (scopedecide retain).
		case $sj_log in
			"$run_dir"/*) ;;
			*) fail "the log $sj_log of a job is not below $run_dir" ;;
		esac
		printf '%s %s\n' "$job_seq" "${sj_log#"$run_dir"/}" >> "$run_dir/.job-logs" || fail "cannot record the scratch folder $sj_tmp"
	fi
	# The job's own subshell writes its exit and the digest of its log as
	# it left it beside the log, which is what scopedecide reads of it: a job
	# ended by a signal leaves none, and a reader refuses a job whose end is
	# not known, or whose log is not what it left. The exit is taken under
	# an explicit conditional, so errexit cannot end the subshell before it
	# is written; a record that cannot be written says so
	# and exits 125.
	(
		if (umask "$job_umask" && exec env TMPDIR="$sj_tmp" "$@") > "$sj_log" 2>&1; then
			sj_rc=0
		else
			sj_rc=$?
		fi
		sj_sum=$( (sha256sum < "$sj_log" 2>/dev/null || shasum -a 256 < "$sj_log") | cut -d' ' -f1) || sj_sum=
		printf '%s %s\n' "$sj_rc" "$sj_sum" > "$sj_log.rc" || { echo "test scope: the exit of $sj_log could not be recorded" >&2; exit 125; }
		exit "$sj_rc"
	) &
	started_pid=$!
	active_pids="$active_pids $started_pid"
}

untrack_job() {
	uj_pid=$1
	uj_remaining=
	for uj_active in $active_pids; do
		if [ "$uj_active" != "$uj_pid" ]; then
			uj_remaining="$uj_remaining $uj_active"
		fi
	done
	active_pids=$uj_remaining
}

run_reference() {
	# Same full, uncached, unsharded invocation as the original gate. Only
	# process/temp ownership changes; no scope instrumentation exclusions.
	# Permission tests re-exec a copied test binary as an unprivileged user.
	# That child traverses the owned ancestors, run_dir and run_dir/tmp (both
	# 711, made at the start), without listing either directory or reading
	# the reference log. The reference is one job, and its scratch folder is
	# run_dir/tmp itself.
	TMPDIR="$run_dir/tmp"
	export TMPDIR
	job_tmpdir_fixed=$TMPDIR
	reference_log="$run_dir/reference.log"
	: > "$reference_log"
	printf 'reference %s\n' "${reference_log##*/}" >> "$run_dir/.job-logs" || fail "cannot record the reference's scratch folder"
	start_job "$reference_log" "$go_bin" test -v -race -count=1 -timeout 90m ./...
	pid=$started_pid
	status=0
	wait "$pid" || status=$?
	untrack_job "$pid"
	# ./... does not build the acceptance package, which sits behind its tag,
	# so a reference that passed runs it once more in its own full race build
	# (never the scopes' exclusions), by the acceptance scope's own path
	# (run_acceptance_in); its verdict is then the reference's. A reference
	# that failed, or was stopped, starts nothing more.
	if [ "$status" = 0 ]; then
		run_acceptance_in reference-acceptance 30m -race || status=1
	fi
	return "$status"
}

# The packages the runner shards are scopedecide's one list, read once.
sharded_list=$(scopedecide packages) || exit 1
sharded_packages() {
	printf '%s\n' "$sharded_list"
}

sharded_scopes() {
	for package in $sharded_list; do
		printf '%s\n' "${package##*/}" || return 1
	done
}

# The scope names and the sharded packages as words, each read once with its
# exit before any scope starts: a producer
# that fails ends the run here, never a shorter list of scopes that passes.
sharded_scope_list=$(sharded_scopes) || exit 1
# shellcheck disable=SC2086 # import paths hold no whitespace
sharded_words=$(printf ' %s' $sharded_list) || exit 1

package_for_scope() {
	scopedecide packages "$1"
}

# discover PACKAGE FILE MARK: the package's top-level tests, examples and
# fuzz targets, one a line, in FILE; d_ref is FILE's ref. Discovery uses
# the same race build mode as execution. A non-race list can differ when a
# package contains race/!race build-tagged tests. It runs under the mark of
# the scope it serves (AII_TEST_BROWSERS=elsewhere, or none in the browser
# scope): a listing runs the package's initialisers and TestMain, and one
# that looked for a browser there would otherwise do it beside every other
# scope.
discover() {
	d_package=$1
	d_tests=$2
	d_mark=$3
	d_raw="$d_tests.list.out"
	if [ "$d_mark" = elsewhere ]; then
		set -- env AII_TEST_BROWSERS=elsewhere
	else
		set -- env -u AII_TEST_BROWSERS
	fi
	start_job "$d_raw" "$@" "$go_bin" test "${race_args[@]}" -list '^(Test|Example|Fuzz)' "$d_package"
	d_pid=$started_pid
	wait "$d_pid" || true
	untrack_job "$d_pid"
	# The listing's exit and output, read whole; the list written with its
	# closing line, empty or not (plan refuses an empty one), and its ref.
	d_ref=$(scopedecide discover -run "$run_dir_id" -pkg "$d_package" "$d_raw" "$d_raw.rc" "$d_tests") || exit 1
}

# THE TESTS THAT DRIVE A BROWSER RUN IN A SCOPE OF THEIR OWN, AFTER EVERY
# OTHER. A page test waits for what a page draws, and on a gate's machine
# the shards beside it are the load: on 2026-11-13 a full gate's scope alone
# took the one-minute load from about 2 to 77 within a minute and to 92 at
# its peak, with page waits of 8 s missed beside it and a Chrome subtest
# that takes 0.35 s idle taking 28 s. So the tests that reach the one finder
# every test browser comes through (browsertest.Find) are read out of their
# packages by test/browserscope, from the files the race build selects, and
# reconciled with the package's own discovered list (the build's, above):
# they run in the browser scope, after the others. In every other scope the finder
# refuses (AII_TEST_BROWSERS=elsewhere), so a test the reading missed fails
# where it runs, by its own launch, and is not left passing or failing by
# the load. A copy of this runner with no browserscope beside it (a
# fixture) moves nothing, and still refuses.
#
# finder_packages FILE: "<import path> <directory>" a line for each package
# whose tests can reach the finder, its own included; the reading refuses a
# package that imports the finder outside its tests. fp_ref is FILE's ref:
# scopedecide produced's, from the last line of browserscope's log once its
# record says it exited 0, or seal's, of the empty list, with no
# browserscope.
finder_packages() {
	fp_out=$1
	if ! needs browserscope; then
		echo "race scope: no browserscope beside this runner, so no test is moved to the browser scope"
		fp_ref=$(scopedecide seal -run "$run_dir_id" -pkg - -role finder "$fp_out") || exit 1
		return 0
	fi
	fp_log="$fp_out.log"
	start_job "$fp_log" "$go_bin" run ./test/browserscope -go "$go_bin" -run "$run_dir_id" -out "$fp_out" -packages ./...
	fp_pid=$started_pid
	if ! wait "$fp_pid"; then
		untrack_job "$fp_pid"
		cat "$fp_log" >&2
		fail "could not read which packages' tests reach the browser finder"
	fi
	untrack_job "$fp_pid"
	fp_ref=$(scopedecide produced -run "$run_dir_id" -pkg - -role finder "$fp_log" "$fp_out") || exit 1
}

# browser_tests_of PACKAGE LISTED FILE: the tests of LISTED (the ref of the
# package's discovered list, discover's d_ref) that reach the finder, one a
# line. bt_ref is FILE's ref:
# produced's, from browserscope's log, or, with no browserscope, seal's of
# the empty selection (G4), which is then the only way it is taken.
browser_tests_of() {
	bt_package=$1
	bt_listed=$2
	bt_out=$3
	if ! needs browserscope "$bt_package"; then
		bt_ref=$(scopedecide seal -run "$run_dir_id" -pkg "$bt_package" -role browser "$bt_out") || exit 1
		return 0
	fi
	bt_log="$bt_out.log"
	start_job "$bt_log" "$go_bin" run ./test/browserscope -go "$go_bin" -run "$run_dir_id" -out "$bt_out" -list "$bt_listed" "$bt_package"
	bt_pid=$started_pid
	if ! wait "$bt_pid"; then
		untrack_job "$bt_pid"
		cat "$bt_log" >&2
		fail "could not read which tests of $bt_package drive a browser"
	fi
	untrack_job "$bt_pid"
	bt_ref=$(scopedecide produced -run "$run_dir_id" -pkg "$bt_package" -role browser "$bt_log" "$bt_out") || exit 1
}

run_sharded_package() {
	short_scope=$1
	package=$(package_for_scope "$short_scope") || fail "unknown package scope: $short_scope"
	plan="$run_dir/$short_scope-plan"
	tests="$plan/tests"
	mkdir -p "$plan"

	discover "$package" "$plan/listed" elsewhere
	browser_tests_of "$package" "$d_ref" "$plan/browser"
	# The tests that stay and the count moved, from the two lists read whole
	# by their refs (scopedecide split). The moved tests, for the skip report,
	# from the same two refs: one list of this package, sealed, in a manifest
	# begun empty, whose ref the report takes (G1, scopedecide elsewhere).
	moved=$(scopedecide split -run "$run_dir_id" -pkg "$package" "$d_ref" "$bt_ref" "$tests") || exit 1
	elsewhere_ref=$(scopedecide seal -run "$run_dir_id" -pkg - -role elsewhere "$plan/elsewhere-none") || exit 1
	elsewhere_ref=$(scopedecide elsewhere -moved -run "$run_dir_id" -pkg "$package" "$elsewhere_ref" "$d_ref" "$bt_ref" "$plan/elsewhere" "$plan/elsewhere-manifest") || exit 1
	shards=$(shards_for "$short_scope")
	# The tree's weights, always: scopedecide plan reads no file there as
	# no weights. plan's answer is its manifest's ref, which C6 hands to
	# shards.
	weights=$script_dir/shard_weights.txt
	plan_ref=$(scopedecide plan -run "$run_dir_id" -role stay "$tests" "$plan" "$shards" "$weights" "$package") || fail "invalid shard plan for $package"

	jobs="$plan/jobs"
	: > "$jobs"
	sp_pids=
	i=0
	while [ "$i" -lt "$shards" ]; do
		regex=$(cat "$plan/$i.regex") || fail "could not read shard $i's expression of $package"
		log="$plan/$i.log"
		start_job "$log" env AII_TEST_BROWSERS=elsewhere "$go_bin" test -v "${race_args[@]}" -count=1 -timeout "$shard_timeout" -run "$regex" "$package"
		# A job row is one field a line, so a path's spaces and tabs are its
		# own; mkrun refuses a TMPDIR with a line break.
		printf '%s\n' "$started_pid" "$log" "$plan/$i.tests" "$package" "$tests" - >> "$jobs" || fail "could not record shard $i of $package"
		sp_pids="$sp_pids $started_pid"
		i=$((i + 1))
	done

	# Starting and waiting are the shell's; whether each shard passed is
	# scopedecide shards', read from the
	# record each job's own subshell wrote, never from this wait. It judges
	# every row started, prints each shard's section (FAILING with its log
	# and its reason, SUSPECT for a pass with no package result, else its
	# package result and timings), and, when all passed, holds the names run
	# across the shards to the package's sealed list and
	# seals the logs it checked, one for each shard, which
	# the skip report reads.
	for pid in $sp_pids; do
		wait "$pid" || :
		untrack_job "$pid"
	done
	{ scope_logs_ref=$(scopedecide shards -run "$run_dir_id" -scope "$short_scope" -role stay "$jobs" "$shards" "$plan/scope-logs" 3>&1 1>&4); } 4>&1 || return 1
	report_skips "$short_scope" -elsewhere "$elsewhere_ref" -run "$run_dir_id" -logs "$scope_logs_ref" || return
	if [ "$moved" = 0 ]; then
		echo "race scope $short_scope: PASS ($shards exact-once shards)"
	else
		echo "race scope $short_scope: PASS ($shards exact-once shards; $moved tests that drive a browser are the browser scope's)"
	fi
}

# WHAT WAS SKIPPED, AND WHETHER WHAT A RELEASE NEEDS RAN. A scope that
# passes says its tests passed; it does not say they ran. A native run on
# Windows passed on 2026-10-11 with every test of three updater changes
# skipped, because the rig they share skipped itself there. So each scope
# prints its skipped tests with the reason each gave, read from the shards'
# own output, and a test that test/release_critical.txt requires on this
# platform fails the scope if it was skipped or did not run. A copy of this
# runner with no list beside it (a fixture) says so and reports nothing.
report_skips() {
	rs_scope=$1
	shift
	if ! needs release_critical; then
		echo "race scope $rs_scope: no release_critical.txt beside this runner, so skips are not reported"
		return 0
	fi
	# The platform is the host's, asked of the host: this is a host script,
	# and nothing here asks the toolchain a question in a command
	# substitution (a toolchain that leaves a child holding the pipe would
	# hold the run for ever). The report is a job like every other, so an
	# interrupt ends it the way it ends a shard.
	case "$os_name" in
		Linux) rs_goos=linux ;;
		Darwin) rs_goos=darwin ;;
		*) fail "skips cannot be reported on $os_name: the runner knows linux and darwin" ;;
	esac
	# test/skipreport is built once into run_dir and run directly, so its own exit, 2 for a list of logs it
	# cannot read and 1 for a release-critical test that did not run and
	# pass, is this function's and the scope's: go run made
	# every failure 1. The build is a job like the report. AII_SKIPREPORT
	# names a built copy instead (this suite's fixtures, whose go is a
	# stand-in), by its absolute path only, as the gate takes its helpers.
	if [ -z "${rs_bin:-}" ] && [ -n "${AII_SKIPREPORT:-}" ]; then
		case $AII_SKIPREPORT in
			/*) rs_bin=$AII_SKIPREPORT ;;
			*) echo "test scope: AII_SKIPREPORT names '$AII_SKIPREPORT', not an absolute path" >&2; exit 2 ;;
		esac
	fi
	if [ -z "${rs_bin:-}" ]; then
		start_job "$run_dir/skipreport-build.log" "$go_bin" build -o "$run_dir/.skipreport" ./test/skipreport
		rs_pid=$started_pid
		rs_status=0
		wait "$rs_pid" || rs_status=$?
		untrack_job "$rs_pid"
		if [ "$rs_status" != 0 ]; then
			cat "$run_dir/skipreport-build.log"
			fail "test/skipreport could not be built"
		fi
		rs_bin="$run_dir/.skipreport"
	fi
	rs_log="$run_dir/skips-$rs_scope.log"
	# The record's ref, which scopedecide answered printed, when the gate
	# gave a record.
	if [ -n "$answered_given" ]; then
		set -- -answered "$answered" "$@"
	fi
	start_job "$rs_log" "$rs_bin" -platform "$rs_goos" -critical "$script_dir/release_critical.txt" "$@"
	rs_pid=$started_pid
	rs_status=0
	wait "$rs_pid" || rs_status=$?
	untrack_job "$rs_pid"
	echo "=== SKIPS scope=$rs_scope ==="
	cat "$rs_log"
	return "$rs_status"
}

run_rest() {
	rest="$run_dir/rest-packages"
	# A package nobody shards whose tests can reach the browser finder runs
	# whole in the browser scope, its other tests with it: it is small (the
	# finder's own), and its tests stay exactly once without a list here.
	finder_packages "$run_dir/finder-packages"

	# Package import paths cannot contain shell whitespace. Passing the list as
	# positional arguments preserves go test's package-level parallel scheduler.
	# scopedecide rest runs go list itself, of./... and of each sharded
	# package, so no inventory is handed over in a file.
	rest_packages=$(scopedecide rest -go "$go_bin" -run "$run_dir_id" "$fp_ref") || exit 1
	printf '%s\n' "$rest_packages" > "$rest" || fail "could not keep the remaining-package list $rest"
	# shellcheck disable=SC2086 # import paths hold no whitespace
	set -- $rest_packages
	[ "$#" -gt 0 ] || fail "remaining-package scope is empty"
	log="$run_dir/rest.log"
	# -v, so that a package nobody has sharded still leaves the seconds of
	# each of its tests: which package to promote next, and into how many
	# shards, is read from a run and not guessed. The verdict is go test's
	# exit status as the job's own record holds it, read by scopedecide job
	# with the log held to the record's digest, never this wait. A
	# passing run prints what it printed without -v, each package's result
	# line, now after that package's timings; a failing run prints
	# everything, the way a failing shard does. The log's entry, sealed in
	# rest-logs, is what the skip report reads.
	# Each package here has a shard's budget, not Go's default: under full race
	# on 2026-11-08 the test package took 550 s in one release gate and 605 s,
	# ended by that default, in the next.
	start_job "$log" env AII_TEST_BROWSERS=elsewhere "$go_bin" test -v "${race_args[@]}" -count=1 -timeout "$shard_timeout" "$@"
	pid=$started_pid
	wait "$pid" || :
	untrack_job "$pid"
	{ rest_logs_ref=$(scopedecide job -run "$run_dir_id" "$log" "$run_dir/rest-logs" 3>&1 1>&4); } 4>&1 || return 1
	report_skips rest -run "$run_dir_id" -logs "$rest_logs_ref" || return
	echo "race scope rest: PASS"
}

# THE ACCEPTANCE SCOPE../test/acceptance
# sits behind the acceptance build tag, so the untagged scopes never build
# it; its tests are hermetic loopback tests that need no provider and no
# browser. It runs as a sharded package runs, in one shard: discovered under
# the tag in the same build its run uses, with the finder refused; the list
# sealed and split against an empty browser list; planned into one shard;
# and run with go test -json, whose events testing frames apart from what a
# test prints. scopedecide shards -no-skips judges those events, every one
# held to the package's canonical import path, which scopedecide importpath
# reads from go list under the same tag and build flags: each listed test runs and passes,
# none skips at any depth, and the package ends with its own pass. The skip
# report reads -v text and not these events, and test/release_critical.txt
# names no test of this package, so it is not called here: a skip fails the
# judge itself.
acceptance_package=./test/acceptance

# run_acceptance_in SCOPE TIMEOUT BUILD...: the acceptance package, once, in
# BUILD (the race build of the scope, or the reference's), its discovery and
# its run built alike, judged as above under the scope name SCOPE.
run_acceptance_in() {
	ai_scope=$1
	ai_timeout=$2
	shift 2
	# A copy of this runner with no test/acceptance beside it (a fixture)
	# says so and runs nothing; in the repository's own tree its absence
	# fails the run (scopedecide need).
	if ! needs acceptance; then
		echo "race scope $ai_scope: no test/acceptance beside this runner, so the acceptance-tagged tests are not run"
		return 0
	fi
	ai_plan="$run_dir/$ai_scope-plan"
	mkdir -p "$ai_plan" || fail "could not make $ai_plan"
	ai_raw="$ai_plan/listed.list.out"
	start_job "$ai_raw" env AII_TEST_BROWSERS=elsewhere "$go_bin" test "$@" -tags acceptance -list '^(Test|Example|Fuzz)' "$acceptance_package"
	ai_pid=$started_pid
	wait "$ai_pid" || true
	untrack_job "$ai_pid"
	ai_listed=$(scopedecide discover -run "$run_dir_id" -pkg "$acceptance_package" "$ai_raw" "$ai_raw.rc" "$ai_plan/listed") || exit 1
	ai_none=$(scopedecide seal -run "$run_dir_id" -pkg "$acceptance_package" -role browser "$ai_plan/browser") || exit 1
	scopedecide split -run "$run_dir_id" -pkg "$acceptance_package" "$ai_listed" "$ai_none" "$ai_plan/tests" > /dev/null || exit 1
	ai_import=$(scopedecide importpath -go "$go_bin" -tags acceptance "$acceptance_package" "$@") || fail "the acceptance package's import path could not be read"
	scopedecide plan -run "$run_dir_id" -role stay "$ai_plan/tests" "$ai_plan" 1 "$script_dir/shard_weights.txt" "$acceptance_package" > /dev/null || fail "invalid shard plan for $acceptance_package"
	ai_regex=$(cat "$ai_plan/0.regex") || fail "could not read the acceptance shard's expression"
	ai_log="$ai_plan/0.log"
	start_job "$ai_log" env AII_TEST_BROWSERS=elsewhere "$go_bin" test -json "$@" -count=1 -timeout "$ai_timeout" -tags acceptance -run "$ai_regex" "$acceptance_package"
	ai_pid=$started_pid
	printf '%s\n' "$ai_pid" "$ai_log" "$ai_plan/0.tests" "$acceptance_package" "$ai_plan/tests" - > "$ai_plan/jobs" || fail "could not record the acceptance shard"
	wait "$ai_pid" || :
	untrack_job "$ai_pid"
	{ ai_logs_ref=$(scopedecide shards -run "$run_dir_id" -scope "$ai_scope" -role stay -no-skips -import "$ai_import" "$ai_plan/jobs" 1 "$ai_plan/scope-logs" 3>&1 1>&4); } 4>&1 || return 1
	[ -n "$ai_logs_ref" ] || return 1
	echo "race scope $ai_scope: PASS (one exact-once shard of $ai_import under -tags acceptance; every test passed and none skipped, by its go test -json events)"
}

run_acceptance() {
	run_acceptance_in acceptance "$shard_timeout" "${race_args[@]}"
}

# THE BROWSER SCOPE: for each package whose tests can reach the finder, its
# tests that do (a sharded package's), or all its tests (one nobody shards,
# which rest left whole to this scope), discovered as every scope discovers,
# dealt longest first into browser_shards_for shards as every sharded scope
# deals, and run with the finder allowed. What is bounded is how many tests
# run at once: one in each shard's process (-parallel 1, so a test that
# asked for t.Parallel still waits its turn), so at most the sum of the
# shards. A test that starts two browsers itself starts two.
#
# SHARDS. Measured in the full gate of 248d9df95 (2026-11-14, under its own
# load, peak 165.9): the 577 dashboard tests that reach the finder summed
# 5,058 s of that package's 5,286 s, the longest 229 s; app's 21 summed
# 308 s, 180 of them the reload test. One process a package would be the
# better part of an hour. Six for dashboard and two for app keep the stage
# near the length of its longest test plus a shard's share, and eight tests
# at once is a fraction of the forty-odd race processes a gate's other scopes
# run together. AII_TEST_SHARDS, when set, is every package's count, as it is
# for the other scopes.
browser_shards_for() {
	if [ -n "${AII_TEST_SHARDS:-}" ]; then
		echo "$AII_TEST_SHARDS"
		return
	fi
	case "$1" in
		dashboard) echo 6 ;;
		app) echo 2 ;;
		*) echo 1 ;;
	esac
}

run_browser() {
	netns_mode=${AII_BROWSER_NETNS:-require}
	case "$netns_mode" in
		require|off) ;;
		*) fail "invalid AII_BROWSER_NETNS=$netns_mode (expected require or off)" ;;
	esac
	use_netns=0
	case "$os_name" in
		Linux)
			if [ "$netns_mode" = require ]; then
				use_netns=1
				scopedecide private "$run_dir/genesis" 700 || exit 1
				stage_cache="$run_dir/genesis/genesis-live-v1.json"
				(cd "$repo_root" && GOFLAGS=-buildvcs=false "$go_bin" run ./test/genesiscache -out "$stage_cache") >/dev/null ||
					fail "cannot warm and verify run-private genesis cache at $stage_cache in host namespace"
				export AII_GENESIS_CACHE="$stage_cache"
				(cd "$repo_root" && "$script_dir/browsernetns.sh" env GOFLAGS=-buildvcs=false "$go_bin" run ./test/genesiscache -verify-offline) ||
					fail "offline genesis cache verification failed inside isolated browser network namespace"
			else
				echo "browser scope: AII_BROWSER_NETNS=off; running without Linux network namespace isolation"
			fi
			;;
		*)
			echo "browser scope: Linux network namespaces not applicable on $os_name; running directly"
			;;
	esac
	finder="$run_dir/finder-packages"
	finder_packages "$finder"
	# The loop reads scopedecide's rows of the finder list, read whole by
	# its ref, and keeps each row it went through as an argument;
	# afterwards those rows are held to the list's, in order and each once.
	finder_rows="$run_dir/finder-rows"
	scopedecide finder -run "$run_dir_id" "$fp_ref" > "$finder_rows" || exit 1
	set --
	jobs="$run_dir/browser-jobs"
	assigned="$run_dir/browser-assigned"
	: > "$jobs"
	: > "$assigned"
	# The tests of each sharded package that this scope leaves to that
	# package's own scope, for the skip report: one sealed list a package,
	# from the refs browser-pick read, each added to a manifest begun empty,
	# whose last ref the report takes (G1, scopedecide elsewhere). A package
	# nobody shards runs whole here and leaves none.
	elsewhere_ref=$(scopedecide seal -run "$run_dir_id" -pkg - -role elsewhere "$run_dir/browser-elsewhere") || exit 1
	n=0
	b_started=0
	b_tests=0
	b_pkgs=0
	b_pids=
	# The list is read on its own descriptor: the jobs started in this loop
	# run under job control, which leaves them this loop's standard input.
	while read -r import directory <&3; do
		set -- "$@" "$import $directory"
		b="$run_dir/browser-$n"
		n=$((n + 1))
		mkdir -p "$b"
		discover "./$directory" "$b/listed" browser
		# THE SCHEDULING DECISION (line 1553 at 857d622718f1): a selection
		# read whole and empty is "none", one with names its count; a
		# selection lost, emptied, cut or of another run is refused, never
		# "none". A sharded package's selection is taken by its ref; a
		# package nobody shards takes its whole list here, written to its
		# path.
		case "$sharded_words " in
			*" ./$directory "*)
				browser_tests_of "./$directory" "$d_ref" "$b/tests"
				count=$(scopedecide browser-pick -run "$run_dir_id" -pkg "./$directory" -dir "$directory" "$d_ref" "$bt_ref" "$assigned") || exit 1
				elsewhere_ref=$(scopedecide elsewhere -left -run "$run_dir_id" -pkg "./$directory" "$elsewhere_ref" "$d_ref" "$bt_ref" "$b/elsewhere" "$b/elsewhere-manifest") || exit 1
				;;
			*) count=$(scopedecide browser-pick -run "$run_dir_id" -pkg "./$directory" -dir "$directory" "$d_ref" "$b/tests" "$assigned") || exit 1 ;;
		esac
		[ "$count" != none ] || continue
		b_tests=$((b_tests + count))
		base=${directory##*/}
		shards=$(browser_shards_for "$base")
		[ "$shards" -le "$count" ] || shards=$count
		weights=$script_dir/shard_weights.txt
		b_plan_ref=$(scopedecide plan -run "$run_dir_id" -role browser "$b/tests" "$b/plan" "$shards" "$weights" "./$directory") || fail "invalid browser shard plan for $import"
		b_pkgs=$((b_pkgs + 1))
		i=0
		while [ "$i" -lt "$shards" ]; do
			regex=$(cat "$b/plan/$i.regex") || fail "could not read browser shard $i's expression of $import"
			browser_prefix=()
			if [ "$use_netns" -eq 1 ]; then
				browser_prefix=("$script_dir/browsernetns.sh")
			fi
			start_job "$b/$i.log" "${browser_prefix[@]}" env -u AII_TEST_BROWSERS "$go_bin" test -v "${race_args[@]}" -count=1 -parallel 1 -timeout "$shard_timeout" -run "$regex" "./$directory"
			printf '%s\n' "$started_pid" "$b/$i.log" "$b/plan/$i.tests" "./$directory" "$b/tests" "$import" >> "$jobs" || fail "could not record browser shard $i of $import"
			b_pids="$b_pids $started_pid"
			b_started=$((b_started + 1))
			i=$((i + 1))
		done
	done 3< "$finder_rows"
	scopedecide finder -consumed -run "$run_dir_id" "$fp_ref" "$@" || exit 1

	# Every shard started is read back and judged, as in a sharded scope.
	# Every shard is waited on here and judged by scopedecide shards, as in
	# a sharded scope, each package's names held to its own sealed list and
	# every log checked sealed once, one for each shard started, for the
	# skip report and the engine count. Whether any test
	# drives a browser is the count of shards started, which browser-pick's
	# answers decided, never an empty file.
	for pid in $b_pids; do
		wait "$pid" || :
		untrack_job "$pid"
	done
	if [ "$b_started" = 0 ]; then
		echo "race scope browser: PASS (no test drives a browser here)"
		return 0
	fi
	{ browser_logs_ref=$(scopedecide shards -run "$run_dir_id" -scope browser -role browser "$jobs" "$b_started" "$run_dir/browser-logs" 3>&1 1>&4); } 4>&1 || return 1
	report_skips browser -elsewhere "$elsewhere_ref" -run "$run_dir_id" -logs "$browser_logs_ref" || return
	b_engines=$(scopedecide engines -run "$run_dir_id" "$browser_logs_ref") || fail "could not count the engine subtests"
	echo "race scope browser: engine subtests passed: $b_engines"
	# The totals are the ones the checks counted: the tests
	# browser-pick gave each package, the packages planned, and the shards
	# started, never a later reading of a file.
	echo "race scope browser: PASS ($b_tests tests in $b_pkgs packages, $b_started processes, one test at a time in each)"
}

# run_scopes SCOPE...: each a runner of its own, all at once, and each
# one's whole output printed when all have ended, in the order named.
run_scopes() {
	jobs=$(mktemp "$run_dir/scopes.XXXXXX") || fail "could not make the list of scopes"
	# THE LIST'S NAME, AS MKTEMP CHOSE IT, IS RECORDED:
	# .scope-lists holds one name a line, each list this run made, so what
	# owns a list is that record and never the shape of a name.
	printf '%s\n' "${jobs##*/}" >> "$run_dir/.scope-lists" || fail "could not record the list of scopes"
	rs_started=0
	rs_pids=
	for child_scope in "$@"; do
		log="$run_dir/$child_scope.log"
		# The gate's record and its digest, as this runner was given them.
		if [ -n "$answered_given" ]; then
			start_job "$log" env AII_GO="$go_bin" AII_SCOPEDECIDE="$sd" AII_TEST_RETAIN_DIR="$retain_root" "$script_dir/run_race_scope.sh" --answered "$answered_arg" "$answered_sha" "$child_scope"
		else
			start_job "$log" env AII_GO="$go_bin" AII_SCOPEDECIDE="$sd" AII_TEST_RETAIN_DIR="$retain_root" "$script_dir/run_race_scope.sh" "$child_scope"
		fi
		printf '%s\n' "$started_pid" "$child_scope" "$log" >> "$jobs" || fail "could not record the scope $child_scope"
		rs_pids="$rs_pids $started_pid"
		rs_started=$((rs_started + 1))
	done

	# Each scope started is waited on here; whether it passed is its own
	# record's, read by scopedecide scopes, which prints each one's section
	# with its whole log, in the order named.
	# It holds the rows to the launches, each scope named here with its own
	# log, so a row missing, repeated or naming another's log fails the run.
	for pid in $rs_pids; do
		wait "$pid" || :
		untrack_job "$pid"
	done
	scopedecide scopes "$jobs" "$rs_started" "$run_dir" "$@"
}

# parallel: every scope but browser, at once. The gate runs this, then its
# read-only stages' end, then browser.
run_parallel() {
	# shellcheck disable=SC2086 # scope names hold no whitespace
	run_scopes $sharded_scope_list rest acceptance || return 1
	echo "race scope parallel: PASS (every scope but browser; dominant packages sharded exactly once)"
}

run_all() {
	# shellcheck disable=SC2086 # scope names hold no whitespace
	if ! run_scopes $sharded_scope_list rest acceptance; then
		echo "race scope all: the browser scope was not run: a scope before it failed"
		return 1
	fi
	run_scopes browser || return 1
	echo "race scope all: PASS (every package; dominant packages sharded exactly once; the tests that drive a browser after the others, alone)"
}

case "$scope" in
	reference) run_reference ;;
	rest) run_rest ;;
	acceptance) run_acceptance ;;
	browser) run_browser ;;
	parallel) run_parallel ;;
	all) run_all ;;
	*)
		package_for_scope "$scope" >/dev/null || exit 1
		run_sharded_package "$scope"
		;;
esac
