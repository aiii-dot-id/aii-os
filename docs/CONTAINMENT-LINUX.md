# Linux native plugin containment

The host refuses native plugin activation when it cannot establish containment.
The Debian package supplies the executable-specific AppArmor profile for the
installed AII OS executable. A separate installation can require administrator
review.

## The symptom

A native plugin refuses to start, and the reason names bubblewrap:

    bwrap: loopback: Failed RTM_NEWADDR: Operation not permitted

The host reports this as a containment refusal with the remedy attached, in
Settings → Plugins and in the log. It will not fall back to running the plugin
uncontained.

## What is happening

Ubuntu 24.04 enabled `kernel.apparmor_restrict_unprivileged_userns`. With it
on, a program that creates an unprivileged user namespace is confined by an
AppArmor profile that denies `CAP_NET_ADMIN` and `CAP_SETPCAP`. Bubblewrap gets
its namespace and then fails setting up loopback inside it.

Root is unaffected, which is the trap: the same host runs the same plugin for
an administrator and refuses for everybody else. The kernel records the denial
in the audit log:

    apparmor="DENIED" profile="unprivileged_userns" capname="net_admin"

## Checking the installed service

Check the AppArmor profile for the running AII OS executable. The service log
names the executable the process used. For the Debian package, dpkg registers
`/etc/apparmor.d/aii-os` for `/usr/bin/aii`. For a separate installation, check
its actual executable path, the service's systemd settings and the AppArmor
denial in the kernel log. The distribution owns its bubblewrap policy.

Before enabling a new slot, `aii init` checks whether its account can start the
Linux shell launcher. If the check fails, the slot stays on disk and is not
registered. `aii init --no-start` only creates the slot. The packaged systemd
unit repeats the check in its own service context and writes failures to the
journal. The dashboard may still start. The check runs a disposable holder,
dispatches no user command and never authorizes a later command.

Retry a harmless command under the same user service. A successful standalone
bubblewrap invocation tests the caller's context. The service can have a
different AppArmor label and namespace settings. A failure mounting a private
procfs can also come from the surrounding container; see below.

## What not to do

- **Do not run the identity as root.** It hides the problem rather than fixing
  it, and a native plugin then runs as root inside its sandbox. Where an
  identity is run as root all the same, the sandbox drops every capability
  (`--cap-drop ALL`), so the plugin holds none inside its namespaces and cannot
  unmount what the sandbox laid over a protected place.
- **Do not disable AppArmor**, globally or for the session.
- **Do not remove `--unshare-all`** (it takes the network away) or otherwise
  weaken the sandbox to make a plugin start. The host refuses precisely so this
  is not the easy path.

## Inside a container

A container runtime that masks parts of `/proc` (Docker's default does) does
not let a process inside it mount a fresh procfs, and every native child needs
one. The host refuses native plugins there, with bubblewrap's own words and no
remedy, rather than run them able to reach the identity's private files through
its `/proc`. Run the identity on the host, or in a container that does not mask
`/proc`.

## Hosts that mount and unmount often

Bubblewrap before 0.13 binds the root and then makes every mount under it
read-only one at a time. A mount that disappears in between — for example,
containers starting and stopping — can fail the mount build:

    bwrap: Can't bind mount /oldroot/ on /newroot/: Unable to apply mount flags: remount "/newroot/var/lib/docker/overlay2/…/merged": Invalid argument

Nothing ran inside that sandbox, so the host does not count it against the
plugin. The finished sandbox writes one line before the plugin runs
(`event=contained`); until it arrives the plugin has not started and no request
is sent to it, and a child that exits without it is spawned again, up to eight
times, with each attempt in the log ("containment not built … spawning
again"). The containment preflight retries the same way. Bubblewrap 0.13 sets
the flags on the whole tree in one call (`mount_setattr`), avoiding this race.

## If the check passes and a plugin still will not start

Read the failure from the actual activation and the service's kernel audit
records. The host offers profile guidance when both the kernel switch and the
observed failure indicate a possible namespace denial. Other failures retain
their own diagnostic.
