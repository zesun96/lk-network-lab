# 真实 Wi-Fi 测试网的选型与接线

[设备管理与策略下发](devices.zh-CN.md) · [架构总览](architecture.zh-CN.md) · [真人 QA](qa-network.zh-CN.md) · [Linux 隔离实验](linux-topology.zh-CN.md) · [离线接线对照图](physical-wiring.html?lang=zh-CN)

2026-12-27 技术调研。已核对开源项目的文档、关键实现与本仓库的接入限制。接法 B 已有[可运行的软件和接入手册](physical.zh-CN.md)，包含独立网关、物理网络页、网关计数和可选设备采集。已用隔离网络验证软件路径。接线图只用于规划，实际硬件与漫游仍待实测。

2026-12-28 实施更新。希望通过网页临时改变 AP 接入 VLAN 时，优先选三网口 Linux 网关。两个接入口加入专用隔离网桥，上联独立。已验证网关策略回读、端口切换、同 VLAN 隔离和异常退出恢复。外置交换机仍需本地配置 VLAN，具体见[受管接线示例](devices.zh-CN.md#可选的-linux-网桥接入口)。

现有四网口 PVE 的零采购方案已在 [虚拟网络手册](pve.zh-CN.md) 实施。先用两条软件链路和独立 LiveKit 服务验收，增加真实无线终端时再接两台桥接 AP。保留管理口并单独使用剩余三个网口，可以省去外置交换机。

## 先决定要复现哪一种故障

| 测试目标 | 实际接法 | 可以验证的现象 |
| --- | --- | --- |
| 两个独立的 Wi-Fi 出口，模拟用户从家里切到另一个网络 | 两台支持所需模块的 OpenWrt 路由器，各自开 DHCP 和 NAT。WAN 口接普通交换机 | IP 或出口映射改变、ICE 选路、媒体恢复以及日志补传 |
| 办公区和会议室共用楼宇出口，单独控制每组或其中一台手机 | 两台 AP 加一台专用 Linux 网关。分两个 VLAN，或接网关的两个独立测试口 | 单端/分组弱网、两组争用公共带宽、端到端方向校准 |
| 有通话的手机从 AP A 漫游到 AP B，期望 IP 保持不变 | 两台 AP 桥接同一二层网络，使用相同 SSID 和安全配置，单一 DHCP 服务 | 关联的 BSSID 是否变化、断流间隔、是否真的发生 ICE 重启 |
| 只想先用两台手机验证通话中的弱网表现 | 已有局域网和 [QA 入口](https://192.168.3.147:9443/)，签发独立中继或共享出口邀请 | 真实终端的受控媒体路径。可先验证采集、恢复与重测，无法据此断言发生了无线漫游 |

**第一步可以不买交换机。** 如果上游交换机或路由器已有两个可用的测试接入口，且两台路由器能运行 OpenWrt、`tc` 和 `sch_netem`，先用第一种接法。若已有无法更换固件的家用路由器，优先用 AP 模式和独立 Linux 网关。只有一台 AP 时，也能用双 SSID 配合 VLAN 验证分组带宽，但无法代表两台独立 AP 之间的切换。

## 接法 A · 两台路由器独立控制

```mermaid
flowchart LR
  U1["手机 A"] ---|"QA-A"| R1["路由器 A · DHCP / NAT / tc"]
  U2["手机 B"] ---|"QA-B"| R2["路由器 B · DHCP / NAT / tc"]
  R1 ---|"WAN A"| S["普通交换机或现有测试上联"]
  R2 ---|"WAN B"| S
  S --- Q["Linux · QA 门户与 SFU"]
  C["Windows · QA 管理台"] -. 管理 .-> Q
```

- 两台路由器的 LAN 网段示例为 `10.61.10.0/24` 和 `10.61.20.0/24`。实施前检查地址冲突。各自的 DHCP 只服务自己的 LAN。两根上联网线接在 **WAN** 口。
- 终端上行经过路由器发往 QA 的出口，终端下行经过路由器发向测试 LAN 的出口。分别检查报文计数。硬件加速、流量卸载、已有 QoS 规则和无线桥接方式都可能让规则没有命中。
- 交换机只负责连通。由每台路由器分别执行链路条件，或先由 QA 中继控制单个会话。固定固件只有限速功能时，不能假设它还支持可编程丢包、延迟或重排。
- 路由器管理面仅接受受信任的管理路径。测试 Wi-Fi 不可访问路由器管理接口、其他内部网段或办公设备。将测试出口的允许目标限制到必要的 QA 服务。两个上联共用同一交换机、网关或运营商时仍有共同故障点。

## 接法 B · 两台 AP 和一台专用网关

```mermaid
flowchart LR
  A["手机 A"] ---|"QA-A"| AP1["AP A · 桥接"]
  B["手机 B"] ---|"QA-B"| AP2["AP B · 桥接"]
  AP1 ---|"P1 · VLAN 110"| S["802.1Q 交换机"]
  AP2 ---|"P2 · VLAN 120"| S
  S ---|"P3 · Tagged 110 / 120"| G["专用 Linux 网关 · DHCP / NAT / tc"]
  G ---|"独立上联 · 受限访问"| Q["QA 服务 / SFU"]
  M["管理工作站"] -. 管理 .-> Q
  M -. 独立管理路径 .-> G
```

| 位置 | 数据口配置示例 | 检查 |
| --- | --- | --- |
| P1 到 AP A | Access，VLAN 110，PVID 110 | 手机 A 只获得 A 网段地址 |
| P2 到 AP B | Access，VLAN 120，PVID 120 | 手机 B 只获得 B 网段地址 |
| P3 到网关测试口 | Trunk，Tagged 110 和 120 | 两组流量能在网关分别计数 |
| P4、P5 | 默认不用，按需分配给测试机或镜像采集口 | 镜像能力按型号核对，采集口不转发数据 |
| 网关上联口 | 独立接入原 QA 网络，受限源 NAT | QA 能看到已授权的测试出口，管理流量不经过弱网队列 |

两台路由器均置于 AP/桥接模式，关闭其路由、NAT 和 DHCP 功能。网关每个测试 VLAN 有独立的网关地址和 DHCP 作用域。若有 **两个测试网口加一个上联口**，两台 AP 也可以直接接网关，此时按物理接口区分 A/B，省去网管交换机。管理访问走独立管理网络或受保护的上联，管理接口不允许加入实验。

按终端地址区分上行时，在网关源 NAT 前归类并保留分类结果，或在测试入口使用 IFB。下行可在返回终端的对应出口分类。若要模拟共用带宽，安排一个两路实际共同经过的父队列，再分配子队列。分别给 A、B 设置 5 Mbps 不能证明它们共用 5 Mbps。静态 VLAN 只需配置一次，日常改变延迟和丢包不需要改交换机。

## 漫游与改路要分别验证

- **保留 IP 的漫游**。两台 AP 接同一测试 VLAN，使用一致的 SSID、认证和密钥，选择合适的不同信道。只开一个 DHCP 服务。由测试员移动手机，记录 BSSID 的变化、IP 和媒体间隔。802.11k/v/r 需检查 AP 与终端支持，终端实际选路受设备策略影响。[Apple 的漫游说明](https://support.apple.com/guide/deployment/wi-fi-roaming-support-dep98f116c0f/web)和 [OpenWrt usteer](https://github.com/openwrt/usteer)可作参考。
- **漫游时保留两段独立的有线控制点**。同一交换机 VLAN 汇聚后，单看网关的 VLAN 号无法区分 AP。需要 AP 关联事件或交换机转发表。若必须按 AP 独立损伤回程，可给每台 AP 一个独立上联，在专用网关将这两个上联桥接至同一二层域，分别在桥端口计量，仍只设一个 DHCP 服务。避免同时在交换机上将这两路互通形成环路。
- **换出口**。两个 SSID 对应不同子网时，记录地址、候选对和 NAT 映射变化。有些系统在 Wi-Fi 失去连通后会转用蜂窝网络。将蜂窝开关作为测试变量记录。没有实际路径证据时，结果标成“未确认”。
- **射频质量**。`tc/netem` 能改变包经过队列的方式，不能指定 RSSI、空口重试次数或强制手机在某一毫秒漫游。先做同一位置、同一频段的有线损伤对照，再做真实移动。需要重复控制信号强度时，应单独评估屏蔽环境和可编程衰减器。
- **双路保护**。双 SFU 并不保证两个独立的无线出口。一台手机若只有一个活动的 Wi-Fi 接口，两条媒体流通常共用它。区分 SFU 节点故障、AP 故障和终端断网，分别记录两路实际路径。

## GitHub 项目核对

优先复用网关能力和标准指标采集。由现有 QA 管理会话、时间线、重测和报告。下列项目各自解决部分需求，本轮没有找到可直接串起物理拓扑、LiveKit 会话和客户故障重测的完整平台。

| 项目与核对位置 | 适用范围 | 集成判断 |
| --- | --- | --- |
| [BrightSign OpenWrt 测试网](https://github.com/brightsign/openwrt-test-network-app/blob/1720711ffb94f9e4318df95ad27b3c5f8adcddf6/README.md) · [路由器 API](https://github.com/brightsign/openwrt-test-network-app/blob/1720711ffb94f9e4318df95ad27b3c5f8adcddf6/netlab-api/README.md) | 专用 OpenWrt 路由器，通过 REST 分方向设置延迟、抖动、丢包、带宽 | 最接近接法 A。测试口下游共享条件。默认接口没有认证，只参考其模型，不能直接暴露在测试网。API 子包在 [package.json](https://github.com/brightsign/openwrt-test-network-app/blob/1720711ffb94f9e4318df95ad27b3c5f8adcddf6/netlab-api/package.json) 标注 MIT，仓库根目录未见独立许可文件 |
| [NetTestLab](https://github.com/Eitol/NetTestLab) · [Go 控制器](https://github.com/Eitol/NetTestLab/blob/49063c39676dc235293cb18e2b0ee6368d1752f0/internal/network/controller.go) | OpenWrt、Go、Connect RPC、网络预设和指标，MIT | 可参考设备端协议。控制器以接口的出口队列为主，能替换根队列，不能预设支持每台设备的双向精确控制或安全恢复已有 QoS |
| [WAN Emulator](https://github.com/ausdac/wan-emulator/blob/f3a0dbfecefcd2ab59d03fbe15e695b38c7477c4/README.md) · [Techkarma NetEm](https://github.com/techkarma-no/techkarma-netem) | 固定网口对的透明网桥。前者提供按方向和流分类的接口，后者可管理两组 WAN 网桥 | 适合把专用盒子串在路由器上联与交换机之间。每个独立透明桥通常占两个数据口，不等同于双 VLAN 的三层网关。前者 README 标注 MIT，后者提供 MIT 许可证 |
| [OpenWISP Controller](https://github.com/openwisp/openwisp-controller) · [Monitoring](https://github.com/openwisp/openwisp-monitoring) · [OpenWrt 代理](https://openwisp.io/docs/stable/openwrt-monitoring-agent/index.html) | 集中下发 OpenWrt 配置、设备及 Wi-Fi 终端统计 | 多 AP 宜用外部控制器，首批两台可以手动配置。设备配置分发与毫秒级弱网调度分开。[拓扑插件](https://github.com/openwisp/openwisp-network-topology)需要支持的数据源，不会自动读出任意廉价交换机接线 |
| [OpenWrt Prometheus 终端采集](https://github.com/openwrt/packages/blob/c06882b5a13378bdcc62a09090716f60526c0c90/utils/prometheus-node-exporter-lua/files/usr/lib/lua/prometheus-collectors/wifi_stations.lua) · [snmp_exporter](https://github.com/prometheus/snmp_exporter) | 采集终端信号、速率和收发计数，配合支持 SNMP 的交换机读取端口统计 | 优先接入现有 Prometheus 和 Grafana。无线重试、失败和漫游事件可能还需要驱动、`iw` 或 hostapd 事件 |
| [Netdisco](https://github.com/netdisco/netdisco) | 管理支持的交换机端口、VLAN、设备位置和 PoE | 若要通过网页更换设备所属网络，先按准确型号核对读写能力。只提供网页或云控制的交换机先按静态配线使用 |
| [OPNsense](https://github.com/opnsense/core) · [队列模型](https://docs.opnsense.org/manual/shaping.html) · [API](https://docs.opnsense.org/development/api/core/trafficshaper.html) | 独立网关、VLAN、限速、时延、丢包、队列和分类规则 | 想用现成网关界面可选。Dummynet 和 NetEm 的参数、时间精度与规则生效方式要分开校准 |
| [CORE](https://github.com/coreemu/core) · [物理接口](https://github.com/coreemu/core/blob/master/docs/gui.md) · [gRPC](https://github.com/coreemu/core/blob/master/docs/grpc.md) | 将真实以太网接口接入仿真路由器与交换机 | 适合后续混合物理与虚拟多跳拓扑。现有两个出口可先用 Linux 原生能力 |

[Facebook ATC](https://github.com/facebookarchive/augmented-traffic-control) 曾用于移动端网络测试，2018 年已归档。新设计优先考虑可维护的 Linux 组件。实现依据包括 [Linux Bridge](https://www.kernel.org/doc/html/latest/networking/bridge.html)、[NetEm](https://man7.org/linux/man-pages/man8/tc-netem.8.html)、[IFB 转向](https://man7.org/linux/man-pages/man8/tc-mirred.8.html)和 [802.1Q 端口模型](https://docs.opnsense.org/manual/how-tos/vlan_and_lagg.html)。

## 采购前先核对

1. **两台路由器**。确认具体硬件版号、频段、有线回程、AP 模式、事件与终端指标。如果要在设备上执行条件，先查 [OpenWrt 设备表](https://toh.openwrt.org/)，再核对对应固件的 `tc`、`kmod-netem`、按需的 IFB/HTB 和 CPU 吞吐。只看机型名称和无线标称速率无法判断。
2. **交换机**。接法 A 可用普通千兆交换机。接法 B 单线汇聚要支持 802.1Q、Tagged/Untagged 和 PVID。“一键 VLAN 隔离”不够。[TL-SG2005 厂商页面](https://www.tp-link.com.cn/product_925.html)可用来对照五口、802.1Q 和端口统计等功能。购买前另行确认型号、版本、镜像、可用的本地 API、SNMP 及 LLDP，不能把有网页管理等同于支持程序控制。
3. **专用网关**。接法 B 优先两口加网管交换机，或三口直接接两台 AP。可用闲置小主机。不要拿现有 SFU 的唯一办公网卡做串联网桥。物理 Wi-Fi 的并发容量取决于空口、终端、网关队列和上联，先测两机，再逐档增加负载。后台虚拟参会者不能替代数百台设备的无线争用。

## 对接现有实验室的边界

当前 [场景](../internal/scenario/scenario.go)只描述逻辑路径，真实网卡、交换机命令和凭据不属于可导入的场景。现有 [内核执行器](../cmd/qa-kernel/topology_linux.go)使用临时私有网络，[队列编译器](../internal/kernel/shape.go)按临时接口和端口构造规则。直接把接口名称改成宿主机网卡会破坏隔离假设。

[物理网络](physical.zh-CN.md)已作为独立页面接入实验室。以下为完整设计目标。当前每轮控制一个已登记的网关测试口，可选一个终端，操作范围限直连媒体。`joinId` 手工关联。自动绑定身份、硬件端口或出口切换、跨 VLAN 共用父队列和主动漫游控制仍待实现。

1. **只读资产与路径**。管理员登记设备、端口、VLAN、SSID、网关和允许的控制范围。图中区分人工接线、采集证实的路径和失联数据。点击终端显示关联 AP、最近采样、QA 席位与 `joinId`。NAT 后多个终端可共用一个地址，用临时配对码和网关侧租约或关联记录绑定，不按出口 IP 猜人。
2. **独立执行端**。专用网关本地执行已批准的逻辑链路和时间线。复用 [上下行配置](../internal/scenario/scenario.go)、[拟合结果](../internal/replay/derive.go)与 [QA 记录结构](../internal/qa/trials.go)。就近计时，保留计划、下发、确认与真实命中时间。能力不匹配时拒绝运行。默认只选 QA 媒体，信令和上报作为显式附加范围。
3. **物理拓扑调整**。选择预先登记的端口、VLAN 或出口映射，预览影响的 AP 和在线终端。先支持两组独立出口与共享出口的切换。只有已验证管理接口和本地恢复能力的设备才开放写操作。交换机无可用接口时展示接线步骤和人工确认。端口变更、Wi-Fi 重新关联和 IP 续租分别记录时间。
4. **恢复与复测**。管理通道独立鉴权和保护。每次操作有范围、租约、互斥、设备侧到期回退、恢复按钮和审计。丢失控制连接也要自动恢复，恢复后核对旧配置和数据面。将物理拓扑版本、固件、实际执行和测量结果与会议绑定。未知设备、共享管理口、路径未验证或基线无法恢复时只读。

### 对现有局域网的影响

[QA 入口](../internal/qa/http.go)校验源网段、Host 和 TLS，[服务配置](../internal/qa/server.go)还限制管理工作站。当前 [部署](qa-network.zh-CN.md)只允许测试来源 `192.168.3.0/24`。保留管理工作站和服务地址。新建测试子网时，可由专用测试出口对 QA 目的地址做源 NAT，使用获准且不冲突的独立地址。不要借用管理工作站地址，也不要扩大管理权限。若改为纯路由，需要另行设计回程路由及批准的测试网段。

第一轮用 QA **常规直连**，门户和信令为 `192.168.3.147:9443/TCP`，媒体为 `17882/UDP` 或回退的 `17881/TCP`，详见[部署脚本](../deploy/install-qa.sh)。QA 中继和设备专网另有端口。不要将这些端口套用在双 SFU 测试页上。检查实际 ICE 候选对、网关队列和回程计数，记录是否经 TURN、IPv6、VPN 或蜂窝绕行。QA 中继与物理网关同时施加弱网会叠加，基线只启用一个控制点。

### 排查一场通话

| 层次 | 建议采集 | 能回答的问题 |
| --- | --- | --- |
| Wi-Fi | AP 别名、关联/离开时间、BSSID 切换、RSSI、链路速率、驱动支持时的 TX retries 和 TX failed | 是否换了 AP，空口是否出现重试。AP 侧 TX 主要对应发向手机的方向 |
| 交换机 | 端口、VLAN、链路状态、速率、丢弃与错误计数增量 | 是否断链、换端口或拥塞。无遥测时明确显示未知 |
| 网关 | 两个方向的包量、队列积压、主动丢弃、溢出、映射变化与测量探针 | 故障是否命中目标，谁在共享瓶颈 |
| LiveKit | `joinId`、Room/Participant SID、候选对、NACK、RTX、RTT、丢包、帧间隔、重连和补传 | 无线或出口故障何时影响媒体，多久恢复，是否触发重连 |

[无线驱动统计字段](https://www.kernel.org/doc/html/latest/driver-api/80211/cfg80211.html)受驱动能力约束。802.11 链路重试、网关丢包、TCP 重传和 WebRTC RTX 分层展示，不能相加。以设备事件时间和时钟偏差对齐，保留断网期间的本地事件。网关可按秒留存实验窗口，关联或切换事件单独记录，单靠 5 秒轮询容易漏掉短中断。Prometheus 用设备别名和逻辑链路作为有限标签，用户关联保留在有访问控制的短期报告，避免原始 MAC、姓名、邀请和令牌进入指标。

## 第一轮实机验收建议

| 轮次 | 操作 | 通过条件 |
| --- | --- | --- |
| 1 · 基线 | A、B 两台手机进入同一 QA 房间，使用合成音视频，保留第三个有线终端作对照更好 | 双向收流，能区分 A/B 网关命中计数，记录初始关联、候选对与出口 |
| 2 · 单向损伤 | 仅 A 下行增加 65 ms 延迟、12 ms 抖动、3% 随机丢包，持续 20 秒后自动恢复 | 独立下行探针和队列计数证实 A 的条件，B 的控制点未命中。不要把接收端报告的丢包比例硬性要求为 3% |
| 3 · 共享出口 | 两组总需求超过预设公共带宽，对比共用父队列和各自独立队列 | 观察父队列总速率和积压、双方订阅质量和实际码率 |
| 4 · 漫游与换网 | 同网段移动一次，再切到不同网段的 SSID。记录蜂窝回退设置 | 分别核对 BSSID、IP、选路、媒体最大间隔和恢复时间。没有切换证据的样本单独标记 |
| 5 · 恢复 | 先验证关闭浏览器后计划按时结束。另在隔离环境中停止控制器，验证网关不再收到租约 | 网关本地恢复，管理路径始终可用，基线计数与会话恢复，离线事件补传 |

客户数据只支持拟合一组可重测的网络条件。若缺少当时 BSSID、空口计数、竞争流量和路径记录，应分别验证无线漫游、换出口和队列拥塞等假设。保留相同的计划、拓扑版本、设备设置和基线，比较多轮恢复时间与媒体间隔分布。
