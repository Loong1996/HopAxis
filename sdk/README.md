# HopAxis SDK

三个客户端使用相同的 HTTPS v2 接口。先阅读 [权限与变更流程](../docs/api.md)。所有示例均在后端运行，密钥由运行环境注入。下面以 `hk-01` 为已开通的线路 ID，替换成实际值。默认使用系统或运行时的 CA 信任库。私有 CA 可传给 Python 的 `ca_file` 参数、PHP 构造器的第 3 个参数，或在启动 Node.js 前设置 `NODE_EXTRA_CA_CERTS`。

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

## 集成测试

在项目根目录执行。测试依赖上述三种运行时和 OpenSSL，用临时 TLS 证书和独立数据目录运行本地控制器与 Node，测试读写权限、预览、幂等重试、作业和订阅。不会调用已部署的服务器。

```sh
go build -o bin/hopaxis ./cmd/hopaxis
python3 -B sdk/tests/integration.py bin/hopaxis
```
