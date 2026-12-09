"""Apply the packaged shell assertions to an integrity-checked guest archive."""
import argparse
import hashlib
import json
import re
from pathlib import Path
from pathlib import PurePosixPath
import sys
import tarfile

from check_turn import check_turn, CredentialLinkShell, IncompleteReceipt, require, UnavailableShell


def verified_members(folder, names, archive_sha256=None):
    if archive_sha256 is None:
        archive_sha256 = json.loads((folder/"verified.json").read_text())["archive_sha256"]
    with (folder/"guest-evidence.tar").open("rb") as file:
        require(hashlib.file_digest(file, "sha256").hexdigest() == archive_sha256,
                "verified receipt belongs to a different archive")
        file.seek(0)
        result = {}
        with tarfile.open(fileobj=file) as archive:
            for member in archive:
                path = PurePosixPath(member.name)
                require(not path.is_absolute() and ".." not in path.parts, "invalid member path")
                key = str(path)
                if key in names:
                    require(member.isfile() and member.size < 8*1024*1024 and key not in result,
                            "unexpected archive member")
                    result[key] = archive.extractfile(member).read().decode()
        require(set(result) == set(names), "missing guest evidence")
        return result


def arm_files(arm, witness=False):
    names = ["tool-records.json","requests.jsonl"]
    if witness:
        names.append("execution.json")
    return [f"arms/{arm}/{n}" for n in names]


def read_turn(files, arm, command):
    rows, traffic = arm_files(arm)
    return check_turn(json.loads(files[rows]), [json.loads(l) for l in files[traffic].splitlines()],
                      "call_d601_shell", command, "stock-shell-ok")


def check_execution(observed, digest, expected):
    require(observed["witness_sha256"] == digest and re.fullmatch(r"[a-f0-9]{64}", digest), "wrong witness executable")
    require(type(observed["client_exit"]) is int and observed["client_exit"] == 0, "client failed")
    require(isinstance(observed["measured_pids"], list), "invalid observer execution list")
    require(all(type(observed[key]) is int and observed[key] > 0 for key in ("device", "inode")),
            "invalid device or inode of witness")
    pids = [observed["before_pid"], *observed["measured_pids"], observed["after_pid"]]
    require(all(type(pid) is int and pid > 0 for pid in pids) and len(set(pids)) == len(pids),
            "invalid observer calibration")
    require(len(observed["measured_pids"]) == expected, "unexpected number of witnessed executions")


def check_denial(folder):
    normal = "clean-stock-shipped"
    denied = "disabled-stock-shipped"
    command = "/usr/lib/aii-test-clients/printf stock-shell-ok"
    names = arm_files(normal, True)+arm_files(denied, True)+["witness-sha256","launcher-control"]
    files = verified_members(folder, names)
    require(files["launcher-control"].splitlines() == ["enabled","unavailable","restored"],
            "independent launcher control incomplete")
    digest = files["witness-sha256"].strip()
    turn = read_turn(files, normal, command)
    positive = json.loads(files[arm_files(normal, True)[2]])
    check_execution(positive, digest, 1)
    try:
        read_turn(files, denied, command)
    except UnavailableShell:
        rows = json.loads(files[arm_files(denied)[0]])
        require(all(r["turn_id"] != turn for r in rows), "positive and negative used the same turn")
    except CredentialLinkShell as exc:
        # A refusal over a linked credential location is not the launcher's: it would be said with the launcher enabled too.
        raise IncompleteReceipt("negative control was refused over a credential location that is a link, "
                                "which does not show the launcher unavailable") from exc
    else:
        raise IncompleteReceipt("negative control unexpectedly served the command")
    negative = json.loads(files[arm_files(denied, True)[2]])
    check_execution(negative, digest, 0)
    require(all(positive[k] == negative[k] for k in ("device", "inode")), "witness file changed between arms")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode",choices=("positive","denial"))
    parser.add_argument("folder",type=Path)
    args = parser.parse_args()
    try:
        if args.mode == "denial":
            check_denial(args.folder)
            print("REFUSAL_WITHOUT_EXECUTION")
        else:
            arm = "clean-stock-shipped"
            files = verified_members(args.folder,arm_files(arm))
            turn = read_turn(files, arm, "printf stock-shell-ok")
            print(f"PACKAGED_SHELL_SERVED turn={turn}")
    except UnavailableShell as exc:
        print(f"PACKAGED_SHELL_REFUSED: {exc}", file=sys.stderr)
        return 1
    except CredentialLinkShell as exc:
        print(f"PACKAGED_SHELL_REFUSED_CREDENTIAL_LINK: {exc}", file=sys.stderr)
        return 3
    except (ValueError, TypeError, AttributeError, IndexError, KeyError, OSError, EOFError, tarfile.TarError) as exc:
        print(f"INVALID_SHELL_RECEIPT: {exc}", file=sys.stderr)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main())
