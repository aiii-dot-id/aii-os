import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

from check_turn import IncompleteReceipt
from package_identity import inspect_package, sha256


@unittest.skipUnless(all(shutil.which(tool) for tool in ("git", "dpkg-deb", "go")),
                     "requires git, dpkg-deb and Go")
class PackageIdentityTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(tmp.cleanup)
        root = Path(tmp.name)
        cls.repo = root / "source"
        cls.repo.mkdir()
        source_unit = cls.repo / "packaging/deb/aii-os@.service"
        source_unit.parent.mkdir(parents=True)
        source_unit.write_text("[Service]\nExecStart=/usr/bin/aii\n")
        (cls.repo / "VERSION").write_text("0.1.0-m.1\n")
        (cls.repo / "go.mod").write_text("module github.com/aiii-dot-id/aii-os\n\ngo 1.20\n")
        main = cls.repo / "cmd/aii/main.go"
        main.parent.mkdir(parents=True)
        main.write_text("package main\nfunc main() {}\n")
        git = ["git", "-C", str(cls.repo)]
        subprocess.run(git + ["init", "-q"], check=True)
        subprocess.run(git + ["add", "."], check=True)
        git_commit = git + ["-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
                            "-c", "commit.gpgsign=false", "commit", "-q", "-m"]
        subprocess.run(git_commit + ["fixture source"], check=True)
        cls.pin = subprocess.check_output(git + ["rev-parse", "HEAD"], text=True).strip()
        stage = root / "stage"
        cls.binary = stage / "usr/bin/aii"
        cls.binary.parent.mkdir(parents=True)
        env = dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0", GOWORK="off",
                   GOTOOLCHAIN="local", GOPROXY="off", GOFLAGS="")
        subprocess.run(["go", "build", "-buildvcs=true", "-o", str(cls.binary), "./cmd/aii"],
                       cwd=cls.repo, env=env, timeout=60, check=True)
        control = stage / "DEBIAN/control"
        control.parent.mkdir()
        control.write_text("Package: aii-os\nVersion: 0.1.0~m.1\nArchitecture: amd64\n"
                           "Maintainer: Fixture <fixture@example.invalid>\nDescription: Test package\n")
        unit = stage / "usr/lib/systemd/user/aii-os@.service"
        unit.parent.mkdir(parents=True)
        shutil.copyfile(source_unit, unit)
        def build(name):
            dest = root / name
            subprocess.run(["dpkg-deb", "-Znone", "--build", "--root-owner-group", stage, dest],
                           check=True, stdout=subprocess.DEVNULL)
            return dest
        cls.package = build("base.deb")
        unit.write_text("[Service]\nExecStart=/other\n")
        cls.other_unit = build("changed.deb")
        subprocess.run(git_commit[:-1] + ["--allow-empty", "-m", "other revision"], check=True)
        cls.other_pin = subprocess.check_output(git + ["rev-parse", "HEAD"], text=True).strip()

    def test_pin_and_package_bytes(self):
        info = inspect_package(self.package, self.pin, self.repo, "go")
        self.assertEqual(info["package_sha256"], sha256(self.package))
        self.assertEqual(info["executable_sha256"], sha256(self.binary))
        self.assertEqual(info["source_commit"], self.pin)
        self.assertEqual(info["debian_version"], "0.1.0~m.1")

    def test_replaced_unit(self):
        with self.assertRaisesRegex(IncompleteReceipt, "unit differs"):
            inspect_package(self.other_unit, self.pin, self.repo, "go")

    def test_wrong_build_same_unit(self):
        with self.assertRaisesRegex(IncompleteReceipt, "binary does not identify"):
            inspect_package(self.package, self.other_pin, self.repo, "go")
