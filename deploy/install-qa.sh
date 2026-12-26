#!/usr/bin/env bash
# Install the LAN test stack without changing the existing observer's listeners.
set -Eeuo pipefail
umask 077
cd "$(dirname "$0")/.."
src=$PWD
base=$HOME/lk-qa
obs=$HOME/lk-media-observer
units=$HOME/.config/systemd/user
lan=${1:?private server IPv4}
operator=${2:?operator IPv4}
subnet=${3:?tester subnet CIDR}
devices=${4:-}
[[ -z $devices || $devices == --devices ]]
[[ $lan =~ ^[0-9.]+$ && $operator =~ ^[0-9.]+$ && $subnet =~ ^[0-9.]+/[0-9]+$ && $base != "$src" && $base != *" "* ]]
test -x "$obs/bin/livekit-observed"
test -s "$src/bin/qa-collector"
test -x "$obs/tools/clickhouse"
test -s "$src/bin/qa"
test -s "$src/dist/qa.js"
test -s "$src/dist/qa.ivf"
ip -4 -o addr show | grep -Fq " $lan/"
mkdir -p "$base"/{bin,dist,state/{ch,tls,portal},backups} "$units"
cd "$base"
previous=$(mktemp -d "$base/backups/qa-XXXXXXXX")
for file in bin/qa bin/qa-sfu bin/qa-collector dist/qa.js dist/qa.js.gz dist/qa.ivf state/portal.env state/sfu.yaml state/device.yaml state/collector.env state/ch/config.xml state/ch/users.xml;do
 if [[ -f $file ]];then mkdir -p "$previous/$(dirname "$file")"; cp -p "$file" "$previous/$file";fi
done
mkdir -p "$previous/units"
for file in "$units"/lkq-*.service; do if [[ -f $file ]];then cp -p "$file" "$previous/units/";fi;done
rollback(){
 trap - ERR
 set +e
 if [[ ! -f $previous/units/lkq-device.service ]];then systemctl --user disable --now lkq-device >/dev/null 2>&1;fi
 if [[ -f $previous/bin/qa ]];then
   for file in bin/qa bin/qa-sfu bin/qa-collector dist/qa.js dist/qa.js.gz dist/qa.ivf state/portal.env state/sfu.yaml state/device.yaml state/collector.env state/ch/config.xml state/ch/users.xml;do
    if [[ -f $previous/$file ]];then cp -p "$previous/$file" "$file.prev";mv -f "$file.prev" "$file";fi
   done
   cp -p "$previous/units/"*.service "$units/"
   systemctl --user daemon-reload
   systemctl --user restart lkq-{ch,collector,sfu,worker,portal}
   if [[ -f $previous/units/lkq-device.service ]];then systemctl --user restart lkq-device;fi
 else
   systemctl --user disable --now lkq-{portal,worker,sfu,collector,ch} >/dev/null 2>&1
 fi
 echo "QA installation failed. The original observer has not been changed." >&2
 exit 1
}
trap rollback ERR
for f in bin/qa bin/qa-collector dist/qa.js dist/qa.ivf;do
 install -m 600 "$src/$f" "$f.next"
 if [[ $f == bin/* ]];then chmod 700 "$f.next";fi
 mv -f "$f.next" "$f"
done
gzip -9 -c dist/qa.js >dist/qa.js.gz.next
mv -f dist/qa.js.gz.next dist/qa.js.gz
if [[ -f $src/bin/qa-sfu ]];then
 install -m 700 "$src/bin/qa-sfu" bin/qa-sfu.next
 mv -f bin/qa-sfu.next bin/qa-sfu
fi
sfu=$obs/bin/livekit-observed
tcp=0
if [[ -x bin/qa-sfu ]];then sfu=$base/bin/qa-sfu;tcp=17881;fi
if [[ -f $src/dist/qa.js.LEGAL.txt ]];then install -m 600 "$src/dist/qa.js.LEGAL.txt" dist/;fi
if [[ ! -s state/api.env ]];then
 echo "LIVEKIT_API_KEY=qa-$(openssl rand -hex 8)" >state/api.env
 echo "LIVEKIT_API_SECRET=$(openssl rand -hex 32)" >>state/api.env
fi
if [[ ! -s state/observer.env ]];then
 for k in OBSERVER_ADMIN_KEY OBSERVER_INGEST_KEY;do echo "$k=$(openssl rand -hex 32)";done >state/observer.env
fi
if [[ ! -s state/worker.env ]];then echo "QA_WORKER_SECRET=$(openssl rand -hex 32)" >state/worker.env;fi
if [[ ! -s state/access.env ]];then echo "QA_OPERATOR_SECRET=$(openssl rand -hex 24)" >state/access.env;fi
if [[ ! -s state/clickhouse.env ]];then echo "CLICKHOUSE_PASSWORD=$(openssl rand -hex 32)" >state/clickhouse.env;fi
source state/api.env
source state/worker.env
source state/observer.env
source state/clickhouse.env
if [[ ! -s state/tls/server.crt ]];then
 (
  cd state/tls
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 730 -sha256 -subj "/CN=LiveKit QA $lan" \
   -addext 'basicConstraints=critical,CA:TRUE,pathlen:0' -addext 'keyUsage=critical,keyCertSign,cRLSign' \
   -addext "nameConstraints=critical,permitted;IP:$lan/255.255.255.255,excluded;DNS:." \
   -keyout ca.key -out ca.crt
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$lan" -keyout server.key -out server.csr
  printf 'subjectAltName=IP:%s\nbasicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\n' "$lan" >server.ext
  openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 365 -sha256 -extfile server.ext -out server.crt
 )
fi
openssl verify -verify_ip "$lan" -CAfile state/tls/ca.crt state/tls/server.crt
cat >state/ch/config.xml <<EOF
<clickhouse>
<logger><level>warning</level><console>true</console></logger>
<listen_host>127.0.0.1</listen_host><http_port>18223</http_port><tcp_port>19001</tcp_port>
<path>$base/state/ch/db/</path><tmp_path>$base/state/ch/tmp/</tmp_path>
<user_files_path>$base/state/ch/files/</user_files_path>
<users_config>users.xml</users_config><default_profile>default</default_profile>
<max_server_memory_usage>2147483648</max_server_memory_usage>
<mark_cache_size>67108864</mark_cache_size><uncompressed_cache_size>33554432</uncompressed_cache_size>
</clickhouse>
EOF
cat >state/ch/users.xml <<EOF
<clickhouse><profiles><default><max_threads>4</max_threads><max_memory_usage>1073741824</max_memory_usage></default></profiles>
<users><default><password>$CLICKHOUSE_PASSWORD</password><networks><ip>127.0.0.1</ip></networks><profile>default</profile><quota>default</quota></default></users><quotas><default/></quotas></clickhouse>
EOF
cat >state/collector.env <<EOF
OBSERVER_ADDR=127.0.0.1:18890
OBSERVER_WEB=$obs/dist
CLICKHOUSE_URL=http://127.0.0.1:18223
EOF
cat >state/sfu.yaml <<EOF
port: 17880
bind_addresses: ["127.0.0.1"]
rtc:
  node_ip: $lan
  use_external_ip: false
  udp_port: 17882
  tcp_port: $tcp
  ips:
    includes: ["$lan/32"]
  stun_servers: ["$lan:17882"]
keys:
  $LIVEKIT_API_KEY: $LIVEKIT_API_SECRET
webhook:
  api_key: $LIVEKIT_API_KEY
  urls: ["http://127.0.0.1:18890/api/webhook"]
logging:
  level: warn
  json: true
EOF
printf 'OBSERVER_URL=http://127.0.0.1:18890\nOBSERVER_INGEST_KEY=%s\n' "$OBSERVER_INGEST_KEY" >state/sfu.env
if [[ ! -s state/workers.json ]];then
 printf '[{"address":"%s/state/worker.sock","token":"%s"}]\n' "$base" "$QA_WORKER_SECRET" >state/workers.json
fi
cat >state/portal.env <<EOF
QA_LISTEN=$lan:9443
QA_OPERATOR_IP=$operator
QA_SUBNET=$subnet
QA_SFU=http://127.0.0.1:17880
QA_COLLECTOR=http://127.0.0.1:18890
QA_LAB=http://127.0.0.1:18791
QA_WORKERS=$base/state/workers.json
EOF
if [[ $devices == --devices || -f $previous/units/lkq-device.service ]];then
 devices=--devices
 test -x bin/qa-sfu
 sed -e 's/^port: 17880$/port: 17890/' \
     -e 's/^  node_ip: .*/  node_ip: 10.78.0.1/' \
     -e 's/^  udp_port: 17882$/  udp_port: 17892/' \
     -e 's/^  tcp_port: 17881$/  tcp_port: 17891/' \
     -e 's/^    includes: .*/    includes: ["127.0.0.1\/32"]/' \
     -e 's/^  stun_servers:.*/  enable_loopback_candidate: true\n  stun_servers: ["127.0.0.1:17892"]/' state/sfu.yaml >state/device.yaml
 printf 'QA_DEVICE_LISTEN=%s:15427\nQA_DEVICE_SFU=http://127.0.0.1:17890\n' "$lan" >>state/portal.env
fi
unit(){
 local name=$1 exec=$2 after=$3 vars=$4
 cat >"$units/lkq-$name.service" <<EOF
[Unit]
Description=LiveKit QA $name
After=network.target $after
StartLimitIntervalSec=0

[Service]
WorkingDirectory=$base
$vars
ExecStart=$exec
Restart=on-failure
RestartSec=3
TimeoutStopSec=25
LimitNOFILE=65536
UMask=0077
NoNewPrivileges=yes

[Install]
WantedBy=default.target
EOF
}
unit ch "$obs/tools/clickhouse server --config-file=$base/state/ch/config.xml" "" ""
unit collector "$base/bin/qa-collector" "lkq-ch.service" "EnvironmentFile=$base/state/api.env
EnvironmentFile=$base/state/observer.env
EnvironmentFile=$base/state/collector.env
EnvironmentFile=$base/state/clickhouse.env"
unit sfu "$sfu --config $base/state/sfu.yaml" "lkq-collector.service" "EnvironmentFile=$base/state/sfu.env"
if [[ $devices == --devices ]];then
 unit device "$base/bin/qa-sfu --config $base/state/device.yaml" "lkq-collector.service" "EnvironmentFile=$base/state/sfu.env"
fi
unit worker "$base/bin/qa -role worker" "lkq-sfu.service" "EnvironmentFile=$base/state/api.env
EnvironmentFile=$base/state/worker.env
Environment=QA_SFU=http://127.0.0.1:17880
Environment=GOMAXPROCS=6
MemoryMax=4G"
unit portal "$base/bin/qa" "lkq-worker.service" "EnvironmentFile=$base/state/portal.env
EnvironmentFile=$base/state/api.env
EnvironmentFile=$base/state/observer.env
EnvironmentFile=$base/state/access.env
EnvironmentFile=-$base/state/limits.env
EnvironmentFile=-$base/state/kernel.env"
systemctl --user daemon-reload
systemctl --user enable lkq-{ch,collector,sfu,worker,portal}
systemctl --user start lkq-ch
ready(){ curl -fsS --retry 14 --retry-connrefused --retry-delay 1 --max-time 4 "$@" -o /dev/null; }
ready http://127.0.0.1:18223/ping
systemctl --user restart lkq-collector
ready http://127.0.0.1:18890/healthz
systemctl --user restart lkq-sfu
ready http://127.0.0.1:17880/
if [[ $tcp != 0 ]];then
 ss -lntH "sport = :$tcp" | awk -v bind="$lan:$tcp" '$4==bind {ok++} $4!=bind {bad++} END {exit (ok==1 && !bad ? 0 : 1)}'
fi
if [[ $devices == --devices ]];then
 systemctl --user enable lkq-device
 systemctl --user restart lkq-device
 ready http://127.0.0.1:17890/
 ss -lntH "sport = :17891" | awk '$4=="127.0.0.1:17891" {ok++} $4!="127.0.0.1:17891" {bad++} END {exit (ok==1 && !bad ? 0 : 1)}'
 ss -lnuH "sport = :17892" | awk '$4=="127.0.0.1:17892" {ok++} $4!="127.0.0.1:17892" {bad++} END {exit (ok>=1 && !bad ? 0 : 1)}'
fi
systemctl --user restart lkq-worker lkq-portal
ready --cacert state/tls/ca.crt "https://$lan:9443/healthz"
systemctl --user is-active lkq-{ch,collector,sfu,worker,portal}
test -S state/worker.sock
if [[ $devices == --devices ]];then
 ss -lnuH "sport = :15427" | awk -v bind="$lan:15427" '$4==bind {ok++} $4!=bind {bad++} END {exit (ok==1 && !bad ? 0 : 1)}'
fi
trap - ERR
printf 'QA is ready at https://%s:9443/\n' "$lan"
