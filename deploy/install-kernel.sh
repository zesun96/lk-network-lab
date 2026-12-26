#!/usr/bin/env bash
# Run from a reviewed release containing the three binaries/assets and units.
# The per-connection service is never enabled as a permanent privileged daemon.
set -euo pipefail
cd "$(dirname "$0")/.."
uid=${1:-${SUDO_UID:-}}
[[ $EUID == 0 && $uid =~ ^[1-9][0-9]*$ ]]
getent passwd "$uid" >/dev/null
for tool in /usr/bin/{mount,setpriv,unshare} /usr/sbin/{ip,tc,nft,sysctl};do test -x "$tool";done
for f in bin/qa-kernel bin/qa-sfu dist/qa.ivf deploy/lkq-kernel.socket deploy/lkq-kernel@.service;do test -s "$f";done
if systemctl is-active --quiet 'lkq-kernel@*.service';then echo "A QA trial is in progress" >&2;exit 1;fi
target=/opt/lkq-kernel
install -d -o root -g root -m 755 "$target"
for exe in qa-kernel qa-sfu;do
 install -o root -g root -m 755 "bin/$exe" "$target/$exe.next"
 mv -f "$target/$exe.next" "$target/$exe"
done
install -o root -g root -m 644 dist/qa.ivf "$target/qa.ivf"
for name in lkq-kernel.socket lkq-kernel@.service;do
 sed "s/@UID@/$uid/g" "deploy/$name" >"$target/$name"
 install -o root -g root -m 644 "$target/$name" "/etc/systemd/system/$name"
done
systemctl daemon-reload
systemctl enable lkq-kernel.socket
systemctl restart lkq-kernel.socket
systemctl is-active lkq-kernel.socket
test -S /run/lkq-kernel.sock
test "$(stat -c %u:%a /run/lkq-kernel.sock)" = "$uid:600"
