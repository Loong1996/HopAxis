# 用户中心全流程验收

从匿名访客打开站点首页开始，验证客户能否在同一站点完成注册、开通、使用、求助和退出。日常操作见[用户中心](portal.md)，下文使用一次性测试账户。

## 本机运行

需要项目所用版本的 Go、Node.js、Python 3、Python Playwright 和本机已安装的 Chromium（或 Chrome）、WebKit。先在仓库根目录构建，确保二进制内嵌当前面板。两个浏览器依次运行，可用 `--browser chromium` 或 `--browser webkit` 单独复测。

```sh
mkdir -p bin/next/test-20
export GOMAXPROCS=2 GOPROXY=off TMPDIR="$PWD/bin/next/test-20"
node --input-type=module --check < internal/dashboard/assets/portal.js
HOPAXIS_RUNTIME_TEST= HOPAXIS_PROFILE=full go test -p 2 -count=1 ./internal/dashboard ./internal/control \
  -run '^Test(Dashboard|AppAccessLightScopeAndPlugins|AppAccessCommerceAndLegacyTickets|CommercePortalIsolation|CommerceAccountSwitch|CommerceRenewalOptIn|CommerceRenewalPack|CustomerNoticePortal|CustomerNoticeEvents|SelfServiceIsolationAndReclaim|TicketToolsIsolation)$'
go build -p 2 -o "$TMPDIR/hopaxis-portal" ./cmd/hopaxis
python3 -B scripts/test_portal_journey.py --binary "$TMPDIR/hopaxis-portal" --browser both --screenshots "$TMPDIR"
```

每个浏览器先用 `--profile light` 启动轻量控制器，关闭后再启动完整模式控制器。两者使用独立临时目录、本机 HTTPS 和随机端口。完整模式另启临时 mTLS Node 和 TCP 回显服务，模板只允许回环地址。浏览器仅放行测试站点，忽略临时证书错误，不修改系统信任。管理员通过独立会话准备套餐、兑换码、授权和工单回复。客户操作走浏览器界面，脚本用客户接口复核结果。结束时回收进程和临时数据库。

## 验收要点

| 阶段 | 操作与可核对的结果 |
| --- | --- |
| 访客入口 | 轻量模式下根地址提示尚未开放，`/admin` 没有“进入用户中心”，直接访问 `/portal` 返回 404。完整模式可在根地址直接登录，也可在 `/admin` 用 Enter 进入 `/portal`。未开放个人注册的站点需要管理员先开通账户。 |
| 注册与登录 | 无效邀请码显示错误，改正后可注册。注册成功仍需登录，保留刚填写的邮箱，清空密码并聚焦密码框。密码错误时保留邮箱并显示原因。收到动态码提示时自动展开两步验证。客户登录后访问管理状态仍返回 401。 |
| 键盘与窄屏 | Tab 从邮箱到密码，从“兑换”到“跳到内容”。macOS WebKit 按 Option+Tab 访问按钮。Enter 启动操作，Esc 取消购买并回到原按钮。菜单变化触发刷新后，焦点仍在同一套餐的购买按钮。320 × 200 短屏下，“返回菜单”将当前栏目移入视口。 |
| 首购 | 从空订阅指引进入选购。零余额尝试购买会提示余额不足，订单数保持为零。兑换 20 元后选择两期，确认框合计 16 元。取消后重新打开，默认一期 3 天、8 元。确认时核对账户和订阅版本，节点确认后余额 12 元。 |
| 续费和加量 | 手动续费一期，原入口不变，到期时间延后 3 天，余额 4 元。分别开启、关闭自动续费并读取设置。额度用尽后购买 1 MiB 流量包，额度变为 2 MiB，期限和入口不变，原入口再次通过 TCP 回显。共三笔完成订单，余额 2.75 元。 |
| 自助转发 | 未授权时没有新建入口。授权后用端口池内剩余的端口创建规则，达到一条上限后隐藏新建操作。停用、重新启用并验证回显，删除后名额恢复。界面只展示授权别名及入口。 |
| 工单与消息 | 工单首次读取失败时，当前位置显示错误和“重试”。重试后可创建关联套餐的工单。管理员回复后，收件箱有提醒且不含工单主题，支持只看未读、单条和全部标为已读。客户可查看回复、关闭工单、给出 5 分评价。 |
| 跨标签与改密 | 保持续费确认框打开，在第二个标签退出。旧页清除邮箱、入口和确认框并提示重新登录。另一客户登录后看到零余额和空订阅。原客户重新登录时第二页清除旧身份。改密后原会话失效，用新密码登录，再退出。 |

## 如何复核流量不足

测试套餐每入口限 1 MiB，双向合计，不自动重置。向实际入口发送 448 KiB 并接收等量回显，等待 Node 报告 896 KiB。此时开启站内提醒，阈值设为 80%，收件箱显示“入口流量即将用尽”和整数百分比 87%。再发送并接收各 64 KiB，等待 Node 报告 `paused=quota`。把阈值调至 100% 触发重新检查，核对“入口流量额度已用尽”后再加量。

正常情况下[站内通知](customer-notices.md)对入口额度最多每 5 分钟检查一次。测试通过开启提醒、修改阈值触发检查，不改时钟或数据库。多入口套餐应逐入口核对 Node 上报，不能从合计月用量推算剩余额度。

## 证据与边界

终端逐阶段输出 `PASS`，失败时检查断言和页面错误。指定 `--screenshots` 后，Chromium 保存 `confirm-320.png`、`alerts-desktop.png`、`restored-375.png`、`ticket-320.png`，分别记录两期确认、余额与额度提醒、加量恢复和工单评价。

仅模拟一次动态码挑战响应和一次工单读取断网。未接入外部身份提供方、真实支付、邮件、机器人或 Webhook。自动续费的到期调度由 Go 专项测试覆盖。浏览器覆盖桌面和窄屏视口，未使用实体手机或屏幕阅读器。
