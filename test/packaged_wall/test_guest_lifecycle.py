"""Qualify guest_vm.py and run_stage.py lifecycle guarantees with harmless stand-ins."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest

from run_stage import run_supervised_launcher, wait_sentinel_closed

HERE = Path(__file__).resolve().parent
GUEST_VM = HERE / "guest_vm.py"


def _pid_alive(pid):
    try:
        status = Path(f"/proc/{pid}/status").read_text()
    except (FileNotFoundError, ProcessLookupError):
        # Gone before the open, or between the open and the read (ESRCH).
        return False
    for line in status.splitlines():
        if line.startswith("State:"):
            return "Z" not in line
    return True


def _wait_file(path, timeout=5.0):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if path.exists() and path.read_text().strip():
            return path.read_text().strip()
        time.sleep(0.02)
    raise AssertionError(f"timed out waiting for {path}")


def _write_ordinary_launcher(td, pid_file, done_file):
    standin = (
        "import os, pathlib, signal, sys, time; "
        "signal.signal(signal.SIGTERM, signal.SIG_IGN); "
        "pathlib.Path(sys.argv[1]).write_text(str(os.getpid())); "
        "time.sleep(60)"
    )
    launcher = td / "launcher.sh"
    launcher.write_text(
        f"""#!/usr/bin/env bash
set -euo pipefail
ctl_w=
close_sentinel() {{
  local sfd="${{AII_WALL_SENTINEL_FD:-}}"
  if [[ "$sfd" =~ ^[0-9]+$ ]] && (( sfd > 2 )); then
    exec {{sfd}}>&- 2>/dev/null || :
  fi
}}
cleanup() {{
  local code=$?
  trap - EXIT TERM INT
  if [[ -n "$ctl_w" ]]; then
    exec {{ctl_w}}>&- || :
    ctl_w=
  fi
  wait || :
  close_sentinel
  printf 'reaped\n' > "{done_file}"
  exit "$code"
}}
trap cleanup EXIT
mkfifo -m 600 "$1/vm.ctl"
exec {{ctl_rw}}<>"$1/vm.ctl"
exec {{ctl_w}}>"$1/vm.ctl"
exec {{ctl_r}}<"$1/vm.ctl"
exec {{ctl_rw}}>&-
python3 -I -B "{GUEST_VM}" --parent-pid "$$" --grace 0.3 -- \
  "{sys.executable}" -I -B -c "{standin}" "{pid_file}" \
  <&"$ctl_r" &
exec {{ctl_r}}>&-
close_sentinel
for _ in $(seq 1 100); do [[ -s "{pid_file}" ]] && break; sleep 0.05; done
[[ -s "{pid_file}" ]]
jobs >/dev/null
[[ -n "$(jobs -r)" ]]
"""
    )
    return launcher


class GuestLifecycleTest(unittest.TestCase):
    def _run_ordinary_case(self, extra_pipes=0):
        extra_fds = []
        try:
            for _ in range(extra_pipes):
                extra_fds.extend(os.pipe())
            with tempfile.TemporaryDirectory() as tmp:
                td = Path(tmp)
                pid_file = td / "standin.pid"
                done_file = td / "after_wait.txt"
                launcher = _write_ordinary_launcher(td, pid_file, done_file)
                rc = run_supervised_launcher(
                    ["timeout", "-k", "5s", "30s", "bash", str(launcher), str(td)],
                    cwd=td, log_path=td / "boot.log", sentinel_timeout=5.0,
                )
                self.assertEqual(rc, 0)
                child_pid = int(pid_file.read_text().strip())
                self.assertEqual(done_file.read_text().strip(), "reaped")
                self.assertFalse(_pid_alive(child_pid))
        finally:
            for fd in extra_fds:
                os.close(fd)

    def test_ordinary_shutdown_low_fds(self):
        code = (
            f"import pathlib, sys, tempfile; sys.path.insert(0, {str(HERE)!r}); "
            "from test_guest_lifecycle import GuestLifecycleTest; "
            "t = GuestLifecycleTest(); t._run_ordinary_case(extra_pipes=0)"
        )
        proc = subprocess.run([sys.executable, "-I", "-B", "-c", code], close_fds=True, capture_output=True, text=True, timeout=20)
        self.assertEqual(proc.returncode, 0, proc.stderr)

    def test_ordinary_shutdown_with_extra_open_fds(self):
        self._run_ordinary_case(extra_pipes=12)

    def test_early_launcher_loss_before_pdeathsig_never_starts_child(self):
        with tempfile.TemporaryDirectory() as tmp:
            td = Path(tmp)
            marker = td / "started.txt"
            r_ctl, w_ctl = os.pipe()
            sent_r, sent_w = os.pipe()
            os.set_inheritable(sent_w, True)
            env = dict(os.environ, AII_WALL_SENTINEL_FD=str(sent_w))
            proc = None
            try:
                proc = subprocess.Popen(
                    [sys.executable, "-I", "-B", str(GUEST_VM), "--parent-pid", "1", "--",
                     sys.executable, "-I", "-B", "-c",
                     f"import pathlib; pathlib.Path({str(marker)!r}).write_text('started')"],
                    stdin=r_ctl, env=env, pass_fds=(sent_w,),
                )
                os.close(r_ctl)
                r_ctl = -1
                os.close(sent_w)
                sent_w = -1
                rc = proc.wait(timeout=10)
                self.assertEqual(rc, 1)
                wait_sentinel_closed(sent_r, timeout=5.0)
            finally:
                if proc is not None and proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=5)
                if r_ctl >= 0:
                    os.close(r_ctl)
                os.close(w_ctl)
                if sent_w >= 0:
                    os.close(sent_w)
                os.close(sent_r)
            self.assertFalse(marker.exists())

    def test_midrun_launcher_sigkill_ends_owned_child_without_unrelated_sentinel_leak(self):
        with tempfile.TemporaryDirectory() as tmp:
            td = Path(tmp)
            pid_file = td / "standin.pid"
            unrelated_pid_file = td / "unrelated.pid"
            standin = (
                "import os, pathlib, signal, sys, time; "
                "signal.signal(signal.SIGTERM, signal.SIG_IGN); "
                "pathlib.Path(sys.argv[1]).write_text(str(os.getpid())); "
                "time.sleep(60)"
            )
            unrelated = (
                "import os, pathlib, sys, time; "
                "pathlib.Path(sys.argv[1]).write_text(str(os.getpid())); "
                "time.sleep(2)"
            )
            launcher = td / "launcher.sh"
            launcher.write_text(
                f"""#!/usr/bin/env bash
set -euo pipefail
close_sentinel() {{
  local sfd="${{AII_WALL_SENTINEL_FD:-}}"
  if [[ "$sfd" =~ ^[0-9]+$ ]] && (( sfd > 2 )); then
    exec {{sfd}}>&- 2>/dev/null || :
  fi
}}
mkfifo -m 600 "$1/vm.ctl"
exec {{ctl_rw}}<>"$1/vm.ctl"
exec {{ctl_w}}>"$1/vm.ctl"
exec {{ctl_r}}<"$1/vm.ctl"
exec {{ctl_rw}}>&-
python3 -I -B "{GUEST_VM}" --parent-pid "$$" --grace 0.3 -- \
  "{sys.executable}" -I -B -c "{standin}" "{pid_file}" \
  <&"$ctl_r" &
exec {{ctl_r}}>&-
close_sentinel
"{sys.executable}" -I -B -c "{unrelated}" "{unrelated_pid_file}" >/dev/null 2>&1 &
while :; do read -t 1 || :; done
"""
            )
            sent_r, sent_w = os.pipe()
            os.set_inheritable(sent_w, True)
            env = dict(os.environ, AII_WALL_SENTINEL_FD=str(sent_w))
            proc = None
            try:
                proc = subprocess.Popen(
                    ["bash", str(launcher), str(td)],
                    env=env, pass_fds=(sent_w,), start_new_session=True,
                )
                os.close(sent_w)
                sent_w = -1
                child_pid = int(_wait_file(pid_file))
                _wait_file(unrelated_pid_file)
                self.assertTrue(_pid_alive(child_pid))
                proc.kill()
                proc.wait(timeout=10)
                wait_sentinel_closed(sent_r, timeout=1.0)
            finally:
                if proc is not None and proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=5)
                if sent_w >= 0:
                    os.close(sent_w)
                os.close(sent_r)
            # Killed through its parent-death signal, the child is reaped by no one here. Its files, the sentinel
            # among them, close in the kernel before it becomes a zombie, so the sentinel can read closed while
            # /proc still shows it running for a moment. Wait a bounded two seconds for it to be gone.
            deadline = time.monotonic() + 2.0
            while _pid_alive(child_pid) and time.monotonic() < deadline:
                time.sleep(0.01)
            self.assertFalse(_pid_alive(child_pid))

    def test_supervisor_interruption_still_reaps_and_verifies_sentinel(self):
        with tempfile.TemporaryDirectory() as tmp:
            td = Path(tmp)
            pid_file = td / "standin.pid"
            standin = (
                "import os, pathlib, signal, sys, time; "
                "signal.signal(signal.SIGTERM, signal.SIG_IGN); "
                "pathlib.Path(sys.argv[1]).write_text(str(os.getpid())); "
                "time.sleep(60)"
            )
            launcher = td / "launcher.sh"
            launcher.write_text(
                f"""#!/usr/bin/env bash
set -euo pipefail
ctl_w=
close_sentinel() {{
  local sfd="${{AII_WALL_SENTINEL_FD:-}}"
  if [[ "$sfd" =~ ^[0-9]+$ ]] && (( sfd > 2 )); then
    exec {{sfd}}>&- 2>/dev/null || :
  fi
}}
cleanup() {{
  local code=$?
  trap - EXIT TERM INT
  if [[ -n "$ctl_w" ]]; then
    exec {{ctl_w}}>&- || :
    ctl_w=
  fi
  wait || :
  close_sentinel
  exit "$code"
}}
trap cleanup EXIT
trap 'exit 124' TERM INT
mkfifo -m 600 "$1/vm.ctl"
exec {{ctl_rw}}<>"$1/vm.ctl"
exec {{ctl_w}}>"$1/vm.ctl"
exec {{ctl_r}}<"$1/vm.ctl"
exec {{ctl_rw}}>&-
python3 -I -B "{GUEST_VM}" --parent-pid "$$" --grace 0.3 -- \
  "{sys.executable}" -I -B -c "{standin}" "{pid_file}" \
  <&"$ctl_r" &
exec {{ctl_r}}>&-
close_sentinel
while :; do read -t 1 || :; done
"""
            )
            def _interrupt_after_start(proc):
                _wait_file(pid_file)
                raise KeyboardInterrupt("simulated supervisor interruption")

            with self.assertRaises(KeyboardInterrupt):
                run_supervised_launcher(
                    ["timeout", "-k", "5s", "30s", "bash", str(launcher), str(td)],
                    cwd=td, log_path=td / "boot.log", sentinel_timeout=5.0,
                    wait_fn=_interrupt_after_start,
                )
            child_pid = int(pid_file.read_text().strip())
            self.assertFalse(_pid_alive(child_pid))

    def test_wait_sentinel_closed_refuses_when_holder_remains(self):
        r_fd, w_fd = os.pipe()
        try:
            with self.assertRaises(ValueError):
                wait_sentinel_closed(r_fd, timeout=0.05)
        finally:
            os.close(w_fd)
            os.close(r_fd)


if __name__ == "__main__":
    unittest.main()
