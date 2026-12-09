#!/bin/sh
# test/run_wall.sh — the gate's wall stage (B8): the Linux shell wall's tests
# (TestOnLinux* in internal/tools) run as nobody through setpriv, in a
# private folder, with AII_REQUIRE_SHELL_WALL=1, under which running as root
# fails instead of skipping. The whole stage, from the folder's making to its
# removal, is test/handover's, mode wall: it holds the folder
# open throughout, hands home over by one chown, lets the worker check and
# empty its own home, and removes nothing by a name that is not the folder
# made. AII_GO is the toolchain the gate resolved.
#
# AII_HANDOVER is the program, built by the gate from this checkout or a
# prebuilt copy (this suite's fixtures); the gate's evidence log says which,
# with its digest. This script only execs it,
# so its exit is the stage's exit; without it there is no stage.
set -u
GO=${AII_GO:-go}
[ -n "${AII_HANDOVER:-}" ] || { echo "wall: AII_HANDOVER is not set: the gate builds test/handover and names it" >&2; exit 2; }
# The program is named by its absolute path, never looked up on PATH.
case $AII_HANDOVER in
  /*) ;;
  *) echo "wall: AII_HANDOVER names '$AII_HANDOVER', not an absolute path" >&2; exit 2 ;;
esac
exec "$AII_HANDOVER" wall -go "$GO" -pkg ./internal/tools -prefix TestOnLinux
