import contextlib
import hashlib
import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest import mock

import test_stage_verdict as tsv
import verify_stage

HERE = Path(__file__).resolve().parent
CALL = "call_d601_shell"
LINK_CODE = "SHELL_CREDENTIAL_LOCATION_LINK"
LINK_TEXT = ("Error: the shell did not run: the credential location /home/u/.config/gcloud is a link to "
             "/home/u/vault/gcloud-real, and the shell may change the folder that link is in, so one command could "
             "remove or rename the link and the next could read /home/u/vault/gcloud-real. To fix it, put a real "
             "folder at /home/u/.config/gcloud in place of the link.")
WANT = ("PACKAGED_SHELL_REFUSED_CREDENTIAL_LINK: service refused call_d601_shell before execution: "
        "a credential location is a link\n")


def refused_record(command):
    args = "→ shell(" + json.dumps({"command": command}) + ")"
    details = dict(tool="shell", provider_call_id=CALL)
    rows = [dict(kind="tool_call", id="a", source_id="s", turn_id="t", content=args, details=details),
            dict(kind="tool_result", id="b", related_id="a", source_id="s", turn_id="t",
                 content=args + "\n← " + LINK_TEXT, outcome="refused",
                 details=dict(details, reason_code=LINK_CODE))]
    events = [dict(kind="completion", call=CALL, issued=True, tools=["shell"], marker=True),
              dict(kind="completion", call=CALL, issued=False, returned=1, marker=True, result=[LINK_TEXT])]
    return json.dumps(rows), "\n".join(map(json.dumps, events))


def cli(*argv):
    proc = subprocess.run([sys.executable, "-B", *map(str, argv)], capture_output=True, text=True, timeout=10,
                          cwd=HERE)
    print(f"N22_ROW r9-5b {Path(argv[0]).name} {' '.join(map(str, argv[1:-1]))}: rc={proc.returncode} "
          f"stdout={proc.stdout!r} stderr={proc.stderr!r}", file=sys.stderr)
    return proc.returncode, proc.stdout, proc.stderr


class LinkRefusalCommandLineTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.folder = Path(temp.name)

    def test_check_turn_cli_exits_3_with_its_sentence_on_a_link_refusal(self):
        rows, traffic = refused_record("printf stock-shell-ok")
        (self.folder / "tool-records.json").write_text(rows)
        (self.folder / "requests.jsonl").write_text(traffic)
        got = cli(HERE / "check_turn.py", self.folder)
        self.assertEqual(got, (3, "", WANT), "N22 r9-5b check_turn.py on a link refusal")

    def test_check_archive_cli_exits_3_with_its_sentence_on_a_link_refusal(self):
        rows, traffic = refused_record("printf stock-shell-ok")
        path = self.folder / "guest-evidence.tar"
        with tarfile.open(path, "w") as archive:
            for name, content in (("arms/clean-stock-shipped/tool-records.json", rows),
                                  ("arms/clean-stock-shipped/requests.jsonl", traffic)):
                member = tarfile.TarInfo("./" + name)
                data = content.encode()
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
        (self.folder / "verified.json").write_text(json.dumps({"archive_sha256": hashlib.sha256(path.read_bytes()).hexdigest()}))
        got = cli(HERE / "check_archive.py", "positive", self.folder)
        self.assertEqual(got, (3, "", WANT), "N22 r9-5b check_archive.py positive on a link refusal")


class StageLevelLinkRefusalTest(unittest.TestCase):
    LINK_TEXT = LINK_TEXT
    arm = tsv.GuestVerdictTest.arm

    def setUp(self):
        tsv.GuestVerdictTest.setUp(self)
        self.arm(tsv.NORMAL, False, link=True)

    def test_stage_level_path_still_exits_1_on_the_same_link_refusal(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        root = Path(temp.name)
        guest = self.folder
        with tarfile.open(guest / "guest-evidence.tar", "w") as archive:
            for name, value in self.files.items():
                member = tarfile.TarInfo(name)
                data = value.encode()
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
        image = root / "fixtures" / f"{self.release}.qcow2"
        image.parent.mkdir()
        image.write_bytes(b"n22-r9-5b stand-in image\n")
        image_sha = hashlib.sha256(image.read_bytes()).hexdigest()
        run_id = "ab" * 16
        evidence = root / "evidence"
        evidence.mkdir()
        (evidence / self.release).symlink_to(guest, target_is_directory=True)
        (guest / "base.json").write_text(json.dumps(dict(ubuntu=self.release, base_sha256=image_sha,
                                                          prerequisite_sha256="p" * 64, run_id=run_id,
                                                          guest_dir=f"/run/{self.release}")))
        try:
            result = tsv.guest_result(guest, self.identity, self.release, self.run)
        except Exception as exc:
            result = {"not-graded": str(exc)}
        (guest / "result.json").write_text(json.dumps(result))
        (evidence / "package.json").write_text(json.dumps(self.identity))
        verdict = "PASS" if result.get("verdict") == "PACKAGED_SHELL_SERVED" else "PACKAGED_SHELL_REFUSED"
        (evidence / "stage.json").write_text(json.dumps(dict(guests=[result], package=self.identity, verdict=verdict)))
        real_result = verify_stage.guest_result

        def graded(folder, identity, release, _run_id):
            return real_result(folder, identity, release, self.run)

        out, err = io.StringIO(), io.StringIO()
        argv = ["verify_stage.py", "--evidence", str(evidence), "--package", "unused.deb", "--fixtures",
                str(root / "fixtures"), "--checkout", "unused", "--source-commit", "unused"]
        with mock.patch.object(sys, "argv", argv), \
                mock.patch.object(verify_stage, "IMAGES", {self.release: (image_sha, "p" * 64)}), \
                mock.patch.object(verify_stage, "inspect_package", lambda *a: self.identity), \
                mock.patch.object(verify_stage, "frozen_measurements", lambda *a: {}), \
                mock.patch.object(verify_stage, "check_chain", lambda *a: None), \
                mock.patch.object(verify_stage, "verify_payload", lambda *a: None), \
                mock.patch.object(verify_stage, "guest_result", graded), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = verify_stage.main()
        print(f"N22_ROW r9-5b verify_stage.main on the same record as the normal arm: rc={rc} "
              f"stdout={out.getvalue()!r} stderr={err.getvalue()!r}", file=sys.stderr)
        self.assertEqual((rc, out.getvalue(), err.getvalue()), (1, "PACKAGED_SHELL_REFUSED\n", ""),
                         "N22 r9-5b the stage-level path on a link refusal")


if __name__ == "__main__":
    unittest.main()
