# 节点管理通道

在「节点运维 → 节点管理通道」查看每台 Node 最近一次上报的协议。通常沿用默认 mTLS 即可。若管理网络允许专用 SSH 加密通信而不支持 TLS，可开启独立 TCP。浏览器、用户门户、管理员 API 仍走 HTTPS。修改管理通道不会更改客户线路、转发协议或用户套餐计量。

## 选哪种连接

| 场景 | 设置 | 端口示例 |
| --- | --- | --- |
| 节点可以直连面板 | 保持原有 mTLS 或 WSS 路径 | 面板端口 9800 |
| 节点需要独立 TCP | 启用专用 TCP，设置节点地址 `tcp://manager.example.org:9801` | 面板端口加 1 |
| IX 只能连接前置 | 在[管理中继](management-relay.md)授权前置，按需选择 mTLS 或 TCP | 前置示例 19181 或 19182 |
| 管理网需要 HTTP Upgrade | 在高级设置开启 HTTP，地址用 `http://manager.example.org:9802` | 面板端口加 2 |
| 通过 HTTPS Upgrade 复用面板 | 在高级设置查看接入说明，地址用 `https://manager.example.org:9800` | 面板端口 9800 |

独立 TCP 和 HTTP 监听默认关闭。建议值按控制器的实际面板监听端口计算。例如面板使用 18888 时，建议 18889 和 18890。超出 65535 时手动选择可用端口。已保存的独立端口不会随面板端口迁移。请先核实服务商允许的管理网络、协议和来源。

## 在线开启和切换

1. 主管理员在「修改监听」勾选「启用专用 TCP」。首次启用预填 `0.0.0.0`，覆盖所有 IPv4 网卡。可以改为指定本机 IP 或 IPv6 地址。HTTP Upgrade 位于「高级设置」，首次启用预填回环地址 `127.0.0.1`。
2. 填写允许的来源 IP 或同地址族的 CIDR 网段，逗号分隔。留空表示任何来源都能尝试认证。经前置时，应在控制器放行**前置出口**，前置上的中继再限制到单个 IX 来源。防火墙、云安全组、容器端口发布需另行配置。
3. 核对设置，使用管理密码和已启用的动态验证码确认。保存即生效。新端口无法绑定时保留旧监听。变更已有监听需要额外确认，关闭端口会断开其连接，收紧来源也可能中断正在使用的管理链路。
4. 在一台节点上选择「设置地址」。填写节点可访问的控制器地址，不能把 `0.0.0.0` 当作连接目标。点击 TCP 按钮会填入当前浏览器主机名和 TCP 端口，存在 NAT、反向代理或分区 DNS 时请改成节点实际可达的地址。启用监听本身不会迁移现有节点。
5. 节点先用独立连接核验控制器指纹和往返回执，通过后再保存并切换。核对最新协议、回执时间和「管理通信」中的通知状态，再用「批量设置地址」迁移其他节点。一次最多 500 台，整批设置一起保存，各节点分别确认可达性。
6. 需要撤回时选择「恢复原管理路径」并确认。待实际回执更新后，再关闭旧监听。同一 IX 正在使用管理中继时，在「管理中继 → 主备设置」切回直连，避免同时维护两套路径。

### 连接异常排查

- **等待节点核验**。核对地址、端口映射、来源限制和节点时钟。新路径验证失败时原路径继续工作，节点稍后再试。已切换的固定地址后来失联时，不会自行改用其他协议。先恢复可达入口，或在节点本机调整固定地址。
- **设置地址按钮不可用**。请检查节点是否已登记并支持新通道，是否已设置本机固定地址、代理、强制 direct / wss 或中继路径。
- **已启用但监听失败**。重启后本机地址不存在或端口被占用时，面板仍可启动。检查「修改监听」中的地址，改用可用的本机 IP 和端口。
- **收发合计与账单不同**。本页按当前监听实例显示连接数和收发的字节，重开监听或重启控制器后重新计数。一个节点可能同时持有上报和事件流连接。按节点的累计管理流量请看「管理通信」。若经过计费网卡，管理流量也可能占用机器额度。

## 首次登记与本机固定地址

普通直连默认无需新增参数。若必须经独立通道完成首次登记，用预先登记的单节点 ID 和单次令牌，保留原控制器逻辑地址与公钥指纹。独立地址不接收路径、查询参数或内嵌凭据。

```sh
hopaxis node --controller https://manager.example.org:9800 \
  --management-address tcp://manager.example.org:9801 \
  --id ix-a --fingerprint "$CONTROLLER_PIN" \
  --data /var/lib/hopaxis/node --token-file /run/secrets/hopaxis-enrollment
```

`--management-address` 或 `HOPAXIS_MANAGEMENT_ADDRESS` 固定本机管理地址，禁止面板远程替换。请勿叠加代理、管理中继或强制 direct / wss。使用已授权的 TCP **中继**首次登记时，改由安装向导生成 `--controller tcp://前置地址:端口`，不再另填固定地址。批量发现、单行认领、续办及安装包下载继续使用各自的原有流程。

控制器启动参数 `--node-tcp-listen 127.0.0.1:9801`、`--node-http-listen 127.0.0.1:9802` 或环境变量 `HOPAXIS_NODE_TCP_LISTEN`、`HOPAXIS_NODE_HTTP_LISTEN` 可固定相应监听。参数优先于面板设置，该项仅能在主机上更改。面板配置保存在控制器本机数据目录的 `node-listeners.json`。外部主库切换或更换主机时请逐机检查网卡、来源限制和端口。

## 身份验证与协议

独立 TCP、HTTP Upgrade 和 HTTPS Upgrade 使用同一 HopAxis 控制流，底层使用 Go [SSH 传输库](https://pkg.go.dev/golang.org/x/crypto/ssh)的密钥交换、AES-GCM 与自动换钥。首次登记以单次令牌对本次握手挑战提供 HMAC 证明。已登记节点出示证书并证明持有对应私钥，控制器核验签发链、有效期、身份和撤销状态。专用通道只接受节点管理消息，不提供终端、通用端口转发或管理员登录。

专用 TCP 直接建立 SSH 加密连接。HTTP(S) 入口要求二进制 WebSocket Upgrade。反向代理需原样转送 `/api/v2/node/secure` 并支持双向长连接。独立 HTTPS 反代证书可通过 `--management-ca` 配置受信任的 CA 并核对主机名，内层仍校验原控制器公钥。业务链路是否使用 TLS 由业务配置单独决定。

## 面板 API

以下接口限主管理员浏览器会话。修改请求需附带 `confirm: true`、管理密码 `password` 和启用时的动态验证码 `otp`。请勿在日志中保存这些值。

| 请求 | 用途 |
| --- | --- |
| `GET /api/v2/security/listeners` | 返回版本、面板端口及 TCP、HTTP 各自的启用状态、绑定地址、来源、实际运行状态、主机锁定状态和计数 |
| `POST /api/v2/security/listeners` | 发送当前 `version` 和要修改的 `tcp` 或 `http` 对象，每项包含 `enabled`、`address`、`allow`。变更已有监听时同步确认 `interrupt: true` |
| `GET /api/v2/security/channels` | 查看节点实际协议 `live`、已下发设置 `desired` 和监听状态 `listeners` |
| `POST /api/v2/security/channels` | 单台传 `node` 和 `version`，批量传 `nodes` 形式的节点 ID 到版本号映射，二选一。共同字段 `address` 为空时恢复原管理路径 |

首次设置节点地址使用版本 0。版本过期或任一节点不可用时，先刷新再核对。中继审批使用[管理中继 API](management-relay.md#管理-api)。

## 本地验证

以下测试只使用临时身份与回环地址。在仓库根目录将二进制路径换为本次构建的程序。

```sh
python3 -B scripts/test_channel_listeners.py --binary bin/hopaxis
python3 -B scripts/test_management_relays.py --binary bin/hopaxis --tcp
python3 -B scripts/test_trust_paths.py --binary bin/hopaxis
```
