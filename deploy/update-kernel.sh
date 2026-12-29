#!/usr/bin/env bash
# Replace only the socket-activated QA worker. Run from a reviewed release.
set -euo pipefail
umask 077
cd /opt/lkq-kernel
[[ $EUID == 0 && $# == 2 && $1 == /* && $2 =~ ^[0-9a-f]{64}$ ]]
[[ -f $1 && ! -L $1 && -f qa-kernel && ! -L qa-kernel ]]
[[ "$(stat -c '%u:%g:%a' .)" == '0:0:755' ]]
exec 9>.worker-update.lock
flock -n 9
systemctl is-active --quiet lkq-kernel.socket
if systemctl is-active --quiet 'lkq-kernel@*.service'; then
    echo "QA trial in progress" >&2
    exit 1
fi
staged=$(mktemp .worker.XXXXXXXX)
trap 'rm -f -- "$staged"' EXIT
install -m 0755 -o root -g root -- "$1" "$staged"
printf '%s  %s\n' "$2" "$staged" | sha256sum -c -
previous=$(sha256sum qa-kernel | cut -d' ' -f1)
if [[ $previous == "$2" ]]; then
    echo 'Already installed'
    exit 0
fi
# A hard link is a rollback point on the same filesystem, even after rename.
if [[ ! -e qa-kernel."$previous" ]]; then ln qa-kernel qa-kernel."$previous"; fi
printf '%s  qa-kernel.%s\n' "$previous" "$previous" | sha256sum -c -
systemctl stop lkq-kernel.socket
trap 'rm -f -- "$staged"; systemctl start lkq-kernel.socket' EXIT
if systemctl is-active --quiet 'lkq-kernel@*.service'; then
    echo 'New trial started during staging' >&2
    exit 1
fi
mv -fT -- "$staged" qa-kernel
if ! systemctl start lkq-kernel.socket || [[ ! -S /run/lkq-kernel.sock ]]; then
    mv -fT -- qa-kernel."$previous" qa-kernel
    exit 1
fi
trap - EXIT
printf 'worker=%s rollback=%s\n' "$2" "$previous"
