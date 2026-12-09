"""Re-read the two guest results and verify their release artifact and raw evidence."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile

from check_turn import require
from package_identity import inspect_package, sha256
from run_stage import build_client, check_chain, guest_sources, IMAGES, signed_fixtures
from stage_verdict import guest_result


def verify_payload(guest, identity, release, run_id, prerequisite, measurements):
    path = guest / "payload.tar"
    require((guest/"inputs.sha256").read_text() == f"{sha256(path)}  payload.tar\n", "different guest payload")
    inventory = (guest/"payload-files.sha256").read_bytes()
    with tarfile.open(path, mode="r:") as archive:
        actual = {}
        for member in archive:
            require(member.isfile() and member.name not in actual, "unexpected VM payload member")
            actual[member.name] = hashlib.file_digest(archive.extractfile(member), "sha256").hexdigest()
    require(actual.pop("payload.sha256") == hashlib.sha256(inventory).hexdigest(), "payload inventory changed")
    expected = "".join(f"{digest}  {name}\n" for name, digest in sorted(actual.items())).encode()
    require(expected == inventory, "payload file hashes differ")
    required = dict(measurements)
    required["candidate.deb"] = identity["package_sha256"]
    required["bubblewrap.deb"] = prerequisite
    for name, value in (("run-id", run_id), ("expected-release", release)):
        required[name] = hashlib.sha256((value+"\n").encode()).hexdigest()
    require(actual == required, "VM payload differs from the required measurement inputs")


def frozen_measurements(go, checkout, commit):
    hashes = {name: sha256(path) for name, path in guest_sources().items()}
    hashes.update(signed_fixtures())
    with tempfile.TemporaryDirectory() as tmp:
        client = Path(tmp) / "fixture-client"
        build_client(client, go, checkout, commit)
        hashes[client.name] = sha256(client)
    return hashes


def verify(folder, identity, fixtures, measurements):
    def load(path):
        return json.loads(path.read_text())
    require(load(folder/"package.json") == identity, "record describes another package")
    results = []
    run_ids = set()
    for release, (image, prerequisite) in IMAGES.items():
        guest = folder / release
        base = load(guest/"base.json")
        run_id = base["run_id"]
        require(re.fullmatch(r"[a-f0-9]{32}", run_id) and run_id not in run_ids, "invalid run identity")
        run_ids.add(run_id)
        ran_in = Path(str(base.get("guest_dir")))
        require(base == dict(ubuntu=release, base_sha256=image, prerequisite_sha256=prerequisite,
                             run_id=run_id, guest_dir=str(ran_in)) and ran_in.is_absolute() and
                ran_in.name == release, "wrong guest input identity")
        pinned = (fixtures / f"{release}.qcow2").resolve(strict=True)
        require(sha256(pinned) == image, "wrong Ubuntu base image")
        check_chain(guest, pinned, run_id, ran_in)
        verify_payload(guest, identity, release, run_id, prerequisite, measurements)
        result = guest_result(guest, identity, release, run_id)
        require(load(guest/"result.json") == result, "stored result differs from guest evidence")
        results.append(result)
    verdict = "PASS" if all(r["verdict"] == "PACKAGED_SHELL_SERVED" for r in results) else "PACKAGED_SHELL_REFUSED"
    require(load(folder/"stage.json") == dict(guests=results, package=identity, verdict=verdict),
            "stage verdict differs from raw evidence")
    return verdict


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--evidence", type=Path, required=True)
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--fixtures", type=Path, required=True)
    parser.add_argument("--checkout", type=Path, required=True)
    parser.add_argument("--source-commit", required=True)
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    try:
        identity = inspect_package(args.package, args.source_commit, args.checkout, args.go)
        measurements = frozen_measurements(args.go, args.checkout, args.source_commit)
        verdict = verify(args.evidence, identity, args.fixtures, measurements)
        print(verdict)
        return 0 if verdict == "PASS" else 1
    except (ValueError, OSError, TypeError, KeyError, IndexError, AttributeError, EOFError,
            tarfile.TarError, subprocess.SubprocessError) as exc:
        print(f"INVALID_PACKAGED_WALL_STAGE: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
