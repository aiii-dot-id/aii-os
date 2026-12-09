#!/usr/bin/env bash
# test/run_sdk_compat.sh — the gate's sdkcompat stage: a plugin the SDK
# built, run in a real App (internal/app/sdk_compat_test.go).
#
# The SDK is a separate module and the host never imports it, so the two
# can drift without any test of either noticing: until this stage no
# SDK-built plugin had ever run in an App, and the host's env-gated SDK
# tests were set by no stage at all. The kit is therefore taken at ONE
# commit, test/sdk-compat.rev, and built here the way an author builds a
# plugin: aiisdk from that commit, the examples/compat guest with TinyGo,
# a T0 package and dev-signed T1 packages at 0.1.0 and 0.2.0. A go.mod
# replace would make the host depend on the kit; a path in the
# environment would make the proof whatever that checkout held that day.
#
#   AII_SDK_DIR  the SDK checkout the pin is read from, never written
#                (default: aii-plugin-sdk beside this repository's checkout)
#   AII_PLANNING_REVIEW_FIXTURES
#                directory holding the catalog-pinned signed Planning packages
#                planning-0.9.1.aiiospkg and planning-0.8.2.aiiospkg, never written
#   TINYGO       TinyGo (default: tinygo on PATH, else /opt/tinygo/bin/tinygo)
#   AII_GO       the gate's toolchain (test/toolchain.sh)
#
# NOTHING HERE SKIPS. A missing checkout, revision, Planning fixture or TinyGo
# fails the stage by name, and so do a skipped test and a run in which no test
# ran: a skip is not a pass. The exit status is the tests' own.
set -eo pipefail
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/toolchain.sh"
# TinyGo drives whatever go is first on PATH: make that the gate's own.
PATH=$(dirname "$GO"):$PATH
export PATH
cd "$script_dir/.."

refuse() { echo "sdkcompat: $*" >&2; exit 1; }
sums() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }

rev=$(tr -d '[:space:]' < test/sdk-compat.rev)
case $rev in *[!0-9a-f]* | "") refuse "test/sdk-compat.rev must hold one full commit id, not '$rev'" ;; esac
[ ${#rev} = 40 ] || refuse "test/sdk-compat.rev must hold one full commit id, not '$rev'"
sdk=${AII_SDK_DIR:-$(CDPATH= cd -- "$script_dir/../.." && pwd)/aii-plugin-sdk}
git -C "$sdk" rev-parse --git-dir >/dev/null 2>&1 || refuse "no SDK checkout at $sdk (set AII_SDK_DIR)"
git -C "$sdk" cat-file -e "$rev^{commit}" 2>/dev/null || refuse "the SDK checkout at $sdk does not hold the pinned commit $rev"
tinygo=${TINYGO:-$(command -v tinygo || true)}
[ -n "$tinygo" ] || tinygo=/opt/tinygo/bin/tinygo
[ -x "$tinygo" ] || refuse "no TinyGo at '$tinygo' (set TINYGO)"
planning_fixtures=${AII_PLANNING_REVIEW_FIXTURES:-}
[ -n "$planning_fixtures" ] || refuse "AII_PLANNING_REVIEW_FIXTURES is unset: set it to a directory holding planning-0.9.1.aiiospkg and planning-0.8.2.aiiospkg for TestReleasedPlanningReviewsOnlyWithItsInteractionGrant"
[ -d "$planning_fixtures" ] || refuse "AII_PLANNING_REVIEW_FIXTURES=$planning_fixtures is not a directory for TestReleasedPlanningReviewsOnlyWithItsInteractionGrant"
planning_fixtures=$(CDPATH= cd -P -- "$planning_fixtures" 2>/dev/null && pwd -P) || refuse "AII_PLANNING_REVIEW_FIXTURES=${AII_PLANNING_REVIEW_FIXTURES} cannot be entered for TestReleasedPlanningReviewsOnlyWithItsInteractionGrant"
for pkg in planning-0.9.1.aiiospkg planning-0.8.2.aiiospkg; do
  [ -f "$planning_fixtures/$pkg" ] || refuse "missing $pkg in AII_PLANNING_REVIEW_FIXTURES=$planning_fixtures for TestReleasedPlanningReviewsOnlyWithItsInteractionGrant"
  [ -r "$planning_fixtures/$pkg" ] && [ -s "$planning_fixtures/$pkg" ] || refuse "unreadable or empty $pkg in AII_PLANNING_REVIEW_FIXTURES=$planning_fixtures for TestReleasedPlanningReviewsOnlyWithItsInteractionGrant"
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
src=$work/sdk
build=$work/build
mkdir -p "$src" "$build"
echo "sdk revision=$rev checkout=$sdk"
echo "sdk tinygo=\"$("$tinygo" version)\" go=\"$("$GO" version)\""

# THE HOST'S FOUR TEST BINARIES ARE BUILT WHILE THE KIT IS. The runs at the
# end of this script build internal/app, supervisor, pluginhost and broker
# under the race detector before they run anything, one after another, and
# the kit's builds, which come first, leave most of the machine idle. So
# the same four builds start here, beside the kit's, and are waited for
# before the first run: the runs then find in the build cache what they
# would have built. Nothing is run from these binaries and their status is
# not read: a package that does not build fails its own run below, in its
# own words, as it always did.
warm=$work/warm
mkdir -p "$warm"
(
  for pkg in app supervisor pluginhost broker; do
    "$GO" test -race -c -o "$warm/$pkg.test" "./internal/$pkg/" > "$warm/$pkg.log" 2>&1 &
  done
  wait
) &
warm_pid=$!

# The pinned tree, read-only: an archive of the commit, never a checkout.
git -C "$sdk" archive "$rev" | tar -x -C "$src"
# A disposable local checkout at the exact pinned commit (never touching $sdk)
# for host tests that verify git HEAD and clean status at test/sdk-compat.rev.
# Copy objects without hardlinks so cloning succeeds when $TMPDIR and $sdk lie
# on different filesystems.
sdk_pin=$work/sdk-pin
git clone --no-hardlinks --no-checkout --quiet "$sdk" "$sdk_pin"
git -C "$sdk_pin" checkout --detach --quiet "$rev"
[ "$(git -C "$sdk_pin" rev-parse HEAD)" = "$rev" ] || refuse "the disposable SDK checkout at $sdk_pin did not resolve to $rev"
# The kit's one dependency comes from the module cache and nothing is
# fetched: a cache without it fails here, by name.
(cd "$src" && GOFLAGS=-buildvcs=false GOPROXY=off "$GO" build -mod=readonly -o "$build/aiisdk" ./cmd/aiisdk)
# The worker is this tree's own: the lane the App supervises, and the
# oracle aiisdk package asks for the module's account.
"$GO" build -o "$build/aii-plugin-worker" ./cmd/aii-plugin-worker
[ -f "$build/aii-plugin-worker" ] && [ -x "$build/aii-plugin-worker" ] || refuse "the stage's plugin worker $build/aii-plugin-worker is missing or not executable"

id=com.aiii.examples.compat
ex=$src/examples/compat
grep -q '"version": "0.1.0"' "$ex/plugin.json" || refuse "the pinned examples/compat is not version 0.1.0"
(
  export TINYGO=$tinygo AII_OS_BIN=$build GOPROXY=off
  cd "$ex"
  "$build/aiisdk" build
  "$build/aiisdk" package
  cp "dist/$id-0.1.0.aiiospkg" "$build/compat-t0.aiiospkg"
  "$build/aiisdk" devcert
  "$build/aiisdk" sign
  cp "dist/$id-0.1.0.aiiospkg" "$build/compat-0.1.0.aiiospkg"
  # The update is the same module at the next version, signed by the
  # same dev chain: what changes is the release, nothing it declares.
  sed 's/"version": "0.1.0"/"version": "0.2.0"/' plugin.json > plugin.json.next
  mv plugin.json.next plugin.json
  "$build/aiisdk" package
  "$build/aiisdk" sign
  cp "dist/$id-0.2.0.aiiospkg" "$build/compat-0.2.0.aiiospkg"
  cp .keys/certifier-root.pub.json .keys/aiii_plugin_publisher_certifier_status.json "$build/"
)
(cd "$build" && sums compat-t0.aiiospkg compat-0.1.0.aiiospkg compat-0.2.0.aiiospkg) | while read -r sum name; do
  echo "sdk package $name sha256=$sum"
done
for pkg in planning-0.9.1.aiiospkg planning-0.8.2.aiiospkg; do
  echo "sdk planning fixture $pkg sha256=$(sums "$planning_fixtures/$pkg" | awk '{print $1}')"
done

# The host's other SDK tests take a binary from the same commit: the
# native lane (AII_SDK_NATIVE), the resident voice engine (AII_SDK_VOICE:
# examples/voice-skel, driven through a resident session) and the
# interaction reader, native and wasm.
(
  export TINYGO=$tinygo GOPROXY=off GOFLAGS=-buildvcs=false
  cd "$src"
  "$GO" build -mod=readonly -o "$build/native-skel" ./examples/native-skel/
  "$GO" build -mod=readonly -o "$build/voice-skel" ./examples/voice-skel/
  "$GO" build -mod=readonly -o "$build/interaction-reader" ./examples/interaction-reader/
  cd examples/interaction-reader
  "$build/aiisdk" build
  cp dist/org.example.interaction-reader.wasm "$build/interaction-reader.wasm"
)

wait "$warm_pid" || true
rm -rf "$warm"

# Each run's own status, captured; the first failure is the stage's.
rc=0
run() {
  local log=$work/run.log status=0 sel="" prev="" arg
  for arg in "$@"; do
    if [ "$prev" = "-run" ]; then sel=$arg; break; fi
    prev=$arg
  done
  "$@" > "$log" 2>&1 || status=$?
  cat "$log"
  if grep -q -- '--- SKIP' "$log"; then
    echo "sdkcompat: a test skipped, and a skip is not a pass${sel:+ (selector=$sel)}"
    [ "$status" != 0 ] || status=1
  fi
  if [ "$status" = 0 ] && ! grep -q -- '^--- PASS: ' "$log"; then
    echo "sdkcompat: no test ran${sel:+ (selector=$sel)}"
    status=1
  fi
  [ "$rc" != 0 ] || rc=$status
}
# The kit's shared vectors against THIS tree's: every byte-copied file in the
# kit's vectors/ must equal the host's copy (DR11). The kit's test finds the
# host through AII_OS_DIR, and a skip fails the stage like any other.
in_dir() { (cd "$1" && shift && "$@"); }
run in_dir "$src" env AII_OS_DIR="$PWD" GOPROXY=off GOFLAGS=-buildvcs=false \
  "$GO" test -mod=readonly -tags e2e -count=1 -v -run '^(TestVectorsMatchSibling|TestEveryVectorIsDeclared)$' ./e2e/
# The speech interface's event names the host reads, against the kit's voice
# skeleton at the same commit (T26): no vector names them. The test reads the
# pinned commit from this checkout itself, as the archive above does.
run env AII_SDK_DIR="$sdk" "$GO" test -count=1 -v -run '^TestTheVoiceEventNamesAreTheKits$' ./internal/pluginhost/
run env AII_SDK_COMPAT="$build" "$GO" test -race -count=1 -v -run '^TestSDKCompat$' ./internal/app/
run env AII_PLUGIN_SDK_DIR="$sdk_pin" "$GO" test -race -count=1 -v -run '^TestNativeCalibrationBrokerFailureKeepsOldBytes$' ./internal/app/
run env AII_PLUGIN_SDK_DIR="$sdk_pin" "$GO" test -race -count=1 -v -run '^TestNativeCalibrationRetirementDrainsBeforeSuccessor$' ./internal/app/
run env AII_PLUGIN_SDK_DIR="$sdk_pin" "$GO" test -race -count=1 -v -run '^TestNativeCalibrationCancelledDeliveryKeepsRedirectBusy$' ./internal/app/
[ -f "$build/aii-plugin-worker" ] && [ -x "$build/aii-plugin-worker" ] || refuse "the stage's plugin worker $build/aii-plugin-worker is missing or not executable"
run env AII_PLANNING_REVIEW_FIXTURES="$planning_fixtures" AII_ACTUAL_PLUGIN_WORKER="$build/aii-plugin-worker" "$GO" test -race -count=1 -v -run '^TestReleasedPlanningReviewsOnlyWithItsInteractionGrant$' ./internal/app/
# Release qualification may also name real authored packages. Normal host
# checkouts need no external plugin checkout. When explicitly requested these
# lanes inherit the same no-skip/no-empty rule, and log/read back fixture hashes.
if [ -n "${AII_MEMORY_PLUGIN:-}" ]; then
  run env AII_ACTUAL_PLUGIN_WORKER="$build/aii-plugin-worker" "$GO" test -race -count=1 -v -run '^TestSDKMemoryPlugin$' ./internal/app/
fi
if [ -n "${AII_PLANNING_PLUGIN:-}" ]; then
  run env AII_ACTUAL_PLUGIN_WORKER="$build/aii-plugin-worker" "$GO" test -race -count=1 -v -run '^TestSDKPlanningPlugin$' ./internal/app/
fi
run env AII_SDK_NATIVE="$build/native-skel" "$GO" test -race -count=1 -v -run '^TestSDKNativePluginRunsUnderTheRealSupervisor$' ./internal/supervisor/
run env AII_SDK_VOICE="$build/voice-skel" "$GO" test -race -count=1 -v -run '^TestSDKVoiceEngineRunsAResidentSessionUnderTheRealSupervisor$' ./internal/supervisor/
# The session lane's checks against the same engine: a resident
# engine's own checks open real sessions on it, as a host runs them.
run env AII_SDK_VOICE="$build/voice-skel" "$GO" test -race -count=1 -v -run '^TestASessionCheckRunsAgainstTheKitsVoiceEngine$' ./internal/pluginhost/
run env AII_INTERACTION_READER="$build/interaction-reader" AII_INTERACTION_READER_WASM="$build/interaction-reader.wasm" \
  "$GO" test -race -count=1 -v -run '^TestInteractionIndependentSDK(Wasm)?Reader$' ./internal/broker/
echo "sdkcompat exit=$rc"
exit "$rc"
