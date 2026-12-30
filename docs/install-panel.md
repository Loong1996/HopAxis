# 一条命令安装 Docker 管理面板

本脚本只启动 Controller，管理机需要转发时请另行[接入 Node](onboarding.md)。在 Linux 上使用 Bash 4.4+、curl、tar、sha256sum、flock、Docker Engine 和系统级 Compose v2+。脚本默认下载并核验已发布的 v2.2.0 容器，绑定本机 127.0.0.1:9810。新功能开发期间请用同批次开发镜像验证新功能。

## 国内或断网环境试用本轮集成版

选择和目标 Linux Docker 守护进程一致的 `HopAxis-panel-linux-amd64.run`、`HopAxis-panel-linux-arm64.run` 或 `HopAxis-panel-linux-armv7.run`。拷到预装 Docker 和 Compose 的空白测试机，用独立可信的 SHA-256 核实整个文件，再直接运行。以 x86_64 为例，以下命令会启用完整应用，新实例的管理端和客户前台分别位于 `/` 和 `/portal`。

```bash
bash HopAxis-panel-linux-amd64.run install --language zh-CN --profile full
```

单文件包含引导脚本、同批次开发清单和该架构的 Docker 镜像。它只从本地取包，不依赖外网。用 `verify` 复核内嵌载荷，`status` 查看本脚本安装的容器。单文件是带二进制尾部的本地安装包，不能通过管道执行。保留 `hopaxis:dev` 同名镜像和已有项目保护。旧开发版已占用标签时应使用新的隔离测试机。不要删除原有卷。

## 使用正式镜像

在当前源码目录发给目标服务器，在本机终端把示例里的 SSH 地址替换为已授权的 Linux 机器。

```bash
ssh root@your-server 'bash -s -- install --language zh-CN' < scripts/install-panel-docker.sh
```

目标机上已有脚本时，直接执行 `bash scripts/install-panel-docker.sh install --language zh-CN`。已有受信 HTTPS 文件站时，可直接放置此脚本并替换下方第一段 URL。公开仓库合入本文件后，命令为

```bash
curl -fsSL https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/install-panel-docker.sh | bash -s -- install --language zh-CN
```

管道会执行源站提供的代码。固定审阅过的提交可用完整提交号替换 `main`。需独立核查脚本时，先下载到私有目录，核对摘要后再运行。已有 v2.2.0 标签中没有本次新增脚本，勿将该标签用于脚本 URL。镜像清单及文件会另行验证。存量部署请读[升级与回退](compatibility.md)。

- 安装前加 `--check` 核对 Docker 及输入参数。缺少 Docker 时，先按[官方安装说明](https://docs.docker.com/engine/install/)配置系统软件源。允许脚本在已配好软件源的 apt 或 dnf 主机上安装缺少的软件包并启用服务时，再显式加 `--install-docker`。镜像或离线安装不会安装这些依赖。
- 语言支持 `zh-CN` 和 `en-US`，仅影响安装终端。`--profile full` 为新库启用完整功能。`--node-cache` 授权独立的离线 Node 包缓存卷，默认禁用 GitHub 回源。两项都不要求授予宿主 Docker 套接字。
- root 默认目录为 `/opt/hopaxis`，其他用户为 `$HOME/hopaxis`。可用 `--dir` 指定私有绝对路径，目录及父路径不能是符号链接，也不能由其他用户写入。项目名为 `hopaxis-panel`，数据卷为 `hopaxis-panel-data`。
- HTTPS 验证通过后打印访问地址、CA 文件和查看初始密码的命令。首次凭据位于安装目录的 `admin-password`，权限为 0600。从可信通道取得后改密，清理不再需要的副本。`controller-ca.pem` 是公开 CA，先核对再信任。远程管理时执行 `ssh -N -L 127.0.0.1:9810:127.0.0.1:9810 user@server`，然后访问 [https://127.0.0.1:9810](https://127.0.0.1:9810)。
- 需要远端 Node 接入时，首次安装显式提供 `--bind 10.0.0.5 --port 9810 --advertise https://panel.example.org:9810`，换成实际管理网地址和 Node 可达的 HTTPS 地址。在上游限制访问，脚本不修改防火墙。内置证书不是公网 CA 证书。
- 状态查看使用 `bash install-panel-docker.sh status`。重复安装使用原参数，核验容器、镜像、权限、数据卷和证书，不重置初始密码，也不唤醒维护中已停的控制器。遇到端口冲突，先解决冲突后用原命令重试。已变更的部署使用原 Compose 项目或[更新中心](update-center.md)维护。不要删除数据卷。

## 国内镜像和离线

下例中的两个地址均为示意地址。镜像站提供脚本及对应版本目录，含 `SHA256SUMS` 与 `hopaxis-docker-linux-<arch>.tar.gz`。可重复使用 `--mirror`。镜像只接受直达 HTTPS，指定镜像默认不会请求 GitHub，显式配置 `HOPAXIS_MIRROR_ONLY=0` 才允许补充官方源。私有 CA 由引导命令和安装脚本分别设置，不能关闭 TLS 校验。

```bash
curl -fsSL https://repo.example.org/install-panel-docker.sh | bash -s -- install --language zh-CN --mirror https://repo.example.org/releases --node-cache
bash install-panel-docker.sh install --offline /srv/hopaxis/v2.2.0 --node-cache
bash install-panel-docker.sh install --offline /srv/hopaxis/dev --version dev --sha256 "$TRUSTED_SUMS_SHA256" --profile full
```

版本号和清单摘要同时固定，内置 v2.2.0 摘要为 `2dbae5106962dc7d7e854239e0b5e4a6e9ba31803e61f6c841be926f59539d39`。使用其他批次必须从独立可信渠道提供该版本 `SHA256SUMS` 文件本身的摘要。开发包只允许镜像和离线方式。脚本按 Docker 守护进程架构选镜像，不依赖 Docker Hub 或 GHCR。

### 把本轮集成包放在自己的 HTTPS 下载站

收到完整目录后，使用事先核对的 `packages/SHA256SUMS` 摘要作为 `TRUSTED_SUMS_SHA256`。在受信的分发机上选一个新的专用目录，使用本批程序的 [mirror prepare](distribution.md)。核对目录中所有文件的公开范围，包括源码、移动开发包和 SDK。若只分发面板，可只复制本批清单、脚本和需要的 Docker 镜像到静态站点的 `dev/` 目录，不修改原清单。

```bash
hopaxis mirror prepare --from ./packages --to ./public --version dev --sha256 "$TRUSTED_SUMS_SHA256"
```

假设下载站将 `public` 映射到 `https://repo.example.org/releases`，在空白 Linux 测试机执行下面一行。替换两处站点前缀并提供同一清单指纹。命令中的脚本来源也需要核验。离线验收页的「安装包」区可以按站点、模式和缓存选择生成命令，生成时不连接站点。

```bash
curl -fsSL https://repo.example.org/releases/dev/install-panel-docker.sh | bash -s -- install --language zh-CN --profile full --version dev --sha256 "$TRUSTED_SUMS_SHA256" --mirror https://repo.example.org/releases
```

### 从同一批材料接入 Node

提供 `--node-cache` 后，在「系统运维 → 节点安装包 → 分发设置」保存版本 `dev`、上述批次摘要和节点可达的 HTTPS 地址。选择「离线导入」，按需选择架构、原生、驱动和 Docker，上传完整交付目录中的 `node/HopAxis-node-offline.zip`。仅确认过的节点安装材料可在节点下载路径访问。导入后到[接入向导](onboarding.md)生成授权命令。控制器的管理口令、身份私钥和数据库都不属于分发目录。

默认安装命令在 Debian 12 ARM64 上通过受控 HTTPS 站点验证，使用 v2.2.0 正式镜像原始字节，未访问 GitHub 脚本地址。复测须先准备[隔离 Linux 实验室](linux-node-lab.md)与已核实的本地发布文件。

```bash
python3 -B scripts/lab_linux/panel_install.py --defaults --packages "$PUBLISHED_ASSETS" --sha256 2dbae5106962dc7d7e854239e0b5e4a6e9ba31803e61f6c841be926f59539d39
```

### 从开发目录重建单文件

已有自己构建、核验过的完整开发版 `packages/` 时，指定新的空白输出路径，运行以下命令。生成器要求当前源码和安装目录中的引导脚本逐字节一致。每份自解压文件只携带本架构镜像、引导脚本和发布清单，其他架构不用一起传。

```bash
python3 -B scripts/test_offline_bundle.py packages --sha256 "$TRUSTED_SUMS_SHA256" --simulate
python3 -B scripts/panel_kit.py packages installers --sha256 "$TRUSTED_SUMS_SHA256"
```

需要重制节点离线导入包时，先在已有清单的受信分发目录重新校验每个文件，再在空白路径生成 ZIP。命令不带入本机凭据、管理数据或开发工作目录。单架构可用[节点安装包清单](node-packages.md)精简。

```bash
(
  set -eu
  cd packages
  test "$(shasum -a 256 SHA256SUMS | cut -d' ' -f1)" = "$TRUSTED_SUMS_SHA256"
  shasum -a 256 -c SHA256SUMS
  test ! -e ../HopAxis-node-offline.zip
  zip -3 ../HopAxis-node-offline.zip SHA256SUMS join-node.sh install.sh hopaxis-node.service \
    load-image.sh hopaxis-drivers.json hopaxis-linux-{amd64,arm64,armv7} \
    hopaxis-{drivers,docker}-linux-{amd64,arm64,armv7}.tar.gz
)
```
