# HopAxis 部署前的默认配置检查

适用于当前源码树中新建的控制器和 Node。准备升级或恢复时，先核对已保存的应用设置、外部服务授权、启动参数及挂载。设置 `HOPAXIS_PROFILE=light` 只影响新库，已有应用记录会保留，缺少应用记录的旧库按完整模式兼容。详见[应用中心](apps.md)。

## 在源码目录离线核对

```sh
python3 -B scripts/check_defaults.py
```

[检查脚本](../scripts/check_defaults.py)只用 Python 标准库，读取仓库的构建文件、部署模板、指定源码和静态页面。它不读取部署目录、环境文件或实际凭据，不启动服务、不调用 Docker、不联网。检查项不匹配时会给出对应文件或配置并以非零状态退出。脚本按当前模板结构检查，源代码重构或更换配置格式时请同步复核断言。

构建环境另行核对 `go.mod` 的工具链版本、发布工作流和两个 Dockerfile 的基础镜像摘要。有匹配工具链与完整模块缓存时，可在独立工作副本执行以下命令。缺少本地依赖时命令会失败。

```sh
(
  set -eu
  export GOTOOLCHAIN=local GOPROXY=off GOWORK=off CGO_ENABLED=0
  go version
  go mod verify
  go build -mod=readonly -trimpath -buildvcs=false -o /dev/null ./cmd/hopaxis
  go test -mod=readonly -count=1 -run '^TestDashboard$' ./internal/dashboard
)
```

静态检查只核对 `go.sum` 中列出的模块与版本记录。`go mod verify` 校验缓存内容。两者都不判断依赖是否为最新版本。离线制品还需按[交付检查](deployment-cn.md)核对独立来源的摘要、架构与版本。

## 部署方式和权限

| 部署方式 | 应核对的默认值 |
| --- | --- |
| [原生控制器](linux.md) | CLI 默认监听 `127.0.0.1:9800`，管理入口使用 TLS 1.3。`HOPAXIS_ADVERTISE` 用于公布接入地址，实际监听由 `HOPAXIS_LISTEN` 控制。 |
| [systemd](linux.md) | 两个角色各用动态用户及独立的 `/var/lib/hopaxis/<角色>`，目录 `0700`、掩码 `0077`，能力集合为空，启用 `NoNewPrivileges` 和 `ProtectSystem=strict`。 |
| [镜像与 Compose](docker.md) | 开发和发行镜像均以 `65532:65532` 运行，工作目录和临时目录均为 `/data`。Compose 和接入向导另外设置只读根文件系统、移除全部 Linux capabilities、禁止提权。自行使用 `docker run` 时需显式保留这些参数。 |
| [仓库 Compose](../compose.yaml) | 控制器在容器内监听 `:9800`，宿主机默认仅发布 `127.0.0.1:9800`。Node 需显式启用 `node` 配置组，使用主机网络。两个角色分别使用独立的数据卷。 |
| [OpenWrt](openwrt.md) | 仅安装 Node，由 `procd` 以 `hopaxis` 用户和组运行。`/etc/hopaxis` 为 `root:hopaxis`、`0750`，节点数据目录为 `hopaxis:hopaxis`、`0700`。 |

- [ ] 区分安装与启动。`install.sh` 校验文件并安装，默认不启动角色。[接入向导](onboarding.md)完成授权后会启动 Node。基础安装器要求 `/etc/hopaxis` 由 root 持有且权限为 `0700`，OpenWrt 使用上表单独约定。
- [ ] 核对新建目录和已有目录。Go 创建数据目录时请求 `0700`，新建 SQLite 主文件、锁文件、自动生成的初始口令文件和本地 CA 证书文件时请求 `0600`。已有目录、文件和预置 Docker 卷的权限不会因这些创建参数自动收紧。复核卷属主、访问范围及 SQLite 伴随文件。
- [ ] 核对登记文件的生命周期。systemd 加载 `enrollment-token`，手动部署确认登记后按文档清空并保留空文件。仓库 Compose 通过标准输入把令牌写入 Node 卷内的 `/data/enrollment-token`。Node 首次登记读取文件，手工 Compose 流程需单独管理残留文件。
- [ ] 记录向导实际创建的卷和挂载。`join-node.sh docker` 默认创建匿名卷，`docker --compose` 使用 `hopaxis-node-data` 外部命名卷和 `/etc/hopaxis/compose-node`。两种向导均只读挂载令牌与代理文件，收到有效心跳后按终端提示清空令牌。重建前保留原有身份及卷。
- [ ] 保管备份和初始口令。备份包含私钥和已保存的授权，另存所需外部凭据。避免将内容放入命令行、日志、工单或公开下载目录。外部数据库还需核对[主库与恢复约定](databases.md)。

## 隐私、通知和联网

标准版新库默认完整模式。仍需逐项核对下表中的外部服务、业务开关和主机权限。Node 正常管理心跳和已下发的业务转发会产生网络流量。安装脚本的离线选项只约束相应下载流程。

| 功能 | 默认行为和复核项 |
| --- | --- |
| [来源分析](source-stats.md) | 默认不采集客户端 IP。启用应用后还需主管理员确认。地区匹配使用本地 CIDR 表，重启控制器需重新授权。 |
| [助手与 MCP](assistant.md) | 模型分析需服务端配置、管理员授权目标及单次请求同意。检查恢复后的目标绑定。MCP 使用独立令牌，默认关闭。向聊天平台发送的草稿原文对该平台可见。 |
| [通知](notifications.md)和[状态页](status.md) | 新库没有启用的外发渠道，也没有匿名发布的状态数据。检查通知目的地以及公开项目列表。加载 `/status` 页面本身不能证明数据已公开。 |
| [更新中心](update-center.md) | 普通在线一键 Docker 新装默认每 12 小时检查 GitHub 正式版，使用 `--no-auto-check` 可关闭。符合条件的新装会配置独立的宿主机服务，使用 `--no-updates` 可跳过。切换版本须管理员确认。检查[节点默认权限](node-permissions.md)和更新来源。`setup-updates.sh` 默认预检，`--apply` 才应用变更。容器只挂载专用通信目录，Docker 套接字留在宿主机。 |
| [主动诊断](observe.md)和[下载分发](distribution.md) | 节点默认允许按需临时监听。按协议只向相邻上游放行实际诊断与测速端口，核实测试授权。控制器公开分发目录默认关闭，只放审核过的制品。 |

## 浏览器验收

- [ ] 对管理页 `/admin`、门户 `/` 和 `/portal`、收银页 `/pay` 和状态页 `/status`，确认嵌入资源均走同源。CSP 的脚本、样式、图片和连接只允许 `'self'`，其余默认拒绝，禁止嵌入、改写基址及表单提交。
- [ ] 核对最终访问入口保留 `Cache-Control: no-store`、`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer` 及禁用相机、麦克风和地理位置的 `Permissions-Policy`。反向代理、实际浏览器与移动端效果需在授权环境中单独验收。

仓库检查无法确认现场的代理配置、网络可达性、真实文件权限、运行时覆盖项或第三方收件结果。验收记录保留版本、部署方式、检查结果和待处理项即可。
