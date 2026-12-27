# 自托管 LiveKit 的跨 SFU 级联

[第一阶段实测](cascade-validation.zh-CN.md) · [网络架构](architecture.zh-CN.md) · [单节点与多房容量](capacity-check.zh-CN.md)

2026-12-27。目标是让一个逻辑会议的用户就近连接不同的自托管 SFU，跨区只传递发布源，区域内由本地 SFU 分发。先用独立中继验证可行性。现有 QA 入口、观测台和 LiveKit Server 的转发逻辑均保持原样。

## 哪一层解决什么问题

| 方案 | 能力和边界 | 本次处理 |
| --- | --- | --- |
| 自托管 LiveKit + Redis | 节点共享路由和房间状态，可以按房间分配服务器。官方[分布式部署](https://docs.livekit.io/transport/self-hosting/distributed/)和[容量说明](https://docs.livekit.io/transport/self-hosting/benchmark/)明确了单房仍受单节点容量约束 | 多房间优先使用这个方案，先测单房再决定是否拆分 |
| LiveKit Cloud | 官方[分布式媒体架构](https://livekit.com/blog/scaling-webrtc-with-distributed-mesh)描述了同一会议跨节点分发 | 作为架构参考 |
| [livekit-global-scaling](https://github.com/jason-shen/livekit-global-scaling/tree/a04a278eb0376046604e1596b31c0db4e1ee4496) | Go SDK 订阅源房、向目标房重新发布。各区有独立的房间、PeerConnection、参与者和轨道 SID | 固定提交做第一阶段验证，未修改中继源码 |
| [CrabKit](https://github.com/sockudo/crabkit/blob/6c64579ab40225f8a3447af5e64f7e9f78e216c2/website/src/content/docs/docs/move-forward.md) | 兼容 LiveKit 接口的 Rust SFU，使用[节点间 TCP 连接](https://github.com/sockudo/crabkit/blob/6c64579ab40225f8a3447af5e64f7e9f78e216c2/crates/rtc/src/link.rs)传递代理轨道与所需层信息，需要替换媒体服务 | 只查阅代码，没有纳入性能对比 |

核对了 LiveKit [v1.14.1](https://github.com/livekit/livekit/blob/v1.14.1/pkg/service/roommanager.go#L948-L954)、[当日默认分支](https://github.com/livekit/livekit/blob/dc8dcc1492c2f2119b03fedb964a9cc3f4fcb974/pkg/service/roommanager.go#L949-L955)和[测试机对应源码](https://github.com/livekit/livekit/blob/26975ef057640d37d1db916bb15d04e0a259764a/pkg/service/roommanager.go#L902-L908)。三份 `RoomManager` 的 `ForwardParticipant` 和 `MoveParticipant` 都返回 `not implemented`。SDK 中存在方法名不足以说明自建服务实现了跨节点转发。可参阅官方讨论 [#4203](https://github.com/livekit/livekit/issues/4203) 和 [#1641](https://github.com/livekit/livekit/issues/1641)。

第三方中继采用 Apache-2.0，核查时没有 GitHub Release。[上游 CI](https://github.com/jason-shen/livekit-global-scaling/actions/runs/30471797211) 的竞态和集成任务成功，构建检查和 lint 任务失败。本地从固定源码独立编译、校验依赖、运行单元和集成测试。`go mod tidy -diff` 会把 `github.com/pion/sdp/v3` 从间接依赖移到直接依赖，本次保留原文件。

## 会议、媒体和观测

```mermaid
flowchart LR
  A["用户 A"] <-->|WebRTC| S["SFU A · qa-cascade@syd"]
  B["用户 B"] <-->|WebRTC| U["SFU B · qa-cascade@usw"]
  C["用户 C"] <-->|WebRTC| F["SFU C · qa-cascade@fra"]
  S <-->|订阅与重发| R["fanoutd 主副本与备用副本"]
  U <-->|仅此路径可注入故障| R
  F <-->|订阅与重发| R
  R --- D["Redis 租约与状态"]
  R --- N["NATS 变更通知"]
  S & U & F --> O["临时独立采集器"]
```

- `syd`、`usw`、`fra` 分别对应下文的 A、B、C 区，均是同一主机内的区域别名。业务层把逻辑会议 `qa-cascade` 分为 1 至 3 个物理房。在测试驱动中按编号轮转分区，真实服务应由鉴权和就近调度确定区域，只向客户端签发对应物理房的令牌。
- 调用 `POST /v1/rooms/{logical}/regions/{region}/activate` 登记活跃区。一个逻辑房的每个源区持有一份 Redis 租约，NATS 通知变更。默认租约 10 秒、每 3 秒续租、每 5 秒对账。在接管用例中，主副本持有三个源区的租约后才加入备用副本。
- 一个源区建立一个隐藏订阅者。每个发布者在其他活跃区分别建立一个发布连接。对于每人一条视频的本次配置，`P` 位发布者、`R` 个区域对应 `P × (R − 1)` 条跨区重发轨道和 `R` 个中继订阅者。单区基线关闭中继。跨区连接数量取决于发布者和活跃区域，不能把每个下游订阅都算作独立的跨区传输。
- [轨道标识](https://github.com/jason-shen/livekit-global-scaling/blob/a04a278eb0376046604e1596b31c0db4e1ee4496/pkg/trackidentity/identity.go)通过 `relay:v1:` 和 Base64URL JSON 携带来源。探针联合校验物理发布身份、源区、原始身份和源轨 SID。每个接收者只为每个预期源计一次。接管时单独记录物理 SID 切换、重复发布、交错到达的有效媒体和 SFU 清理空白帧。
- SFU 通过现有观测导出层上报到独立采集器，按 SDK 返回的房间 SID 匹配报告。观测端的参与者 SID 包含中继以及被替换的连接。生产接入时建议把逻辑会议、区域、物理房 SID、业务用户、入会实例、源轨 SID 和重发轨道 SID 作为关联字段。只在跨区传输边界统计跨区字节，单独展示客户端下行和 SFU 总流量。
- [视频与功能边界](https://github.com/jason-shen/livekit-global-scaling/tree/a04a278eb0376046604e1596b31c0db4e1ee4496#limitations)包括跨区视频只转发选定的一层，支持 VP8/H.264，拒绝 VP9、AV1 和 Opus RED。关键帧请求可以回传，丢包重传和带宽估计分段处理。定向数据、RPC、附件字节流、应用层端到端加密和跨区多层订阅不能按原样使用。本轮未开启数据转发。

## 安全边界

一次运行对应一个 systemd 临时服务。启动器核验构建清单，取得同一目录的排他锁，在 `PrivateNetwork` 和 `PrivateTmp` 中启动。调度器比对进入前后的网络命名空间编号，确认仅存在回环接口后才配置桥和 veth。没有默认路由、宿主 NAT、宿主物理网卡规则或局域网监听。

| 隔离位置 | 作用 |
| --- | --- |
| `10.219.72.1` | 测试网桥、Go SDK 用户、独立采集器。GStreamer 从此命名空间的回环端口接收抽样 RTP |
| `10.219.72.11–13` | 各有独立网络栈的 SFU，信令 7880，UDP 17882。每区单独生成临时凭据 |
| `10.219.72.2` | 中继及备用进程，控制 API 8080、8081，Redis 和 NATS 只监听此命名空间的回环地址 |
| `to-usw` 与 `to-relay` | 桥端口的两条出向队列按源 IP 精确匹配中继和 B 区。只影响两者之间的媒体和信令，其他流量走默认队列 |

只有编排器需要创建网络命名空间和队列的权限。SFU、中继、采集器、Redis、NATS、发送端和解码器都降权到 UID/GID 65534，清空附加组和能力。每次运行上限为 480 秒、6,500 MiB 内存、1,024 个任务，禁用该单元的交换空间。视频实验监测到系统可用内存低于 1 GiB 会退出。服务结束后操作系统回收私有网络、进程组、临时配置和本地采集日志。

中继控制接口未配置鉴权，保持在实验私网内。实际业务需要服务间鉴权、区域级凭据隔离、身份前缀保留、租约失效时的旧发布回收，以及跨区录制、权限和踢人策略。当前实验入口只供管理员按需执行。

## 复现步骤

### 现有测试机

2026-12-27 的测试机可直接运行以下命令。第一组离线查看 13 份已保存的结果。第二组按需启动新实验，完成后退出。`/run` 中的工作目录在重启后会消失。Linux 用户目录 `~/lk-cascade-validation/` 保留了离线包和 `packages/` 中的运行依赖，可按下文恢复。

```sh
cd ~/lk-cascade-validation
python3 -B results/summarize.py results/cascade
```

```sh
sudo /run/lk-cascade-phase1/run.sh smoke
sudo /run/lk-cascade-phase1/run.sh network300
```

### 构建

使用 Go 1.26.12、Node.js 22、tar 和带 libvpx 的 FFmpeg。优先复用已有 `bin/qa-sfu`、`bin/qa-collector`、`dist/qa.ivf`。首次使用按 [QA 构建](qa.md#package)准备兄弟工程并执行 `node scripts/build-qa.mjs`。本实验不要求安装 QA 门户、Docker 或 ClickHouse。

从本仓库运行以下命令。构建脚本对上游归档做 SHA-256 校验，在独立目录解包，分别使用项目自身的 Go 模块构建。归档变化会中止构建，先核对版本与来源。

```sh
rev=a04a278eb0376046604e1596b31c0db4e1ee4496
mkdir -p .tmp
curl -fL "https://codeload.github.com/jason-shen/livekit-global-scaling/tar.gz/$rev" \
  -o ".tmp/livekit-global-scaling-$rev.tar.gz"
node scripts/build-cascade.mjs
```

输出 `bin/lk-cascade-linux-amd64.tgz` 和该归档的校验值。包内包括 Go 探针、上游中继及其集成测试二进制、SFU、独立观测采集器、合成视频、脚本与清单。构建脚本不读取业务配置。主机上的 Redis 和 NATS 二进制单独准备。

### Linux 准备

需要 amd64 Linux、systemd、Python 3.10+、iproute2、iputils、util-linux、GStreamer 及 `udpsrc`、`rtpjitterbuffer`、`rtpvp8depay`、`vp8dec`、`fdsink`。内核需支持 network namespace、bridge、veth、prio、u32 和 netem。可使用下列命令检查解码组件。

```sh
for element in udpsrc rtpjitterbuffer rtpvp8depay vp8dec fdsink
do
  gst-inspect-1.0 "$element" >/dev/null || exit 1
done
```

以下为 Ubuntu 的准备方式，使用专用空目录。将构建输出的 SHA-256 传给 `BUNDLE_SHA256`，在放有压缩包的目录执行。若机器已有可执行的 Redis、NATS 和共享库，可直接复制这些二进制，跳过下载和解包。不要使用现网实例。

```sh
set -eu
: "${BUNDLE_SHA256:?Use the digest printed by build-cascade.mjs}"
bundle=lk-cascade-linux-amd64.tgz
home=$(sudo mktemp -d /run/lk-cascade.XXXXXXXX)
sudo chmod 755 "$home"
sudo install -m 600 "$bundle" "$home/bundle.tgz"
printf '%s  %s\n' "$BUNDLE_SHA256" "$home/bundle.tgz" | sudo sha256sum -c -
sudo tar --no-same-owner -xzf "$home/bundle.tgz" -C "$home"
sudo chmod 755 "$home"/run.sh "$home"/fanoutd "$home"/fanout-check \
  "$home"/qa-sfu "$home"/qa-collector "$home"/cascade-check
sudo chmod 644 "$home"/qa.ivf

packages=$(mktemp -d)
(
  cd "$packages"
  apt-get download redis-tools redis-server nats-server liblzf1
  for deb in ./*.deb
  do
    dpkg-deb -x "$deb" unpack
  done
  sudo install -m 755 unpack/usr/bin/redis-server "$home/redis-server"
  sudo install -m 755 unpack/usr/sbin/nats-server "$home/nats-server"
  sudo install -m 644 unpack/usr/lib/x86_64-linux-gnu/liblzf.so.1 "$home/liblzf.so.1"
)
sudo find "$home" -maxdepth 1 -type f -exec chmod go-w {} +
printf 'Test directory %s\n' "$home"
```

本轮使用 Ubuntu 的 Redis 8.0.6、NATS Server 2.14.3、liblzf 3.6。其他发行版请通过 `ldd` 检查运行库路径。测试目录须位于允许执行、管理员独占写入且在 `ProtectHome`、`PrivateTmp` 下可见的位置。`/run` 中的包重启后失效。

### 串行执行

每条命令创建一个新的隔离环境，成功时退出码为 0。验收条件未通过也会在标准输出保留 JSON，启动失败请查看标准错误。以下循环会跑完所有用例并保留失败状态。

```sh
out=$(mktemp -d)
status=0
for test in audio smoke single dual triple network failover \
            network300 failover300 failover-fast failover-long
do
  sudo "$home/run.sh" "$test" > "$out/$test.json" || status=1
done
printf 'Results %s, status %s\n' "$out" "$status"
systemctl --no-pager --no-legend list-units 'lk-cascade-*.service'
```

| 用例 | 输入与判定 |
| --- | --- |
| `audio` | 上游 11 项三节点 Opus 合成音频集成测试，全数通过且不得跳过 |
| `smoke` | 三区 12 人、6 发、每人 5 收，抽 9 路做 VP8 解码和像素对照 |
| `single`、`dual`、`triple` | 300 人、17 发、每人 16 收，分别为 300、150+150、100+100+100 人。每秒加入 12 人，准备完成后连续测 40 秒 |
| `network` | 小场内分别测双向每程 30、80、150 ms 延迟与独立随机丢包 1%、3%、5%、10%，最后对指定链路双向断开约 6 秒并恢复 |
| `failover` | 小场开启第二副本，确认备用副本不抢占，强制结束本次测试的主中继，观察租约、媒体、重复发布与画面恢复。严格判定不允许新旧重发轨道在同一源和目标房重复出现 |
| `network300`、`failover300` | 用同一套故障脚本复测 300 人、17 发、每人 16 收。准备完成后先记录 8 秒对照，继续抽样 9 路解码。长场每 45 秒读取一个左闭右开的时间窗，留 5 秒上报余量，避免采集器的 12 万行轮换覆盖前段。合并时流量求和，房间 SID 匹配到的参与者取单窗最大值 |
| `failover-fast`、`failover-long` | 保持小场和进程故障方式相同，租约有效期、续租间隔、对账周期分别改成 4/1/1 秒和 25/3/5 秒。用于量化接管时间与发布重叠之间的关系 |

[探针](../cmd/cascade-check/main.go)每 500 ms 汇总状态，每 2 秒通过 LiveKit 管理 API 核对参与者与轨道。[编排器](../tests/cascade/stack.py)只输出聚合数值和区域别名。[测量代码](../tests/cascade/measure.py)、[解码对照](../tests/cascade/decoder.py)和[故障控制](../tests/cascade/faults.py)不依赖客户日志。用例会以 `passed` 记录是否满足该次判定，`network` 的连通性通过仍可能伴随明显的图像损伤。需要提前中止时，核对上方 `systemctl` 输出并停止对应的单个临时服务。无需清理宿主队列或重启原 QA 服务。

### 查看结果与离线回归

在仓库根目录执行。把 `docs/fixtures/cascade` 换成上一步的输出目录即可重新汇总。汇总器保留失败判定，并单列控制面、RTP 和解码画面的恢复时间。读取的目录应只含本实验 JSON。

```sh
python3 -B tests/cascade/summarize.py docs/fixtures/cascade
python3 -B -m unittest discover -s tests/cascade -v
go test -race -count=1 ./cmd/cascade-check
```

要核查一次接管，先看 `takeover.allOwnedByMs` 与 `recovery.allReceivingByMs` 的差值，再逐方向看 `decodedRecovery.matchingByMs`。若 `publicationOverlap.duplicateFree` 为假，用 `recovery.maxExtraPublications` 评估订阅和 UI 风险，用 `final.overlapEdges` 判断是否实际收到新旧轨道交迭的业务媒体。`final.lateFlushes` 专门记录新媒体已到达之后，旧轨道才发来的 LiveKit 清理空白帧。
