# LiveKit 网络实验室

[项目首页](../README.md) · [PVE 虚拟网络](pve.zh-CN.md) · [设备与拓扑](devices.zh-CN.md) · [物理网络与网关](physical.zh-CN.md) · [英文指南](guide.md) · [接口与参数](operations.md) · [实测记录](validation.zh-CN.md) · [架构与实施状态](architecture.zh-CN.md) · [多人入会验证](capacity-check.zh-CN.md)

用一间独立的 LiveKit 测试会议，重现某个客户端经历的网络条件。实验室在真实的浏览器和 SFU 之间调度加密的 UDP 数据包。信令由单独的 TCP 代理控制。可以观察同一次故障是否导致 SDK 重连、收不到视频、NACK 增长或 SFU 重传。

要给测试人员发邀请、加入背景用户或在 300 间房批量入会，见[日常测试与压测](qa-network.zh-CN.md)。要验证内核 NAT、ICE/TCP 与带宽共享，见[Linux 隔离实验](linux-topology.zh-CN.md)。下文只介绍可以独立运行的浏览器实验室。

保存判定条件、对比不同构建或从多人的观测数据生成场景，见[回归案例](cases.zh-CN.md)。当前进度与待验证项见[交付计划](roadmap.zh-CN.md)。

## 切换语言

首次打开默认英文，右上角选择 **简体中文** 后会在当前站点记住偏好。切换时保留编辑内容、时间轴位置和正在进行的实验。自定义场景名称、标识符和原始日志保持原样。通过 Observer 使用时，两个页面共享语言设置，可用 `/lab/?lang=zh-CN` 和 `/lab/?lang=en` 指定入口语言。独立部署用 `/?lang=zh-CN` 和 `/?lang=en`。

## 构建环境

实验室 `go.mod` 指定 Go 1.26.12。构建脚本也用同一工具链编译 QA 采集器和 LiveKit 的临时构建。Go SDK v2.18.1 与本模块的 `livekit/protocol` v1.50.1 搭配使用。观测端保留自己的协议依赖，直接沿用其版本会导致该 SDK 的 SIP 返回类型编译错误。安装与命令见[构建说明](guide.md#build)。

Windows 将测试 SFU 和实验室的子进程加入各自的 Job Object。管理进程退出时关闭任务句柄，系统会回收本次测试的进程。Linux 使用独立进程组和父进程退出信号。

## 快速试用

已在现有 Linux 用户服务旁部署时，从 Windows 的观测台进入「网络实验室」。本次安装的入口为 [网络实验室](http://192.168.3.147:8790/lab/) 和 [观测台](http://192.168.3.147:8790/)。仅配置的工作站能通过观测台访问。单独启动时使用 [本机页面](http://127.0.0.1:18791/)。

1. 选「干净链路」，点击「开始实验」。实验使用合成的 VP8 视频，目标为 640 × 360、15 帧/秒。接收端看到视频且每个客户端都有双向中继流量后开始计时。启动和收尾时间另外计算。
2. 对照「信令隔离」和「下行媒体隔离」。前者主动断开 WebSocket，同时保留媒体。后者只切断发往接收端的 UDP 流量。对比最长帧间隔、重连次数与恢复时间。
3. 选「共享出口拥塞」，拖动时间轴。`viewer` 与 `colleague` 共享 `branch` 下行队列。`control` 经过独立出口。点击客户端查看当前路径和每一跳的上下行参数。下方的初始路径可以按顺序选取链路。点击链路直接编辑当前生效的阶段。
4. 在「故障时间线」增加链路变化、切换路径或 UDP 端口。恢复时选中需要更新的方向，把各项填 0 并取消隔离。信令另设为恢复。不勾选某个方向会保留该方向现有设置。
5. 运行后在「实验报告」查看每秒接收帧率、链路丢弃、实际执行时间和 SDK 事件。选择「载入原场景重测」会保留相同拓扑、条件与种子。选择「从观测值拟合」会只用选中端的测量值生成新场景，适合验证观测能还原多少问题。

## 新增、拷贝和删除场景

- 点右上角「新增场景」，填写名称、时长和种子。默认 30 秒，包含一个发布端和一个订阅端，两条链路都畅通，时间线为空。创建后从左侧「我的场景」打开。用「场景设置」改名或修改时长。
- 要以预设或现有场景为起点，点标题下的「拷贝场景」。副本使用独立编号，保留当前拓扑、故障时间线与随机种子。也可先编辑预设，点「应用到草稿」，再点「保存场景」。导入的场景和从实验报告载入的条件也可以保存。
- 编辑已保存场景时，点编辑框的「保存」即更新服务器上的版本。可以收藏含 `#scenario-` 的地址。多个窗口同时编辑时，旧版本不会覆盖新版本。出现冲突可拷贝草稿保留本次修改，再点「刷新」并重新打开原场景。
- 选中自建场景，点「删除场景」并核对名称后确认。删除无法撤销，需要备份时先导出。预设、其他副本和已有实验报告均保留。
- 「我的场景」由获准访问同一实验室的操作员共享，使用服务器的 `-state` 目录下的 `scenarios/`，刷新浏览器或重启服务后仍保留。场景文件与实验报告分开保存。请勿在名称中放入个人信息。

### 以突发丢包与恢复为例

默认预览 4 秒，点 `viewer` 查看当前路径，点「编辑 4 s 下行」或直接点 `wifi` 进入对应阶段。顶部「编辑阶段」可以切换初始配置和各个时间点。一个方向更新后会持续到下一次该方向发生变化。不同方向可能由不同时间点的配置决定。共享链路的修改影响所有经过它的客户端。

| 时间 | 订阅端下行 |
| --- | --- |
| 0 至 4 秒前 | 畅通 |
| 4 至 10 秒前 | 延迟 65 ms，抖动 12 ms，丢包 3%，连丢 2 包 |
| 10 至 17 秒前 | 延迟 120 ms，抖动 35 ms，丢包 9%，连丢 4 包，限速 400 kbps，队列 220 ms |
| 17 至 24 秒 | 恢复畅通 |

一次普通实验使用独立的测试 SFU，按轮次生成实验报告。在「最近实验」中查看这次的实际执行时刻、画面间隔和重传。观测台首页的房间数统计已接入采集器的房间，不能用作实验完成次数。

## 从客户现场开始

在观测 SDK 1.3.0 及以上版本的 `observeRoom` 选项中，为需要诊断的会话加入以下配置。新旧客户端都可以使用常规的媒体采样或服务端统计生成场景。

```ts
recorder: { intervalMs: 500, beforeMs: 60000, afterMs: 30000, maxTracks: 2 },
offline: { namespace: stableOpaqueAccountId },
```

- 网络状态发生变化时，RN 可调用 `watcher.context("network", "wifi")`、`"cellular"` 或 `"none"`。RN 的离线存储还要提供应用自己的 AsyncStorage 适配器。可调用 `watcher.capture()` 主动保留前后数据，进入后台前调用 `await watcher.persist()`。触发前的环形缓存在内存中，进程被系统直接终止时可能丢失。
- 在观测台按问题发生时间查询会议，在参与者列表、订阅或事件表中点选目标 SID。选择异常和时间范围，可选 15、30、60、90、180 或 300 秒，受当前查询窗口限制。默认取异常前 60 秒和后 30 秒。短通话可以选择「会议窗口末尾」和 15 秒。
- 点击「在实验室重测」会把同源的脱敏现场传入实验室。也可「导出网络现场」后在独立实验室点击「导入现场 / 场景」。导入后请先核对缺失采样、事件、方向与时间轴，确认后点击「开始实验」。
- 没有客户数据也可以导入[换网样例](../examples/network-trace.json)，勾选「根据 Wi-Fi / 蜂窝切换路径和端口」再点「重新拟合」。样例包含双向收发、弱网、离线和蜂窝恢复，使用虚构数字。

### 数据如何变成网络条件

| 现场数据 | 回放处理 |
| --- | --- |
| 客户端高频、普通和 SFU 采样 | 按方向分窗，按上述顺序择一，按实际覆盖时长分摊包数。高频采样不重复计入普通报表。 |
| RTT 和抖动 | 单向延迟近似为 RTT 的一半。抖动作为每包随机延迟的标准差，负的总延迟截断到 0。 |
| 丢失包、收发包 | 接收端按丢失数与预期包数估计，发送端使用已发送包数作为分母。已恢复的损失、反馈延迟和重传都会影响估计。 |
| 带宽 | 只有明确勾选限速估计时，才采用候选连接对报告的可用带宽。流量低可能来自编码器降码率或静态画面。 |
| 明确离线 | `offline` 或 `none` 到 `online`、`wifi` 或 `cellular` 期间切断双向媒体和信令。没有恢复点时持续到现场结束。 |
| 已记录的重连 | 默认只用作对照。可尝试把成对重连事件前半段设成假设中断。仅信令重连只切信令。与已知离线重叠的假设会跳过。 |
| Wi-Fi 与蜂窝切换 | 可选开关会切换虚拟路径并更换 SFU 看到的 UDP 源端口。只有明确记录了两种网络状态才会生成切换。 |
| 空白时段 | 标出没有测量的时间窗，默认不附加损伤。仅凭没有上报无法判定断网。 |

每次最多 300 秒、12,000 条原始观测。实验前最多留 2.5 秒准备，结尾最多留 7 秒恢复，总时长限制在 12–300 秒。自动分窗通常为 1 秒，有足够高频记录时会缩到 500 或 250 毫秒。也可手动选择 250、500、1000、2000、5000 毫秒。选择更细的窗口无法补回现场没有记录的数据。时间戳以原始相对时间为准，现场记录中的时钟偏差只作参考。

### 结果怎么读

- 最长帧间隔是该测试客户端多路订阅合计的画面间隔，含实验结束时尚未恢复的部分。浏览器支持视频帧回调时按回调记录，否则每约 200 毫秒检查解码帧数。其他视频流仍在播放时，单路冻结可能被掩盖。结束有画面要求连接状态正常且最近 1 秒有帧。
- SDK 恢复时间从客户端开始重连计时。画面可能更早停止，也可能更晚恢复。现场的单窗累计冻结时间与接收端最长帧间隔含义不同。NACK、PLI 来自客户端常规采样，RTX 来自实验窗口内的 SFU 下行统计。结尾剩余的 SFU 批次可能没有进入窗口。缺少服务端采样时，0 字节不能证明没有重传。
- 固定种子可以重复每个方向的随机序列。浏览器发包节奏、拥塞控制、编解码、内核调度和网络反馈仍会影响结果。建议各构建跑多轮，先看恢复次数和结束出帧，再看每轮最长事件的 P50、P95。分位数按最近秩计算，未恢复的轮次不进入恢复耗时分位数。
- 该工具只重建可观测的网络条件。它不能恢复客户的媒体内容、每一个原始包、无线电状态、物理交换机或原生 RN 后台策略。采集端与重测端的版本、设备差异也会改变结果。请用对照实验检验假设。

## 构建与部署

需要 Go 1.26、Node.js 22、支持 WebRTC 的 Firefox 或 Chromium，以及相邻的 `lk-media-observer` 工程。优先复用已有的 LiveKit 服务端和 JS SDK 构建。普通 SFU 可以承载媒体，获取实验的 SFU 重传数据需要带观测导出的构建。

```sh
cd ../lk-media-observer
npm ci
npm run sdk
# Skip when the instrumented server is already present.
go run ./cmd/sfu-build -src ../others/livekit-server -out bin/livekit-observed
cd ../lk-network-lab
node scripts/build-session.mjs
go build -o bin/lab ./cmd/lab
bin/lab serve
```

Windows 使用以下命令。只启动无头浏览器和测试房间，不需要安装驱动或改网卡。

```powershell
go build -o bin/lab.exe ./cmd/lab
bin/lab.exe serve -sfu ../lk-media-observer/bin/livekit-observed.exe -browser "C:\Program Files\Google\Chrome\Application\chrome.exe"
```

默认使用 `../client-sdk-js/dist/livekit-client.esm.mjs`，缺少时回退到观测工程已安装的 npm SDK。用 `OBSERVER_SRC` 指定其他观测工程路径，用 `LIVEKIT_JS` 指定目标 ESM。要打开双构建对比，可以准备另一个 JS 包，或通过 `-candidate-sfu` 指定另一个 LiveKit 服务端程序。

```sh
LIVEKIT_JS=../lk-media-observer/node_modules/livekit-client/dist/livekit-client.esm.mjs \
  node scripts/build-session.mjs dist/session-npm.js
bin/lab serve -build local -candidate-name npm -candidate-session dist/session-npm.js
```

「轮次」为每个构建运行 1–20 次。A/B 模式每轮交替跑两个构建。标签和文件内容都要有差异，文件替换后需重启实验服务。对比时要求场景指纹相同，指纹包含拓扑、时间线和种子，忽略场景名称及现场摘要。同一 SDK 版本号可以对应不同的构建内容。

### 接入 Linux 用户服务

已部署的用户服务叫 `lkn-lab`，工作目录为 `~/lk-network-lab`。实验服务只监听 `127.0.0.1:18791`。观测服务通过 `OBSERVER_LAB=http://127.0.0.1:18791` 和 `/lab/` 代理提供原来的局域网入口。继续沿用观测台的可信工作站和 Host 校验。仅在可信内网使用这种 HTTP 部署。跨不可信网络时应另行提供有身份认证的 TLS 入口。

构建好 Linux amd64 的实验和观测程序、观测网页、SDK 压缩包以及两个浏览器会话包后，运行 `node scripts/package.mjs --observer --candidate`。把生成的压缩包传到 Linux 用户目录。只有一个浏览器构建时省略 `--candidate`。已有兼容观测服务时可省略 `--observer` 并相应调整文件名。

```sh
mkdir -p ~/lab-stage
tar -xzf ~/lk-network-lab-linux-amd64-observer.tgz -C ~/lab-stage
bash ~/lab-stage/deploy/install-user.sh
systemctl --user is-active lkn-lab lko-collector
curl -fsS http://127.0.0.1:18791/api/status
```

安装脚本要求同一用户已部署 `~/lk-media-observer`、已安装 Firefox，并在 `~/lk-media-observer/bin/livekit-observed` 提供实验用 SFU。使用独立的暂存目录运行安装脚本。旧程序和页面入口会备份到 `~/lk-network-lab/backups`，更新时会重启实验与采集服务。服务单批串行运行，停止会保留已完成的轮次。`state/runs` 最多保留 60 份或 256 MiB 报告，重启后可继续读取。报告涉及自定义名称和运行时间，分享前请检查内容。

## 按包长和发送机会回放

已经有分方向的毫秒发送时刻时可以直接导入，避免把这些时刻重新平均成固定带宽。每行一个非负整数，同一毫秒可重复。每个时刻有 1,500 字节预算，小包可以共享同一时刻，大包等到最后一个所需的机会才可发出。空闲时不能把之前的信用带到未来。此格式借鉴 [Mahimahi mm-link](https://manpages.debian.org/testing/mahimahi/mm-link.1.en.html)。它不能从 getStats 还原未采集的逐包轨迹。

```sh
go run ./cmd/lab slots -up examples/uplink.trace -down examples/downlink.trace -period-ms 1000 -queue-ms 250 -out slots.json
go run ./cmd/lab validate -plan slots.json
go run ./cmd/lab run -plan slots.json
```

默认作用于双人场景的 `wifi`。用 `-plan` 和 `-link` 指定已有场景与链路，`-duration-ms` 设置整轮时长。`period-ms=0` 只跑一次，预算耗尽后该方向不能继续发包。循环周期不得小于末尾时间戳，最长 300,000 ms。全场最多 240,000 个时刻。同一方向不能再填固定带宽。超过排队预算计入 `overflow`，没有后续发送机会计入 `exhausted`，`scheduledBytes` 是已获预算的字节数，可能包含尚未实际发出的包。要验证恢复，在时间线末尾追加 `{}` 清除条件并延长场景。

## 命令行与原始日志

```sh
bin/lab presets -preset 0 -out loss.json
bin/lab validate -plan loss.json
bin/lab run -plan loss.json -out first.json
bin/lab run -plan loss.json -out second.json
bin/lab compare first.json second.json

bin/lab derive -in examples/network-trace.json -handoffs -out handoff.json
bin/lab derive -in first.json -peer viewer -out refit.json
bin/lab derive -logs -room RM_test -peer PA_test \
  -from 1700000000000 -to 1700000020000 -out incident.json \
  examples/observer.jsonl examples/livekit.jsonl
```

- 原始日志按每行一个 JSON 对象解析。填写确切的房间和参与者 SID，时间范围用 Unix 毫秒，含起点、不含终点。转换时关联同一次入会的客户端 SID 变化，按记录 ID 去重。LiveKit JSON 日志支持数字秒、毫秒或 RFC 3339 格式的 `ts`。日志里的任意文本、地址和标识不会写入生成的场景。
- 若同时提供 `-in` 现场与 `-logs`，应保证时间窗口相同。只追加日志和 Webhook 事件，避免重复累加采样。仅有单条重连日志时无法得知真实的网络条件。
- `-estimate-interruptions`、`-estimate-rate`、`-handoffs` 均默认关闭。`-step-ms` 可调整分窗。`run -check` 会在接收端无统计、末尾无画面、重连未完成或采样被截断时返回非零状态。`-max-gap-ms` 可设置符合场景预期的最长帧间隔上限。检查前会先写 JSON 报告。

## 边界与排查

每轮支持 2–8 个客户端、最多 3 个发布者、24 条链路、每条路径最多 8 跳、800 次变化。浏览器客户端在同一台主机中运行，与生产会议隔离。适合复现大会议中选定参与者或一组共用瓶颈的客户端。无法直接复现几百个客户端的 CPU、编码压力和全量订阅关系。

每轮使用独立的 [Pion TURN](https://github.com/pion/turn) UDP 中继，强制媒体经过本机回环的临时 SFU。不会改变主机路由或影响 SSH。信令支持硬隔离，UDP 路径支持时延、抖动、突发丢包、有限队列限速、乱序、复制和切换端口。重传由实际 WebRTC 协议栈触发。具体字段与完整 API 见[参数与部署参考](operations.md)。

首帧超时可检查浏览器是否能启动、临时用户目录是否可写、SFU 是否包含回环候选支持。服务异常可执行 `journalctl --user-unit lkn-lab -n 50 --no-pager` 查看服务日志。长时间没有现场数据时，请检查上报令牌、离线队列、所选时间与 SID。查询被截断时应缩短窗口。
