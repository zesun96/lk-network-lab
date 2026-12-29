# QA 内核执行器发布与校准

2026-12-29 在 .147 的独立 QA 环境完成。该程序按连接启动，每轮创建临时网络命名空间。本次保留了原有的 QA SFU、视频样本、门户、104 网关和系统服务定义。

## 发布前

用专用构建脚本启用隔离终端的主动 ICE/TCP。普通 Go 构建会缺少此能力。把生成的程序和已审阅的更新脚本放在 Linux 主机上。用两端的 SHA-256 核对上传内容。先用非特权用户检查参数。

```sh
node scripts/build-kernel.mjs
go test ./internal/kernel ./internal/netem ./internal/physnet
sha256sum bin/qa-kernel deploy/update-kernel.sh
./bin/qa-kernel -check-loss
```

确认输出包含 `activeTCP=true` 和 `loss gemodel 0.77319588% 25.00000000% 100% 0%`。这是目标丢包率 3%、平均连续丢 4 包的参数校验。运行时的丢包结果另测。

仅从可信、已审阅、不可由其他用户修改的脚本执行更新。传入程序绝对路径和构建机器上记录的摘要。更新脚本检查在途实验和文件属主，短暂停用专用 socket，保留旧程序的硬链接，再原子替换并启动。不要在他人使用 QA 内核时执行。

```sh
sudo bash deploy/update-kernel.sh "$PWD/bin/qa-kernel" "$EXPECTED_SHA256"
systemctl is-active lkq-kernel.socket
/opt/lkq-kernel/qa-kernel -check-loss
LK_QA_KERNEL_RELEASE_TEST=1 python3 -I tests/kernel_release.py
```

## 实测

在初始无丢包、3% 平均 2 包、9% 平均 4 包三档分别运行 20 秒，另加 6 秒 TCP 回退。计数取实际内核队列。成功要求 SFU 有样本、订阅者有媒体、命名空间已释放。短测用于发现模型失效，分布精度还应结合 [104 的逐包校准](pve.zh-CN.md)判断。

| 路径 | 总包 | 丢包 | 实测丢包率 | 订阅媒体包 | 已释放 |
| --- | ---: | ---: | ---: | ---: | --- |
| UDP 基线 | 8883 | 0 | 0% | 330 | 是 |
| UDP 3% | 8920 | 313 | 3.509% | 356 | 是 |
| UDP 9% | 8967 | 841 | 9.379% | 384 | 是 |
| ICE/TCP 回退 | 184 | 0 | 0% | 99 | 是 |

当前发布版 SHA-256 为 `4c08f00a06ffd01f92f2709bf2025e17137aa2d97187cc7f10133ee55044331e`。原始版本为 `dd9b71ed61a7611652a12c779d9f395e116f1843e605172b6f7366fd95768e3b`。如需回退，选择经核对的原始版本，跳过缺少主动 TCP 的中间构建。旧版本没有参数自检。

```sh
old=dd9b71ed61a7611652a12c779d9f395e116f1843e605172b6f7366fd95768e3b
sudo bash deploy/update-kernel.sh "/opt/lkq-kernel/qa-kernel.$old" "$old"
curl -fsS --unix-socket /run/lkq-kernel.sock http://localhost/idle
```
