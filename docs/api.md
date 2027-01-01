# HopAxis Open API v2

控制器提供 HTTPS 接口，前缀为 `/api/v2`。后端可直接使用 [Python、PHP 和 TypeScript 客户端](../sdk/README.md)。SDK 请求只携带 `Authorization: Bearer <密钥>`，POST 使用 `Content-Type: application/json`。地址参数只填源站，例如 `https://panel.example.com:9800`。请在控制器配置受信任的证书，或在调用方安装已核验的私有 CA，确保证书名称与域名匹配。Node 的登记指纹、一次性令牌和管理密码不适用于 SDK。

## v2.4 接口边界

现有七条 Bearer 路径保持不变。管理通信、来源统计、托管密钥、插件权限、主机保护、支付与增量合并仍需相应网页会话及单独授权。普通客户使用 `/portal/selfservice`，只传自己的账户、版本、授权编号和可见的模板别名。接口密钥无法代客户创建自助规则，也不能给规则加内部授权。门户状态与更新示例见[自助规则请求](next-selfservice.md)和 [Python 示例](../sdk/examples/selfservice.py)。

- `GET /management-traffic`、`GET /logical-usage`、`GET /shared-quotas` 针对管理员。客户 `GET /portal/logical-usage` 要求当前登录用户编号，历史管理筛选无效。不要把状态中的管理信息返回客户。
- 下发前核验 Node 能力，尤其是 `entry-admission-v1`、`shared-budget-v1`、`account-admission-v1`、`protocol-filter-v1`、`exit-selection-v2`、`fxp-v2-route-v1` 和 `wg-reverse-v1`。不兼容时先升级或解除关联。受管资源的凭据、账户额度分配、DNS 拨号边界和授权来源不在公开计划中。
- 应用前按响应的真实预览核对每条分支。已确认后再发布当前可用的对外入口。计量状态和策略暂停是独立信号，目录里仍有监听不代表可以转发。见[运行手册](next-network.md)。

## 选择权限

在控制台为每个后端签发独立密钥，仅保存在服务器的机密配置中。轮换时先切换调用方，再移除旧密钥。不要把密钥、完整目录、作业或 IX 信息发给订阅用户。

| 范围 | 可访问内容 |
| --- | --- |
| `read` | 整个控制器的目录、节点状态、线路、目标、用量、变更历史、作业及订阅入口。用于可信的订阅服务 |
| `write` | 包括读取，还可替换完整目录、回退版本、取消作业。移除持有身份或登记凭据的节点需要管理员操作。适用于可信运维系统 |
| 超级管理员会话 | 另可管理节点身份、子管理员与 API 密钥、下载备份、查询审计、查看主机资源和执行运维操作。上述密钥均无这些权限 |

**两个密钥范围都覆盖整个控制器。** `owner` 用于区分线路归属与复用边界，无法限制密钥只能操作某个租户或某条线路。给 Xboard 用的只读密钥也应保留在可信后台，只向客户端发布选定的入口。不要将管理 API 透传给浏览器。

## Bearer 密钥接口

下表均省略 `/api/v2`。成功返回 HTTP 200 和 JSON 对象，失败返回非 200 和 `{"error":"说明"}`。请求体上限为 8 MiB，单份目录最多 12,000 条线路。空列表有时编码为 `null`，部分可选字段为空时会省略。完整的字段、取值与最低权限见 [OpenAPI 3.1 契约](../sdk/openapi.yaml)。

| 方法和路径 | 请求与响应 |
| --- | --- |
| GET `/state` | 获取已提交的 `revision`、`catalog`、`plan`、节点状态、作业、历史和最近 35 个 UTC 日期的用量 |
| GET `/services/{id}/endpoints` | 按线路 ID 返回 `revision`、`service_id`、`endpoints`。每个入口只有 `entry` 和 `endpoint`，无可发布入口时返回 404 |
| POST `/plans` | 提交 `revision` 和完整 `catalog`。返回 `id`、`plan`，其中包含变更、监听、路径和下发顺序 |
| POST `/plans/{id}/apply` | 发送 `{}`。返回 `{"job": ...}`，SDK 直接返回其中的作业 |
| GET `/jobs/{id}` | 获取作业对象。作业 ID 等于原预览 ID |
| POST `/jobs/{id}/cancel` | 发送 `{}` 请求取消待执行或执行中的变更。继续查作业，确认回退结果 |
| POST `/history/{revision}/preview` | 发送 `{}`，以历史目录生成新预览，仍需确认应用 |

使用任一密钥读取 `/state` 时，`keys` 为 `null`，`controller` 和 `fingerprint` 为 `""`。接口不返回 `staff`、`disabled_pages`、`hidden_pages`、`external_database`、`update_available`、`nodes[].resources` 或 WireGuard 对端授权摘要。未报告的资源或限额读数不能按零处理。[子管理员权限](staff.md)、用户登录与双因素认证、插件管理、[调度流量额度](dispatch-quota.md)、节点采样与维护命令均在此契约之外。节点上报的流量批次走单独的认证通道，SDK 读取汇总后的 `usage`。

SDK 的 `state()` 仅保留契约中的顶层字段和节点状态字段，并从 `drivers` 过滤插件、内核写入和 BBR 调优能力标识。预览、历史回退预览和已提交计划里的隧道只含 `relay_id`、`protocol` 和可选的 `endpoint`、`targets`、`carrier`。这一限制适用于监听的 `tunnel`、`alternatives[]`、`relay_chain[]`，以及备用路径 `relay_paths[]` 的 `relay_chain[]` 和 `exits[]`。`fxp` 含 `link_id`、业务 `protocol`、入口侧的 `endpoint`、可选的 `v3_transport`、`v3_options`、`routed` 和 `next`。接口不返回 FXP 密钥、隧道凭据或节点会话的 `blocked_relays`。WireGuard 只传节点本地的配置名。

## 写入规则

1. 先读 `/state`，保存 `revision` 并复制完整的 `catalog`。**必须完整提交 `nodes`、`mappings`、`templates` 和 `services`。** 为兼容旧客户端，本版控制器会保留省略或为 `null` 的 `access_groups`、`entry_groups`、`exit_groups` 和 `destinations`，只有显式提交 `[]` 才会清空对应集合。此保护仅限这四个顶层集合，单个对象内省略的属性不会自动合并。若控制器较旧，请原样保留所有已有集合，避免误删。首次接入先单独保存节点，再由管理员完成登记。
2. 修改副本后预览，逐项核对允许来源、路径、端口、限速与停用影响。预览不占用端口，保留 5 分钟并绑定发起身份，控制器重启后要重新预览。跨版本冲突会返回 409。
3. 保存预览 ID 后，用原密钥确认。等待作业从 `pending` 进入 `succeeded`，或经过 `rolling_back` 到达 `failed`。只在成功后发布订阅。控制器按节点确认配置生效，应用层连通性需要独立检查。入口列表来自已提交版本，不代表实时在线。
4. 响应丢失时先查原 ID。必要时使用原密钥与原 ID 重试，已创建的作业不会再次下发。不能确认状态时保留待核对记录，避免另开一份重复变更。过期或版本冲突时重新读取、合并、预览和确认。权限不足返回 403，凭据无效返回 401，目录规则校验失败返回 422。

按客户端视角，`up_mbps` 是上传、`down_mbps` 是下载，单位 Mbit/s，0 为不限速。节点级限制覆盖该机转发，线路限制按入口执行。月度 `warn_bytes` 为入口流量预警。统计业务量只合计 `role=entry` 的 `rx` 和 `tx`。网卡和中转量独立显示。有缺口或节点未补报时按已知下限处理。

## 访问控制

`catalog.access_groups` 中的组由主管理员维护。写入密钥可以原样回传或省略集合，不能更改组定义。模板沿用独立 `allow` 列表，或用 `access_group` 引用组并设置 `"allow":[]`。以下为字段示例。

```json
{
  "access_groups": [
    {
      "id": "south",
      "name": "华南",
      "default": "deny",
      "rules": [
        {"action": "deny", "sources": ["192.0.2.9"]},
        {"action": "allow", "sources": ["home.example.org", "2001:db8::/48"]},
        {"action": "allow", "regions": ["CN-GD"], "operators": ["telecom", "unicom"]},
        {"action": "allow", "asns": [9808]}
      ]
    }
  ],
  "templates": [
    {"id":"first","driver":"native","protocol":"tcp","paths":[{"entry":"a"}],"access_group":"south","allow":[]}
  ]
}
```

用户态入口监听的 `access_revision` 绑定规则内容及需要的离线库。部署先检查相关节点具有 `access-groups-v1`。解析结果不随 `/state` 或 SDK 传输。主管理员会话可通过 `GET /access` 查看解析，`POST /access/check` 提交 `group` 和 `ip` 离线试算，`POST /access/refresh` 提交目录 `revision` 和已保存的 `name` 请求解析。后者另带 `forget`（`ipv4` 或 `ipv6`）、当前记录的 `checked` 与 `confirm:true` 时清除该族正在沿用的旧值。客户落地授权可显式指定 `"address_mode":"group"` 和 `target_access_group`。详见[统一访问控制](access-control.md)。

## 批量调整线路

多条线路共用一次目录预览、一次确认和一个作业，无需单独的批量接口。以下 Python 示例沿用已初始化的写密钥客户端 `client`，为两条已有线路追加分组并改用同一落地。它只生成预览。

```python
from copy import deepcopy

state = client.state()
catalog = deepcopy(state["catalog"])
selected = {"hk-01", "hk-02"}
land = "hk-origin"
if not any(d["id"] == land for d in catalog.get("destinations") or []):
    raise ValueError("请先登记落地资源")
services = [s for s in catalog["services"] or [] if s["id"] in selected]
if len(services) != len(selected):
    raise ValueError("线路清单已变动，请重新核对")
for service in services:
    if service.get("targets"):
        raise ValueError(f"{service['id']} 使用目标组，请先核对是否要改为固定落地")
    service["destination_id"] = land
    service["groups"] = list(dict.fromkeys([*service.get("groups", []), "香港"]))
preview = client.preview(state["revision"], catalog)
print(preview["id"], preview["plan"]["changes"])
```

- 每条线路最多 16 个不重复的分组，每个名称 1 至 32 字。分组用于整理和筛选。修改已启用线路的 `restart_token` 需要入口 Node 上报 `restart-v1`，会重建入口监听，重试同一批操作时要保留原标识。停用用 `disabled`。详见[批量管理](batch.md)。
- `destination_id` 引用 `destinations[].id`，控制器在预览时按落地资源重填 `target`。改回固定目标时需移除引用并填写 `target`。商家映射的固定落地必须另行核对。节点、映射和落地可填写 `location.latitude` 和 `location.longitude`。
- `nodes[].reachable_from` 是从直接上游节点 ID 到访问地址的映射，值不带端口。它只影响下一跳拨号。订阅仍以 `/services/{id}/endpoints` 为准。

## 入口组、出口组与默认路径

`catalog.entry_groups`、`catalog.exit_groups` 各最多 1000 组。每组有 `id`、`name` 和有序、不重复的节点 ID 列表 `nodes`。入口组允许 1 至 1000 个节点，出口组允许 1 至 8 个节点。修改组时需核对所有引用该组的模板。

下面是一个模板片段。假设入口组 `in` 包含 `edge-a` 和 `edge-b`，出口组 `out` 包含两个节点。入口 `edge-a` 使用单独配置，`edge-b` 使用默认路径，第二级中转有一个备选。

```json
{
  "id": "grouped", "driver": "gost", "protocol": "both", "carrier": "mux-wss",
  "allow": ["192.0.2.0/24"], "entry_group": "in", "exit_group": "out",
  "policy": {"strategy": "failover"},
  "group_path": {"hops": ["relay-a", "relay-b"], "hop_candidates": [[], ["relay-c"]]},
  "paths": [{"entry": "edge-a", "hops": ["relay-a"]}]
}
```

- `entry_group` 决定入口成员。控制器先按入口 ID 匹配 `paths`，未匹配的成员使用 `group_path`。默认路径中省略 `entry`，直连可写 `{}`。没有默认路径时，必须为每个成员指定路径。已有成员的展开路径会保存到目录，更改默认值时应检查这些覆盖项。
- `exit_group` 按组内顺序展开 `policy.exits`，提交时可省略这个数组，仍须显式指定策略。解除引用时要保留所需的实际出口列表。详见[入口与出口组](groups.md)。

## 目录配置与运行状态

| 目录字段 | 预览与状态 |
| --- | --- |
| `nodes[].primary_ipv4`、`nodes[].primary_ipv6` | [双栈主地址](primary-ip.md)按地址族独立保存网卡单播 IP 偏好。提交空字符串或省略对应字段会清除该族偏好。不会改写业务地址、NAT、`egress_ip` 或 `reachable_from`。Bearer 接口不提供实时选中地址、候选列表和回退状态 |
| `nodes[].limits` | 节点共享 `max_ips`、`max_connections` 和动态限速 `dynamic`。监听的 `node_limits` 为节点配置，状态的 `nodes[].limits` 提供上下行限速标志及连接数 |
| `nodes[].limits.block_http`、`block_socks`、`block_tls` | 分别控制用户态 TCP 入口的协议识别，默认关闭。只能提供 Node 真正支持的选项 |
| `services[].shared_quota` | 同一逻辑规则跨入口共享的严格总量。以 `quota_bytes` 表示正数字节，`multiplier_milli` 为千分倍率。需开启入口计量，内部授权池和执行凭据不能随目录回传 |
| `templates[].stream_profile` | 由主管理员已建立的 Stream 资源版本，仅用于其允许的协议、入口和出口。密钥及私有身份不会返回 SDK |
| `nodes[].limits.dynamic.interface` | 按指定网卡调整双向共享上限。需 Linux 节点具备 `nic-limit-v1`，网卡名须在 `nodes[].interfaces` 状态列表中。方向 `direction` 可用 `tx`（默认）、`rx` 或 `max`。`burst_ms` 为 1 至 100 毫秒，0 使用默认 5 毫秒。`step_mbps` 不超过触发值与临时限速之差，0 表示自动。状态 `nodes[].limits.nic` 的 `rx_rate`、`tx_rate` 单位为字节/秒，`cap_mbps` 为当前共享上限。省略网卡及相关参数时，沿用上下行独立限速。见[网卡反馈](limits.md#按出口网卡的实际收发调节) |
| `services[].limits` | 每个入口独立执行连接限制、有效期和字节额度。时间使用带时区的 RFC 3339。方向和 UTC 重置周期要求先设置额度。状态的 `limits.entries[]` 按线路列出用量、暂停原因及下次重置时间。见[限额说明](limits.md) |
| `services[].targets` | `addresses` 包含 2 至 11 个不重复的地址，第一项与 `target` 一致。`strategy` 可选 `failover`、`round_robin`、`random` 或 `ip_hash`。支持 `native` 直连或正向 `gost` 自管隧道（含多跳、多出口和 WireGuard 承载），不支持 `destination_id`、商家映射、私网直达或反向隧道。见[目标组](targets.md) |
| `templates[].carrier` | [正向 GOST 自管隧道](gost-carriers.md)默认使用 `tls`。改用 `wss`、`mux-tls`、`mux-wss`、`tcp` 或 `mux-tcp` 时，所有相关节点都须具备 `gost-carrier-v1` 和 `gost-relay`。后两种仅用于受管 WireGuard 入口直达自管出口，另需逐对授权。反向、无自管出口的直连及其他驱动请省略该字段 |
| `templates[].transport` | 非内核 NAT 的 TCP 入口可配置 PROXY 接收和可信来源、发送版本、Fast Open、TLS 校验名及 WSS 路径。仅入口监听应用这些选项。见[传输说明](transports.md) |
| `templates[].external_profile` | 使用 `external` 时必填。节点本机[已授权的固定传输配置名](managed-transport.md)，不能与隧道、商家映射或多目标组并用 |
| `templates[].wireguard` | [本地配置名](wireguard.md)限 1 至 63 位。支持 `native` 直达私网落地、`gost` 固定多跳与备用中转、GOST 或 FXP 的多入口多出口。逐跳使用同地址族的私网 IP。托管专网另可使用单入口、单出口反向连接，需明确授权对端方向与端口 |
| `templates[].paths[].hops` | GOST 不设出口策略时，依次经过指定的 1 至 8 台自管 IX，最后一台为唯一出口。空列表表示没有自管 IX |
| `templates[].paths[].hop_candidates` | 仅正向 GOST。二维节点 ID 数组，为同位置的中转增加有序备用节点。每级最多 7 个备选，空数组保留固定层级，固定末级出口不能设置备用。将每层的主节点数 1 加上备选数后逐层相乘，含主路径最多 8 种组合。见[备用中转](policies.md#显式备用中转) |
| `mappings[].pool`、`expires_at` | 可选池 ID 和 Unix 到期秒数。旧固定映射不填二者。使用池时可在 `exit_groups[].nodes` 或 `policy.exits` 写 `@池ID`。每条启用线路独占一条匹配映射。`routes[].exits[].mapping` 返回映射 ID，分支的 `listener_id` 供调度识别，不对应实际商家监听。见[商家端口池](native-exits.md#商家端口池) |
| `templates[].policy` | [内置多出口](native-exits.md)、受管 GOST、FXP 和 Stream 的 `failover`、`round_robin`、`latency`、`random` 和 `ip_hash` 要求按顺序指定 2 至 8 个出口。GOST 和 FXP 可在 `paths[].hops` 中指定固定中转，内置和 Stream 出口组需要直达。内置还支持 `retry_seconds`、`dial_timeout_ms`、可选 `probe_seconds`、`probe_failures`、`probe_successes` 和主备专用 `no_failback`。GOST 和 FXP V2 UDP 的 `reverse` 指定一个出口，分别回连每个入口，需留空固定中转。策略出口不可在路径上另设固定映射。内置正向模式支持以 `@池ID` 引用商家池。见[出口策略](policies.md) |
| `templates[].driver` | [FXP](fxp.md) 的 `fxp-v1` 和 `fxp-v3` 支持 `tcp`、`udp` 或 `both`。`fxp-v2udp` 的 `udp` 沿用原能力要求，`tcp` 或 `both` 另需入口和出口均上报 `fxp-v2-stream-v1`。三个驱动均可在 `hops` 设置顺序中继并用 `policy.exits` 指定多个出口，`fxp_alternates` 返回备选链路，`routed` 和 `next` 标识多段和第一跳。FXP 不接受商家映射、备选中转或多落地组合 |
| `templates[].fxp_v3_options` | TLS 可指定 `server_name`，HTTP 或 WebSocket 可指定 `host`、`path` 和 `user_agent`。可选 `multiplex`，须具备 `fxp-v3-options-v1`，请求字段不能保存密钥 |
| `templates[].listen_family`、`templates[].target_family` | 用户态直连分别锁定 `ipv4`、`ipv6`，留空自动。`services[]` 可选同名字段，不能覆盖模板已有的限制 |
| `services[].targets` | 普通 TCP 主备落地可设 `probe_seconds`（5–3600）、`fail_seconds` 和 `recover_seconds`（0–86400）及 `no_failback`。仅兼容的 native 和 GOST 路径支持 `keep_sessions` |
| `nodes[].limits.inspect_reply`、`handshake_ms` | 选择拦截协议后，可另选检查首个响应和 100–3000 毫秒的检查窗口。节点须具备 `protocol-response-v1` |
| `templates[].fxp_v3_transport` | 仅 `fxp-v3` 的 `tcp` 或 `both` 可指定 `tls`、`http`、`ws`。默认 TLS。纯 UDP 和其他驱动请省略此字段。双协议中的 UDP 仍使用 FXP 数据报 |

### FXP V3 与 GOST 专网承载

**FXP V3 的 HTTP 和 WebSocket 升级握手没有外层 TLS。** 仅在可信隔离网络并完成[两端本机授权](fxp.md)后使用。连接失败不会改用其他类型。切换类型会更换出口链路标识和密钥，已有连接可能中断。

| 模板 `fxp_v3_transport` | 两端 `listeners[].fxp.v3_transport` | 两端 `nodes[].drivers` 均须具备 |
| --- | --- | --- |
| 省略或 `tls` | 省略，TCP 默认使用 TLS | `fxp-v3` |
| `http` | `http` | `fxp-v3`、`fxp-v3-http-v1` |
| `ws` | `ws` | `fxp-v3`、`fxp-v3-ws-v1` |

显式提交的 `tls` 可保留在目录里，生成的监听与省略时相同。读取旧计划时需同时检查 `driver` 与 `fxp.protocol`，仅 V3 的 TCP 部分可按默认 TLS 解释。

GOST 的 `tcp`、`mux-tcp` 由用户态 WireGuard 提供节点间加密与身份验证。模板须填写 `wireguard`。固定出口用 `hops: ["exit"]`，多出口用正向 `policy` 并留空 `hops`。每条路径和 `group_path` 都不能有中间层、备选中转或商家映射。每个入口在各出口独占端口，预览后核对 `tunnel.endpoint` 和各 `alternatives[].endpoint`。两端除 GOST 能力外还需 `wireguard-v1` 与 `gost-wg-tcp-v1`，并在本机[逐对授权内层端口](gost-carriers.md)。单凭能力标识无法确认授权匹配。确认应用时若任一端缺少所需能力或双方授权不匹配，控制器返回 409。

### 核对计划和节点能力

- 目标组出现在入口的 `listeners[].targets`，路由的 `target` 保留首选落地。出口的 `tunnel.targets` 是授权地址列表。两者都不会增加订阅入口数。
- 多出口的 `routes[].via` 按顺序列出固定中转和首选出口，`routes[].exits` 列出全部分支。带固定中转时，入口的 `relay_chain` 逐级列出中转，`strategy` 带 `chain-` 前缀，如 `chain-round_robin`。模板仍填写 `round_robin`。中转监听标记 `relay_hop: true`。固定多级单出口的入口策略为 `chain-fixed`，有备用路径时为 `chain-backup-fixed` 或 `chain-backup-<出口策略>`。预览的 `routes[].relay_paths` 只列备用组合，每项含 `listener_ids`、`via` 和可选的 `exits`。对应的入口 `listeners[].relay_paths` 按同一顺序列出每条备用路径的中转链 `relay_chain` 和完整出口列表 `exits`。
- 每个反向入口对应独立的 `reverse-accept` 承载监听和 `reverse-exit` 主动连接端。后者的 `port` 为 0。状态中的 `nodes[].exits[].branch` 为最近成功选择的出口下标，从 0 开始，-1 表示尚无记录。最近成功的中转路径下标 `relay_path` 为 0 或缺省时表示主路径，1 起对应 `relay_paths` 中的备用路径。
- 提交前检查 `nodes[].drivers`。内置多出口要求所有参与节点支持 `native-exits-v1` 和 `dispatch-v1`。目标组入口需要 `targets-v1`，多出口、固定多级或反向连接需要 `exit-policy-v1`，有 `relay_chain` 的入口还需要 `gost-chain-v1`。固定多级单出口、备用中转、目标组与出口策略或 WireGuard 组合时，入口还需 `gost-chain-v2`。WireGuard 多出口入口、固定中转和接受多个来源的中转监听另需 `wireguard-mesh-v1`。FXP 两端都要上报对应驱动名。`dispatch-v1` 表示入口可按调度额度过滤候选出口。

## 从 realmctl 切换

realmctl v0.12.0 使用 [Open API v1](../legacy/realmctl/docs/open-api.md)。HopAxis v2 的身份、目录、变更和返回结构已变化。原授权、应用审批、幂等键与 v1 SDK 无法直接用于 v2。迁移前保留原服务和配置备份，先在独立测试端口核对线路，再将调用方明确切到 v2。Xboard 的账号、套餐和计费仍由原业务系统负责。见 [NodeInject 适配示例](../sdk/php/NodeInject.php)。
