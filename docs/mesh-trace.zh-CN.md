# 用 lk-mesh 重测跨区链路

[English](mesh-trace.md) · [编辑场景](guide.zh-CN.md) · [样例文件](../examples/mesh-interconnect.json)

这个实验检查一条跨区链路变坏时，另一条链路能否继续传送音视频。每个参会者使用一个标准 LiveKit 会话，两条冗余路径在服务器之间。用户本地断网和接入节点宕机要另外验证。

1. 在场景编辑器选择「突发丢包与恢复」、导入已有场景或从 Observer 现场拟合。较长的演练可导入 `examples/mesh-interconnect.json`。
2. 点击「级联轨迹」，链路一选择 `wifi`，链路二保留「正常网络」作为对照。使用较长样例时，链路二选 `backup`。摘要统计选中链路的媒体变化次数。
3. 下载 `mesh-trace.json`。下列命令可在本地生成同样的文件。原始场景应与报告一同保存，便于复核选了哪条链路、要验证哪种原因。
4. 在隔离 Linux 测试机进入 `lk-mesh` 仓库，构建测试包**之前**将 `MESH_TRACE` 设为轨迹文件的绝对路径。按 `lk-mesh/docs/interconnect.zh-CN.md` 安装并运行 `cluster-wan`。网页下载和命令行导出都不会向实际网关下发配置。

```sh
go run ./cmd/lab mesh-trace -preset 0 -primary wifi -out burst.json
go run ./cmd/lab mesh-trace -plan examples/mesh-interconnect.json -primary wifi -backup backup -out mesh-trace.json
```

## 参数映射

| 场景字段 | 集群内的含义 |
| --- | --- |
| 链路一和链路二 | 独立的 QUIC 互联网络 1、2。省略链路二时保持其正常 |
| 下行、上行 | 东区发往西区、西区发往东区，包含这条连接上的 QUIC 反馈 |
| 初始设置、定时替换 | 全部订阅就绪并开始测量后按毫秒计时。空对象 `{}` 取消该方向的损伤 |
| 延迟、抖动、突发丢包、重复、乱序、限速、队列、阻断 | 在隔离端口使用 Linux NetEm 和 TBF。突发包数是目标平均连续丢包长度 |
| 客户端切网、信令、SDK 操作、未选中链路、显示名、现场引用、标识 | 不导出。所选链路使用逐包放行时间表时拒绝导出 |

文件仅含数字、布尔值和固定字段名。`POST /api/mesh-trace` 接受 `scenario`、`primary` 和可选的 `backup`，使用同源请求及 `X-Lab: 1`。返回版本 1 的 `durationMs`、`seed`、两条 `paths` 及 `timeline`。每个时间点有 `atMs`、`path`（1 或 2）和至少一个方向。

较长样例先在第 4、10、17 秒重放预设的下行变化，再给备用链路增加时延。第 24 至 39 秒双向阻断链路一，第 55 至 69 秒只阻断备用链路下行。复核时把队列实际丢包和收包、解码间隔对齐。把客户最后一公里的条件放到服务器之间可以检验类似损伤的影响，不能据此断定故障发生在哪段网络，也无法还原原始报文。

## 双路播放检查

还可以在 Windows 或 Linux 上使用 [42 秒样例](../examples/mesh-reserve.json)。在实验室导入场景并导出级联轨迹，依次选择 `wifi`、`backup`。两条都是主站 A 的跨区链路，独立备用站 B 不应用这份轨迹。第 3 秒开始限速，第 8 秒阻断第一条链路，第 12 至 24 秒两条链路同时阻断。随后分步恢复。

如果两个仓库并排放置，可按 `lk-mesh/docs/cluster-validation.zh-CN.md` 准备 Chrome 和 SDK 后执行

```sh
go run ./cmd/lab mesh-trace -plan examples/mesh-reserve.json -primary wifi -backup backup -out mesh-reserve-trace.json
cd ../lk-mesh
python -B tests/integration/browser_check.py --trace ../lk-network-lab/mesh-reserve-trace.json --out reserve-run
```

打开 `lk-mesh/reserve-run/index.html`，点击「首次启用备用」。检查两个观看端的音频、视频是否都切到 B，以及网络恢复后双路保护是否恢复。保留 `cluster-replay.jsonl` 和对应轨迹。重跑时换用新的输出目录。回环测试仅对指定的 QUIC 数据报实施损伤，不需要系统流量控制权限。
