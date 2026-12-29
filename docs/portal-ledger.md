# 个人账单与导出

在 [用户中心](portal.md) 的「账户与计费」中打开「账单与导出」。登录客户可查询自己在控制器中保留的全部套餐订单和余额流水。「订单与余额」仍展示最近 200 条，两个栏目的数据来自同一套账目。

## 查找一笔记录

1. 选择「余额流水」或「套餐订单」。留空查询全部，也可以只填起始日期、结束日期或一个金额界限。修改条件后点「查询」，点「清除」可重新查询全部记录。切换类型会沿用日期和金额，清除方向或状态。
2. 日期和明细时间均按 **UTC** 显示。起止日都包含在内。例如北京时间 3 月 1 日 07:30 的记录属于 UTC 前一天。金额用人民币元，最多两位小数，包含上下限。查找扣减 12.34 元的流水，可把最低和最高金额都设为 12.34，并选「支出」。
3. 按写入顺序从新到旧查看，每页最多 50 条。点「上一页」或「下一页」继续浏览。新记录在下次查询时显示。如果订单在浏览或导出期间完成或回退，页面可能提示重新查询，以免汇总与明细不一致。
4. 「导出全部匹配项」从查询结果的第一条开始，包含其他页。页面分批读取数据，条数核对通过后生成一个 JSON 文件。取消、离开栏目或检测到登录变化会停止后续读取，未完成的文件不会下载。浏览器需容纳整个文件，记录很多时可按月分开导出。

## 核对金额

| 查看内容 | 日期与金额依据 | 摘要含义 |
| --- | --- | --- |
| 余额流水 | 记账时间和变动金额的绝对值。可选入账、支出或零金额 | 入账合计正向变动，支出合计负向变动的绝对值。净变动等于入账减去支出。每行余额为该笔发生后的余额。 |
| 套餐订单 | 创建时间和订单扣款额。可选处理中、已完成或已回退 | 分列已完成金额、处理中金额。已回退订单保留原扣款额供核对，两个合计均不含该笔。 |

**摘要覆盖所有匹配记录。** 预扣、回退返还各按实际发生时间记入流水，可能跨日。订单和流水不能相加计算支出。核对钱包变动请看流水。支付渠道的充值单状态在收银台查看，到账金额计入流水。按量用量明细见[按量账单](metered.md)。

## 下载文件

文件名为 `hopaxis-ledger.json` 或 `hopaxis-orders.json`。文件保留筛选条件、币种、摘要和明细。金额按人民币分记录，摘要金额为十进制字符串，避免大额合计丢失精度。时间戳为 Unix 秒。

- 每行含 `kind`、`at`、`cents`。流水的 `cents` 保留正负号，另有 `balance`。订单保留 `state`、订单号末 8 位 `order_suffix`，有期限和购买周期时附 `expires`、`term`。尾号可能重复，联系客服时可在页面核对完整订单号。
- 文件省略账户 ID、邮箱、完整订单号、套餐 ID 和名称、自由填写的备注、流水引用、服务与支付标识、会话和游标。金额、余额和时间仍属个人信息。请妥善保存，并在使用共享设备后删除下载文件。

## 接口与接入

`POST /api/v2/portal/ledger` 接收 `application/json`，请求体上限 4 KiB。查询不会触发购买、扣款或结算。只接受已启用账户的有效客户 Cookie。管理台登录和 API 密钥不能代替客户登录。服务端在读取事务内验证会话，使用会话所属账户限制明细和汇总。请求中的 `account` 用于核对页面上的账户。

| 字段 | 说明 |
| --- | --- |
| `account`、`type` | 必填。账户来自 `/portal/state` 的 `accounts[0].id`。类型为 `ledger` 或 `orders`。 |
| `from`、`to` | 可选 UTC 日期，格式 `YYYY-MM-DD`，始于 1970 年，结束日按次日零时之前计算。 |
| `min_cents`、`max_cents` | 可选非负整数分，单笔上限 100000000000 分。留空时省略或传 `null`。 |
| `state` | 流水支持 `in`、`out`、`zero`。订单支持 `pending`、`completed`、`failed`。留空表示全部。 |
| `session`、`cursor` | 首次查询省略。后续查询回传同一栏目的会话标记。翻页与导出必须同时提供标记和游标。 |
| `export` | 默认 `false`。设为 `true` 后每批最多 250 条，服务端返回脱敏明细。 |

首次响应包含 `summary`、`first`、`items` 和 `next`。翻页保留原条件，用 `next` 作为下一次请求的 `cursor`，空字符串表示末页。导出从 `first` 开始。每批响应外层的 `account`、`session`、`type` 和 `export` 用于校验，不写进下载文件的明细。页面只在当前栏目内存中保存筛选条件和游标。

游标绑定本次登录、账户和筛选条件。订单游标另会检查首次查询序号上限内的待处理订单数。参数错误或游标无效返回 400，登录失效或身份不符返回 401，状态变化返回 409。停用「用户与套餐」后接口返回 404。

后端随 `commerce` 模块自动注册。门户在 `portal.js` 的计费分组加入 `portal-ledger.js` 默认导出，栏目 ID 为 `ledger`。`portal.html` 引入 `portal-ledger.css`。外部主库使用 `internal/persist/statements.sql` 内的 `portal_ledger.go` 段，含 MySQL 字符串拼接适配。无需新表或运行依赖。

## 本机验证

使用临时 SQLite 和回环 HTTPS。浏览器用例需本机已有 Python Playwright 与对应浏览器。测试创建两个临时账户，以模拟账目验证超过 200 条的完整历史、日期与金额边界、登录切换、字面量文本和下载内容。不会提交真实交易。

```sh
mkdir -p bin/next/test-19
export TMPDIR="$PWD/bin/next/test-19" GOTMPDIR="$PWD/bin/next/test-19"
export HOPAXIS_DB_DRIVER= HOPAXIS_DB_DSN_FILE= HOPAXIS_RUNTIME_TEST= GOPROXY=off
go test -p 2 ./internal/control ./internal/persist -count=1 -run '^Test(PortalLedgerHistory|PortalLedgerIsolation|CommerceReports|ControllerLiteralCoverage|ControllerCatalog)$'
node --check internal/dashboard/assets/portal-ledger.js
node --check internal/dashboard/assets/portal-ledger-en.js
HOPAXIS_TEST_LEDGER_UI=chromium go test -p 2 ./internal/control -count=1 -run '^TestPortalLedgerBrowser$'
HOPAXIS_TEST_LEDGER_UI=webkit go test -p 2 ./internal/control -count=1 -run '^TestPortalLedgerBrowser$'
```
