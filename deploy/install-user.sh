#!/usr/bin/env bash
# Install a staged lab release beside an existing trusted observer.
# An optional observer/ subtree contains a compatible collector and dashboard.
set -Eeuo pipefail
umask 077
cd "$(dirname "$0")/.."
src=$PWD
root=$HOME/lk-network-lab
obs=$HOME/lk-media-observer
units=$HOME/.config/systemd/user
unit=$units/lkn-lab.service
drop=$units/lko-collector.service.d/network-lab.conf
test -s "$src/bin/lab"
test -s "$src/dist/session.js"
test -x "$obs/bin/livekit-observed"
test -f "$obs/state/observer.env"
test -f "$units/lko-collector.service"
address=$(awk -F= '$1=="OBSERVER_ADDR"{print $2}' "$obs/state/observer.env")
[[ $address =~ ^[0-9.]+:[0-9]+$ ]]
grep -qE '^OBSERVER_TRUSTED_IP=[0-9.]+$' "$obs/state/observer.env"
browser=$(command -v firefox)
[[ $root != *" "* && $root != "$src" && -n $browser ]]
mkdir -p "$root"/{bin,dist,state,backups} "$(dirname "$drop")"
if systemctl --user is-active --quiet lkn-lab; then
  if curl -fsS --max-time 5 http://127.0.0.1:18791/api/status | grep -q '"active":true'; then
    echo "Wait for the active experiment to finish before installing." >&2
    exit 1
  fi
fi
backup=$(mktemp -d "$root/backups/release-XXXXXXXX")
existing=()
for f in "$root/bin/lab" "$root/dist" "$unit" "$drop" "$obs/bin/observer" "$obs/dist/index.html"; do
 if [[ -e $f ]];then existing+=("${f#"$HOME"/}");fi
done
tar -czf "$backup/previous.tgz" -C "$HOME" "${existing[@]}"
was_installed=no
if [[ -e $unit ]];then was_installed=yes;fi
had_proxy=no
if [[ -e $drop ]];then had_proxy=yes;fi
rollback(){
 trap - ERR
 set +e
 systemctl --user stop lkn-lab
 if [[ $was_installed == no && -f $unit ]];then
  systemctl --user disable lkn-lab
  mv "$unit" "$backup/failed-lab.service"
 fi
 if [[ $had_proxy == no && -f $drop ]];then mv "$drop" "$backup/failed-proxy.conf";fi
 tar -xzf "$backup/previous.tgz" -C "$HOME"
 systemctl --user daemon-reload
 if [[ $was_installed == yes ]];then systemctl --user restart lkn-lab;fi
 systemctl --user restart lko-collector
 echo "Update failed. Previous artifacts restored from $backup." >&2
 exit 1
}
trap rollback ERR
replace(){
 local dest=$2
 install -m "$3" "$1" "$dest.next"
 mv -f "$dest.next" "$dest"
}
replace "$src/bin/lab" "$root/bin/lab" 700
replace "$src/dist/session.js" "$root/dist/session.js" 600
extra=""
if [[ -s "$src/dist/session-npm.js" ]];then
 replace "$src/dist/session-npm.js" "$root/dist/session-npm.js" 600
 extra="-candidate-session $root/dist/session-npm.js -candidate-name npm"
fi
for f in "$src"/dist/*.LEGAL.txt; do
 if [[ -f $f ]];then replace "$f" "$root/dist/$(basename "$f")" 600;fi
done
cat >"$unit" <<EOF
[Unit]
Description=LiveKit Network Lab
After=network.target

[Service]
WorkingDirectory=$root
ExecStart=$root/bin/lab serve -addr 127.0.0.1:18791 -public-host $address -browser $browser -sfu $obs/bin/livekit-observed -session $root/dist/session.js -state $root/state/runs -build local $extra
Restart=on-failure
RestartSec=5
TimeoutStopSec=20
KillMode=mixed
UMask=0077

[Install]
WantedBy=default.target
EOF
cat >"$drop" <<EOF
[Service]
Environment=OBSERVER_LAB=http://127.0.0.1:18791
EOF
systemctl --user daemon-reload
systemctl --user enable lkn-lab
systemctl --user restart lkn-lab
curl -fsS --retry 12 --retry-connrefused --retry-delay 1 --max-time 5 http://127.0.0.1:18791/api/catalog -o /dev/null
if [[ -d "$src/observer" ]];then
 test -f "$src/observer/dist/index.html"
 mkdir -p "$obs/dist/assets"
 cp -p "$src"/observer/dist/assets/* "$obs/dist/assets/"
 replace "$src/observer/bin/observer" "$obs/bin/observer" 700
 replace "$src/observer/dist/index.html" "$obs/dist/index.html" 600
 for pkg in "$src"/observer/bin/*.tgz; do
  if [[ -f $pkg ]];then replace "$pkg" "$obs/bin/$(basename "$pkg")" 600;fi
 done
fi
systemctl --user restart lko-collector
curl -fsS --retry 12 --retry-connrefused --retry-delay 1 --max-time 5 http://127.0.0.1:18790/healthz -o /dev/null
systemctl --user is-active lkn-lab lko-collector lko-ch lko-grafana lko-prom
trap - ERR
printf 'Observer lab at http://%s/lab/\nPrevious binaries in %s\n' "$address" "$backup"
