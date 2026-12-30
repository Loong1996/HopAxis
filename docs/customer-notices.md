# 用户中心站内通知

新版站外订阅、签名公告、接收切换和多端登录见[消息与私聊授权](message-delivery.md)。

在「用户中心 → 站内通知 → 开启提醒」勾选「接收站内提醒」，设置阈值并保存。默认关闭，只有已登录的用户可以为自己的账户开启。关闭后停止生成新通知，仍可查看和标记历史。通知不触发扣款、续费、发信、机器人或 Webhook，也不会读取管理员通知配置。

## 什么时候收到提醒

用户登录、切回标签页或刷新用户中心时，控制器根据本次可见状态检查条件。每个账户保留最近 100 条，时间表示检测时间。持续满足同一条件不会重复提醒。已读不会解除去重，余额恢复后再次跌破阈值会新增一条。

| 范围 | 条件 |
| --- | --- |
| 余额 | 默认低于 10 元，设为 0 可关闭固定阈值。进入到期提醒窗口且已选自动续费时，余额低于单份续费价还会单独提醒 |
| 套餐 | 默认提前 7 天，可设 1 至 30 天。进入最后 24 小时和到期时分阶段提醒。停用的套餐不算过期 |
| 流量 | 任一在线入口达到已用额度百分比（默认 80%）、用尽或额度存储异常。采用节点实际额度报告和当前含加量的上限，分入口判断，不累加月流量 |
| 按量 | 本人授权有待扣款、暂停、开通回退、需核对或近期日账单计量缺口 |
| 订单 | 开启后创建的购买、赠送、自动续费、加量和停用订单成功或回退。没有创建订单的尝试不会被当作扣款失败 |
| 工单 | 当前可见且处于已回复状态的工单，按工单和最后更新时间去重。仅提示查看，不保存主题或正文 |

检查依赖门户刷新。离线时没有定时推送，长时间未打开门户可能错过短暂状态。订单和工单使用门户最近 200 笔和 100 条的可见范围，连续回复可合并为一次提醒。入口报告和按量账单最多每 5 分钟检查一次，变更额度阈值或重新开启后重新检查。未上报的用量不做估算。

## 接入

控制器由 `customer_notice.go` 注册接口。`internal/control/commerce_api.go` 的 `commerceState` 在 `result["subscriptions"] = subs` 之后调用以下逻辑，复用现有门户数据和事务。

```go
if !admin {
    if err := customerNoticePortal(tx, actor, cur, result); err != nil {
        return nil, err
    }
}
```

返回的 `customer_notices` 只含 `enabled` 和 `unread`。本模块不注册定时任务，不遍历全部账户。使用现有 KV 键 `customer-notices/v1/<账户 ID>`，无新表、SQL 白名单或依赖。未开启的账户只读自己的 KV。额外读取沿用续费、按量 KV 及现有账户套餐和节点主键查询。

门户引入 `import notices from './customer-notice.js'`。默认导出 `{id:'notices',label:'站内通知',view,mount,actions}`，在「消息与支持」分组注册以下条目。选中时使用 `view(data)` 和 `mount(data, refresh)`，动作分发沿用 `action(id, button)`。

```js
{...notices, badge: data => data.customer_notices?.unread}
```

## 接口

仅使用同源门户会话 Cookie。请求必须带页面快照的账户 ID，服务端在事务内重新确认会话。账户不匹配返回 401，跨源返回 403。写操作要求最近一次读取的版本，新通知到达或其他标签页操作后，旧版本返回 409，刷新后重新核对。

- `GET /api/v2/portal/notices?account=<账户 ID>` 返回 `account`、`version`、`settings`、`unread` 和按检测时间倒序的 `items`。每条含 `id`、`at`（Unix 秒）、`kind`、`title`、`detail`、`read`。读取不自动标记已读。
- `POST /api/v2/portal/notices` 接收不超过 4096 字节的 JSON，返回相同结构。以下为三次独立请求，每次需使用最新版本。余额单位为分，范围 0 至 100000000000，百分比范围 1 至 100。

```json
{"account":"ACCOUNT","version":"0","action":"settings","settings":{"enabled":true,"balance_cents":1000,"days":7,"percent":80}}
```

```json
{"account":"ACCOUNT","version":"VERSION","action":"read","id":"NOTICE"}
```

```json
{"account":"ACCOUNT","version":"VERSION","action":"read_all"}
```

本机验证可运行 `go test ./internal/control -run '^TestCustomerNotice' -count=1` 和 `node --input-type=module --check < internal/dashboard/assets/customer-notice.js`。
