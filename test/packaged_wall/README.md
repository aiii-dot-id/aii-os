# Packaged Linux shell test

The release test boots Ubuntu 24.04.4 and 26.04.1 in sequence. Each VM installs the supplied amd64 Debian package, starts its ordinary systemd user service, and sends an authenticated operator turn to a deterministic fixture provider over loopback. The fixture provider requests one harmless print command. The test checks the arguments and result in the native interaction records and checks that the provider received the same output.

A kernel observer calibrated before and after each turn counts executions of the designated print binary. The normal turn must succeed with the exact output, exit zero and one observed execution. A second fresh fixture identity uses the same package and unit with the sandbox launcher made unavailable inside the disposable VM. This turn must produce the specific service refusal with zero executions and no command exit. The fixture restores the launcher permissions. The host destroys each guest and its ephemeral SSH keys.

## Inputs and invocation

Use a Linux amd64 machine with KVM, QEMU, cloud-localds, OpenSSH, GNU timeout, dpkg-deb, Git, the release Go toolchain with its module cache, and Python 3.11 or newer. The source checkout supplies the dependencies for compiling the fixture dashboard client. The commit supplied to the package reader must match the binary’s clean Go revision, the Debian version, and the packaged unit bytes. The output directory must be new.

Provide these local input files under one fixture directory. The image and bubblewrap hashes are pinned in run_stage.py. The seven signed fixture responses and public verification materials are identified in guest/signed-fixture.sha256. Only the files named there enter the payload. The test runs with the VM network restricted and uses no live provider.

```text
24.04.4.qcow2
24.04.4-bubblewrap.deb
26.04.1.qcow2
26.04.1-bubblewrap.deb
signed-fixture/
```

For a standalone run, take the shared slot lock once. A release driver that already holds the lock invokes the same command directly.

```sh
flock "$shared_slot_lock" \
  python3 -B test/packaged_wall/run_stage.py \
    --package "$candidate_deb" --source-commit "$full_public_commit" \
    --checkout "$public_checkout" --fixtures "$fixture_directory" \
    --evidence "$new_evidence_directory" --go "$release_go"
```

## Results

Exit 0 and a final `PASS` require both normal turns, both independent refusal controls, package identification and guest cleanup. Exit 1 and `PACKAGED_SHELL_REFUSED` identify a measured refusal on at least one normal turn when both guests and controls completed. Invalid evidence, a failed guest or an incomplete control produce exit 2. An external interruption also invalidates the run. The release caller must require exit zero, the matching package identity and both successful guest results.

To verify a recorded result, run `verify_stage.py` with the same package, release checkout, commit, Go binary, fixture directory and evidence directory. It rebuilds the fixture client with trimmed paths, checks every payload component against the frozen worker or fixture pins, and checks each QEMU chain against the run-specific overlay in the folder the guest ran in (recorded in base.json) and the pinned image at its original backing path. The verifier compares the recorded summary with both raw guest archives and returns the same three verdicts.

The evidence directory retains the source and package identity, each guest’s payload inventory and digest, backing-image record, raw archive, cleanup record, per-guest result and final stage.json. The refusal control covers execution of the designated test binary. Separate tests cover other commands, plugins and package policy lifecycle.

Run the focused checks with `python3 -B -m unittest discover -s test/packaged_wall`.
