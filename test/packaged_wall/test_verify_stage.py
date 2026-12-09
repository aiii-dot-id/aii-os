import copy
import hashlib
import io
import json
from pathlib import Path
import tarfile
import tempfile
import unittest

from check_turn import IncompleteReceipt
from run_stage import check_chain, guest_sources, signed_fixtures
from verify_stage import verify_payload


def digest(data):
    return hashlib.sha256(data).hexdigest()


class PayloadTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.folder = Path(tmp.name)
        self.items = {"candidate.deb": b"package", "bubblewrap.deb": b"prerequisite",
                      "run-id": b"id\n", "expected-release": b"24.04.4\n"}
        measurement_names = set(guest_sources()) | set(signed_fixtures()) | {"fixture-client"}
        self.measurements = {name: digest(name.encode()) for name in measurement_names}
        self.items.update({name: name.encode() for name in measurement_names})
        self.identity = {"package_sha256": digest(b"package")}
        self.prerequisite = digest(b"prerequisite")

    def seal(self, items):
        inventory = "".join(f"{digest(data)}  {name}\n" for name, data in sorted(items.items())).encode()
        (self.folder/"payload-files.sha256").write_bytes(inventory)
        with tarfile.open(self.folder/"payload.tar", "w") as archive:
            for name, data in dict(items, **{"payload.sha256": inventory}).items():
                member = tarfile.TarInfo(name)
                member.size = len(data)
                archive.addfile(member, io.BytesIO(data))
        line = digest((self.folder/"payload.tar").read_bytes())+"  payload.tar\n"
        (self.folder/"inputs.sha256").write_text(line)

    def read(self):
        verify_payload(self.folder, self.identity, "24.04.4", "id",
                       self.prerequisite, self.measurements)

    def test_complete_payload(self):
        self.seal(self.items)
        self.read()

    def test_resealed_omission_or_substitution(self):
        for name in ("guest-check", "observe_exec.py", "fixture-client", "provider.py", "rows.py",
                     "snapshot.py", "signed-fixture/ring0", "candidate.deb", "bubblewrap.deb",
                     "expected-release", "run-id"):
            for remove in (True, False):
                with self.subTest(name=name, remove=remove):
                    items = self.items.copy()
                    if remove:
                        del items[name]
                    else:
                        items[name] = b"replacement"
                    self.seal(items)
                    with self.assertRaises(IncompleteReceipt):
                        self.read()
        self.seal(dict(self.items, unrecognized=b"extra"))
        with self.assertRaises(IncompleteReceipt):
            self.read()


class BackingChainTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        self.folder = root/"24.04.4"
        self.folder.mkdir()
        self.other = root/"elsewhere"/"24.04.4"
        self.base = root/"pinned.qcow2"
        self.nonce = "a"*32
        def disk(path):
            return {"filename": str(path), "format": "qcow2", "children": [{"name": "file", "info": {
                "format": "file", "filename": str(path), "children": []}}]}
        overlay = disk(self.folder/f"guest-{self.nonce}.qcow2")
        overlay.update({"full-backing-filename": str(self.base), "backing-filename": str(self.base),
                        "backing-filename-format": "qcow2"})
        self.chain = [overlay, disk(self.base)]

    def read(self, chain):
        (self.folder/"chain.json").write_text(json.dumps(chain))
        check_chain(self.folder, self.base, self.nonce)

    def test_expected_chain(self):
        self.read(self.chain)

    def test_missing_or_mismatched_chain(self):
        with self.assertRaises(FileNotFoundError):
            check_chain(self.folder, self.base, self.nonce)
        for name, edit in (
            ("missing leaf", lambda c: c.pop()), ("extra layer", lambda c: c.append(c[1])),
            ("redirect base", lambda c: c[0].update({"full-backing-filename": "/elsewhere"})),
            ("different leaf", lambda c: c[1].update(filename="/other/image")),
            ("leaf is another overlay", lambda c: c[1].update({"backing-filename": "/another"})),
            ("different run", lambda c: c[0].update(filename=str(self.folder/"guest-other.qcow2"))),
            # The overlay and its file child moved to another evidence root that has a folder of the same name: the
            # chain must name the folder the guest ran in, not only its last component.
            ("different root", lambda c: [c[0].update(filename=str(self.other/f"guest-{self.nonce}.qcow2")),
                                          c[0]["children"][0]["info"].update(filename=str(self.other/f"guest-{self.nonce}.qcow2"))]),
            ("unexpected child", lambda c: c[1]["children"][0]["info"].update(filename="/another")),
            ("wrong format", lambda c: c[1].update(format="raw")),
        ):
            with self.subTest(name=name):
                c = copy.deepcopy(self.chain)
                edit(c)
                with self.assertRaises(IncompleteReceipt):
                    self.read(c)
