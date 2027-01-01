# 接入无公网 IX

先确认商家交付了什么。自管机器上的 Node 主动回连控制器，业务流量仍走已配置的入口、中转和落地。管理机自身需要转发时也单独安装 Node。

| IX 的实际条件 | 选用方式 | 能管理的内容 |
| --- | --- | --- |
| 有 VPS，可经私网访问控制器 | [直接回连](secure-channels.md)，默认 mTLS，也可使用专用 TCP | 节点、监听、端口池和用量 |
| 有 VPS，可访问可信 HTTP 或 SOCKS 代理 | [管理代理](automation.md#管理连接经过代理) | 管理连接经代理，业务独立转发 |
| 有 VPS，只能主动访问前置内网 | [管理中继 · 内网直连前置](management-relay.md)，可选 mTLS 或 TCP | 首次经内部站点下载或由 SSH 传输，后续走专用管理连接 |
| 有 VPS，不能主动出网，前置能 SSH 到 IX | [前置主动 SSH 到 IX](management-relay.md#前置主动-ssh-到-ix) | 一次授权后自动维护回环隧道，可经跳板安装 |
| 只交付固定地址和端口，不能安装程序 | 登记固定映射或[商家端口池](native-exits.md#商家端口池) | 固定路径或与自管 IX 混合主备，商家负责中转配置 |

同一 IX 登记一次。控制器统一下发配置，其他前置无需接管 IX 的管理凭据。A 和 B 走不同网段时，在 IX 的「按上游指定连接地址」中分别填写各自能拨通的地址。出口无法被动接入但能访问入口的，还可以配置[反向业务隧道](policies.md#反向隧道)。

## 通过当前控制台管理

在[节点安装包](node-packages.md)中核验文件。先部署前置，单独允许它作为管理中继，在「节点运维 → 管理中继」给目标 IX 绑定主用和可选备用路径。如果 IX 不能主动访问下载站，在[SSH 自动接入](ssh-install.md)选择前置跳板。反向模式需单独批准受限持续授权。中继只承担管理通信，业务入口和固定 IX 不随管理路径切换。

若 IX 管理网络只允许专用 SSH 加密通信，在控制器启用专用 TCP，给 IX 选择 [TCP 管理中继](management-relay.md#选择-tcp-管理中继)。前置自身可以沿用 mTLS。首次接入时向导直接使用获准的前置地址与端口，无需再叠加手工隧道。

下方手工示例使用 mTLS，供已有部署或需要自行管理隧道的环境使用。

## 自管机器的准备

按[离线安装](linux.md#离线安装)把 `hopaxis-offline-linux.tar.gz` 和外层校验清单送到 IX。校验解压后在 `hopaxis/` 下执行 `sudo sh install.sh node --offline .`。内置转发和 GOST 共享隧道不需要额外程序。若要使用外置 Realm 或 GOST 直转，再加 `--drivers`。

在「节点管理」登记 IX，示例业务地址为 `10.21.0.8`，端口池为 `23007,23011`。业务地址填前置能拨通的地址。将 SSH、管理连接和其他已有监听从端口池中排除。下面的地址、账号和端口需按实际环境替换。

## 方式一　直接走私网

假设控制器拥有私网 IP `10.20.0.5`，IX 允许主动访问它的 TCP 9800。控制器默认只监听回环，需按[原生部署](linux.md#启动控制器)设置 `HOPAXIS_LISTEN=10.20.0.5:9800` 并重启，或使用已有的私网监听。把访问范围限制到获准管理的来源。

在 IX 的 `/etc/hopaxis/node.env` 中使用 `HOPAXIS_CONTROLLER=https://10.20.0.5:9800`。直接跳到下方「登记与验收」。无需给 IX 分配公网 IP 或开放管理入站端口。

## 方式二　管理机通过跳板接入

下例从控制器所在 Linux 主机发起 SSH，经过前置 A（`192.0.2.10`）登录 IX。控制器继续监听 `127.0.0.1:9800`。IX 的 Node 连接同机的 `127.0.0.1:19810`，SSH 将连接送回控制器。两端的回环地址分属不同主机。此例使用原生 Node，桥接容器的回环地址与宿主机不同。

1. 在控制器主机准备专用低权限账号 `hopaxis-link`。以该账号保管两把专用 SSH 私钥。经可信渠道核实 A、IX 的主机密钥并录入该账号的 `known_hosts`。在 A 上仅授权跳板账号访问 IX 的 SSH 端口。IX 上允许隧道账号远程转发，限制 `PermitListen 127.0.0.1:19810`，保持 `GatewayPorts no`。参阅 OpenSSH [客户端配置](https://man.openbsd.org/ssh_config)和[服务端配置](https://man.openbsd.org/sshd_config)。
2. 将以下条目放入该账号的 `~/.ssh/config`，排在通用规则前。私钥及配置文件仅限该账号读取。

```sshconfig
Host hx-ix hx-jump
    BatchMode yes
    StrictHostKeyChecking yes
    IdentitiesOnly yes
    ForwardAgent no
    ExitOnForwardFailure yes
    ServerAliveInterval 30
    ServerAliveCountMax 3
Host hx-jump
    HostName 192.0.2.10
    User relay
    IdentityFile ~/.ssh/hx-jump
Host hx-ix
    HostName 10.21.0.8
    User tunnel
    IdentityFile ~/.ssh/hx-ix
    ProxyJump hx-jump
```

3. 在控制器主机用以下命令检查参数。第一条只展开配置。第二条建立前台连接，保持运行。若发起 SSH 的是另一台可信管理机，把 `-R` 最后的 `127.0.0.1:9800` 换成该管理机可访问的控制器私网地址及端口。

```sh
sudo -Hu hopaxis-link ssh -G -NT -R 127.0.0.1:19810:127.0.0.1:9800 hx-ix
sudo -Hu hopaxis-link ssh -NT -R 127.0.0.1:19810:127.0.0.1:9800 hx-ix
```

4. 通过另一个已授权的登录会话，在 IX 执行 `ss -lnt 'sport = :19810'`，确认只监听 `127.0.0.1:19810`。若地址为通配地址，停止隧道并检查服务端配置。此时在 IX 的 `node.env` 使用 `HOPAXIS_CONTROLLER=https://127.0.0.1:19810`。
5. 长期运行时可在控制器主机创建 `/etc/systemd/system/hopaxis-ix-link.service`。先退出前台隧道，避免重复占用端口。

```ini
[Unit]
Description=HopAxis management link to IX
Wants=network-online.target
After=network-online.target

[Service]
User=hopaxis-link
ExecStart=/usr/bin/ssh -NT -R 127.0.0.1:19810:127.0.0.1:9800 hx-ix
Restart=always
RestartSec=10s
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now hopaxis-ix-link
sudo journalctl -u hopaxis-ix-link -n 20 --no-pager
```

隧道由 OpenSSH 和 systemd 维护。A 故障会影响控制器与 IX 的管理连接，IX 上已生效的转发仍由本地 Node 维持。若 B 有独立业务路径，B 可以继续经该 IX 转发。普通固定线路不会自动切到其他 IX。若要让同一个前置在多台 IX 之间切换，参阅[内置多出口](native-exits.md)。

## 登记与验收

- 在「节点管理」签发一次性令牌，有效期 10 分钟。按[登记并启动 Node](linux.md#登记并启动-node)写入 `HOPAXIS_NODE_ID`、上面选择的 `HOPAXIS_CONTROLLER` 和 `HOPAXIS_FINGERPRINT`。两种路径都使用**控制器日志中的公钥指纹**。SSH 主机密钥单独核验。登记后保留节点数据目录。
- 检查 `sudo journalctl -u hopaxis-node -n 30 --no-pager` 和面板中的在线状态、驱动能力。SSH 监听成功仅证明本地端口已建好，仍须检查 Node 上报。首次登记完成后按部署说明清空令牌文件内容。
- 在前置 A、B 上分别确认至 IX 业务地址的可达性。前置使用域名时 `egress_ip` 留空即可[自动识别中转来源](ix-sources.md)。手填时只使用该单个 IP，请核对 IX 实际看到的业务源 IP，尤其是 SNAT 场景。
- 按[线路示例](routing.md#华南三入口示例)预览 A、B 共用 IX 甲的监听，确认来源、端口和目标。应用后从授权客户端分别通过两个入口验证真实业务响应。UDP 应使用能返回有效应答的测试服务。IX 到落地也必须有可用路径，域名目标还需要 IX 侧有可用 DNS。

## 方式三　只有商家映射

例如商家确认 `ix.example.net:35001` 只通往 `hk.example.org:443`，允许深圳 C 接入，支持 TCP 和 UDP。在「商家映射」登记商家分配的地址，填写上述两端、协议和前置 C，核实后再标记已确认。在模板中让 C 引用该映射。无需创建虚构的 IX 节点或签发令牌。

入口端口由本方管理。增加新落地时先向商家确认对应映射。固定映射可在入口查看业务量。池内端口按前置读写估算，支持账单校正和[阈值退出](dispatch-quota.md)。若商家只提供两台自管机器的私网互通，直接使用下一台机器的可达私网地址，无需额外商家映射。
