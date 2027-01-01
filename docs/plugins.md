# 功能插件与 BBR 参数方案

[连接审计](connection-audit.md)由本机提供，默认未安装。安装后在审计中心选择节点、存储位置及保留期，再单独启用。它独立于管理员操作日志，卸载不会清除历史记录。


在「应用中心 → 功能插件」操作。仅主管理员会话可访问，读写 API 密钥都没有权限。商店只处理声明式 JSON，也支持传输它的单文件 ZIP 和 TGZ，默认离线。即使启用签名目录，控制器也只获取清单，不下载或加载插件代码，不执行外部命令，不把清单当作 HTML。Node 只接收内置白名单动作和受限参数。

新增操作权限与随附插件详见[受控插件与限权操作](next-plugins.md)。

## 内置 BBR 参数管理

新版节点支持在「BBR 参数管理」点击「一键开启 BBR」，选择原生或 Docker 节点，预览并确认宿主机的 `bbr + fq` 变更。默认勾选开机持久化，可取消。自动检查和预览不会改动内核，也不会覆盖手动保存的调参方案。手动方案仍可配置 TCP 收发缓冲、MTU 探测、TCP Fast Open 和保活等参数。

Linux 节点的 `HOPAXIS_ALLOW_BBR` 和 `HOPAXIS_ALLOW_BBR_PERSIST` 缺省均为 `1`。设为 `0` 可分别禁止全部写入或仅禁止启动文件操作。新接入的 Docker 节点使用宿主机辅助服务，旧部署须先在宿主机接入。应用和恢复都要单独确认文件操作。清除方案或卸载不会还原节点。

请参阅 [BBR 参数范围、冲突检查和恢复步骤](bbr.md)。已安装的 1.0.0、1.1.0 清单继续按原摘要验证。推荐先升级节点，再手动升级内置插件并重新保存方案。

## 只读面板插件

随附的 [IX 值班看板](../plugins/ix-operations.json) 在一页汇总节点异常、中转引用、实时速率、当天入口流量与最近作业。可从「功能插件 → 导入清单」选择该文件，填写自定义来源和可信的原始文件 SHA-256。本版示例的摘要为 `a8d076557d512bdec2e486d39e860c76b4ffb2dbf3f5921f11fd7c148a8757a2`。核对后安装，选择「打开面板」。也可通过下方签名目录分发和升级。停用或卸载后无法再打开。

开发自己的面板时可复制示例，保留 `actions: []`，在 `widgets` 数组中按顺序选择 `nodes.health`、`nodes.throughput`、`routes.ix`、`routes.disabled`、`traffic.entries`、`jobs.recent`。同一标识不能重复。组件读取主管理员已有控制台快照，不外发业务数据，也不加载外部脚本。额外的节点动作仍需单独声明并经管理员授权。只有面板且不请求节点动作时，无需更新 Node。

## 试用设置、数据资源和多页面

[运维交接簿 1.0.0](../plugins/handover.json) 和 [1.1.0](../plugins/handover-v2.json) 都是单文件 JSON 离线包，来源固定为 `example`。它们不声明节点动作。请使用独立可信渠道核对发布文件，仓库内示例的完整文件摘要如下。

| 离线包 | SHA-256 |
| --- | --- |
| `handover.json` | `3db5f940ae6054919f47e1d8eadf2b5b445f16f437f517ed80fff0527a210b49` |
| `handover-v2.json` | `50b166421662cc08d88ccc9395c9be8edd67bcd982d8ff0c8a8e35f2aefdd3cd` |

1. 在「导入清单」填写 `example`，选择第一版和对应的 SHA-256。若此来源已配置公钥，请按下文制作签名包。安装之前展开「离线包说明和初始数据」，核对预置交接事项、字段、页面、扩展入口和动作。
2. 安装后打开「插件设置」，选择班次并填写组别。在「数据资源」新增、编辑或删除一条交班事项。「打开页面」可切换当班情况与交接记录。也可直接从商店或任务回执上方的「插件页面」进入对应页。复核间隔只展示给值班人员，不启动后台任务。
3. 导入 1.1.0。它要求安装并启用来源同为 `example`、版本在 1.0.0 至 1.9.9 的 [节点平台](../plugins/node-info.json)。请独立核对其读取权限。未满足依赖时，商店给出原因，原安装版本继续可用。升级后原班次和交班事项保留，新增的交接岗位取默认值。
4. 停用后入口消失，运行数据接口暂停服务。卸载默认保留设置和资源，重新安装时恢复。如要删除，卸载时勾选「同时清理设置和资源记录」，或卸载后单独点击「清理数据」。移除商店清单前须处理保留数据。清理只影响控制器当前保存的插件数据，已制作的备份、审计、来源绑定及防回退记录不受影响。

**不要用插件保存凭证。** 设置和资源按来源及插件 ID 隔离，作为普通业务数据保存在控制器数据库中。插件的安装快照、设置、记录不会作为节点参数发送。商店展示包内的初始数据及当前数据数量，管理员另行打开运行页面才能读取当前值。清空一个集合后，升级和保留数据重装都不会重新加入示例记录。清理后再安装会从包内默认值和初始记录开始。

### 声明与限制

普通清单可以直接声明下表字段。需要附带说明和初始数据时，使用 `hopaxis.plugin.v1` 外层对象，大小上限 32 KiB，内层 `manifest` 仍限 8 KiB。五个外层字段都必填。来源须和导入来源或签名目录一致，`guide` 为 1 至 12 段纯文本，每段最多 512 字节，`data` 允许空数组。每个数据集的 `resource` 只能指向一个已声明的集合，同一集合只能出现一次。直接对**整个文件原文**计算摘要。下文签名制作命令同样可传入此文件，目录格式仍为 `hopaxis.plugins.v1`。

```json
{
  "format": "hopaxis.plugin.v1",
  "source": "example",
  "manifest": {
    "id": "notes",
    "name": "交班事项",
    "version": "1.0.0",
    "description": "记录需要接班人员复核的事项。",
    "actions": [],
    "resources": [{"key":"todo","label":"待办","limit":10}],
    "pages": [{"key":"desk","title":"交班","resources":["todo"]}],
    "extensions": [{"point":"jobs","page":"desk"}]
  },
  "guide": ["每条待办使用独立的短标识。"],
  "data": [{"resource":"todo","records":[{"key":"review","value":"复核最近的失败作业。"}]}]
}
```

| 清单字段 | 约束 |
| --- | --- |
| `settings` | 最多 16 项。每项必填 `key`、`label`、`type`、`default`。支持 `boolean`、`text`（最多 192 字节）、`integer`（须提供 `min` 与 `max`，范围在 ±1000000 内）、`select`（须提供 2 至 12 个互异的 `options`，每个最多 64 字节）。默认值须符合类型和范围 |
| `resources` | 最多 4 个集合。各有 `key`、`label` 和 1 至 32 的 `limit`。记录由集合内唯一的 `key` 和最多 512 字节的 `value` 组成。仅允许增删改查本插件已声明的集合 |
| `pages` | 最多 6 页。每页有 `key`、`title`，并从 `widgets`、`settings`、`resources`、`assets`、`operations` 中选用至少一个条目。组件从只读面板白名单中选择，设置和资源只引用本插件已声明的键，每个列表内不可重复 |
| `extensions` | 每个 `point` 可绑定一个已声明的 `page`。固定入口为商店 `store`、参数方案 `plans`、任务回执 `jobs` 和事件 `events`。入口只打开插件页面 |
| `requires` | 最多 8 个插件依赖，每项提供 `source`、`id`、`min_version` 和可选的 `max_version`。范围包含两端。每个依赖 ID 只能出现一次 |
| `min_controller` | 可选的控制器最低版本，例如 `"2.1.0"`。运行版本缺失或为 `dev` 时无法证明满足最低版本，带此约束的插件不可用 |

各组 `key` 使用和插件 ID 相同的标识规则，组内唯一。标签和页标题最多 96 字节。新增纯文本字段非空，不允许控制字符、尖括号和 `://`。对象字段名区分大小写，拒绝重复键、未知字段及 `null`。清单不接受额外文件、脚本、HTML 模板、回调 URL、自定义接口或自定义节点命令。页面由控制台固定组件渲染，不运行包内代码。

### 兼容性检查

- 安装、升级、启用时检查控制器和依赖链。只认可**已安装且启用**的同来源对应版本，拒绝循环依赖。商店的新版本不会自动满足依赖。依赖不授予调用其他插件动作或读取其数据的权限。要停用被依赖项，先停用使用它的插件。要卸载被依赖项，先卸载使用它的插件。升级不得违反其他已安装插件的版本范围。
- 升级及保留数据重装按键保留原设置和记录，新增设置采用默认值，新增集合才加载对应初始数据。已有设置被删除、改变类型、取值超出新范围，或已有集合被删除、记录数超过新容量时，控制器拒绝变更。原安装和数据保持不变。可先修改旧值、精简记录，或等待兼容版本。确需从头开始时，先自行留存必要数据，再卸载并清理。
- 所有来源的插件在移除商店清单后仍保留来源、版本和摘要记录，只允许原来源恢复相同内容或提供更高版本。签名来源还须通过下文的签名和目录修订号检查。签名配置解析失败时，固定摘要导入一同暂停，以免误将受信来源作为普通来源导入。

## 搜索和升级

在「商店」按来源和状态筛选。搜索框同时匹配插件名称、说明、ID、版本、来源和动作，空格分隔的关键词需全部匹配，英文字母不分大小写。筛选仅查询控制器已有的记录。「可升级」列出已安装且商店提供了新版本的插件。点「核对清单与摘要」查看版本、摘要、来源与动作的增减。升级须另行确认。

## 离线清单（固定摘要）

请从独立可信渠道取得清单原文的 SHA-256。摘要只证明内容与已知值一致，来源标识由管理员填写，不能证明作者身份。不要把来历不明的文件与同一来源临时计算的摘要当作可信发布。

在「导入清单」填写来源标识、选择 UTF-8 无 BOM 的 JSON 文件并输入 64 位十六进制摘要。普通清单上限为 8192 字节，带说明和数据的离线包上限为 32768 字节，空格、换行和末尾换行都参与校验。离线和远程来源合计保留最多 100 个插件。内置来源 `hopaxis` 和插件标识 `bbr` 受保护。已配置公钥或已有成功验签记录的来源不接受这种导入方式，请使用下方的「导入签名包」。

仓库内有两份演示清单。可将来源都填为 `example`，先导入第一份并安装，再导入第二份，核对新增的读取权限后手动升级。

| 清单 | 固定 SHA-256 |
| --- | --- |
| [节点平台 1.0.0](../plugins/node-info.json) | `cb641ff195fd979e69b7f9588e6c203cce8990eb0b14a1d5e14678a5b3c0d448` |
| [节点平台与 TCP 检查 1.1.0](../plugins/node-info-v2.json) | `9095c9111d3d46ebe01ab1abf68f7cf5e80ec0e84e316ee7198f7b1b1d7f5ac2` |

清单有五个必填字段 `id`、`name`、`version`、`description` 和 `actions`，可选 `widgets` 和上文的扩展字段。不接受重复或未知字段。插件 `id` 和来源标识都须匹配 `^[a-z][a-z0-9-]{0,47}$`。`version` 为三段十进制整数，各段最多六位，无多余前导零。`name` 和 `description` 为可打印文本，分别最多 96 和 512 字节。`actions` 和 `widgets` 分别列出动作和面板组件，各自不可重复。动作、组件、页面、设置或资源至少有一项内容。只读面板可将 `actions` 设为 `[]`。

| 动作 | 作用 |
| --- | --- |
| `node.info` | 读取节点操作系统和处理器架构 |
| `bbr.inspect` | 读取拥塞控制和默认队列信息，1.2.0 内置版本另查受控 TCP 参数和授权范围内的启动配置 |
| `bbr.plan` | 检查参数并在成功回执后保存控制器方案 |
| `bbr.apply` | 仅内置清单可用，确认后应用已保存方案或一键开启 BBR |
| `bbr.restore` | 仅内置清单可用，二次确认后恢复本机原值 |

已有标识只接受原来源的更高版本。导入新版本不会自动替换已安装版本。停用保留方案，升级保留启停状态并清除旧方案，卸载清除方案并保留商店记录。这三项都会取消待处理的只读任务。卸载后清理保留数据即可移除离线来源。历史记录继续保留，撤销节点身份或删除节点会使其待处理任务失效，并清除对应方案。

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
2. **在线刷新**　在对应来源点击「刷新远程目录」，核对来源、主机和公钥的 SHA-256 指纹，再确认「获取并验签」。批量检查和经管理员明确授信的自身目录检查也可向固定来源发起 GET。同一来源的并发刷新会被拒绝。
3. **离线导入**　在对应来源点击「导入签名包」，核对指纹并选择发布方提供的单个 `catalog.json`（UTF-8，最多 2 MiB）。控制器用本机固定的公钥验签，不需要访问发布方，也不接受文件提供的密钥。点击「验签并预览」查看修订号、载荷摘要、各项版本、动作及新增、更新或未变的结果。预览不写入商店或验签记录。确认导入时，控制器会重新验签并按最新记录复查版本。
4. **核对更新**　成功后商店切换到该来源。「事件」保留目录摘要和公钥指纹。「已验签」表示该来源和摘要曾通过验签，详情显示当时的修订号和指纹（旧记录可能没有此信息）。安装或升级需要再次确认。所有签名包仍须通过动作白名单，不能替换内置 BBR 或申请系统参数写入权限。刷新和导入都不会自动安装、启用、升级或下发任务。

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
| `POST /plugins/manage` | `id`、`source`、`sha256`、`operation`，旧版动作或面板清单可省略来源。安装、升级、移除来源分别为 `install`、`upgrade`、`remove`，使用商店摘要。启用、停用、卸载为 `enable`、`disable`、`uninstall`，使用已安装摘要。清除方案用 `clear`，另传 `node`。卸载同时清理须加 `"purge":true` 和 `revision`。卸载后单独清理用 `purge` 操作、商店摘要和 `revision` |
| `POST /plugins/runtime` | 传 `source`、`id`、安装快照的 `sha256`，读取已启用插件的 `values`、`records` 和不透明的 `revision` |
| `POST /plugins/settings` | 同运行数据请求，附加当前 `revision` 和按键列出所有设置值的 `values` 对象 |
| `POST /plugins/resources` | 同运行数据请求，附加当前 `revision`、集合标识 `resource`、记录标识 `key` 和 `operation`。新增 `create`、修改 `update` 须附 `value`，删除 `delete` 不可附带内容 |
| `GET /plugins/bbr/{task}` | 主管理员查询指定内置 BBR 任务的状态、启动配置状态及失败原因，不返回签名指令 |
| `POST /plugins/prepare` | `id`、已安装的 `sha256`、`node`、`action`（应用或恢复）。返回 `current`、`target`、一次性 `confirmation` 和到期时间 `expires`（Unix 秒）。快速开启可附加 `quick` 和检查回执的 `observation`，见 [BBR 操作](bbr.md)。这一步不创建写入任务 |
| `POST /plugins/actions` | `id`、`source`（旧版清单可省略）、已安装的 `sha256`、`node`、`action`。保存方案须附 `"target":{"algorithm":"bbr","qdisc":"fq"}` 等合法组合。应用或恢复须附预览返回的 `target` 和 `confirmation`，以及管理员输入的 `confirm_node`。涉及[启动文件](bbr.md)时另附 `"confirm_persist":true` |

商店每项的 `blocked` 给出不能安装或升级的原因，`installed.blocked` 对应当前安装快照。存在运行数据时，`data_summary` 提供版本、设置数、记录数和清理所需的 `revision`。设置、资源共用同一修订标识。修改成功返回最新运行数据。提交旧标识、错误来源、错误摘要或清理已变化的数据会返回 409，请重新读取并核对。管理和运行数据请求上限 16 KiB。事件记录设置保存、记录增删改、升级、保留及清理结果，不记录设置值或记录内容。

同一节点最多一个待处理插件任务。只读任务有效期五分钟。节点通过既有双向 TLS 管理连接取任务，先持久化回执，再重复上报至确认。控制器按节点身份、任务标识、动作及安装摘要核对，重复或失效回执不会再保存方案。「事件」记录导入、生命周期变更、变更预览、任务提交和结果。可在「任务回执」查看失败原因。

安装 Playwright 和 WebKit 后，使用 `python3 scripts/test_plugin_runtime.py --binary <本机构建的控制器路径>` 验证桌面和 320 像素窄屏。测试使用临时数据库、临时密码与回环 HTTPS，可加 `--browser chromium` 切换浏览器。

开发者可运行 `go test -p 2 -race ./internal/plugins ./internal/node ./internal/control -run Plugin -count=1`。变更测试只使用隔离临时目录中的模拟 procfs、模拟配置目录、临时 SQLite 和回环 HTTPS 请求，不访问宿主网络参数。

## v2.4 受信仓库与归档

控制器本机在 `HOPAXIS_MARKET_REGISTRY` 填写 `kind: "plugins"`、来源 ID、发布方公钥及可选的自有 HTTPS 地址或 GitHub 仓库、分支和路径。进入「管理可信来源」核对候选项并批量添加。使用「批量检查更新」选择一家或多家，逐项比较版本，确认同步后再安装或升级。已安装插件仍按原快照工作。移除来源前先停用相关插件，撤权后不得从旧缓存重新启用。

- GitHub 仓库中放置本页所述的签名目录。控制器只读取固定公开文件，拒绝重定向、任意源码包和安装脚本。可按[批量登记与下载](market.md)示例配置。也可只登记离线公钥。
- 「导入签名包」支持原 JSON，或只含 `plugins.json` 的 ZIP / TGZ。「导入清单」支持原 JSON，或只含 `plugin.json` 的 ZIP / TGZ，填写解压后 JSON 原文的 SHA-256。使用 `POST /plugins/sources` 时以 Base64 `archive` 替代 `manifest`，仍须给出 `source` 和 `sha256`。
- 「批量下载」重新验签已缓存的目录。随版全部插件的离线清单在「应用中心 → 扩展目录 → 随版离线包」。不导出业务记录、设置或信任。

## 试用节点交接台

1. 在「随附插件」选择「节点交接台 → 加入商店」。检查清单和摘要，安装后打开「文本资产」阅读交班说明，可保存为纯文本文件。
2. 「侧栏设置」勾选「值班交接」并保存。桌面从侧栏「插件页面」打开，手机从「全部功能」打开。在「应用中心 → 内置应用 → 菜单偏好」取消勾选「插件页面快捷入口」，可统一隐藏桌面固定入口。只有主管理员可见。停用、卸载或升级会清除该插件的固定入口和授权。
3. 在页面选动作进入「操作与信任」，按节点分别授权。读取收发速率只看控制器已收到的状态。保存快照时指定新的记录标识并确认，可在本插件「数据资源」查看、编辑和删除。读取 TCP 算法与队列须预览和二次确认，任务通过原有管理连接交给所选节点，结果在动作窗口和任务回执中查看。
4. 「当前授权」可逐项撤销。改用另一台节点、节点重新登记、签名公钥或安装摘要变化时需要重新核对。权限不随依赖或页面引用传递。快照以业务记录保存，撤权不会删除已经保存的数据。

参见完整[示例清单](../internal/plugins/catalog/duty.json)。`assets` 最多 12 个对象，每项包含唯一 `key`、最多 96 字节的 `title` 和最多 2048 字节的 `text`。正文允许换行，拒绝标签、控制字符和含 `://` 的链接。清单总大小仍限 8 KiB，摘要覆盖资产。页面的 `assets` 和 `operations` 均为本插件已声明键名或动作名的数组。页面属性 `sidebar: true` 仅允许管理员选择固定该页，不会自动显示或执行。

| 新增操作 | 声明权限 | 限制 |
| --- | --- | --- |
| `host.traffic` | `read` | 对所选节点读取上报时间、修订、在线状态、收发速率 |
| `host.snapshot` | `write` | 仅向本插件的 `snapshots` 资源新增一条同类上报摘要，不覆盖旧记录 |
| `node.tcp` | `execute` | 仅读取节点算法、默认队列和可用算法，不传参数、恢复记录或配置文件 |
| `catalog.check` | `read` | 仅已验签插件可请求自己的固定 HTTPS 签名目录。授权绑定地址摘要和发布方，返回自身版本比较，不导入目录 |

操作均按清单、安装摘要、签名来源、权限修订及对应目标核对。声明新操作时保留 `actions: []`。网络检查不接受自定义 URL、请求方法、头、凭据或请求体。运行时不会把业务记录、设置或节点信息发到目录。执行审批沿用[受控操作](next-plugins.md)的一次性预览和节点身份核验。

`GET /plugins/sidebar` 列出可用固定页。`POST /plugins/sidebar` 提交 `source`、`id`、`sha256` 和 `pages` 数组，空数组取消固定。资产原文来自 `GET /plugins` 中相应插件的 `installed.assets`，打开时重新调用运行接口。读取操作使用 `POST /plugins/operations/read`。同步使用 `POST /plugins/operations/snapshot`，除现有授权绑定外，需提交新记录 `key`、运行数据 `resource_revision` 和 `confirm: true`。节点 TCP 检查使用原预览和确认接口。

## BBR 扩展文本

先更新控制器和 Linux 节点。在内置 BBR 1.2.0「检查网络参数」查看可读值，进入「核对并保存方案 → 扩展文本参数」。可填入最近实测值，再编辑所需行。仅当双方协商 `bbr-tuning-v2` 时显示，未选择的可选键保持现值。以下仅为格式示范，参数需结合实际业务评估。

```text
net.ipv4.tcp_keepalive_time = 7200
net.ipv4.tcp_keepalive_intvl = 75
net.ipv4.tcp_keepalive_probes = 9
net.ipv4.tcp_slow_start_after_idle = 1
```

取值依次为 30–32767 秒、1–32767 秒、1–127 次、0 或 1。文本限 512 字节，每行一项，拒绝重复、未知键、注释、命令、符号和多余前导零。仅 `bbr.plan` 可附带 `tuning_text`，控制器先转换为固定字段，节点不会接收文本。只有当前值能读回且也在恢复范围内才允许修改。应用时逐项比对、输入节点 ID 确认，持久化还需独立授权和确认。写入失败会尝试补偿并读回，无法确认时保留恢复记录。请先检查回执，必要时恢复原参数。降级节点或控制器前先恢复扩展参数并清除旧方案。授权、启动文件归属检查及恢复步骤见 [BBR](bbr.md)。

## 区域入站与统一访问组

安装随附「区域入站白名单」，在「操作与信任」授权指定主机，进入「管理入站策略」。除原生入口，协商 `ingress-managed-v1` 的节点还可选择 HopAxis 已分配的 GOST、Realm、socat 和 Nginx 业务入口。界面列出驱动、地址、协议、端口、业务和关联的访问组。切换驱动或更换监听后需重新预览。新增范围不包括外置服务、NAT、反向出口、共享或自助入口、WireGuard 和中继监听。

v2.13.0 默认允许面板按需管理已生效入口。可用 `HOPAXIS_INGRESS_PORTS=tcp/30400,udp/30400` 进一步限定范围。只允许当前主机已生效的业务监听，拒绝管理通道、保留端口和未授权协议。选省份、全国或 ASN 及 CIDR 例外后可按端口选择白名单或拒绝，预览后再下发。区域过滤与[统一访问组](access-control.md)分别核验，跳过本插件只取消这一层限制。插件不会添加绕过主机防火墙的放行规则。策略清除、回退、撤权及租约仍按原流程处理。

可运行 `go test -p 2 -mod=readonly ./internal/market/... ./internal/plugins ./internal/control ./internal/node -run 'Market|Plugin|Ingress'`。已安装 Python Playwright 和对应浏览器时，设置 `HOPAXIS_TEST_MARKET_ADVANCED=webkit` 或 `chromium` 可覆盖批量登记、归档往返、侧栏和纯文本下载。
