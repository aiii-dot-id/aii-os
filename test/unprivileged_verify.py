#!/usr/bin/env python3
"""Manifest loader and strict go tool test2json verifier for test/run_unprivileged.sh."""

import json
import re
import sys


def load_manifest(path):
    """Return ordered list of (pkg, [top_tests], [required_passes])."""
    by_pkg = {}
    order = []
    seen_req = set()
    with open(path, "r", encoding="utf-8") as fh:
        for lineno, raw in enumerate(fh, 1):
            line = raw.strip()
            if not line or line.startswith("#"):
                continue
            parts = line.split("\t")
            if len(parts) != 3 or any(not p for p in parts):
                raise SystemExit(
                    f"unprivileged: {path}:{lineno}: expected 3 tab-separated columns (pkg, top_level, required_pass)"
                )
            pkg, top, req = parts
            if not pkg.startswith("./"):
                raise SystemExit(
                    f"unprivileged: {path}:{lineno}: package {pkg!r} must be repo-relative (./...)"
                )
            if not re.fullmatch(r"Test[A-Za-z0-9_]+", top):
                raise SystemExit(
                    f"unprivileged: {path}:{lineno}: invalid top-level test name {top!r}"
                )
            if req != top and not req.startswith(top + "/"):
                raise SystemExit(
                    f"unprivileged: {path}:{lineno}: required pass {req!r} is not {top!r} or a subtest of it"
                )
            key = (pkg, req)
            if key in seen_req:
                raise SystemExit(
                    f"unprivileged: {path}:{lineno}: duplicate manifest entry for {pkg} {req}"
                )
            seen_req.add(key)
            if pkg not in by_pkg:
                by_pkg[pkg] = {"tops": [], "reqs": []}
                order.append(pkg)
            if top not in by_pkg[pkg]["tops"]:
                by_pkg[pkg]["tops"].append(top)
            by_pkg[pkg]["reqs"].append(req)
    if not order:
        raise SystemExit(f"unprivileged: manifest {path} declares no tests")
    return [(pkg, by_pkg[pkg]["tops"], by_pkg[pkg]["reqs"]) for pkg in order]


def cmd_plan(args):
    if len(args) != 1:
        raise SystemExit("usage: unprivileged_verify.py plan <manifest>")
    entries = load_manifest(args[0])
    for idx, (pkg, tops, reqs) in enumerate(entries, 1):
        regex = "^(" + "|".join(tops) + ")$"
        slug = f"{idx:02d}_" + re.sub(r"[^A-Za-z0-9]+", "_", pkg.lstrip("./")).strip("_")
        print(f"{pkg}\t{slug}\t{regex}\t{len(tops)}\t{len(reqs)}")


def cmd_verify(args):
    if len(args) != 6:
        raise SystemExit(
            "usage: unprivileged_verify.py verify <manifest> <pkg> <bin_rc> <json_rc> <raw_path> <json_path>"
        )
    manifest_path, target_pkg, bin_rc_s, json_rc_s, raw_path, json_path = args
    bin_rc = int(bin_rc_s)
    json_rc = int(json_rc_s)

    entries = {pkg: (tops, reqs) for pkg, tops, reqs in load_manifest(manifest_path)}
    if target_pkg not in entries:
        raise SystemExit(f"unprivileged: package {target_pkg!r} not in manifest {manifest_path}")
    want_tops, want_reqs = entries[target_pkg]

    errors = []
    if bin_rc != 0:
        errors.append(f"test binary exited {bin_rc}")
    if json_rc != 0:
        errors.append(f"go tool test2json exited {json_rc}")

    with open(raw_path, "r", encoding="utf-8", errors="replace") as rfh:
        raw_text = rfh.read()
    if "testing: warning: no tests to run" in raw_text:
        errors.append("raw output contained 'testing: warning: no tests to run'")

    passed = set()
    failed = []
    skipped = []
    events = 0
    with open(json_path, "r", encoding="utf-8") as jfh:
        for lineno, line in enumerate(jfh, 1):
            s = line.strip()
            if not s:
                continue
            try:
                ev = json.loads(s)
            except json.JSONDecodeError as exc:
                errors.append(f"malformed test2json line {lineno}: {exc}")
                continue
            if not isinstance(ev, dict):
                errors.append(f"non-object test2json line {lineno}")
                continue
            events += 1
            action = ev.get("Action")
            test_name = ev.get("Test")
            if not test_name:
                continue
            if action == "pass":
                passed.add(test_name)
            elif action == "fail":
                failed.append(test_name)
            elif action == "skip":
                skipped.append(test_name)

    if events == 0:
        errors.append("test2json produced zero events")
    if failed:
        errors.append(f"{len(failed)} failed test(s): {', '.join(sorted(set(failed)))}")
    if skipped:
        errors.append(f"{len(skipped)} skipped test(s): {', '.join(sorted(set(skipped)))}")

    missing_tops = [t for t in want_tops if t not in passed]
    if missing_tops:
        errors.append(f"missing required top-level PASS: {', '.join(missing_tops)}")

    missing_reqs = [r for r in want_reqs if r not in passed]
    if missing_reqs:
        errors.append(f"missing required census PASS: {', '.join(missing_reqs)}")

    if errors:
        print(
            f"unprivileged: FAIL {target_pkg} (bin_rc={bin_rc} json_rc={json_rc} "
            f"passed_top={len(want_tops) - len(missing_tops)}/{len(want_tops)} "
            f"passed_req={len(want_reqs) - len(missing_reqs)}/{len(want_reqs)} "
            f"skipped={len(skipped)}): " + "; ".join(errors),
            file=sys.stderr,
        )
        sys.exit(1)

    for r in want_reqs:
        print(f"unprivileged: PASS {target_pkg} {r}")
    print(
        f"unprivileged: OK {target_pkg} bin_rc=0 json_rc=0 "
        f"top={len(want_tops)}/{len(want_tops)} req={len(want_reqs)}/{len(want_reqs)} skipped=0"
    )


def main():
    if len(sys.argv) < 2:
        raise SystemExit("usage: unprivileged_verify.py <plan|verify> ...")
    cmd = sys.argv[1]
    if cmd == "plan":
        cmd_plan(sys.argv[2:])
    elif cmd == "verify":
        cmd_verify(sys.argv[2:])
    else:
        raise SystemExit(f"unknown subcommand: {cmd}")


if __name__ == "__main__":
    main()
