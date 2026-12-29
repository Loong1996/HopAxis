# 安装节点、首次接入和换机

适用于可以登录 SSH 的 Linux 主机。原生部署沿用 [systemd 安装器](linux.md)，Docker 使用本机引擎、主机网络和全新数据卷。只有端口映射的商家 IX 请选择[商家映射](ix.md)。批量发现密钥仍按[批量接入](automation.md)办理。

## 在面板完成首次接入

1. 在「节点管理 → 接入节点」或「节点维护 → 安装新节点」填写名称和**业务地址**，预览后确认应用。业务地址供线路访问。管理连接、监听 IP、NAT 外部端口分别配置。
2. 保存后会自动打开向导。核对 Node 可达的 **HTTPS 管理地址**，从可信的控制器启动日志逐位核对公钥指纹。浏览器正经 SSH 隧道访问面板时，远端节点通常不能沿用浏览器的回环地址。
3. 选择部署方式和文件来源。向导默认选中 **Docker Compose**，也可以选独立 Docker Run 或 Linux 原生 systemd。需要时勾选管理代理或原生外置驱动。将完整安装命令复制到新机的交互式 root 终端，按提示输入已核对指纹的末 8 位。Node 在 TLS 握手时仍会检查完整指纹和证书有效期。
4. **等终端出现隐藏输入提示，再单独粘贴一次性令牌**。禁止将令牌放进命令、环境变量、URL 或聊天记录。令牌仅显示一次，有效期 10 分钟。若下载耗时较长，请在终端等候输入时重新打开向导，明确作废旧令牌后粘贴新令牌。
5. SSH 端显示清单校验、制品安装和本机启动结果。保持面板向导打开，等待认证心跳。确认节点版本、驱动、地址和监听，再测试一条真实业务路径。Docker 端确认收到心跳后按回车清空令牌文件。

| 面板状态 | 下一步 |
| --- | --- |
| 等待登记 | 检查本机服务、时间、端口、代理、指纹和令牌有效期 |
| 已登记，等待首次上报 | 控制器已签发证书，等待 Node 持证连接。保留本机数据，不要重复签发 |
| 已收到心跳 | 指定节点 ID 的管理连接在线。若有异常，打开节点详情核对 |
| 已登记，当前离线 | 最近 25 秒未收到认证心跳。先排查原机，换机才撤销有效身份 |
| 令牌已过期或身份已撤销 | 重新打开向导，核对节点 ID 和操作影响，按确认项签发新令牌 |

关闭向导后，从「节点管理」或「节点维护」的「接入」「换机恢复」重新查看。查看已有身份或待用令牌不会重新签发。失去控制器连接时页面显示查询失败，不能据此判定节点下线。

## 发布文件和国内镜像

需要使用**含 `join-node.sh` 的新版发布包**。旧版发布目录不会自动增加此文件。请提前核实脚本及发布清单来源。下载使用 HTTPS 和系统信任库，首次部署自签证书的分发站时，应先在新机独立核实并配置证书信任。不要关闭校验。

- 控制器已配置 [国内分发目录](distribution.md) 时，选择对应版本。向导从清单带入 SHA-256 摘要，先核对清单与接入脚本，再调用同版安装器验证程序、服务定义、外置驱动或 Docker 归档。
- 自建国内镜像填写一个 HTTPS 根目录和通过独立可信渠道取得的 `SHA256SUMS` 文件摘要。命令只从该镜像下载，禁止重定向、GitHub 回退和自动拉取 Docker 镜像。官方发布页同样需要可信摘要。开发版只接受严格镜像或离线目录。
- 断网时在已核验的离线包目录执行。原生安装至少需要 `SHA256SUMS`、`join-node.sh`、`install.sh`、对应架构的程序与 `hopaxis-node.service`。Docker 需要同版本的 `SHA256SUMS`、`join-node.sh`、`load-image.sh` 和对应架构的镜像归档，普通 Linux 离线包可能不含镜像。

以下命令用于已经单独核验并备好 `join-node.sh` 的主机。设置公开版本号、控制器指纹和清单摘要，替换示例主机与节点 ID，每台新机只选一种部署方式。

```sh
export HOPAXIS_VERSION="${VERSION:?填写对应发行版本或 dev}"
export HOPAXIS_MIRRORS=https://download.example.cn/hopaxis
export HOPAXIS_MIRROR_ONLY=1
export HOPAXIS_SUMS_SHA256="${APPROVED_SHA256:?填写可信发布清单摘要}"
: "${PIN:?填写已核对的控制器公钥指纹}"

# 首选 Docker Compose，默认关闭更新权限
sh ./join-node.sh docker --compose --id ix-a --controller https://control.example.org:9810 \
  --fingerprint "$PIN" --proxy

# 独立 Docker 容器
sh ./join-node.sh docker --id ix-b --controller https://control.example.org:9810 \
  --fingerprint "$PIN"

# 原生 systemd，可选外置驱动
sh ./join-node.sh native --id ix-c --controller https://control.example.org:9810 \
  --fingerprint "$PIN" --proxy --drivers
```

完全离线时仅设置对应的 `HOPAXIS_VERSION`，追加 `--offline .`。解压后的内部清单可能不同于外部发布清单，请勿混用两者的摘要。使用干净的终端环境，保留已核验的内部清单。向导使用 `sha256sum`、`stty` 和常用 Linux 工具，原生服务需要 systemd 247 或更新版本。

管理代理只在 SSH 隐藏输入时填写。支持 `socks5h://proxy.example.org:1080`、SOCKS5、HTTP、HTTPS、`system` 和 `direct`。向导不接受带账号或密码的 URL。已有认证要求时可先配置本机受控代理入口。代理不改变业务转发或安装下载。原生服务通过 systemd 私有凭据读取代理，Docker 只读挂载私有文件。面板下发并持久化的代理优先于首次配置。

## Docker Compose 新机接入

在使用标准本机 Docker 引擎的 Linux 新机上，准备系统安装的 Compose v2 插件。使用支持 `--compose` 的同版 `join-node.sh`。安装器固定连接本机 `unix:///var/run/docker.sock`，从校验过的归档装入镜像，忽略调用者的 Docker 上下文、Compose 参数和工作目录的 `.env`。无需下载通用 `compose.yaml`。安装不会启动控制器，也不会把 Docker 套接字挂给 Node。

| 项目 | 安装结果 |
| --- | --- |
| 服务 | 项目 `hopaxis-node` 下唯一的 `node` 服务，容器名 `hopaxis-node`，主机网络，重启策略 `unless-stopped` |
| 配置 | root 管理的 `/etc/hopaxis/compose-node/` 目录，权限 0700。`compose.yaml` 权限 0600，只含公开参数、文件路径和运行选项 |
| 数据 | 新建本机具名卷 `hopaxis-node-data`，读写挂载到 `/data`。Compose 以外部卷引用它，后续重建保留身份和数据 |
| 凭据 | 同目录的 `token` 和 `proxy` 属于 UID/GID 65532，权限分别为 0600、0400，容器只读挂载。确认心跳后按回车清空令牌，保留空文件 |

`join-node.sh docker --compose` 仅用于新装。发现已有节点配置、同名容器、项目、卷或授权目录时会停止。安装器先创建未启动的容器，核对镜像、项目、服务角色、配置来源和挂载，再写入一次性令牌，按容器 ID 启动并检查运行状态。可在已核验的发布目录运行 `sh ./hopaxis-manage.sh --compose /etc/hopaxis/compose-node --project hopaxis-node node status` 查看本机状态。

**安装中断时先检查本机和面板。** 脚本正常退出、收到中断信号或启动检查失败时会清空已写入的令牌，不自动删除配置、容器或卷。断电或强制终止后请核实令牌文件已清空，作废未用的令牌。已登记的节点应保留原卷，先排查心跳。不要通过删除卷、重复执行新装命令或重新签发身份来修复已登记的机器。

### 管理员一次性授权更新

**安装成功后更新权限仍关闭。** 支持[更新中心](update-center.md)的正式版可在本机单独授权。`dev` 仅用于测试。首次授权需要 systemd，会重建该节点容器并断开现有连接。先确认心跳，备份卷和私有配置，安排维护窗口。

在宿主机干净的管理员终端中，进入已独立核验的同版 Linux 离线包目录。清除外部 `DOCKER_*`、`COMPOSE_*` 设置，不在项目目录添加 `.env` 或其他叠加文件。缺少同版宿主机程序时执行下列第一条命令，只安装程序。已有其他版本时先检查共享它的服务，勿强制覆盖。

```sh
sh ./install.sh --offline .
sh ./setup-updates.sh docker node --project hopaxis-node --file /etc/hopaxis/compose-node/compose.yaml
```

第二条命令仅预检。核对项目、角色、配置文件和影响范围后，**仅在决定授权时**执行下一条。

```sh
sh ./setup-updates.sh docker node --project hopaxis-node --file /etc/hopaxis/compose-node/compose.yaml --apply
```

回到面板核实节点重新上报和更新服务状态。后续手动重建时按[更新中心说明](update-center.md)保留原项目、数据卷及通信和镜像覆盖文件。首次安装使用的镜像站或离线目录不会自动成为宿主机更新源，需要另行配置。

### 已有独立 Docker 容器

独立 `docker run` 可继续使用。旧向导的 `hopaxis-node` 容器使用匿名卷和 `/etc/hopaxis/docker-node.*` 下的只读凭据文件。**同机迁到 Compose 时保留原身份，禁止执行新装命令。**

1. 先核实面板身份与心跳，记录本机镜像 ID 和版本、`/data` 对应的实际卷名、原挂载路径、网络、端口、公开节点参数和安全选项。只查看必要字段，避免把完整环境、令牌或代理内容复制到终端命令或工单。
2. 在维护窗口停止原容器，防止自动重启，备份原卷与配置，保留原容器用于回退。不要删除卷或同时启动两个使用同一身份的实例。
3. 在独立、仅 root 可写的目录手工准备单服务 Compose 配置。保持原镜像、`node` 命令、主机网络和只读安全选项。使用 `external: true` 和 `name: 原卷实际名称` 引用原卷并挂载到 `/data`，避免沿用已被旧容器占用的容器名。已登记节点沿用卷内证书，无须新令牌。管理代理仍由 `--proxy-file` 引用只读私有文件。
4. 核实配置后用独立项目启动唯一的 Node，禁止构建或拉取镜像。检查原身份、心跳、线路与计量。失败时先停止新实例，确认数据兼容再恢复原容器。稳定后按实际项目名和配置绝对路径执行更新预检。如需换机，改用下节流程。

## 换机恢复

1. 记录原节点 ID、指纹、端口池、监听地址、NAT、网卡与驱动，备份旧机并停止或隔离它。**撤销管理身份不会停止旧机转发**。等待目录作业结束。
2. 在节点详情点击「换机恢复」，核对原节点公钥指纹和业务影响。输入准确的节点 ID，分别确认撤销旧身份和在新机复用配置。若只想下线，选「只撤销」并单独确认。
3. 控制器核对确认时的身份和目录版本，在同一事务中撤销旧证书、取消待处理的维护和插件任务、清除旧在线状态，并签发新的单机令牌。旧证书和旧令牌无法再次登记。并发更换、身份已变或目录已更新时须重新核对。
4. 在**全新主机或全新数据环境**执行安装向导。新机自行生成密钥。不要复制旧机身份、数据卷或旧凭据。新机重新取得该节点 ID 已提交的配置，核实新机绑定、业务地址、DNS、NAT、证书和驱动后再导流。旧机本地文件、插件配置和未上报数据不会随节点 ID 迁移。

## 在 SSH 上维护原生 Node

在已验证的发布目录运行 `sh ./hopaxis-manage.sh node menu`。源码目录使用 `sh scripts/hopaxis-manage.sh node menu`，无发布清单时需另行输入可信的接入脚本摘要。已有[服务状态、启停、日志和 Compose 管理](manage.md)用法保留。

| 子命令 | 行为 |
| --- | --- |
| `node install` | 交互填写新机参数，选择原生或独立 Docker。Compose 请使用面板向导或 `join-node.sh docker --compose` |
| `node retry` | 原机首次登记未完成时，先停服务，再输入当前有效的单机令牌。已登记的机器继续使用本机证书 |
| `node repair` | 停服务后用同版本安装器补齐缺失的程序或单元，保留配置和数据，可更新向导创建的首次管理代理。已手改的安装文件需先人工核对 |
| `node upgrade` | 复用安装器的 `--upgrade`。先备份并停止共享同一程序的两个角色，核对版本、文件与驱动。不会自动恢复控制器服务 |
| `node uninstall` | 先执行 `node stop`，再按提示确认。只删除校验记录匹配的 Node 单元，保留配置、数据、代理、覆盖项和驱动。没有控制器和运行中的共享程序时，可再次确认删除主程序 |

原生安装会启用并启动服务。systemd 装载一次性凭据后清空宿主机的 `/etc/hopaxis/enrollment-token`，保留空文件供以后启动。修复和升级启动服务，保留原有开机设置。管理菜单默认从可信本地目录取包，设置上文在线下载变量后可使用指定镜像。`retry`、`repair` 和 `upgrade` 仅用于原生节点。Docker 后续维护见 [Docker 部署](docker.md)。

管理员会话使用 `GET /api/v2/onboarding/{id}` 查询当前身份和心跳，`POST` 有 `issue`、`rotate`、`replace`、`revoke` 和 `restore` 五种操作。每次提交需带上最新 `review`。撤销、作废或复用时需匹配 `confirm_id` 和对应的 `revoke`、`reuse` 确认项。令牌仅在成功签发的响应中返回，查询和审计不包含明文令牌。
