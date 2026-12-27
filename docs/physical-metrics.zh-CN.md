# 采集真实 AP 和交换机状态

[接线与选型](physical-network.zh-CN.md) · [采集实现](../internal/physmetrics/collector.go) · [指标映射](../internal/physmetrics/readings.go)

物理网关可以只读采集设备信息。先保持网关 `enabled` 为 `false`，通过「Physical network / 物理网络」核对端口和无线终端。只想测通话条件时可以完全不配置 `metrics`。没有设备观测时，不会生成无线信号或交换机流量样本。

## 在专用网关本地配置

下例展示 `/etc/lk-gateway/gateway.json` 中的 `metrics.sources` 配置。保留[配对时生成](../internal/physical/enroll.go)的 `metrics.stationKey`、原有控制器地址、证书与网关端口配置。只替换 `sources` 数组。`port` 要匹配 `network.ports[].id`，示例假设已登记 `a`、`b` 两条链路。示例地址需要换成独立管理网络上的实际地址。

```json
{
  "metrics": {
    "sources": [
      {
        "port": "a",
        "kind": "wifi",
        "url": "http://192.168.50.11:9100/metrics",
        "interface": "phy0-ap0"
      },
      {
        "port": "b",
        "kind": "wifi",
        "url": "http://192.168.50.12:9100/metrics",
        "interface": "phy0-ap0"
      },
      {
        "port": "a",
        "kind": "switch",
        "url": "http://127.0.0.1:9116/snmp?target=192.168.50.2&module=if_mib&auth=lab_ro",
        "ifIndex": 1
      },
      {
        "port": "b",
        "kind": "switch",
        "url": "http://127.0.0.1:9116/snmp?target=192.168.50.2&module=if_mib&auth=lab_ro",
        "ifIndex": 2
      }
    ]
  }
}
```

- 每条链路最多各登记一个 Wi-Fi 接口和一个交换机端口，全局最多 16 个来源。相同 URL 在同一轮只采一次。每个请求最多 3 秒，正文上限 2 MiB，使用 Prometheus 文本格式。
- 网关只接受管理人员在本地配置的 HTTP 或 HTTPS 地址，使用私有或回环 IPv4 字面量。路径限 `/metrics` 或下面列出的交换机 `/snmp` 查询。不使用环境代理，不跟随跳转。HTTPS 证书应由网关信任且包含相应 IP。
- 管理网络需独立于测试 Wi-Fi。只允许网关访问这些指标服务。原始 OpenWrt 指标可能包含 MAC、SSID 等信息，不能直接公开给测试终端。不要在 URL 中写密码、令牌或 SNMP 团体字串。

## OpenWrt 无线指标

1. 在 AP 上启用 [prometheus-node-exporter-lua](https://github.com/openwrt/packages/tree/master/utils/prometheus-node-exporter-lua) 和 `prometheus-node-exporter-lua-wifi_stations` 采集包。按设备固件确认包名及监听端口。也支持 `prometheus-node-exporter-lua-hostapd_stations`。
2. 从受限管理网络检查 `/metrics`。用 [wifi_stations](https://github.com/openwrt/packages/blob/master/utils/prometheus-node-exporter-lua/files/usr/lib/lua/prometheus-collectors/wifi_stations.lua) 的 `ifname` 或 [hostapd_stations](https://github.com/openwrt/packages/blob/master/utils/prometheus-node-exporter-lua/files/usr/lib/lua/prometheus-collectors/hostapd_stations.lua) 的 `vif` 填入 `interface`。这里填 Linux 无线接口名称，例如 `phy0-ap0`，与手机看到的 Wi-Fi 名称不同。
3. 先在一台 AP 上关联测试手机，确认站点出现，再换到另一台 AP 对照。`wifi_stations` 明确报告零时，页面可以区分空 AP 和无数据。仅启用 hostapd 时，如果没有任何站点样本，页面会显示没有读数。
4. 可选采集无线重试。确认 AP 的 `/usr/sbin/iw` 支持只读 `station dump`，驱动提供 `tx retries` 和 `tx failed`，且已有 `ubus` 与 Lua 采集器。将 [lk_wifi_retries.lua](../internal/physmetrics/openwrt/lk_wifi_retries.lua) 作为可选采集器放到 AP 的 `/usr/lib/lua/prometheus-collectors/`，由管理员重新加载导出服务。该文件仅读取本地 hostapd 接口，输出 `wifi_station_transmit_retries_total` 和 `wifi_station_transmit_failed_total`。若启用了省略零值的选项，数值为零时可能没有对应样本。不支持这些字段时保持空白。

网关将同一设备地址转换为带密钥的 HMAC-SHA256 短标识，仅上传 `sta-` 前缀的假名、信号和数值计数。配对工具为每个安装生成独立的 `stationKey`（32 字节随机密钥，编码为 64 个十六进制字符）。如果省略此字段，进程会使用临时密钥，重启后标识变化。配置文件仅供网关服务读取。不要复用业务密钥。每条链路最多返回 128 台设备的详情，另保留站点总数。手机启用随机 MAC 时，不一定能跨网络匹配。采样期间发生的短暂漫游仍需结合 AP 关联事件确认。

## 交换机端口指标

- 需要交换机提供只读 SNMP 与 [Prometheus snmp_exporter](https://github.com/prometheus/snmp_exporter) 的 `if_mib` 模块。优先采用 SNMPv3 只读配置。凭据仅由导出服务持有，示例 `lab_ro` 是该服务的认证配置别名。网关可以从现有导出服务读取，无需浏览器直接访问管理网络。
- `/snmp` 查询仅允许 `target`（私有或回环 IPv4）、`module=if_mib`、可选的 `auth` 别名。也可读取受信任的 `/metrics` 接口提供的单台交换机 IF-MIB 指标。`ifIndex` 和 `interface` 二选一。后者精确匹配 `ifName`，例如 `Gi1/0/1`。`ifIndex` 是设备内部索引，需核对与机身端口的实际对应关系。
- 采集 `ifOperStatus`、`ifHCInOctets`、`ifHCOutOctets`，缺少高容量计数时回退至 `ifInOctets` 和 `ifOutOctets`。错误与丢弃分别为入、出方向计数之和，缺任一方向就留空。无 SNMP 接口的交换机可省略 `switch` 来源，继续使用网关接口计数。

## 读数解释和验证

- AP 的 RX 表示手机发往 AP，TX 表示 AP 发往手机。速率是无线链路报告的 kbps，不能代替业务吞吐。重试和失败是 AP 发往终端的累计无线计数，和 WebRTC RTX 分层比较。无法从一笔重试计数推断单个会议的实际丢包。
- 交换机的 RX/TX 相对所选交换机端口。连接 AP 的端口收到的数据通常对应终端上行。设备重启、计数器回绕或换 AP 后，按新的基线计算增量。
- 同一测量可被多个网关心跳复用，按读数的 `at`（Unix 毫秒）去重。采集失败不会把旧值填成新样本，缺值不能当成零。
- 在项目根目录运行 `go test -race ./internal/physmetrics` 可用回环样例检查字段、假名化、失败和上下文取消。检测到 Lua 时，还会运行模拟的 ubus 和 iw 样例。实机验收仍需按固件版本检查导出格式及接口映射。
