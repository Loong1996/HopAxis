# Telegram 个人机器人

用户在门户生成一次性绑定码，再到指定机器人的私聊中绑定。默认只读，可查询余额、订阅用量、最近到期时间和自助规则。管理员查询继续使用单独的机器人。控制器不会主动联系 Telegram，也不需要保存机器人令牌。

## 部署

1. 为个人用户单独准备机器人。为 webhook 生成至少 32 字节的随机值并以十六进制或无填充 base64url 写入仅控制器可读的文件。文件内容须为 32–256 个英文字母、数字、下划线或连字符，允许末尾换行。不要复用管理员密钥、机器人令牌或登录凭据。
2. 将控制器环境变量 `HOPAXIS_TELEGRAM_USER_WEBHOOK_SECRET_FILE` 指向上述文件。只有设置 `HOPAXIS_TELEGRAM_USER_ALLOW_WRITES=1` 才允许申请启停。重启控制器使配置生效。密钥缺失、格式错误或与管理员 webhook 密钥相同时，个人 webhook 不注册。门户仍允许撤销绑定。
3. 通过 HTTPS 443 端口发布 `POST /api/v2/bots/telegram`，保留请求头 `X-Telegram-Bot-Api-Secret-Token` 和响应 JSON。不要记录请求体、响应体或密钥头。建议用反向代理为 Telegram 单独暴露这一路径，保持主机时间同步。
4. 由运营者在受信环境按 [Telegram setWebhook 文档](https://core.telegram.org/bots/api#setwebhook) 为个人机器人配置上述完整 HTTPS 地址、与文件内容相同的 `secret_token` 和 `allowed_updates=["message"]`。向用户公布核实过的机器人用户名。切勿把令牌或密钥写入 URL 查询参数、工单、截图或前端。
5. 旧管理员入口为 `POST /api/v2/telegram/webhook`，继续使用 `HOPAXIS_TELEGRAM_ADMIN_ID` 和 `HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE`。仅指定管理员能私聊查询 `/status`、`/traffic` 和 `/alerts`，个人写入开关不会扩展管理员命令。

依据 [Telegram 接收更新时响应请求的说明](https://core.telegram.org/bots/api#making-requests-when-getting-updates)，有效请求得到包含 `method=sendMessage`、个人私聊 ID、文本和 `protect_content=true` 的 JSON。Telegram 执行该请求，控制器得不到投递结果。没有收到回复时，请在门户核对绑定或变更状态。Telegram 能看到聊天内容，回复保护无法防止人工复制。

## 绑定、查询和撤销

在用户中心选择 Telegram → 生成绑定码。复制整条 `/bind 绑定码` 命令并在 5 分钟内发给指定机器人。使用普通私聊消息，不要转发、编辑或引用回复。刷新门户查看绑定结果。每个账户每分钟最多生成 3 次，重新生成后旧码作废。绑定码仅首次显示，持有它的人可完成绑定。

一个账户仅绑定一个 Telegram 用户，反向同样唯一。换号、设备丢失或怀疑泄露时，在门户解除绑定或作废绑定码。撤销也会清除待确认命令，已提交的任务继续执行。停用账户会阻止后续查询和操作，恢复账户前请核实原有绑定是否仍可信。

| 私聊命令 | 返回结果或操作 |
| --- | --- |
| `/help` 或 `/start` | 可用命令 |
| `/account` | 本人账户状态和余额 |
| `/usage` | UTC 本月仍启用、未到期的本人订阅入口累计上报字节，未上报部分不计入。按量账单和自助规则流量不在此汇总中 |
| `/expiry` | 未到期订阅数量及最近到期时间（UTC） |
| `/rules` 或 `/rules 2` | 本人自助规则编号、端口和当前生效状态，每页 12 条 |
| `/enable 编号` 或 `/disable 编号` | 仅在开启写入时生成待确认操作 |
| `/confirm 确认码` | 在同一私聊发送机器人返回的完整命令，60 秒内有效 |

启用会开放入口，停用会中断连接。核对编号、端口和操作后再确认。新申请替换上一条待确认操作。确认码只尝试一次，失败后需重新申请。提交时重新检查绑定、账户、目录版本、授权版本和规则归属。与[自助转发](selfservice.md)一致，启用还须校验模板、落地与端口，授权失效后仍可停用原有规则。不能新增、删除、修改目标、执行外部命令或操作他人规则。提交后以门户节点确认结果为准。

## 安全与排查

- 门户接口为 `GET /api/v2/portal/telegram` 和同路径 JSON POST。只接受用户登录会话。POST 传入当前 `account` 和 `action`（`issue` 或 `revoke`），服务端在事务中核实账户。GET 不会生成或回显码。
- 只接收本人私聊的原始文本，发送者 ID 须等于聊天 ID。拒绝机器人、群聊、频道私信、代发、转发、超出 120 秒或超前 10 秒的消息。拒绝携带查询参数的请求。密钥错误返回 403，格式错误的媒体类型返回 415。忽略的更新通常返回 204，避免 Telegram 重试。
- 个人入口每秒 8 次、突发 16 次，每个私聊每分钟最多受理 12 条符合格式的命令。更新 ID 和私聊消息 ID 的收据保留 180 秒，重启后仍可去重。绑定码和确认码使用安全随机数，KV 只保存摘要。审计记录不含聊天内容和凭据。
- 本机验证可运行 `go test ./internal/control -run '^TestTelegram' -count=1`。测试使用临时数据库、回环 HTTPS 和模拟节点，不向真实 Telegram 投递。
