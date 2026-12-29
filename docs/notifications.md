# 通知与日报

控制台进入「运行监控 → 通知与日报」。只有管理员能修改或试发。默认关闭，无需为转发启用。

## 开启多个渠道

1. 点「配置通知」，选择发送方式、填写接收方及凭据，勾选「启用通知」。
2. 在同一表单切换发送方式，继续添加其他渠道。每种渠道可保存一个接收配置。表单保留当前编辑内容，所有渠道共用资源预警百分比、日报开关和 UTC 小时。
3. 点「保存设置」，确认启用的渠道。之后点每个渠道的「发送测试通知」，核对名称并确认。测试只向选中渠道发送一条消息。测试记录独立于自动告警，测试成功不会消除自动投递的待重试记录。
4. 单独停用时点该渠道的「编辑」，取消勾选并保存。停用或更换接收方会清除该渠道待重试消息和已通知状态。重新启用后按当前情况产生告警，其他渠道保持进度。

| 渠道 | 填写内容 |
| --- | --- |
| Telegram | Bot Token、会话 ID |
| Discord | `https://discord.com/api/webhooks/` 开头的完整 Webhook 地址 |
| SMTP 邮件 | 服务器及端口、发信邮箱、收件邮箱、授权码。465 使用 TLS，其他端口要求 STARTTLS |
| HTTPS Webhook | 完整 HTTPS 地址。控制器向其 POST JSON 对象，消息正文位于 `text` 字段，要求返回 2xx。不会跟随重定向 |

重新编辑时密钥框始终为空。留空可保留同一渠道的原密钥，修改 SMTP 服务器或发信地址时需重新提供授权码。关闭渠道会保留配置中的凭据。要废止凭据，请在相应服务上撤销或轮换。接收方可能看到节点名、线路名、告警及流量摘要，只使用受信任的服务。配置和日志保存在主库中，备份须加密保管。

## 自动投递与故障恢复

约每 30 秒检查一次。覆盖管理连接离线、驱动和计量异常、动态限速、受限入口、资源使用率、月流量预警及持续探测异常。告警发生、内容变化和解除时推送。日报汇总上一个 UTC 日已上报的入口用量。超过 18 条变化时只列前 18 条并附省略数，详情请在面板核对。

各渠道并行投递。一次投递失败后，保留该渠道的消息，至少 5 分钟后重试。成功渠道继续跟踪新变化，不重复投递本次已确认的消息。失败渠道恢复后先投递之前的消息，下一次检查按最新状态补发变化。等待期间的每次瞬时变化不单独排队。控制器重启后加载已保存的进度。远端已收到但未返回确认，或收到回执后本地写入失败，仍可能导致重复投递。

面板显示各渠道最近自动投递时间、待解除告警数量、失败原因和下次重试时间。最近 100 条发送记录包含单独的测试结果。控制器保留最近 1,000 条记录。

## Telegram 管理员私聊查询

这是独立的可选入口，默认关闭。配置面板中的 Telegram 告警不会开启查询，反过来也一样。仅允许一名管理员在机器人私聊里发送无参数命令。回复只有统计数字与采样信息，不包含主机名、地址、错误原文、密钥或其他业务内容，也不会启动探测、调用模型、更改线路或执行命令。

| 私聊命令 | 返回内容 |
| --- | --- |
| `/status` | 节点总数、在线、离线、待接入及上报异常和动态限速数量。在线仅反映管理心跳 |
| `/traffic` | UTC 今天已上报的入口接收和发送用量，缺失采样时显示提示 |
| `/alerts` | [状态看板](status.md)最近一次采样的未解除告警总数和分类。首次采样前或超过两分钟未更新时提示暂无近期采样。无需开放公开页 |

### 配置与停用

1. 准备一个专用机器人和经过核实的管理员数字用户 ID。生成独立的随机 Webhook 密钥，使用 32 至 256 个英文字母、数字、下划线或短横线。示例 `(umask 077 && openssl rand -hex 32 > /secure/telegram-webhook.secret)`，请使用新文件名并保证控制器进程只读可用。不要复用 Bot Token、面板密码或登录客户端密钥。
2. 仅在控制器配置 `HOPAXIS_TELEGRAM_ADMIN_ID=5000000001` 和 `HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE=/secure/telegram-webhook.secret`。将示例 ID 替换为实际正整数。Docker 部署需将密钥文件只读挂载到控制器容器内的对应路径。重启控制器后生效。ID 无效、文件缺失或格式错误时不会注册查询入口。
3. 为 `POST /api/v2/telegram/webhook` 提供可从公网接收的 HTTPS 地址，例如 `https://alerts.example.org:8443/api/v2/telegram/webhook`。Telegram 官方云端支持的 Webhook 端口为 443、80、88 和 8443。管理面板可保留 9810，另外使用受信任的入口仅转发上述回调路径，验证上游 TLS 并保留原始密钥请求头。不要给所有来访请求自动注入密钥，也不要记录密钥或放进 URL。Node 管理连接仍按原有双向 TLS 路径接入。
4. 通过机器人的 [setWebhook](https://core.telegram.org/bots/api#setwebhook) 配置 `url`、`allowed_updates=["message"]` 和 `secret_token`。最后一项填写密钥文件中的值，去除末尾换行。HopAxis 不代为注册或变更外部机器人。一个机器人只能使用一个回调地址，启用 Webhook 后无法同时使用 `getUpdates` 轮询。
5. 从指定管理员私聊发出 `/status` 验收。停用时先通过 [deleteWebhook](https://core.telegram.org/bots/api#deletewebhook) 删除回调，再移除控制器上的两个环境变量并重启。

每次请求校验 `X-Telegram-Bot-Api-Secret-Token`、发送用户与私聊 ID。知道密钥的人可以伪造来源，请限制读取权限，泄露后及时轮换。仅接受最近 120 秒、最多快 10 秒的普通私聊文字消息。群聊、机器人消息、转发、编辑、回复、主题、带参数或带机器人名的命令均不会获得答复。请求正文最多 16 KiB，读取与查询使用 4 秒预算。已认证入口限制为每秒 8 个更新，可短时突发 16 个。

每分钟最多受理 6 条查询。控制器只为查询进度写入主库，保存最近受理的 [更新 ID](https://core.telegram.org/bots/api#update) 和时间，供去重及限流使用。收据在后续成功受理时清理，重复消息不会再次回复。控制器通过 [Webhook 响应](https://core.telegram.org/bots/api#making-requests-when-getting-updates) 直接返回带内容保护的 [sendMessage](https://core.telegram.org/bots/api#sendmessage) 请求，不在后台另行发送。Telegram 不返回该请求的投递结果，若回调已处理但未收到消息，请稍后重新发出命令。

## 接口和验证

`GET /api/v2/notifications` 返回 `config.channels` 和按渠道名称索引的 `status`。`POST /api/v2/notifications` 一次提交完整 `channels` 数组、`version`、`daily`、`hour` 及 `threshold`。每项包含 `enabled` 和 `destination`，后者包含 `kind`、`server`、`user`、`recipient`、`secret`。省略已有渠道会移除该渠道的配置，提交前请核对全部内容。使用最新返回的 `version`，遇到 409 先刷新。已有单渠道配置自动读取，旧的单渠道提交格式在多渠道启用后会被拒绝，以免覆盖其他渠道。

`POST /api/v2/notifications/test` 指定 `kind` 和 `version`，例如 `{"kind":"webhook","version":2}`。只有单一已启用配置时可沿用旧的空对象请求。

本机测试使用内存投递函数和浏览器拦截，不联系真实通知服务。

```sh
go test -race ./internal/control -run 'TestNotice|TestTelegram' -count=1
go build -o bin/hopaxis ./cmd/hopaxis
python3 -B scripts/test_notifications.py bin/hopaxis
```
