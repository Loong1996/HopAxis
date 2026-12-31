# 隔离 Linux 主机的 SSH 与管理中继验收

[Linux 节点实验室](linux-node-lab.md)提供无外接网卡的 Debian 虚拟机。本测试为每种网络条件分别创建一台前置和一台 IX。两台机器有独立的系统盘、Node 身份、SSH 主机密钥及客户端密钥。宿主上的所有入口只绑定 127.0.0.1。测试完毕后关闭临时控制器与镜像并销毁这两台实例。

## 运行

使用包含管理中继功能的可信 dev 发布目录和与之匹配的控制器。从独立的构建审批记录取得清单摘要。

```sh
python3 -B scripts/lab_linux/relay_journey.py \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256" \
  --binary "$TEST_CONTROLLER"
```

省略 `--binary` 时从当前仓库编译控制器。可用 `--mode listen` 或 `--mode reverse_ssh` 只验证一种网络。默认使用宿主回环端口 19460、19461 和 33119。与其他验收并行时可分别通过 `--port` 和 `--publish` 指定测试服务起始端口以及业务入口。

## 真实网络条件

| 通道 | 主动内网模式 | 反向 SSH 模式 |
| --- | --- | --- |
| 前置访问控制器及分发镜像 | 指定的两个测试端口 | 指定的两个测试端口 |
| IX 直连控制器或分发镜像 | 不通 | 不通 |
| IX 主动访问前置 | 只开放 192.0.2.1 的 19181 端口 | 不开放 |
| 前置访问 IX | 只允许 192.0.2.1 的 2222 端口到 IX 的 SSH | 同左 |
| IX 的反向管理入口 | 作为备用通道，绑定 127.0.0.1 的 19183 端口 | 同一回环端口作为唯一通道 |
| 业务测试 | 宿主回环客户端到 IX Node 再到 IX 内的独立 TCP 回显服务 | 同左 |

客机的 192.0.2.1 是各自私有的测试地址。实验工具用 SSH 在已有的隔离通道上逐端口映射，无任何公网路由。前置收到的主动中继连接来源是 127.0.0.1，测试中的来源限制与之匹配。部署到真实内网时需填写前置实际看到的 IX 来源地址。

### 安装和授权

1. 在控制器中登记两个节点条目。在「安装后的本机授权」保留管理中继前置并取消三项内核维护操作，复制并执行面板命令。新版命令带 `HOPAXIS_ALLOW_KERNELS=0`，旧版命令通过 `--allow-management-relays` 授予前置能力。核查本机服务和运行进程中的 `HOPAXIS_ALLOW_MANAGEMENT_RELAYS=1`，并确认控制器收到前置能力且未授予内核写权限。再使用已核验的同一 dev 包执行原机 `upgrade` 流程，对比服务重启前后的配置摘要与节点身份。这项检查覆盖同版维护，不能用来证明跨版本迁移。旧版面板缺少对应选项时，测试仅在指定前置另行授权，并在结果中标明。
2. 通过管理中继 API 预览并确认所选中继。反向模式由前置生成专用密钥，通过已核对主机指纹的 SSH 通道把控制器生成的授权脚本送到 IX。核对生效的 sshd 配置，检查专用账号仅能申请指定回环端口、禁止普通 SSH 会话、任意目标转发和代理转发。首次安装的登录账号与持续反向中继的账号分开。
3. 经受限 ProxyJump 向 IX 传送经过审批的 `SHA256SUMS`、`join-node.sh`、`install.sh`、ARM64 主程序及 systemd 服务定义。若清单声明 `setup-bbr.sh` 和 `hopaxis-tools-linux-arm64.tar.gz`，一并传送这两项。每个文件在传输前后核对 SHA-256。IX 选择离线安装，面板中的管理地址指向中继端点。测试通过 SSH 原样粘贴面板命令，独立核对最终控制器公钥指纹，只在终端关闭回显后签发登记凭据。此步骤专为无公网 IX 验证，普通新机在线安装用例不预传项目文件。
4. 比较从 IX 经中继收到的 TLS 公钥与控制器实际 SPKI，核对面板中的认证心跳、当前管理路径、IX 公钥和驱动上报。通过面板配置真实 TCP 转发，使用独立回显进程逐字节核对 64 KiB 随机载荷。

### 故障及恢复

主动模式先走内网中继，再增加反向 SSH 备用通道。撤掉 IX 的主动访问权限，核对实际切换到备用通道。恢复内网后分别选择两条路径作为主路径。停掉测试前置的 Node，等待控制器明确显示 IX 离线，再在原业务连接和新连接上分别收发随机数据。前置恢复时允许任一已授权路径先连通，并检查切回主路径。

反向模式没有主动内网访问权限。临时撤掉前置到 IX 的 SSH 入口并重启前置服务，检查控制器报告 SSH 无法连接、IX 离线且原 TCP 连接仍可用。恢复固定 SSH 入口后，前置须自动重连。两种模式都重启 IX 整机，重新检查同一 Node 公钥、新认证心跳及业务转发。

运行记录分别保存在 `bin/node-linux-lab/evidence/relay-listen/` 和 `bin/node-linux-lab/evidence/relay-reverse_ssh/`。每份 `result.json` 包含每步的 UTC 时间、下载和离线传输摘要、心跳及业务校验字节数。只有 `passed` 为真且清单摘要与本次构建相符的结果才表示该场景已通过。

## 两个独立前置与一台 IX

前面的双机用例在同一台前置上检验两种管理路径。以下用例另建三台 Debian 虚拟机，分别运行前置 A、前置 B 和 IX。脚本检查三台机器的 Linux 系统标识、SSH 主机公钥和 Node 公钥互不相同。各自持有独立的系统盘、数据目录和 systemd 服务。三台虚拟机仍在同一台物理 Mac 上，无法模拟整个机房断电。

```sh
python3 -B scripts/lab_linux/relay_dual.py \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256" \
  --binary "$TEST_CONTROLLER"
```

此用例默认使用宿主回环端口 19457、19458 和 33118。建议单独执行，避免多组虚拟机争用资源。核对跳板后，测试先关掉尚未安装 Node 的 IX，依次安装前置 A 和 B，再启动 IX。两台前置都在初次接入时通过面板勾选中继权限。A 提供 IX 唯一能主动访问的内网管理入口，B 通过专用受限 SSH 账号维护 IX 的回环入口。IX 无法直连控制器或镜像。通过已固定公钥的跳板向 IX 传送经核验的离线包，并让安装向导自动带入主路径。

1. 确认控制器和 IX 均使用 A，再通过 IX 建立一条长期 TCP 连接。该连接持续发送 64 KiB 随机载荷并核验完整回显，测试程序没有重连逻辑。
2. 关闭 A 的整台虚拟机。在确认 B 接管之前，只读取状态，不下发切换指令。检查 A 离线、B 新接收 TLS 连接、IX 通过 B 产生新认证心跳，并验证原连接与此时新建的连接均能传输。
3. 重新启动保留原盘的 A，检查其公钥和心跳。前置恢复后显式重新确认 A 主 B 备的路径顺序，核对 IX 重新使用 A。检查两条业务连接、IX 进程与身份、原业务方案均保持不变。

证据目录为 `bin/node-linux-lab/evidence/relay-dual/`。其中 `01-primary-a.png`、`02-backup-b.png`、`03-restored-a.png` 展示三次实际管理路径，`result.json` 记录心跳和回显统计。切换耗时从发出 A 关机请求开始计算，包含关机时间。

## 单独复用 SSH 测试机

```sh
python3 -B scripts/lab_linux/ssh_hosts.py
```

该命令核对宿主回环监听、SSH 主机密钥和经跳板到达的真实 IX 主机名。以下例子使用同一套 Python 接口。可在仓库根目录运行。

```python
import sys
sys.path.insert(0, "scripts/lab_linux")
from ssh_hosts import ssh_hosts

with ssh_hosts(allow=[19460, 19461], ix_to_front=[19181]) as hosts:
    assert hosts.ix_via_front.run(["hostname"]) == hosts.ix.run(["hostname"])
    hosts.disable_ix_to_front()
    hosts.enable_ix_to_front()
```

`hosts.jump` 是禁止登录 shell 的专用跳板账号，仅允许连接 IX 的指定 SSH 端口。`hosts.front` 和 `hosts.ix` 分别提供 `.host`、`.port`、`.user`、`.fingerprint`、`.key`、`.encrypted_key` 与 `.passphrase`。私钥口令仅在进程内短暂使用。默认禁止口令 SSH。只有在单独验证口令登录时才传入 `password=True`，此时专用 `lab` 账号可使用相应实例的 `.password`，并获准在该虚拟机内使用 `sudo -n`。不要输出或保存凭据字段。
