# 设备管理、拓扑与网关策略

[打开设备与拓扑](http://192.168.3.147:8790/lab/devices.html?lang=zh-CN) · [QA 管理入口](https://192.168.3.147:9443/lab/devices.html?lang=zh-CN) · [物理网关接入](physical.zh-CN.md) · [无线与交换机采集](physical-metrics.zh-CN.md)

## 先用一部手机走完整条路径

从网络实验室进入「设备与拓扑」。独立版地址为 [localhost](http://127.0.0.1:18791/devices.html?lang=zh-CN)。未配对时可以在控制器上设计、保存、核对接线和演练，无需将设备连接到办公网。

1. 选择「接线模板」。准备三网口 Linux 主机和两台桥接 AP 时选「Linux 网桥接两台 AP」。模板替换当前草稿，支持撤销。模板的控制点默认只监控。
2. 添加「测试终端」，例如 `phone-a`。填写测试手机的名字和测试网内 IPv4。示例 `10.61.10.20` 只供离线演练。真实测试时核对当前租约或使用保留地址。不要录入凭据。
3. 选中手机，点击「连接设备」，上游设备选 AP A。无线关联可留空两侧端口。选中 AP A 到交换机的连线，核对上游口 `P1`、网关测试口 `a` 和 VLAN `110`。将控制范围设为「已登记终端」，时长上限设为 60 秒。保持 B 只监控。
4. 保存设计。选中手机，按「流量控制」。页面按版本、测试口、设备 ID 选择实际 IP。预览「突发丢包与恢复」的下行，在 4 秒处核对 65 ms 延迟、12 ms 抖动、3% 丢包。先演练，查看运行历史。
5. 实机接入后，在「预览与下发」里核对上次回读、拟下发内容、网关测试口、子网和实际接线。确认并下发。只有网关回读与当前策略一致时才能运行真实测试。策略下发本身不会施加丢包。
6. 用两部手机加入同一 QA 通话。A 执行测试，B 作对照。填入本次 `joinId`，在流量报告里对照队列丢弃、Observer 的 RTP 间隔、NACK、RTX 和重连时间。若流量没有经过指定网关或经过 TURN，请先检查实际 ICE 路径。

![测试终端连接 AP A，经交换机和受控网关到达 QA SFU](images/devices.png)

## 设备和接线

| 功能 | 行为 |
| --- | --- |
| 设备清单 | 上限 512 台。按名称、型号、IP、SSID、备注、类型或 ID 筛选。编辑保留稳定 ID，删除时列出将移除的连线数量。资产管理 IP 只用于登记，不触发扫描或登录。 |
| 拓扑图 | 点击节点查看到 SFU 的完整路径。拖动布局，点击线条改接或断开。支持缩放、自动布局、30 步撤销和重做。底部接线类型只标注用途，改变实际路径需编辑连线或使用模板。 |
| 接线约束 | 从终端指向上游。一个节点最多一个上游，禁止环路、重复 IP、重复物理端口和同一路径上多个控制点。一个控制器支持一个网关、最多 8 个测试口。可保存尚未接线的设备。 |
| 控制点 | 标在接入交换机或网关的连线上。端口 ID 对应网关本地 `network.ports[].id`。VLAN 0 表示未打标签的网关测试接口。控制点须有一条经过网关到 QA SFU 的路径。 |
| 版本与并发 | 保存时比较当前版本。其他页面先保存后，本页可导出草稿再刷新。控制器保留当前设计和前 20 个版本。恢复会创建新版本，下发仍需另行审核。导入导出使用 `lk-network-v1`，文件包含设备地址和备注。 |
| 观测 | 网关上报测试口状态和计数。有额外只读采集源时才展示 AP 站点数、交换机采样。未验证表示缺少直接证据。网关流量是整个口的计数，不代表选中手机的流量。 |

本地控制器是设备清单的持久存储。浏览器未保存的草稿只在当前标签页内。版本切换时不会自动修改网关。连线、名称、布局、备注等任何保存操作都会推进设计版本，真实测试前需重新核对并下发。

## 选择网络

| 模板 | 接线和控制范围 |
| --- | --- |
| Linux 网桥接两台 AP | 一台三网口 Linux 小主机，独立上联加两个隔离接入口。网关同时充当软件交换机，可临时切换接入口 VLAN。两台 AP 关闭 NAT 和 DHCP。 |
| 网管交换机接两台 AP | 双网口 Linux 网关，外接支持 802.1Q 的交换机。按[接线手册](physical-wiring.zh-CN.md)预置 Trunk 和 Access。平台控制测试流量，交换机 SNMP 采集只读。 |
| 两个独立网口直连 AP | 每个测试口分配独立子网。网关的测试口直接填写实际网卡，VLAN 填 0。相应调整 DHCP、转发与防火墙接口名。 |
| 两台 NAT 路由器 | WAN 分别接不同测试口。网关只能按 WAN 地址或链路控制。私有 LAN 内的手机地址通常已被 NAT 隐藏，逐台控制请用 AP/桥接模式。 |
| 同一 Wi-Fi 网络 | 两台 AP 共用 SSID、同一 VLAN 和一个 DHCP 服务，只有一个控制点。由终端决定实际漫游，需另行核验 BSSID。 |
| 空白设计 | 自行登记设备和连线。没有控制点的空策略下发后禁止所有受管媒体测试。 |

普通非网管交换机不能单独提供可配置的 VLAN 接入口。若希望低成本获得可编程端口，优先考虑三网口网关。管理链路不得经过待切换端口。所有示例均用于独立测试网络。

## 下发与执行边界

先按[网关配对步骤](physical.zh-CN.md)安装新版本控制器和网关。控制器未指定配对目录时不开 19447。网关主动通过双向 TLS 连接，网页管理权由已有的受信工作站或 QA 管理登录控制。普通测试人员只需 QA 邀请。

- 首次导入旧拓扑只在内存生成清单，旧链路保留整条链路范围。首次保存设备设计后，旧的快速编辑接口关闭。要在新设计下执行真实控制，需新版网关、受管模式及一致的策略。
- 在专用网关 `/etc/lk-gateway/gateway.json` 顶层添加 `"managed": true`，先保留 `"enabled": false`。配对工具默认关闭两项能力。先执行 `lab-gateway validate` 和 `lab-gateway check`。确认独立管理、接线、上行和隔离后才在本地设 `"enabled": true`，并重启 `lk-lab-gateway`。
- 页面只能下发网关端口别名、期望子网/VLAN、交换机标识与端口、允许的终端 IP 和时长上限。接口、上联、媒体服务器、媒体端口、本地桥、采集凭据、证书仍由专用网关本地配置。网页不下发命令、DHCP、路由、SSID 或第三方交换机固件设置。
- `monitor` 只监控，`clients` 只允许同一控制点下登记的单个 IPv4，`all` 允许该口任一单个地址或全部匹配流量。只控制配置的 QA SFU 直连 IPv4 UDP/TCP 媒体。一个实验 3–300 秒，只能占用一个测试口，不能和下发或其他实验并发。信令、管理、VPN、TURN 和一般互联网流量不参与媒体整形。
- 控制器按网关会话、当前已应用策略和拟下发策略生成预览指纹。网关再次核对测试接口和子网，将策略原子写入 `/var/lib/lk-gateway/policy.json`。下发重试复用同一 ID。下发记录保留最近 50 项。约 12 秒未收到确认或控制器重启会标记结果未知，需查看当前回读。旧会话的命令不会发给新会话。
- 「停止」会撤回本次实验的租约。关闭网页不会停止任务。网关每秒轮询，约 6 秒收不到续租会开始清理。停止实验只清理临时整形或切换。要撤销持久策略，恢复旧版本并重新确认下发，或把全部控制点改为只监控后下发。紧急停用可在网关本地设 `enabled=false` 并重启服务。

## 可选的 Linux 网桥接入口

只用于独立 Linux 网关，且能通过本地控制台回退。上联保持在网桥之外。以下为 systemd-networkd 的一种示例，要求支持 `Isolated=` 的版本和内核。参考 [systemd.network](https://www.freedesktop.org/software/systemd/man/latest/systemd.network.html)、[systemd.netdev](https://www.freedesktop.org/software/systemd/man/latest/systemd.netdev.html)、[Linux 网桥](https://docs.kernel.org/networking/bridge.html)和 [bridge 命令](https://man7.org/linux/man-pages/man8/bridge.8.html)。

```text
AP A ─ P1 / enp2s0 ─ VLAN 110 ┐
                               ├─ bridge0 ─ qa110 / qa120 ─ Linux 路由与整形 ─ enp1s0 ─ QA
AP B ─ P2 / enp3s0 ─ VLAN 120 ┘
```

1. 从 [networkd 示例](../deploy/physical/example/networkd/)仅选上联 `10-uplink.network`、两个 `10-qa110.netdev` 和 `10-qa120.netdev`、对应的两个 `20-qa*.network`。再加入 [bridge 目录](../deploy/physical/bridge/)的四个 networkd 文件。不要同时启用 `10-trunk.network`，不要把 `bridge.json` 放进 networkd。先修改所有接口名和保留的上联 IP。独立 DHCP、路由和 nftables 继续参考[接线手册](physical-wiring.zh-CN.md)。
2. 网桥启用 VLAN 过滤，默认 PVID 为空，本机加入 110、120。两个接入口都启用 `Isolated=yes`，每口仅有一个无标签 PVID，不设三层地址。网关校验所有成员口隔离，防止切至同一 VLAN 时跨接入口直接互通。同一 AP 内终端间的隔离需要在 AP 自身设置。
3. 将 [bridge.json 示例对象](../deploy/physical/bridge/bridge.json)放入现有 `gateway.json` 的 `network.bridge` 字段。保留其他本地设置。`device` 匹配拓扑中的交换机 ID，`label` 匹配上游端口标签，`home` 和 `allow` 均用测试口 ID。只希望 P1 可切换时删除 P2 的授权项。所有网桥成员仍需隔离。
4. 对照 `ip -d link show master bridge0` 和 `bridge vlan show`，确认接线后运行网关 `check`。先启动监控，确认两个子网分别获得地址。网桥配置由本地管理员维护，部署前检查其他网络管理服务是否会自动重置端口。
5. 临时切换会影响整个接入口，包括非媒体流量。源和目标均须允许整条链路，且在同一交换机上有不同的 VLAN 和已登记的端口。选择 AP 或交换机，点击「临时切换 VLAN」，核对受影响终端，先演练，再确认真实执行。
6. 网关先写 `access-v1.json` 再更换 PVID。每秒检查接口身份、端口状态和隔离。到时、停止、失联后清理。进程异常退出后由 `ExecStopPost` 调用 `cleanup`。若接口被替换或出现其他 VLAN 配置，保留日志并等待本地检查，见[恢复步骤](physical.zh-CN.md#执行恢复和报告)。

切换 PVID 不会强制手机续租。旧地址在新 VLAN 中可能无法使用，恢复原 VLAN 后也可能需要重新关联或续租。该操作适合换网和中断恢复测试，不保证无感漫游。

## 接口和验证

管理 API 路径从 `/api/physical/` 开始，经代理时加 `/lab`。POST 使用同源 JSON 和 `X-Lab: 1`。只在已授权管理入口调用。网络设计 JSON 为 `{revision,mode,network:{devices,connections}}`，设备导出文件额外保存 `format`，不携带旧控制器版本号。

| 请求 | 用途 |
| --- | --- |
| `GET devices?q=phone&kind=client`、`GET devices/{id}` | 筛选、详情和相邻连线 |
| `POST devices`、`POST devices/{id}` | 新增或替换设备，传 `revision` 和 `device` |
| `POST devices/{id}/delete` | 删除，传 `revision`。有关联时须明确传 `detach:true` |
| `GET network`、`POST network/check`、`POST network` | 读取工作区、校验草稿、按当前版本保存 |
| `GET network/versions/{n}`、`POST network/restore` | 读取旧版本或用 `revision` 和 `version` 恢复 |
| `POST network/publish` | 使用最新工作区返回的 `fingerprint`、`revision`、`confirm:true` 申请下发，查看 `deployments` 和 `current` |
| `POST switch/preview`、`POST switch/run` | 按 `from`、`to`、`durationMs`、`revision` 预览。执行带回 `fingerprint`。真实执行还需 `live:true` 和 `confirm:true` |
| `POST preview`、`POST run`、`POST stop`、`GET runs/{id}` | 媒体场景预览和执行、按 ID 停止、读取报告 |

浏览器回归可运行 `node tests/devices.cjs` 和 `node tests/physical.cjs`。`LAB_DEVICE_BROWSER=1 go test -run TestManagedBrowser ./internal/api` 使用临时控制器和模拟回执。Linux 隔离测试见 [physical_linux.py](../tests/physical_linux.py)，加 `LK_PHYSNET_BRIDGE=1` 验证专用网桥模式。测试使用临时命名空间、虚拟网口和合成通话，未对实体设备写配置。
