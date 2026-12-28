# 物理网络与专用网关

[English](physical.md) · [接线对照图](physical-wiring.html?lang=zh-CN) · [选型](physical-network.zh-CN.md) · [实际布线和隔离](physical-wiring.zh-CN.md) · [设备监控](physical-metrics.zh-CN.md)

## 先选入口

不接硬件时，使用 [PVE 虚拟网络](pve.zh-CN.md) 的两个合成终端做实测。物理网络有单独的设备清单和策略，接入专用物理网关后才能控制真实手机。当前 PVE 已占用 TCP 19447，下文独立部署示例中的 19447 必须在共存时改为其他空闲端口，例如 19457，并同步调整物理网关的防火墙规则。

## 先在当前实验室试用

管理工作站打开[物理网络](http://192.168.3.147:8790/lab/physical.html?lang=zh-CN)。也可以在 [QA 管理台](https://192.168.3.147:9443/admin)登录后进入[同一页面](https://192.168.3.147:9443/lab/physical.html?lang=zh-CN)。本地独立版入口是 [127.0.0.1:18791](http://127.0.0.1:18791/physical.html?lang=zh-CN)。两个代理共用同一份拓扑和记录。

1. **[设备与拓扑](devices.zh-CN.md)**。从模板登记手机、AP、交换机与网关，连接设备，给控制点指定网关测试口、VLAN、目标范围和时长。保存只更新设计版本。旧版接线可继续快速编辑，首次在设备页保存后改用受管策略。
2. **预览计划**。选择 A、场景「突发丢包与恢复」、场景链路 `wifi` 和下行。核对 4 秒时的 65 ms 延迟、12 ms 抖动、3% 丢包，10 秒时进一步恶化，17 秒恢复。也可选保存的场景、手动配置，或从编辑器点击「物理网络预览」发送未保存的草稿。
3. **开始演练**。服务端运行时间线，可以停止、下载 JSON 和重新载入。演练不会发送流量或产生虚构的无线指标。未接入网关时，真实测试按钮禁用。
4. **复测客户问题**。在 Observer 按参会者与故障窗口导出 `lk-trace-v1`，在本页导入轨迹，或先在场景编辑器调整拟合参数。检查方向、基线、故障时长与未覆盖的动作。客户现场的媒体、每个丢包位置和无线环境无法由聚合统计还原。

## 建议采购和控制边界

```text
手机 A ─ QA-A ─ AP A ─ P1 / VLAN 110 ┐
                                      ├─ 交换机 P3 ─ trunk ─ 专用 Linux 网关 ─ QA 网络
手机 B ─ QA-B ─ AP B ─ P2 / VLAN 120 ┘                          │             ├─ :9443 门户与信令
                                                     主动连接 mTLS ──────────┼─ :19447 控制器
                                                                             └─ :17882 UDP / :17881 TCP 媒体
```

优先选两台能关闭 DHCP、NAT 并桥接的 AP，配一台支持 802.1Q、PVID 和 Tagged/Untagged 的小型网管交换机，以及一台至少两个独立有线网口的 Linux 小主机。若小主机有三个独立网口，可以直接接两台 AP，省去交换机。需要无线信号、重试和交换机错误计数时，分别确认 AP 的 OpenWrt 支持、无线驱动字段和交换机的只读 SNMP 支持。需要独立管理 VLAN 时也要确认 AP 能分离管理流量。

默认网关端口 `a` → `qa110` → `10.61.10.0/24`，`b` → `qa120` → `10.61.20.0/24`。两个 SSID 分属不同子网，切换时适合验证换网、IP 变化及 ICE 恢复。保留 IP 的二层漫游需要另行桥接同一网络并采集关联事件。页面中的接线类型用于登记。[专用 Linux 网桥](devices.zh-CN.md#可选的-linux-网桥接入口)可临时切换隔离端口的 VLAN。平台不改写外置交换机、踢无线终端、切换出口或复现射频干扰。跨端口共享瓶颈实验请先使用现有 QA 中继。

## 到货后再启用

### 1. 核对设备与安装包

控制器保留在原服务器。网关使用**独立** Linux 设备，准备本地控制台和回退方案。需要 systemd、`/usr/sbin/ip`、`/usr/sbin/tc` 和支持 VLAN、IFB、clsact、flower、mirred、NetEm 的内核。示例路由还需 nftables、dnsmasq 和 systemd-networkd。先在测试网关核验模块与接口。不要将示例套用到现有服务器、办公路由器或管理电脑。

源码根目录执行 `node scripts/package-gateway.mjs` 会生成 Linux amd64 和 arm64 两套包及校验文件，也可单独追加 `amd64` 或 `arm64`。按运行机器的架构选择。配对命令也可以在控制器上用 `go build -o bin/lab-gateway ./cmd/lab-gateway` 构建。网关包不含密钥。分别在两台机器的空目录解包，以 x86-64 为例。

```sh
sha256sum -c lab-gateway-linux-amd64.tgz.sha256
tar -xzf lab-gateway-linux-amd64.tgz
sha256sum -c SHA256SUMS
chmod 755 bin/lab-gateway
```

### 2. 在控制器生成一次配对

以下假设当前用户服务为 `lkn-lab`，网关包解在 `~/gateway-kit`。示例地址需替换为真实地址。只允许已预约的专用网关访问控制器 TCP 19447。TLS 只保护网关通道，管理页面继续依赖原有的工作站限制或 QA 管理员登录，不能直接暴露给测试网段。专用网关切勿使用管理员工作站的地址。

```sh
cd ~/lk-network-lab
umask 077
~/gateway-kit/bin/lab-gateway pair -out state/enrollment \
  -controller 192.168.3.147:19447 -sfu 192.168.3.147
install -d -m 700 ~/.config/systemd/user/lkn-lab.service.d
install -m 600 ~/gateway-kit/deploy/physical/controller.conf \
  ~/.config/systemd/user/lkn-lab.service.d/gateway.conf
systemctl --user daemon-reload
systemctl --user restart lkn-lab
```

仅在没有实验时重启。也可在原有 `lab serve` 参数中追加 `-gateway-dir state/enrollment/controller`。未提供配对目录时不开 19447。控制器和网关用双向 TLS 1.3，主机时钟需同步。每次配对使用新目录，仅生成一对身份，根私钥不落盘。仅把 `state/enrollment/gateway` 经受保护的离线介质交给专用网关，确认生效后妥善清理多余副本。两份证书有效期一年，到期前或 IP 改变时用新目录重新配对，停测后同步更换两端并重启。禁止把私钥、`gateway.json`、物理终端信息或真实报告提交到仓库。

### 3. 在专用网关先运行只读监控

按[接线与隔离手册](physical-wiring.zh-CN.md)在网关本机逐项确认配置。示例会禁止 SSH 和公网访问，必须先留好本地控制台。`192.168.3.240` 仅为建议预留的上联地址。先确认没有地址冲突。可选监控按[采集手册](physical-metrics.zh-CN.md)配置。以下命令在专用网关的解包目录执行，假设离线介质已挂载于 `/media/setup`。首次安装创建无登录权限的独立账户。

```sh
sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin lk-gateway
sudo install -m 755 bin/lab-gateway /usr/local/bin/lab-gateway
sudo install -d -o root -g lk-gateway -m 750 /etc/lk-gateway
sudo install -o root -g lk-gateway -m 640 /media/setup/gateway/ca.crt \
  /media/setup/gateway/device.crt /media/setup/gateway/device.key \
  /media/setup/gateway/gateway.json /etc/lk-gateway/
sudo install -m 644 deploy/physical/lk-lab-gateway.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo -u lk-gateway /usr/local/bin/lab-gateway validate
sudo -u lk-gateway /usr/local/bin/lab-gateway check
sudo systemctl enable --now lk-lab-gateway
sudo journalctl -u lk-lab-gateway -n 30
```

在启动前核对 `/etc/lk-gateway/gateway.json`。默认 `enabled=false`。设备设计页使用受管模式，需在顶层加入 `"managed": true`，仍先关闭真实执行。接口名、子网、QA SFU 地址、媒体端口与采集地址只可在网关本地配置。只登记测试口，排除上联、Trunk 父接口、默认路由和管理口。网关服务使用 `CAP_NET_ADMIN` 清理残留或执行已批准的计划。`validate` 仅读取配置和身份文件，`check` 额外检查接口、路由和已有策略。两者均不会施加弱网。实际双向认证以页面「网关在线」为准。

### 4. 第一场实机测试

1. 手机 A 和 B 各连接一台 AP，关闭蜂窝回退与 VPN。用独立邀请进入同一 [QA 房间](https://192.168.3.147:9443/)，选择常规直连。先验证相互收流、信任站点证书、ICE 目的地址和两口基线。跨 VLAN、管理面和办公网络应隔离。
2. 检查「网关流量」。约每秒采集端口计数，图表展示最近一分钟的**全部接口流量**。AP 和交换机可选约每 5 秒采集。离线时不补零。端口在线只证明本地接口状态，无法证明手机身份或媒体确实经过此口。
3. 基线和回退确认后，在专用网关上用 `sudoedit /etc/lk-gateway/gateway.json` 把 `enabled` 改为 `true`，再执行 `sudo systemctl restart lk-lab-gateway`。重连后可能需要等 6 秒释放旧会话。单个控制器只允许一个网关会话和一个活动计划。使用设备设计时，在「预览与下发」核对网关回读、VLAN 和权限，收到「已应用」再测试。
4. 选 A，**填写手机实际 IPv4**，下行，手动 20 秒、65 ms 延迟、12 ms 抖动、3% 丢包。预览并核对端口、子网、时长、方向，填本次 QA 的 `joinId`，确认后执行。只有整条链路模式允许终端留空，此时会影响该口全部匹配的直连媒体。`joinId` 仅用于报告关联，不参与流量筛选。
5. 在 B 保留对照。检查 A 的队列、RTP、NACK、RTX、帧间隔和重连情况，再停测复查。切换 Wi-Fi 后，若手机换了 IP，原 IPv4 筛选不会跟着迁移。重新确认地址再测。无线 TX 重试、网关丢弃、TCP 重传与 WebRTC RTX 不能相加。

## 执行、恢复和报告

- 只有已登记测试口与指定 QA SFU 之间的 IPv4 直连 UDP/TCP 媒体进入对应方向的 IFB 队列。信令、事件上报、TURN、VPN、IPv6、SDK 断开和换路动作不在范围内。仅选一个场景链路和一个物理口，时长 3 至 300 秒，至多 301 步，相邻变化至少 100 ms。支持延迟、抖动、带宽、丢包、阻断、乱序与重复。队列长度按内核模型近似，不支持逐包发送时隙。
- 新网关使用 [NetEm 的 Gilbert–Elliott 模型](https://www.man7.org/linux/man-pages/man8/netem.8.html)近似突发丢包。`burstModel: "gemodel"` 表示本次下发由支持该模型的网关接收。连丢包数是目标均值，短测试会有波动。控制器从下一次心跳中得到上一次网关请求耗时和连续失败次数，作为媒体队列以外的对照。详见 [PVE 实测记录](pve.zh-CN.md)。
- 开始前以无损队列核对方向，约 5 秒内无匹配包则失败。网关本地按单调时间计时，结束或停止后清理本次过滤器和 IFB。控制器每秒续租，失联约 6 秒触发本地清理。关闭网页不会停止计划。任务显示过期时应在网关核实恢复。
- `systemd` 在服务退出后也会尝试清理。若需手动恢复，先 `sudo systemctl stop lk-lab-gateway`，再以专用服务身份运行下方命令。它只读本地恢复日志，不需要证书。归属不符、已有其他规则或正在执行时拒绝盲目删除。若恢复失败，保持隔离，保留 `/var/lib/lk-gateway` 和服务日志，不要清空全部队列或防火墙。物理接线、DHCP 与网关静态配置按[手册回退](physical-wiring.zh-CN.md#回退)。

```sh
sudo systemd-run --wait --collect --property=User=lk-gateway \
  --property=AmbientCapabilities=CAP_NET_ADMIN --property=CapabilityBoundingSet=CAP_NET_ADMIN \
  /usr/local/bin/lab-gateway cleanup -state /var/lib/lk-gateway
```

- 默认在控制器 `state/runs/physical` 保存拓扑和最近 50 次记录。预览不写历史。实机报告含计划、拓扑版本、目标、执行确认、采样与可选 `joinId`。末次采样优先让位于按时清理，计数可能少于实际最后几十毫秒。控制器异常退出时历史标记过期，不会重播未完成任务。按时间和 `joinId` 与 Observer 对照。报告含测试网段与终端地址，导出后妥善保管。
- 不再测试时恢复 `enabled=false` 并重启服务。要完全关闭控制通道，在确认没有活动实验后停用网关服务、撤下控制器的 `gateway.conf` 并重载和重启 `lkn-lab`，撤销 19447 的访问范围。原有演练和历史仍可使用。

## 软件验收记录

2026-12-27 在 Linux 空网络命名空间内用临时 veth、VLAN 交换机、两个独立终端、专用网关和控制器验证。与现有服务隔离。结果来自单次受控运行，不能据此推断 AP 的无线容量或手机体验。

| 验证项 | 结果 |
| --- | --- |
| 网关策略 | 双向各延迟 55 ms，往返实测约 120 ms。限速 32 kbit/s 时测试包组耗时约 261 ms，清除后低于 1 ms。验证了 TCP、UDP、同网段其他终端、管理路径与异常退出恢复 |
| 双 VLAN | 控制器和网关通过双向证书验证，先只读再启用。A 下行阻断 3 秒，两步分别在第 2 和 3004 ms 确认，计数 50 个丢弃。A 上行与 B 保持通畅。停止控制器后自动清理 |
| LiveKit 实际媒体 | 单独启动 QA SFU，两个 Go 客户端互发每 20 ms 一帧的静音 Opus。A 下行阻断 2600 ms，A/B 收包最大间隔 2620/22 ms，观察窗口各收到 229/359 包，之后两边恢复持续收包 |
| 浏览器 | 通过中英文、390 像素宽度、草稿传递、预览失效、演练停止、历史重载和无设备禁用实机检查 |

复测需要仓库源码、现有 QA SFU 二进制、Python 3、iproute2、nftables、util-linux 和相应内核模块。在一次性 Linux 测试环境的仓库根目录运行。脚本拒绝在初始网络命名空间或存在额外网卡的空间中启动。可省略最后两个参数只验合成 UDP。测试中的 SFU 使用隔离的临时凭据与 WS，真实手机需要另验 HTTPS/WSS 证书、DHCP、无线关联、监控驱动和硬件吞吐。

```sh
go build -o bin/lab ./cmd/lab
go build -o bin/lab-gateway ./cmd/lab-gateway
go build -o bin/physical-peer ./tests/physical-peer
sudo env LK_PHYSNET_TEST=1 unshare --net -- python3 -I tests/physical_linux.py \
  bin/lab bin/lab-gateway deploy/physical/example/qa.nft \
  deploy/physical/example/dnsmasq.conf bin/qa-sfu bin/physical-peer
```
