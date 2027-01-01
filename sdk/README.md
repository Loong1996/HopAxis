# HopAxis SDK

三个客户端使用相同的 HTTPS v2 接口。先阅读 [权限与变更流程](../docs/api.md)。所有示例均在后端运行，密钥由运行环境注入。下面以 `hk-01` 为已开通的线路 ID，替换成实际值。默认使用系统或运行时的 CA 信任库。私有 CA 可传给 Python 的 `ca_file` 参数、PHP 构造器的第 3 个参数，或在启动 Node.js 前设置 `NODE_EXTRA_CA_CERTS`。

## 本轮新增的 HTTPS 会话示例

管理接口和客户接口使用各自从正常登录取得的会话，二次验证和单设备限制仍适用。请在受信服务内创建严格验证 CA 和域名的 `HTTPSConnection`。不要把管理 Cookie、客户 Cookie 或 Bearer 密钥混用、写入代码或传给其他站点。

- [管理流量](examples/management_traffic.py)读取策略、节点详情和提交操作。
- [运维观察](examples/administrative_observations.py)只读访问获准的观测结果。
- [客户自助规则](examples/selfservice.py)用本人的会话和授权。以下示例只预览，展示给本人并取得确认后才调用 `commit`。`source` 使用当前来源的授权编号，手动授权为 `manual`。模板使用客户看到的选项 ID。`host` 和 `target_port` 必须满足本次授权。

```python
from examples.selfservice import CustomerRules

rules = CustomerRules(https_connection, customer_cookie, account_id)
state = rules.state()
review = rules.preview(
    state, name="我的线路", source="manual",
    template=state["grant"]["templates"][0]["id"],
    host=approved_host, target_port=8443, protocol="both",
)
# Display review.name, review.host, review.target_port and review.entry_port.
# After receiving the customer's confirmation:
# result = rules.commit(review, confirmed_port=customer_confirmed_port)
```

本例要求 v2.4 及以上控制器在预览时签发确认票据。要从授权池随机选端口，传入 `random_port=True` 并省略 `entry_port`。调用 `review = rules.reroll(review)` 可换一个号，先前的预览随即失效。展示 `entry_port` 和 `public_ports` 时注意 NAT 映射。请勿记录含票据的请求体。直连可分别传入 `listen_family`、`target_family`，可用 `ipv4`、`ipv6` 或空字符串。省略时保留旧值，空字符串表示使用模板设置。

状态为 `pending` 时等待 Node 回执。对同一次请求重试复用同一个 `review`，先查 `state()` 核对已执行的结果。只有 `phase=confirmed` 且存在 `endpoints` 时才展示当前已确认入口。编辑单目标规则时先重新取得 `state()`，向 `preview` 增加 `rule_id`，默认保留原监听端口。授权或目录过期时重新预览。已登录普通客户的脚本验收见 `scripts/test_portal_sdk.py`。

## Python 3.10+

复制 [hopaxis.py](python/hopaxis.py) 到应用包，或将该文件所在目录加入 Python 模块搜索路径。

```python
import os
from hopaxis import Client

client = Client(os.environ["HOPAXIS_CONTROLLER"], os.environ["HOPAXIS_API_KEY"])
for line in client.endpoints("hk-01")["endpoints"]:
    print(line["entry"], line["endpoint"])
```

仅可信运维程序使用写密钥。下例修改指定线路每个入口的下载上限，只生成预览。

```python
state = client.state()
catalog = state["catalog"]
service = next(item for item in catalog["services"] or [] if item["id"] == "hk-01")
service["down_mbps"] = 200
preview = client.preview(state["revision"], catalog)
print(preview["id"], preview["plan"]["changes"])
```

核对后调用 `client.apply(preview["id"])`。用 `client.job(preview["id"])` 确认最终状态。失败异常 `APIError.status` 包含 HTTP 状态码。

## PHP 8.1+ 与 Xboard NodeInject

需要 cURL 扩展。复制 [Client.php](php/Client.php) 和 [NodeInject.php](php/NodeInject.php)。在 Xboard 后台根据受信任的线路映射选择服务。适配函数按入口 ID 返回副本，仅替换 `host` 和 `port`，保留协议、认证和 SNI。按实际插件字段完成映射，避免直接把用户输入用作线路 ID。

```php
require_once __DIR__ . '/php/NodeInject.php';
$client = new HopAxis\Client(getenv('HOPAXIS_CONTROLLER'), getenv('HOPAXIS_API_KEY'));
$adapter = new HopAxis\NodeInject($client);
$nodesByEntry = $adapter->expand($existingNode, 'hk-01');
```

该示例是后端调用代码。需要在现有订阅生成流程中调用它。404 表示没有可发布入口，应移除相应发布项。控制器暂不可用时由业务系统决定缓存期限。避免从未确认的新线路发布端点。HTTP 异常可捕获 `HopAxis\APIError` 并查看 `getCode()`。

## TypeScript 与 Node.js 24+

复制 [hopaxis.ts](typescript/hopaxis.ts) 并在服务端 ESM 模块中使用，不依赖第三方运行时库。

```ts
import { Client } from './hopaxis.ts'
const api = new Client(process.env.HOPAXIS_CONTROLLER!, process.env.HOPAXIS_API_KEY!)
const { endpoints } = await api.endpoints('hk-01')
```

写操作与状态查询在三种语言中均为 `state`、`preview`、`apply`、`job` 和 `cancel`。回退预览为 `rollbackPreview`，Python 为 `rollback_preview`。TypeScript 方法返回 Promise，HTTP 异常 `APIError.status` 包含状态码。JavaScript 对大于安全整数的字节数可能舍入，精确对账可使用 Python。

## 公开类型

[OpenAPI 3.1](openapi.yaml) 描述 Bearer 密钥可调用的接口。Python 使用标准库 `TypedDict`，TypeScript 导出同名类型并兼容 `NodeSpec`，PHP 在 `Client` 中提供 PHPStan 数组类型。三种客户端都保留原来的 JSON 字段名。请保留完整目录里的 `access_groups`、`entry_groups`、`exit_groups` 和 `destinations`。开发版控制器会沿用省略或为 `null` 的集合。可写集合可显式传 `[]` 清空。`AccessGroup` 和 `AccessRule` 由主管理员维护，密钥调用方可用模板的 `access_group` 和 `"allow":[]` 引用现有组。见[访问控制](../docs/access-control.md)。更老的控制器可能清空缺失的集合，升级期间请直接修改完整目录副本。多条线路可合并到一次预览，见[批量调整示例](../docs/api.md#批量调整线路)。

`EntryGroup` 与 `ExitGroup` 分别指定有序的入口、出口成员。`GroupPath` 供没有单独路径的入口使用。PHP 可用空数组表示直连的 `group_path`，客户端会将它编码为 JSON 对象。`hop_candidates` 按层设置备用中转。`Carrier` 表示受管 GOST 隧道间的承载方式。模板与目录的关系见[组与默认路径示例](../docs/api.md#入口组出口组与默认路径)。

`Node.primary_ipv4` 和 `Node.primary_ipv6` 分别保存[网卡主地址偏好](../docs/primary-ip.md)。例如，要保留入口域名并指定两族首选，只需修改完整目录副本里的这两个值，再做常规预览。目录提交时省略这两个字段或传空字符串会清除相应偏好。Bearer 密钥不返回实时网卡采样和候选列表。

```python
state = client.state()
catalog = state["catalog"]
edge = next(item for item in catalog["nodes"] or [] if item["id"] == "edge")
edge.update(primary_ipv4="192.0.2.7", primary_ipv6="2001:db8::7")
preview = client.preview(state["revision"], catalog)
```

`DynamicLimit.interface` 可选择反馈网卡，`NICLimitReport` 对应状态 `nodes[].limits.nic`。该读数独立于流量图所选网卡，缺失时不能当作零。

`Service.targets` 与入口的 `Listener.targets` 使用 `TargetPool`，首项与 `target` 一致。多级路径的 `Listener.relay_chain` 按顺序列出固定中转。`Listener.relay_paths` 中的 `RelayPath` 与 `Route.relay_paths` 中的 `RelayBranch` 按顺序对应。三端都会从计划里移除意外出现的 FXP 密钥和隧道凭据。`state()` 会过滤主机资源、对端授权摘要和管理员字段，同时保留完整目录与公开的转发能力。

### v2.4 服务与节点限制

`Template` 和 `Service` 可分别设置监听与回源地址族。`TargetPool` 的探测间隔、失效和恢复窗口仅用于兼容的普通 TCP 主备线路。热改保留会话须显式指定 `keep_sessions`。读取 `NodeStatus.exits` 时，`preferred_target` 从 1 起算，`failed_targets` 的低位对应目标数组的前几项。`LimitUsage.product_bps` 表示每秒字节数，`product_limited` 用于区别商品临时限速。受管转发组的 `next_stage` 和商品的 `rate_shares` 由控制器维护，更新其他线路时应原样保留。

### FXP V3 和 GOST 专网

`Template.fxp_v3_transport` 使用 `FXPV3Transport`，仅适用于 `fxp-v3` 的 `tcp` 和 `both`。省略或显式 `tls` 时，两端的 `FXPLink` 均省略 `v3_transport`。`http`、`ws` 会在两端计划里原样返回，分别要求入口和出口都具备 `fxp-v3-http-v1` 或 `fxp-v3-ws-v1`。两种握手都没有外层 TLS，仅限已授权的可信隔离网络。纯 UDP 请省略该选项。

`FXPV3Options` 可设置 `multiplex`、TLS 模式的 `server_name`，或 HTTP 与 WebSocket 的 `host`、`path` 和 `user_agent`。这些字段在预览和目录中可见，不能放凭据。多个固定中转和独立出口可用 V1、V2 UDP 或 V3，私网需另行授权每条边。

下面用 TypeScript 核对计划中 FXP V3 的 TCP 连接类型。双协议的 UDP 部分始终使用数据报。

```ts
import type { FXPV3Transport } from './hopaxis.ts'
const { plan } = await api.state()
for (const { driver, fxp } of plan.listeners ?? []) {
  if (driver !== 'fxp-v3' || !fxp || fxp.protocol === 'udp') continue
  const mode: FXPV3Transport = fxp.v3_transport ?? 'tls'
  console.log(fxp.link_id, mode)
}
```

`Carrier` 支持 `tls`、`wss`、`mux-tls`、`mux-wss`，以及受管 WireGuard 专用的 `tcp`、`mux-tcp`。后两种要求填写 `wireguard` 并由入口直达自管出口。双方须具备 `gost-wg-tcp-v1` 并逐对授权相应端口。详见[模板限制与所需能力](../docs/api.md#fxp-v3-与-gost-专网承载)。

[内置多出口](../docs/native-exits.md)支持在 `driver: native` 模板中使用 `policy`，每个前置直达 2–8 个出口。可在 `mappings[].pool` 填池 ID、`expires_at` 填 Unix 秒。用 `@池ID` 与自管节点 ID 组成有序 `policy.exits` 或 `exit_groups[].nodes`。已分配的商家分支会返回 `mapping` 和可选的 `expires_at`。公开监听的 `native_route` 不包含 UDP 核验密钥。

## 维护类型

维护 SDK 时先修改契约，再用 `python3 -B sdk/tests/models.py` 更新三个单文件客户端内的类型声明。该命令只改生成区段。以下检查不改源文件，在仓库根目录运行，需要 Python 临时环境。运行客户端无需安装这些测试包。

```sh
work=$(mktemp -d)
python3 -m venv "$work/env"
"$work/env/bin/python" -m pip install PyYAML openapi-spec-validator jsonschema
"$work/env/bin/python" -B sdk/tests/schema.py
```

## 集成测试

在项目根目录执行。测试依赖上述三种运行时和 OpenSSL，用临时 TLS 证书和独立数据目录运行本地控制器与 Node，验证权限、敏感字段隔离、目录往返、作业和订阅。临时控制器显式使用 `--profile full`。目标组、入口与出口组、八级中转、备用路径、六种 GOST 承载、网卡限速配置、多入口反向隧道、WireGuard 多出口与 FXP 通过预览验证，无需启动外置驱动。测试不会调用已部署的服务器。

```sh
go build -o "$work/hopaxis" ./cmd/hopaxis
"$work/env/bin/python" -B sdk/tests/integration.py "$work/hopaxis" --schema
"$work/env/bin/python" -B scripts/test_sdk_next.py "$work/hopaxis"
```

上述命令沿用前一步的临时目录。`integration.py` 去掉 `--schema` 可在未安装契约测试包时单独运行。源码仓库中的 `scripts/test_sdk_next.py` 需要契约测试包，它让两个模拟节点通过双向 TLS 登记、上报能力并确认任务，检查原始 Bearer 响应、权限拒绝、承载切换和历史回退。模拟节点不建立业务隧道，实际转发仍需另行验收。
