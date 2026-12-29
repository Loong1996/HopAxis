# 套餐与按量资源库存

在应用中心启用「用户与套餐」。管理员可在「账户与计费」查看和补充两类库存。库存约束与[账户共享额度](account-limits.md)、入口端口、余额、购买授权分别检查。还有库存时，仍可能因线路变更、节点离线或余额不足而无法开通。

## 套餐

在「用户与套餐 → 套餐 → 新建套餐」选择计算方式和上限。上限填 0 表示不限。已发布套餐只允许增加有限库存，切换计算方式需新建套餐。原有套餐沿用在用订阅模式，不会把旧订单换算为累计销量。

| 方式 | 占用单位 | 到期、停用与续费 |
| --- | --- | --- |
| 在用订阅 `active`（默认） | 每个账户在该套餐的有效订阅占 1 个名额，最多 5000 个。 | 到期或停用结算后返还。已到期或停用后再购买要重新检查名额。有效期内续费可复用原名额，买多期也只占 1 个。 |
| 累计售出 `sold` | 每购 1 期占 1 份，最多 10 亿份。不同报价周期都按期数计算。赠送和自动续费每次各计 1 期，抵扣、免费和手动续费同样计数。 | 成功后永久计入，停用、到期和删除线路均不返还。库存不足会拒绝续费，包括自动续费。流量包和签到赠流量不消耗份数。 |

例如上限为 5，甲选 30 天 × 3 期，乙选 7 天 × 2 期。在用模式下有 2 个有效订阅，还可新增 3 个。累计模式下共售出 5 期，补货前不能继续购买或续费。两种模式均复用每个账户在该套餐的独立线路，详见[多周期购买](plan-periods.md)。

### 预占和回退

- 以提交订单时的事务校验库存、购买权限、报价和订阅版本。请求成功受理后，预占和扣款、订单、下发作业同时生效。余额不足或下发前检查失败会整体撤销。浏览和打开确认框不预占。
- 订单处于 `pending` 时保留预占，包括下发已完成但结算延后的订单。在用模式下，原订阅有效时续费不重复预占。若等待期间原订阅到期，续费订单继续保留这一名额。
- 开通或续费需在 5 分钟内收到全部确认。超时或失败后先等节点确认回退，再随退款结算释放库存。迟到的成功回执不能完成过期订单。结算中途失败会保留预占并重试，可在[订单与结算](commerce.md)中查阅告警处理。
- 套餐列表分别显示上限、在用或累计售出、预占和剩余。用户门户展示可见套餐的剩余名额或期数。满额的在用套餐仍可为有效订阅续费。购买时若他人先买走最后一份，请刷新后再确认。

### 套餐接口

管理员通过 `POST /api/v2/commerce/action` 的 `offer` 发布套餐。在原 `plan` 中增加 `"stock_mode":"sold","stock":100` 即可按累计售出限制 100 期。省略 `stock_mode` 或填写 `active` 沿用在用模式。发布仍需目录 `revision`。购买接口和 `subscription_version` 不变。

管理端 `GET /api/v2/commerce/state` 和门户 `GET /api/v2/portal/state` 返回 `plans[].inventory.mode` 和 `remaining`。剩余量为 0 表示没有新份额，−1 表示不限。管理端另有 `used` 和 `reserved`。原 `plans[].body.stock` 始终表示上限。

管理员点击套餐旁的「补货」，或向 `POST /api/v2/commerce/action` 提交如下请求。将 `id` 替换为套餐 ID，`expected_stock` 使用确认时的上限，`amount` 为正整数增量。下例将上限从 100 增至 120，不改变售价、授权或上下架状态。

```json
{"action":"restock","id":"plan_id_from_state","key":"restock_plan_001","expected_stock":100,"amount":20}
```

## 按量资源

在「按流量计费 → 按量资源库存」按开启入口计量的**线路模板 ID**设置库存和单用户规则上限。两个值均为 0–12000，分别填 0 表示不限。旧模板默认不限，旧授权按其原独立线路的模板和账户计入。新上限不能低于当前占用与预占。模板 ID 复用时沿用该 ID 保存的库存设置，请在授权前核对。

- 同一模板下，一个账户持有一条或多条按量独立线路只占 1 个账户名额。每条线路算 1 条规则，多个入口仍算 1 条。不同模板分别计算。普通线路、套餐和自助转发不占按量名额。
- 第一次授权在开通作业受理时预占名额和规则，确认后转为占用。同一账户追加授权只增加规则数。库存已满时，已有名额的账户仍可在规则上限内追加。开通作业确认期限为 5 分钟，失败须完成回退和结算才释放预占。
- 欠费、账号禁用、目标策略暂停以及管理员终止授权均不释放库存。终止且已停服的线路仍算持有。到「按流量计费」点击「删除已停服线路」并核对目录变更预览，确认删除后减少一条规则。只有删除该账户在同一模板下的最后一条按量线路，才释放账户名额。直接通过资源目录删除也遵循相同规则。
- 例如模板库存为 1，单用户上限为 2。甲开通两条线路后，甲不能再加第三条，乙也不能开第一条。甲终止并删除第一条后仍持有另一条，乙要等甲删除第二条或管理员补货。
- 库存与[按量端口保留和账单](metered.md)分别管理。终止结算后原端口即可释放。删除线路不会抹除既有账单、待补扣款或历史迟报。目标策略暂停也不会因补货而自动恢复。

### 按量接口

管理员从 `GET /api/v2/metered` 读取目录 `revision` 和 `resources[]`。每个资源含 `template`、`name`、`stock`、`rule_limit`、`stock_version`、`used`、`reserved`、`remaining`、`rules`。预占只统计首次开通中的账户，规则总数含预占。管理端和门户 `GET /api/v2/portal/metered` 的持有记录 `items[].inventory` 提供该账户在此资源的 `rules`、`rule_limit` 和资源 `remaining`。门户只返回本人授权，不提供模板、目标、资源目录或其他账户明细。

下列请求分别发往管理端 `POST /api/v2/metered`。每次使用最新目录版本和对应模板的库存设置版本。首次设置版本是字符串 `"0"`。修改库存后需重新读取版本。授权从所选线路确定模板，旧客户端可对从未配置库存的模板省略 `stock_version`。

```json
{"action":"inventory","key":"stock_set_0001","revision":2,"template":"tpl","stock_version":"0","stock":5,"rule_limit":2}
```

```json
{"action":"restock","key":"stock_add_0001","revision":2,"template":"tpl","stock_version":"version_from_get","amount":3}
```

```json
{"action":"grant","key":"stock_grant_0001","revision":2,"stock_version":"version_from_get","account":"account_id","service":"line_id","rate":{"price":100,"multiplier_milli":1000}}
```

补货和按量库存设置均需唯一请求键，使用 12–96 个英文字母、数字、下划线或短横线。网络超时请用原键原样重发。相同请求不会重复加库存或生成第二笔授权。同键变更原操作内容、使用过期版本、库存不足或规则超限会返回 409。修正请求前请先刷新核对实际状态。库存变更写入管理员审计，事件为 `commerce_restock`、`metered_inventory` 和 `metered_restock`。

## 隔离验证

使用临时 SQLite 数据、回环 HTTPS 和模拟节点回执。最后两项需本机已有 Python Playwright 和相应浏览器。

```sh
HOPAXIS_PROFILE=full go test -p 2 ./internal/control -run '^Test(Commerce|Metered|AccountAcceptanceMeteredPause|TargetPolicyAutoMeteredHoldAndDebt)' -count=1
HOPAXIS_PROFILE=full go test -race -p 2 ./internal/control -run '^Test(Commerce|Metered)Inventory' -count=1
HOPAXIS_PROFILE=full HOPAXIS_TEST_INVENTORY_UI=webkit go test -p 2 ./internal/control -run '^TestCommerceInventoryBrowser$' -count=1
HOPAXIS_PROFILE=full HOPAXIS_TEST_INVENTORY_UI=chromium go test -p 2 ./internal/control -run '^TestCommerceInventoryBrowser$' -count=1
```
