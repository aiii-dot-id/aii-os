#!/usr/bin/env bash
set -euo pipefail
umask 077
# Run in an evidence directory allocated exclusively for this guest.
[[ "$2" =~ ^[0-9a-f]{32}$ ]]
script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
overlay=$PWD/guest-$2.qcow2
test ! -e "$overlay" && test ! -e guest.started
test -s inputs.sha256 && test -s payload.tar
work=$(mktemp -d "$PWD/seed.XXXXXXXX")
ctl_w=
close_sentinel() {
 local sfd="${AII_WALL_SENTINEL_FD:-}"
 if [[ "$sfd" =~ ^[0-9]+$ ]] && (( sfd > 2 )); then
   exec {sfd}>&- 2>/dev/null || :
 fi
}
cleanup() {
 local code=$?
 trap - EXIT TERM INT
 if [[ -n "$ctl_w" ]]; then
   exec {ctl_w}>&- || :
   ctl_w=
 fi
 wait || :
 close_sentinel
 local f
 for f in user user.pub host host.pub user-data meta-data seed.iso known vm.ctl; do
   if [[ -e "$work/$f" || -L "$work/$f" ]]; then rm -- "$work/$f" || :; fi
 done
 if [[ -d "$work" ]]; then rmdir -- "$work" || :; fi
 if [[ -e "$overlay" || -L "$overlay" ]]; then rm -- "$overlay" || :; fi
 if [[ ! -e "$overlay" && ! -L "$overlay" && ! -e "$work" && ! -L "$work" ]]; then
   printf 'overlay and disposable keys/seed removed\n' > cleanup.txt
 fi
 printf '%s\n' "$code" > guest.rc
 exit "$code"
}
trap cleanup EXIT
trap 'exit 124' TERM INT
sha256sum -c inputs.sha256
qemu-img create -q -f qcow2 -F qcow2 -b "$1" "$overlay"
qemu-img info --output=json --backing-chain "$overlay" >chain.json
ssh-keygen -q -t ed25519 -N '' -f "$work/user"
ssh-keygen -q -t ed25519 -N '' -f "$work/host"
python3 - "$work" <<'PY'
import json,sys
from pathlib import Path
p=Path(sys.argv[1]);pub=(p/'user.pub').read_text().strip()
cloud=dict(users=[dict(name='wallcheck',shell='/bin/bash',sudo='ALL=(ALL) NOPASSWD:ALL',lock_passwd=True,ssh_authorized_keys=[pub])],
    ssh_pwauth=False,disable_root=True,ssh_deletekeys=True,ssh_keys=dict(ed25519_private=(p/'host').read_text(),ed25519_public=(p/'host.pub').read_text()),
    package_update=False,package_upgrade=False)
(p/'user-data').write_text('#cloud-config\n'+json.dumps(cloud)+'\n')
(p/'meta-data').write_text('instance-id: aii-wall-guest\nlocal-hostname: aii-wall-fixture\n')
PY
cloud-localds "$work/seed.iso" "$work/user-data" "$work/meta-data"
port=$(python3 -c 'import socket; s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
printf '[127.0.0.1]:%s %s\n' "$port" "$(cat "$work/host.pub")" > "$work/known"
args=(-n -o ServerAliveInterval=5 -o ServerAliveCountMax=3 -o BatchMode=yes -o IdentitiesOnly=yes -i "$work/user" -o StrictHostKeyChecking=yes -o UserKnownHostsFile="$work/known" -o GlobalKnownHostsFile=/dev/null -o ConnectTimeout=2 -o ConnectionAttempts=1 -o LogLevel=ERROR -p "$port" wallcheck@127.0.0.1)
date -u +%FT%TZ > guest.started
mkfifo -m 600 "$work/vm.ctl"
exec {ctl_rw}<>"$work/vm.ctl"
exec {ctl_w}>"$work/vm.ctl"
exec {ctl_r}<"$work/vm.ctl"
exec {ctl_rw}>&-
python3 -I -B "$script_dir/guest_vm.py" --parent-pid "$$" -- \
  qemu-system-x86_64 -enable-kvm -machine q35 -cpu host -m 3072 -smp 2 -display none -monitor none -serial file:"$PWD/serial.log" \
  -drive "if=virtio,format=qcow2,file=$overlay" -drive "if=virtio,format=raw,readonly=on,file=$work/seed.iso" \
  -netdev "user,id=nic,restrict=on,hostfwd=tcp:127.0.0.1:$port-:22" -device virtio-net-pci,netdev=nic -no-reboot \
  <&"$ctl_r" >qemu.log 2>&1 &
exec {ctl_r}>&-
close_sentinel
ready=0
deadline=$((SECONDS + 330))
while (( SECONDS < deadline )); do
 if ssh "${args[@]}" true 2>ssh-error; then ready=1; break; fi
 jobs >/dev/null
 [[ -n "$(jobs -r)" ]]
 sleep 1
done
test "$ready" = 1
ssh "${args[@]}" 'set -e; cloud-init status --wait || test "$?" = 2; test "$(id -un)" = wallcheck'
ssh "${args[@]}" 'mkdir -m 700 -p ~/input'
ssh -T "${args[@]:1}" 'tar -C ~/input -xf -' < payload.tar
rc=0
ssh "${args[@]}" 'sudo -n /home/wallcheck/input/guest-check' > guest-observations.log 2>&1 || rc=$?
printf '%s\n' "$rc" > diagnostic.rc
if ssh "${args[@]}" 'sudo -n test -d /root/stock-audit'; then
    ssh "${args[@]}" 'sudo -n tar -C /root/stock-audit -cf - .' > guest-evidence.tar
fi
exit "$rc"
