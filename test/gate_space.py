"""Check the release gate's filesystems without creating files on them."""
import json
import os
from pathlib import Path
import stat
import subprocess
import sys

CONFIG = Path(__file__).with_name("gate_space.json")
SPEECH_LOG = "speech-dispatcher.log"
GATE_LOGS = ("gate.log", "scope.log", "browser.log", "packaging.log")
DIAGNOSTIC_SECONDS = 2


def measure(path):
    info = path.stat()
    if not stat.S_ISDIR(info.st_mode):
        raise ValueError(f"{path} is not a directory")
    fs = os.statvfs(path)
    inodes = fs.f_favail if fs.f_files else None
    return info.st_dev, fs.f_bavail * fs.f_frsize, fs.f_blocks * fs.f_frsize, inodes


def inspect_space(roles, policy, probe=measure):
    devices = {}
    for role, path in roles:
        device, free, total, inodes = probe(path)
        required = policy["working_bytes"]
        if role == "browser runtime":
            required = policy["runtime_bytes"]
        elif role == "fixture temp":
            required += min(total * policy["store_percent"] // 100, policy["store_cap_bytes"])
        if device not in devices:
            devices[device] = {"device": device, "paths": [], "required": required, "free": free, "no_inodes": False}
        row = devices[device]
        row["paths"].append((role, path))
        row["required"] = max(row["required"], required)
        row["free"] = min(row["free"], free)
        row["no_inodes"] |= inodes == 0
    return [d for d in devices.values() if d["free"] < d["required"] or d["no_inodes"]]


def mount_of(path):
    path = path.resolve(strict=True)
    device = path.stat().st_dev
    while path != path.parent and path.parent.stat().st_dev == device:
        path = path.parent
    return path


def named_files(directory, names, device):
    # Only stat known gate outputs. Do not enumerate directories. Pin every
    # directory component, including the caller-supplied prefix, without links.
    if not directory.is_absolute() or ".." in directory.parts:
        return
    flags = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW
    fd = os.open("/", flags)
    try:
        for part in directory.parts[1:]:
            child = os.open(part, flags, dir_fd=fd)
            os.close(fd)
            fd = child
        for name in names:
            try:
                info = os.stat(name, dir_fd=fd, follow_symlinks=False)
            except OSError:
                continue
            if info.st_dev == device and stat.S_ISREG(info.st_mode):
                yield str(directory / name), info.st_blocks * 512
    except OSError:
        return
    finally:
        os.close(fd)


def open_speech_logs(runtime, device, cgroup, proc):
    # The current user's speech service is the only process inspected. A
    # deleted file still counts only if its exact original log path matches.
    expected = str(runtime / "speech-dispatcher" / "log" / SPEECH_LOG) + " (deleted)"
    try:
        pids = cgroup.read_text().split()
    except OSError:
        return
    for pid in pids:
        if not pid.isdecimal():
            continue
        process = proc / pid
        try:
            if process.stat().st_uid != os.getuid() or Path(os.readlink(process / "exe")).name != "speech-dispatcher":
                continue
            for fd in (process / "fd").iterdir():
                try:
                    if os.readlink(fd) != expected:
                        continue
                    info = fd.stat()
                    if stat.S_ISREG(info.st_mode) and info.st_dev == device and os.readlink(fd) == expected:
                        yield expected, info.st_blocks * 512
                except OSError:
                    continue
        except OSError:
            continue


def diagnostic_worker(path, device, runtime, evidence):
    mount = mount_of(path)
    print(json.dumps({"mount": str(mount)}), flush=True)
    candidates = []
    if evidence is not None:
        candidates.extend(named_files(evidence, GATE_LOGS, device))
    if runtime is not None:
        candidates.extend(named_files(runtime / "speech-dispatcher" / "log", (SPEECH_LOG,), device))
        user = os.getuid()
        cgroup = Path(f"/sys/fs/cgroup/user.slice/user-{user}.slice/user@{user}.service/app.slice/speech-dispatcher.service/cgroup.procs")
        candidates.extend(open_speech_logs(runtime, device, cgroup, Path("/proc")))
    if candidates:
        name, size = max(candidates, key=lambda item: item[1])
        print(json.dumps({"path": name, "allocated_bytes": size}), flush=True)


def diagnose(path, device, runtime, evidence):
    command = [sys.executable, "-I", "-B", __file__, "diagnostic", str(path), str(device), str(runtime or ""), str(evidence or "")]
    proc = subprocess.Popen(command, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    try:
        output, _ = proc.communicate(timeout=DIAGNOSTIC_SECONDS)
    except subprocess.TimeoutExpired as exc:
        output = exc.output or b""
        proc.kill()
        try:
            proc.wait(timeout=0.2)
        except subprocess.TimeoutExpired:
            pass
    finally:
        proc.stdout.close()
    mount = "unresolved"
    largest = "no culprit identified"
    for line in output.splitlines():
        try:
            record = json.loads(line)
        except (ValueError, UnicodeDecodeError):
            continue
        if "mount" in record:
            mount = repr(record["mount"])
        if "path" in record:
            largest = f"largest observed entry: {record['path']!r}, {record['allocated_bytes']} allocated bytes"
    return f"mount {mount}; partial scan of named logs: {largest}"


def check(mode, temp):
    with CONFIG.open() as file:
        policy = json.load(file)
    for key in ("working_bytes", "runtime_bytes", "store_percent", "store_cap_bytes"):
        if type(policy[key]) is not int or policy[key] <= 0:
            raise ValueError(f"invalid {key} in {CONFIG}")
    roles = [("system disk", Path("/")), ("fixture temp", Path(temp))]
    if mode == "browser" and sys.platform.startswith("linux"):
        runtime = Path(os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}")
        if not runtime.is_absolute():
            raise ValueError(f"browser runtime directory must be absolute: {runtime}")
        roles.append(("browser runtime", runtime))
    failures = inspect_space(roles, policy)
    for failure in failures:
        paths = failure["paths"]
        names = ", ".join(f"{role} {str(p)!r}" for role, p in paths)
        reason = "; no free inodes" if failure["no_inodes"] else ""
        print(f"gate space: refusing {names} on device {failure['device']}: "
              f"{failure['free']} available bytes, {failure['required']} required bytes{reason}",
              file=sys.stderr, flush=True)
    for failure in failures:
        paths = dict(failure["paths"])
        evidence = os.environ.get("EVIDENCE_DIR")
        try:
            explanation = diagnose(next(iter(paths.values())), failure["device"], paths.get("browser runtime"), evidence)
        except OSError as exc:
            explanation = f"optional diagnostic unavailable: {exc}"
        print("gate space:", explanation, file=sys.stderr)
    return int(bool(failures))


if __name__ == "__main__":
    try:
        if len(sys.argv) == 6 and sys.argv[1] == "diagnostic":
            diagnostic_worker(Path(sys.argv[2]), int(sys.argv[3]), Path(sys.argv[4]) if sys.argv[4] else None, Path(sys.argv[5]) if sys.argv[5] else None)
        elif len(sys.argv) == 3 and sys.argv[1] in ("browser", "disk"):
            sys.exit(check(sys.argv[1], sys.argv[2]))
        else:
            sys.exit("usage: gate_space.py disk|browser TEMP_DIRECTORY")
    except (OSError, ValueError, KeyError) as exc:
        sys.exit(f"gate space: cannot establish filesystem admission: {exc}")
