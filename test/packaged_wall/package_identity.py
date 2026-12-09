"""Identify the exact Debian release artifact used by the packaged-service VM test."""
import argparse
import hashlib
import json
from pathlib import Path, PurePosixPath
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile

from check_turn import require


UNIT = "usr/lib/systemd/user/aii-os@.service"
EXE = "usr/bin/aii"


def run(*args):
    return subprocess.check_output(args, timeout=90)


def sha256(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def inspect_package(package, commit, checkout, go):
    require(re.fullmatch("[0-9a-f]{40}", commit), "expected full source commit")
    git = ("git", "-C", str(checkout))
    require(run(*git, "rev-parse", f"{commit}^{{commit}}").decode().strip() == commit,
            "source commit could not be resolved")
    tree = run(*git, "rev-parse", f"{commit}^{{tree}}").decode().strip()
    unit = run(*git, "show", f"{commit}:packaging/deb/aii-os@.service")
    version = run(*git, "show", f"{commit}:VERSION").decode().strip().replace("-", "~", 1)
    with tempfile.TemporaryDirectory() as tmp:
        # Every inspector sees the same bytes, even if another process replaces the input path.
        artifact = Path(tmp) / "candidate.deb"
        with package.open("rb") as source, artifact.open("xb") as dest:
            shutil.copyfileobj(source, dest)
        package_digest = sha256(artifact)
        for key, expected in (("Package", "aii-os"), ("Architecture", "amd64"), ("Version", version)):
            require(run("dpkg-deb", "-f", artifact, key).decode().strip() == expected,
                    f"unexpected Debian {key}")
        binary = Path(tmp) / "aii"
        with tempfile.TemporaryFile() as contents:
            subprocess.run(["dpkg-deb", "--fsys-tarfile", artifact], stdout=contents,
                           timeout=90, check=True)
            contents.seek(0)
            with tarfile.open(fileobj=contents, mode="r:") as archive:
                selected = {}
                for member in archive:
                    name = str(PurePosixPath(member.name))
                    if name in (EXE, UNIT):
                        require(name not in selected and member.isfile(), f"invalid package member {name}")
                        selected[name] = member
                require(set(selected) == {EXE, UNIT}, "missing executable or unit")
                require(selected[UNIT].size == len(unit) and
                        archive.extractfile(selected[UNIT]).read() == unit, "unit differs from source")
                # Copy exactly this member into a fresh non-executable file for go version -m.
                with binary.open("xb") as sink, archive.extractfile(selected[EXE]) as source:
                    while data := source.read(1024 * 1024):
                        sink.write(data)
        lines = {line.strip() for line in run(go, "version", "-m", binary).decode().splitlines()}
        require({"path\tgithub.com/aiii-dot-id/aii-os/cmd/aii",
                 "build\tvcs=git", f"build\tvcs.revision={commit}", "build\tvcs.modified=false",
                 "build\tGOOS=linux", "build\tGOARCH=amd64"} <= lines,
                "packaged binary does not identify the clean Linux amd64 source")
        exe_digest = sha256(binary)
    return {"package_sha256": package_digest, "executable_sha256": exe_digest,
            "unit_sha256": hashlib.sha256(unit).hexdigest(), "debian_version": version,
            "source_commit": commit, "source_tree": tree}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("package", type=Path)
    parser.add_argument("source_commit")
    parser.add_argument("checkout", type=Path)
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    try:
        result = inspect_package(args.package, args.source_commit, args.checkout, args.go)
    except (ValueError, OSError, subprocess.SubprocessError, tarfile.TarError) as exc:
        parser.exit(2, f"INVALID_PACKAGE_IDENTITY: {exc}\n")
    print(json.dumps(result, sort_keys=True))


if __name__ == "__main__":
    main()
