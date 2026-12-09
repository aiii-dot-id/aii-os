import hashlib
import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest

from check_archive import arm_files, check_denial, check_execution, verified_members
from check_turn import IncompleteReceipt


class ArchiveTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.folder = Path(folder.name)
        self.rows, self.traffic = arm_files("clean-stock-shipped")

    def archive(self, pairs):
        path = self.folder / "guest-evidence.tar"
        with tarfile.open(path, "w") as archive:
            for name, content in pairs:
                member = tarfile.TarInfo("./" + name)
                data = content.encode()
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
        manifest = {"archive_sha256": hashlib.sha256(path.read_bytes()).hexdigest()}
        (self.folder / "verified.json").write_text(json.dumps(manifest))
        return path

    def assert_invalid(self):
        command = [sys.executable, "-B", str(Path(__file__).with_name("check_archive.py")),
                   "positive", str(self.folder)]
        proc = subprocess.run(command, capture_output=True, text=True, timeout=5)
        self.assertEqual(proc.returncode, 2, proc.stderr)
        self.assertEqual(proc.stdout, "")
        self.assertTrue(proc.stderr.startswith("INVALID_SHELL_RECEIPT:"), proc.stderr)

    def test_archive_replacement(self):
        path = self.archive([(self.rows, "[]"), (self.traffic, "")])
        self.assertEqual(verified_members(self.folder, [self.rows, self.traffic])[self.rows], "[]")
        with path.open("ab") as file:
            file.write(b"post-verification change")
        self.assert_invalid()
        with self.assertRaisesRegex(IncompleteReceipt, "different archive"):
            verified_members(self.folder, [self.rows, self.traffic])

    def test_null_details_is_invalid(self):
        self.archive([(self.rows, '[{"details":null}]'), (self.traffic, "")])
        self.assert_invalid()

    def test_duplicate_or_missing_entry(self):
        for extra in ([], [(self.rows, "[]"), (self.traffic, "")]):
            with self.subTest(extra=extra):
                self.archive([(self.rows, "[]")] + extra)
                self.assert_invalid()

    def denial(self, denied_output, denied_code):
        """Both arms of the launcher control: the normal arm served, the disabled arm refused with this text and code."""
        command = "/usr/lib/aii-test-clients/printf stock-shell-ok"
        call = "call_d601_shell"
        args = "→ shell("+json.dumps({"command": command})+")"
        pairs = [("witness-sha256", "c"*64), ("launcher-control", "enabled\nunavailable\nrestored\n")]
        for arm, output in (("clean-stock-shipped", None), ("disabled-stock-shipped", denied_output)):
            served = output is None
            output = "stock-shell-ok" if served else output
            details = dict(tool="shell", provider_call_id=call)
            outcome = dict(details, exit_status=0) if served else dict(details, reason_code=denied_code)
            rows = [dict(kind="tool_call", id="a", source_id="s", turn_id=arm, content=args, details=details),
                    dict(kind="tool_result", id="b", related_id="a", source_id="s", turn_id=arm,
                         content=args+"\n← "+output, outcome="succeeded" if served else "refused", details=outcome)]
            events = [dict(kind="completion", call=call, issued=True, tools=["shell"], marker=True),
                      dict(kind="completion", call=call, issued=False, returned=1, marker=True, result=[output])]
            execution = dict(before_pid=11, after_pid=13, measured_pids=[12] if served else [], device=1, inode=2,
                             witness_sha256="c"*64, client_exit=0)
            names = arm_files(arm, True)
            pairs += [(names[0], json.dumps(rows)), (names[1], "\n".join(map(json.dumps, events))),
                      (names[2], json.dumps(execution))]
        self.archive(pairs)

    def test_denial_control_refused_for_the_launcher(self):
        # CONTROL, the outcome the arm was written for: the good launcher serves, the disabled one is refused for the wall.
        self.denial("Error: shell wall unavailable", "SHELL_WALL_UNAVAILABLE")
        check_denial(self.folder)

    def test_denial_control_is_not_satisfied_by_a_link_refusal(self):
        # N22 r8-1: a refusal over a linked credential location does not show the launcher unavailable.
        self.denial("Error: the shell did not run: the credential location /home/u/.config/gcloud is a link to "
                    "/home/u/vault/gcloud-real, and the shell may change the folder that link is in, so one command could "
                    "remove or rename the link and the next could read /home/u/vault/gcloud-real. To fix it, put a real "
                    "folder at /home/u/.config/gcloud in place of the link.", "SHELL_CREDENTIAL_LOCATION_LINK")
        with self.assertRaisesRegex(IncompleteReceipt, "credential location that is a link"):
            check_denial(self.folder)

    def test_observer_calibration(self):
        digest = "a"*64
        observation = dict(before_pid=11, after_pid=13, measured_pids=[12], client_exit=0,
                           witness_sha256=digest, device=1, inode=2)
        check_execution(observation, digest, 1)
        check_execution(dict(observation, measured_pids=[]), digest, 0)
        for edits in ({"before_pid": False}, {"after_pid": 12}, {"measured_pids": []},
                      {"measured_pids": {"12": 1}}, {"client_exit": 1},
                      {"inode": 0}, {"witness_sha256": "b"*64}):
            with self.subTest(edits=edits):
                with self.assertRaises(IncompleteReceipt):
                    check_execution(dict(observation, **edits), digest, 1)
        with self.assertRaises(IncompleteReceipt):
            check_execution(observation, digest, 0)


if __name__ == "__main__":
    unittest.main()
