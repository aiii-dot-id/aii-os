#!/bin/sh
# test/native-run.sh HOST [EVIDENCE_DIR] — run the whole suite natively on
# one host and retain the log. HOST is linux (this machine),
# mac (the macOS builder, MAC_STUDIO_HOST) or windows (the VM, WINDOWS_VM_HOST).
# The tree is carried as a `git archive` of HEAD, so the run sees exactly
# the committed tree and no version control: the suite builds with
# -buildvcs=false, and this script records the commit itself. The suite
# runs under GOTOOLCHAIN=local with the host's pinned Go 1.27, first on
# the path so tests that build a command find it too. The two remote
# hosts and their credentials come from the caller's environment
# (MAC_STUDIO_HOST/_USERNAME/_PASSWORD, WINDOWS_VM_HOST/_USERNAME/_PASSWORD),
# never read from shell startup files, never copied and never written here,
# and so does the known-hosts file that holds those hosts' keys
# (AII_NATIVE_KNOWN_HOSTS; see remote_ssh). The
# remote command travels as a small script uploaded beside the tarball,
# so no shell on the far side ever splits it. Output: <dir>/native-<host>.log
# with the suite's full output as `go test -json` (test/native-suite.sh:
# the heaviest packages in shards that run at once), and one line appended to
# <dir>/native.log:
#   native host=<h> commit=<sha> go="<version>" exit=<code> skipped=<n> ... log=native-<h>.log
# or, for a run that wrote no log, log=none, with no skip count and no
# session. A run ends with exit 2, writing nothing, when anything at all is
# at the name of its log already.
# ON WINDOWS THE SUITE RUNS IN THE DESKTOP'S OWN SESSION, where an identity
# runs (it starts at sign-in), not in the ssh session that carries it there:
# a task of the signed-in user, registered for this run and removed after
# it. Started from the ssh session itself, a child inside the AppContainer
# could not load the shell's library, and the wall's test of the shell had
# nothing to ask (the rehearsal of 2026-10-07). The line for windows adds
# session=<id> interactive=<True|False>, as the run itself read them.
# skipped counts the tests that did not run, read from the log itself: an
# `ok` for a package says nothing about the tests inside it that skipped,
# and a reader of the evidence must be able to tell.
# Android and iOS have no native run: the packaging stage builds them and
# BETA1_EVIDENCE.md records them as compile-and-shell, by name.
#
# BEFORE A RUN IS STARTED ON A REMOTE HOST IT IS ASKED WHETHER THE RUN
# COULD COUNT, in the connection that would start it and before anything
# is unpacked: room on the volume the suite works in (AII_NATIVE_MIN_FREE_GIB,
# default 10), no other suite or task of this project already running
# there, and on Windows no mount point in the path the suite works under
# (a known limit of the host there). A run that fails one is not started,
# says which and why (NATIVE_NOT_STARTED), and records exit=2 as a run
# that could not start always has. Each of these cost a discarded run in
# one release: a guest's drive that filled 81 minutes in, a chain run
# beside another session's and thrown away, a pass on a folder-mounted
# volume (2026-10-08). The readings are in the log either way.
set -u
# THE REMOTE HOSTS' PASSWORDS ARE THE TRANSPORT'S ALONE:
# read once here into this shell's own variables and taken out of the
# environment before any child starts, on every path, Linux's included. A
# transfer is handed its one host's password by name for that call alone
# (t_ssh, t_scp); nothing else this script starts ever holds one. The
# names that hold them are this shell's own: a caller that exported the
# same names would have them inherited, so they are unset before anything
# is put in them. The passwords are read only on a run that may
# reach a host, after the scripts-only check below.
unset -v mac_pw win_pw pw target key port
mac_pw="" win_pw="" pw="" key="" port=""
# --scripts-only HOST DIR writes the remote script and the Windows launcher
# into DIR and stops, with exit 3: a status no caller takes for a run.
# Nothing is archived, no host is reached and no credential is read. It is
# an argument, never the environment, so no run inherits it. The tests of what the scripts say run it so.
scripts_only=""
if [ "${1:-}" = --scripts-only ]; then scripts_only=1; shift; fi
[ -n "$scripts_only" ] || { mac_pw=${MAC_STUDIO_PASSWORD-} win_pw=${WINDOWS_VM_PASSWORD-}; }
unset SSHPASS MAC_STUDIO_PASSWORD WINDOWS_VM_PASSWORD
host=${1:?linux|mac|windows}
dir=${2:-${EVIDENCE_DIR:-}}
[ -n "$dir" ] || { echo "EVIDENCE_DIR or a directory argument is required" >&2; exit 2; }
. "$(dirname "$0")/native-judge.sh"
log="$dir/native-$host.log"
# NOTHING MAY BE AT THE LOG'S NAME: a file, a link (even
# one to nothing), a named pipe or a folder there is an earlier run's or
# not a log, and a record of this run must never name bytes it did not
# write. So the run ends here with exit 2, before it writes or removes
# anything in the folder, and says why on standard error alone.
native_log_free "$log" || { echo "native: something is at $log already: a run writes its log only where nothing is; nothing was written" >&2; exit 2; }
mkdir -p "$dir"
# The folder is named absolutely from here on: the read-back below runs in
# another folder and names the log and the raw output by it.
dir=$(cd "$dir" && pwd) || { echo "native: the evidence folder $dir could not be entered" >&2; exit 2; }
log="$dir/native-$host.log"
. "$(dirname "$0")/toolchain.sh"
rev=$(git rev-parse --short HEAD)
full=$(git rev-parse HEAD)
utc() { date -u +%Y-%m-%dT%H:%M:%SZ; }
# The log is read only while it is a bounded regular file (native_log_held,
# test/native-judge.sh): a log that is not gives nothing here.
skipped() { native_log_held "$log" || return 0; grep -c '"Action":"skip","Package":"[^"]*","Test":' "$log" 2>/dev/null || true; }
# The session the suite itself reported (windows), as two fields of the line.
session() { native_log_held "$log" || return 0; sed -n 's/^native \(session=[0-9]* interactive=[A-Za-z]*\).*/ \1/p' "$log" 2>/dev/null | tr -d '\r' | head -1; }
# A record written while nothing is at the log's name says log=none, with no
# skip count and no session: it names no bytes its run did not write. Either
# record names the run's invocation and archive (none before they exist).
record() {
  if [ ! -e "$log" ] && [ ! -L "$log" ]; then
    printf 'native host=%s commit=%s go="%s" exit=%s skipped= started=%s ended=%s invocation=%s archive=%s log=none\n' "$host" "$full" "$1" "$2" "$3" "$(utc)" "${inv:-none}" "${arch:-none}" | tee -a "$dir/native.log"
    return
  fi
  printf 'native host=%s commit=%s go="%s" exit=%s skipped=%s started=%s ended=%s%s invocation=%s archive=%s log=%s\n' "$host" "$full" "$1" "$2" "$(skipped)" "$3" "$(utc)" "$(session)" "${inv:-none}" "${arch:-none}" "native-$host.log" | tee -a "$dir/native.log"
}
# THE LOG'S FIRST READ, ON EVERY HOST'S PATH: the log is a
# regular file of at most native_log_max bytes this account may read, asked
# of its name without opening it, or the run could not be judged: it is
# recorded with exit 2, its log unread, and ends. VER is the go version the
# record names.
log_held_or_end() {
  native_log_held "$log" && return 0
  echo "native: $log is not a regular file of at most $native_log_max bytes that this account may read: the run could not be judged, and its log is not read" | tee -a "$dir/native.log" >&2
  [ -z "${target:-}" ] || keep_stage "its log could not be read"
  record "$1" 2 "$start"; exit 2
}
# WHAT WAS SKIPPED, AND WHETHER WHAT A RELEASE NEEDS RAN: read here, from
# the log the run brought back, whichever host made it. The list goes
# beside the log (native-<host>.skips.txt). A suite that passed with a test
# of test/release_critical.txt skipped or not run on this platform did not
# prove what the release needs of it, and its exit becomes 1; so does a
# suite that said it passed with a fail event in its log, as the report
# decodes it (-no-fail); a suite that already failed keeps its own exit. The report is built in the checkout the
# run was started from, the one whose HEAD was archived, wherever this
# script's own file stands: a copy of it kept outside the tree found no
# module beside itself (2026-10-12).
skips() {
  # The log is held again here, before the reads that hand it to the report:
  # one that is no longer a bounded regular file is not read, and the run
  # could not be judged.
  if ! native_log_held "$log"; then echo "native: $log is no longer a regular file of at most $native_log_max bytes that this account may read: it is not read, and the run could not be judged" | tee -a "$dir/native.log" >&2; rc=2; unwhole=${unwhole:-"its log could not be read again for the report"}; return 0; fi
  # A run the pre-flight refused ran no test: there is nothing to report. A
  # refusal whose exit says it passed did not pass (test/native-judge.sh).
  if ! native_refusal_ok "$log" "$rc"; then echo "native: the log says the run did not start, and its exit says it passed: it did not pass" | tee -a "$dir/native.log" >&2; rc=1; return 0; fi
  if grep -q '^NATIVE_NOT_STARTED' "$log" 2>/dev/null; then return 0; fi
  case "$host" in mac) goos=darwin ;; *) goos=$host ;; esac
  # The log's digest, read once here, now that its run has ended, and the
  # report reads the log held to it, by its ref LOG@SHA256 (the opener page,
  # section 9.8): a log changed after this read is refused, and so is the ref
  # of a digest that could not be read.
  log_sum=$( (sha256sum < "$log" 2>/dev/null || shasum -a 256 < "$log") | cut -d' ' -f1)
  # A digest that is not 64 hex characters holds the log to nothing: the
  # report is not asked, and the run is not whole.
  if [ ${#log_sum} != 64 ] || [ -n "$(printf '%s' "$log_sum" | tr -d 0-9a-f)" ]; then
    echo "native: the log's digest could not be taken: the report is not asked, and the run could not be judged" | tee -a "$dir/native.log" >&2
    rc=2; unwhole=${unwhole:-"its log's digest could not be taken"}; return 0
  fi
  # The report's own exit is kept, and on either exit it counts only with
  # the line that says it finished judging.
  # A linux run as root hands the report its unprivileged record and this
  # run's source (unprivileged_answer): a release-critical test that skipped
  # as root is answered there only by that record's PASS of it, and only when
  # the record's one binding line names this run (test/skipreport).
  ( cd "$(git rev-parse --show-toplevel)" || exit 2
    set -- -platform "$goos" -critical test/release_critical.txt
    [ -z "${answer_ref:-}" ] || set -- "$@" -answered "$answer_ref" -answered-source "$answer_source"
    GOFLAGS=-buildvcs=false "$GO" run ./test/skipreport "$@" -whole -no-fail "$log@$log_sum" ) > "$dir/native-$host.skips.txt" 2>&1
  report=$?
  rep="$dir/native-$host.skips.txt"
  # A report that could not hold the log to its digest says so on a line of
  # its own (SKIPREPORT_REFUSED): that is no reading of the run, and the run
  # is not whole.
  if grep -qx 'SKIPREPORT_REFUSED' "$rep"; then
    tail -n 12 "$rep" >&2
    rc=2; unwhole=${unwhole:-"its report could not hold its log, or its unprivileged record, to what it was handed"}; return 0
  fi
  # A report counts only when it says, once, that it finished judging with no
  # damaged event; a pass, with no fail either. A report that never ran, or
  # stopped before it judged, or read damaged events, is no judgement.
  judged=$(grep -c '^SKIPREPORT_JUDGED ' "$rep")
  if [ "$report" = 0 ]; then
    [ "$judged" = 1 ] && grep -qx 'SKIPREPORT_JUDGED fails=0 damaged=0' "$rep" && return 0
  else
    [ "$judged" = 1 ] && grep -qE '^SKIPREPORT_JUDGED fails=[0-9]+ damaged=0$' "$rep" && { tail -n 12 "$rep" >&2; [ "$rc" != 0 ] || rc=1; return 0; }
  fi
  tail -n 12 "$rep" >&2
  rc=2; unwhole=${unwhole:-"its report did not finish judging its log"}; return 0
}
# One limit for a package on every host, and the reference suite's own
# (test/run_race_scope.sh): with none given, go test allows a package ten
# minutes, and on the Windows guest internal/app alone needs more than that
# with no test in it wrong. A run cut off there records a failure of the
# suite that is only a failure of the clock.
suite_timeout=90m
min_free_gib=${AII_NATIVE_MIN_FREE_GIB:-10}
case "$min_free_gib" in ''|*[!0-9]*) echo "AII_NATIVE_MIN_FREE_GIB must be a whole number of GiB, not '$min_free_gib'" >&2; exit 2 ;; esac
# THE WINDOWS SUITE'S WIDTH, WHEN THE OPERATOR NAMES IT: AII_WINDOWS_NATIVE_JOBS
# is the queue's width in test/native-suite.sh (its AII_NATIVE_JOBS), and
# AII_WINDOWS_NATIVE_P is the go command's own -p, each a whole number from
# 1. In parallel on the guest's eight CPUs, five timing tests failed in
# turn across three runs of one commit. Run serially, both 1, the whole
# suite passed (2026-11-15), and 0.2.2's Windows runs used it. The
# remote script exports them and says in the log what took effect
# ("native width"), and a run whose log does not say so does not count
# (test/native-judge.sh). Unset, the suite runs as before, at the go
# command's own pace. Another host reads neither.
wjobs=${AII_WINDOWS_NATIVE_JOBS:-} wp=${AII_WINDOWS_NATIVE_P:-}
[ "$host" = windows ] || wjobs="" wp=""
for v in "$wjobs" "$wp"; do
	case "$v" in '') ;; *[!0-9]*|0*) echo "AII_WINDOWS_NATIVE_JOBS and AII_WINDOWS_NATIVE_P must be whole numbers from 1, not '$v'" >&2; exit 2 ;; esac
done
# Serially the suite took 2 h 11 min on the guest, so a run at a named
# width gets six hours where one at the go command's own pace gets three.
width="export GOTOOLCHAIN=local GOFLAGS=-buildvcs=false" cap_hours=3
if [ "$host" = windows ] && { [ -n "$wjobs" ] || [ -n "$wp" ]; }; then
	cap_hours=6
	width="export GOTOOLCHAIN=local GOFLAGS='-buildvcs=false${wp:+ -p=$wp}'${wjobs:+ AII_NATIVE_JOBS=$wjobs}
echo \"native width jobs=\${AII_NATIVE_JOBS:-default} goflags=\$GOFLAGS\""
fi
# Each non-dry invocation stages its archive, uploaded scripts, and Linux work
# tree inside a private (0700) unique directory under TMPDIR so concurrent runs
# of the same commit never collide on fixed /tmp/aii-native-<rev>.* paths and
# never remove a peer run's staging files.
stage=""
cleanup_stage() {
	s=$stage
	stage=""
	[ -z "$s" ] || rm -rf "$s"
}
if [ -n "$scripts_only" ]; then
	tarball=""
	remote="$dir/aii-native-$rev.sh"
	launcher="$dir/aii-native-$rev.ps1"
else
	tmpbase=${TMPDIR:-/tmp}
	trap 'cleanup_stage' EXIT
	trap 'cleanup_stage; exit 130' INT
	trap 'cleanup_stage; exit 143' TERM
	stage=$(mktemp -d "${tmpbase%/}/aii-native-stage.XXXXXX") || exit 1
	chmod 0700 "$stage" || { cleanup_stage; exit 1; }
	tarball="$stage/aii-native-$rev.tgz"
	remote="$stage/aii-native-$rev.sh"
	launcher="$stage/aii-native-$rev.ps1"
fi
# ONE INVOCATION, BOUND END TO END. The archive is of the commit recorded
# above, by its full name, and its sha256 and an id of this invocation go
# into the remote script: the far side refuses an archive that is not this
# one, and the log it writes says, once, which invocation, archive and
# commit it ran. A log that does not say so is not this run's (an earlier
# run of the same commit, or another archive), and does not count.
inv=$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')
case "$inv" in [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;; *) echo "native: no id for this invocation" >&2; exit 2 ;; esac
arch=none
# ON WINDOWS THE SUITE COMES PRE-BUILT: the guest has no Go.
# This machine builds every test binary and helper of the archived tree for
# windows/amd64 (test/nativeprebuilt build, the tree's own), and they travel
# in the same archive, under prebuilt/, bound by its one sha256. The helpers'
# manifest digest goes into the remote script; the test binaries read it
# there (internal/helpertest). The scripts-only path builds nothing.
pbw="" msha=none
if [ -z "$scripts_only" ] && [ "$host" = windows ]; then
  pbw="$stage/prebuilt-tree"
  mkdir "$pbw" && git archive --format=tar -o "$stage/tree.tar" "$full" && tar -C "$pbw" -xf "$stage/tree.tar" || exit 1
  ( cd "$pbw" && GO="$GO" "$GO" run ./test/nativeprebuilt build -commit "$full" -omit test/windows-prebuilt-omitted.txt . prebuilt ) > "$dir/native-windows.prebuilt.txt" 2>&1 ||
    { echo "native: the Windows suite could not be built here ($dir/native-windows.prebuilt.txt)" >&2; exit 2; }
  msha=$(sed -n 's/^PREBUILT_MANIFEST_SHA256=\([0-9a-f]\{64\}\)$/\1/p' "$dir/native-windows.prebuilt.txt")
  [ ${#msha} = 64 ] || { echo "native: the Windows helpers' manifest digest was not said once ($dir/native-windows.prebuilt.txt)" >&2; exit 2; }
  # The plan the guest runs and the read-back holds it to, kept beside the
  # log: the read-back reads these copies, and says their digests.
  for f in packages parts; do
    native_log_free "$dir/native-windows.$f.txt" && cp "$pbw/prebuilt/$f.txt" "$dir/native-windows.$f.txt" ||
      { echo "native: the plan's $f.txt could not be kept at $dir/native-windows.$f.txt" >&2; exit 2; }
  done
  tar -rf "$stage/tree.tar" -C "$pbw" prebuilt && gzip -n < "$stage/tree.tar" > "$tarball" && rm "$stage/tree.tar" || exit 1
elif [ -z "$scripts_only" ]; then
  git archive --format=tar.gz -o "$tarball" "$full" || exit 1
fi
if [ -z "$scripts_only" ]; then
  arch=$(sha256sum "$tarball" | cut -c1-64)
  case "$arch" in *[!0-9a-f]* | '') echo "native: the archive's sha256 could not be taken" >&2; exit 2 ;; esac
  [ ${#arch} = 64 ] || { echo "native: the archive's sha256 could not be taken" >&2; exit 2; }
fi
# ONE FOLDER ON THE GUEST, THIS INVOCATION'S OWN: made by
# this run before anything is sent, refused if it is there already, and the
# only place the run's archive, scripts, task output and unpacked tree live;
# its task is named for the invocation too. Two runs of one revision share
# no name.
st=aii-native-$rev-$inv
# The remote script: extract, run, report. Written once, uploaded as is.
qualify=""
if [ "$host" = windows ]; then
  # The Windows voice qualification (TestWindowsVoiceQualification in
  # internal/pluginhost) is voice's installed journeys, run against the
  # signed package in the inputs directory, or it is nothing: with the
  # inputs and evidence directories (paths on the guest) in the operator's
  # profile it is REQUIRED to run and to pass; without them the log says
  # so, in the words the release reads. It runs after the suite, alone:
  # its Full rows are chosen on the memory the machine has free, and the
  # suite's other packages beside it would take that away. Each run writes
  # its evidence into a new folder of its own under the evidence directory.
  # The line before it, NATIVE_DEDICATED, tells test/skipreport that this
  # test, and this test alone, is judged by what follows it.
  # This run's qualification writes into a folder of this run's own, one
  # that did not exist before it, so the one receipt found there is this
  # run's. It comes back beside the log, and native.log binds its sha256 to
  # this commit, for the cut to hold against the catalog.
  if [ -n "${AII_WINDOWS_VOICE_FIXTURE:-}" ] && [ -n "${AII_WINDOWS_VOICE_EVIDENCE:-}" ]; then
    att=$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')
    case "$att" in [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;; *) echo "native: no attempt id for the qualification's folder" >&2; exit 2 ;; esac
    qe="$AII_WINDOWS_VOICE_EVIDENCE/aii-native-$rev-$att" qr="aii-native-$rev-$att.qualification.json"
    qualify="rc=\$?; q=\"\$USERPROFILE/$qr\"; rm -f \"\$q\"
echo NATIVE_DEDICATED internal/pluginhost TestWindowsVoiceQualification
if [ -e '$qe' ]; then echo 'NATIVE_QUALIFICATION_REFUSED its folder exists already: $qe'; rc=1
else
  AII_REQUIRED_WINDOWS_QUALIFICATION=1 AII_WINDOWS_VOICE_FIXTURE='$AII_WINDOWS_VOICE_FIXTURE' AII_WINDOWS_VOICE_EVIDENCE='$qe' sh test/native-suite.sh --one internal/pluginhost $suite_timeout '^TestWindowsVoiceQualification\$' || rc=1
  set -- '$qe'/voice-qualification-*/qualification.json
  if [ \$# = 1 ] && [ -f \"\$1\" ]; then cp \"\$1\" \"\$q\" || rc=1; else echo \"NATIVE_QUALIFICATION_NO_RECEIPT in $qe\"; rc=1; fi
fi
(exit \$rc)"
  else
    echo "native: WINDOWS QUALIFICATION NOT RUN — AII_WINDOWS_VOICE_FIXTURE and AII_WINDOWS_VOICE_EVIDENCE are not set" | tee -a "$dir/native.log" >&2
  fi
fi
where=""
if [ "$host" = windows ]; then
  # Which session the suite is in, said by the run and not assumed.
  where="powershell.exe -NoProfile -Command \"'native session=' + [System.Diagnostics.Process]::GetCurrentProcess().SessionId + ' interactive=' + [Environment]::UserInteractive\""
fi
# ON THE KEY ROUTE NOTHING STARTS BUT AS THE ORDINARY ACCOUNT IT WAS SENT AS.
# Before the suite and before the dedicated qualification,
# the guest asks its own token which account it is (test/native-account.ps1,
# from the archive just unpacked) and writes the answer to the log; unless it
# is this machine's own WINDOWS_VM_USERNAME, in Users and not in
# Administrators, neither starts. The host judges the same line again. The
# password route's script is as it was.
account="" account_re=""
if [ "$host" = windows ] && [ -n "${WINDOWS_VM_IDENTITY:-}" ]; then
  case "${WINDOWS_VM_USERNAME:-}" in
    '' | *[!A-Za-z0-9_-]*) echo "WINDOWS_VM_USERNAME (${WINDOWS_VM_USERNAME:-}) must be a local account's name of letters, digits, '_' and '-'" >&2; exit 2 ;;
  esac
  wuser=$(printf '%s' "$WINDOWS_VM_USERNAME" | tr '[:upper:]' '[:lower:]')
  # The one record that counts, lower-cased, as an extended regular expression.
  account_re="native account principal=[a-z0-9._-]+\\\\$wuser local=true admin=false users=true"
  account="acct=\$(powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File tree-$inv/test/native-account.ps1 native); ars=\$?
acct=\$(printf '%s' \"\$acct\" | tr -d '\\r'); printf '%s\\n' \"\$acct\"
if [ \"\$ars\" != 0 ] || [ \"\$(printf '%s\\n' \"\$acct\" | grep -c .)\" != 1 ] || ! printf '%s\\n' \"\$acct\" | tr '[:upper:]' '[:lower:]' | grep -Eqx '$account_re'; then
  echo \"NATIVE_NOT_STARTED the suite runs only as this machine's own $wuser, an ordinary member of Users (the account's answer exited \$ars)\"; echo NATIVE_EXIT=2; exit 0
fi"
fi
# The Mac's part of the question (the Windows launcher asks its own, below,
# before the task that runs this script exists): room where the suite
# works, and no other suite running. A test binary of any checkout counts,
# whoever started it: two suites on one machine time each other.
ask=""
if [ "$host" = mac ]; then
  ask="free=\$(df -g . | awk 'NR==2 {print \$4}'); others=\$(pgrep -lf '\\.test( |\$)|go test ' | grep -v pgrep | head -3)
echo \"native preflight: \${free} GiB free in \$(pwd), load \$(sysctl -n vm.loadavg 2>/dev/null)\"
if [ \"\${free:-0}\" -lt $min_free_gib ]; then echo \"NATIVE_NOT_STARTED \${free} GiB free in \$(pwd); the suite is not started under $min_free_gib (AII_NATIVE_MIN_FREE_GIB)\"; echo NATIVE_EXIT=2; exit 0; fi
if [ -n \"\$others\" ]; then echo \"NATIVE_NOT_STARTED another suite is running on this machine: \$others\"; echo NATIVE_EXIT=2; exit 0; fi"
fi
# The suite's own line. On Windows, the pre-built suite: no go on the guest,
# so the go version line says the toolchain here that built it, and the
# helpers' folder, commit and manifest digest are exported for the test
# binaries (internal/helpertest) in the form Windows reads a path in.
suite="cd tree-$inv && go version && sh test/native-suite.sh $suite_timeout"
if [ "$host" = windows ]; then
  gv=$("$GO" version 2>/dev/null) || gv="go version unknown"
  suite="cd tree-$inv && echo '$gv, built here for windows/amd64' && export AII_NATIVE_PREBUILT=prebuilt AII_TEST_HELPERS_DIR=\"\$(pwd -W 2>/dev/null || pwd)/prebuilt/helpers\" AII_TEST_HELPERS_COMMIT=$full AII_TEST_HELPERS_MANIFEST_SHA256=$msha && sh test/native-suite.sh $suite_timeout"
fi
cat > "$remote" <<EOF
$width
$ask
$where
sum=\$( (sha256sum aii-native-$rev.tgz 2>/dev/null || shasum -a 256 aii-native-$rev.tgz) | cut -c1-64)
if [ "\$sum" != "$arch" ]; then echo "NATIVE_NOT_STARTED the archive here (\$sum) is not the one this run sent ($arch)"; echo NATIVE_EXIT=2; exit 0; fi
echo "native invocation=$inv archive=$arch commit=$full"
mkdir tree-$inv || { echo "NATIVE_NOT_STARTED tree-$inv is here already: it is not this run's to use"; echo NATIVE_EXIT=2; exit 0; }
tar -C tree-$inv -xzf aii-native-$rev.tgz || { echo "NATIVE_NOT_STARTED the archive did not unpack"; echo NATIVE_EXIT=2; exit 0; }
held=\$( (sha256sum aii-native-$rev.tgz 2>/dev/null || shasum -a 256 aii-native-$rev.tgz) | cut -c1-64)
if [ "\$held" != "$arch" ]; then echo "NATIVE_NOT_STARTED the archive changed between its hash and its unpacking (\$held)"; echo NATIVE_EXIT=2; exit 0; fi
echo "native archive held sha256=\$held"
$account
$suite
$qualify
echo NATIVE_EXIT=\$?
EOF
# The Windows launcher: one task of the signed-in user, in that user's
# session, for this run alone. It refuses beside a run already under way,
# says so when nobody is signed in, waits for the task, and removes it.
cat > "$launcher" <<EOF
\$ErrorActionPreference = "Stop"
\$name = "AII-Native-$rev-$inv"
\$dir = Join-Path \$env:USERPROFILE "$st"
\$out = Join-Path \$dir "aii-native-$rev.out"
\$old = Get-ScheduledTask -TaskName \$name -ErrorAction SilentlyContinue
if (\$old) {
  if (\$old.State -eq "Running") { Write-Output "NATIVE_NOT_STARTED a run of this revision is already under way"; exit 3 }
  Unregister-ScheduledTask -TaskName \$name -Confirm:\$false
}
# Could a run started now count? Room on the drive, no other task of this
# project running in the desktop's session (a voice trial, a signing,
# another suite), and no mount point above the work directory.
# The bytes this account may write on the work directory's volume. Get-PSDrive
# answers no Free for the suite's account over ssh, which read as 0 GiB.
\$free = \$null
try { \$free = [math]::Floor((New-Object System.IO.DriveInfo (\$dir.Substring(0,1))).AvailableFreeSpace / 1GB) } catch { }
if (\$null -eq \$free) { Write-Output ("NATIVE_NOT_STARTED the free space on " + \$dir.Substring(0,2) + " could not be read"); exit 3 }
Write-Output ("native preflight: " + \$free + " GiB free on " + \$dir.Substring(0,2))
if (\$free -lt $min_free_gib) { Write-Output ("NATIVE_NOT_STARTED " + \$free + " GiB free on " + \$dir.Substring(0,2) + "; the suite is not started under $min_free_gib (AII_NATIVE_MIN_FREE_GIB)"); exit 3 }
\$others = @(Get-ScheduledTask -TaskName "AII-*" -ErrorAction SilentlyContinue | Where-Object { \$_.State -eq "Running" -and \$_.TaskName -ne \$name })
if (\$others.Count -gt 0) { Write-Output ("NATIVE_NOT_STARTED another task is running on this machine: " + ((\$others | ForEach-Object TaskName) -join ", ")); exit 3 }
for (\$p = Get-Item -Force \$dir; \$p -and \$p.Parent; \$p = \$p.Parent) {
  if (\$p.Attributes -band [IO.FileAttributes]::ReparsePoint) { Write-Output ("NATIVE_NOT_STARTED " + \$p.FullName + " is a mount point or a link; the suite works under a plain directory of the system volume"); exit 3 }
}
Remove-Item -Force -ErrorAction SilentlyContinue \$out
\$action = New-ScheduledTaskAction -Execute "C:\\Program Files\\Git\\usr\\bin\\sh.exe" -Argument '-c "export PATH=/usr/bin:\$PATH; sh aii-native-$rev.sh > aii-native-$rev.out 2>&1"' -WorkingDirectory \$dir
\$principal = New-ScheduledTaskPrincipal -UserId \$env:USERNAME -LogonType Interactive -RunLevel Limited
# Priority 4 is a normal process's: a task's default, 7, runs it below
# normal, its disk and memory at background priority too.
\$settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit (New-TimeSpan -Hours $cap_hours) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -Priority 4
Register-ScheduledTask -TaskName \$name -Action \$action -Principal \$principal -Settings \$settings | Out-Null
Start-ScheduledTask -TaskName \$name
\$deadline = (Get-Date).AddSeconds(60)
while (-not (Test-Path \$out) -and (Get-Date) -lt \$deadline) { Start-Sleep -Seconds 1 }
if (-not (Test-Path \$out)) {
  \$info = Get-ScheduledTaskInfo -TaskName \$name
  Unregister-ScheduledTask -TaskName \$name -Confirm:\$false
  Write-Output ("NATIVE_NOT_STARTED the task did not begin within a minute (last result " + \$info.LastTaskResult + "): the suite runs in the desktop's session, so its user must be signed in there")
  exit 3
}
Write-Output "NATIVE_STARTED task=\$name"
while ((Get-ScheduledTask -TaskName \$name).State -eq "Running") { Start-Sleep -Seconds 20; Write-Output ("running " + (Get-Date).ToUniversalTime().ToString("HH:mm:ssZ")) }
\$info = Get-ScheduledTaskInfo -TaskName \$name
Unregister-ScheduledTask -TaskName \$name -Confirm:\$false
Write-Output ("NATIVE_TASK_ENDED task=" + \$name + " result=" + \$info.LastTaskResult)
EOF
if [ -n "$scripts_only" ]; then echo "NATIVE_SCRIPTS_ONLY remote=$remote launcher=$launcher"; exit 3; fi
start=$(utc)
# THE CLIENT TO A REMOTE HOST TRUSTS ONE KEY AND OFFERS NONE. It reads no
# config file but this line, checks the host's key strictly against the one
# known-hosts file the caller names (AII_NATIVE_KNOWN_HOSTS, an absolute path
# outside any .ssh folder), never adds to it, and never offers a key or an
# agent of the account that runs it: the password is the only credential the
# host is given. Without that file a remote run does not start. The one
# exception is a Windows route given a key (WINDOWS_VM_IDENTITY, below): then
# that key, by its own path, is the only credential, and no password is.
remote_ssh() {
  kh=${AII_NATIVE_KNOWN_HOSTS:-}
  case "$kh" in
    /*) ;;
    *) echo "AII_NATIVE_KNOWN_HOSTS must name, by an absolute path, a known-hosts file that holds the key of the $host host" >&2; exit 2 ;;
  esac
  case "$kh" in
    *[[:space:]]* | */.ssh/*) echo "AII_NATIVE_KNOWN_HOSTS ($kh) must be a path with no white space, outside any .ssh folder" >&2; exit 2 ;;
  esac
  [ -f "$kh" ] && [ -s "$kh" ] || { echo "AII_NATIVE_KNOWN_HOSTS ($kh) is not a file with a key in it" >&2; exit 2; }
  cred="-o PubkeyAuthentication=no -o IdentitiesOnly=yes -o IdentityFile=none -o IdentityAgent=none -o PreferredAuthentications=password,keyboard-interactive"
  [ -z "$key" ] || cred="-o PubkeyAuthentication=yes -o IdentitiesOnly=yes -o IdentityFile=$key -o IdentityAgent=none -o PreferredAuthentications=publickey -o BatchMode=yes"
  ssho="-F /dev/null -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$kh -o GlobalKnownHostsFile=/dev/null -o UpdateHostKeys=no -o CheckHostIP=no $cred -o ControlPath=none -o ConnectTimeout=15${port:+ -o Port=$port}"
  # No agent and no helper that asks for a password: sshpass gives it.
  unset SSH_AUTH_SOCK SSH_ASKPASS
  SSH_ASKPASS_REQUIRE=never; export SSH_ASKPASS_REQUIRE
}
# t_ssh, t_scp: one transfer, handed this host's password (pw) for that call
# alone, or on a key route the key ssho names and nothing else; its exit is
# the transfer's own.
t_ssh() { if [ -n "$key" ]; then ssh $ssho "$@"; else SSHPASS=$pw sshpass -e ssh $ssho "$@"; fi; }
t_scp() { if [ -n "$key" ]; then scp $ssho "$@"; else SSHPASS=$pw sshpass -e scp $ssho "$@"; fi; }
# THIS RUN'S STAGE ON THE HOST IS RETIRED BY ITS NAME OR KEPT AND NAMED.
# After a run whose evidence came back (the Mac's connection ended
# 0; the Windows output pulled from a task known to have ended well), one
# call removes $st, and only $st; its words are kept in
# native-HOST-stage.log and the run says whether it is gone. A run whose end
# is not known keeps its stage, and says which. The suite's exit is not the
# stage's: a stage that could not be removed is named, not counted.
keep_stage() { echo "native: the stage $st is kept on the host: $1" | tee "$dir/native-$host-stage.log" >&2; }
retire_stage() {
  case "$host" in
    mac) sleep 3; rm_cmd="rm -rf $st && [ ! -e $st ] && echo NATIVE_STAGE_REMOVED $st" ;;
    *) rm_cmd="powershell -NoProfile -Command \"Remove-Item -LiteralPath '$st' -Recurse -Force -ErrorAction SilentlyContinue; if (Test-Path -LiteralPath '$st') { 'NATIVE_STAGE_KEPT $st' } else { 'NATIVE_STAGE_REMOVED $st' }\"" ;;
  esac
  if t_ssh "$target" "$rm_cmd" > "$dir/native-$host-stage.log" 2>&1 && tr -d '\r' < "$dir/native-$host-stage.log" | grep -qx "NATIVE_STAGE_REMOVED $st"; then
    echo "native: the stage $st was removed from the host" >&2
  else
    echo "native: the stage $st is kept on the host: its removal did not say it was done ($dir/native-$host-stage.log)" >&2
  fi
}
# staged STAGELOG: this invocation's folder made on the host (mkdir refuses
# one that is there), then the run's files sent into it. A folder that could
# not be made as this run's, or files that could not be sent, end the run
# 2 before anything runs there.
staged() {
  t_ssh "$target" "mkdir $st" > "$1" 2>&1 || { echo "native: the folder $st could not be made on the host as this run's own ($1)" >&2; record unknown 2 "$start"; exit 2; }
  [ "$host" != mac ] || sleep 3  # the Mac's sshd closes rapid successive connections
  shift
  t_scp "$@" "$target:$st/" || { echo "native: the run's files could not be sent into $st" >&2; keep_stage "its files may not all have arrived"; record unknown 2 "$start"; exit 2; }
}
# THE ROOT LANE'S TWO SKIPS ARE ANSWERED BY THE UNPRIVILEGED STAGE.
# Two release-critical updater tests cannot observe what they check as root
# and take a named skip there (internal/updates/unprivileged_test.go). On
# linux as root this lane runs the unprivileged stage,
# test/run_unprivileged.sh with test/handover, after the suite, in the tree
# of this run's archive: under
# a temporary root that test/gatetmp makes, keeps on failure and removes, a
# 0755 folder below AII_GATE_TMP_PARENT (/var/tmp), so the worker reaches the
# folder handed to it and nothing of this run's stage, which stays 0700. The
# record, beside the log as native-linux.unprivileged.txt, begins with one
# line naming this run's commit, archive and invocation, then holds the
# stage's own output. The report is handed it by its ref, with that run, only
# when the stage ended 0, and reads the line from the bytes it holds to the
# digest (test/skipreport, -answered-source); otherwise the two skips stay
# skips and the lane does not pass. Not as root, the two tests run themselves.
answer_ref="" answer_source=""
unprivileged_answer() {
  rec="$dir/native-$host.unprivileged.txt" src="commit=$full archive=$arch invocation=$inv"
  native_log_free "$rec" || { echo "native: something is at $rec already: the unprivileged stage is not run, and nothing is answered" | tee -a "$dir/native.log" >&2; return 0; }
  printf 'native unprivileged %s\n' "$src" > "$rec" || { echo "native: the unprivileged record could not be started at $rec: nothing is answered" | tee -a "$dir/native.log" >&2; return 0; }
  ( cd "$work" && GOFLAGS=-buildvcs=false "$GO" build -o "$stage/gatetmp" ./test/gatetmp && GOFLAGS=-buildvcs=false "$GO" build -o "$stage/handover" ./test/handover ) >> "$dir/native.log" 2>&1 ||
    { echo "native: test/gatetmp or test/handover could not be built: nothing is answered" | tee -a "$dir/native.log" >&2; return 0; }
  made=$("$stage/gatetmp" make "${AII_GATE_TMP_PARENT:-/var/tmp}" unprivileged) || { echo "native: the unprivileged stage's temporary root could not be made: nothing is answered" | tee -a "$dir/native.log" >&2; return 0; }
  ut=${made%%	*} urest=${made#*	}; uroot=${urest%%	*} urun=${urest#*	}
  urc=1
  "$stage/gatetmp" stage-begin "$ut" "$urun" unprivileged &&
    { ( cd "$work" && TMPDIR="$ut" AII_GO="$GO" AII_HANDOVER="$stage/handover" sh test/run_unprivileged.sh ) >> "$rec" 2>&1; urc=$?; }
  [ "$urc" != 0 ] || "$stage/gatetmp" stage-end "$ut" "$urun" unprivileged || urc=1
  # A root that cannot be removed may still hold what the stage handed over:
  # the stage did not end well, and its record answers nothing.
  if ! "$stage/gatetmp" remove "$ut" "$uroot" "$urun" >> "$dir/native.log" 2>&1; then
    echo "native: the unprivileged stage's temporary root $ut is kept" | tee -a "$dir/native.log" >&2
    [ "$urc" != 0 ] || urc=1
  fi
  echo "native unprivileged stage exit=$urc record=native-$host.unprivileged.txt" | tee -a "$dir/native.log"
  [ "$urc" = 0 ] || { echo "native: the unprivileged stage ended $urc: its record answers nothing" | tee -a "$dir/native.log" >&2; return 0; }
  rec_sum=$( (sha256sum < "$rec" 2>/dev/null || shasum -a 256 < "$rec") | cut -d' ' -f1)
  if [ ${#rec_sum} != 64 ] || [ -n "$(printf '%s' "$rec_sum" | tr -d 0-9a-f)" ]; then
    echo "native: the unprivileged record's digest could not be taken: it answers nothing" | tee -a "$dir/native.log" >&2; return 0
  fi
  answer_ref="$rec@$rec_sum" answer_source=$src
}
unwhole=""
case "$host" in
  linux)
    work="$stage/work"
    mkdir -p "$work" || exit 1
    tar -C "$work" -xzf "$tarball" || exit 1
    ( cd "$work" && PATH="$(dirname "$GO"):$PATH" GOFLAGS=-buildvcs=false sh test/native-suite.sh "$suite_timeout" ) > "$log" 2>&1; rc=$?
    ver=$("$GO" version 2>/dev/null)
    [ "$(id -u)" != 0 ] || unprivileged_answer
    rm -rf "$work"
    log_held_or_end "$ver"
    skips
    record "$ver" "$rc" "$start" || { echo "native: the run's record could not be written to $dir/native.log" >&2; rc=2; }
    exit $rc ;;
  mac)
    [ -n "${MAC_STUDIO_HOST:-}" ] || { echo "MAC_STUDIO_HOST is not set in the environment" >&2; exit 2; }
    [ -n "${MAC_STUDIO_USERNAME:-}" ] || { echo "MAC_STUDIO_USERNAME is not set in the environment" >&2; exit 2; }
    [ -n "$mac_pw" ] || { echo "MAC_STUDIO_PASSWORD is not set in the environment" >&2; exit 2; }
    remote_ssh
    target="$MAC_STUDIO_USERNAME@$MAC_STUDIO_HOST" pw=$mac_pw
    staged "$dir/native-mac-stage.log" "$tarball" "$remote"
    sleep 3
    t_ssh "$target" "export PATH=/opt/go-current/bin:\$PATH; cd $st && sh aii-native-$rev.sh" > "$log" 2>&1
    sent=$?
    # The connection's own exit is part of the run: a trace that looks whole
    # over a connection that failed is not the suite's.
    if [ "$sent" != 0 ]; then
      echo "native: the connection that ran the suite ended $sent: what it printed is not known to be the suite's whole output, and does not count" | tee -a "$dir/native.log" >&2
      pw=""; keep_stage "the connection that ran the suite ended $sent"; record unknown 2 "$start"; exit 2
    fi
    ;;
  windows)
    [ -n "${WINDOWS_VM_HOST:-}" ] || { echo "WINDOWS_VM_HOST is not set in the environment" >&2; exit 2; }
    [ -n "${WINDOWS_VM_USERNAME:-}" ] || { echo "WINDOWS_VM_USERNAME is not set in the environment" >&2; exit 2; }
    # A GUEST BEHIND A FORWARDED PORT, REACHED BY A KEY: the
    # guest answers on a port of its own (WINDOWS_VM_PORT) and
    # takes its ordinary user's key (WINDOWS_VM_IDENTITY: an absolute path
    # outside any .ssh folder, as the known-hosts file is). A key route takes
    # no password at all; without a key the route is the password's, as before.
    port=${WINDOWS_VM_PORT:-} key=${WINDOWS_VM_IDENTITY:-}
    case "$port" in
      '') ;;
      *[!0-9]* | 0*) echo "WINDOWS_VM_PORT must be a port number from 1 to 65535, not '$port'" >&2; exit 2 ;;
      *) [ ${#port} -le 5 ] && [ "$port" -le 65535 ] || { echo "WINDOWS_VM_PORT must be a port number from 1 to 65535, not '$port'" >&2; exit 2; } ;;
    esac
    if [ -n "$key" ]; then
      [ -z "$win_pw" ] || { echo "WINDOWS_VM_IDENTITY names a key, and a key route takes no password: unset WINDOWS_VM_PASSWORD" >&2; exit 2; }
      case "$key" in
        /*) ;;
        *) echo "WINDOWS_VM_IDENTITY must name the key by an absolute path, not '$key'" >&2; exit 2 ;;
      esac
      case "$key" in
        *[[:space:]%]* | */.ssh/*) echo "WINDOWS_VM_IDENTITY ($key) must be a path with no white space or %, outside any .ssh folder" >&2; exit 2 ;;
      esac
      [ -f "$key" ] && [ -s "$key" ] || { echo "WINDOWS_VM_IDENTITY ($key) is not a file with a key in it" >&2; exit 2; }
      # The key and the known-hosts file are held to the same rule where they
      # resolve, so a link cannot carry either into a .ssh folder.
      for f in "$key" "${AII_NATIVE_KNOWN_HOSTS:-}"; do
        r=$(readlink -f -- "$f") || { echo "native: '$f' does not resolve to a file" >&2; exit 2; }
        case "$r" in
          *[[:space:]%]* | */.ssh/*) echo "native: '$f' resolves to '$r', which is not outside every .ssh folder with no white space or %" >&2; exit 2 ;;
        esac
      done
    else
      [ -n "$win_pw" ] || { echo "WINDOWS_VM_PASSWORD is not set in the environment" >&2; exit 2; }
    fi
    remote_ssh
    target="$WINDOWS_VM_USERNAME@$WINDOWS_VM_HOST" pw=$win_pw
    staged "$dir/native-windows-stage.log" "$tarball" "$remote" "$launcher"
    # Git's sh has no MSYS path until /usr/bin is prefixed (the task's
    # argument does that); the script file keeps any far shell from
    # splitting the command. The launcher's own words are kept beside the
    # log, and the suite's output comes back as the bytes it wrote.
    t_ssh -o ServerAliveInterval=30 "$target" "powershell -NoProfile -ExecutionPolicy Bypass -File $st\\aii-native-$rev.ps1" > "$dir/native-windows-start.log" 2>&1
    launched=$?
    task="AII-Native-$rev-$inv"
    # THE OUTPUT IS PULLED ONLY FROM THIS RUN'S OWN TASK, KNOWN TO HAVE ENDED
    # WELL: the launcher's call ended 0, and its words hold exactly one start
    # and one end, each naming this invocation's task, the end with result 0.
    # A dropped connection, a launcher that stopped while
    # the task still ran, another task's lines, or a task that failed leave
    # output that is not this suite's whole and passing run.
    tr -d '\r' < "$dir/native-windows-start.log" > "$dir/native-windows-start.txt" ||
      { echo "native: the launcher's words could not be read" >&2; pw=""; keep_stage "its task is not known to have ended"; record unknown 2 "$start"; exit 2; }
    # One reader, its exit kept, finds exactly two such lines: this task's
    # start, then its end with result 0. Anything else, or a read
    # that failed, says "no" or "unread".
    pair=$(awk -v s="NATIVE_STARTED task=$task" -v e="NATIVE_TASK_ENDED task=$task result=0" '
      /^NATIVE_STARTED/ { n++; if ($0 == s && n == 1) st = 1; else bad = 1 }
      /^NATIVE_TASK_ENDED/ { n++; if ($0 == e && st && n == 2) en = 1; else bad = 1 }
      END { r = "no"; if (!bad && st && en && n == 2) r = "ok"; print r }' "$dir/native-windows-start.txt") || pair=unread
    if [ "$launched" != 0 ] || [ "$pair" != ok ]; then
      echo "native: unqualified: the launcher's call ended $launched and its words ($pair) are not this run's task started and then ended 0: the task is not known to have ended well, and its output is not pulled" >&2
      tail -3 "$dir/native-windows-start.txt" >&2
      pw=""; keep_stage "its task is not known to have ended well"; record unknown 2 "$start"; exit 2
    fi
    t_scp "$target:$st/aii-native-$rev.out" "$log" || { pw=""; keep_stage "its output could not be pulled"; record unknown 2 "$start"; exit 2; }
    rm -f "$dir/native-windows.qualification.json"
    [ -z "$qualify" ] || t_scp "$target:$qr" "$dir/native-windows.qualification.json" 2> /dev/null || rm -f "$dir/native-windows.qualification.json"
    ;;
  *) echo "unknown host $host" >&2; exit 2 ;;
esac
# The log the run brought back is held before it is first read.
log_held_or_end unknown
# THE WINDOWS SUITE RAN PRE-BUILT: what came back is the guest's
# output as it wrote it, every listing and part framed whole. It is kept
# beside the log, and the log becomes what test/nativeprebuilt reads out of
# it: the suite's own lines and each part's events, the run reconciled to the
# plan and the omission list, or the run does not count. A run that never
# started has no frames and keeps its log as it came.
if [ -n "$pbw" ] && ! grep -q '^NATIVE_NOT_STARTED' "$log"; then
  raw="$dir/native-windows.raw.out"
  native_log_free "$raw" && mv "$log" "$raw" || { echo "native: the guest's output could not be set aside at $raw" | tee -a "$dir/native.log" >&2; pw=""; keep_stage "its output could not be read back"; record unknown 2 "$start"; exit 2; }
  if ! ( cd "$pbw" && GO="$GO" "$GO" run ./test/nativeprebuilt convert -plan "$dir/native-windows.packages.txt" -parts "$dir/native-windows.parts.txt" -omit test/windows-prebuilt-omitted.txt "$raw" "$log" ) > "$dir/native-windows.convert.txt" 2>&1; then
    echo "native: the guest's output could not be read back as the suite's ($dir/native-windows.convert.txt): the run does not count" | tee -a "$dir/native.log" >&2
    tail -3 "$dir/native-windows.convert.txt" >&2
    pw=""; keep_stage "its output could not be read back"; record unknown 2 "$start"; exit 2
  fi
  log_held_or_end unknown
fi
# The suite's status, one canonical one, or the run could not say how it
# ended (test/native-judge.sh).
rc=$(native_exit_of "$log") || { echo "native: the log does not give one status from 0 to 255 in one NATIVE_EXIT line: the run could not say how it ended" | tee -a "$dir/native.log" >&2; rc=2; unwhole="its log does not say how it ended"; }
# EXACTLY ONE INVOCATION RECORD, AND IT IS THIS RUN'S:
# every "native invocation=" line is counted, this run's among them, by one
# reader whose own exit is read; a read that failed, another invocation's
# record, or two of this one's, and the log is not this run's.
# And exactly one record of the archive the host held when it unpacked it,
# and it is this run's archive: a log that lost that line, or names
# another archive, is not known to be of this run's tree.
said=$(awk -v w="native invocation=$inv archive=$arch commit=$full" -v h="native archive held sha256=$arch" '{ sub(/\r$/, "") } /^native invocation=/ { all++ } $0 == w { own++ } /^native archive held / { held++ } $0 == h { ownheld++ } END { print (all + 0) " " (own + 0) " " (held + 0) " " (ownheld + 0) }' "$log") || said="unread"
if [ "$said" != "1 1 1 1" ] && ! grep -q '^NATIVE_NOT_STARTED' "$log" 2>/dev/null; then
  echo "native: the log does not say once that it ran this invocation ($inv), archive and commit, and once that it held that archive: it is not this run's, and does not count" | tee -a "$dir/native.log" >&2
  rc=2
  unwhole=${unwhole:-"its log is not bound to this invocation"}
fi
if ! native_width_ok "$host" "$log" "$wjobs" "$wp"; then
  echo "native: the Windows suite's log does not say, once, that it ran at the width named (jobs=${wjobs:-default}${wp:+, -p=$wp}): it does not count" | tee -a "$dir/native.log" >&2
  [ "$rc" != 0 ] || rc=1
  unwhole=${unwhole:-"its log does not say the width it ran at"}
fi
ver=$(grep -m1 '^go version' "$log" | tr -d '\r')
# RUN WHERE THE USER RUNS. On Windows the suite counts only from the
# desktop's own session: over ssh the account has rights a person at the
# desktop does not, and a test passed there that failed at the desktop
# (the plugin store's, 2026-10-11). The suite says which session it ran in
# (the "native session=" line); a Windows run that passed anywhere else, or
# did not say, did not pass.
if [ "$host" = windows ] && [ "$rc" = 0 ] && ! tr -d '\r' < "$log" | grep -qE '^native session=[1-9][0-9]* interactive=True'; then
  echo "native: the Windows suite did not run in the desktop's session ($(tr -d '\r' < "$log" | grep -m1 '^native session=' || echo 'no session line')); a pass there does not count" | tee -a "$dir/native.log" >&2
  rc=1
fi
# ON THE KEY ROUTE THE SUITE RAN AS THE ORDINARY ACCOUNT IT WAS SENT AS:
# exactly one account line, from the suite's own token, naming this
# machine's own WINDOWS_VM_USERNAME (Windows names are not case-sensitive), a
# member of Users and holding no Administrators SID, not even one kept for deny
# only. A pass with anything else did not pass; a failed run with anything
# else says so too, so no listed failure of it is taken for the ordinary
# account's.
if [ "$host" = windows ] && [ -n "$key" ] && [ "$rc" != 2 ]; then
  acct=$(tr -d '\r' < "$log" | grep '^native account ' || true)
  if [ "$(printf '%s\n' "$acct" | grep -c .)" != 1 ] || ! printf '%s\n' "$acct" | tr '[:upper:]' '[:lower:]' | grep -Eqx "$account_re"; then
    printf '%s\n' "native: the Windows suite did not say, once, that it ran as this machine's own $WINDOWS_VM_USERNAME, an ordinary member of Users (${acct:-no account line}); a pass there does not count" | tee -a "$dir/native.log" >&2
    rc=1
  fi
fi
# THE QUALIFICATION'S RECEIPT, BOUND TO THIS COMMIT: the cut
# reads this line and the file it names, and holds them to the catalog. A
# Windows run whose dedicated phase brought back no receipt does not count.
if [ "$host" = windows ] && [ -n "$qualify" ]; then
  qf="$dir/native-windows.qualification.json"
  # The receipt is bound by its digest, the hasher's own answer checked by
  # its exit and its form, and by a line that was written: tee is the
  # pipeline's last command, so its exit is the write's.
  qsha=""
  if [ -s "$qf" ] && qsha=$(sha256sum "$qf") && qsha=${qsha%%[[:space:]]*} && [ ${#qsha} = 64 ] && [ -z "$(printf '%s' "$qsha" | tr -d 0-9a-f)" ] &&
    printf '%s\n' "qualification host=windows commit=$full sha256=$qsha file=native-windows.qualification.json" | tee -a "$dir/native.log" > /dev/null; then
    :
  elif [ -s "$qf" ]; then
    echo "native: the Windows voice qualification's receipt came back and could not be bound to this run (its sha256 or its line in native.log): the run does not count" | tee -a "$dir/native.log" >&2
    [ "$rc" = 2 ] || rc=1 # an unbound run stays 2: only a qualified failure (1) may take the cut's reruns
    unwhole=${unwhole:-"its voice qualification's receipt could not be bound"}
  else
    echo "qualification host=windows commit=$full none" >> "$dir/native.log"
    echo "native: the Windows voice qualification's receipt did not come back from the guest: the run does not count" | tee -a "$dir/native.log" >&2
    [ "$rc" = 2 ] || rc=1 # as above
    unwhole=${unwhole:-"its voice qualification's receipt did not come back"}
  fi
fi
# The record is the run's result: one that could not be written leaves no
# result, and the run says 2.
skips
# EVIDENCE THAT IS NOT WHOLE MAKES THE RUN UNQUALIFIED: whatever
# the suite's own exit, a run with a gap in its evidence ends 2, which the
# cut never reruns; 1 stays a whole, bound suite failure.
[ -z "$unwhole" ] || rc=2
record "$ver" "$rc" "$start" || { echo "native: the run's record could not be written to $dir/native.log" >&2; rc=2; unwhole=${unwhole:-"its record could not be written"}; }
# THE STAGE GOES ONLY WITH WHOLE, BOUND EVIDENCE: its folder on the
# host is retired once this run's log is held, gives one exit, is bound to
# this invocation, and its required receipts came back and its record is
# written, whatever the suite's own exit. Each check that finds a gap says
# so in unwhole, its first reason kept, so no exit code can stand in for it.
# Otherwise the host's copy is the only one left of what did not come back
# whole: it is kept and named.
if [ -n "${target:-}" ]; then
  if [ -n "$unwhole" ]; then keep_stage "$unwhole"; else retire_stage; fi
fi
# The last transfer has ended: the password this shell held for it goes too
# (none of them was ever in the environment; see the top).
pw="" mac_pw="" win_pw=""
exit "$rc"
