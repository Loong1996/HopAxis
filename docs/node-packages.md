# 节点安装包与国内分发

**新机能访问 GitHub 时，直接[一键接入](onboarding.md#一台新-vps-怎么接入)。** 普通在线新装的正式面板会匹配当前控制器版本，安装命令在目标机检测架构，优先用已核验的同版文件。空缓存也可生成命令。新机能直连时可以跳过本页和「分发设置」。

**只有面板能访问 GitHub 时**，进入「节点运维 → 节点安装包」，点击「从 GitHub 准备」，核对目标架构和安装内容后点击「开始下载」。默认选中 amd64 的原生和 Docker 两种安装方式，需要 ARM 时选对应架构。任务完成后在接入向导重新复制命令，确保目标机能访问面板提供的 HTTPS 下载地址。自动检测架构时，只有缓存缺少本机架构才改用获准的 GitHub 来源。下载或校验失败不会触发这次架构选择。

**面板和节点都不便访问 GitHub 时**，使用受信镜像或离线导入，见下表。管理机与节点可分别禁用回源。既有的禁回源部署、显式镜像、开发版以及管理员保存的分发策略不自动改为在线直连。

## 选择来源和安装版本

1. 在「节点运维 → 节点安装包」选 GitHub、离线导入或本机已授权的镜像。GitHub 直连不需要填写清单摘要和下载地址。遇到主机禁用直连时，先核实是否需要保持隔离。旧版一键部署可以参考[恢复在线检查](update-center.md#v261-docker-面板升级后仍显示仅手动指定版本)。
2. 默认「跟随面板」匹配正在运行的正式版本。需要固定版本时可在列表选择，也可手动输入 `v2.x.y`，保存后面板升降级不会改动固定版本。选择版本不会触发下载。切换回「跟随面板」即可恢复自动匹配。
3. 选择「接入节点」登记新节点，或在已有节点的「安装与接入」里复制命令。接入向导中也可为本次安装选择「节点直连 GitHub」并指定版本。只有需要面板为节点代下载时才点「从 GitHub 准备」。
4. 完全离线时，选择「离线导入」，勾选架构和安装内容，上传同版 ZIP 或 `SHA256SUMS` 与发布文件。优先使用安装器、内置发行记录或已核验的同版摘要。缺少独立可信记录时才要求提供摘要。安装包本身不能充当信任依据。

**下载地址可留空。** 仅当节点从面板下载缓存或只读文件、且自动识别的面板地址不可达时，才在「分发设置」填「备用下载地址」，例如 `https://panel.example.org:9800`。向导自动补齐路径。GitHub 直连或目标机本地离线文件用不到它。管理地址负责登记和心跳，需要能从目标机访问。

**已接入的节点不会自动升级。** 在[更新中心](update-center.md)分批升级，默认目标为当前面板版本，可改为其他兼容的更高正式版。v2.9.1 起，已接入节点可在获批的维护任务中复用面板同版同架构文件，缺包才按授权补齐。升级只下载所需的程序或镜像，不一定满足新装所需的完整工具清单。面板与 Node 的镜像、离线和禁回源策略见[节点升级](node-mirrors.md)。

### 为什么升级成功后看不到新机安装包

页面上的「节点升级缓存」按版本、架构显示控制器已核验的 Node 程序和 Docker 镜像。「新机可用安装包」还会核对安装脚本、驱动等文件。一次升级只需要对应架构的单个程序或镜像，不会自动备齐整套安装包。若节点命中了自己的缓存、自定义镜像或直连 GitHub，面板也可能没有新增文件。实际来源以「节点维护 → 最近任务」的各台回执为准。

### 版本与文件核验

普通在线正式版安装可沿用面板安装时已固定的清单摘要。没有固定值时，节点执行命令或控制器开始任务时按版本读取 `https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/release-pins/<version>.sha256`，再独立核对 GitHub Release 的 `SHA256SUMS` 和每份安装文件。打开页面、预览任务或复制命令不会触发控制器下载。摘要缺失或文件不符会停止，不会尝试其他版本。已取得的可信摘要随任务保存，失败重试沿用同一份摘要。固定版本不会改用其他正式版。

**缓存默认开启。** 缓存授权本身不会发起外部下载。已核验并发布的安装文件可通过 HTTPS 匿名读取。

- 原生和无独立缓存卷的控制器在自身数据目录中使用固定的 `.node-packages`，只开放经过校验的安装文件。自动目录若被其他文件、符号链接占用或权限不安全，系统保留原文件和其他控制能力，在安装包页提示处理。
- 使用本版 Compose 或 Docker 一键安装脚本新装时，控制器把独立的缓存卷挂载到 `/node-packages`。Node 和其他容器不共享此卷。一键安装可传 `--no-node-cache` 关闭。旧的 `--node-cache` 参数仍然有效。
- 原生可传 `--node-package-dir off` 或设置 `HOPAXIS_NODE_PACKAGE_DIR=off` 关闭。指定其他目录需使用独立的绝对路径，不能覆盖数据、更新或只读分发目录。停用不会删除既有文件。旧版本或已有安装记录按原配置维护。
- 可写缓存和允许外部下载是两项设置。严格镜像与离线部署仍禁止官方回源。只读发布目录、已通过校验的外部镜像和目标机上的离线文件不依赖可写缓存。

## 选择分发方式

| 可用条件 | 管理员操作 | 新节点连接的地址 |
| --- | --- | --- |
| 新机能访问 GitHub | 在接入向导直接复制命令 | GitHub 官方发布文件，或已有的同版缓存 |
| 新机仅能访问面板，面板能访问 GitHub | 「从 GitHub 准备」下载一次 | `/node-packages/<digest>/<version>/<file>` |
| 管理机已有完整可信发布文件 | 用 `hopaxis mirror prepare` 核验发布目录，再给控制器指定 `--release-dir` | `/releases/<version>/<file>` |
| 控制器可以访问国内镜像、企业内部缓存、对象存储或 CDN | 本机授权镜像，在面板执行「准备节点安装包」 | `/node-packages/<digest>/<version>/<file>` |
| 控制器不方便存储文件 | 本机授权镜像，在面板执行「测试下载源」 | 通过检测的 HTTPS 镜像根地址下的 `/<version>/<file>` |
| 控制器完全离线，但管理机能访问控制器 | 通过面板「离线导入」 | 控制器公开缓存，或已将这些文件复制到的内部 HTTPS 下载站 |
| IX 无法直接访问控制器 | 准备 IX 可达的受信内部下载地址，或经获准的前置 SSH 传输已核验文件 | 内部站点或预先传输的本机目录 |

### 节点可达的 HTTPS 下载基地址怎么填

- **新机能访问 GitHub**，且面板允许官方直连时，打开「安装与接入 → 驱动、管理代理与下载设置」，文件来源选「节点直连 GitHub」。无需填写面板下载基地址。没有此选项时请核对本机授权与「仅使用指定镜像」设置。
- **新机从面板缓存或只读目录下载**，填写新机可以访问的面板 HTTPS 地址。例如面板为 `https://panel.example.com:9800/#resources`，只填 `https://panel.example.com:9800`。反向代理对外使用标准 HTTPS 端口时可只填 `https://panel.example.com`。不追加 `/node-packages`、`/releases`、版本、文件名、查询参数或片段。
- 当前浏览器使用可供新机访问的 HTTPS 地址时，在「分发设置」点击「使用当前面板地址」，核对后保存。仅本次需要改址时使用向导里的「下载证书和高级选项 → 控制器分发地址覆盖」。这只更改本次命令，覆盖地址优先于已检测的远端镜像。
- **管理员通过 SSH 隧道打开面板**时，浏览器的 `127.0.0.1` 指向自己的机器。除非新机上也配置了下载隧道，否则请填写新机能访问的地址。管理中继和管理代理只负责管理通信。只有远端探测记录时，请使用实际镜像根地址，或先在面板完成缓存。

向导在生成命令时校验地址格式和来源权限，无法替新节点验证网络连通性或证书信任。

## 本机授权

保留控制器现有数据目录、管理地址、TLS 和服务配置，只在已有启动参数或服务环境中添加需要的选项。不要另开使用同一数据库的控制器。下列变量值均由本机运维人员提供。

| 启动参数 | 环境变量 | 作用 |
| --- | --- | --- |
| `--release-dir` | `HOPAXIS_RELEASE_DIR` | 原有独立只读发布根目录。面板不能写入或清理 |
| `--node-package-dir` | `HOPAXIS_NODE_PACKAGE_DIR` | 默认 `auto` 使用内置专用目录。`off` 关闭。自选路径须独立、绝对且首次为空，不得与数据、只读分发或更新目录重叠 |
| `--node-package-sources` | `HOPAXIS_NODE_PACKAGE_SOURCES`，未设时读取 `HOPAXIS_MIRRORS` | 最多 8 个经本机明确授权的 HTTPS 镜像根地址，逗号分隔。可使用内网地址 |
| `--allow-official-packages` | `HOPAXIS_ALLOW_OFFICIAL_PACKAGES=1` | 常规在线正式版默认允许手动获取节点包。指定镜像的部署如需额外授权，可显式启用。用 `--allow-official-packages=false` 或 `HOPAXIS_ALLOW_OFFICIAL_PACKAGES=0` 禁止。`HOPAXIS_MIRROR_ONLY=1` 优先 |
| 无 | `HOPAXIS_NODE_PACKAGE_CA_FILE` | 可选的镜像私有 CA 证书 PEM 绝对路径，普通文件不超过 1 MiB。仅供控制器核验镜像 |
| 无 | `HOPAXIS_SUMS_SHA256` | 首次未保存面板配置时，预填当前版本的可信摘要。新版 Docker 安装脚本同时记录 `HOPAXIS_SUMS_VERSION`，面板更新后不会沿用旧版本的摘要 |

指定镜像根目录即授予控制器访问该确切 HTTPS 路径下的固定版本和安装文件的权限。只授权本机运维方控制 DNS 和证书的站点。控制器不使用环境代理、鉴权头和 Cookie，镜像重定向一律拒绝。正式版官方直连仅允许固定发布目录和限定的 GitHub HTTPS 发布资源主机。源地址权限、CA 文件和缓存目录均不能通过数据库恢复或远程请求新增。

### 内置 CA 的同源临时信任

通过可信管理员会话打开向导，文件来源保留「自动」。当控制器使用内置证书并从自己的只读分发目录或已核验缓存提供文件时，向导可将控制器的 **公开 CA 证书** 随命令交给新机。首次安装无需提前把这份 CA 写入系统信任库。命令不含 CA 私钥、Node 私钥或登记令牌。

- 控制器先验证内置证书链、有效期，以及公告地址 `--advertise` 中的主机名或 IP 是否在证书 SAN 内。未设置公告地址时检查当前面板的 HTTPS 主机。验证失败或使用自备 TLS 证书时，不会提供内置 CA。
- 下载地址必须与上述控制器 HTTPS 地址同源，即协议、主机和有效端口都相同。仅路径不同不影响同源。若经 SSH 隧道从本机回环打开面板，仍须配置目标机能访问且证书覆盖的公告地址，不能把浏览器的回环地址直接当作新机地址。
- 优先使用外部镜像时，若备用地址是同源的 `/releases` 或 `/node-packages/<digest>`（可带已保存的下载基路径），且控制器已核验同一版本、摘要、架构和部署内容，仍可临时携带内置 CA。若候选列表还包含同源但未获准的其他路径，则本次命令不携带内置 CA。
- 引导程序把公开证书写入权限受限的临时工作目录。curl 或 GNU wget 仅对该控制器同源请求使用这份证书，包括同源进度提示。下游安装器也按请求地址选择 CA。退出时清理临时证书，不修改系统信任库。其他域名、同一主机的其他端口、外部镜像与官方站点均不继承此信任。
- 在「下载证书和高级选项」中勾选「仅使用系统信任库或指定的下载 CA」，或提供「目标机上的下载站 CA 文件」，即可停用本次内置 CA 携带。外部镜像使用系统信任库或已通过独立渠道预置的 `HOPAXIS_CA_FILE`。控制器向镜像预取时使用的 `HOPAXIS_NODE_PACKAGE_CA_FILE` 只作用于控制器。
- 离线导入、手工指定镜像和已有外部证书的站点不自动携带内置 CA。下载站 HTTPS 验证、发布清单 SHA-256 与 Node 登记时核对的控制器 SPKI 指纹是三项独立检查。出现名称不符时，应修正可达地址或证书，不能关闭 TLS 校验。

## 手动设置镜像和复用文件

1. 从可信发布记录或独立核验的签名清单取得 **SHA256SUMS 文件本身** 的 SHA-256。不要直接相信待测站点同时给出的文件和摘要。开发版固定为 `dev`，正式版使用 `v2.x.y`。
2. 在「分发设置 → 高级设置」保存版本、摘要和镜像顺序。备用下载地址可选，只填 HTTPS 前缀，控制器自动追加公开分发路径。未指定下载基地址或保存的回环地址不适用时，向导可使用有效的面板公告地址、当前 HTTPS 地址或本次直连的管理地址。
3. 选择「测试下载源」可逐站下载并完整核验所选文件，不写入缓存。此结果只证明控制器侧当时的可达性。若需让多台国内节点只访问控制器，选择「准备节点安装包」，默认优先使用控制器缓存。
4. 选择目标架构及原生、外置 Realm 和 GOST 或 Docker。核对预览的公开范围、许可证与来源后提交。上传或预取完成后，确认目标架构显示「可用」。在节点接入向导核对实际下载地址。
5. 重新准备同版同摘要时先核验并复用缓存，缺失部分按镜像顺序获取。每份文件必须匹配同一清单。支持 HTTP Range 断点续传，回复范围异常时重新下载。下载中断可重试，停止或重启不会把半成品当作可用文件。

单个下载连接超时 8 秒，等待响应头最多 15 秒，清单/小文件检测超时 25 秒，单个大文件每次尝试最多 4 分钟，后台任务总时限 30 分钟。控制器文件服务并发上限 8。预取过程中只有所选、已验证的公开安装文件可见，未完成的数据在私有暂存区。缓存最多 64 份清单，按摘要和版本隔离，同一摘要只绑定一个版本。管理员按指定版本和摘要清理缓存及暂存文件，不影响已安装节点。原安装命令、CDN 或代理的已有缓存可能仍有效，部署方应自行管理下游缓存策略。

### 从已有发布文件导入

本机只读分发目录沿用原命令。示例中的变量由运维人员先从可信渠道确认。

```sh
hopaxis mirror prepare --from "$DIST" --to "$RELEASE_DIR" \
  --version "$VERSION" --sha256 "$SUMS_SHA256"
```

面板「离线导入」支持同时选取一组同级文件，或单个 ZIP。可在可信管理机的发布目录中打包一个原生 amd64 节点所需文件。

```sh
zip node-linux-amd64.zip SHA256SUMS join-node.sh install.sh \
  hopaxis-node.service hopaxis-linux-amd64
```

| 部署内容 | 必需的同级文件 |
| --- | --- |
| 所有安装方式 | 原始 `SHA256SUMS`、`join-node.sh` |
| Linux 原生 | `install.sh`、`hopaxis-node.service`、`hopaxis-linux-<arch>` |
| 外置驱动 | 优先 `hopaxis-drivers-linux-<arch>.tar.gz`，清单含 `hopaxis-drivers.json` 时也需携带该文件。旧清单回退到完整 `hopaxis-dev-linux.tar.gz` 或 `hopaxis-offline-linux.tar.gz` |
| Docker 和 Compose | `load-image.sh`、`hopaxis-docker-linux-<arch>.tar.gz` |

ZIP 限 4 GiB、512 个同级普通文件。只读取所选制品，拒绝子目录、链接和重名项。原始发布包内的 Linux 离线归档作为旧版驱动载体，单独上传该归档不能替代外层受信清单和入口脚本。旧开发版清单中的 `PREVIEW.html` 可保留，不会作为安装文件发布。清单缺少 `join-node.sh` 时需准备支持一键接入的发布版本。驱动与镜像的再分发须遵守所附许可。

## 管理 API

以下相对路径统一以 `/api/v2/node-packages` 开头。仅控制器管理员浏览器会话可访问，普通 API 密钥和子账号没有权限。写入使用同源 JSON 请求，禁止提交任意主机路径。

| 请求 | 语义 |
| --- | --- |
| `GET /`（不带末尾斜杠） | 读取 `panel_version`、`following`、`known_pins`、`settings`、`review`、`sources`、`releases`、`capabilities`、`cache`、最近一次 `job` 与 `warnings` |
| `POST /settings` | 提交 `{review,choice}` 或原有的 `{review,settings}`，两者不能混用。返回新的 `review`，仅影响后续任务 |
| `POST /preview` | 预览 `prepare`、`import`、`test`、`verify` 或 `clean`，返回 `approval`、`job` 和 `settings` |
| `POST /jobs` | 原样携带预览请求并增加 `approval`。凭据限原会话、原范围、单次使用、10 分钟有效 |
| `GET /jobs/{id}` | 获取当前任务及分片偏移、已复用数量、进度和失败记录 |
| `POST /jobs/{id}/chunk` | `{name,offset,data}`，data 为 Base64，解码后每片不超过 2 MiB。仅接受任务选定文件与正确偏移，最后一片自动触发后台核验 |
| `POST /jobs/{id}/cancel`、`POST /jobs/{id}/retry` | 请求体为 `{}`。提交文件时不可取消。清理和已变更授权须重新预览 |

快捷设置中的 `choice` 包含 `source`（`github` 或 `offline`）、`follow_panel` 和 `version`。跟随时由服务端确定版本，固定时填写正式版号。例如 `{"review":"<当前 review>","choice":{"source":"github","follow_panel":true}}`。自建镜像和备用地址继续使用完整 `settings`。

准备、检测或导入的地址和版本取自当前设置。只有来源为 GitHub 直连且未指定镜像时，`prepare` 与 `test` 可省略设置中的摘要，任务启动后从固定的同版仓库记录取得摘要。离线导入优先采用已保存的可信摘要或 `known_pins`，都没有时可在导入请求传 `digest`，传入值与已知记录不一致将被拒绝。自建镜像须先核对摘要。导入多文件时增加原始清单 Base64 字段 `manifest` 及 `files` 数组，每项包含 `name` 和 `size`。单 ZIP 使用固定传输名 `bundle.zip`。清理请求另外指定目标 `version` 和 `digest`。

```json
{
  "action": "prepare",
  "review": "<GET 返回的 review>",
  "selection": {
    "architectures": ["amd64", "arm64", "armv7"],
    "native": true,
    "drivers": true,
    "docker": false
  }
}
```

`releases` 的每一条记录包含 `version`、`digest`、`kind`、`files`、`mirror_scripts`、`native`、`drivers`、`docker`、`missing`、`mirrors`、`allow_official`。架构列表仅显示已核验范围。下载 URL 由有序的 `mirrors` 根地址逐个追加 `/<version>/<file>` 得到。新节点仍须验证清单摘要和每份文件。控制器只检查程序散列和 ELF 架构，不在本机执行上传的代码，目标机还须核对版本与运行状态。

不带管理会话的公开下载仅支持 GET 和 HEAD，可使用 Range。每次请求都检查清单和文件名。旧只读分发目录继续支持已列入清单的 SDK、移动端、OpenWrt 等发布制品。缺少合法清单、未列入清单或摘要不符时返回 404。签名文件须为标准 Base64 编码的 Ed25519 签名，签名真实性由客户端使用独立公钥核验。

只读与缓存端点共享 8 个下载名额，同时至多 2 次大文件散列。Linux 与 macOS 对超过 1 MiB 的普通文件最多复用 2 分钟的核验结果，最多 256 条。设备、文件标识、大小、修改时间、状态变更时间或受信摘要发生变化会使其失效。不支持可靠变更时间的文件系统回退到完整校验。SSH 部署和内核维护不复用 HTTP 校验结果。

暂存区、SDK、移动应用、控制器配置、数据库及签名密钥都不会通过可写缓存公开。原有 `GET /api/v2/releases` 和 `/releases/` 保留原只读授权边界。

## 隔离验证

```sh
export GOTOOLCHAIN=go1.26.12 GOPROXY=off
mkdir -p bin/node-packages-qa
export TMPDIR="$PWD/bin/node-packages-qa"
go test -race ./internal/distribution
go test -race ./internal/control -run '^TestNodePackage'
node --test scripts/test_install_controller_ca.mjs
go build -buildvcs=false -o "$TMPDIR/hopaxis" ./cmd/hopaxis
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -buildvcs=false -o "$TMPDIR/hopaxis-linux-amd64" ./cmd/hopaxis
python3 -B scripts/test_node_packages.py --binary "$TMPDIR/hopaxis" \
  --linux "$TMPDIR/hopaxis-linux-amd64" --screenshots "$TMPDIR"
```

浏览器测试使用临时 TLS 控制器和回环镜像，检查重定向拒绝、备用镜像、缓存复用、匿名分段读取、清理、离线导入、移动布局及中英文界面。安装向导还会核对外部镜像优先时同源备用路径使用内置 CA、手填同一路径或选择系统信任库时移除内置 CA。此测试不执行 Linux 安装，不替代新机 systemd、Docker 或真实心跳验收。

如需使用现有实包的完整清单，指定 `--linux "$TRUSTED_DEV_DIRECTORY/hopaxis-linux-amd64" --sha256 "$APPROVED_MANIFEST_SHA256"`。测试从同目录取得安装脚本和服务文件，保留与生产交付相同的清单字节。回环镜像只提供所选 amd64 原生安装所需的文件。

### 用单一控制器出口验证全新 Linux 主机

在已准备好的[隔离 Linux 实验室](linux-node-lab.md)运行下列命令。使用经独立审批的 dev 发布目录、清单摘要和配套控制器程序，测试不会连接任何现有生产服务。

```sh
python3 -B scripts/lab_linux/cache_journey.py \
  --packages "$TRUSTED_DEV_DIRECTORY" \
  --sha256 "$APPROVED_MANIFEST_SHA256" \
  --binary "$TEST_CONTROLLER" \
  --mode native --mode drivers --mode docker --mode compose --mode fallback
```

测试从空的控制器缓存开始，不配置只读发布目录。浏览器在真实面板授权下载，临时 HTTPS 上游只允许所选架构和组件。关闭上游后再次准备，确认全部文件复用。每个场景重新创建一台无默认路由的 Debian ARM64 来宾，只开放控制器 HTTPS 端口，测试入口也仅绑定宿主回环。默认控制器端口为 19480，临时上游为 19481，业务回显入口为 33232。

`fallback` 场景使用控制器内置 CA，来宾不预装任何实验 CA。来宾上的回环端口仅转到该控制器，模拟另一 HTTPS 来源。两个来源使用同一张覆盖两端地址的证书、同一份清单和文件。测试先独立验证首选站点有能力正常提供文件，再确认安装器逐项拒绝该来源的私有证书，随后只在备用的控制器地址使用临时 CA。安装后再次核对系统信任库未改变、临时证书已清理。

测试直接使用浏览器剪贴板命令和远程 SSH 终端，在核对指纹并确认关闭回显后才输入新签发的令牌。它比较控制器认证心跳、驱动、服务自启或容器安全属性，并对 65,536 字节随机 TCP 数据做逐字节回显检查。

证据保存在 `bin/node-linux-lab/evidence/cache-<mode>/`。其中 `result.json` 区分上游预取请求、原始安装器上报的公开下载路径，以及完成安装后在同一来宾执行的匿名 HTTPS 下载摘要复核。每份结果都包含发布清单摘要和测试通过状态。这里只记录公开路径，不保存终端原文、登录凭据或令牌。缓存目录中用于驱动兼容性展示的 `hopaxis-drivers.json` 由控制器核验，普通 Node 安装只需下载与本机架构一致的驱动归档。
