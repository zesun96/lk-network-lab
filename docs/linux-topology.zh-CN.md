# Linux 隔离网络实验

[网络架构](architecture.zh-CN.md) · [真人接入](qa-network.zh-CN.md) · [安装方法](qa.md) · [场景格式](operations.md)

在[管理台](https://192.168.3.147:9443/admin)选择「Linux 网络」。这是独立的 Go SDK 客户端、临时 LiveKit SFU 和真实 Linux 网络栈。适合验证路由、共享带宽、端口重绑、NAT 和 TCP 回退。看视频解码和首帧时用[浏览器实验室](guide.zh-CN.md)，接收真实设备时用[测试专网](qa-network.zh-CN.md#专网接入)。

## 运行一次实验

1. 先选「干净链路」，按「检查拓扑」看路径和资源。无损路由可关闭 NAT。上传的文件应为场景版本 1，原始日志或单人现场先在浏览器实验室拟合并导出。
2. 选 ICE/UDP，按需添加每端 64–4,000 kbps 的 UDP 校准流。该流只在实验内部产生，也占带宽。填 0 关闭。确认故障模型与作用方向，点击「在隔离空间运行」。
3. 再选共享出口，观察 `viewer` 和 `colleague` 的合计吞吐与 `control` 的独立链路。需要固定长度突发时优先选 Go 中继；允许内核近似时勾选相关丢包。切换路径或只重绑端口须开启 NAT。
4. 同一个场景可选强制 ICE/TCP 或「阻断 UDP，验证 TCP 回退」。后者同时通告两个候选，仅在本轮网关阻断媒体 UDP。报告要同时看到被拦的尝试和 TCP 媒体到达。TCP 模式不接受 UDP 校准、重绑或换路。
5. 在任务记录查看报告。重测保留原始场景、模式、近似选项和校准速率。检查计划、提交与确认时间，观察目标与对照端。取消或超时后，检查 `released` 和管理入口。实验执行成功表示完成了预定步骤和路径检查，媒体最终是否恢复须用末尾窗口另行判读。

## 拓扑编译

```text
独立端点    单独网关                  路由器 / 网桥
sender   ── NAT 或路由 ── studio ───────────────────────────┐
viewer   ── NAT 或路由 ── wifi ───────┐                      │
                                     ├─ branch 共享总额 ────┤ 根路由 ── 临时 SFU
colleague ─ NAT 或路由 ── ethernet ───┘                      │
control  ── NAT 或路由 ── independent ──────────────────────┘
管理工作站 ── HTTPS ── 用户态门户 ── Unix socket ── 实验执行器
```

- [编译器](../internal/kernel/plan.go)同时检查初始路径和全部切换目标，一个逻辑链路只允许一个上游父节点。拒绝多父节点、未使用链路、路径冲突、SDK 主动事件和发送机会数组。编译阶段不分配接口，也不执行网络变更。
- [拓扑执行器](../cmd/qa-kernel/topology_linux.go)使用 [Network Namespace](https://man7.org/linux/man-pages/man7/network_namespaces.7.html)、[veth](https://man7.org/linux/man-pages/man4/veth.4.html) 与 [Linux Bridge](https://www.kernel.org/doc/html/latest/networking/bridge.html)。端点和专属网关各占一个网络空间，根和每条逻辑链路各占一个带桥的路由空间，临时 SFU 使用外层私有网络。两端基线有 8 个网络空间、7 对 veth、3 座网桥，图中的四端共享场景有 15 个网络空间、14 对 veth、6 座网桥。
- 命名、地址、备用接口和路由由执行器生成。只有实验网关允许转发到本轮 SFU 的签名信令和指定媒体端口及可选校准端口。办公室主机的转发表、网卡、默认路由、全局防火墙和 SSH 接口不参与实验。
- 在无损状态下检查媒体发布、接收和每个网关的目标流量，再通过单调时钟按绝对偏移调度。定时器唤醒、命令提交、内核确认存在偏差，报告的 `applied` 分别保留 `scheduledMs`、`submittedMs` 和 `confirmedMs`。

## 队列与隔离

[队列编译](../internal/kernel/shape.go)在子路由发向父节点的出口整形上行，在父节点发向子节点的出口整形下行。下行在分叉前只施加一次，避免同一段重复加延迟。链路复用人数按全部可达路径计算。

| 场景 | Linux 行为 |
| --- | --- |
| 延迟、抖动、随机丢包、乱序、复制 | [NetEm](https://man7.org/linux/man-pages/man8/tc-netem.8.html) 使用受控子队列和种子。乱序没给延迟时采用 30 ms。固定长度突发仅在显式允许时用 Gilbert–Elliott 模型近似，报告保留告警。连丢包数为期望均值，短样本可能偏离目标 |
| 限速、排队 | 单用户 [TBF](https://man7.org/linux/man-pages/man8/tc-tbf.8.html)，共享 [HTB](https://man7.org/linux/man-pages/man8/tc-htb.8.html) 总额。队列默认 250 ms，结合目标速率、延迟和抖动换算包数。更新队列会影响已排队的旧包。内核计时、突发额度与 MTU 都会带来差异 |
| 媒体、信令与双向隔离 | [nftables](https://netfilter.org/projects/nftables/manpage.html) 分别匹配媒体 UDP 27882、ICE/TCP 27881、校准 UDP 27883 和信令 TCP 27880。静默丢弃信令和主动断开 WebSocket 的重连时机可能不同 |
| NAT 与重绑 | 切换前保存旧映射计数，只关闭本端网关的上游接口，重建受限 MASQUERADE 映射，分配无重叠的 48 端口区间，原地重绑也轮换区间。最后一跳按源地址、端口范围和传输类型独立计数。单看规则变化不能证明切换 |
| 时间线恢复 | 省略一个方向会保留原条件，传 `{}` 清除。`kbps=0` 解除限速。阻断必须使用 `blocked`。内核实验按 RTP 到达计时，合并同一客户端的多路视频，单路冻结可能被其他流掩盖 |

**校准流**从订阅端周期性发心跳，测 RTT。SFU 一侧向已注册端发送带序号的 1,200 字节 UDP 负载。按端记录接收字节、序号空洞、迟到与重复。空洞可能随迟到包补齐；没有后续更大序号时无法仅凭接收端估计尾部损失。校准流、内核丢弃、NACK、RTX 和 RTP 间隔是五种不同证据，不能相加求总丢包。

## 执行权限和退出

- 管理台和常驻服务继续以普通用户运行。只有可选内核后端依赖管理员安装的 [socket](../deploy/lkq-kernel.socket) 和[每连接服务](../deploy/lkq-kernel@.service)。`/run/lkq-kernel.sock` 归指定 UID，权限 0600。接收端再核对 `SO_PEERCRED`，一次最多一个连接，不监听 TCP。
- 最外层服务使用 `PrivateNetwork`、`PrivateMounts` 和控制组限制。每次运行再用 `unshare` 创建私有网络、挂载与 PID 命名空间，`/run/netns` 为任务内的临时挂载。子进程只使用预定命令，SFU 和 SDK 以 UID 65534 运行。不能提交网卡名、脚本、任意目的地址、外部端口、可执行路径或自定义 nft 规则。Linux 后端不可用时明确拒绝请求。
- 完成、失败、取消、控制连接关闭或超时都结束该次 PID 1，执行器等待进程退出，释放挂载和网络空间。systemd 用 `KillMode=control-group` 与 415 秒外层上限兜底，单次限制 2,500 MiB、400 个任务。取消后再通过套接字核对空闲状态。没有在宿主机扫描并删除未知对象的逻辑。
- 运行中的管理服务意外重启后，未完成记录标为 `interrupted`，不会伪造恢复结论。检查 `systemctl is-active lkq-kernel.socket`、`systemctl list-units 'lkq-kernel@*.service'` 和 `ip netns list`，确保无上一轮活动执行器。宿主上原有的其他命名空间和 veth 不属于本项目。

## 实测记录

2026-12-27，专用 Linux 主机，合成 VP8 测试。`tests/qa.cjs matrix` 使用管理 API 发起任务，实验内没有物理网络或外部目的地。以下为代表性单轮采样，重跑会受调度和实际拥塞控制影响。

| 场景与任务 ID | 结果 |
| --- | --- |
| 纯路由 `ra4475a64e34f4c` | 两端正常收发，接收端最大 RTP 间隔 101 ms |
| 单向 +80 ms 和随机损伤 `r7614acedf3c5e0` | 3 次 RTT 均为 81 ms。下行 3% 丢包、10% 乱序、10% 复制阶段后，校准流累计 7 个序号缺口、19 次乱序、21 次重复 |
| 共享下行 2 Mbit/s `r50f821ecbd907f` | 两路各 1,300 kbps 的探针稳定窗口分别收到 668 和 1,148 kbps，另有视频和重传流量。独立对照 1,299 kbps，最大间隔 101 ms |
| 只切下行 5 秒 `r425c0bca552e7e` | 95 次定向阻断，其他方向为 0。最大 RTP 间隔 5,100 ms。计划 4,000/9,000 ms，内核确认 4,012/9,026 ms |
| Wi-Fi 路径切换至蜂窝路径 `r2ff238e44003c0` | 旧、新出口在 SFU 前分别计到 72、99 包，最大 RTP 间隔 15,881 ms |
| 同 IP 重绑 `r4f636144b188a5` | 两个不同端口区间分别命中 54、92 包，最大间隔 14,901 ms |
| TBF 与相关丢失 `r922f6e579dda97` | 最大间隔 230 ms，SFU 记录 19 次 NACK 与 16,905 字节 RTX |
| 只切信令 `r61832494541789` | 最大 RTP 间隔 102 ms。短时信令静默未必引起媒体中断 |
| 信令和媒体一起隔离 `r54409dceaa0121` | 最大 RTP 间隔 8,600 ms，SFU 记录 276,780 字节 RTX |
| 强制 TCP `r4c127409f1c393` | 下行隔离 5 秒，实测最大 RTP 间隔 6,730 ms |
| UDP 被拦后转 TCP `r1bd3a38b0e4f45` | 两端分别拦截 9、11 次 UDP 尝试。TCP 路径命中 345、307 包，最大间隔 102 ms |
| 主动取消 | 隔离实验和 18 用户批量任务分别返回 `canceled` 与 `released=true`，后续任务能正常运行 |

更换为 Go 1.26.12 统一构建后，`node tests/qa.cjs matrix calibrate fallback rebind` 再次通过。`rd047566f22dec5` 的单向 80 ms 校准得到 81、80、81 ms RTT。`refb5e8a32f447a` 记录两端 9 和 11 次 UDP 尝试，随后 TCP 路径分别命中 348 和 316 包。`rc06528dce0d296` 的两个端口段分别命中 55 和 90 包，最大 RTP 间隔 15 秒。三项均确认回收。

以上记录测的是实验内的包。SSH 上传期间工作站到服务器也曾出现约 250–290 ms 的连接 RTT 与 TCP 重传，这一观测属于实际 LAN 管理连接，没有用于上述校准数值，也未把它当成 WebRTC 丢包率。
