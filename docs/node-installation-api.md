# 节点安装与管理接口

以下路径以 `/api/v2` 为前缀，公开下载地址除外。面板使用经 HTTPS 登录的主管理员会话，写请求使用同源 `application/json`。普通 Bearer 密钥、子管理员和客户会话没有安装、分发授权或内核管理权限。不要给反向代理开启请求正文、Cookie 或凭据日志。

业务集成继续使用[公开 SDK 和 OpenAPI](api.md)。安装接口服务于控制台，不扩大原有线路写入权限。控制器下发的软件范围取决于启动时的本机授权。数据库备份不能授予新服务器访问任意目录、主机或下载站的权限。

## 一次粘贴

[接入与恢复流程](caddy-join.md)使用下列接口。普通查询、预览和刷新均不签发授权。控制器和接入包从 v2.7.0 起支持这组接口。

| 操作 | 接口与约束 |
| --- | --- |
| 读取配置 | `GET /installation-config?node=ID` 的 `one_paste` 包含首段公开引导程序的 `path`、`sha256` 和 `minimum`。`GET /node-packages` 提供分发快照和 `review`。`GET /onboarding/{id}` 提供独立的目录及身份 `review`。 |
| 签发或撤销 | 仅主管理员会话可 `POST /onboarding/{id}/one-paste`。`issue` 用于新节点，`reissue` 作废此前未完成的接入并重签，`recover` 只恢复原机，`cancel` 撤销尚未完成登记的命令。已运行节点仍须走原有维护、撤销或换机确认。 |
| 获取引导程序 | `GET /public/node-loader/{sha256}.sh` 只返回当前控制器内嵌的公开脚本。客户端核验完整下载内容后才会执行。 |
| 首次认领 | `POST /node/claim` 只在验证控制器的 TLS 1.3 连接中提交，正文含单次票据、授权范围摘要、实际安装参数、架构和本机短期公钥签名请求。首次有效请求绑定该密钥。`403` 拒绝，`409` 冲突，`410` 过期。 |
| 核发节点证书 | `POST /node/activate` 要求专用续办证书的双向 TLS 会话，提交原机签名请求、配置摘要、节点 ID、管理地址、版本和方式。响应丢失可用同一短期证书和原密钥重试。已有公钥绑定时只返回原证书。随后另建双向 TLS 连接上报心跳。 |
| 会话承载 | `GET /node/channel` 只接受 TLS 下的 WebSocket 升级，子协议为 `hopaxis.node.v1`。二进制消息承载 TLS 1.3，内层协商 `h2`。网页 Origin、Cookie、Bearer、查询参数和额外路径均不接受。仅允许节点专用操作和已授权的组件下载。 |

签发正文形状如下。实际指纹、清单、来源范围和版本由向导填充。`packages` 是当前分发设置的复核值。`cancel` 只需要 `action` 和本次 `review`。

```json
{
  "action": "issue",
  "review": "<onboarding review>",
  "packages": "<node-packages review>",
  "plan": {
    "id": "edge-01",
    "fingerprint": "<controller SPKI SHA-256>",
    "controller": "https://panel.example.org:9800",
    "mode": "auto",
    "version": "v2.7.0",
    "digest": "",
    "deploy": "native",
    "source": "official",
    "architectures": ["amd64", "arm64", "armv7"],
    "official": true,
    "drivers": false,
    "grants": "111111111111111",
    "recovery": false
  }
}
```

`mode` 可选 `auto`、`direct`、`wss`。`deploy` 可选 `native`、`compose`、`docker`。`source` 包括 `official`、`local`、`cache`、`remote`、`mirror` 和 `offline`。GitHub 可留空摘要由后端解析。指定来源使用 `roots` 和已经验证的 `digest`。`other_arch` 只允许在本地缓存缺少目标架构、管理员允许官方来源且同版清单完整时转到 GitHub。`recover` 要求 `recovery=true`。已绑定的原机公钥由服务器从原记录取得。

`grants` 依次表示诊断、更新、Stream、托管 WireGuard、ForwardxWG、Mimic、区域入站、nftables、iptables、BBR、BBR 持久化、中继前置，以及内核安装、升级和卸载。最后三个操作属于同一项内核权限。关闭 BBR 时同时取消持久化。

签发结果包含 `state`、`scope`、`digest` 和仅在本次返回的 `ticket`。配置签名策略时还包含公开的 `release_key` 和 `signature`。不记录或缓存响应。`state.install` 只显示公开配置、`serial`、`expires`、可选的 `claimed`、`until` 和 `activated`。已认领与已登记都不等于在线。收到真实认证上报后再核对 `online`、`version` 和 `drivers`。操作后用返回的最新 `review`。遇到 `409` 重新打开原节点核对，禁止自动重签。

`GET /installation-stage/{trace}` 的 `stage=failed` 可能带固定的 `reason`，例如 `ws-403`、`ws-404`、`ws-502`、`outer-tls`、`inner-pin`、`claim-expired`、`node-cert` 或 `drivers`。进度会过期，不能用来授权。诊断不接收自由文本或原始请求。

## 手动安装

| 调用 | 返回或操作 |
| --- | --- |
| `GET /node-packages` | 读取固定版本与清单、镜像顺序、可用架构、缺失文件和控制器能力。准备、导入、清理、分片与重试详见[分发 API](node-packages.md#管理-api) |
| `GET /installation-address` | 读取新节点直连接入偏好。`origin` 为空表示自动识别，`advertised` 为可用时的公告地址，`revision` 独立于线路目录版本。仅主管理员。 |
| `POST /installation-address` | 提交 `{"revision":0,"origin":"https://panel.example.org:9800"}`。明确传入空字符串恢复自动识别。版本过期返回 409，非法地址返回 422。不会修改已登记节点、发起网络探测或更改监听。 |
| `GET /installation-config?node=ID` | 返回接入偏好 `join_address`、控制器同版引导模板 `program`、Unix 秒 `issued`、可选进度标识 `trace`、已绑定的 `relays`，以及可用时的公开证书 `download_ca={origin,pem}`。批量发现省略 `node` |
| `GET /installation-config?node=ID&relays=1` | 只刷新主备中继，不创建安装进度标识 |
| `GET /onboarding/{id}` | 读取 `phase`、`review`、`catalog`、`fingerprint`、`online`，以及已有的 `node_key`、`expires_at`、`last_seen`、`version`、`revision`、`drivers`、`issue`。不返回明文令牌 |
| `GET /onboarding/{id}?discovery=1` | 批量发现用的只读轮询。未知 ID 返回 `phase=new`，不会创建节点。普通查询未知 ID 返回 404 |
| `POST /onboarding/{id}` | 提交下表的动作和最新 `review`。成功签发时在响应中一次性返回 `token`。不把它放入脚本 |
| `GET /installation-stage/{trace}` | 返回最近的 `stage` 和 `updated`。未知、过期或尚未上报时返回空对象 |

控制台在 [install-command.js](../internal/dashboard/assets/install-command.js) 中校验并引用**公开参数**，再替换本版本 [launch.sh](../internal/bootstrap/launch.sh) 中的两个固定位置。管理地址与下载根目录分别选择。可直接查看[从面板复制的脱敏成品](examples/node-install.sh)。模板由当前受信控制器提供，不接受远端镜像替换模板。命令里的指纹是控制器 TLS 公钥的 SHA-256，SSH 主机公钥指纹及发布清单摘要分别核验。

| `action` | 前置条件 | 除 `review` 外的确认 |
| --- | --- | --- |
| `issue` | 未签发的 `new` 节点 | 无 |
| `rotate` | 待用或过期的单机令牌 | `confirm_id` 与 ID 一致，`revoke=true` |
| `revoke` | 有待用凭据或已登记 | `confirm_id` 与 ID 一致，`revoke=true`。撤销不停止原机已有转发 |
| `replace` | 已登记，旧机已由管理员停用或隔离 | `confirm_id` 与 ID 一致，`revoke=true`、`reuse=true` |
| `restore` | 专门撤销后复用原 ID | `confirm_id` 与 ID 一致，`reuse=true` |

单机签发请求示例

```json
{"action":"issue","review":"<本次查询返回的 review>"}
```

批量发现使用 `GET /discovery` 读取 `remaining`、`expires` 和 `review`。附加 `?node=ID` 可核实本批次已登记的 `node_key`。`POST /discovery` 提交 `{"count":2,"review":"<当前 review>"}` 生成短期密钥，`count=0` 撤销，密钥不会随查询返回。每次轮换都会令原确认失效。为兼容旧客户端，仍接受仅带 `count` 的请求，新向导始终携带确认值。

进度提示使用公开的 `POST /api/v2/installation-stage`。固定长度的正文由 32 位进度标识、空格和 `download`、`verify`、`install`、`start`、`enroll` 或 `failed` 组成。不使用 Cookie，不传凭据。请求统一返回 204，未分配的标识和 `online` 会被忽略。内存中最多同时保留 1024 个标识，45 分钟后过期，重启后丢弃。没有进度提示仍可正常安装。**只有对应节点证书完成认证心跳，控制器才会记为在线。** 版本和所选驱动还需与预期一致。

公开安装文件通过 `/releases/{version}/{file}` 或 `/node-packages/{digest}/{version}/{file}` 提供，支持 GET、HEAD 和 Range。控制器本机决定可发布范围，客户端必须再次验证文件与独立可信清单。下载不依赖管理员会话。

## 受限 SSH 安装

[主机列表和 CSV](ssh-install.md)定义了固定主机、跳板、登录用户、主机公钥和可选持续权限。所有操作只涉及清单中的目标。前置跳板与目标机需要分别验证。管理中继的配置另见[中继 API](management-relay.md#管理-api)。

1. `GET /ssh-installs` 返回 `enabled`、`issue`、`targets`、`parallel`、`fingerprint`、`tasks`。`target` 使用目标授权行 ID，不能填任意 SSH 命令或地址。
2. `POST /ssh-installs/preview` 每批 1–32 项。以下仅展示字段形状，`credentials` 要在受信界面内临时提供。每个 `host` 或 `jump` 二选一使用 `password` 或 `private_key`，加密私钥另带 `passphrase`。私钥文本最大 64 KiB。直连省略 `jump`。禁止把填有真实凭据的请求保存为示例、写入文件或放在命令参数里。

```json
{
  "version": "dev",
  "digest": "<本机已核验清单的 SHA-256>",
  "authorized": true,
  "rows": [{
    "node": "entry-a",
    "target": "front-login",
    "controller": "https://controller.example.org:9800",
    "mode": "native",
    "drivers": true,
    "kernel_actions": "install",
    "relay_front": false,
    "replace_unused": false,
    "credentials": {"host":{"private_key":"<仅在内存中填写>"}}
  }]
}
```

`mode` 支持 `native`、`compose`、`docker`。后两种已带 Realm 和 GOST，`drivers` 必须为 false。可选的 `proxy` 仅接受不带认证信息的管理代理地址。已绑定中继的节点使用控制器核对过的路径，不能同时作为中继前置或叠加代理。`replace_unused` 只允许替换未消费的登记令牌，不能替换已登记身份。

3. 预览按输入顺序返回 `rows`。检查 `error`、有效 `controller`、`environment.architecture`、`free_kib`、`systemd`、`docker`、`compose`、`resume` 和持续权限。单台失败不阻止其他行。所有行都失败时 `review` 为空。组预检最长 85 秒，单行拿到并发名额后最多 27 秒。关闭预检请求会中止后续检查，不创建安装任务。
4. 核对指纹和有效路径，在同一会话内于 5 分钟内 `POST /ssh-installs/apply`。只提交此次已通过预检的行，重新提供临时凭据，代理须保持一致。`allow_local=true` 确认开启本机内核维护或前置能力。只有 `relay_setup=true` 才允许按预检结果准备反向隧道的受限账号。

```json
{
  "review": "<预检返回的 review>",
  "confirm": true,
  "allow_local": true,
  "relay_setup": false,
  "rows": [{
    "node": "entry-a",
    "credentials": {"host":{"private_key":"<仅在内存中填写>"}}
  }]
}
```

5. 响应 `tasks` 中每个 ID 对应一台机器。使用原会话和同一确认重复提交相同范围可取得原任务，换目标须重新预检。轮询 `GET /ssh-installs`，查看 `steps[].stage`、`steps[].at`、`status` 和脱敏的 `error`。运行状态包括 `queued`、`running`、`verifying`、`cancelling`。终态为 `succeeded`、`failed` 或 `cancelled`。
6. `POST /ssh-installs/{任务ID}/cancel` 的正文为 `{"node":"entry-a"}`。取消后核对终态。任务已经完成登记和认证时会保留成功结果。只撤回属于本次任务的未消费令牌。合法证书、已运行服务、卷和已配置的反向授权均保留。

控制器以安装时绑定的节点公钥、版本和较新的健康心跳确认任务，按需再核对 Realm/GOST、前置能力和带摘要的内核授权。SSH 凭据和预检不持久化。控制器重启后清理未消费的任务令牌，核实已签发身份与心跳。不能确认时，保留现场，从失败行重新预检。

## 线路预览与内核

- 主管理员的 `POST /plans`、`POST /batch-tasks/preview`、`POST /member-rollouts/preview` 可返回 `kernel_requirements`。每项包括 `node`、`driver`、`state`、`can_install`、`can_upgrade`、`can_refresh` 和可选的 `version`、`reason`。仅列出相关的受管主机。纯落地地址和商家映射不接收任务。
- 对可操作的具体项发起[内核预览、确认或取消](kernels.md#管理接口)。运行中的 Node 经双向 TLS 取得属于本任务的清单和同架构文件。`GET /node/kernel-packages/{id}/{name}` 仅限相符的节点身份和授权，不是公开下载入口。
- 处理后等待新回执并重新提交原草稿获取新预览。管理员核对变更与端口后确认下发。目录版本、节点身份、所选内核版本或所需授权变化会使原确认失效。无关插件和内核的状态上报不影响只依赖内置转发的作业。

## 错误和重试

`400` 为请求结构错误，`401` 需重新登录，`403` 需检查角色、同源和本机授权，`404` 表示指定对象或受信文件不可用，`409` 需核对并发任务、身份、清单和最新预览，`422` 需修正参数或补齐人工确认，`429` 需等候可用名额。网络中断后先查询实际状态。不可凭 HTTP 成功、脚本退出、匿名阶段或旧心跳推定新节点已就绪。
