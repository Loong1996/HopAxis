# 门户登录与两步验证

用户访问 `/portal`。第三方登录和两步验证只影响用户中心，不授予控制器管理员权限。密码登录默认可用。第三方登录默认关闭，不向外部服务发送请求。用户中心的自助注册由独立的[账户设置](commerce.md)控制。

## 开启账户两步验证

登录后打开「账户安全 → 设置验证器」，重新输入当前密码。将设置密钥手动添加到自己的 TOTP 验证器中，保留 6 位、30 秒和 SHA-1 默认设置，在 5 分钟内用动态码确认。妥善保存首次显示的 8 个一次性恢复码，建议放在独立的密码管理器中。启用、关闭两步验证和解除第三方绑定会注销其他门户会话。验证器及控制器时钟应保持准确。

以后用密码登录时展开「已开启两步验证」，填写验证器当前动态码。通过第三方登录时也需要验证动态码。每个时间步的验证码只能成功使用一次，刚开启或登录后需等待下一次刷新。更换设备时，先用当前密码和新动态码或未用过的恢复码关闭，再重新设置。请在丢失验证器时至少预留两个恢复码，分别用于登录和关闭。无验证码或恢复码时，重设密码不会解除两步验证。

备份数据库包含验证器密钥、账号绑定和会话，请加密并严格限制访问。旧备份中的恢复码、会话、账号状态和绑定关系可能已过期或被撤销，恢复后必须复核。部署时不要在访问日志中记录回调的查询参数。

## 允许 Google 或 Telegram 登录

在[Google 官方 OIDC 文档](https://developers.google.com/identity/openid-connect/openid-connect)所述的 Web 应用客户端或 [Telegram BotFather 的登录设置](https://core.telegram.org/bots/telegram-login)中创建客户端。Telegram 用于登录的客户端密钥与消息通知的 Bot Token 分开配置。保留默认的 RS256 签名。注册以下精确回调地址，将示例源站替换为实际受信任的 HTTPS 地址。

| 平台 | 回调 |
| --- | --- |
| Google | `https://panel.example.com:9810/api/v2/portal/federation/callback/google` |
| Telegram | `https://panel.example.com:9810/api/v2/portal/federation/callback/telegram` |

为控制器设置环境变量 `HOPAXIS_FEDERATION_FILE`，值是控制器进程可读的私有 JSON 文件路径，文件权限使用 0400 或 0600。Docker 中应将文件只读挂载，确保容器中的服务用户可以读取。只配置所需的平台。凭据文件独立于数据库备份，必须单独保管。

```json
{
  "origin": "https://panel.example.com:9810",
  "google": {"client_id": "替换为 Web 客户端 ID", "client_secret": "替换为客户端密钥"},
  "telegram": {"client_id": "替换为 BotFather 的客户端 ID", "client_secret": "替换为登录客户端密钥"}
}
```

重启控制器并从配置的同一源站访问 `/portal`。配置无效时第三方授权保持关闭。如配置多域名，请使用指定域名和端口。登录与绑定只请求 `openid`，仅 Google 首次注册请求 `openid email`。授权码流程使用 PKCE S256，核对浏览器、state、签名、签发方、受众、nonce、签发和过期时间。授权状态保存在内存中，控制器重启后需要重新发起。

首次绑定需要先用已有账户登录，在「账户安全」内主动选择平台。授权返回后仍要在原浏览器、原登录会话内确认密码，已开启两步验证的用户还需输入动态码。登录使用事先绑定的提供方及身份编号，邮箱相同也不会自动合并或注册。授权发起后 5 分钟内返回，回到门户后 2 分钟内确认，失败后需重新发起。若提供方不回传必需声明，系统拒绝登录。停用外部配置不会自动移除数据库中的绑定，用户仍可在本地解除绑定。

## 用 Google 注册并首次设置密码

1. 管理员在「用户与套餐 → 设置」开启注册，再在「账户安全策略」勾选「允许 Google 首次注册」。两项默认关闭。请先核对邮箱域名白名单、注册人机验证和单设备登录策略。
2. 新客户在「创建账户」页完成所需人机验证，选择「通过 Google 注册」。门户只接受 Google 已验证的 Gmail，或邮箱域名与 Google Workspace 托管域吻合的地址。外部提供商验证的其他邮箱不能用于直接开户。Telegram 仅支持绑定和已绑定账号登录。
3. 返回原浏览器后核对邮箱，在两分钟内设置 12–72 字节的本地密码。邀请码从本浏览器 30 天内保存的邀请链接预填，可以修改或清空。确认时再次核对注册开关、策略版本和邮箱域名，按普通注册流程校验邀请关系。若有同邮箱用户或第三方身份已被占用，系统拒绝本次开户。请使用原方式登录后在「账户安全」单独绑定。
4. 注册成功后可直接使用密码或已绑定的 Google 账号登录。建议立即设置两步验证。后续登录仍执行动态码验证和单设备策略。

资料、头像、账号恢复和临时支持的操作步骤见[客户账户管理](customer-accounts.md)。

## 本地验证

```sh
go test -race ./internal/federation ./internal/control -run 'Test(OnlyPrivateSettings|OIDCWithLocalProvider|PortalFactors|Federation)'
make build
python3 -B internal/federation/testdata/factors.py bin/hopaxis
```

签名测试使用本地模拟身份服务。浏览器回归使用临时 HTTPS 控制器，依赖 Python Playwright、Chrome 和 WebKit。生产第三方凭据、外部平台回调和受信任域名需要在实际部署环境单独验证。

