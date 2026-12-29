# 安装、接入与更新前验收

从面板复制出来的命令，能否在目标机的环境里完成下一步？[接入流程测试](../scripts/test_bootstrap_journey.py)用 WebKit 打开实际表单，读取复制框内容，再把命令交给临时目录中的 shell 和模拟主机执行。测试分别核对安装结果、接入状态、端口规划和版本检查。所有版本号、指纹、令牌与代理地址均为样例。

## 运行方法

在源码根目录使用普通用户执行。需要 Python 3.9 以上、已安装的 Python Playwright 和 WebKit、本项目指定的 Go 工具链与本地模块缓存，以及 `/bin/sh`、`/usr/bin/install`、`sha256sum`、`stty` 等常用工具。测试使用伪终端和 IPv4 回环，工作区需允许执行临时程序。更新预检按实际脚本要求使用仅含英文字母、数字、点、横杠、下划线和斜杠的绝对路径。

```sh
python3 -B scripts/test_bootstrap_journey.py
```

预期 10 项通过，末尾为 `OK`。脚本在 `bin/next/test-36/` 下创建独占临时目录，退出时清理。它复用 [Node 安装测试](../scripts/test_join_node.py) 的路径重定向、伪终端和命令替身。临时发布目录中的程序只响应测试所需的版本和帮助查询。镜像命令、端口规划和版本检查调用当前源码中的 Go 包，构建关闭模块下载。无需启动 Docker、systemd 或已有面板。

## 核对结果

| 操作 | 通过标准 |
| --- | --- |
| 手工制作镜像 | 先从空目录提示取出 `hopaxis mirror prepare`。错误摘要不发布文件，正确摘要生成公开目录。再从实际目录读取清单，生成面板、节点和 Docker 的下载命令。 |
| 自建国内镜像安装原生 Node | 使用单独填写的 HTTPS 根目录和清单摘要。摘要不符时不安装。成功时写入指定的 IPv6 管理地址与完整指纹，隐藏输入的代理和令牌分别进入私有文件。 |
| 控制器分发 Compose Node | 镜像报告版本不符时停止。正常流程检查只读根文件系统、只读凭据、可写数据卷、主机网络和禁止拉取。模拟心跳到达前仍显示等待登记。到达后按提示安装宿主机工具并执行更新预检。 |
| 全离线安装 | 原生包附带模拟 Realm 和 GOST。损坏的驱动阻止安装。Docker 从同目录的镜像归档导入并用 `--pull never` 启动。两条路径均无 curl 调用。 |
| 已有程序或镜像的手工启动 | 在临时目录准备测试用的 `node.token`，执行 Linux 与 Docker 复制框中的启动命令，核对节点 ID、管理地址、指纹、令牌文件路径和 Docker 只读挂载。 |
| 控制器更新预检 | 从帮助框取出原生与 Compose 两条命令。两条命令均可在模拟服务上完成检查，不带 `--apply`，不重启、不重建。 |
| 业务端口 | 表单输入 `23007 - 23011，65535` 并排除 `23007，23009`。真实规划器为 TCP 入口选择 23008，按 `23008 = 33008` 显示对外端口。切换到 UDP 时该 TCP 占用不计入。端口 0、65536 和倒序范围均被拒绝。 |
| 管理代理和版本选择 | 代理要求有效端口。缺维护能力、离线、切换中或配置分歧的节点不能入选。仅有维护能力的节点可以改代理。已知无上一版的节点不能回滚。确认期间收到新心跳，提交仍携带打开弹窗时看到的版本。 |

### 检查版本来源

| 控制器配置 | 预期行为 |
| --- | --- |
| 禁止回源并设置自建 HTTPS 版本索引 | 每次点击只向本次回环 TLS 服务器请求一次索引。发布说明按文本显示。重定向或预发布版会显示检查失败，保留上次成功结果。 |
| 设置本机受信离线目录 | 即使另有索引也不发请求。目录缺失时报错，恢复后按版本号比较，选中 `v2.10.0`，跳过 `dev`、预发布版和缺清单的目录。 |
| 禁止回源，无索引、无离线目录 | 隐藏检查按钮，已开启的自动检查可以关闭。已授权且空闲的控制器仍可手动填写正式版本号。 |

安装下载与后续版本检查分开配置。`HOPAXIS_MIRRORS` 用于取得发布制品，`HOPAXIS_UPDATE_INDEX` 提供版本信息。`HOPAXIS_PACKAGE_DIR` 指向受信版本目录，和公开的 `--release-dir` 分开保管。版本检查能发现候选版本，制品完整性和可执行版本仍须由安装器或更新程序核验。

## 补充回环和接口测试

下面的专项覆盖真实的回环 TLS 登记、证书和心跳、HTTPS 管理代理、TCP 与 UDP 回显、端口冲突后的恢复、回滚版本变化及过期回执。测试使用临时状态，关闭模块下载。预期六个包共 13 项通过。

```sh
mkdir -p bin/next/test-36
env -i HOME="$HOME" PATH="$PATH" TMPDIR="$PWD/bin/next/test-36" \
  GOPROXY=off GONOPROXY=none GOVCS='*:off' GOWORK=off \
  go test -p 2 -mod=readonly -count=1 -v \
  -run '^(TestMetadataPolicy|TestOfflineVersionOrdering|TestPrepareTrustedMirror|TestPortRangesAndNormalization|TestReservationsByProtocol|TestNativeAndStats|TestIncrementalRollbackAndHalfClose|TestPinnedControllerThroughHTTPSProxy|TestOnboardingIdentity|TestOnboardingRestoresAssignmentOnce|TestUpdateCenterAuthority|TestNodeVersionSelection|TestNodeExpiredMaintenanceCannotSucceed)$' \
  ./internal/updatecenter ./internal/distribution ./internal/planner ./internal/driver ./internal/node ./internal/control
```

浏览器请求由测试拦截，下载替身只接受指定回环镜像和测试版本，模拟 Docker、sudo、systemd 不接触宿主服务。只读容器检查覆盖启动参数与卷配置。实际镜像运行、真实系统权限、外部镜像连通性和公网 NAT 仍需在对应部署环境验收。完整操作见[接入向导](onboarding.md)、[镜像验收](mirror-checks.md)与[更新中心](update-center.md)。
