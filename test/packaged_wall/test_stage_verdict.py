import hashlib
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest

from check_turn import IncompleteReceipt
from stage_verdict import COMMAND, DENIED, guest_result, NORMAL


class GuestVerdictTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.folder = Path(temp.name)
        self.release = "24.04.4"
        self.run = "fixture-run"
        self.unit = "[Service]\nExecStart=/usr/bin/aii\n"
        self.identity = dict(package_sha256="a"*64, executable_sha256="b"*64, debian_version="1.0",
                             unit_sha256=hashlib.sha256(self.unit.encode()).hexdigest())
        for path in ("guest.rc", "diagnostic.rc", "outer.rc"):
            (self.folder/path).write_text("0\n")
        (self.folder/"cleanup.txt").write_text("overlay and disposable keys/seed removed\n")
        self.files = {"journey.rc":"0", "system":"Ubuntu 24.04.4 LTS", "run-id":self.run,
                      "package.sha256":"a"*64+"  candidate.deb", "packages":"aii-os\t1.0\tinstalled",
                      "installed":"b"*64+"  /usr/bin/aii\n"+self.identity["unit_sha256"]+
                      "  /usr/lib/systemd/user/aii-os@.service\n",
                      "launcher-control":"enabled\nunavailable\nrestored\n", "witness-sha256":"c"*64}
        self.arm(NORMAL, True)
        self.arm(DENIED, False)

    LINK_TEXT = ("Error: the shell did not run: the credential location /home/u/.config/gcloud is a link to "
                 "/home/u/vault/gcloud-real, and the shell may change the folder that link is in, so one command could "
                 "remove or rename the link and the next could read /home/u/vault/gcloud-real. To fix it, put a real "
                 "folder at /home/u/.config/gcloud in place of the link.")

    def arm(self, arm, served, link=False):
        call = "call_d601_shell"
        args = "→ shell("+json.dumps({"command":COMMAND})+")"
        output = "stock-shell-ok" if served else self.LINK_TEXT if link else "Error: shell wall unavailable"
        details = dict(tool="shell", provider_call_id=call)
        code = "SHELL_CREDENTIAL_LOCATION_LINK" if link else "SHELL_WALL_UNAVAILABLE"
        outcome = dict(details, exit_status=0) if served else dict(details, reason_code=code)
        rows = [dict(kind="tool_call", id="a", source_id="s", turn_id=arm, content=args, details=details),
                dict(kind="tool_result", id="b", related_id="a", source_id="s", turn_id=arm,
                     content=args+"\n← "+output, outcome="succeeded" if served else "refused", details=outcome)]
        events = [dict(kind="completion", call=call, issued=True, tools=["shell"], marker=True),
                  dict(kind="completion", call=call, issued=False, returned=1, marker=True, result=[output])]
        files = {"tool-records.json":json.dumps(rows), "requests.jsonl":"\n".join(map(json.dumps, events)),
                 "execution.json":json.dumps(dict(before_pid=11, after_pid=13, measured_pids=[12] if served else [],
                                                   device=1, inode=2, witness_sha256="c"*64, client_exit=0)),
                 "fragment":self.unit, "process.sha256":"b"*64+"  /proc/20/exe",
                 "effective":"ActiveState=active\nDropInPaths=\nMainPID=20\nFragmentPath=/usr/lib/systemd/user/aii-os@.service",
                 "service.json":json.dumps(dict(pid=20, uid=[1000]*4, exe="/usr/bin/aii", cgroup="/x/aii-os@identity-0.service")),
                 "client.log":"genesis_response\nchat_receipt\nfinal_response\n"}
        self.files.update({f"arms/{arm}/{name}":data for name, data in files.items()})

    def grade(self):
        with tarfile.open(self.folder/"guest-evidence.tar", "w") as archive:
            for name, value in self.files.items():
                member = tarfile.TarInfo(name)
                data = value.encode()
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
        return guest_result(self.folder, self.identity, self.release, self.run)

    def test_successful_candidate(self):
        self.assertEqual(self.grade()["verdict"], "PACKAGED_SHELL_SERVED")

    def test_measured_baseline(self):
        self.arm(NORMAL, False)
        self.assertEqual(self.grade()["verdict"], "PACKAGED_SHELL_REFUSED")

    def test_bad_negative_prevents_both_verdicts(self):
        for served in (True, False):
            with self.subTest(served=served):
                self.arm(NORMAL, served)
                self.arm(DENIED, True)
                with self.assertRaisesRegex(IncompleteReceipt, "disabled launcher did not refuse"):
                    self.grade()

    def test_link_refusal_does_not_show_the_launcher_disabled(self):
        # N22 r8-1: with the launcher disabled the arm must be refused FOR THE LAUNCHER. A refusal over a linked
        # credential location is said with the launcher enabled too, and must not satisfy the arm.
        for served in (True, False):
            with self.subTest(normal_served=served):
                self.arm(NORMAL, served)
                self.arm(DENIED, False, link=True)
                with self.assertRaisesRegex(IncompleteReceipt, "credential location that is a link"):
                    self.grade()

    def test_link_refusal_of_the_normal_arm_is_a_refusal(self):
        # The normal arm refused over a link, the launcher's arm refused for the launcher: refused, nothing executed.
        self.arm(NORMAL, False, link=True)
        try:
            verdict = self.grade()["verdict"]
        except IncompleteReceipt as exc:
            self.fail(f"a link refusal of the normal arm was read as an invalid receipt: {exc}")
        self.assertEqual(verdict, "PACKAGED_SHELL_REFUSED")

    def test_refusal_cannot_have_executed(self):
        self.arm(NORMAL, False)
        key = f"arms/{NORMAL}/execution.json"
        self.files[key] = json.dumps(dict(json.loads(self.files[key]), measured_pids=[12]))
        with self.assertRaisesRegex(IncompleteReceipt, "number of witnessed executions"):
            self.grade()

    def test_stale_or_inconsistent_guest(self):
        for key in ("package.sha256", "system", "run-id", "packages", "installed",
                    f"arms/{DENIED}/fragment", f"arms/{NORMAL}/process.sha256", f"arms/{NORMAL}/client.log"):
            with self.subTest(key=key):
                value = self.files[key]
                self.files[key] = "other"
                with self.assertRaises(IncompleteReceipt):
                    self.grade()
                self.files[key] = value

    def test_incomplete_cleanup(self):
        (self.folder/"guest.qcow2").touch()
        with self.assertRaisesRegex(IncompleteReceipt, "cleanup"):
            self.grade()
