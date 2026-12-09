#!/bin/sh
# test/run_unprivileged.sh — the gate's ordinary-account Linux stage
# test outside the wall stage that skips under root (the tests named in
# test/unprivileged_tests.txt) as nobody (UID 65534 / GID 65534) via setpriv,
# using the gate's own TMPDIR. The whole stage, from its folder's making to
# stage folder, hand-over, worker's entry and clean-up as the wall's, with the
# plan and the per-package verdicts of test/unprivileged_verify.py.
#
# The checked-in inventory is always used unless an explicit --manifest PATH
# is passed by a standalone harness test. That is the only word this
# launcher takes; any other refuses here, before the stage starts, so no
# caller sets the verifier or the toolchain through it, and
# no environment variable can substitute or shrink the inventory. AII_GO is
# the toolchain the gate resolved.
#
# AII_HANDOVER is the program, built by the gate from this checkout or a
# prebuilt copy (this suite's fixtures); the gate's evidence log alone says
# script prints no mode and builds nothing: it only execs the program, so its
# exit is the stage's, and without it there is no stage.
set -u
unset CDPATH
GO=${AII_GO:-go}
script_parent=$(dirname -- "$0") || exit 1
SCRIPT_DIR=$(CDPATH= cd -P -- "$script_parent" && pwd -P) || exit 1
MANIFEST="$SCRIPT_DIR/unprivileged_tests.txt"
while [ $# -gt 0 ]; do
  case "$1" in
    --manifest)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "unprivileged: --manifest requires a path" >&2; exit 2; }
      MANIFEST=$2
      shift 2
      ;;
    *)
      echo "unprivileged: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done
[ -n "${AII_HANDOVER:-}" ] || { echo "unprivileged: AII_HANDOVER is not set: the gate builds test/handover and names it" >&2; exit 2; }
# item 2(b)).
case $AII_HANDOVER in
  /*) ;;
  *) echo "unprivileged: AII_HANDOVER names '$AII_HANDOVER', not an absolute path" >&2; exit 2 ;;
esac
exec "$AII_HANDOVER" unprivileged -go "$GO" -manifest "$MANIFEST" -verifier "$SCRIPT_DIR/unprivileged_verify.py"
