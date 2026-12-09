"""Deterministic capacity and diagnostic fixtures. Never fill a filesystem."""
import contextlib
import io
import json
import os
from pathlib import Path
import runpy
import sys
import tempfile
import unittest
from unittest.mock import patch

gate = runpy.run_path(str(Path(__file__).with_name("gate_space.py")))
policy = json.loads(Path(__file__).with_name("gate_space.json").read_text())
GIB = 1 << 30
roles = [("system disk", "/"), ("fixture temp", "/work"), ("browser runtime", "/run/user/0")]


class SpaceTests(unittest.TestCase):
    def problems(self, layout, items=roles):
        return gate["inspect_space"](items, policy, lambda path: layout[path])

    def test_measured_floors(self):
        for (role, path), floor in zip(roles, (6 * GIB, 8 * GIB, GIB)):
            with self.subTest(role=role):
                def admit(free):
                    return self.problems({path: (1, free, 100 * GIB, 1)}, [(role, path)])
                refusal, = admit(floor - 1)
                self.assertEqual(refusal["required"], floor)
                self.assertEqual(admit(floor), [])

    def test_separate_root_and_runtime_admissions(self):
        layout = {p: (i, 10*GIB, 100*GIB, 1) for i, (_, p) in enumerate(roles)}
        for role, path in roles:
            with self.subTest(role=role):
                bad = dict(layout)
                bad[path] = (layout[path][0], 0, 100*GIB, 1)
                findings = self.problems(bad)
                self.assertEqual([[(role, path)]], [r["paths"] for r in findings])

    def test_shared_mount_takes_strictest_in_both_orders(self):
        for items in (roles, list(reversed(roles))):
            layout = {p: (5, 8*GIB-1, 100*GIB, 1) for _, p in items}
            failure, = self.problems(layout, items)
            self.assertEqual(failure["required"], 8*GIB)
            self.assertEqual(len(failure["paths"]), 3)
            self.assertEqual([], self.problems({p: (5, 8*GIB, 100*GIB, 1) for _, p in items}, items))

    def test_store_floor_uses_smaller_volume_share(self):
        r, = self.problems({"/work": (1, 0, 8*GIB, 1)}, [roles[1]])
        self.assertEqual(r["required"], 6*GIB+8*GIB*15//100)

    def test_inode_exhaustion_and_unreported_inodes(self):
        for n, refused in ((0, True), (1, False), (None, False)):
            with self.subTest(n=n):
                layout = {p: (i, 20*GIB, 100*GIB, n) for i, (_, p) in enumerate(roles)}
                self.assertEqual(bool(self.problems(layout)), refused)

    def test_missing_or_relative_runtime_is_refused(self):
        with tempfile.TemporaryDirectory() as temp, patch.object(sys, "platform", "linux"):
            for path in ("relative", temp+"/missing"):
                with patch.dict(os.environ, XDG_RUNTIME_DIR=path):
                    with self.assertRaises((ValueError, FileNotFoundError)):
                        gate["check"]("browser", temp)

    def test_named_files_ignore_larger_neighbors_symlinks_and_foreign_devices(self):
        with tempfile.TemporaryDirectory() as parent:
            folder = Path(parent).resolve()
            approved = folder / "evidence"
            approved.mkdir()
            known = approved / "gate.log"
            with known.open("wb") as f:
                f.write(b"x"*4096)
                f.truncate(2**20)
            private = folder / "unrelated-private-name"
            private.write_bytes(b"x"*65536)
            (approved / "scope.log").symlink_to(private)
            (approved / "unlisted-private-name").write_bytes(b"x"*65536)
            alias = folder / "link-to-evidence"
            alias.symlink_to(approved, target_is_directory=True)
            device = folder.stat().st_dev
            named = gate["named_files"]
            with patch.object(os, "scandir", side_effect=AssertionError("directory enumerated")):
                self.assertEqual(list(named(approved,gate["GATE_LOGS"],device)),[(str(known),known.stat().st_blocks*512)])
                self.assertEqual(list(named(alias,gate["GATE_LOGS"],device)),[])
                self.assertEqual(list(named(approved,gate["GATE_LOGS"],device + 1)),[])
                output=io.StringIO()
                with contextlib.redirect_stdout(output):
                    gate["diagnostic_worker"](folder,device,None,approved)
                self.assertIn(str(known),output.getvalue())
                self.assertNotIn("private-name",output.getvalue())

    def test_unlinked_speech_fd_requires_exact_log_name_and_device(self):
        with tempfile.TemporaryDirectory() as tmp:
            base = Path(tmp).resolve()
            unit = base / "cgroup.procs"
            unit.write_text("23\n")
            process = base / "23"
            fds = process / "fd"
            fds.mkdir(parents=True)
            (process / "exe").symlink_to("/usr/bin/speech-dispatcher")
            log = base / "speech-dispatcher/log/speech-dispatcher.log (deleted)"
            log.parent.mkdir(parents=True)
            log.write_bytes(b"x"*4096)
            private = base / "other-private (deleted)"
            private.write_bytes(b"x"*65536)
            (fds/"1").symlink_to(private)
            (fds/"2").symlink_to(log)
            device = base.stat().st_dev
            entries = gate["open_speech_logs"]
            self.assertEqual(list(entries(base,device,unit,base)), [(str(log),log.stat().st_blocks*512)])
            self.assertEqual(list(entries(base,device+1,unit,base)), [])
            (fds/"2").unlink()
            self.assertEqual(list(entries(base,device,unit,base)), [])

    def test_refusal_precedes_any_optional_lookup_and_remains_on_diagnostic_failure(self):
        result = {"paths":[("fixture temp",Path("/tmp"))],"device":3,"required":1234,"free":17,"no_inodes":False}
        log = io.StringIO()
        def offline(*_):
            self.assertIn("17 available bytes, 1234 required bytes",log.getvalue())
            raise OSError("diagnostic unavailable")
        with patch.dict(gate["check"].__globals__,inspect_space=lambda *args:[result],diagnose=offline,mount_of=lambda p:self.fail("mount lookup in admitting parent")),contextlib.redirect_stderr(log):
            self.assertEqual(gate["check"]("disk","/tmp"),1)
        self.assertIn("diagnostic unavailable",log.getvalue())

    def test_worker_deadline_retains_partial_measurement(self):
        import subprocess
        from unittest.mock import Mock
        proc = Mock()
        proc.communicate.side_effect = subprocess.TimeoutExpired("scan",2,output=b'{"allocated_bytes":99,"path":"/gate/gate.log"}\n')
        proc.wait.side_effect = subprocess.TimeoutExpired("scan",0.2)
        with patch.object(subprocess,"Popen",return_value=proc):
            msg = gate["diagnose"](Path("/"),1,None,None)
        proc.kill.assert_called_once()
        self.assertIn("mount unresolved",msg)
        self.assertIn("partial scan",msg)
        self.assertIn("99 allocated bytes",msg)


if __name__ == "__main__":
    unittest.main()
