#!/bin/sh
# The mobile binding, built from pinned inputs only, and checked for it
#
#   test/mobile_bind_pins.sh <out> <gomobile bind flags...>
#
# Run from the tree's root with gomobile and gobind on PATH and GOMODCACHE
# pointing at a bind cache seeded strictly from test/mobile_bind_inputs.sha256
# (see test/mobile_bind_seed.sh). gomobile does not build in this module: it
# writes a module of its own (module gobind, requiring every module of
# `go list -m all`) in a temporary folder, with no go.sum, and runs
# `go mod tidy` there, setting GOFLAGS itself for that subprocess (x/mobile
# cmd/gomobile: bind.go writeGoMod, build.go goModTidyAt, env.go). So this
# tree's go.sum is never read by the bind, and Go 1.27 also reads every
# module's .info file plus transitive .mod files for the unpruned module graph.
#
# Before gomobile runs:
#   1. Ambient Go workspace/env/build overrides are disabled (GOWORK=off,
#      GOENV=off, GOFLAGS=) and any local replace directive in go.mod is
#      verified to stay inside this frozen tree.
#   2. Every file in GOMODCACHE is verified against the checked-in SHA-256
#      manifest (AII_BIND_INPUTS, default test/mobile_bind_inputs.sha256), and
#      the entire GOMODCACHE tree is scanned fail-closed (unreadable dirs fail).
#      Any missing file, hash mismatch, symlink, unreadable directory, or
#      unlisted file stops the bind BEFORE gomobile is invoked and names it.
# Then the bind runs with GOPROXY=off, GOSUMDB=off, GOWORK=off, GOENV=off,
# GOFLAGS=, and every non-empty line of every go.sum the bind's own module
# wrote (scanned fail-closed, space-safe, non-empty required) is held to this
# tree's go.sum (AII_BIND_GOSUM, default ./go.sum).
#
# a probe to 192.0.2.1:443 (TEST-NET-1, never a real host) distinguishes:
#   - ENETUNREACH: no route in a fresh network namespace (unshare -n) — gate PASS
#   - EPERM / EACCES: local sandbox/policy refusal (not a network namespace)
#   - any other answer (CONNECTED, timeout, etc.): reachable/unblocked network
# Under the gate (AII_BIND_REQUIRE_OFFLINE=1, which gate.sh's android stage
# sets) anything other than ENETUNREACH fails the stage.
set -eu
probe=$(python3 -I -c '
import errno, socket
s = socket.socket(); s.settimeout(3)
try:
    s.connect(("192.0.2.1", 443)); print("CONNECTED")
except OSError as e:
    print(errno.errorcode.get(e.errno, "") or type(e).__name__)
' 2>&1 || echo "PROBE-DID-NOT-RUN")
interfaces=$(awk -F: 'NR > 2 { gsub(/ /, "", $1); print $1 }' /proc/net/dev 2>/dev/null | tr '\n' ' ')
if [ "$probe" = ENETUNREACH ]; then
	echo "bind pins: no network (ENETUNREACH): a connection to 192.0.2.1:443 was refused as unreachable (interfaces: $interfaces)"
elif [ "$probe" = EPERM ] || [ "$probe" = EACCES ]; then
	if [ "${AII_BIND_REQUIRE_OFFLINE:-}" = 1 ]; then
		echo "BIND PINS FAIL: the gate requires a network namespace with no route (ENETUNREACH), and a connection to 192.0.2.1:443 answered $probe (sandbox/policy refusal, not ENETUNREACH) (interfaces: $interfaces)"
		exit 1
	fi
	echo "bind pins: SANDBOX/POLICY REFUSED ($probe, NOT ENETUNREACH): a connection to 192.0.2.1:443 was refused by local sandbox/policy, not a network namespace; this result is not the gate's ENETUNREACH proof (interfaces: $interfaces)"
elif [ "${AII_BIND_REQUIRE_OFFLINE:-}" = 1 ]; then
	echo "BIND PINS FAIL: the gate requires the bind with no network, and a connection to 192.0.2.1:443 answered $probe, not ENETUNREACH (interfaces: $interfaces)"
	exit 1
else
	echo "bind pins: NOT OFFLINE (network reachable or unblocked): a connection to 192.0.2.1:443 answered $probe, so this result was not made offline and is not the gate's"
fi

if [ "$#" -lt 1 ]; then
	echo "BIND PINS FAIL: usage: $0 <out> <gomobile bind flags...>"
	exit 2
fi
out=$1
shift

# Isolate Go module resolution and toolchain selection from ambient workspace,
# go.env, overlay/modfile flags, private/direct module fetching, or auto
# toolchain downloads so only this frozen tree (including its tracked local
# replacements) and the verified GOMODCACHE participate in the bind.
GOWORK=off
GOENV=off
GOFLAGS=
GOPROXY=off
GOSUMDB=off
GOPRIVATE=
GONOPROXY=
GONOSUMDB=
GOTOOLCHAIN=local
export GOWORK GOENV GOFLAGS GOPROXY GOSUMDB GOPRIVATE GONOPROXY GONOSUMDB GOTOOLCHAIN
GO_BIN=${GO:-go}
echo "bind pins: isolated go env (GOWORK=$GOWORK GOENV=$GOENV GOPROXY=$GOPROXY GOSUMDB=$GOSUMDB GOPRIVATE= GONOPROXY= GONOSUMDB= GOTOOLCHAIN=$GOTOOLCHAIN GOFLAGS=)"

ref=${AII_BIND_GOSUM:-go.sum}
[ -f "$ref" ] || { echo "BIND PINS FAIL: no go.sum at $ref to hold the bind to"; exit 1; }
inputs=${AII_BIND_INPUTS:-test/mobile_bind_inputs.sha256}
[ -f "$inputs" ] || { echo "BIND PINS FAIL: no bind input manifest at $inputs"; exit 1; }
[ -f go.mod ] || { echo "BIND PINS FAIL: no go.mod in $(pwd)"; exit 1; }

modcache=${GOMODCACHE:-}
if [ -z "$modcache" ]; then
	modcache=$("$GO_BIN" env GOMODCACHE)
fi
[ -n "$modcache" ] && [ -d "$modcache" ] || { echo "BIND PINS FAIL: GOMODCACHE does not exist: $modcache"; exit 1; }

#   - Parse ./go.mod with Go's own parser (`go mod edit -json`) under the
#     isolated Go environment, require the intended root module, and require
#     every local filesystem replace directive to stay inside this frozen tree.
#   - Every listed file exists as a regular file and matches its SHA-256.
#   - The entire GOMODCACHE tree is walked fail-closed (unreadable directories
#     abort with their path), and NO unlisted file or symlink may exist.
# Failures stop the bind BEFORE gomobile is invoked and name the offending path.
python3 -I - "$modcache" "$inputs" "$(pwd)" "$GO_BIN" <<'PY'
import hashlib, json, os, subprocess, sys

modcache, manifest, repo_root, go_bin = sys.argv[1], sys.argv[2], os.path.realpath(sys.argv[3]), sys.argv[4]

# 0. Parse ./go.mod using Go's own module parser under the isolated Go env,
#    require the intended root module, and verify every local replace stays inside repo_root.
gomod_path = os.path.join(repo_root, "go.mod")
if os.path.islink(gomod_path) or not os.path.isfile(gomod_path):
    print(f"BIND PINS FAIL: missing or non-regular go.mod at {gomod_path}")
    sys.exit(1)

res = subprocess.run([go_bin, "mod", "edit", "-json", gomod_path], capture_output=True, text=True)
if res.returncode != 0:
    print(f"BIND PINS FAIL: {go_bin} mod edit -json {gomod_path} failed ({res.returncode}): {res.stderr.strip()}")
    sys.exit(1)
try:
    mod_doc = json.loads(res.stdout)
except Exception as exc:
    print(f"BIND PINS FAIL: could not decode go mod edit -json output: {exc}")
    sys.exit(1)

want_mod = os.environ.get("AII_BIND_MODULE", "github.com/aiii-dot-id/aii-os")
got_mod = (mod_doc.get("Module") or {}).get("Path", "")
if not got_mod or got_mod != want_mod:
    print(f"BIND PINS FAIL: unexpected root module in {gomod_path}: got={got_mod!r} want={want_mod!r}")
    sys.exit(1)

for rep in (mod_doc.get("Replace") or []):
    new_spec = rep.get("New") or {}
    if new_spec.get("Version"):
        continue
    target = new_spec.get("Path", "")
    if not target:
        print(f"BIND PINS FAIL: empty local replace target in {gomod_path}: {rep!r}")
        sys.exit(1)
    resolved = os.path.realpath(os.path.join(repo_root, target))
    if resolved != repo_root and not resolved.startswith(repo_root + os.sep):
        print(f"BIND PINS FAIL: go.mod local replace escapes frozen tree: {target} -> {resolved}")
        sys.exit(1)
    if not os.path.isdir(resolved) or not os.path.isfile(os.path.join(resolved, "go.mod")):
        print(f"BIND PINS FAIL: go.mod local replace target missing or lacks go.mod: {target}")
        sys.exit(1)

expected = {}
with open(manifest, "r", encoding="utf-8") as fh:
    for lineno, raw in enumerate(fh, 1):
        line = raw.rstrip("\r\n")
        if not line:
            continue
        parts = line.split("  ", 1)
        if len(parts) != 2 or len(parts[0]) != 64 or any(c not in "0123456789abcdef" for c in parts[0]):
            print(f"BIND PINS FAIL: malformed manifest line {lineno} in {manifest}: {line!r}")
            sys.exit(1)
        sha, rel = parts
        if os.path.isabs(rel) or ".." in rel.split("/") or rel.startswith("/") or "\\" in rel:
            print(f"BIND PINS FAIL: unsafe manifest path at line {lineno} in {manifest}: {rel!r}")
            sys.exit(1)
        if rel in expected:
            print(f"BIND PINS FAIL: duplicate manifest entry {rel} in {manifest}")
            sys.exit(1)
        expected[rel] = sha

if not expected:
    print(f"BIND PINS FAIL: manifest {manifest} lists zero inputs")
    sys.exit(1)

# 1. Check every listed file exists as a regular file and matches its SHA-256.
for rel in sorted(expected):
    full = os.path.join(modcache, *rel.split("/"))
    if os.path.islink(full):
        print(f"BIND PINS FAIL: listed bind input is a symlink (refused): {rel}")
        sys.exit(1)
    if not os.path.isfile(full):
        print(f"BIND PINS FAIL: listed bind input missing from GOMODCACHE: {rel}")
        sys.exit(1)
    h = hashlib.sha256()
    with open(full, "rb") as rf:
        for chunk in iter(lambda: rf.read(65536), b""):
            h.update(chunk)
    got = h.hexdigest()
    if got != expected[rel]:
        print(f"BIND PINS FAIL: bind input SHA-256 mismatch for {rel}: got={got} want={expected[rel]}")
        sys.exit(1)

# 2. Walk the entire GOMODCACHE fail-closed (no silent skip on unreadable dirs)
# without following symlinks and reject any unlisted file or symlink before gomobile runs.
def on_cache_walk_err(err):
    path = getattr(err, "filename", None) or "<unknown>"
    print(f"BIND PINS FAIL: cannot scan bind cache directory {path}: {err}")
    sys.exit(1)

unlisted = []
for root, dirs, files in os.walk(modcache, followlinks=False, onerror=on_cache_walk_err):
    dirs.sort()
    for d in list(dirs):
        full = os.path.join(root, d)
        if os.path.islink(full):
            rel = os.path.relpath(full, modcache).replace(os.sep, "/")
            unlisted.append(rel)
            dirs.remove(d)
    for fn in sorted(files):
        full = os.path.join(root, fn)
        rel = os.path.relpath(full, modcache).replace(os.sep, "/")
        if os.path.islink(full) or rel not in expected:
            unlisted.append(rel)

if unlisted:
    print(f"BIND PINS FAIL: unlisted file(s) in bind cache ({len(unlisted)}):")
    for rel in sorted(unlisted)[:20]:
        print(f"  {rel}")
    if len(unlisted) > 20:
        print(f"  ... ({len(unlisted) - 20} more)")
    sys.exit(1)

print(f"bind pins: verified {len(expected)} manifest inputs in {modcache} (0 mismatches, 0 unlisted)")
PY

log=$(mktemp)
trap 'rm -f "$log"' EXIT
if ! gomobile bind -work "$@" -o "$out" ./mobile > "$log" 2>&1; then
	cat "$log"
	# gomobile writes its module from `go list -m all`, and a module absent
	# from the cache reaches its log only as a go.mod with no module line;
	# the same list, read here, names the module.
	if ! "$GO_BIN" list -m all > /dev/null 2> "$log"; then
		echo "the module list the bind's module is written from cannot be read from the cache:"
		cat "$log"
	fi
	echo "BIND PINS FAIL: the binding did not build from the module cache alone (GOPROXY=off, GOSUMDB=off); a module it needs is not in the cache, or another error above"
	exit 1
fi
work=$(sed -n 's/^WORK=//p' "$log" | sed -n '1p')
[ -n "$work" ] && [ -d "$work" ] || { cat "$log"; echo "BIND PINS FAIL: gomobile did not name its work folder"; exit 1; }

# walk $work with onerror so unreadable subtrees fail naming the unscanned path,
# refuse symlinked go.sum files, and require at least one non-empty go.sum record.
rc=0
python3 -I - "$work" "$ref" <<'PY' || rc=$?
import os, sys

work, ref = sys.argv[1], sys.argv[2]

def on_work_walk_err(err):
    path = getattr(err, "filename", None) or "<unknown>"
    print(f"BIND PINS FAIL: cannot scan bind work directory {path}: {err}")
    sys.exit(1)

sum_files = []
for root, dirs, files in os.walk(work, followlinks=False, onerror=on_work_walk_err):
    dirs.sort()
    if "go.sum" in files:
        sf = os.path.join(root, "go.sum")
        if os.path.islink(sf):
            print(f"BIND PINS FAIL: bind work go.sum is a symlink (refused): {sf}")
            sys.exit(1)
        sum_files.append(sf)

if not sum_files:
    print(f"BIND PINS FAIL: the bind's module wrote no go.sum under {work}")
    sys.exit(1)

with open(ref, "r", encoding="utf-8") as fh:
    pinned = {line.rstrip("\r\n") for line in fh if line.rstrip("\r\n").strip()}

written = set()
for sf in sum_files:
    with open(sf, "r", encoding="utf-8") as fh:
        for line in fh:
            s = line.rstrip("\r\n").strip()
            if s:
                written.add(s)

if not written:
    print(f"BIND PINS FAIL: the bind's module wrote zero go.sum records under {work}")
    sys.exit(1)

outside = sorted(written - pinned)
if outside:
    print("BIND PINS FAIL: the bind's own module recorded lines this tree's go.sum does not pin:")
    for line in outside:
        print(line)
    sys.exit(1)

print(f"bind pins: the bind's module recorded {len(written)} go.sum lines, every one pinned in {ref}")
PY
rm -rf "$work" 2>/dev/null || { chmod -R u+rwx "$work" 2>/dev/null || true; rm -rf "$work"; }
exit "$rc"
