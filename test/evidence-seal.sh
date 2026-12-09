#!/bin/sh
# Seal a finished evidence directory. The gate and the checkpoint fixtures also
# invoke this file with sh. Keep the platform checksum utility's on-disk format.
exec python3 -I -B - "${1:?evidence directory}" <<'PY'
import fcntl
import os
import shutil
import subprocess
import sys
import tempfile


def seal(directory):
    os.chdir(directory)
    # A second sealer may see the staging file only after the first exits.
    # Lock the directory itself so the lock adds nothing to the evidence.
    dir_fd = os.open(".", os.O_RDONLY)
    try:
        fcntl.flock(dir_fd, fcntl.LOCK_EX)
        return seal_locked()
    finally:
        os.close(dir_fd)


def seal_locked():
    listing = subprocess.run(["find", ".", "-type", "f", "!", "-path", "./SHA256SUMS",
                              "-print0"], stdout=subprocess.PIPE, check=True).stdout
    if listing and not listing.endswith(b"\0"):
        raise ValueError("incomplete evidence file list")
    names = sorted(item[2:] for item in listing.split(b"\0")[:-1])
    # Darwin's sha256sum prints literal newlines in filenames. Its bundled
    # shasum writes and strictly verifies one escaped record per filename.
    checker = ["shasum", "-a", "256"]
    if sys.platform != "darwin" and shutil.which("sha256sum"):
        checker = ["sha256sum"]
    manifest = bytearray()
    escaped = bytearray()
    for name in names:
        # Both checksum tools interpret a lone dash as standard input.
        operand = b"./-" if name == b"-" else name
        record = subprocess.run([*checker, "--", operand], stdout=subprocess.PIPE,
                                stdin=subprocess.DEVNULL, check=True).stdout
        if not record.endswith(b"\n") or record.count(b"\n") != 1:
            raise ValueError("incomplete checksum record for %r" % name)
        manifest.extend(record)
        if record.startswith(b"\\"):
            escaped.extend(record)
    if escaped:
        # Some checksum tools emit escaped names but skip those records, even
        # returning zero if an ordinary name also passed. Require strict
        # verification of just these exceptional names before publishing.
        result = subprocess.run([*checker, "--strict", "-c", "-"], input=escaped,
                                stdout=subprocess.DEVNULL)
        if result.returncode:
            raise ValueError("the checksum reader cannot verify the escaped file names")

    # Finish the inventory before creating a private same-filesystem staging
    # file. A leftover SHA256SUMS.tmp from an older run is ordinary evidence.
    fd, stage = tempfile.mkstemp(prefix=".evidence-seal-", dir=".")
    try:
        with os.fdopen(fd, "wb") as out:
            mask = os.umask(0o077)
            os.umask(mask)
            os.fchmod(out.fileno(), 0o666 & ~mask)
            out.write(manifest)
            out.flush()
            os.fsync(out.fileno())
        os.replace(stage, "SHA256SUMS")
    finally:
        if os.path.exists(stage):
            os.unlink(stage)
    return len(names)


try:
    count = seal(sys.argv[1])
except (OSError, ValueError, subprocess.CalledProcessError) as error:
    sys.exit("could not seal %s: %s" % (sys.argv[1], error))
print("sealed %d files in %s" % (count, sys.argv[1]))
PY
