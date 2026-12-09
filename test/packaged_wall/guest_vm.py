"""Run one guest VM child with race-free parent-death binding and reaped shutdown."""
import argparse
import ctypes
import os
import select
import signal
import subprocess
import sys

PR_SET_PDEATHSIG = 1
_LIBC = ctypes.CDLL(None, use_errno=True)
_LIBC.prctl.argtypes = [ctypes.c_int, ctypes.c_ulong, ctypes.c_ulong, ctypes.c_ulong, ctypes.c_ulong]
_LIBC.prctl.restype = ctypes.c_int


def arm_pdeathsig_or_exit(expected_ppid):
    if _LIBC.prctl(PR_SET_PDEATHSIG, signal.SIGKILL, 0, 0, 0) != 0:
        err = ctypes.get_errno()
        raise OSError(err, os.strerror(err))
    if os.getppid() != expected_ppid:
        return False
    return True


def _control_eof(fd):
    r, _, _ = select.select([fd], [], [], 0)
    if not r:
        return False
    return os.read(fd, 1) == b""


def _sentinel_fds():
    raw = os.environ.get("AII_WALL_SENTINEL_FD", "").strip()
    if not raw:
        return ()
    fd = int(raw)
    if fd <= 2:
        raise ValueError(f"invalid sentinel fd {fd}")
    os.fstat(fd)
    return (fd,)


def _stop_and_reap(proc, pfd, grace):
    if proc.poll() is None:
        try:
            signal.pidfd_send_signal(pfd, signal.SIGTERM)
        except ProcessLookupError:
            pass
        if proc.poll() is None:
            r, _, _ = select.select([pfd], [], [], grace)
            if not r and proc.poll() is None:
                try:
                    signal.pidfd_send_signal(pfd, signal.SIGKILL)
                except ProcessLookupError:
                    pass
    return proc.wait()


def _close_stray_fds(keep):
    try:
        entries = os.listdir("/proc/self/fd")
    except OSError:
        return
    for name in entries:
        try:
            fd = int(name)
        except ValueError:
            continue
        if fd > 2 and fd not in keep:
            try:
                os.close(fd)
            except OSError:
                pass


def run_supervised(parent_pid, cmd, grace=5.0, control_fd=0):
    if not arm_pdeathsig_or_exit(parent_pid):
        return 1
    pass_fds = _sentinel_fds()
    _close_stray_fds({control_fd, *pass_fds})
    if _control_eof(control_fd):
        return 0
    sig_r, sig_w = os.pipe()
    os.set_blocking(sig_r, False)
    os.set_blocking(sig_w, False)
    prev_wfd = signal.set_wakeup_fd(sig_w, warn_on_full_buffer=False)
    prev_term = signal.signal(signal.SIGTERM, lambda *_: None)
    prev_int = signal.signal(signal.SIGINT, lambda *_: None)
    sup_pid = os.getpid()

    def _child_preexec():
        if _LIBC.prctl(PR_SET_PDEATHSIG, signal.SIGKILL, 0, 0, 0) != 0:
            os._exit(127)
        if os.getppid() != sup_pid:
            os._exit(127)

    proc = None
    pfd = None
    try:
        proc = subprocess.Popen(cmd, stdin=subprocess.DEVNULL, pass_fds=pass_fds, preexec_fn=_child_preexec)
        pfd = os.pidfd_open(proc.pid, 0)
        while True:
            r, _, _ = select.select([control_fd, pfd, sig_r], [], [])
            if pfd in r:
                return proc.wait()
            if sig_r in r:
                _stop_and_reap(proc, pfd, grace)
                return 124
            if control_fd in r:
                data = os.read(control_fd, 64)
                if data == b"":
                    _stop_and_reap(proc, pfd, grace)
                    return 0
    finally:
        if proc is not None and pfd is not None:
            _stop_and_reap(proc, pfd, grace)
            os.close(pfd)
        elif proc is not None:
            proc.kill()
            proc.wait()
        signal.set_wakeup_fd(prev_wfd)
        signal.signal(signal.SIGTERM, prev_term)
        signal.signal(signal.SIGINT, prev_int)
        os.close(sig_r)
        os.close(sig_w)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--parent-pid", type=int, required=True)
    parser.add_argument("--grace", type=float, default=5.0)
    parser.add_argument("cmd", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    cmd = list(args.cmd)
    if cmd and cmd[0] == "--":
        cmd = cmd[1:]
    if not cmd:
        parser.error("missing guest command")
    return run_supervised(args.parent_pid, cmd, grace=args.grace)


if __name__ == "__main__":
    sys.exit(main())
