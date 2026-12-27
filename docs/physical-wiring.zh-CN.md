# 双网口专用测试网关接线

[网关接入与使用](physical.zh-CN.md) · [离线接线图](physical-wiring.html?lang=zh-CN) · [选型和其他接法](physical-network.zh-CN.md) · [配置样例目录](../deploy/physical/example/) · [可选设备监控](physical-metrics.zh-CN.md)

本例对应「网管交换机」接法，仅用于可离线恢复、能从本地控制台登录的**独立 Linux 测试网关**。模板不会自动安装。网关只面向 QA 常规直连，默认拒绝公网、SSH 和其他远程管理。不要应用到现有 SFU 服务器、管理工作站、办公路由器或需要远程管理的机器。网关程序的自动恢复仅处理实验队列，不负责恢复物理接线、DHCP、VLAN 和防火墙。

## 插线和地址

| 位置 | 接线与示例配置 |
| --- | --- |
| 网关上联 `enp1s0` | 接现有获准的 QA 网络。示例 `192.168.3.240/24` 必须先预约且排除 DHCP 冲突。只需访问同网段的 QA 服务，不配默认路由 |
| 网关测试口 `enp2s0` | 直连交换机 P3。Trunk 只允许 Tagged VLAN 110、120，可选 150。父接口无地址，拒绝未标记流量 |
| 交换机 P1 → AP A | 连接 AP 的桥接口。测试流量 Untagged，PVID 110，SSID `QA-A`。对应 `a` → `qa110` → `10.61.10.1/24` |
| 交换机 P2 → AP B | 测试流量 Untagged，PVID 120，SSID `QA-B`。对应 `b` → `qa120` → `10.61.20.1/24` |
| 可选管理 VLAN 150 | `qa150` 为 `192.168.50.1/24`。交换机管理地址 `192.168.50.2`。AP A/B 管理地址分别为 `192.168.50.11` 和 `192.168.50.12`。使用静态 IP，无 DHCP |

AP 使用桥接模式，停用路由、NAT、DHCP、IPv6 路由通告和无线中继。若需防止同一 AP 下终端互访，另在 AP 启用终端隔离，网关管不到同一无线网络内直接交换的包。

管理 VLAN 需要交换机和 AP 都能隔离管理接口。支持时，P1、P2 额外允许 **Tagged 150**，AP 只将此标签交给管理接口，测试用户不得接触管理 VLAN。测试口禁止注入未授权 VLAN。AP 不支持管理标签时，另用独立管理布线，或保持只测媒体。无管理 VLAN 时移除两份 qa150 模板、Trunk 中的 `VLAN=qa150`、防火墙内的 qa150 规则和相关采集配置。P1/P2 只保留各自的 Access VLAN。

## 本地实施顺序

1. **留好回退路径**。先断开测试终端并保持 IPv4/IPv6 转发关闭。保留当前设备的本地控制台、离线配置备份和原始接线记录。检查网口实际名称、MAC 和交换机端口，确认三个网段没有冲突，所有依赖离线可用。模板只适合没有其他路由、防火墙、队列或容器网络管理者的专用设备。
2. **配置静态链路**。[networkd 目录](../deploy/physical/example/networkd/)给出 [systemd-networkd](https://man7.org/linux/man-pages/man5/systemd.network.5.html) 的 .network 与 [.netdev](https://man7.org/linux/man-pages/man5/systemd.netdev.5.html) 示例。按实际网卡统一修改名称。核对匹配到的第一个 .network 文件，避免 NetworkManager、Netplan 生成规则或其他服务同时管理同一接口。仅 `qa110` 和 `qa120` 登记在网关的 `network.ports`，上联、Trunk、管理口不登记。停用会让测试流量绕过软件队列的硬件转发或流量卸载。
3. **检查隔离规则**。在专用网关的隔离环境验证 [qa.nft](../deploy/physical/example/qa.nft)。它只声明 `inet lk_qa` 和 `ip lk_qa_nat` 两张表，不清空其他规则。首次启用前须确认表名空闲和不存在其他规则管理者。装入后检查三个过滤链的默认策略均为丢弃，确认管理与媒体方向符合下表。该模板会阻止 SSH，必须从本地控制台操作。
4. **确认时钟和授权**。控制器与网关在 mTLS 前都要校准系统时间。示例 [timesyncd.conf](../deploy/physical/example/timesyncd.conf) 使用获准的同网段 NTP 服务，`192.168.3.1` 只是占位地址。若没有该服务，应使用可信的本地时间来源并省略模板和两条 NTP 规则。不要关闭 TLS 校验。控制器需显式启用配对并仅允许预约的网关地址访问 19447。网关不是管理工作站。
5. **最后开放转发**。确认规则生效后，按 [forwarding.conf](../deploy/physical/example/forwarding.conf) 只允许三个指定接口的 IPv4 转发。全局和默认转发保持关闭。该文件是用于核对数值的模板，不要直接设为开机自动加载。若另做开机编排，必须先保证防火墙已成功装入，失败时保持不转发、不发地址。核对后再用独立的 [dnsmasq DHCPv4 配置](../deploy/physical/example/dnsmasq.conf) 为测试接口提供各自的 `.20–.199` 地址池。AP、上联、管理网和 Trunk 父接口不提供 DHCP，本例不提供 DNS。
6. **先只读**。在 `gateway.json` 保持 `enabled=false`，检查配对文件和真实测试口。实际设备上核对 `lab-gateway validate` 与 `check` 的结果。确认监控页面能区分两个端口，再逐个接入手机。只在专用路径、无损基线及本地恢复均验证后启用受控实验。

## 允许流量和验收

| 来源 | 目的和用途 |
| --- | --- |
| 两个测试子网 | 只允许 `192.168.3.147` 的 TCP 9443（HTTPS/WSS）、TCP 17881 或 UDP 17882（直连媒体）。按来源接口校验网段，出网关做 MASQUERADE，返回只接收对应已建立的流 |
| 网关本身 | 只向控制器 `192.168.3.147:19447/TCP` 建立 mTLS 控制连接，不开放远程控制监听。其他允许项包括回环和测试口 DHCP 应答 |
| 可选的网关自发访问 | 指定时间源 UDP 123、两个 AP 的 TCP 9100、本地 SNMP 导出服务访问交换机 UDP 161。无对应服务时同时删除请求和回复规则 |

QA 侧看到的是网关的上联地址，按该地址限制访问。不要扩大管理工作站授权。终端经过同一 NAT 时，按 `joinId`、测试口和终端地址核对流量。可用 [QA 测试入口](https://192.168.3.147:9443/)，需已核验的站点证书和独立测试邀请。

先确认两台手机分别获得正确地址和网关，在无公网提示时保持测试 Wi-Fi 连接。基线时排除蜂窝回退或其他 VPN 绕行。选择常规直连，核对 ICE 路径、网关两个方向和服务端的实际媒体计数。此例不允许 TURN 中继、WireGuard、双 SFU 或其他业务流量。确认不能跨测试网段、访问网管接口或打开 19447，确认办公网没有收到测试 DHCP。最后只对 A 的单向媒体施加短期条件，确认 B 未被同一规则命中，租约到期后基线恢复。

## 回退

先停止实验并核对队列恢复，再停止网关服务与测试 DHCP，断开测试端。优先关闭三个接口的转发，确认不再转发后再撤下本例独占的两张表。按备份恢复网卡管理、校时、VLAN、AP 配置和原有接线。不要清空整个规则集或修改其他机器。若恢复有疑问，保持物理隔离并从本地控制台排查。

参考 [dnsmasq 手册](https://thekelleys.org.uk/dnsmasq/docs/dnsmasq-man.html)、[Linux IP sysctl](https://www.kernel.org/doc/html/latest/networking/ip-sysctl.html) 和 [nftables 手册](https://netfilter.org/projects/nftables/manpage.html)。
