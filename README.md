# HopAxis

用一个 HTTPS 面板管理多个入口、固定 IX 中转和落地。把每台前置能走的路径、每家 IX 的可用端口和允许来源存入线路模板，以后新建线路只需选择模板，填写入口端口和落地地址。支持 TCP 与 UDP，保留单端口直转。

[正式版本](https://github.com/Loong1996/HopAxis/releases/tag/v2.0.0) · [Docker 部署](docs/docker.md) · [Linux 与 systemd](docs/linux.md) · [从 realmctl 迁移](docs/migration.md) · [线路与端口](docs/routing.md) · [转发驱动和限速](docs/drivers.md) · [SDK](sdk/README.md)

![两个前置经共享 IX 连接香港落地，回环测试环境截图](docs/images/routes.png)

[移动端](docs/images/mobile.png) · [深色界面](docs/images/dark.png) · [开通预览](docs/images/preview.png) · [用量核对](docs/images/traffic.png)

## 部署结构

```text
                   Controller（HTTPS 面板、API、SQLite）
                          ↑             ↑
                管理连接由每个自管 Node 主动建立

客户端 ── 广州 A · Node ──┐
                         ├── IX 甲 · Node ──┐
客户端 ── 广州 B · Node ──┘                 ├── 香港落地 · 443
客户端 ── 深圳 C · Node ──── IX 乙商家映射 ──┘
```

Controller 只负责管理。需要在管理机上转发时，另外运行一个独立 Node，使用自己的数据目录、身份和生命周期。没有可安装软件的 IX 只登记商家映射。没有公网但有内网路径的机器可经[私网或 SSH 管理通道](docs/ix.md)接入。落地只需已有服务。

## 用 Docker 启动面板

在 Linux 机器的新目录中运行。默认只将控制器发布到本机回环地址。初次启动会生成私有证书和随机密码。

```sh
umask 077
base=https://github.com/Loong1996/HopAxis/releases/download/v2.0.0
curl -fsSL "$base/compose.yaml" -o compose.yaml
curl -fsSL "$base/load-image.sh" -o load-image.sh
sh load-image.sh
docker compose up -d controller
docker compose logs controller
docker compose cp controller:/data/admin-password ./admin-password
docker compose cp controller:/data/controller-ca.pem ./controller-ca.pem
```

从管理电脑用 SSH 转发 `127.0.0.1:9810`，访问 [https://127.0.0.1:9810](https://127.0.0.1:9810)。核实私有 CA 或使用自己的受信任证书，安全保管初始密码。若有远程 Node，先配置它们能访问的控制器地址和访问范围。网络受限时可用 Release 提供的离线 Docker 包。

1. 进入「资源」，保存节点和业务地址，签发一次性登记令牌。对照日志核验控制器公钥指纹。按 [Docker 接入步骤](docs/docker.md) 启动独立 Node，确认在线与驱动能力。管理机也可按同样步骤接入。
2. 在「线路」新建直连，或先在「资源」建立多入口模板。填写允许访问的来源 IP 或 CIDR。各 IX 端口池独立分配，已确认的商家映射只读复用。固定 IX 失联时不会自动换线。
3. 核对监听端口、复用关系和变更范围，再确认应用。在「诊断」查看回执。监听成功后还应从允许的来源验证业务。停用或删除时保留其他线路仍在使用的中转。

## 运维要点

- **内核**　内置 TCP/UDP、GOST Relay + TLS 共享中转。可选外置 Realm、GOST。Linux nftables NAT 需单独授权，仅支持固定 IPv4，标准容器默认不提供该能力。
- **[限速](docs/shaping.md)**　按前置整机和单条线路分别限制上传、下载。节点上限由同机的受管转发共享，线路上限由该线路在每个入口上的连接共享。0 表示不限速。TCP 平滑发送，UDP 超限丢包。应给协议开销和其他网络流量预留余量。
- **流量**　默认读取网卡。入口与中转可按模板开启计量，业务总量只计算入口一次。支持月用量预警。线路统计无法识别共享端口中的个人账号，个人计费由认证系统负责。
- **离线与恢复**　节点保留最近成功配置，可在控制器离线期间重启转发。控制器数据库备份含私钥，须加密保管。详见[备份与运维](docs/operations.md)。
- **集成**　[Open API v2](docs/api.md)、[OpenAPI 3.1](sdk/openapi.yaml) 和 [PHP、Python、TypeScript SDK](sdk/README.md) 支持预览、提交、查询和获取可发布的入口。写密钥有全目录权限，只能交给可信后台。
- **升级**　v2.0.0 采用新目录、新身份和新 API。请按[迁移文档](docs/migration.md)从备份转换。原有 [realmctl v0.12.0](https://github.com/Loong1996/HopAxis/releases/tag/v0.12.0) 和[旧版代码](legacy/realmctl/)保留，切换前避免争用监听端口。

## 开发与验证

使用 Go 1.26.12。`make build` 生成 `bin/hopaxis`，`make verify` 运行静态检查和竞态测试，`make smoke` 启动临时控制器与三台 Node 实测共享隧道、故障补偿和恢复。`make -j3 linux` 交叉编译三种架构。运行 `python3 scripts/test_ui.py --binary bin/hopaxis --browser both` 需要 Python Playwright、Chromium 和 WebKit。Docker、驱动和 SDK 另有独立测试。

| 目录 | 内容 |
| --- | --- |
| `cmd/hopaxis`、`internal/cli` | 唯一程序入口和角色命令 |
| `internal/control`、`internal/dashboard` | 单写控制器、HTTPS API 与内嵌管理面板 |
| `internal/node`、`internal/driver` | 节点同步、计量、监听和转发进程 |
| `internal/spec`、`internal/planner` | 资源契约、校验、依赖顺序和端口规划 |
| `internal/identity`、`internal/persist`、`internal/migration` | 证书、SQLite、旧版导入 |
| `deploy`、`scripts`、`sdk` | 部署文件、打包测试和集成客户端 |
| `legacy/realmctl` | 冻结的旧版独立 Go 模块，不链接进 HopAxis |

[第三方许可](licenses/) · [Realm 和 GOST](docs/drivers.md#回归与许可)
