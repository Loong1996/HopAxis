# 转发内核管理

在「系统运维 → 转发内核管理」或节点详情查看当前版本、程序路径、最新兼容版本、监听数、上次检测结果和任务回执。节点本机发现的程序不一定可用。只有版本、权限和依赖满足条件的驱动，才会上报到可用能力列表。旧版 Node 保留原有转发能力，未上报的内核显示为「尚未上报」。

## 支持范围

| 内核 | 识别与使用条件 | 可从面板执行的操作 |
| --- | --- | --- |
| Native、内置 GOST Relay | 随 HopAxis 提供。自管 GOST 隧道使用内置 Relay | 查看、重新检测。随 HopAxis 本体升级 |
| Realm | Linux amd64、arm64、armv7，兼容 2.9.6 | 安装、升级不兼容版本、修复、回退、卸载本机受管副本 |
| 外置 GOST | 仅 GOST 直转需要独立程序。支持与 Realm 相同的三种架构，兼容 3.3.3 | 同上 |
| Nginx Stream、socat | 本机安装。检查 Stream 模块、socat 1.x 及 TCP 支持 | 查看、重新检测。由本机系统维护 |
| nftables、iptables | 本机显式启用，检查工具、IPv4 转发、CAP_NET_ADMIN 和 iptables-restore | 只读检测。不会启用转发、写入规则或授予系统权限 |
| FXP V1、V2 UDP、V3 | 需要合法授权的本机程序、已核对的摘要及受信对端。传输方式继续受原兼容检查约束 | 只读检测，不分发 FXP |
| 本机传输服务 | 使用节点已授权的传输配置 | 查看、重新检测。远程任务不能传入本机可执行路径 |

显示的最新兼容版本来自当前 HopAxis 内置的兼容矩阵。每个外置内核在本版仅允许表中一个明确的版本。更改 HopAxis 自身版本须使用节点维护或更新中心，升级本体的权限与内核管理权限相互独立。

## 在节点本机授权

默认只允许检测。授权前，从可信的发布记录独立核对对应 HopAxis 版本的 `SHA256SUMS` 文件摘要。运行时允许的内核包来源固定在节点本机，面板不能下发新的下载地址、宿主路径、命令行或公钥。

**新机可以在接入时一次授权。** 在「下载证书和高级选项 → 安装后的本机授权」中按需勾选安装、升级或卸载。仅勾选「同时安装外置 Realm 和 GOST」只负责部署本次驱动，后续维护权限仍然关闭。允许本机担任管理中继前置是独立选项，实际中继路径还需单独批准。

三种部署方式均使用相同的选项。接入脚本接受 `--kernel-actions` 后跟 `install,upgrade,remove` 的任意非空子集，按此顺序记录，不允许重复。脚本把目标机核验过的本次 `SHA256SUMS` 摘要固定为内核清单。只有选择 `--allow-management-relays` 时才会启用前置能力。原生服务使用受保护的 `node.env`，容器使用明确的 Node 选项，不会增加宿主权限。新授权要求兼容版本，离线安装也须提供独立可信摘要。手动离线接入还可明确指定已核对的 `HOPAXIS_SUMS_FILE` 绝对路径。自动部署只接受固定摘要。

首次安装失败后，只能以相同的节点身份、清单和授权范围继续。旧接入记录在没有新授权选项时保持兼容。重新粘贴安装命令不能扩权。已经接入的节点需要在本机复核并修改启动配置。

| 本机选项 | 等效环境变量 | 含义 |
| --- | --- | --- |
| `--kernel-actions install` | `HOPAXIS_KERNEL_ACTIONS=install` | 只安装缺失程序。额外允许的操作以英文逗号分隔 |
| `--kernel-actions upgrade` | `HOPAXIS_KERNEL_ACTIONS=upgrade` | 升级不兼容版本、修复或回退 |
| `--kernel-actions remove` | `HOPAXIS_KERNEL_ACTIONS=remove` | 只允许删除受管且未使用的内核副本 |
| `--allow-kernels` | `HOPAXIS_ALLOW_KERNELS=1` | 授予上述三组权限。设置具体操作列表时以列表为准，含无效项时拒绝写操作 |
| `--kernel-manifest` | `HOPAXIS_KERNEL_MANIFEST` | 固定本机独立核对的 64 位清单 SHA-256。下载、修复和升级须提供 |
| `--package-dir` | `HOPAXIS_PACKAGE_DIR` | 已有本机发布目录。指定后只读取该目录，缺包时停止。此配置也影响原有的本体更新来源 |

原生 systemd 可以在节点本机现有的服务配置中加入以下环境设置，把占位值替换成已核对的清单摘要。示例仅给予安装权限。

```ini
[Service]
Environment=HOPAXIS_KERNEL_ACTIONS=install
Environment=HOPAXIS_KERNEL_MANIFEST=<可信清单的64位SHA256>
```

首次改变服务启动参数时需要维护窗口。先核对正在转发的连接，再由本机管理员重新加载并启动新配置。安装与修复驱动本身通过运行中的 Node 切换，不要求重启整台 Node。已定制 systemd 或容器配置的机器，通过原机维护流程管理，首次接入脚本会拒绝覆盖已修改的安装记录。

Docker 可将相同选项放在 Node 服务的环境配置中，或作为 `hopaxis node` 的固定参数。保持非 root 用户、只读根文件系统和可写的持久化 `/data` 目录。数据卷须允许执行程序。离线发布目录可以单独只读挂载。无需特权、Docker 套接字或修改镜像内部文件。重建容器时保留同一数据卷，并复核镜像版本与本机清单授权。

## 分发、切换与恢复

1. 在「准备节点安装包」中核验目标架构、同版驱动包和版本信息。需要 `SHA256SUMS`、`hopaxis-drivers.json` 及 `hopaxis-drivers-linux-<arch>.tar.gz`。内核包应平铺 `realm`、`gost`、`LICENSE.realm`、`LICENSE.gost`。使用本机离线源时放在 `<package-dir>/<version>/` 下。在线源仅使用控制器本机授权的只读分发目录或已核验缓存。
2. 点击「重新检测」刷新状态。使用「仅安装缺失内核」或选择单项维护。确认节点 ID、内核和精确目标版本。就绪项会跳过。预览五分钟内有效，绑定管理员会话、目录版本、节点身份、程序状态和本机权限。计划变化时重新预览。
3. 在用内核不得卸载。修复、升级或回退正在使用的外置内核前，面板列出可能中断的监听数，必须单独确认维护窗口。Node 仅切换被选中的外置工作进程，保留其他线路。切换失败会尝试恢复旧监听，恢复失败时继续报告异常。
4. 任务通过认证心跳下发。后台下载沿用当前管理路径和证书绑定，启动后保持同一连接策略。只允许正在执行该任务的节点下载选定的三件制品。Node 复核清单、压缩包、成员、ELF 架构和程序实际版本，拒绝重复成员、符号链接和越界路径。
5. Node 在私有数据目录 `kernels/` 内保存受管程序与许可证，以原子更新的 `active.json` 选择当前副本和上一份可回退的受管副本。已有系统程序不会被删除或覆盖。卸载受管副本后，兼容的原有系统程序可能重新显示为就绪。
6. 查看「内核任务」中的逐节点回执。每个节点同时只能有一个互斥维护任务。控制器在数据库中保存待办和最近 128 条结束回执，授权到期后拒绝迟到的成功回执。Node 保存正在执行的任务和未确认结果，重启后对照实际选择记录，避免重复切换。主动取消下载后等待节点确认，已提交的切换不会被自动撤销。失败或超时后先刷新，再重新预览重试。

线路预览会根据实际监听检查入口、中转和受管出口，只建议处理缺失或版本不兼容的项。未被用作节点的落地地址不会收到维护任务。内核处理完成后重新检查能力和线路计划，原表单草稿保留，线路提交仍需确认。

## 管理接口

以下管理接口限定主管理员会话。用户输入仅包含操作、节点、内核名称和兼容版本。版本字段可省略，由预览补全。确认请求须复用预览请求原有的 `targets`。

| 方法与路径 | 用途 |
| --- | --- |
| `GET /api/v2/kernels` | 查看节点和任务。可用 `?node=ID` 筛选 |
| `POST /api/v2/kernels/preview` | 请求 `action` 和 `targets`，返回 `review`、`targets`、`skipped`、`impact`、`expires` |
| `POST /api/v2/kernels/apply` | 提交原操作和 `review`。有监听影响时另须 `confirm_impact=true`。同一确认重复提交返回原任务 |
| `POST /api/v2/kernels/{id}/cancel` | 请求体为 `{}`。取消待办或通知节点取消正在执行的任务 |

预览请求示例

```json
{
  "action": "install",
  "targets": [
    {"node": "edge-01", "driver": "realm", "version": "2.9.6"}
  ]
}
```

可用操作为 `refresh`、`install`、`upgrade`、`repair`、`rollback`、`remove`。每次最多 100 个节点、200 个节点内核组合。单台失败不撤销其他节点已成功的操作。

## 验证

只在隔离环境执行。常规测试不要求安装第三方驱动。

```sh
GOPROXY=off go test -p 2 -race -mod=readonly -count=1 -run '^TestKernel' \
  ./internal/spec ./internal/driver ./internal/node ./internal/control
```

真实 Linux 专项使用已核对的开发发布包。把 `dev/SHA256SUMS`、`dev/hopaxis-drivers.json`、本机架构的 `dev/hopaxis-drivers-linux-<arch>.tar.gz` 放到隔离客机的专用发布目录。将 `HOPAXIS_KERNEL_TEST_DIR` 指向该目录，`HOPAXIS_KERNEL_TEST_PIN` 设为从构建记录核对的清单摘要。使用普通用户在客机运行交叉编译的 `./internal/control` 测试程序并指定 `-test.run '^TestKernelLinuxLifecycle$' -test.v`。它分别测试真实 mTLS 分发和离线目录。只修改测试复制的文件，不写原始制品。

浏览器专项使用[Linux 隔离实验](linux-node-lab.md)创建的指定 `kernel-*` 实例、当前源码的宿主控制器和 ARM64 Linux 二进制。测试对临时控制器使用专用 CA 和公钥指纹，通过专用 SSH 通道连接非 root 的 systemd Node。以下环境变量均为本地测试路径和公开的发布摘要。

```sh
python3 -B scripts/test_kernel_console.py --vm "$KERNEL_LAB" \
  --binary "$HOST_HOPAXIS" --node-binary "$ARM64_HOPAXIS" \
  --packages "$TRUSTED_DEV_DIRECTORY" --sha256 "$APPROVED_MANIFEST_SHA256"
```

### 不兼容版本、无执行权限与批量冲突

以下测试使用仓库内专用的[版本输出替身](../internal/control/testdata/kernel_legacy.go)。它仅响应两个版本查询，分别返回 Realm 2.9.5、GOST 3.3.2，不会打开监听或转发流量。升级和修复目标均使用真实、已核对的 Realm 2.9.6 和 GOST 3.3.3。测试不依赖未经授权的第三方旧版制品。

先按[实验环境说明](linux-node-lab.md)创建带 Docker 的独占 ARM64 测试机，名称以 `kernel-` 开头。编译控制器集成测试和版本替身后执行以下命令。省略 `--docker` 时只在虚拟机的非 root 用户下运行。

```sh
mkdir -p bin/node-work/kernel-qa
KERNEL_QA="$PWD/bin/node-work/kernel-qa"
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOPROXY=off go test -c -p 2 \
  -mod=readonly -o "$KERNEL_QA/control.test" ./internal/control
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 GOPROXY=off go build -p 2 \
  -mod=readonly -o "$KERNEL_QA/legacy" ./internal/control/testdata/kernel_legacy.go
python3 -B scripts/test_kernel_linux.py --vm "$KERNEL_LAB" --docker \
  --control-test "$KERNEL_QA/control.test" --legacy-fixture "$KERNEL_QA/legacy" \
  --packages "$TRUSTED_DEV_DIRECTORY" --sha256 "$APPROVED_MANIFEST_SHA256"
```

测试先模拟无法执行或版本不兼容的本机程序，再故意破坏临时分发目录中的驱动包。应拒绝错误内容、保留原程序，恢复批准的包后应能激活目标版本，并拒绝回退到已识别为不兼容的程序。Docker 分支使用核验后的本地镜像、UID 65532、只读根文件系统、禁网环境和独立可写数据卷。容器入口是只读挂载的本次测试程序，运行真实的控制器和 Node 代码，验证其内部回环 mTLS。发布镜像的默认入口和整机升级由各自验收覆盖。

要核对真实浏览器中的升级操作，可对上面的 `test_kernel_console.py` 命令追加 `--legacy-fixture "$KERNEL_QA/legacy"`。页面会先展示不兼容状态，再检查用户选择的 2.9.6 是否同时进入预览和执行请求。普通模式还覆盖安装、批量跳过、修复、回退、卸载、中文桌面与英文深色移动端。

常规测试中的 `TestKernelBatchAuthorizationAndMutualExclusion` 检查两台节点的授权撤销、与本体维护的任务冲突，以及独立回执。预览后任意一台失去授权都会阻止整批新任务。已经下发的两项任务分别记录结果。全部测试结束后销毁本次专用实例。
