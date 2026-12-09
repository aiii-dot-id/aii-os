from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

from run_stage import build_client


REPO = Path(__file__).resolve().parents[2]


@unittest.skipUnless(all(shutil.which(tool) for tool in ("git", "go")), "requires git and Go")
class BuildClientTest(unittest.TestCase):
    def test_the_stage_builds_the_guest_client_from_its_source(self):
        commit = subprocess.check_output(["git", "-C", str(REPO), "rev-parse", "HEAD"], text=True).strip()
        with tempfile.TemporaryDirectory() as tmp:
            dest = Path(tmp) / "fixture-client"
            build_client(dest, shutil.which("go"), REPO, commit)
            self.assertTrue(dest.is_file())
            self.assertEqual(dest.read_bytes()[:4], b"\x7fELF")


if __name__ == "__main__":
    unittest.main()
