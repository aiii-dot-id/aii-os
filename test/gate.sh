#!/bin/sh
# test/gate.sh — the release gate, in the tree. The normal gate runs the exact-once sharded race
# scope. Release/reference proof adds GATE_ONLY=suite against the same frozen
# tree. Exit status is the verdict.
#
#   EVIDENCE_DIR=<dir>  retain every stage's log (the race scope's whole
#                       output included, and beside it the shard weights
#                       that scope measured) and the packaging output in
#                       <dir>, headed by
#                       gate.log (commit, source tree, dirty flag, toolchain, host,
#                       each stage's start, end and exit) and closed by
#                       SHA256SUMS over everything in it. A log and a
#                       checksum file are the whole record: no schema.
#   AII_GATE_MODE       public (default) or release. Release requires a readable
#                       AII_PRIVATE_TERMS file and a named guard PASS in the
#                       sharded scope or reference suite. A stage proves only itself.
#   GATE_ONLY=<stage>   run one stage only (reruns; the self-test).
#   AII_TEST_FULL_RACE=1 retain full dependency race instrumentation in the
#                       exact-once sharded scope; normal default is unchanged.
#   AII_GO=<go>         the toolchain (default /opt/go-current/bin/go).
#   AII_SDK_DIR, TINYGO the plugin SDK checkout and TinyGo the sdkcompat
#                       stage builds from (test/run_sdk_compat.sh).
#   AII_PLANNING_REVIEW_FIXTURES
#                       directory holding planning-0.9.1.aiiospkg and
#                       planning-0.8.2.aiiospkg for sdkcompat.
#
# The toolchain is RESOLVED ONCE, by test/toolchain.sh, and every stage runs
# with the resolved path: a switch of /opt/go-current made while a gate runs
# cannot put two toolchains inside one proof. gate.log names both what was
# asked for and what it resolved to. The matrix builds that file's ROWS.
#
# Without EVIDENCE_DIR the behaviour is exactly the old gate's: the
# suite log lives in a private mktemp and is kept only on failure.
#
# THE STAGES THAT ONLY READ THE TREE RUN TOGETHER, beside the scope, in a
# full gate: sdkcompat, matrix, staticcheck, crossvet, deadcode, android (see
# together_start below). A one-stage run runs its stage alone, as before.
# The tests that drive a browser run after all of them, alone (browser).
#
# ONE GATE AT A TIME ON A HOST. A full gate takes the host's gate lock for
# its whole run (test/gate-lock.sh): a second one waits and says for whom.
# A gate started by a landing chain that already holds the lock runs under
# that hold. A one-stage run (GATE_ONLY) is evidence of its stage, never of
# the gate, and takes no lock; this suite's own tests run such stages
# inside a gate, and would wait on the gate they are part of.
set -u
. "$(dirname "$0")/toolchain.sh"
. "$(dirname "$0")/gate-lock.sh"
# THE TEMPORARY ROOT'S DECISIONS ARE test/gatetmp's: where the root is made, which stages must end before it may go, its
# scratch names, the record handed to the scope, and its removal. This shell
# starts its calls and passes their exits on. AII_GATETMP names a built copy
# (this suite's fixtures, whose go is a stand-in); otherwise it is run from
# the tree with this gate's toolchain, from the repository's root, where the
# gate runs (go run caches what it builds).
# The override is read once, here, so every call of this gate goes to the
# same tool, and the branch taken is recorded as it is, apart from the
# executable's name.
gatetmp_tool=${AII_GATETMP:-}
# A prebuilt helper, AII_GATETMP or AII_HANDOVER, is named by its absolute
# path. A bare or relative name would be hashed from the working folder and
# run through PATH, which can be two different files; such a name is
# refused with 2, before either helper is opened, and never resolved.
case $gatetmp_tool in
  '' | /*) ;;
  *) echo "gate: AII_GATETMP names '$gatetmp_tool', not an absolute path: a prebuilt helper is named by its absolute path" >&2; exit 2 ;;
esac
case ${AII_HANDOVER:-} in
  '' | /*) ;;
  *) echo "gate: AII_HANDOVER names '$AII_HANDOVER', not an absolute path: a prebuilt helper is named by its absolute path" >&2; exit 2 ;;
esac
case ${AII_SCOPEDECIDE:-} in
  '' | /*) ;;
  *) echo "gate: AII_SCOPEDECIDE names '$AII_SCOPEDECIDE', not an absolute path: a prebuilt helper is named by its absolute path" >&2; exit 2 ;;
esac
# And it is an executable regular file, read by its status alone before
# anything opens it: a FIFO or another file that is not a
# regular one would hold the digest read, or the exec, before the gate
# wrote a line. Refused with 2, as a name that is not absolute is.
for helper_named in "AII_GATETMP=$gatetmp_tool" "AII_HANDOVER=${AII_HANDOVER:-}" "AII_SCOPEDECIDE=${AII_SCOPEDECIDE:-}"; do
  helper_path=${helper_named#*=}
  [ -n "$helper_path" ] || continue
  if [ ! -f "$helper_path" ] || [ ! -x "$helper_path" ]; then
    echo "gate: ${helper_named%%=*} names '$helper_path', which is not an executable regular file" >&2
    exit 2
  fi
done
gatetmp_mode=checkout
[ -z "$gatetmp_tool" ] || gatetmp_mode=prebuilt
gatetmp() {
  if [ -n "$gatetmp_tool" ]; then
    "$gatetmp_tool" "$@"
  else
    "$GO" run ./test/gatetmp "$@"
  fi
}
EVIDENCE_DIR=${EVIDENCE_DIR:-}
ONLY=${GATE_ONLY:-}
gate_mode=${AII_GATE_MODE-public}
case "$gate_mode" in
  public|release) ;;
  *) echo "gate: AII_GATE_MODE must be public or release" >&2; exit 1 ;;
esac
# The mode selects this invocation. Nested fixture gates select their own mode.
unset AII_GATE_MODE
case "$ONLY" in ''|selftest-lock)
  gate_lock_take "${AII_GATE_WHO:-$(id -un 2>/dev/null || echo unknown)}" "gate of $(git rev-parse --short HEAD 2>/dev/null || echo an-unknown-commit) in $(pwd)" || exit 1
  ;;
esac

# ISOLATE THE GATE'S TEMPORARY ROOT UNDER /var/tmp. An ancestor.git
# marker in a shared /tmp causes go build VCS stamping inside temporary
# modules (gomobile, icon/packaging builds) to fail with exit 128. Each gate
# run creates a world-traversable (0755, for nobody wall tests) folder of its
# own under AII_GATE_TMP_PARENT (default /var/tmp, <= 28 bytes for short
# socket paths), exports TMPDIR to every child stage, checks its ancestors at
# precheck, and removes only that folder on exit.
gate_tmp_parent=${AII_GATE_TMP_PARENT:-/var/tmp}
os_name=$(uname -s) || { echo "gate: the system's name could not be read" >&2; exit 1; }
case "$os_name" in
  Linux|Darwin)
    space_mode=disk
    case "$ONLY" in ''|browser|suite) space_mode=browser ;; esac
    python3 -I -B "$(dirname "$0")/gate_space.py" "$space_mode" "$gate_tmp_parent" || exit 1
    ;;
esac
# A STAGE THAT CAN HAND A FOLDER OVER KEEPS gate_tmp UNTIL IT HAS SUCCEEDED
# . wall and unprivileged
# hand a home below gate_tmp to another account; suite, scope and browser
# run test/run_race_scope.sh, whose tests may do the same. gatetmp make
# writes this run's token and the handing stages this invocation runs into
# the root's ledger, before any stage starts; stage() records each handing
# stage's begin, and its end only once it returned 0; and gatetmp remove
# takes the root only with an end of every expected stage, from the folder
# made for this run. However the gate ends (a failed stage, a signal, an
# error) it is otherwise kept, named, and the gate fails. HUP, INT and TERM
# end the gate by exit, so the EXIT trap runs under any shell.
# Which tool takes these decisions is settled before any root is made: its
# path and the digest of its bytes, as it reads them itself, are said and
# go to the evidence log below; and a release gate starts only with the tool
# whose embedded source is this tree's test/gatetmp/main.go, byte for byte.
gate_tool=$(gatetmp self "$gatetmp_mode" "${gatetmp_tool:-$GO run ./test/gatetmp}") || { echo "gate: the temporary root's tool cannot say what it is" >&2; exit 1; }
if [ "$gate_mode" = release ]; then
  gatetmp verify-source ./test/gatetmp/main.go || { echo "gate: the temporary root's tool is not built from this tree's test/gatetmp/main.go; a release gate does not start" >&2; exit 1; }
fi
# make prints the root's path, its identity from the folder it made, and
# the run token, tab-separated; the three are held as given.
gate_made=$(gatetmp make "$gate_tmp_parent" "$ONLY") || {
  echo "cannot create gate temporary root under $gate_tmp_parent" >&2
  exit 1
}
gate_tmp=${gate_made%%	*}
gate_rest=${gate_made#*	}
gate_tmp_id=${gate_rest%%	*}
gate_run=${gate_rest#*	}
trap 'gatetmp remove "$gate_tmp" "$gate_tmp_id" "$gate_run" || exit 1' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
TMPDIR=$gate_tmp
export TMPDIR

stages_run=0
utc() { date -u +%Y-%m-%dT%H:%M:%SZ; }
sums() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
# THE HAND-OVER STAGES' PROGRAM IS test/handover, BUILT BY THIS GATE: once, the first time a
# stage needs it, by go build from this checkout into a fresh name below
# gate_tmp (mode=checkout); or the prebuilt copy AII_HANDOVER names (this
# suite's fixtures; mode=prebuilt). The stage scripts exec it, so its exit
# reaches the gate as it is (go run would make every failure 1).
# The evidence log gets "tool handover mode=M sha256=X", the
# digest of the file's contents read through standard input, exactly 64
# lowercase hex digits or the gate stops: the one record of which program
# the stages ran. Between that digest and the stage's
# exec, the built program sits in gate_tmp, which gatetmp make leaves the
# caller's and 0755, as the caller's own file: in a real gate only root can
# replace or change it. A prebuilt copy is where AII_HANDOVER names, and is
# as safe as that folder.
handover_tool=${AII_HANDOVER:-}
handover_mode=prebuilt
[ -n "$handover_tool" ] || handover_mode=checkout
handover_ready=
handover_ready() {
  [ -z "$handover_ready" ] || return 0
  if [ "$handover_mode" = checkout ]; then
    handover_tool=$(gatetmp name "$gate_tmp" handover) || return 1
    "$GO" build -o "$handover_tool" ./test/handover || { echo "gate: test/handover could not be built" >&2; return 1; }
  fi
  handover_sum=$(sums < "$handover_tool") || { echo "gate: the digest of test/handover could not be read" >&2; return 1; }
  handover_sum=${handover_sum%% *}
  case $handover_sum in
    *[!0-9a-f]* | '') echo "gate: the digest of test/handover is '$handover_sum'" >&2; return 1 ;;
  esac
  [ "${#handover_sum}" = 64 ] || { echo "gate: the digest of test/handover is '$handover_sum', not 64 hex digits" >&2; return 1; }
  if [ -n "$EVIDENCE_DIR" ]; then
    printf 'tool handover mode=%s sha256=%s\n' "$handover_mode" "$handover_sum" >> "$EVIDENCE_DIR/gate.log" || { echo "evidence: the handover tool line could not be written" >&2; return 1; }
  fi
  handover_ready=1
}
# THE RACE RUNNER'S DECISIONS ARE test/scopedecide's, BUILT BY THIS GATE AS
# test/handover IS: once, the
# first time a runner needs it, by go build from this checkout into a fresh
# name below gate_tmp (mode=checkout); or the prebuilt copy AII_SCOPEDECIDE
# names (this suite's fixtures; mode=prebuilt). Every runner this gate
# starts is handed it as AII_SCOPEDECIDE, and hands it on to each child
# scope, so every decision of the gate's scopes is made by the same bytes.
# The evidence log gets "tool scopedecide mode=M sha256=X", read and checked
# as the handover line is. gate_tmp stays until the gate's EXIT trap, so the
# weights read after the scopes are made by the same copy.
scopedecide_tool=${AII_SCOPEDECIDE:-}
scopedecide_mode=prebuilt
[ -n "$scopedecide_tool" ] || scopedecide_mode=checkout
scopedecide_ready=
scopedecide_ready() {
  [ -z "$scopedecide_ready" ] || return 0
  if [ "$scopedecide_mode" = checkout ]; then
    scopedecide_tool=$(gatetmp name "$gate_tmp" scopedecide) || return 1
    "$GO" build -o "$scopedecide_tool" ./test/scopedecide || { echo "gate: test/scopedecide could not be built" >&2; return 1; }
  fi
  scopedecide_sum=$(sums < "$scopedecide_tool") || { echo "gate: the digest of test/scopedecide could not be read" >&2; return 1; }
  scopedecide_sum=${scopedecide_sum%% *}
  case $scopedecide_sum in
    *[!0-9a-f]* | '') echo "gate: the digest of test/scopedecide is '$scopedecide_sum'" >&2; return 1 ;;
  esac
  [ "${#scopedecide_sum}" = 64 ] || { echo "gate: the digest of test/scopedecide is '$scopedecide_sum', not 64 hex digits" >&2; return 1; }
  if [ -n "$EVIDENCE_DIR" ]; then
    printf 'tool scopedecide mode=%s sha256=%s\n' "$scopedecide_mode" "$scopedecide_sum" >> "$EVIDENCE_DIR/gate.log" || { echo "evidence: the scopedecide tool line could not be written" >&2; return 1; }
  fi
  scopedecide_ready=1
}
source_tree() {
  # A fresh unused name below gate_tmp, which goes with it.
  source_index=$(gatetmp name "$gate_tmp" index) || return 1
  GIT_INDEX_FILE=$source_index git read-tree HEAD >/dev/null &&
    GIT_INDEX_FILE=$source_index git add -A -- . >/dev/null &&
    GIT_INDEX_FILE=$source_index git write-tree
}
TREE=$(source_tree) || { echo "cannot identify gate source tree" >&2; exit 1; }

if [ -n "$EVIDENCE_DIR" ]; then
  mkdir -p "$EVIDENCE_DIR"
  # ONE GATE, ONE RECORD. A directory that already holds evidence is
  # another gate's (or this one's last run): appending would interleave
  # two logs and seal the mixture as one verdict.
  if [ -n "$(ls -A "$EVIDENCE_DIR" 2>/dev/null)" ]; then
    echo "EVIDENCE_DIR $EVIDENCE_DIR is not empty — every gate gets its own directory (mktemp -d)" >&2
    exit 1
  fi
  dirty=no; [ -z "$(git status --porcelain 2>/dev/null)" ] || dirty=yes
  # scope says what this receipt covers: full, or the one stage GATE_ONLY
  # named. A one-stage PASS is evidence of that stage, never of the gate.
  printf 'gate commit=%s tree=%s dirty=%s go="%s" toolchain=%s asked=%s host=%s mode=%s scope=%s started=%s\n' \
    "$(git rev-parse HEAD 2>/dev/null || echo unknown)" "$TREE" "$dirty" "$("$GO" version 2>/dev/null || echo unknown)" "$GO" "$GO_ASKED" "$(hostname)" "$gate_mode" "${ONLY:-full}" "$(utc)" \
    | tee -a "$EVIDENCE_DIR/gate.log"
  # THE ONE RECORD OF WHICH TOOL RAN: "tool gatetmp
  # mode=M exe=PCT sha256=X source=Y path=PCT", the mode first at a fixed
  # place, each path percent-encoded, written by gatetmp self alone. What
  # it proves: mode=checkout, built from this checkout by go run of
  # ./test/gatetmp; or mode=prebuilt, the copy exe names (AII_GATETMP), whose
  # embedded main.go a release gate has matched to this checkout's. It pins
  # neither the binary's other bytes nor its toolchain or golang.org/x/sys.
  printf 'tool gatetmp %s\n' "$gate_tool" >> "$EVIDENCE_DIR/gate.log" || { echo "evidence: the tool line could not be written" >&2; exit 1; }
elif [ "$gate_mode" = release ]; then
  printf 'gate commit=%s tree=%s mode=release scope=%s\n' "$(git rev-parse HEAD)" "$TREE" "${ONLY:-full}"
fi

seal() { ./test/evidence-seal.sh "$EVIDENCE_DIR" >/dev/null; }
# A failed gate is a record as much as a passed one, and it is sealed the
# same way; a seal that cannot be made leaves no verdict standing.
fail() {
  together_settle || true
  echo GATE_RESULT_FAIL
  if [ -n "$EVIDENCE_DIR" ]; then
    echo "verdict=FAIL ended=$(utc)" >> "$EVIDENCE_DIR/gate.log"
    seal || echo "evidence could not be sealed" >&2
  fi
  exit 1
}

marker_stat() {
  if stat -c '%u' / >/dev/null 2>&1; then
    stat -c 'owner=%u:%g(%U:%G) mode=%a(%A) mtime="%y" ctime="%z"' "$1" 2>/dev/null ||
      echo 'owner=unreadable mode=unreadable mtime=unreadable ctime=unreadable'
  else
    stat -f 'owner=%u:%g(%Su:%Sg) mode=%Lp(%Sp) mtime="%Sm" ctime="%Sc"' "$1" 2>/dev/null ||
      echo 'owner=unreadable mode=unreadable mtime=unreadable ctime=unreadable'
  fi
}
record_one_vcs_marker() {
  marker_when=$1; marker_path=$2
  if [ -e "$marker_path" ] || [ -L "$marker_path" ]; then
    marker_line="vcs-marker when=$marker_when path=$marker_path state=present $(marker_stat "$marker_path")"
  else
    marker_line="vcs-marker when=$marker_when path=$marker_path state=absent"
  fi
  if [ -n "$EVIDENCE_DIR" ]; then
    if ! printf '%s\n' "$marker_line" >> "$EVIDENCE_DIR/vcs-markers.log"; then
      echo "evidence: could not write $EVIDENCE_DIR/vcs-markers.log" >&2
      return 1
    fi
  fi
  return 0
}
vcs_ancestor_hit=
record_vcs_markers() {
  marker_when=$1
  vcs_ancestor_hit=
  seen_tmp_git=no
  marker_rc=0
  marker_dir=$gate_tmp
  while :; do
    marker_candidate="${marker_dir%/}/.git"
    [ "$marker_dir" = / ] && marker_candidate="/.git"
    [ "$marker_candidate" = /tmp/.git ] && seen_tmp_git=yes
    if [ -e "$marker_candidate" ] || [ -L "$marker_candidate" ]; then
      [ -n "$vcs_ancestor_hit" ] || vcs_ancestor_hit=$marker_candidate
    fi
    record_one_vcs_marker "$marker_when" "$marker_candidate" || marker_rc=1
    [ "$marker_dir" = / ] && break
    marker_dir=$(dirname "$marker_dir")
  done
  if [ "$seen_tmp_git" != yes ]; then
    record_one_vcs_marker "$marker_when" /tmp/.git || marker_rc=1
  fi
  return "$marker_rc"
}

# stage NAME CMD...: runs one stage, retaining its log when asked. On
# failure the tail is shown (the suite shows its FAIL context) and the
# gate ends. The stage line is written to gate.log in evidence mode.
context() { if grep -q '^--- FAIL' "$1"; then grep -B2 -A40 '^--- FAIL' "$1"; else tail -40 "$1"; fi; }
# A STAGE STARTS WITH DESCRIPTORS 3 TO 9 CLOSED. The gate's caller
# may hold a host lock on a descriptor it hands down: a slot runner takes its
# slot with flock on descriptor 8 and then runs this script in its place.
# This shell keeps that descriptor to its end, through the record and the
# seal; each stage is dispatched with 3 to 9 closed, so no program a stage
# starts, nor one a test leaves running past the gate, holds a lock its
# caller took on one of them (test/gate_stage_descriptor_linux_test.go).
# While a stage runs, sh keeps copies of what its dispatch closed, above 9
# and closed when a program starts: a subshell forked from this shell that
# starts no program keeps them for as long as it runs. A descriptor above 9
# that the caller hands down is not closed: sh names only 0 to 9, and the
# gate opens none of its own for a stage.
stage() {
  name=$1; shift
  if [ -n "$ONLY" ] && [ "$ONLY" != "$name" ]; then return 0; fi
  # Its begin is recorded before the stage starts, and its end below only
  # once it has returned 0 (a failure calls fail, which exits first); gatetmp
  # records them for the handing stages alone.
  gatetmp stage-begin "$gate_tmp" "$gate_run" "$name" || fail
  stages_run=$((stages_run + 1))
  start=$(utc)
  if [ -n "$EVIDENCE_DIR" ]; then
    log="$EVIDENCE_DIR/$name.log"
    stage_log=$log
    "$@" > "$log" 2>&1 3>&- 4>&- 5>&- 6>&- 7>&- 8>&- 9>&-; rc=$?
    printf 'stage=%s start=%s end=%s exit=%s log=%s\n' "$name" "$start" "$(utc)" "$rc" "$name.log" | tee -a "$EVIDENCE_DIR/gate.log"
    if [ "$rc" != 0 ]; then
      if grep -q 'error obtaining VCS status' "$log" 2>/dev/null; then
        record_vcs_markers "vcs-failure:$name" || echo "evidence: post-failure VCS marker snapshot could not be written for $name" >&2
      fi
      echo "=== $name failed; context ==="
      context "$log"
      fail
    fi
  else
    if [ "$name" = suite ]; then
      # beside prints a log in a 0700 folder of its own beside gate_tmp, and
      # that folder's identity, tab-separated.
      suite_made=$(gatetmp beside "$gate_tmp_parent" suite) || fail
      suitelog=${suite_made%%	*}
      suitelog_id=${suite_made#*	}
      stage_log=$suitelog
      "$@" > "$suitelog" 2>&1 3>&- 4>&- 5>&- 6>&- 7>&- 8>&- 9>&- || {
        echo "=== suite failure, full context (2026-08-30: the old grep kept only summary lines and rm'd the log — every flake arrived messageless) ==="
        context "$suitelog"
        echo "=== full suite log kept at: $suitelog ==="
        fail; }
      gatetmp drop "$suitelog" "$suitelog_id" || fail
    else
      stage_log=
      "$@" 3>&- 4>&- 5>&- 6>&- 7>&- 8>&- 9>&- || { echo "=== $name failed ==="; fail; }
    fi
  fi
  gatetmp stage-end "$gate_tmp" "$gate_run" "$name" || fail
}

run_matrix() {
  matrixfail=0
  for row in $ROWS; do
    CGO_ENABLED=0 GOOS=${row%/*} GOARCH=${row#*/} "$GO" build ./... || { echo "MATRIX FAIL: $row"; matrixfail=1; }
  done
  CGO_ENABLED=0 GOOS=ios GOARCH=arm64 "$GO" build ./internal/... ./mobile/... || { echo "MATRIX FAIL: ios/arm64"; matrixfail=1; }
  test "$matrixfail" = 0
}
run_packaging() {
  # Without evidence, a fresh folder below gate_tmp, which goes with it.
  if [ -n "$EVIDENCE_DIR" ]; then out="$EVIDENCE_DIR/packaging"; mkdir -p "$out" || return 1; else out=$(gatetmp dir "$gate_tmp" packaging) || return 1; fi
  OUT="$out" GO=$GO sh packaging/build-all.sh || { tail -20 "$out/build.log" 2>/dev/null; return 1; }
}
# Public runs can skip the guard. Release runs resolve its input before
# starting any stage and verify its verdict in the current stage output.
private_terms_ready() {
  f=${AII_PRIVATE_TERMS:-}
  not=", so TestNoPrivateTermInTheTree would skip"
  if [ -z "$f" ]; then
    echo "scope: AII_PRIVATE_TERMS is unset$not: set it to a readable private-terms file" >&2
    return 1
  fi
  if [ ! -e "$f" ]; then
    echo "scope: AII_PRIVATE_TERMS=$f does not exist$not" >&2
    return 1
  fi
  if [ ! -f "$f" ]; then
    echo "scope: AII_PRIVATE_TERMS=$f is not a regular file$not" >&2
    return 1
  fi
  if [ ! -r "$f" ] || ! ( : < "$f" ) 2>/dev/null; then
    echo "scope: AII_PRIVATE_TERMS=$f is not readable$not" >&2
    return 1
  fi
  if [ ! -s "$f" ]; then
    echo "release: AII_PRIVATE_TERMS is empty" >&2
    return 1
  fi
  abs_dir=$(CDPATH= cd -P -- "$(dirname -- "$f")" 2>/dev/null && pwd -P) || {
    echo "scope: AII_PRIVATE_TERMS=$f parent directory cannot be entered$not" >&2
    return 1
  }
  export AII_PRIVATE_TERMS="$abs_dir/$(basename -- "$f")"
}
private_terms_checked() {
  if grep -Eq '^(--- SKIP: TestNoPrivateTermInTheTree |SKIPPED github\.com/aiii-dot-id/aii-os/test TestNoPrivateTermInTheTree:)' "$1"; then
    echo "scope: TestNoPrivateTermInTheTree skipped despite AII_PRIVATE_TERMS=$AII_PRIVATE_TERMS" >&2
    return 1
  fi
  if grep -Eq '^--- FAIL: TestNoPrivateTermInTheTree ' "$1"; then
    echo "scope: TestNoPrivateTermInTheTree recorded FAIL" >&2
    return 1
  fi
  if ! grep -Eq '^--- PASS: TestNoPrivateTermInTheTree \([0-9]+([.][0-9]+)?s\)$' "$1"; then
    echo "scope: TestNoPrivateTermInTheTree did not record PASS in $1" >&2
    return 1
  fi
}
# scope_parallel: every scope but browser. gatetmp scope hands it this gate's
# unprivileged record, as one argument, only in a full Linux gate as root,
# and refuses before the scope starts if that record is not whole.
scope_parallel() {
  scopedecide_ready || return 1
  gatetmp scope "$gate_tmp" "$ONLY" "$unprivileged_record" -- env AII_GO="$GO" AII_SCOPEDECIDE="$scopedecide_tool" ./test/run_race_scope.sh parallel
}
run_scope() {
  if [ "$gate_mode" = public ]; then
    scope_parallel
    return $?
  fi
  if [ -n "$EVIDENCE_DIR" ]; then
    scope_parallel
    rc=$?
    if [ "$rc" = 0 ] && ! private_terms_checked "$EVIDENCE_DIR/scope.log"; then rc=1; fi
    return "$rc"
  fi
  scope_out=$(gatetmp file "$gate_tmp" scope-out) || return 1
  scope_parallel > "$scope_out" 2>&1
  rc=$?
  cat "$scope_out"
  if [ "$rc" = 0 ] && ! private_terms_checked "$scope_out"; then rc=1; fi
  return "$rc"
}
# THE BROWSER STAGE DRIVES WEBKIT TOO. WebKit is
# Safari's engine and the iPhone shell's; the rig drives Playwright's build
# of it only when AII_PLAYWRIGHT_DIR names a folder holding playwright-core
# and an installed WebKit build (internal/browsertest, findWebKit), and an
# engine it cannot find is logged, not failed. Three tests failed on WebKit
# alone for a release while every gate passed, because no gate set it. So a
# gate without a WebKit build refuses this stage, naming what it lacks; the
# folder is the caller's to name.
webkit_ready() {
  d=${AII_PLAYWRIGHT_DIR:-}
  not=", so WebKit would not be driven"
  if [ -z "$d" ]; then
    echo "browser: AII_PLAYWRIGHT_DIR is unset$not: set it to a folder holding node_modules/playwright-core and browsers/webkit-*" >&2
    return 1
  fi
  # Absolute, and handed on: the shards run in their packages' folders, where
  # a relative path names nothing.
  abs=$(cd "$d" 2>/dev/null && pwd -P) || { echo "browser: AII_PLAYWRIGHT_DIR=$d is not a folder this gate can enter$not" >&2; return 1; }
  d=$abs
  command -v node >/dev/null 2>&1 || { echo "browser: node is not on PATH$not" >&2; return 1; }
  [ -f "$d/node_modules/playwright-core/package.json" ] || { echo "browser: $d holds no node_modules/playwright-core$not" >&2; return 1; }
  installed=no
  for f in "$d"/browsers/webkit-*/INSTALLATION_COMPLETE; do
    [ -f "$f" ] && installed=yes
  done
  [ "$installed" = yes ] || { echo "browser: $d holds no installed WebKit build (browsers/webkit-*/INSTALLATION_COMPLETE)$not" >&2; return 1; }
  # The engine selector, read as browsertest.Allowed reads it: blanks and
  # commas alone admit every engine; any name narrows it to those named.
  named=$(printf '%s' "${AII_BROWSER_ENGINES:-}" | tr ', \t' '\n\n\n' | sed '/^$/d')
  if [ -n "$named" ] && ! printf '%s\n' "$named" | grep -qx webkit-playwright; then
    echo "browser: AII_BROWSER_ENGINES=$AII_BROWSER_ENGINES leaves out webkit-playwright$not" >&2
    return 1
  fi
  # The launcher keeps a PLAYWRIGHT_BROWSERS_PATH it inherits
  # (webkit-playwright.mjs), so the browsers this check read are the ones it
  # is given: another install cannot earn the count below.
  export AII_PLAYWRIGHT_DIR="$d" PLAYWRIGHT_BROWSERS_PATH="$d/browsers"
}
# The files can be there and the engine still not start. So the stage also
# holds the runner to its count of engine subtests that passed: none for
# Chrome, Firefox or WebKit is a failure.
# The count only adds one: a runner that failed has failed, whatever any
# shard's count says.
run_browser() {
  case "${AII_BROWSER_NETNS:-require}" in
    require) ;;
    *)
      echo "gate: AII_BROWSER_NETNS=${AII_BROWSER_NETNS} is refused; the gate requires isolated browser network namespaces" >&2
      return 1
      ;;
  esac
  webkit_ready || return 1
  scopedecide_ready || return 1
  browser_out=$(gatetmp file "$gate_tmp" browser-out) || return 1
  AII_BROWSER_NETNS=require AII_GO=$GO AII_SCOPEDECIDE=$scopedecide_tool ./test/run_race_scope.sh browser > "$browser_out" 2>&1
  rc=$?
  cat "$browser_out"
  if [ "$rc" = 0 ] && ! engine_counts "$browser_out"; then rc=1; fi
  return "$rc"
}
# engine_counts LOG: the runner's last engine line in LOG, taken whole, gives
# Chrome, Firefox and WebKit each a positive count. One line answers for all
# three: a count on an earlier line does not stand in for a later line that
# lacks it.
engine_counts() {
  line=$(grep '^race scope browser: engine subtests passed: ' "$1" | tail -1)
  [ -n "$line" ] || { echo "browser: no engine line from the runner, so no engine was shown driven" >&2; return 1; }
  for e in blink-chrome gecko-firefox webkit-playwright; do
    n=$(printf '%s\n' "$line" | sed -n "s/^.*[:,] $e \([0-9][0-9]*\)\(,.*\)\{0,1\}\$/\1/p")
    case $n in
      [1-9]*) ;;
      *) absent="not on the runner's last engine line" # PF1: an apostrophe inside "${n:-...}" does not parse in bash
         echo "browser: no $e subtest passed (${n:-$absent}), so $e was not driven" >&2; return 1 ;;
    esac
  done
}
# THE LINUX WALL IS PROVED AS THE ACCOUNT IT IS BUILT FOR. The gate runs as root, and run as root the shell is not walled
# (the operator's ruling), so the wall's tests skip there and no gate had
# proved the wall. This stage builds internal/tools' test binary and runs
# its wall tests (TestOnLinux*, internal/tools/shell_wall_linux_test.go) as
# nobody through setpriv, in a private folder, with AII_REQUIRE_SHELL_WALL
# set so that being root is a failure, not a skip. It fails on a non-zero
# exit, on any skip among them, and on fewer passes than the tests the
# source names. No account is made: nobody exists on every Linux host.
# test/run_wall.sh is the stage.
run_wall() { handover_ready && AII_GO=$GO AII_HANDOVER=$handover_tool ./test/run_wall.sh; }
# THE PERMISSION-SENSITIVE TESTS OUTSIDE THE WALL RUN AS NOBODY TOO
# . The gate runs as root, where 0000/0500
# modes still allow read/write/unlink, so those tests skip in scope. This stage
# builds the 8 target package test binaries as root and runs the 26 top-level
# tests / 30 census entries in test/unprivileged_tests.txt as nobody (65534)
# through setpriv under the gate's own TMPDIR, failing closed on any non-zero
# binary or test2json exit, any skip, or any missing named pass.
# THE UNPRIVILEGED STAGE'S RECORD ANSWERS A RELEASE-CRITICAL SKIP AS ROOT
# . The stage runs before the scope; its output is kept in a
# record that gatetmp makes in gate_tmp, and then shown. A failed stage ends
# the gate before the scope, so the scope only ever follows a stage that
# returned 0; gatetmp scope hands it the record only in a full Linux gate
# as root, and only a record that holds the stage's closing line. There a
# release-critical test that skipped as root is answered only by this
# stage's PASS of the same package and test (test/skipreport -answered).
unprivileged_record=
run_unprivileged() {
  unprivileged_record=$(gatetmp file "$gate_tmp" unprivileged-record) || return 1
  handover_ready || return 1
  env -u AII_UNPRIVILEGED_TESTS AII_GO=$GO AII_HANDOVER=$handover_tool ./test/run_unprivileged.sh > "$unprivileged_record" 2>&1
  ur_rc=$?
  cat "$unprivileged_record" || return 1
  return "$ur_rc"
}
# The reference runner owns its children. Wait asynchronously so a signal to
# this gate can reach that owner immediately, then wait for its cleanup before
# stage records failure or seals the evidence. Forward TERM even for INT: a
# POSIX shell's background command can inherit INT ignored.
stop_reference() {
  reference_status=$1
  trap '' HUP INT TERM
  kill -TERM "$reference_pid" 2>/dev/null || true
  wait "$reference_pid" 2>/dev/null || true
}
run_reference() {
  reference_status=0
  scopedecide_ready || return 1
  AII_GO=$GO AII_SCOPEDECIDE=$scopedecide_tool ./test/run_race_scope.sh reference &
  reference_pid=$!
  trap 'stop_reference 129' HUP
  trap 'stop_reference 130' INT
  trap 'stop_reference 143' TERM
  wait "$reference_pid"; reference_rc=$?
  # The gate's own traps again, not the shell's defaults.
  trap 'exit 129' HUP
  trap 'exit 130' INT
  trap 'exit 143' TERM
  [ "$reference_status" = 0 ] || return "$reference_status"
  if [ "$gate_mode" = release ] && [ "$reference_rc" = 0 ]; then
    if [ -z "${stage_log:-}" ] || [ ! -f "$stage_log" ]; then
      echo "suite: no stage log available to verify TestNoPrivateTermInTheTree PASS" >&2
      return 1
    fi
    private_terms_checked "$stage_log" || return 1
  fi
  return "$reference_rc"
}
run_sdkcompat() { AII_GO=$GO ./test/run_sdk_compat.sh; }
gofmt_clean() {
  # A gofmt that is not there prints nothing, which used to read as clean.
  fmt_tool="$(dirname "$GO")/gofmt"
  [ -x "$fmt_tool" ] || { echo "gofmt not found beside $GO" >&2; return 1; }
  out=$("$fmt_tool" -l . 2>&1) || return 1
  test -z "$out" || { echo "$out"; return 1; }
}
run_crossvet_wrapped() { AII_GO=$GO ./test/run_crossvet.sh; }
run_deadcode_wrapped() { AII_GO=$GO ./test/run_deadcode.sh; }
run_staticcheck_wrapped() { AII_GO=$GO ./test/run_staticcheck.sh; }

# THE STAGES THAT ONLY READ THE TREE RUN TOGETHER, in a full gate. sdkcompat,
# matrix, staticcheck, crossvet, deadcode and android build and read; none reads what
# another wrote, and none writes into the checkout. One after another, after
# the scope, they were 236 s of a 653 s gate (2026-10-13, the build host);
# the landing chain's pre-flight had by then run four of them together on
# every landing, in 89 s at the median of thirteen. From 2026-10-13 to
# 2026-11-03 they ran BEFORE the scope, as a block the scope waited for:
# 118 s at the median of 59 gates, in which no gate ever failed in them
# first. They now START before the scope and are SETTLED after it: the
# scope's shards and these six share the host (32 cores; the scope's tail
# runs six or fewer processes), and a tree that does not vet on Windows is
# still said, at the end rather than the start, by the same read lines.
#
# Each is a job of its own with its own log. EVERY ONE IS WAITED FOR AND
# READ: the first to fail does not hide a second, and nothing is left
# running to write into a record already sealed. Their lines are written
# when all have ended, in the order they are listed here, each with the
# times it really ran. packaging stays last and alone: it writes a resource
# file beside each command it builds, where these would read it half made.
#
# A gate that is itself ended from outside does not end them (this shell
# has no job control, and never ended the stage it was running either):
# they run to their own ends, the longest a minute and a half, into a
# record that has no verdict and is never sealed.
together_stages="sdkcompat matrix staticcheck crossvet deadcode android"
together_pids=
# The self-test's two stand-ins: each ends well only once it has seen the
# other begin, so two that ran one after the other fail here. The second
# listed ends a second after the first: a gate that waited for the first
# alone would read the second's record before it is written.
# selftest_stray NAME: a stand-in whose child outlives its stage
# (test/gate_stage_descriptor_linux_test.go). It reads whether the caller's
# lock is held now, by an acquisition of its own that does not wait (held
# only on flock's contention exit, 75; any other failure an error), and
# leaves a child that beats while its keep file stands, a minute at most.
# The child is a program of its own, a shell this one starts, as whatever a
# test leaves running is. A subshell forked from this shell, which starts no
# program, would also keep the copies sh saves of the descriptors a stage is
# dispatched without; those are closed only when a program starts.
selftest_stray() {
  st_lock=$AII_GATE_SELFTEST_DIR/caller.lock
  if [ ! -f "$st_lock" ]; then echo error; else
    flock -n -E 75 "$st_lock" true; st_rc=$?
    case $st_rc in 0) echo free ;; 75) echo held ;; *) echo error ;; esac
  fi > "$AII_GATE_SELFTEST_DIR/during-$1"
  : > "$AII_GATE_SELFTEST_DIR/keep-$1"
  sh -c 'n=0; while [ -e "$1" ] && [ $n -lt 600 ]; do : > "$2"; sleep 0.1; n=$((n+1)); done' selftest-stray-child \
    "$AII_GATE_SELFTEST_DIR/keep-$1" "$AII_GATE_SELFTEST_DIR/beat-$1" < /dev/null > /dev/null 2>&1 &
}
selftest_beside() {
  # Named by AII_GATE_SELFTEST_STRAY, this one leaves a child running past its own end.
  [ "${AII_GATE_SELFTEST_STRAY:-}" != "$1" ] || selftest_stray "$1"
  : > "$AII_GATE_SELFTEST_DIR/$1"; n=0
  until [ -e "$AII_GATE_SELFTEST_DIR/$2" ] || [ $n -ge 300 ]; do sleep 0.1; n=$((n+1)); done
  [ -e "$AII_GATE_SELFTEST_DIR/$2" ] || { echo "$1 never saw $2 begin"; return 1; }
  [ "$1" != right ] || sleep 1
  echo "$1 ran beside $2"
  [ "${AII_GATE_SELFTEST_FAILS:-}" != "$1" ] || return 3
}
together_stage() {
  case $1 in
    # A plugin the SDK built, from the commit test/sdk-compat.rev pins, run
    # in a real App: the one stage that holds the kit and this host to each
    # other.
    sdkcompat) run_sdkcompat ;;
    matrix) run_matrix ;;
    # STATICCHECK, the cross-GOOS vet and the dead-code count: their
    # definitions live in the repo (test/run_staticcheck.sh,
    # test/run_crossvet.sh, test/run_deadcode.sh), pinned with the tree.
    staticcheck) run_staticcheck_wrapped ;;
    crossvet) run_crossvet_wrapped ;;
    deadcode) run_deadcode_wrapped ;;
    # The Android shell built against this tree's binding, and its unit
    # tests (test/run_android_shell.sh): in a temporary directory, never in
    # the checkout.
    android) AII_GO=$GO AII_BIND_REQUIRE_OFFLINE=1 ./test/run_android_shell.sh ;;
    selftest-left) selftest_beside left right ;;
    selftest-right) selftest_beside right left ;;
    *) echo "no stage $1 runs together with the others" >&2; return 1 ;;
  esac
}
together_start() {
  if [ -n "$EVIDENCE_DIR" ]; then together_dir=$EVIDENCE_DIR; else together_dir=$(gatetmp dir "$gate_tmp" together) || return 1; fi
  together_records=$(gatetmp dir "$gate_tmp" together-records) || return 1
  for name in $together_stages; do
    (
      start=$(utc)
      together_stage "$name" > "$together_dir/$name.log" 2>&1 3>&- 4>&- 5>&- 6>&- 7>&- 8>&- 9>&-; rc=$?
      printf '%s %s %s\n' "$start" "$(utc)" "$rc" > "$together_records/$name"
    ) &
    together_pids="$together_pids $!"
  done
}
# together_settle: wait for every one, write its line, show what a failed one
# said. The status says whether all passed; ending the gate is the caller's.
# With none running it does nothing.
together_settle() {
  [ -n "$together_pids" ] || return 0
  for pid in $together_pids; do wait "$pid"; done
  together_pids=
  together_rc=0
  for name in $together_stages; do
    stages_run=$((stages_run + 1))
    # gatetmp record prints the stage's gate.log line from its record, and
    # exits 0 only for a whole record of exit 0: a stage that left no whole
    # record did not end as a stage ends, and its line says exit=127.
    if line=$(gatetmp record "$together_records" "$name"); then rc=0; else rc=1; fi
    if [ -n "$EVIDENCE_DIR" ]; then
      printf '%s\n' "$line" | tee -a "$EVIDENCE_DIR/gate.log"
      if [ "$rc" != 0 ]; then
        if grep -q 'error obtaining VCS status' "$together_dir/$name.log" 2>/dev/null; then
          record_vcs_markers "vcs-failure:$name" || echo "evidence: post-failure VCS marker snapshot could not be written for $name" >&2
        fi
        echo "=== $name failed; context ==="
        context "$together_dir/$name.log"
      fi
    else
      cat "$together_dir/$name.log"
      [ "$rc" = 0 ] || echo "=== $name failed ==="
    fi
    [ "$rc" = 0 ] || together_rc=1
  done
  return "$together_rc"
}

if [ "$gate_mode" = release ] && ! private_terms_ready; then
  [ -z "$EVIDENCE_DIR" ] || printf 'precheck=FAIL reason=private_terms_input\n' >> "$EVIDENCE_DIR/gate.log"
  fail
fi
if ! record_vcs_markers precheck; then
  echo "precheck refused: could not write VCS marker audit" >&2
  [ -z "$EVIDENCE_DIR" ] || printf 'precheck=FAIL reason=vcs_marker_audit_write_failed\n' >> "$EVIDENCE_DIR/gate.log"
  fail
fi
if [ -n "$vcs_ancestor_hit" ]; then
  echo "precheck refused: ancestor VCS marker $vcs_ancestor_hit exists above gate temporary root $gate_tmp ($(marker_stat "$vcs_ancestor_hit"))" >&2
  [ -z "$EVIDENCE_DIR" ] || printf 'precheck=FAIL reason=ancestor_vcs_marker path=%s\n' "$vcs_ancestor_hit" >> "$EVIDENCE_DIR/gate.log"
  fail
fi

# The self-test stages exist only for this suite's own tests: one that
# passes and writes a known line, one that fails, one that holds the
# gate lock as a full gate does, for as long as the file it is told of
# stands (two minutes at most), and one that leaves a child running past
# its own end (test/gate_stage_descriptor_linux_test.go).
case "$ONLY" in selftest|selftest-fail)
  stage selftest sh -c 'echo gate-selftest'
  stage selftest-fail sh -c 'echo expected-failure; exit 3'
  ;;
selftest-together)
  together_stages="selftest-left selftest-right"
  together_start || fail
  together_settle || fail
  together_stages=
  ;;
selftest-stray)
  stage selftest-stray selftest_stray serial
  ;;
selftest-lock)
  stage selftest-lock sh -c 'echo gate-selftest-lock; n=0; while [ -n "${AII_GATE_SELFTEST_HOLD:-}" ] && [ -e "$AII_GATE_SELFTEST_HOLD" ] && [ $n -lt 1200 ]; do sleep 0.1; n=$((n+1)); done'
  ;;
esac

# THE COMMITS THIS GATE WOULD LET MAIN TAKE ARE THEIR AUTHORS' OWN. In this private tree each agent commits as itself; the
# operator's address is the identity of the public histories, written there
# by the release tooling, and here it would make a commit read as the
# operator's. On 2026-11-14 it was on eight admitted commits and on four
# already on main, past three readers: an author is not a line anyone reads,
# so the gate reads it. AII_OPERATOR_ADDRESS names the address, from outside
# the tree (the operator's name is a private term, so no tracked file outside
# docs/ may hold it); unset, the stage says it checked nothing, as the
# private-terms guard does. A landing does not rest on that: main's guard
# reads the same range at every move of main, with or without the variable
# (test/support/landing/main-guard.sh). The range is what main does not
# hold yet. What it finds is named by commit and field, never by the
# address: a gate log is shared.
check_authorship() {
  if [ -z "${AII_OPERATOR_ADDRESS:-}" ]; then
    echo "authorship: AII_OPERATOR_ADDRESS is unset, so nothing was checked"
    return 0
  fi
  # No main at all is a repository this gate cannot measure (a fixture, a
  # shallow clone), and it says so. A main that is there and shares no
  # history with HEAD, or a log that cannot be read, is refused: neither may
  # read as a clean range.
  if ! git rev-parse --verify --quiet refs/heads/main >/dev/null; then
    echo "authorship: this repository has no main to measure from, so nothing was checked"
    return 0
  fi
  if ! base=$(git merge-base HEAD refs/heads/main); then
    echo "authorship: HEAD shares no history with main, so what main would take cannot be read"
    return 1
  fi
  # WHAT "NONE" RESTS ON. The commits are counted by one walk, then the
  # authors and the committers are read as two lists by two more. Each line
  # is a hash and the rest of the line, so an address with a space in it
  # cannot move the other field. An address is compared without its case:
  # Operator@Example and operator@example are one mailbox. A comparison that
  # did not run, or that compared fewer lines than there are commits, is no
  # clean range.
  if ! count=$(git rev-list --count "$base..HEAD"); then
    echo "authorship: the commits since main $base could not be counted"
    return 1
  fi
  found=
  for field in author committer; do
    case $field in author) format='%h %ae' ;; *) format='%h %ce' ;; esac
    if ! list=$(git log --format="$format" "$base..HEAD"); then
      echo "authorship: the commits since main $base could not be read"
      return 1
    fi
    if ! got=$(printf '%s\n' "$list" | awk -v a="$AII_OPERATOR_ADDRESS" -v f="$field" '
      BEGIN { a = tolower(a) }
      NF { n++; if (tolower(substr($0, index($0, " ") + 1)) == a) w = w "\n" $1 " " f }
      END { printf "%d%s", n, w }'); then
      echo "authorship: who made the commits since main $base could not be compared"
      return 1
    fi
    compared=${got%%[!0-9]*}
    if [ "$compared" != "$count" ]; then
      echo "authorship: $count commits since main $base, but the comparison of their ${field}s read ${compared:-none}"
      return 1
    fi
    found=$found${got#"$compared"}
  done
  if [ -n "$found" ]; then
    echo "commits whose author or committer is the operator's address, which no commit of this tree carries:"
    printf '%s\n' "${found#?}"
    return 1
  fi
  echo "authorship: $count commits since main $(git rev-parse --short "$base"), none with the operator's address"
}
if [ -z "$ONLY" ] || [ "$ONLY" = browser ]; then
  case "${AII_BROWSER_NETNS:-require}" in
    require) ;;
    *)
      echo "gate: AII_BROWSER_NETNS=${AII_BROWSER_NETNS} is refused; the gate requires isolated browser network namespaces" >&2
      fail
      ;;
  esac
fi
stage authorship check_authorship
stage fmt gofmt_clean
check_diff() {
  git diff --check &&
    "$GO" run ./test/fnsize -base "${GATE_BASE:-refs/heads/main}" -tree "$TREE"
}
stage diffcheck check_diff
stage revertcheck ./test/no_silent_revert.sh
stage build "$GO" build ./...
# The untagged vet does not read./test/acceptance, which sits behind its
# build tag, so it is vetted under the tag too.
run_vet() {
  "$GO" vet ./... && "$GO" vet -tags acceptance ./test/acceptance
}
stage vet run_vet
# Before the scope, alone: it needs nothing the scope makes,
# and its record answers the scope's release-critical skips as root. Reached
# only when it returned 0: a failure, its clean-up's included, ends the gate.
stage unprivileged run_unprivileged
if [ -z "$ONLY" ]; then
  # Started here, settled after the scope: the six read-only stages run
  # beside the scope's shards (the scope's tail leaves most cores idle, and
  # these stages ended as a block about two minutes before it could begin;
  # measured over 59 gates, 2026-10-31 to 11-03, none of them ever failed
  # first). A failure among them still ends the gate: fail() settles them.
  together_start || fail
else
  for name in $together_stages; do stage "$name" together_stage "$name"; done
fi
# The host gate is the exact-once sharded scope: here every scope but the
# browser scope, which runs once the read-only stages are settled, below.
# Release/reference proof adds the unsharded suite explicitly with
# GATE_ONLY=suite against the same frozen tree; it is not a second automatic
# execution of every test.
if [ "$ONLY" = suite ]; then
  # 90m, not 45m: internal/app alone took 30m47s on 2026-09-29 (load 6, before
  # fresh stores stopped paying for their schema) and 26m14s after; on
  # 2026-10-28 (the 0.2.0 rehearsal's derived tree) 45m ran out with
  # 2318 of its 2367 tests done, their times summing to 2693 s. A limit that
  # the package meets with 13% to spare fails on a busy host with no test wrong.
  # Fully instrumented on purpose: the host gate's scopes leave the SQLite and
  # SLH-DSA libraries out of the race build (test/run_race_scope.sh); this lane
  # does not.
  stage suite run_reference
fi
# What this gate's scopes measured, as the weights file the runner deals from,
# kept beside their logs: the sharded scopes' from scope.log and the browser
# scope's from browser.log. Written
# after each of the two stages this gate ran, from the logs it wrote (its
# evidence folder starts empty), so a gate that ran one of them keeps what it
# measured, and a stage that ran without leaving its log fails the gate. The
# tree is frozen until the verdict, so test/shard_weights.txt is refreshed by
# a later commit that copies this one in, never by a gate.
ran() { [ -z "$ONLY" ] || [ "$ONLY" = "$1" ]; }
keep_weights() {
  [ -n "$EVIDENCE_DIR" ] || return 0
  for l in "$@"; do
    [ -f "$EVIDENCE_DIR/$l.log" ] || { echo "the $l stage ran but left no $l.log for the shard weights" >&2; fail; }
  done
  scopedecide_ready || fail
  case $# in
    1) AII_SCOPEDECIDE=$scopedecide_tool ./test/run_race_scope.sh weights "$EVIDENCE_DIR/$1.log" ;;
    *) AII_SCOPEDECIDE=$scopedecide_tool ./test/run_race_scope.sh weights "$EVIDENCE_DIR/$1.log" "$EVIDENCE_DIR/$2.log" ;;
  esac > "$EVIDENCE_DIR/shard_weights.txt" ||
    { echo "the $* stage logs yield no shard weights" >&2; fail; }
}
stage scope run_scope
! ran scope || keep_weights scope
[ -n "$ONLY" ] || together_settle || fail
# THE TESTS THAT DRIVE A BROWSER RUN LAST AND ALONE: after the scope, and
# after every read-only stage has been waited for just above, so nothing
# else of this gate is loading the machine while a page is waited on
# (test/run_race_scope.sh, run_browser). Settled first, here, by
# construction: a stage started before the scope can outlast it.
stage browser run_browser
if [ -z "$ONLY" ]; then keep_weights scope browser; elif ran browser; then keep_weights browser; fi
stage wall run_wall
stage packaging run_packaging

[ "$stages_run" -gt 0 ] || { echo "unknown GATE_ONLY stage: $ONLY" >&2; fail; }
END_TREE=$(source_tree) || { echo "cannot re-identify gate source tree" >&2; fail; }
[ "$END_TREE" = "$TREE" ] || { echo "source tree changed during gate: $TREE -> $END_TREE" >&2; fail; }

if [ -n "$EVIDENCE_DIR" ]; then
  echo "verdict=PASS ended=$(utc)" >> "$EVIDENCE_DIR/gate.log"
  # An unsealed PASS is not a PASS: the record is the verdict.
  if ! seal; then
    echo "evidence could not be sealed" >&2
    echo "verdict=FAIL ended=$(utc) (unsealed)" >> "$EVIDENCE_DIR/gate.log"
    echo GATE_RESULT_FAIL
    exit 1
  fi
fi
echo GATE_RESULT_PASS
