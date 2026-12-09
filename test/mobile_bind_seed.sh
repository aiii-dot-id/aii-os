#!/bin/sh
# Seed an empty Go module cache with ONLY the files listed in
# test/mobile_bind_inputs.sha256, verifying each file's SHA-256 as it is copied
#
#   test/mobile_bind_seed.sh <source-gomodcache> <dest-gomodcache> [manifest]
#
# The destination directory must not exist or must be empty, so the bind cache
# holds strictly the manifest's files and nothing else from the host cache.
set -eu
if [ "$#" -lt 2 ] || [ "$#" -gt 3 ]; then
	echo "usage: $0 <source-gomodcache> <dest-gomodcache> [manifest]" >&2
	exit 2
fi
src=$1
dst=$2
manifest=${3:-test/mobile_bind_inputs.sha256}
python3 -I - "$src" "$dst" "$manifest" <<'PY'
import hashlib, os, shutil, sys

src, dst, manifest = sys.argv[1], sys.argv[2], sys.argv[3]
if not os.path.isdir(src):
    print(f"BIND SEED FAIL: source GOMODCACHE is not a directory: {src}", file=sys.stderr)
    sys.exit(1)
if not os.path.isfile(manifest):
    print(f"BIND SEED FAIL: manifest missing: {manifest}", file=sys.stderr)
    sys.exit(1)
if os.path.exists(dst):
    if not os.path.isdir(dst) or os.listdir(dst):
        print(f"BIND SEED FAIL: destination bind cache must be absent or empty: {dst}", file=sys.stderr)
        sys.exit(1)
else:
    os.makedirs(dst, mode=0o755)

seen = set()
count = 0
with open(manifest, "r", encoding="utf-8") as fh:
    for lineno, raw in enumerate(fh, 1):
        line = raw.rstrip("\r\n")
        if not line:
            continue
        parts = line.split("  ", 1)
        if len(parts) != 2 or len(parts[0]) != 64 or any(c not in "0123456789abcdef" for c in parts[0]):
            print(f"BIND SEED FAIL: malformed manifest line {lineno}: {line!r}", file=sys.stderr)
            sys.exit(1)
        want_sha, rel = parts
        if os.path.isabs(rel) or ".." in rel.split("/") or rel.startswith("/") or "\\" in rel:
            print(f"BIND SEED FAIL: unsafe manifest path at line {lineno}: {rel!r}", file=sys.stderr)
            sys.exit(1)
        if rel in seen:
            print(f"BIND SEED FAIL: duplicate manifest entry at line {lineno}: {rel}", file=sys.stderr)
            sys.exit(1)
        seen.add(rel)
        s = os.path.join(src, *rel.split("/"))
        if os.path.islink(s) or not os.path.isfile(s):
            print(f"BIND SEED FAIL: missing required bind input in source cache: {rel}", file=sys.stderr)
            sys.exit(1)
        with open(s, "rb") as rf:
            data = rf.read()
        got_sha = hashlib.sha256(data).hexdigest()
        if got_sha != want_sha:
            print(f"BIND SEED FAIL: SHA-256 mismatch in source cache for {rel}: got={got_sha} want={want_sha}", file=sys.stderr)
            sys.exit(1)
        d = os.path.join(dst, *rel.split("/"))
        os.makedirs(os.path.dirname(d), exist_ok=True)
        with open(d, "wb") as wf:
            wf.write(data)
        count += 1

if count == 0:
    print(f"BIND SEED FAIL: manifest is empty: {manifest}", file=sys.stderr)
    sys.exit(1)
print(f"bind seed: copied and SHA-256 verified {count} manifest inputs into {dst}")
PY
