#!/bin/sh
# Build the Android shell from this tree as a phone gets it, and run its
# unit tests: the Go core bound with gomobile for android/arm64, then the
# Kotlin shell assembled against that binding.
#
# The matrix compiles the Go packages for android/arm64, and nothing more:
# a change to what mobile/ exports, or to the shell, could leave the shell
# unable to compile against its binding and every gate green. The phones
# are a release target (0.2.0's done-when names Android and iPhone), so the
# gate builds the shell on every landing. The iPhone shell needs Xcode and
# is built on the Mac by the native run, not here.
#
# Nothing is written into the checkout: the binding is made into a
# temporary directory, and the shell is copied there and built there.
# Gradle runs --offline: a gate fetches nothing, so the wrapper's
# distribution and the shell's dependencies must already be in the Gradle
# cache of the user the gate runs as (a first build with the network fills
# it).
#
# ANDROID_HOME names the SDK (default $HOME/Android/Sdk) and
# ANDROID_NDK_HOME one NDK (default the newest under $ANDROID_HOME/ndk).
# The commands are the device run's and the ones the keystore proof
# was built with (row 15, 2026-10-21).
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$script_dir/toolchain.sh"
cd "$script_dir/.."

ANDROID_HOME=${ANDROID_HOME:-$HOME/Android/Sdk}
[ -d "$ANDROID_HOME" ] || { echo "ANDROID FAIL: no Android SDK at $ANDROID_HOME; set ANDROID_HOME"; exit 1; }
if [ -z "${ANDROID_NDK_HOME:-}" ]; then
	ANDROID_NDK_HOME=$(ls -d "$ANDROID_HOME"/ndk/*/ 2>/dev/null | sort -V | tail -1)
	ANDROID_NDK_HOME=${ANDROID_NDK_HOME%/}
fi
[ -n "$ANDROID_NDK_HOME" ] && [ -d "$ANDROID_NDK_HOME" ] || { echo "ANDROID FAIL: no NDK under $ANDROID_HOME/ndk; set ANDROID_NDK_HOME"; exit 1; }
export ANDROID_HOME ANDROID_NDK_HOME
echo "sdk $ANDROID_HOME, ndk $ANDROID_NDK_HOME, $("$GO" version)"

src_modcache=${GOMODCACHE:-$("$GO" env GOMODCACHE)}
GOWORK=off
GOENV=off
GOFLAGS=
GOPROXY=off
GOSUMDB=off
GOPRIVATE=
GONOPROXY=
GONOSUMDB=
GOTOOLCHAIN=local
export GO GOWORK GOENV GOFLAGS GOPROXY GOSUMDB GOPRIVATE GONOPROXY GONOSUMDB GOTOOLCHAIN

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# gomobile runs gobind from PATH. Both are built here from the module's own
# pins (go.mod's tool block) using a cache seeded strictly from
# test/mobile_bind_inputs.sha256, so the stage never depends on whatever
# gobind or unlisted cache files exist on the host.
sh "$script_dir/mobile_bind_seed.sh" "$src_modcache" "$work/tools-modcache" "$script_dir/mobile_bind_inputs.sha256" ||
	{ echo "ANDROID FAIL: could not seed the tool module cache from test/mobile_bind_inputs.sha256"; exit 1; }
mkdir "$work/bin"
GOMODCACHE="$work/tools-modcache" "$GO" build -mod=readonly -o "$work/bin/" golang.org/x/mobile/cmd/gomobile golang.org/x/mobile/cmd/gobind
PATH="$work/bin:$PATH"; export PATH
# The binding builds from pinned inputs only, and is checked for it
# (test/mobile_bind_pins.sh: GOPROXY=off, GOSUMDB=off, GOWORK=off, GOENV=off,
# GOFLAGS=, GOPRIVATE=, GONOPROXY=, GONOSUMDB=, GOTOOLCHAIN=local, and the
# bind's own module's go.sum held to this tree's).
# It runs once inside a fresh network namespace, entered here, every time;
# where the host cannot make one, the gate's run fails and
# any other run says it was not offline.
# Seed a fresh bind-only GOMODCACHE strictly from test/mobile_bind_inputs.sha256
# so mobile_bind_pins.sh can verify every file and refuse any unlisted cache input.
sh "$script_dir/mobile_bind_seed.sh" "$src_modcache" "$work/bind-modcache" "$script_dir/mobile_bind_inputs.sha256" ||
	{ echo "ANDROID FAIL: could not seed the bind module cache from test/mobile_bind_inputs.sha256"; exit 1; }
if unshare -n true 2>/dev/null; then
	unshare -n env GOMODCACHE="$work/bind-modcache" sh "$script_dir/mobile_bind_pins.sh" "$work/aiios.aar" -target=android/arm64 -androidapi 26 ||
		{ echo "ANDROID FAIL: mobile/ did not bind for android/arm64 from pinned inputs with no network"; exit 1; }
elif [ "${AII_BIND_REQUIRE_OFFLINE:-}" = 1 ]; then
	echo "ANDROID FAIL: this host cannot enter a network namespace (unshare -n), and the gate requires the bind with no network"
	exit 1
else
	echo "android shell: NOT OFFLINE: this host cannot enter a network namespace; the bind's result is not the gate's"
	env GOMODCACHE="$work/bind-modcache" sh "$script_dir/mobile_bind_pins.sh" "$work/aiios.aar" -target=android/arm64 -androidapi 26 ||
		{ echo "ANDROID FAIL: mobile/ did not bind for android/arm64 from pinned inputs"; exit 1; }
fi
cp -R shells/android "$work/android"
mkdir -p "$work/android/app/libs"
cp "$work/aiios.aar" "$work/android/app/libs/aiios.aar"
(cd "$work/android" && ./gradlew --offline --no-daemon assembleDebug assembleRelease assembleDebugAndroidTest testDebugUnitTest -x lintVitalRelease -x lintVitalAnalyzeRelease) ||
	{ echo "ANDROID FAIL: the shell did not build against this tree's binding, or its unit tests failed"; exit 1; }
echo "android shell: built and its unit tests pass"
