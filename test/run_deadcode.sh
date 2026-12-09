#!/bin/sh
# Report code that no main and no test reaches, on every row, and hold
# that list at zero (deep dive T46).
#
# deadcode -test roots its analysis at every main and every test, and
# names a function none of them can call. Such a function is not a
# feature, it is a plan, and plans rot: eleven reviews found the same
# class again and again (a firewall audit that grew on every refusal and
# that nothing read; an activation sentence that lost its caller while
# its test kept passing). The rule is the logging vocabulary's own: a
# name nothing uses is deleted, not kept for later.
#
# The rows differ (a _windows file's helpers exist only on windows), so
# the tree is read as each of test/toolchain.sh's ROWS. The analyser is
# built once, for the host, from the module's pin, as staticcheck is.
#
# GOMOBILE ROOTS are the one exception: gomobile binds their exported
# API for Kotlin and Swift, which no Go main reaches.
#   mobile/                  the shells' binding (shells/README.md)
#   test/mobilehandoffprobe/ the device-acceptance fixture, bound into
#                            its own native test app
# A package joins this list only by being bound the same way.
#
# THE ACCEPTANCE PASS. The pilot's command, test/acceptance, is
# built only with the acceptance tag, so the untagged passes never load it:
# a function in it that nothing calls passes them all. Two more passes read
# the tree with that tag: as linux/amd64, the host row the command runs on,
# and as windows/amd64, since part of it is windows-only (acceptance &&
# windows). It does not change the other direction: an
# untagged function whose only callers are in the command is named by the
# untagged passes, and needs a caller they read, such as its own test
# . The live-tagged app tests and the iOS-only snapshot code are
# other tags, and not read here.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/toolchain.sh"
cd "$script_dir/.."

bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
"$GO" build -o "$bin/deadcode" golang.org/x/tools/cmd/deadcode
fail=0
for row in $ROWS; do
	out=$(CGO_ENABLED=0 GOOS=${row%/*} GOARCH=${row#*/} "$bin/deadcode" -test ./...) || {
		echo "DEADCODE FAIL: $row (the analysis did not run)"
		fail=1
		continue
	}
	found=$(printf '%s\n' "$out" | grep -v -e '^mobile/' -e '^test/mobilehandoffprobe/' -e '^$' || true)
	if [ -n "$found" ]; then
		printf '%s\n' "$found"
		echo "DEADCODE FAIL: $row — delete what nothing calls (a gomobile root is named above, with its reason)"
		fail=1
	fi
done
for row in linux/amd64 windows/amd64; do
	out=$(CGO_ENABLED=0 GOOS=${row%/*} GOARCH=${row#*/} "$bin/deadcode" -tags acceptance -test ./...) || {
		echo "DEADCODE FAIL: $row with the acceptance tag (the analysis did not run)"
		fail=1
		continue
	}
	found=$(printf '%s\n' "$out" | grep -v -e '^mobile/' -e '^test/mobilehandoffprobe/' -e '^$' || true)
	if [ -n "$found" ]; then
		printf '%s\n' "$found"
		echo "DEADCODE FAIL: $row with the acceptance tag — delete what nothing calls"
		fail=1
	fi
done
test "$fail" = 0
