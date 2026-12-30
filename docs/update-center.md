# 更新中心

主管理员登录后可从「系统运维 → 更新中心」进入，也可以从「系统设置」进入。节点在「节点维护」中也能升级、回滚和查看回执。API 密钥、子管理员和客户账号没有控制器升级权限。

**从 v2.1.0 或更早版本首次迁移，必须先在服务器上手工换到包含本功能的版本。** 首次手工迁移没有受管回滚记录，请先备份数据、原程序及配置。旧版 Node 即使已启用远程维护，首次换到新版前也需自行备份。新控制器从第一次受管更新成功后开始提供上一版回滚。新安装首选稳定的 Linux 正式版本。自行构建的 `dev` 供测试，不具备切换正式版本的授权。

![已接入的 Linux 更新中心，图中的版本号为本地测试样例](images/update-center.png)

## 选择部署方式

| 对象 | 本机首次设置 | 每次在网页里的操作 |
| --- | --- | --- |
| 原生 Linux 控制器 | 启用本机监督程序，保存独立的程序版本 | 选择目标，确认影响并用管理密码验证。已开启两步验证时同时输入新动态码或恢复码 |
| 原生 Linux Node | 同机启用 Node 的受管升级 | 选择在线、已授权节点，填版本，确认。建议先选一台非关键机器 |
| Docker Compose 控制器或 Node | 每个服务接入一个受限的宿主机更新程序，保留原项目、角色与持久卷 | 在相同页面操作，宿主机负责校验镜像和重建对应服务 |
| OpenWrt | 使用与设备匹配的 opkg 包 | 在设备本机备份、升级及重启 |

节点必须在线、版本一致且具有维护与升级能力。新版节点会显示可回滚的上一版，首次成功升级前不能回滚。旧节点没有上报版本记录时，由节点在本机检查。选中节点后，提交时再次核对当前和目标版本。已有维护任务的节点暂不接收新的线路下发，任务结束后再预览。

初次接入后，日常更新不再需要登录服务器。手动维护、密钥更换、损坏介质恢复以及启动服务本身无法恢复时仍需宿主机管理权限。控制器重启后浏览器需要重新登录。已经确认的转发继续由独立 Node 执行，重启 Node 将断开该机的业务连接。

## 一次性启用

先备份数据，确保没有在途变更、补偿、交接或维护。使用新版本发行包中经独立核验的 `setup-updates.sh`。以下脚本只适用于官方 Linux 安装和原始单文件 Compose 配置，示例先运行只读检查。`--apply` 会重启选定的本机服务或首次重建选定容器，按需执行单个角色。

### 原生 Linux

```sh
sudo sh setup-updates.sh native controller
sudo sh setup-updates.sh native controller --apply
# 同机还运行 Node 时，另行接入
sudo sh setup-updates.sh native node --apply
```

手动部署时可在对应的服务环境设置 `HOPAXIS_ALLOW_UPDATES=1`，或在启动命令增加 `--allow-updates`。仅在确认信任安装包来源后开启。已有数据目录和身份必须保留，运行账号必须能在自己的私有数据目录写入、执行程序。`noexec` 分区不适合存放候选程序。控制器和 Node 分别拥有独立的受管版本。同一机器运行两个角色时，升级其中一个不会替换另一个的程序。

安装器的 `/usr/local/bin/hopaxis` 仍为引导程序，执行 `hopaxis version` 显示引导程序版本。实际运行版本以面板和节点心跳为准。不要在启用受管升级后直接删除受管目录、切换回旧引导版本或覆盖程序，避免新库由不兼容版本打开。

### Linux Docker Compose

由宿主机授权的 Docker 管理员在可信部署目录执行。安装同版主机工具可在经核验的原生整包内执行 `sudo sh install.sh --offline .`，只安装程序，不新建控制器或 Node 服务。更新程序需要本机 Docker CLI 和 Compose v2。脚本要求 root 持有 Compose 文件、环境配置和路径，避免其他账号修改下一次部署内容。示例里 `hopaxis` 需换成原项目名。

```sh
sudo sh setup-updates.sh docker controller --project hopaxis --file /opt/hopaxis/compose.yaml
sudo sh setup-updates.sh docker controller --project hopaxis --file /opt/hopaxis/compose.yaml --apply
sudo systemctl status hopaxis-update-hopaxis-controller.service
```

Node 容器单独执行，把两个命令中的 `controller` 均改为 `node`。原有手工 `docker run` 容器须先确认原数据卷、环境、网络和端口，按同一身份迁到 Compose，再接入。不可使用空卷替换原卷。

- 应用只读写独立的通信目录 `/run/hopaxis-update`，不会获得 Docker 套接字、宿主机命令执行入口、Compose 配置或主机签名密钥。宿主服务仅接受版本号及升级或回滚操作。宿主机 Docker 权限仍属高权限，必须妥善保护守护进程、可信配置和目录。
- 每个服务一份状态，脚本将其放在 `/var/lib/hopaxis-updates/<项目>/<角色>/`。`mailbox/` 仅用于当前服务，`private/` 包含受管镜像 ID 与操作记录，`source.env` 为可选的宿主机下载配置。不要将 `private/`、更新源、部署目录或上级目录挂载给应用。
- 更新按实际架构选取正式离线镜像，核验发布清单、标签、镜像 ID 和版本，使用固定的项目与服务重建，保留数据卷。Docker 的镜像 ID 可能是配置摘要或容器清单摘要，更新程序会核对它们之间的引用。不会执行 `docker compose down`、删除数据卷、从面板接收自定义命令、构建镜像或自动拉取 `latest`。
- 更新程序会比对运行容器与 Compose 合并后的启动命令和 `HOPAXIS_*` 设置，单独检查数据和更新通信路径。缺失 `.env` 导致指纹、管理地址、节点 ID 等变化时，中止更新。请从可信部署目录恢复原设置，重新核对后再提交。主动变更部署参数时，单独完成配置维护并重启对应宿主机更新程序，再进行版本切换。切换期间不要编辑 Compose、环境文件或挂载。
- 对切换中的任务，宿主机私有记录只保存启动设置摘要，更新回执不含原始参数。宿主机更新程序中断后会依据原摘要复核，配置不符时不会用错误的设置重建旧版本。请先恢复原设置再启动更新程序。
- 首次授权和每次重建前核对容器的实际运行身份、特权、根文件系统只读设置、能力、附加组、安全选项、宿主命名空间及具名卷和绑定挂载。新增更新通信目录需走首次授权。若需要调整运行配置，先在维护窗口用可信的 Compose 配置完成变更并确认原身份，随后重启宿主机更新服务再操作。
- Docker 重启后由原容器的重启策略继续运行。手动重新部署时保留原 `-p`、`-f`、通信配置文件和当前镜像覆盖文件，否则可能重新使用原始 Compose 中的旧版本。使用经典镜像存储或 containerd 存储时均需保留上一个镜像，不要清理正在用于回滚的标签。

### 自定义 Compose 与桌面试用

非标准部署由宿主机管理员明确传入本地参数。仅支持单实例、标准 `/data` 持久卷、官方容器入口和服务角色。每个角色设置独立的本机通信目录，由管理员创建并允许容器运行用户（标准 UID 65532）读写，父目录不得允许其他用户替换它。Compose 叠加文件示例：

```yaml
services:
  controller:
    environment:
      HOPAXIS_UPDATE_BRIDGE: /run/hopaxis-update
    volumes:
      - /srv/hopaxis/bridge/controller:/run/hopaxis-update
```

首次用原 Compose 文件及以上叠加文件启动。宿主机运行以下命令，使用真实绝对路径。服务名与角色不同时另传 `--role controller` 或 `--role node`。将此命令交给本机服务管理器保活。每次只监管一个服务。

```sh
hopaxis update-host --project hopaxis --service controller \
  --file /opt/hopaxis/compose.yaml --file /opt/hopaxis/update.yaml \
  --bridge /srv/hopaxis/bridge/controller --state /srv/hopaxis/authority/controller
```

状态目录须由更新程序账号独占，权限 0700。切换后会生成 `<状态目录>/image.override.json`，其中仅包含该服务的本机镜像别名和离线加载策略。手工重建需带上它。

```sh
docker compose -p hopaxis -f /opt/hopaxis/compose.yaml -f /opt/hopaxis/update.yaml \
  -f /srv/hopaxis/authority/controller/image.override.json up -d --no-deps --pull never controller
```

## 检查版本与国内镜像

- 「检查更新」只获取发布信息。「自动检查」默认关闭，管理员开启后每 12 小时检查一次。新版本会在侧栏和系统设置显示。没有自动安装或定时重启。索引失败会显示上次成功结果和本次错误。
- 默认查询 GitHub 正式版本。设置 `HOPAXIS_UPDATE_INDEX` 可使用自管 HTTPS 地址，返回 JSON 字段 `tag_name`、`body`、`published_at` 及可选 `draft`、`prerelease`。只接受稳定版 `v2.x.y`，拒绝重定向，说明按纯文本显示。索引不能指定可执行文件、下载地址或信任密钥。仅从官方发布页已上传的对应平台文件生成手机更新提示。
- [国内镜像策略](node-mirrors.md)同样用于控制器和宿主机更新程序。`HOPAXIS_MIRRORS` 配置 HTTPS 根地址，`HOPAXIS_MIRROR_ONLY=1` 拒绝 GitHub 回源。使用独立取得的 `HOPAXIS_SUMS_SHA256`、`HOPAXIS_SUMS_FILE` 或 `HOPAXIS_RELEASE_KEY` 核验清单。Docker 下载发生在宿主机，镜像与校验变量应传给 `update-host`，控制器自己的版本检查策略要同时配置。
- 离线更新使用 `--package-dir /srv/hopaxis/releases` 或 `HOPAXIS_PACKAGE_DIR`。每个子目录名为正式版本号，包含可信的 `SHA256SUMS` 及同版本原生程序或 Docker 镜像，另可提供 `notes.md`。控制器用此目录检查版本，Docker 宿主服务独立校验并加载自己的目录。该目录是本机的信任根，只允许可信管理员写入。请与公开分发目录 `--release-dir` 分开保存。临时卸载离线盘会阻止获取新版本，已保存的本机程序、镜像和故障恢复仍可使用。
- 可以手动指定更高的正式版本。已授权的目标由本地下载器重新核对，不能用版本选择框指定旧程序、测试包或任意 URL。

## 备份、回滚与异常

1. 预览绑定当前管理员会话、配置版本、受管版本和本机更新服务。确认有效期两分钟。启用管理员两步验证时需使用未消费的动态码或恢复码。
2. 获取并校验制品后，控制器暂时停止业务写入，重新核对线路版本和未完成的变更，再生成备份。失败即取消切换。Node 在切换前单独保存自己的数据库。
3. SQLite 快照在数据目录的 `update-backups/`，仅本机账号可读，保留最近五份本角色的自动备份。备份包含管理私钥或节点身份，请另作加密异机备份。外部主库生成加密档案，另行保管 `update-backup.key`。详见[外部主库交接和恢复](handoff.md)。
4. 安装成功要求控制器验证自身 HTTPS 公钥和健康接口，Node 需恢复配置并与控制器完成双向 TLS 交换。候选未能启动或在就绪等待窗口（默认 90 秒）内未确认时尝试切回原版本。已退出的容器可提前判定失败。服务本身不可用、原制品缺失或两版都不兼容时须按日志和备份人工处理。
5. 「回滚控制器」或「回滚节点」只切换受管程序或镜像。**不自动覆盖数据库**。这会保留升级后发生的交易、身份变化和线路变更。控制器和 Node 切回后再次选择同一受管版本会复核并使用原记录中的程序或镜像。若旧程序无法读取当前数据库，先在独立目录验证恢复，在隔离旧实例和核对新增业务数据后再切换。不会自动回滚宿主配置或替换本机凭据。

**恢复到旧版本前先核对[跨版本兼容性](compatibility.md)。** 旧程序能读库也可能在保存时丢弃新版字段。演练副本要隔绝真实流量和节点。旧快照还可能使已撤销的密钥恢复有效。新版控制器若发现节点的配置代次领先或同代操作不符，只保留在线状态，暂停下发和确认用量。恢复对应的主库后，待确认批次可继续补报。相同代次的过期快照仍需人工核对，已确认而未包含在备份中的账目不能靠重连找回。

## 在本地试用升级与回滚

源码提供一套可交互的独立演练。[演练脚本](../scripts/demo_update_center.py)仅使用本机 Docker、临时卷、回环端口和随机测试账号。它从同一份源码构建两个临时版本，用离线目录提供更新。原生模式在 Linux 容器内启动受管进程，Docker 模式在本机启动限定项目和服务的更新程序。运行前请准备仓库指定的 Go 工具链及依赖缓存、本机 Docker Unix 套接字、Compose v2、Buildx、Python Playwright 和 Google Chrome。

```sh
# 在源码根目录选一种模式
python3 -B scripts/demo_update_center.py --mode docker
python3 -B scripts/demo_update_center.py --mode native
```

1. 在本机交互终端启动脚本。独立的 Chrome 窗口会打开更新中心，终端显示本次的临时密码。脚本只为这个浏览器实例指定演练控制器的公钥指纹，不安装系统证书。
2. 点击「升级到」并核对版本，在确认框中输入临时密码。控制器重新就绪后，在原地址用 `admin` 和临时密码重新登录，查看版本、备份与更新记录。再点击「回滚到上一版」试用回退。演练版号随机生成，与正式发布无关。
3. 也可以单独升级和回滚「转发节点」，在「节点维护」查看版本回执。请勿在演练中添加真实节点、外部服务或生产凭据。
4. 结束后关掉演练浏览器，保留终端直到清理完成。脚本停止本次的更新程序并删除临时项目、卷和带有本次标记的镜像。可追加 `--verify` 做无头测试，自动在原地址升级、重新登录、回滚并核对流量，不显示密码。

## 验收

`python3 -B scripts/test_update_center.py --browser --with-failure` 仅在隔离测试环境中执行。它使用同一份本地源码构建两个测试版本，另生成一个启动失败样例，校验真实原生进程监督、Compose 容器替换、mTLS 节点、备份、目录与指纹保留、升级与手动回滚、错误制品拒绝和失败恢复。需本机 Go 依赖缓存、Docker Buildx、Compose 和 Python Playwright。脚本会使用临时 Compose 项目和版本标签，发现已有同名镜像时拒绝覆盖。

实测在单独的 Compose 项目内移走 `.env` 后，节点更新在备份前被拦截，容器 ID 和原有 TCP 连接保持不变。恢复 `.env` 后可正常升级和回滚。

实测在升级、回滚和启动失败撤回前均先打开 TCP 连接，控制器完成切换后再用同一个套接字核对回显。Node 重启后另建 TCP 和 UDP 流量，核对请求内容、备份文件及任务目标版本。原生 Linux 进程运行于隔离容器内，Docker 一组还在宿主机上运行了更新程序并真实重建选定容器。systemd 安装则使用[模拟主机检查](activation-checks.md)。

[原生 Node 中断恢复](node-update-recovery.md)记录了执行权限、历史摘要和磁盘余量检查。原生控制器只在切换结果已写入后清理不再使用且摘要仍匹配的受管副本。Docker 不自动删除镜像。
