#!/bin/sh
# First install only. Run inside the dedicated Debian guest, never on PVE.
set -eu
umask 077
cd "$(dirname "$0")/../.."
python3 -I deploy/pve/network.py check
for path in /opt/lk-pve /etc/lk-pve /etc/lk-gateway /var/lib/lk-gateway /usr/local/bin/lab-gateway /usr/local/bin/lab-peer; do
    if [ -e "$path" ]; then echo "Already installed or conflicting path: $path" >&2; exit 1; fi
done
for role in gateway peer-a peer-b; do
    test -s "$role/device.key"
    openssl verify -CAfile "$role/ca.crt" "$role/device.crt"
    if id "lk-$role" >/dev/null 2>&1; then echo "Conflicting service account" >&2; exit 1; fi
done
./lab-gateway validate -dir gateway -state /var/lib/lk-gateway
install -d -m 0755 /opt/lk-pve /etc/lk-pve
install -m 0644 deploy/pve/network.py deploy/pve/guest.nft /opt/lk-pve/
install -m 0755 lab-gateway lab-peer /usr/local/bin/
for role in gateway peer-a peer-b; do
    user="lk-$role"
    useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin "$user"
    dest=/etc/lk-pve/$role
    if [ "$role" = gateway ]; then dest=/etc/lk-gateway; fi
    install -d -m 0750 -g "$user" "$dest"
    install -m 0640 -g "$user" "$role/device.key" "$role/device.crt" "$role/ca.crt" "$dest/"
done
install -m 0640 -g lk-gateway gateway/gateway.json /etc/lk-gateway/
python3 -I /opt/lk-pve/network.py controller > /etc/lk-pve/controller.env
install -m 0644 deploy/physical/lk-lab-gateway.service deploy/pve/*.service /etc/systemd/system/
install -d -m 0755 /etc/systemd/system/lk-lab-gateway.service.d
install -m 0644 deploy/pve/gateway.conf /etc/systemd/system/lk-lab-gateway.service.d/virtual.conf
systemctl daemon-reload
systemctl start lk-pve-network
lab-gateway check -dir /etc/lk-gateway -state /var/lib/lk-gateway
systemctl enable --now lk-pve-network lk-lab-gateway lk-pve-peer@a lk-pve-peer@b
