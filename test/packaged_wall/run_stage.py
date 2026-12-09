"""Run the required packaged Linux shell checks in clean, pinned Ubuntu VMs."""
import argparse
import json
import os
from pathlib import Path
import secrets
import select
import shutil
import signal
import subprocess
import sys
import tarfile
import tempfile

from check_turn import require
from package_identity import inspect_package, sha256
from stage_verdict import guest_result


HERE = Path(__file__).resolve().parent
IMAGES = {
    "24.04.4": ("d1940f7d69d343355e183dff1e08a59852d32e7309baa7a4bad8365b11b005ac",
                "2461f1beee9cb04c8942739fe1a2b37e7b7c2a3d518f0779dc75f9245baa3094"),
    "26.04.1": ("7b90593f5532b49b7e3fe3d2743f0d1f0d822e5b07cebcd8e00c0df8069ecab9",
                "d3a6c1b6b0e0474eaed6dbd055c0d601fd875af153976a0dc4aae75f4ea10868"),
}


def write_json(path, obj):
    with path.open("x") as dest:
        json.dump(obj, dest, indent=2, sort_keys=True)
        dest.write("\n")


def guest_sources():
    return {"guest-check": HERE / "guest/guest-check", "rows.py": HERE / "guest/rows.py",
            "snapshot.py": HERE / "guest/snapshot.py", "provider.py": HERE / "guest/provider.py",
            "observe_exec.py": HERE / "observe_exec.py"}


def signed_fixtures():
    entries = (HERE / "guest/signed-fixture.sha256").read_text().splitlines()
    return {name: digest for digest, name in (line.split("  ") for line in entries)}


def build_client(dest, go, checkout, commit):
    # The dependency graph must come from the release being qualified.
    for name in ("go.mod", "go.sum"):
        frozen = subprocess.check_output(["git", "-C", checkout, "show", f"{commit}:{name}"], timeout=30)
        require((checkout/name).read_bytes() == frozen, f"fixture build differs from frozen {name}")
    env = dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0", GOPROXY="off",
               GOWORK="off", GOTOOLCHAIN="local", GOFLAGS="-mod=readonly")
    subprocess.run([go, "build", "-trimpath", "-buildvcs=false", "-o", dest, HERE / "guest/testdata/client.go"],
                   cwd=checkout, env=env, timeout=90, check=True)


def prepare_inputs(inputs, package, pack, go, checkout, commit):
    shutil.copyfile(package, inputs / "candidate.deb")
    for name, source in guest_sources().items():
        shutil.copy2(source, inputs / name)
    (inputs / "signed-fixture").mkdir()
    for name, expected in signed_fixtures().items():
        shutil.copyfile(pack / name, inputs / name)
        require(sha256(inputs / name) == expected, f"wrong signed fixture {name}")
    build_client(inputs / "fixture-client", go, checkout, commit)


def check_chain(folder, base, run_id, ran_in=None):
    # ran_in is the absolute folder the guest ran in, recorded in base.json; the folder read here by default.
    ran_in = Path(folder) if ran_in is None else Path(ran_in)
    chain = json.loads((folder / "chain.json").read_text())
    require(isinstance(chain, list) and len(chain) == 2, "expected one overlay and one base image")
    overlay, backing = chain
    image_path = str(base)
    overlay_path = Path(overlay["filename"])
    require(ran_in.is_absolute() and overlay_path == ran_in / f"guest-{run_id}.qcow2", "wrong run overlay")
    require(overlay["backing-filename"] == overlay["full-backing-filename"] == backing["filename"] == image_path and
            overlay["backing-filename-format"] == "qcow2" and
            "backing-filename" not in backing and "full-backing-filename" not in backing,
            "wrong guest backing image")
    for disk in chain:
        require(disk["format"] == "qcow2" and len(disk["children"]) == 1,
                "unexpected guest disk format or children")
        child = disk["children"][0]
        require(child["name"] == "file" and child["info"]["format"] == "file" and
                child["info"]["filename"] == disk["filename"] and child["info"]["children"] == [],
                "guest disk file identity mismatch")




def wait_sentinel_closed(read_fd, timeout=15.0):
    r, _, _ = select.select([read_fd], [], [], timeout)
    require(bool(r) and os.read(read_fd, 1) == b"", "guest process tree remained alive after launcher exit")


def run_supervised_launcher(cmd, cwd, log_path, sentinel_timeout=15.0, wait_fn=None):
    sent_r, sent_w = os.pipe()
    os.set_inheritable(sent_w, True)
    env = dict(os.environ, AII_WALL_SENTINEL_FD=str(sent_w))
    proc = None
    try:
        with log_path.open("xb") as log:
            proc = subprocess.Popen(cmd, cwd=cwd, env=env, pass_fds=(sent_w,),
                                    stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
            os.close(sent_w)
            sent_w = -1
            try:
                return wait_fn(proc) if wait_fn is not None else proc.wait()
            finally:
                if proc.poll() is None:
                    os.killpg(proc.pid, signal.SIGTERM)
                    try:
                        proc.wait(timeout=30)
                    except subprocess.TimeoutExpired:
                        os.killpg(proc.pid, signal.SIGKILL)
                        proc.wait(timeout=15)
                wait_sentinel_closed(sent_r, timeout=sentinel_timeout)
    finally:
        if sent_w >= 0:
            os.close(sent_w)
        os.close(sent_r)


def run_guest(folder, inputs, pack, os_release, run_id):
    folder.mkdir()
    image_hash, bwrap_hash = IMAGES[os_release]
    base = (pack / f"{os_release}.qcow2").resolve(strict=True)
    before = base.stat()
    require(sha256(base) == image_hash, f"wrong Ubuntu {os_release} base")
    shutil.copyfile(pack / f"{os_release}-bubblewrap.deb", inputs / "bubblewrap.deb")
    require(sha256(inputs / "bubblewrap.deb") == bwrap_hash, "wrong guest prerequisite")
    (inputs / "expected-release").write_text(os_release+"\n")
    (inputs / "run-id").write_text(run_id+"\n")
    files = sorted(p for p in inputs.rglob("*") if p.is_file() and p.name != "payload.sha256")
    inventory = "".join(f"{sha256(p)}  {p.relative_to(inputs)}\n" for p in files)
    (inputs / "payload.sha256").write_text(inventory)
    (folder / "payload-files.sha256").write_text(inventory)
    with tarfile.open(folder / "payload.tar", "x") as payload:
        for p in files + [inputs / "payload.sha256"]:
            payload.add(p, arcname=str(p.relative_to(inputs)))
    (folder / "inputs.sha256").write_text(f"{sha256(folder / 'payload.tar')}  payload.tar\n")
    write_json(folder / "base.json", {"ubuntu": os_release, "base_sha256": image_hash,
                                       "prerequisite_sha256": bwrap_hash, "run_id": run_id,
                                       "guest_dir": str(folder)})
    code = run_supervised_launcher(
        ["timeout", "-k", "20s", "9m", "bash", HERE / "boot-guest.sh", base, run_id],
        cwd=folder, log_path=folder / "boot.log",
    )
    (folder / "outer.rc").write_text(f"{code}\n")
    require(code == 0, f"guest {os_release} exited {code}, see {folder}/boot.log")
    after = base.stat()
    require((before.st_dev, before.st_ino, before.st_size, before.st_mtime_ns) ==
            (after.st_dev, after.st_ino, after.st_size, after.st_mtime_ns), "base image changed")
    check_chain(folder, base, run_id)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--source-commit", required=True)
    parser.add_argument("--checkout", type=Path, required=True)
    parser.add_argument("--fixtures", type=Path, required=True)
    parser.add_argument("--evidence", type=Path, required=True, help="fresh directory")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    os.umask(0o077)
    out = args.evidence.resolve()
    try:
        out.mkdir(mode=0o700, exist_ok=False)
        with tempfile.TemporaryDirectory(prefix=".payload-", dir=out) as tmp:
            inputs = Path(tmp)
            prepare_inputs(inputs, args.package, args.fixtures, args.go, args.checkout, args.source_commit)
            identity = inspect_package(inputs/"candidate.deb", args.source_commit, args.checkout, args.go)
            write_json(out/"package.json", identity)
            results = []
            for release in IMAGES:
                run_id = secrets.token_hex(16)
                folder = out / release
                run_guest(folder, inputs, args.fixtures, release, run_id)
                result = guest_result(folder, identity, release, run_id)
                write_json(folder/"result.json", result)
                print(release, result["verdict"], flush=True)
                results.append(result)
        passed = all(r["verdict"] == "PACKAGED_SHELL_SERVED" for r in results)
        verdict = "PASS" if passed else "PACKAGED_SHELL_REFUSED"
        write_json(out/"stage.json", {"verdict": verdict, "package": identity, "guests": results})
        print(verdict)
        return 0 if passed else 1
    except (ValueError, OSError, TypeError, KeyError, IndexError, AttributeError, EOFError,
            tarfile.TarError, subprocess.SubprocessError) as exc:
        print(f"INVALID_PACKAGED_WALL_STAGE: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    def interrupted(signum, frame):
        raise KeyboardInterrupt
    signal.signal(signal.SIGTERM, interrupted)
    sys.exit(main())
