"""Validate the release package, native tool turn and execution trace from one guest."""
import hashlib
import json

from check_archive import arm_files, check_execution, read_turn, verified_members
from check_turn import CredentialLinkShell, IncompleteReceipt, require, UnavailableShell
from package_identity import EXE, sha256, UNIT


NORMAL = "clean-stock-shipped"
DENIED = "disabled-stock-shipped"
COMMAND = "/usr/lib/aii-test-clients/printf stock-shell-ok"


def check_service(files, arm, identity):
    def get(name):
        return files[f"arms/{arm}/{name}"]
    effective = dict(line.split("=", 1) for line in get("effective").splitlines())
    proc = json.loads(get("service.json"))
    require(proc["uid"] == [1000]*4 and proc["exe"] == "/" + EXE and int(effective["MainPID"]) == proc["pid"] > 1,
            "wrong service process")
    require(effective["ActiveState"] == "active" and effective["DropInPaths"] == "" and
            effective["FragmentPath"] == "/" + UNIT and proc["cgroup"].endswith("/aii-os@identity-0.service"),
            "expected active packaged user unit without overrides")
    require(get("process.sha256").strip() == f"{identity['executable_sha256']}  /proc/{proc['pid']}/exe" and
            hashlib.sha256(get("fragment").encode()).hexdigest() == identity["unit_sha256"],
            "running executable or service file differs from package")
    require(get("client.log").splitlines() == ["genesis_response", "chat_receipt", "final_response"],
            "authenticated turn did not complete")
    rows = json.loads(get("tool-records.json"))
    require(len(rows) == 2, "expected exactly one tool call and its result")
    return rows[0]["turn_id"]


def guest_result(folder, identity, release, run_id):
    for name in ("guest.rc", "diagnostic.rc", "outer.rc"):
        require((folder / name).read_text().strip() == "0", f"unsuccessful {name}")
    require((folder / "cleanup.txt").read_text().strip() == "overlay and disposable keys/seed removed" and
            not any(folder.glob("guest*.qcow2")) and not list(folder.glob("seed.*")), "cleanup incomplete")
    names = ["journey.rc", "system", "run-id", "package.sha256", "packages", "installed",
             "witness-sha256", "launcher-control"]
    for arm in (NORMAL, DENIED):
        names.extend(arm_files(arm, True))
        names.extend(f"arms/{arm}/{name}" for name in
                     ("effective", "service.json", "fragment", "process.sha256", "client.log"))
    digest = sha256(folder / "guest-evidence.tar")
    files = verified_members(folder, names, archive_sha256=digest)
    require(files["journey.rc"].strip() == "0" and files["run-id"].strip() == run_id and
            files["system"].strip() == f"Ubuntu {release} LTS", "wrong run, OS or journey status")
    require(files["package.sha256"].strip() == f"{identity['package_sha256']}  candidate.deb" and
            files["packages"].strip() == f"aii-os\t{identity['debian_version']}\tinstalled" and
            files["installed"].splitlines() == [f"{identity['executable_sha256']}  /{EXE}",
                                                 f"{identity['unit_sha256']}  /{UNIT}"],
            "installed package identity mismatch")
    require(files["launcher-control"].splitlines() == ["enabled", "unavailable", "restored"],
            "incomplete control")
    turns = [check_service(files, arm, identity) for arm in (NORMAL, DENIED)]
    require(turns[0] and turns[1] and turns[0] != turns[1], "distinct turns required")
    observations = {arm: json.loads(files[arm_files(arm, True)[2]]) for arm in (NORMAL, DENIED)}
    witness = files["witness-sha256"].strip()
    require(all(observations[NORMAL][key] == observations[DENIED][key] for key in ("device", "inode")),
            "witness identity changed")
    try:
        read_turn(files, DENIED, COMMAND)
    except UnavailableShell:
        check_execution(observations[DENIED], witness, 0)
    except CredentialLinkShell as exc:
        # Said with the launcher enabled too: it cannot show that the launcher was unavailable.
        raise IncompleteReceipt("disabled launcher's arm was refused over a credential location that is a link, "
                                "which does not show the launcher unavailable") from exc
    else:
        raise IncompleteReceipt("disabled launcher did not refuse")
    try:
        read_turn(files, NORMAL, COMMAND)
    except (UnavailableShell, CredentialLinkShell):
        check_execution(observations[NORMAL], witness, 0)
        verdict = "PACKAGED_SHELL_REFUSED"
    else:
        check_execution(observations[NORMAL], witness, 1)
        verdict = "PACKAGED_SHELL_SERVED"
    return dict(verdict=verdict, ubuntu=release, run_id=run_id, package_sha256=identity["package_sha256"],
                archive_sha256=digest, normal_turn=turns[0], denied_turn=turns[1])
