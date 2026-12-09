#!/bin/sh
# install-main-guard.sh [REPO [REPLACES]] — put main-guard.sh in force on
# the target repository as its
# reference-transaction hook. A copy, taken from this file's own directory.
# Refuses to replace a different hook: that one is somebody's, and is read
# first. REPLACES is the sha256 of the hook that stands now, read by whoever
# installs; given and matching, the new guard is renamed over it in one step,
# so main is never without a guard. An older copy of
# this guard is replaced that way, never by removing it first.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
repo=${1:?Usage: install-main-guard.sh REPOSITORY [REPLACES]}
replaces=${2:-}
# The folder git runs hooks from: core.hooksPath when it is set, as it is on
# the shared checkout (.git/private-first-deny-hooks), the common.git/hooks
# otherwise. Until 2026-11-14 this wrote.git/hooks whatever core.hooksPath
# said, so on the shared checkout it would have put a new guard where git
# never reads it and still said it was in force.
hooks=$(git -C "$repo" rev-parse --path-format=absolute --git-path hooks)
dst=$hooks/reference-transaction
mkdir -p "$hooks"
[ -d "$hooks" ] || { echo "REFUSE: $hooks is not a folder" >&2; exit 1; }
# ONE INSTALLER AT A TIME. What stands is read, kept,
# replaced and perhaps put back as one act: a second installer between the
# reading and the rename could change the hook this one checked, or own the
# file this one would put back. The lock is flock(1) on a file of its own,
# held on descriptor 9 for the whole run and let go when the run ends, however
# it ends; the file stays. This script runs on Linux only (sha256sum, and the
# shared checkout it guards), and on Linux a lock is flock: a
# a folder made by mkdir can let two racing installers both succeed under
# some coreutils implementations.
# Before it is opened the name must be a regular file or absent: a link, a
# FIFO (whose open would wait), the folder an earlier version of this script
# made, or anything else is refused and left as it is. A lock held elsewhere
# is said as that, and a lock that could not be taken (flock failing) as that.
# ASSUMED: the hooks folder is stable between that check and the opens below
# . It is the shared checkout's own folder, written
# by this installer and git; if something replaced the name in between, the
# check would not describe the object opened, and an open of a FIFO put there
# could wait. No helper program is used to close that gap.
lock=$hooks/.install-main-guard.lock
if [ -L "$lock" ]; then
  echo "REFUSE: the installer's lock $lock is a link; read it, and remove it by hand; $dst is unchanged" >&2
  exit 1
elif [ -d "$lock" ]; then
  echo "REFUSE: $lock is a folder, the lock an earlier version of this installer made; if no installer is running, remove that folder by hand; $dst is unchanged" >&2
  exit 1
elif [ -e "$lock" ] && [ ! -f "$lock" ]; then
  echo "REFUSE: the installer's lock $lock exists and is not a regular file; read it, and remove it by hand; $dst is unchanged" >&2
  exit 1
fi
# A redirection that fails on exec ends a POSIX shell before it can say why,
# so the file is made (or found) by a subshell first, and only then opened.
if ! ( : >>"$lock" ) 2>/dev/null; then
  echo "REFUSE: the installer's lock $lock could not be made; $dst is unchanged" >&2
  exit 1
fi
exec 9>>"$lock"
taken=0
flock -n -E 75 9 || taken=$?
if [ "$taken" = 75 ]; then
  echo "REFUSE: another installer holds $lock; $dst is unchanged" >&2
  exit 1
elif [ "$taken" != 0 ]; then
  echo "REFUSE: the installer's lock $lock could not be taken (flock exit $taken); $dst is unchanged" >&2
  exit 1
fi
# WHAT STANDS AT THE HOOK'S NAME.
# A link is refused, whatever it points at. A file that is not this guard is
# replaced only when the caller names its sha256, and only as a regular file.
[ ! -L "$dst" ] || { echo "REFUSE: $dst is a link; read it, and remove it by hand" >&2; exit 1; }
old=
oldx=
if [ -e "$dst" ]; then
  [ -f "$dst" ] || { echo "REFUSE: $dst exists and is not a regular file" >&2; exit 1; }
  stands=$(sha256sum < "$dst") || { echo "REFUSE: $dst could not be read" >&2; exit 1; }
  old=${stands%% *}
  # Whether git runs what stands: a copy of this guard that is not
  # executable is reinstalled over, and put back as it was if a later step
  # fails, mode and all.
  [ ! -x "$dst" ] || oldx=yes
  if ! cmp -s "$here/main-guard.sh" "$dst"; then
    # An older guard is known by its bytes, named, and by being a hook git
    # runs: executable.
    if [ "$old" != "$replaces" ] || [ ! -x "$dst" ]; then
      echo "REFUSE: $dst ($old) exists and is not this guard; read it, and if it is an older copy of this guard (executable), name its sha256 as the second argument to replace it in one step; $dst is unchanged" >&2
      exit 1
    fi
  fi
fi
# Each step is checked by itself, and "in force" is said only of a hook file
# that is, byte for byte, this guard: a copy that failed half way must not
# read as installed. The copy is made in a file this
# script creates itself (mktemp, in the hooks folder, so the rename stays on
# one file system), checked there, and only then renamed over the hook: a
# name that already stood in the folder, a link, a folder or a stale file, is
# never written through or moved into place. The hook
# that stood is kept, in a second file of the script's own, until the new
# one has been read back; a stop after the rename renames it back, so a stop
# anywhere leaves the old guard in force.
want=$(sha256sum < "$here/main-guard.sh") || { echo "REFUSE: the guard $here/main-guard.sh could not be read" >&2; exit 1; }
want=${want%% *}
keep=
tmp=
stop() {
  [ -z "$tmp" ] || rm -f "$tmp"
  [ -z "$keep" ] || rm -f "$keep"
  echo "REFUSE: $1; nothing was put in force${old:+, and $dst is still the hook that stood ($old)}" >&2
  exit 1
}
if [ -n "$old" ]; then
  keep=$(mktemp "$hooks/.reference-transaction.kept.XXXXXX") || stop "no file of its own could be made in $hooks to keep the hook that stands"
  cp -p "$dst" "$keep" || stop "the hook that stands could not be kept in $keep"
  kept=$(sha256sum < "$keep") || stop "$keep could not be read back"
  [ "${kept%% *}" = "$old" ] || stop "$keep does not hold the hook that stands"
fi
tmp=$(mktemp "$hooks/.reference-transaction.XXXXXX") || stop "no file of its own could be made in $hooks"
cp "$here/main-guard.sh" "$tmp" || stop "the guard could not be copied to $tmp"
chmod 755 "$tmp" || stop "$tmp could not be made executable"
{ [ -f "$tmp" ] && [ ! -L "$tmp" ] && [ -x "$tmp" ]; } || stop "$tmp is not an executable regular file after its mode was set"
staged=$(sha256sum < "$tmp") || stop "$tmp could not be read back"
[ "${staged%% *}" = "$want" ] || stop "$tmp does not hash as this guard"
mv -f "$tmp" "$dst" || stop "$tmp could not replace $dst"
tmp=
# After the rename the new guard is in force; a reading that fails now puts
# the kept hook back by the same kind of rename, or, where none stood,
# removes what was put there.
back() {
  if [ -n "$keep" ]; then
    if ! mv -f "$keep" "$dst"; then
      echo "REFUSE: $1; AND THE HOOK THAT STOOD COULD NOT BE PUT BACK: it is still kept in $keep; read $dst and $keep by hand" >&2
      exit 1
    fi
    # The kept file is at the hook's name now; it is read there, as it stood:
    # executable if it was, not if it was not.
    if [ -f "$dst" ] && [ ! -L "$dst" ] && restored=$(sha256sum < "$dst") && [ "${restored%% *}" = "$old" ]; then
      if [ -n "$oldx" ] && [ -x "$dst" ]; then
        echo "REFUSE: $1; the hook that stood is back in force ($old)" >&2; exit 1
      elif [ -z "$oldx" ] && [ ! -x "$dst" ]; then
        echo "REFUSE: $1; the file that stood is back as it was ($old), not executable, so git does not run it" >&2; exit 1
      fi
    fi
    echo "REFUSE: $1; AND THE HOOK THAT STOOD WAS NOT PUT BACK AS IT WAS: read $dst by hand (it should be $old)" >&2
    exit 1
  fi
  rm -f "$dst"
  echo "REFUSE: $1; no hook stood before, and none stands now" >&2
  exit 1
}
{ [ -f "$dst" ] && [ ! -L "$dst" ] && [ -x "$dst" ]; } || back "$dst is not an executable regular file after the rename"
sum=$(sha256sum < "$dst") || back "$dst could not be read back"
[ "${sum%% *}" = "$want" ] || back "$dst does not hash as this guard after the rename"
# The new guard is in force and read back. A kept copy that cannot be
# removed changes nothing in force, and is said as that: the guard's hash,
# the copy's path, and an exit of its own (3), never the exit of a refusal
# that left the old guard in force.
if [ -n "$keep" ] && ! rm -f "$keep"; then
  echo "main guard in force: $dst (${sum%% *})${old:+, replacing $old}; but the kept copy of the hook that stood could not be removed: $keep" >&2
  exit 3
fi
echo "main guard in force: $dst (${sum%% *})${old:+, replacing $old}"
