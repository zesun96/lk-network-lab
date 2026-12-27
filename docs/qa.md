# LAN QA portal

[Home](../README.md) · [Standalone lab](guide.md) · [中文使用指南](qa-network.zh-CN.md) · [内核实验](linux-topology.zh-CN.md)

The optional QA portal hosts an HTTPS test room, an operator interface, a dedicated LiveKit SFU, a separate observer collector and ClickHouse instance, and a Go media worker. The operator can add simulated publishers to a human test room. An optional Linux service runs an isolated SFU and Go clients in temporary kernel topologies. None of the test APIs accept a destination SFU address from a browser.

## Package

Use Go 1.26.12, Node.js 22, FFmpeg with libvpx, tar and the sibling checkouts listed in [Build](guide.md#build). Build the observer SDK and UI first. Keep its Go dependencies, the LiveKit server dependencies and the lab module available to the local toolchain.

```sh
cd ../lk-media-observer
npm ci
npm run sdk
npm run build
cd ../lk-network-lab
go mod download
node scripts/build-qa.mjs
```

The build targets Linux amd64. It creates `bin/lk-qa-linux-amd64.tgz` and a workstation-only `qa-probe` executable. The archive contains only the allowlisted binaries, synthetic VP8 clip, browser bundle, systemd templates, installer scripts and checksums. It excludes the workstation access files and server state. Set `OBSERVER_SRC`, `LIVEKIT_JS` or `LIVEKIT_SERVER` to override sibling paths.

The lab's `go.mod` selects Go 1.26.12. The QA package builder also passes this compiler to the sibling builds. The lab pins `github.com/livekit/protocol` v1.50.1 with Go SDK v2.18.1. The observer uses its separate module. Reusing its protocol revision in this SDK fails to compile because the SIP transfer reply type differs.

The QA build of the instrumented SFU binds ICE/TCP to the specified address. The kernel client enables active ICE/TCP in a temporary copy of the pinned Go SDK. The source checkouts and shared Go module cache are left intact. Normal module builds of the load worker use the unmodified transport.

## Install the user services

Use a private Linux server with systemd user services, iproute2, OpenSSL, curl and gzip. The existing installation under `~/lk-media-observer` must provide `bin/livekit-observed`, `dist/` and `tools/clickhouse`. QA runs its own `bin/qa-collector` from this release. Install the [browser lab](operations.md) on loopback port 18791 for the editor and preset catalog. The installer keeps the original observer listeners and data intact.

Verify the archive digest against the build output, then use a separate staging directory. Example values below describe an isolated private subnet. Substitute the Linux address, the authorized management workstation address and the tester CIDR.

```sh
mkdir -p "$HOME/qa-release"
tar -xzf lk-qa-linux-amd64.tgz -C "$HOME/qa-release"
cd "$HOME/qa-release"
sha256sum -c bin/qa.sha256
bash deploy/install-qa.sh 192.168.3.147 192.168.3.126 192.168.3.0/24 --devices
systemctl --user is-active lkq-{ch,collector,sfu,worker,device,portal}
curl --cacert "$HOME/lk-qa/state/tls/ca.crt" https://192.168.3.147:9443/healthz
```

Omit `--devices` for a first installation without WireGuard. Upgrades preserve a previously enabled device service. The installer preserves the generated keys, checks the certificate address, backs up the current release, restarts the QA services and tests readiness. Upgrade during an idle window. Keep the same server address or provision a new matching server certificate before switching. Check the account's user service persistence with `loginctl show-user "$USER" -p Linger`.

| Exposure | Function |
| --- | --- |
| Private IPv4 TCP 9443 | TLS tester and operator endpoints, WSS and scoped telemetry. Exact Host and source CIDR checks apply. The operator must also use the configured workstation and sign in |
| Private IPv4 UDP 17882 and TCP 17881 | Regular QA media. Per-call TURN listeners use ephemeral UDP ports and forward only to the configured media address |
| Private IPv4 UDP 15427 | Optional WireGuard device service. Its only tunnel destination is `10.78.0.1/32` for QA media |
| Loopback TCP 17880, 17890 and 17891, UDP 17892 | Local signaling and device SFU. The device SFU advertises the tunnel address |
| Loopback 18890, 18223 and 19001 | QA collector and ClickHouse. Reports are exposed only through the authenticated operator proxy |
| Local Unix sockets | Worker under `~/lk-qa/state/worker.sock` and optional `/run/lkq-kernel.sock` |

Distribute only the verified public certificate `~/lk-qa/state/tls/ca.crt` to enrolled testers. Copy `~/lk-qa/state/access.env` privately to the operator workstation. The local Windows launcher expects `state/access/qa-ca.crt` and `state/access/private/operator.env` in this checkout. Protect the latter with a user-only ACL. Do not share it with invited testers. Keep private keys, account data and backup copies out of build artifacts.

On the designated workstation, open `https://SERVER:9443/admin`. The supplied `scripts/open-qa.cmd` uses Chrome and Playwright from the adjacent JS SDK. It verifies the certificate with the local CA, pins the leaf public key in a fresh browser profile and uses the protected operator file. Use `--tester` for an unauthenticated test window, `--check` for a headless smoke test. `QA_URL`, `QA_CA` and `QA_ACCESS` override the local defaults. Use a persistent browser profile with trusted TLS when testing storage across browser restarts.

## Enable the optional kernel service

The kernel service needs Linux network namespaces, veth, bridge, nftables, NAT, NetEm, TBF, HTB, u32, setpriv and unshare. Only an administrator should install the reviewed and verified release from a trusted staging directory. Run the following as the QA service owner, using sudo only on the installer.

```sh
sudo bash deploy/install-kernel.sh "$(id -u)"
printf '%s\n' 'QA_KERNEL=/run/lkq-kernel.sock' > "$HOME/lk-qa/state/kernel.env"
systemctl --user restart lkq-portal
systemctl is-active lkq-kernel.socket
```

The socket checks peer credentials and permits one private trial per activation. The entry process creates separate PID, network and mount namespaces before configuring experimental devices. No host routes, global firewall or physical device queues are changed. A preflight can run without this service. An execution request then receives HTTP 503. Use `systemctl list-units 'lkq-kernel@*.service'` to check for an active trial. To retire the optional executor, cancel the current trial in the portal, clear the `QA_KERNEL` entry, restart the portal and disable the socket with `sudo systemctl disable --now lkq-kernel.socket`.

## Daily use

The tester and operator pages default to English. Use the header selector to switch to Simplified Chinese. The tester, `/admin`, `/observer/` and `/lab/` share the saved preference in the same browser profile on the QA origin. For a Chinese link use `/?lang=zh-CN` or `/admin?lang=zh-CN`. Switching languages leaves calls, job status and media selections intact. The Windows launcher saves just the language code in `state/launcher-language.txt` across temporary Chrome profiles.

Create one invitation per participant in a room named `qa-*`. An invitation has one role (`duplex`, `publisher` or `subscriber`) and one path (`direct`, `relay`, `group` or `vpn`). Invite the required roles into the same room. VPN rooms use a separate SFU and reject non-VPN seats. Testers can choose synthetic video without physical devices. Optional microphone and camera capture require explicit device access.

Use a baseline before applying impairments. A controlled call must show recent RTP in each required direction. Paused subscriptions and missing publications can fail that check. Direct calls are for baseline traffic. A shared action requires all active group members to have a verified path. It does not affect ordinary relay users in that room. A local timer restores the path after at most 60 seconds for a tester and 300 seconds for an operator. Offline mode affects media, signaling and telemetry of that QA session. Other host traffic and the recovery controls stay reachable.

The operator can replay a sanitized `lk-trace-v1` capture, use [timed byte opportunities](operations.md) or repeat a saved condition on another verified seat. Reports contain the compiled condition, direction counters, actual application offsets and restoration reason. The server retains up to 128 recent conditions, 30 batch/kernel jobs and 1,000 audit entries. Save relevant reports before they rotate. Treat reports as internal data even when no credentials or media are included.

## API and worker limits

Use same-origin JSON requests over HTTPS. Tester and operator logins use distinct secure cookies. Native apps can use the tester session returned by login as a bearer credential. The server rejects cross-origin requests and does not expose administrative LiveKit APIs. Always keep credentials out of query logs and reports.

| Request | Scope and behavior |
| --- | --- |
| `POST /qa/login`, `GET /qa/me`, `POST /qa/logout` | Redeem a single-use `code` with a display `name`. An operator sends `admin=true` from the designated workstation |
| `POST /qa/device`, `POST /qa/join`, `POST /qa/leave` | VPN profile rotation requires a VPN seat outside a call. Join returns a signed WSS session and optional relay parameters. Leave takes the current `joinId` |
| `POST /qa/token`, `POST /api/ingest` | Verify `room`, `peer` and `joinId` through the trusted SFU or a retained binding. Post a batch with the scoped token and retain the original IDs until HTTP 204 |
| `POST /qa/mark`, `POST /qa/profile` | Mark the current session or request a named condition for its owner |
| `POST /qa/invite`, `POST /qa/access` | Operator creates or revokes seats. Optional `build` accepts up to 64 ASCII letters, digits or `._+-`. Each invitation batch receives a `runId`. Renewal invalidates the previous session and issues a two-hour invitation |
| `GET /qa/run?id=…` | Operator downloads the invitation batch, attempts, verified SIDs, incident markers and condition summaries for these seats |
| `GET /qa/overview`, `GET /qa/trial?id=…` | Operator view of sessions, history, job summaries, network conditions and a detailed condition report |
| `POST /qa/control` | Operator sets a private or shared condition, uploads a trace, or supplies `repeat` and a new `joinId`. Use `name=clean` on the same scope to restore immediately |
| `POST /qa/task`, `GET /qa/job?id=…`, `POST /qa/cancel` | Queue a load or kernel job, inspect a report and cancel by ID. `kind=preflight` validates the kernel plan without starting it |
| `GET /observer/`, `GET /api/report`, `GET /api/replay`, `/lab/` | Operator-only QA analysis, scoped trace export and browser lab |

Issuing a join ticket records an attempt even when no SID is assigned. A client can send a `failure` stage of `setup`, `connect`, `publish` or `observer` with its leave request. Other values are rejected. An attempt without an end time indicates a missing leave receipt. A disconnected device may be unable to send one. The portal retains up to 64 recent attempts per seat for seven days. The optional build label is supplied by the test operator. Batch exports contain tester identifiers. Keep them internal.

Example load request for two rooms and four users follows.

```json
{"kind":"load","load":{"rooms":2,"peers":2,"publishers":1,"subscriptions":1,"rate":2,"seconds":15}}
```

Set `load.room` to an active non-VPN QA room and `rooms` to 1 for background traffic. The limits are 300 rooms, 300 users per room, 600 users total, 16 video subscriptions per user, 4,800 edges overall, 30 joins per second, and 5–3,600 seconds at steady state. The generator rotates subscribers across eligible sources and excludes self-subscriptions. The synthetic VP8 video is 320 × 180 at 10 fps, targeting 120 kbps. Go workers count RTP. A browser probe is needed to measure decoded frames.

The controller preserves room boundaries when dividing a run among 1–16 workers. Configure `state/workers.json` with unique `address` values and private `token` values of at least 32 bytes. A local address is an absolute Unix socket path. A remote address needs an HTTPS origin and optionally a `ca` path. Run `bin/qa -role worker` with a private `QA_WORKER_ADDR`, `QA_WORKER_SECRET`, `state/tls/server.crt`, `state/tls/server.key`, `dist/qa.ivf`, and the trusted test SFU configuration. The default SFU signaling address is loopback. A remote worker needs a separately provisioned, protected path to the same test backend. No client request can override its destination.

Each worker must reach the media target and pass the SFU census. For a distributed run, the controller starts the shared timer once every worker reports readiness. When it expires the controller releases all workers for draining. An early exit or a loss of contact fails the run. Timestamps in the combined report use the controller's clock.

A run compares SDK counts, active SFU identities, recent RTP on each requested subscription and observed room SIDs. A failed or partial reconciliation is visible separately from a media failure. Combined latency percentiles are the worst worker percentiles. Resource charts sample local user service cgroups. Check remote workers independently. The current deployment uses one generator and a single QA host.

### Pressure limits

At two-second intervals the portal samples memory on the QA host and counters on the loopback collector. Set positive integers in `~/lk-qa/state/limits.env` and restart `lkq-portal` during an idle window to tune these defaults.

| Variable | Default | Stops synthetic load when |
| --- | --- | --- |
| `QA_MIN_AVAILABLE_MIB` | 768 | Linux `MemAvailable` is below the limit for three consecutive checks |
| `QA_MAX_PENDING_ROWS` | 5000 | The collector has at least this many rows waiting for a database write to complete for three consecutive checks |
| `QA_MAX_STORAGE_ERRORS` | 3 | This many additional store calls have failed during sampling |

Three consecutive failed metric reads also stop a run. Any stop drains the generators and records the reason in `pressure.stopReason`. Operator cancellation has its own `canceled` status. Collection counters cover all sessions using the QA collector. They exclude any records still on a device. The report records counter resets and sampled peaks. A short spike between samples can be missed.

## Verification and rollback

```sh
go test -race ./...
go vet ./...
node tests/qa.cjs health
node tests/qa.cjs load 3 2 2 1 4 10
node tests/qa.cjs pressure
node tests/qa.cjs admin
node tests/qa.cjs direct sdk
node tests/qa.cjs relay retry trace
node tests/qa.cjs group shared
node tests/qa.cjs relay offline
node tests/qa.cjs vpn
node tests/qa.cjs relay background
node tests/qa.cjs workflow
node tests/qa.cjs matrix route calibrate nat rebind tcp fallback burst signal offline shared
node tests/qa.cjs cancel
```

To exercise two independent TLS workers against a local SFU, build the synthetic video first. Set `QA_TEST_SERVER` to the local LiveKit executable and optionally `QA_TEST_IP` to a private IPv4 address assigned to the test host. Run `go test -race -count=1 -run TestLocalCoordinatedMedia ./internal/traffic`. The test uses loopback signaling, a temporary local UDP media port and generated credentials. It verifies five rooms, 15 users, 20 subscriptions, a shared six-second interval and worker release.

Run the opt-in portal tests only on a dedicated QA installation. They create real sessions or scheduled faults. The VPN test uses temporary user-space tunnels and requires the workstation `qa-probe` binary. `workflow` reads a completed synthetic browser condition and replays its measured interval in the browser lab. The admin test saves local screenshots under `.tmp`. Use `node tests/qa.cjs load 1 30 10 9 4 30` for a controlled 30-person run. Increase load only after checking CPU, memory and data collection.

Cancel active tasks before maintenance. Previous files are kept in `~/lk-qa/backups`. The installer attempts a rollback on failed readiness. To suspend the QA site, stop the installed `lkq-` user services and disable the optional kernel socket. Keep the original `lko-` services and `lkn-lab` running. Preserve the state directory and certificate material for recovery. Revoke old invitations and device credentials before reusing a test account.
