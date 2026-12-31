# 管理面板主备接管

适用于两个或多个面板实例共用一套已初始化的 MySQL 8.4 或 PostgreSQL 17+ 运行主库。原生与 Docker 可以混用。单机模式保持不变，SQLite 部署可先按[数据库与备份](databases.md)迁移。不能让多个实例共享 SQLite 文件或控制器数据目录。

## 上线前

1. 备份原库并验证可恢复。保持一个可写主库，所有实例都要**直连同一个库**。禁用连接池代理、读写分离和多主写入。此功能处理控制器故障，主库失效时所有面板都应停写。不能靠面板间的选举处理数据库分裂。
2. 为节点和浏览器准备固定地址，例如 `https://panel.example.com:9810`。用四层 TCP 负载均衡将请求转给在线实例，透传 TLS 和客户端证书。面板后端地址应只允许负载均衡和授权运维访问。使用 TCP 端口检查或带完整证书验证的 HTTPS `GET /healthz`，后者还核对运行主库。严格时可每两秒检查一次。负载均衡器、出口网络与主库仍需各自的容灾措施。
3. 在原面板设置 `HOPAXIS_ADVERTISE` 为上述固定地址。证书须覆盖该主机名。主管理员到「数据库与备份 → 面板主备 → 主备部署参数」复制**自动接管指纹**。指纹绑定主库安装标识、引擎、管理 CA、面板公钥与固定地址。它与节点接入指纹不同。多个实例须使用同一版本，内置 TLS 沿用主库身份，自有证书须为各实例提供同一身份的私有证书与密钥。
4. 每个实例单独准备数据目录和私有 DSN 文件，文件权限 `0600` 或 `0400`，仅服务账号可读，连接格式见[主库配置](databases.md#准备连接)。MySQL 远程连接使用 `tls=true`，PostgreSQL 远程连接使用 `sslmode=verify-full`。用合适的连接超时避免网络故障时长时间等待。外置密钥、DNS 与支付凭据、SSH 授权、运行包及其他本机文件须分别部署并核对，主库不会复制这些文件。不要复制运行中的目录。
5. 先停止原单机服务，删除首次管理员密码环境变量与密码文件参数，关闭控制器单机自动更新和 Docker 更新桥接。配置并依次启动两个实例，先确认首台写入和接入正常，再启动备用实例。也可先用另一台私有目录预检查备用身份，原面板仍占锁时只会进入备用。启用后不应保留独立单机控制器自动重启。

## 原生

以下为已有外库的第二台实例示例。替换地址、指纹与绝对路径。第一台实例改用另一个 `HOPAXIS_HA_ID`。已有网页切库绑定的原目录会继续核对其 `database-targets` 配置和切换回执。

```sh
export HOPAXIS_HA_ID=panel-b
export HOPAXIS_HA_PIN='<原面板中复制的64位小写接管指纹>'
export HOPAXIS_ADVERTISE=https://panel.example.com:9810
export HOPAXIS_DB_DRIVER=postgres
export HOPAXIS_DB_DSN_FILE=/var/lib/hopaxis/controller/primary.dsn
hopaxis controller --listen 10.0.1.12:9810 --data /var/lib/hopaxis/controller
```

可把环境变量写入 systemd 的 `/etc/hopaxis/controller.env`，去掉 `export` 并另设 `HOPAXIS_LISTEN`。确认实际服务账号可读取私有文件。命令行也可用 `--ha-id` 和 `--ha-pin`，缺失其中之一会拒绝启动。

## Docker Compose

[主备覆盖文件](examples/compose.ha.yaml)与仓库根目录的 `compose.yaml` 合用。示例使用独立项目与独立数据卷。现有部署继续使用原有卷和项目名，给备用实例另配一个项目。镜像内服务账号为 UID 65532，须有权限读取挂载的 DSN。确认使用包含 `controller --ha-id` 的镜像。覆盖文件显式传入参数，可使旧版程序拒绝启动。容器网络内的回环地址指向容器自己。

```sh
export HOPAXIS_IMAGE='<已核验的同版本镜像>'
export HOPAXIS_HA_ID=panel-b
export HOPAXIS_HA_PIN='<原面板中复制的64位小写接管指纹>'
export HOPAXIS_ADVERTISE=https://panel.example.com:9810
export HOPAXIS_DB_DRIVER=postgres
export HOPAXIS_HA_DSN=/etc/hopaxis/panel-b.dsn
export HOPAXIS_PUBLISH=10.0.1.12:9810
docker compose -p hopaxis-b -f compose.yaml -f docs/examples/compose.ha.yaml config -q
docker compose -p hopaxis-b -f compose.yaml -f docs/examples/compose.ha.yaml up -d controller
docker compose -p hopaxis-b -f compose.yaml -f docs/examples/compose.ha.yaml exec -T controller hopaxis ha-status
```

## 如何判断接管

- 各实例通过外部主库会话独占锁竞争。备用约每 2 秒重试，核对身份，未获锁时不开 HTTPS 监听、不运行后台作业、不新建库表。拿到写锁后在同一物理连接上校验结构和身份、重新加载状态再服务。原实例恢复时不会抢占已在工作的实例。
- 活动实例约每 2 秒验证绑定、写锁与可写性，单次检查超时为 5 秒。失去会话后旧会话不能自动重连写入，实例关闭监听并清理工作进程，再次竞争时新建整个控制器。实际恢复时间还受数据库清理断开连接、初始化、负载均衡探测和节点重试影响。旧连接还持有写锁时备用会等待。不要强制两个独立主库同时接管。
- 主管理员可在「数据库与备份」查看当前实例与最近检查时间。主机可执行 `hopaxis ha-status --data /var/lib/hopaxis/controller`。`active` 为本机持锁运行，`standby` 为等待，`fenced` 为已停止提供写服务，`unavailable` 为无法连接，`stopped` 为已退出，超过 15 秒未更新的运行状态显示 `stale`。本机诊断文件不具备授权作用。面板不会推断另一台备用机是否健康，应单独监控。
- 接管后浏览器可能需要重新登录。节点沿用原地址和证书重连，上报已落盘的待确认批次，离线期间遵循[失联保护](continuity.md)。仅保存在内存的预览、历史缓存和临时会话需要重建。对支付、外部操作及在途任务应先查回执后再重试。
- 主备运行时允许导出加密备份，禁止网页切库、恢复、交接或换 HTTPS 入口。维护时先停用所有备用实例，确认单一写入端，再以单机模式维护。更新所有实例并复核证书和接管指纹后重新启用。切换库或管理身份后须重新复制指纹。

## 隔离演练

```sh
go build -o bin/hopaxis ./cmd/hopaxis
GOOS=linux GOARCH="$(docker version --format '{{.Server.Arch}}')" CGO_ENABLED=0 go build -o bin/ha-linux ./cmd/hopaxis
python3 -B scripts/test_ha.py --binary bin/hopaxis --linux-binary bin/ha-linux
```

脚本仅允许本机 Docker，使用已缓存的 `postgres:17-alpine`、`mysql:8.4` 和可选的 `alpine:3.24`，只操作新建临时库。验证空库与错误指纹拒绝、备用不监听、杀掉测试主进程、终止测试写入会话、旧主归队、同一条 TCP 连接保持及入口双向流量对账。测试使用临时本机四层转发，未模拟远端数据库复制或整个机房断网。
