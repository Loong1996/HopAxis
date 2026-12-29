# 插件商店与 BBR 参数方案

在「系统运维 → 插件商店」操作。仅主管理员会话可访问，读写 API 密钥都没有权限。商店只接收声明式 JSON，默认离线。即使启用签名目录，控制器也只获取清单，不下载或加载插件代码，不执行外部命令，不把清单当作 HTML。Node 只接收内置白名单动作和受限参数。

## 从节点读取参数

1. 核对内置「BBR 参数管理」的来源、版本、允许动作与 SHA-256，点击「安装」。安装后启用，首次检查仍需手动提交。
2. 选择「检查网络参数」，指定在线、版本同步且具备 `plugins-v1` 能力的节点。在「任务回执」查看当前拥塞控制算法、默认队列和可用算法。节点离线或尚未升级时不可选。
3. 选择「核对并保存方案」，在 `bbr`、`cubic`、`reno` 中选一种算法，队列可选 `fq`、`fq_codel`。节点确认目标算法出现在可用列表后，控制器才会替换该插件在这台节点的方案。缺少参数文件、读取失败或算法不可用时，旧方案保留。队列只检查取值，实际支持情况需要另行确认。
4. 在「参数方案」查看或清除目标值。清除方案不会改变节点参数。当前值以最近一次成功检查的回执为准。

**默认只读。** 检查和保存方案只读取 Node 可见的 `/proc/sys` 下的 `net/ipv4/tcp_congestion_control`、`net/ipv4/tcp_available_congestion_control` 和 `net/core/default_qdisc`。只有内置 BBR 插件 1.1.0 提供独立的应用与恢复动作。旧版 1.0.0 需手动升级并重新保存方案。

## 在已授权的 Linux 节点上应用与恢复

1. 由节点运维人员在 **Node 进程** 的本机启动环境中明确设置 `HOPAXIS_ALLOW_BBR=1`，并重启该进程。控制器无法远程开启此权限。未设置、其他值、非 Linux、任一参数文件不可写时均只读。具备权限的节点上报 `bbr-write-v1`，实际写入前会再次检查。容器中只以进程可见的参数和权限为准。
2. 确认影响范围。变更只针对节点当前可见的内核运行参数，可能影响共用网络命名空间的其他服务。只允许已在可用列表中的 `bbr`、`cubic`、`reno` 和固定队列 `fq`、`fq_codel`。当前值或恢复值超出范围时拒绝写入，避免无法回退。不执行外部命令，不主动加载模块，不接受任意路径或参数名。
3. 核对并保存方案，或对已保存方案的节点重新「检查网络参数」。在 5 分钟内选择「应用到节点」，选择目标节点并「预览变更」。核对当前值和目标值，输入完整节点 ID，再确认应用。确认只在本次管理员会话有效，最长 90 秒。节点当前值已改变、确认过期或更换节点身份时需要重新检查。
4. 在「任务回执」查看写后读回的实测值和保留的原参数。变更任务有效期 1 分钟。超时只表示没有及时收到回执，先重新检查当前值，再决定是否重试。
5. 需要撤销时，先检查该节点，再选择「恢复原参数」并同样完成预览和二次确认。恢复只使用该节点本地保存的原值。恢复成功后清除活动备份。关闭本机授权前如需恢复，请先完成恢复。

### 持久化与失败处理

- 控制器保存方案、任务、审计记录和短期检查结果。Node 在本地数据目录的 SQLite 中先保存首次变更前的算法和队列，再执行写入。连续应用保留同一份原值，直到成功恢复。请保管节点数据目录，控制器备份不能替代本机恢复记录。
- 只修改 `tcp_congestion_control` 和 `default_qdisc` 的运行值，不写系统启动配置。Node 进程重启不会自动重放或撤销参数。操作系统重启后的实际值由系统决定，请重新检查。
- 写入、读回核验或保存成功回执失败时，Node 会尝试回到**本次操作前**的值并核验。补偿未确认或进程中断时，会保留原参数和未完成标记，拒绝继续应用。先重新检查，再由管理员确认恢复。若恢复算法不再可用、系统拒绝写入或参数值异常，请交由节点运维人员核查。
- 清除方案、停用、卸载和升级都不会自动回写节点。待确认结果的写入任务会暂时阻止这些操作。已卸载时需重新安装、启用并检查原节点，才能使用其本地恢复记录。

## 只读面板插件

随附的 [IX 值班看板](../plugins/ix-operations.json) 在一页汇总节点异常、中转引用、实时速率、当天入口流量与最近作业。可从「插件商店 → 导入清单」选择该文件，填写自定义来源和可信的原始文件 SHA-256。本版示例的摘要为 `a8d076557d512bdec2e486d39e860c76b4ffb2dbf3f5921f11fd7c148a8757a2`。核对后安装，选择「打开面板」。也可通过下方签名目录分发和升级。停用或卸载后无法再打开。

开发自己的面板时可复制示例，保留 `actions: []`，在 `widgets` 数组中按顺序选择 `nodes.health`、`nodes.throughput`、`routes.ix`、`routes.disabled`、`traffic.entries`、`jobs.recent`。同一标识不能重复。组件读取主管理员已有控制台快照，不外发业务数据，也不加载外部脚本。额外的节点动作仍需单独声明并经管理员授权。只有面板且不请求节点动作时，无需更新 Node。

## 搜索和升级

在「商店」按来源和状态筛选。搜索框同时匹配插件名称、说明、ID、版本、来源和动作，空格分隔的关键词需全部匹配，英文字母不分大小写。筛选仅查询控制器已有的记录。「可升级」列出已安装且商店提供了新版本的插件。点「核对清单与摘要」查看版本、摘要、来源与动作的增减。升级须另行确认。

## 旧版离线清单（固定摘要）

请从独立可信渠道取得清单原文的 SHA-256。摘要只证明内容与已知值一致，来源标识由管理员填写，不能证明作者身份。不要把来历不明的文件与同一来源临时计算的摘要当作可信发布。

在「导入清单」填写来源标识、选择 UTF-8 无 BOM 的 JSON 文件并输入 64 位十六进制摘要。大小上限为 8192 字节，空格、换行和末尾换行都参与校验。离线和远程来源合计保留最多 100 个插件。内置来源 `hopaxis` 和插件标识 `bbr` 受保护。已配置公钥或已有成功验签记录的来源不接受这种导入方式，请使用下方的「导入签名包」。

仓库内有两份演示清单。可将来源都填为 `example`，先导入第一份并安装，再导入第二份，核对新增的读取权限后手动升级。

| 清单 | 固定 SHA-256 |
| --- | --- |
| [节点平台 1.0.0](../plugins/node-info.json) | `cb641ff195fd979e69b7f9588e6c203cce8990eb0b14a1d5e14678a5b3c0d448` |
| [节点平台与 TCP 检查 1.1.0](../plugins/node-info-v2.json) | `9095c9111d3d46ebe01ab1abf68f7cf5e80ec0e84e316ee7198f7b1b1d7f5ac2` |

清单有五个必填字段 `id`、`name`、`version`、`description` 和 `actions`，可选 `widgets`。不接受重复或未知字段。插件 `id` 和来源标识都须匹配 `^[a-z][a-z0-9-]{0,47}$`。`version` 为三段十进制整数，各段最多六位，无多余前导零。`name` 和 `description` 为可打印文本，分别最多 96 和 512 字节。`actions` 和 `widgets` 分别列出动作和面板组件，各自不可重复。两者至少有一项内容。只读面板可将 `actions` 设为 `[]`。

| 动作 | 作用 |
| --- | --- |
| `node.info` | 读取节点操作系统和处理器架构 |
| `bbr.inspect` | 读取拥塞控制和默认队列信息 |
| `bbr.plan` | 检查参数并在成功回执后保存控制器方案 |
| `bbr.apply` | 仅内置清单可用，二次确认后应用已保存方案 |
| `bbr.restore` | 仅内置清单可用，二次确认后恢复本机原值 |

已有标识只接受原来源的更高版本。导入新版本不会自动替换已安装版本。停用保留方案，升级保留启停状态并清除旧方案，卸载清除方案并保留商店记录。这三项都会取消待处理的只读任务。卸载后可移除离线来源。历史记录继续保留，撤销节点身份或删除节点会使其待处理任务失效，并清除对应方案。

## 配置多个签名来源

在控制器进程的本机启动环境中设置 `HOPAXIS_PLUGIN_CATALOGS`，然后重启该进程。示例中 `cn` 使用自管的国内 HTTPS 静态站或对象存储，`lab` 只接收离线签名包。示例域名和公钥为占位值，需替换为你方可访问的地址和从独立可信渠道核对过的 **Ed25519 原始公钥**（32 字节，64 位十六进制）。

```sh
export HOPAXIS_PLUGIN_CATALOGS='[
  {"source":"cn","url":"https://plugins.example.invalid/catalog.json","key":"<国内发布方公钥>"},
  {"source":"lab","key":"<离线发布方公钥>"}
]'
```

- JSON 数组上限 64 KiB。每项只接受 `source`、`key` 和可选的 `url`。来源标识遵循离线标识规则且不可重复。**省略** `url` 表示该来源只能验签文件，空字符串无效。
- 下方旧版单源三项配置可继续单独使用，也可以与数组并用。若使用，三项必须齐全，计入 **最多 16 个来源**。请勿在两处重复配置同一来源。任一项无效时，商店会显示错误，整组签名源暂停使用，已导入和已安装记录保留。
- 国内镜像可直接分发原始签名包。把同一发布方的 `url` 改为自管镜像地址，保持来源 ID、公钥及签名内容不变，继续沿用原修订号记录。独立发布方应各用自己的来源 ID 和公钥。不会自动访问公共镜像，也不会切换到其他来源重试。
- 地址必须使用 HTTPS，不含凭据、查询参数或片段。控制器直接连接该主机，按系统信任库检查 TLS 证书，拒绝重定向，超时 10 秒，响应上限 2 MiB。地址和公钥都不能通过控制台或下载内容改写。请只指定允许控制器访问的主机，包括内网部署时的目标。

旧版单源示例可按需保留。与上方示例并用时，需先去掉数组中的同名 `lab` 项。

```sh
export HOPAXIS_PLUGIN_CATALOG_URL='https://catalog.example.invalid/catalog.json'
export HOPAXIS_PLUGIN_CATALOG_SOURCE='lab'
export HOPAXIS_PLUGIN_CATALOG_KEY='<替换为发布方公钥的十六进制值>'
```

### 手动刷新和离线签名包

1. 启动、打开商店、「刷新本地」和搜索都只读本地记录。没有定时拉取。可从「来源」选定发布方，尚未导入过的受信源也会列出。超过两个来源时还可展开「受信签名源」查看全部。
2. **在线刷新**　在对应来源点击「刷新远程目录」，核对来源、主机和公钥的 SHA-256 指纹，再确认「获取并验签」。仅此操作触发控制器向这个来源发起 GET。同一来源的并发刷新会被拒绝。
3. **离线导入**　在对应来源点击「导入签名包」，核对指纹并选择发布方提供的单个 `catalog.json`（UTF-8，最多 2 MiB）。控制器用本机固定的公钥验签，不需要访问发布方，也不接受文件提供的密钥。点击「验签并预览」查看修订号、载荷摘要、各项版本、动作及新增、更新或未变的结果。预览不写入商店或验签记录。确认导入时，控制器会重新验签并按最新记录复查版本。
4. **核对更新**　成功后商店切换到该来源。「事件」保留目录摘要和公钥指纹。「已验签」表示该来源和摘要曾通过验签，详情显示当时的修订号和指纹（旧记录可能没有此信息）。安装或升级需要再次确认。所有签名包仍须通过动作白名单，不能替换内置 BBR 或申请写入权限。刷新和导入都不会自动安装、启用、升级或下发任务。

更换发布密钥时，在本机重新核对并替换公钥，保持来源标识和修订号连续。换钥不会自动复核旧清单，建议重新导入由新密钥签名的全量目录。移除对应配置并重启会关闭该来源的刷新和签名包导入，已导入清单、安装快照和防回退记录保留。

### 在发布方本机制作目录

以下示例使用 OpenSSL 3 或更高版本及 Python 3，在仓库根目录运行。只在首次发布时生成密钥，使用独立的私有目录，妥善保管私钥。两行输出依次为配置用公钥和界面核对用指纹。

```sh
umask 077
sign_dir="$(mktemp -d "$HOME/hopaxis-signing.XXXXXXXX")"
openssl genpkey -algorithm ED25519 -out "$sign_dir/key.pem"
openssl pkey -in "$sign_dir/key.pem" -pubout -outform DER -out "$sign_dir/public.der"
python3 -c 'import hashlib, pathlib, sys
key = pathlib.Path(sys.argv[1]).read_bytes()[-32:]
print(key.hex())
print(hashlib.sha256(key).hexdigest())' "$sign_dir/public.der"
```

在同一终端中制作第一版目录。示例使用来源 `lab`，请确保 `source` 与控制器固定的标识一致。后续发布时将 `sign_dir` 指向已保存的密钥目录，递增修订号，并替换清单文件，例如改用 `2 plugins/node-info-v2.json`。末尾可列出多份不同标识的清单。

```sh
python3 -c 'import hashlib, json, pathlib, sys
packages = []
for name in sys.argv[3:]:
    raw = pathlib.Path(name).read_bytes()
    packages.append(dict(manifest=raw.decode("utf-8"), sha256=hashlib.sha256(raw).hexdigest()))
payload = dict(format="hopaxis.plugins.v1", source="lab", revision=int(sys.argv[2]), packages=packages)
pathlib.Path(sys.argv[1]).write_bytes(json.dumps(payload, ensure_ascii=False).encode("utf-8"))' "$sign_dir/payload.json" 1 plugins/node-info.json
openssl pkeyutl -sign -rawin -inkey "$sign_dir/key.pem" -in "$sign_dir/payload.json" -out "$sign_dir/signature.bin"
python3 -c 'import base64, json, pathlib, sys
root = pathlib.Path(sys.argv[1])
def encode(name):
    return base64.b64encode((root / name).read_bytes()).decode("ascii")
(root / "catalog.json").write_text(json.dumps(dict(payload=encode("payload.json"), signature=encode("signature.bin"))))' "$sign_dir"
printf '%s\n' "$sign_dir/catalog.json"
```

**只发布最后打印的 `catalog.json` 文件**。同一文件可放到 HTTPS 静态站，也可直接离线交付。只打包一个插件时保留 `packages` 数组并提供一份清单即可。不要上传整个目录或将私钥交给控制器。签名覆盖解码后的 `payload` 原始字节，外层 `payload` 与 `signature` 均使用标准 Base64。字段名大小写固定，不允许扩展或重复字段。

### 增量与回退规则

- 在线刷新和离线签名包共用同一套记录。不同来源各自维护修订号。同一来源的 `revision` 取 1 至 9007199254740991 的整数。低于本地记录或同号但载荷字节不同均拒绝。相同内容可重复刷新。首次获取前没有历史基准，请独立核对发布方的最新修订号。恢复旧数据库也会恢复当时的版本记录。
- 每份目录包含 1 至 100 个不同插件。可发布全量或部分清单，未列出的条目保留。客户端不自动补取错过的增量，建议常规发布使用全量目录。未变条目跳过，变更须保持来源且提升插件版本。签名、摘要、白名单、版本或容量任一检查失败，整批不生效。
- 首次合并已有离线条目时须同源，且内容相同或版本更高。每个插件 ID 只保留一个来源。首次通过验签后，ID 与来源绑定。即使摘要相同或版本更高，其他来源也不能占用这个 ID。发生冲突时拒绝整个目录，需由发布方改用独立的插件 ID。卸载后移除商店清单仍保留其版本记录，刷新包含该插件的有效目录可重新加入。不能通过移除、切换来源或离线导入绕过回退检查。

## 管理接口与审计

沿用控制台会话及同源保护。下表省略前缀 `/api/v2`，写请求使用 `application/json`。

| 接口 | 请求和结果 |
| --- | --- |
| `GET /plugins` | 返回商店与安装快照 `items`、方案 `plans`、最近各 100 条任务 `jobs` 和审计事件 `events` |
| `GET /plugins/remote` | `sources` 按配置顺序列出来源、HTTPS 主机（仅离线时省略）、公钥指纹及上次成功验签记录 `last`。`packages` 按插件 ID 保存验签版本记录。单源时保留顶层 `source`、`host`、`fingerprint` 和 `last` |
| `POST /plugins/remote/refresh` | `{"source":"cn"}`，仅单源时可继续发送 `{}`。返回 `revision`、`changed` 和 `unchanged`。未指定有效在线来源、同源并发刷新或版本冲突返回 409，获取或校验失败返回 502 |
| `POST /plugins/remote/check` | `source` 和 `bundle`（整个签名包的 JSON 原文字符串）。仅预检，返回来源、修订号、摘要、指纹、变动计数及 `items`，每项 `change` 为 `add`、`update` 或 `unchanged` |
| `POST /plugins/remote/import` | 与预检提交同一请求体，重新校验并原子导入。预检和导入均拒绝不可信来源或版本冲突（409）、无效签名包（422） |
| `POST /plugins/sources` | `source`、`sha256`（小写）、`manifest`（JSON 文件原文字符串） |
| `POST /plugins/manage` | `id`、`sha256`、`operation`，建议附上 `source` 核对来源。安装、升级、移除来源分别为 `install`、`upgrade`、`remove`，使用商店摘要。启用、停用、卸载为 `enable`、`disable`、`uninstall`，使用已安装摘要。`clear` 清除方案，另传 `node` |
| `POST /plugins/prepare` | `id`、已安装的 `sha256`、`node`、`action`（应用或恢复）。返回 `current`、`target`、一次性 `confirmation` 和到期时间 `expires`（Unix 秒）。这一步不创建写入任务 |
| `POST /plugins/actions` | `id`、已安装的 `sha256`、`node`、`action`。保存方案须附 `"target":{"algorithm":"bbr","qdisc":"fq"}` 等合法组合。应用或恢复须附预览返回的 `target` 和 `confirmation`，以及管理员输入的 `confirm_node` |

同一节点最多一个待处理插件任务。只读任务有效期五分钟。节点通过既有双向 TLS 管理连接取任务，先持久化回执，再重复上报至确认。控制器按节点身份、任务标识、动作及安装摘要核对，重复或失效回执不会再保存方案。「事件」记录导入、生命周期变更、变更预览、任务提交和结果。可在「任务回执」查看失败原因。

开发者可运行 `go test -p 2 -race ./internal/plugins ./internal/node ./internal/control -run Plugin -count=1`。变更测试只使用隔离临时目录中的模拟 procfs、临时 SQLite 和进程内请求，不访问宿主网络参数。
