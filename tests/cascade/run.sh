#!/bin/bash
# Run from an administrator-owned, read-only bundle, outside the login home.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
cd -- "$(dirname -- "$0")"
case "$#" in 1) ;; *) echo "expected one case" >&2; exit 2;; esac
case "$1" in audio|smoke|single|dual|triple|network|failover|network300|failover300|failover-fast|failover-long) ;; *) exit 2;; esac
if [[ $EUID != 0 || ! -O . || ! -O run.sh || ! -O stack.py || ! -O measure.py || ! -O decoder.py || ! -O faults.py ]] ||
   [[ -n $(find . -maxdepth 1 \( ! -user root -o -perm /022 -o -type l \) -print -quit) ]]; then
  echo "Use a trusted root-owned bundle without symlinks or group/world write access." >&2
  exit 1
fi
exec 9< .
flock -n 9 || { echo "A test is already running from this bundle." >&2; exit 1; }
sha256sum --check --strict --quiet SHA256SUMS
exec systemd-run --quiet --collect --wait --pipe --unit="lk-cascade-$1-$$" \
  --setenv="PARENT_NETNS=$(stat -Lc %i /proc/self/ns/net)" \
  -p PrivateNetwork=yes -p PrivateTmp=yes -p ProtectSystem=strict -p ProtectHome=yes \
  -p NoNewPrivileges=yes -p ProtectKernelModules=yes -p ProtectControlGroups=yes \
  -p 'CapabilityBoundingSet=CAP_SYS_ADMIN CAP_NET_ADMIN CAP_NET_RAW CAP_SETUID CAP_SETGID CAP_SETPCAP CAP_KILL CAP_DAC_OVERRIDE CAP_CHOWN' \
  -p LimitNOFILE=65536 -p MemoryMax=6500M -p MemorySwapMax=0 -p TasksMax=1024 \
  -p RuntimeMaxSec=480 -p TimeoutStopSec=8 -p KillMode=control-group \
  /usr/bin/python3 -B -E -s "$PWD/stack.py" "$1"
