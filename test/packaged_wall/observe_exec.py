"""Count opens for execution of one benign fixture executable in a Linux guest."""
import argparse
import ctypes
import hashlib
import json
import os
from pathlib import Path
import struct
import subprocess
import sys

# linux/fanotify.h. This observer requests notifications only.
FAN_OPEN_EXEC = 0x1000
METADATA = struct.Struct("=IBBHQii")


def checked(result):
    if result == -1:
        raise OSError(ctypes.get_errno(), os.strerror(ctypes.get_errno()))
    return result


def executions(watch, inode):
    pids = []
    while True:
        try:
            data = os.read(watch, 65536)
        except BlockingIOError:
            return pids
        if not data or len(data) % METADATA.size:
            raise ValueError("incomplete execution notification")
        for length, version, _, header, mask, fd, pid in METADATA.iter_unpack(data):
            if fd < 0:
                raise ValueError("kernel lost execution-event data")
            try:
                if (length, version, header, mask) != (METADATA.size, 3, METADATA.size, FAN_OPEN_EXEC):
                    raise ValueError("unexpected execution notification")
                if not os.path.samestat(inode, os.fstat(fd)) or pid <= 0:
                    raise ValueError("unexpected witness identity")
                pids.append(pid)
            finally:
                os.close(fd)


def calibrate(watch, binary, inode, uid):
    with subprocess.Popen([binary, "stock-shell-ok"], stdout=subprocess.PIPE, user=uid,
                          group=uid, extra_groups=[]) as child:
        out, _ = child.communicate(timeout=10)
        pids = executions(watch, inode)
        if child.returncode != 0 or out != b"stock-shell-ok" or pids != [child.pid]:
            raise ValueError("execution witness missed its positive control")
        return child.pid


def observe(binary, uid, client):
    libc = ctypes.CDLL(None, use_errno=True)
    libc.fanotify_init.argtypes = [ctypes.c_uint, ctypes.c_uint]
    libc.fanotify_mark.argtypes = [ctypes.c_int, ctypes.c_uint, ctypes.c_uint64, ctypes.c_int, ctypes.c_char_p]
    inode = binary.stat()
    digest = hashlib.sha256(binary.read_bytes()).hexdigest()
    watch = checked(libc.fanotify_init(3, os.O_RDONLY | os.O_CLOEXEC))
    try:
        checked(libc.fanotify_mark(watch, 1, FAN_OPEN_EXEC, -100, os.fsencode(binary)))
        before = calibrate(watch, binary, inode, uid)
        result = subprocess.run(client, timeout=65)
        measured = executions(watch, inode)
        after = calibrate(watch, binary, inode, uid)
        if not os.path.samestat(inode, binary.stat()) or hashlib.sha256(binary.read_bytes()).hexdigest() != digest:
            raise ValueError("witness executable changed")
        return dict(before_pid=before, after_pid=after, measured_pids=measured, witness_sha256=digest,
                    device=inode.st_dev, inode=inode.st_ino, client_exit=result.returncode)
    finally:
        os.close(watch)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("uid", type=int)
    parser.add_argument("receipt", type=Path)
    parser.add_argument("client", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    if not args.client:
        parser.error("missing fixture client")
    try:
        result = observe(args.binary, args.uid, args.client)
        with args.receipt.open("x") as out:
            print(json.dumps(result), file=out)
        return 0 if result["client_exit"] == 0 else 2
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        print(f"INVALID_EXECUTION_OBSERVATION: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
