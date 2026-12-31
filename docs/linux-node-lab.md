# 全新 Linux 节点验收

本实验在 Apple Silicon Mac 上启动独立 Debian 12 ARM64 虚拟机。每台机器使用新的系统盘、SSH 密钥和主机指纹。普通实例只包含官方系统与 SSH 通道所需的配置。传入测试 CA 或指定 `--docker` 时才会额外安装相应依赖。首次复制命令前，验收脚本会检查系统找不到 HopAxis、接入脚本、令牌文件或容器镜像。

## 准备

使用 macOS 13 或更高版本、Xcode Command Line Tools、Python 3.10 以上。浏览器验收还使用 Go、OpenSSL 3 或更高版本、Python Playwright 和 Chromium 或 Google Chrome。请在专用测试工作区运行，保留数 GB 可用空间。首次构建使用系统 Swift 和 Virtualization.framework，本地临时签名只包含虚拟化权限。无需管理员权限或宿主 Docker。

```sh
python3 -B scripts/lab_linux/lab.py prepare --docker
```

宿主通过 HTTPS 下载 [Debian 官方云镜像和清单](https://cloud.debian.org/images/cloud/bookworm/20261217-2695/)，对压缩包和原始磁盘分别检查代码中固定的 SHA-512。可选 Docker 依赖使用 [Docker Debian ARM64 软件源](https://download.docker.com/linux/debian/dists/bookworm/stable/binary-arm64/) 和 [Debian Bookworm 软件源](https://deb.debian.org/debian/dists/bookworm/main/binary-arm64/) 中指定版本的包，按固定 SHA-256 校验后从宿主送入客机。客机离线执行 dpkg，无需访问软件仓库。更新基础镜像时需独立核对并同时变更固定的版本、文件名和摘要。

## 浏览器及新机安装

验收命令接受本地可信的 dev 发布目录及其独立审批的清单摘要。目录内直接包含 `SHA256SUMS`、`join-node.sh` 等制品。摘要应由可靠的构建记录提供，不能临时从被测下载站取得。省略 `--binary` 时会从当前仓库编译控制器。

```sh
python3 -B scripts/lab_linux/journey.py \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256"
```

默认依次验证原生 systemd、原生附加 Realm 和 GOST、Docker Compose 和独立 Docker。每个用例都启动独立控制器和全新客机，使用真实面板按钮写入浏览器剪贴板，将取回的命令逐字发送至空工作目录中的 SSH 交互终端。只有终端要求核对指纹且指纹与临时 TLS 密钥一致时，才输入末八位。终端关闭回显后，浏览器签发凭据并通过 SSH 标准输入发送。登记后的判定同时依据面板心跳、Node 版本、驱动、实际进程与 64 KiB 随机 TCP 回显。原生、Docker Compose 和独立 Docker 用例另外重复执行同一命令，核查运行进程或容器与节点身份不变，再关机并启动相同系统盘验证开机自启。

需要补充覆盖时，可重复传入 `--case`。各次运行的 `--port` 起始连续三个 TCP 端口和 `--publish` 端口应互不重叠，默认使用 19443–19445 和 33111。并发任务要使用不同的用例名，防止覆盖同一份证据。

| 用例 | 实际检查 |
| --- | --- |
| `native`、`drivers` | Linux 服务、外置驱动上报、业务转发 |
| `compose`、`docker` | 空镜像库、指定镜像站的 Docker 归档、非 root、只读根文件系统、独立数据卷 |
| `add`、`maintenance`、`discovery` | 手机宽度深色面板新建节点、维护页面新建节点、批量发现配额和带空格及引号的名称 |
| `tunnel`、`jump` | 通过真实 SSH 本地转发访问面板、通过受限 ProxyJump 进入 IX 安装 |
| `wget`、`curl`、`fallback` | 只保留一种下载器、主镜像缺文件后从第二站完成含外置驱动的安装 |
| `expired`、`interrupted` | 签发后中断并保留系统盘关机，等待十分钟自然过期，重启后拒绝旧凭据并重新签发，以及令牌提示时中断后恢复 |
| `no-tools`、`no-ca`、`nonroot`、`nosystemd` | 无下载器、缺少 CA 证书包、普通用户、客机内真实无 systemd 的隔离容器 |
| `untrusted`、`missing`、`tamper` | 不受信任的 TLS、清单不存在、接入脚本被修改 |

下例先在一台干净虚拟机上验证主镜像失败后的切换，再另建前置与 IX 两台虚拟机验证 SSH 跳板。

```sh
python3 -B scripts/lab_linux/journey.py \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256" \
  --case fallback --case jump
```

运行证据保存在 `bin/node-linux-lab/evidence/<用例>/`。先核对 `result.json` 的通过状态、清单摘要和时间，再查看安装界面、上线截图及 `command.txt`。命令使用仅供测试的临时公钥与内网地址，不能直接用于生产。下载记录包含路径、状态码、文件长度及摘要，排除请求头和认证内容。进程参数和环境变量检查采用登记期间抽样，不能保证观测到所有瞬时进程。测试截图只在凭据显示前或清除后保存。

## 登记中断与已用令牌

```sh
python3 -B scripts/lab_linux/registration_recovery.py \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256"
```

默认占用宿主回环端口 19490、19491 和 33250。验证分三步完成。

1. 在首台客机进入隐藏输入时只断开控制器通道，保留镜像、SSH 和业务入口。观察实际连接失败、等待登记状态和原服务进程，恢复连接后要求同一命令只输入一次凭据即可上线。
2. 在第二台干净实验机上使用相同的面板命令和节点 ID，在隐藏提示中输入刚用过的测试令牌。要求第二台收到拒绝并正常清理，第一台的已登记身份不变。
3. 在已有 TCP 连接传输正常后断开管理通道。等待本机、API 和面板均报告离线，检查原连接和新建连接均能回显数据，再恢复通道并核对原进程、身份和新的心跳。

结果和界面截图位于 `bin/node-linux-lab/evidence/registration-recovery/`。令牌只在本次受控实验进程内暂存，禁止使用生产令牌进行此测试。

## 控制器默认私有 CA

以下用例让控制器自行生成管理证书，不传入 TLS 证书或私钥，也不在客机预置 CA。客机只能访问控制器的测试端口。浏览器通过控制器数据目录中的公开 CA 核验测试站点与公钥，客机则从真实面板命令取得仅用于本次操作的公开证书。

```sh
python3 -B scripts/lab_linux/private_ca.py \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256"
```

默认执行全部五个用例，使用宿主回环端口 19474 和 33127。可重复指定 `--case`。其中 `curl` 与 `wget` 分别只保留一种下载器，从默认已核验分发目录完成安装，检查重启前后的真实心跳与 TCP 回显。系统证书文件与符号链接摘要应保持一致，普通下载命令仍应拒绝不受系统信任的证书。`san` 使用证书未覆盖的管理地址。`mirror` 与 `wget-mirror` 则改用手填镜像，同时测试同站和另一个受证书覆盖的主机名。非自动来源不应获得控制器 CA。成功和拒绝两种结果都要求临时 CA、首包目录及自动生成的下载日志已清理。结果在 `bin/node-linux-lab/evidence/private-ca-<用例>/`。

## 首装时授予有限权限

在支持本机授权选项的构建中运行以下测试。它检查新版安装向导默认允许内核安装、升级和回退、卸载以及中继前置，兼容旧版默认关闭的向导。随后将内核权限收窄为仅安装并保留前置权限，在干净的原生节点执行从剪贴板读取的命令。之后用三份授权选择不同的面板命令重试，检查服务进程、身份和本机配置不受影响。

```sh
python3 -B scripts/lab_linux/front_grant.py \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256"
```

此用例默认使用宿主回环端口 19471、19472、33125，检查控制器实际收到的前置能力、内核授权列表、清单摘要，并通过内核管理流程下发 Realm 安装。升级和卸载预览都应被拒绝。系统重启前后都要通过 Realm 进行 TCP 回显。证据位于 `bin/node-linux-lab/evidence/front-grant-current/`。

## 验证原机升级

`upgrade_grant.py` 要求两套分别受信的 dev 包，且两者的 Linux ARM64 程序 SHA-256 必须不同。两个包都需包含 `SHA256SUMS`、`join-node.sh`、`install.sh`、`hopaxis-linux-arm64` 和 `hopaxis-node.service`。原包须支持首装限定权限。以下命令沿用新控制器，先使用原分发包安装，再检查新分发包的实际程序替换。

```sh
python3 -B scripts/lab_linux/upgrade_grant.py \
  --previous-packages "$PREVIOUS_DEV_DIRECTORY" \
  --previous-sha256 "$PREVIOUS_APPROVED_MANIFEST_SHA256" \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256" \
  --binary "$TEST_CONTROLLER"
```

脚本默认占用宿主回环端口 19477、19478、33129。两个包独立核验，原清单仍供受限的内核管理使用。安装时只授权前置和按需安装缺失内核。脚本先验证升级不能增加授权、不能自行停掉运行中的服务，再仅在独占实验机上停机，经 SSH 核验并运行已批准的升级脚本，在 PTY 中确认服务名称。通过磁盘程序、运行进程的可执行文件及本机安装记录三方一致的摘要证明实际换包。

`bin/node-linux-lab/evidence/upgrade-grant/result.json` 记录原包和目标包两份清单摘要，以及升级前、升级后和客机重启后的状态。每次检查都要求同一节点身份、原授权和内核清单不变，原业务线路完整回显 64 KiB 随机数据。这里验证的是不同开发构建之间的程序替换，正式发行版之间的版本迁移需另外验证。

另见 [SSH 自动部署与恢复](linux-ssh-lab.md) 和 [双机中继](linux-relay-lab.md)。

## 网络和证书

虚拟机不配置虚拟网卡、共享目录、外接磁盘或宿主 Docker 套接字。宿主仅在 127.0.0.1 上监听专属 SSH 端口，通过 virtio-vsock 到客机本地 sshd。客机只有回环接口以及使用 Docker 时的内部容器网桥，不存在通向公网的默认路由。系统启动时不等待不存在的网卡，PID 1 和服务管理均由真实 systemd 负责。

浏览器访问临时控制器，使用独立的 Chrome 配置，仅为本次测试的服务器公钥设置 SPKI 信任，并将页面请求限制到控制器地址。Playwright API 和测试镜像通过测试 CA 验证 TLS，宿主系统信任设置保持原样。Debian 客机可通过可信渠道安装组织的公开 CA 证书。实验工具只将单个 PEM 公共证书放入该虚拟机的系统信任库，CA 私钥始终留在临时宿主目录。下载站与控制器使用不同的服务器密钥。Node 登记独立核对控制器公钥指纹。

镜像只代理固定版本目录下的匿名文件请求到控制器的实际 `/releases/` 处理器。首次安装验证会拒绝访问非指定路径，并检查客机无法解析 GitHub、Release 资源域名、GHCR、Docker Hub 等。实验验证的是仅允许指定地址时的安装能力，不涉及真实公网链路质量。

## 手工使用一台虚拟机

以下命令假定宿主上的测试控制器和镜像分别只监听 127.0.0.1 的 19495 和 19496 端口，TLS 测试证书包含 IP SAN 192.0.2.1。仅映射明确授权的本地测试服务。

```sh
python3 -B scripts/lab_linux/lab.py create demo \
  --ssh-port 32318 --ca "$LAB_CA_CERT" \
  --allow 19495 --allow 19496 --publish 33290:33112
ssh -F bin/node-linux-lab/vm/demo/ssh_config -tt vm
```

`--allow 客机端口:宿主端口` 将客机 192.0.2.1 上的指定端口映射到宿主 127.0.0.1。两端端口相同可省略后半段。`--publish 宿主端口:客机端口` 提供相反方向的业务测试入口。可重复指定 `--hostname 示例域名` 将经批准的测试域名解析到客机的 192.0.2.1。默认使用 root，通过 `ssh -F bin/node-linux-lab/vm/demo/ssh_config -l lab vm` 可切换成无 sudo 权限的普通用户。

```sh
python3 -B scripts/lab_linux/lab.py info demo
python3 -B scripts/lab_linux/lab.py check demo
python3 -B scripts/lab_linux/lab.py stop demo
python3 -B scripts/lab_linux/lab.py start demo
```

`stop` 和 `start` 保留系统盘及身份。`reset demo` 会销毁该实例的数据、生成新的主机密钥，并以原端口和原 CA 文件重新创建。测试完毕后销毁指定实例。所有实例已销毁、验收程序退出后，可额外清除系统包与编译缓存，保留验收证据。

```sh
python3 -B scripts/lab_linux/lab.py destroy demo
python3 -B scripts/lab_linux/lab.py clear-cache
```

不要提交或转发整个实验目录。虚拟机运行期间其中包含 SSH 私钥、控制器数据及其他测试秘密。异常中断后只对本轮创建且已核对名称的实例执行清理。若独占测试客机已无响应，可使用 `destroy 实例名 --force`。它先尝试正常关机，失败后仅终止与该实例的 PID、启动路径和参数匹配的进程，并销毁实例私有文件。

## v2.5.1 节点权限、宿主机恢复和升级

下列脚本只在上文的隔离 Debian arm64 虚拟机运行。准备实验室缓存、同版已核对的 Realm 与 GOST 目录和包含 Nginx Stream、ForwardxWG 的 `hopaxis-tools-linux-arm64.tar.gz`。脚本使用本地构建程序，升级测试中的两版仅为同一份源码的演练标记。先停止占用同一实验环境的其他任务。

```sh
for mode in native docker compose; do
  python3 -B scripts/lab_linux/node_defaults.py --mode "$mode" --drivers "$DRIVERS" --tools "$TOOLS"
  python3 -B scripts/lab_linux/node_defaults.py --mode "$mode" --drivers "$DRIVERS" --tools "$TOOLS" --disabled
done
python3 -B scripts/lab_linux/automatic_updates.py --mode all --drivers "$DRIVERS"
```

- 默认组在客机的测试网段中准备独立的客户端和回显端，验证启用前不产生业务表、nftables、iptables、两种托管模式、内置转发与 Nginx 的 TCP 和 UDP 回显。分别重启宿主机服务和 Node，检查已确认规则恢复、下一次下发和无关规则保留。插件另测入站拦截与撤销。
- 关闭组将 13 个开关显式设为 `0`，检查授权摘要、升级与网络能力、重启前后的普通转发。程序升级组验证身份不变，Compose 还检查镜像切换、回滚、保留数据卸载与重装。
- 这组测试不覆盖物理网卡、断电、第三方内核模块、真实运营商网络或公网更新源。
