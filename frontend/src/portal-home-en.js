// Install customer-only strings before the portal starts its label observer.
import {english} from './i18n-en.js'

const messages = {
  '当前可选套餐已售罄。': 'All plans available to you are sold out.',
  欢迎回来: 'Welcome back',
  返回菜单: 'Menu',
  跳到内容: 'Skip to content',
  历史套餐: 'Former plan',
  '请从获准的网络连接。登录用户中心不会改变入口的访问权限。':
    'Connect from an allowed network. Signing in here does not grant network access.',
  '开通后，入口会显示在这里。': 'Your endpoints will appear here once your order is complete.',
  '选择套餐，核对期限、速率和每个入口的额度。':
    'Choose a plan and check the term, speed and quota for each endpoint.',
  '核对账户和价格，用余额确认购买。余额不足时可先兑换充值码。':
    'Check the account and price, then pay from your balance. Redeem a credit code first if needed.',
  '订单完成后，复制入口到客户端，从获准的网络连接。':
    'Once the order is complete, copy an endpoint to your client and connect from an allowed network.',
  '抵扣前余额不足，可使用抵扣码或先兑换余额。':
    'Your balance is below the list price. Apply a discount code or redeem credit first.',
  '从当前到期时间和现在中较晚的时间起续期，已用流量不清零，本期加量失效。':
    'Renewal starts at expiry or now, whichever is later. Used data carries over. Current data packs expire.',
  '重新购买后，入口可能改变。': 'Endpoints may change when you buy again.',
  有效订阅: 'Active plans',
  已分配入口: 'Assigned endpoints',
  最近到期: 'Next expiry',
  '7 天内到期': 'Within 7 days',
  '不足 1 天': 'Under 1 day',
  剩余: 'Remaining',
  天: 'days',
  到期: 'Expires',
  '本月已报用量 · 有效订阅': 'This month on active plans',
  当月已报入口用量: 'Reported this month',
  暂无用量数据: 'No usage data',
  '用量按 UTC 自然月汇总已上报数据，可能有缺口。各入口额度独立计算。':
    'Usage includes reports for the current UTC month and may be incomplete. Each endpoint has its own quota.',
  无可用入口: 'No endpoint',
  复制全部入口: 'Copy all endpoints',
  暂不可购买: 'Unavailable for purchase',
  专属授权: 'Private access',
  搜索套餐或入口: 'Find a plan or endpoint',
  订阅状态: 'Subscription status',
  搜索套餐: 'Find a plan',
  购买方式: 'Purchase type',
  新购: 'New purchase',
  匹配: 'Matches',
  清除: 'Clear',
  '没有匹配的记录。请修改关键词或清除筛选。': 'No results. Change your search or clear the filters.',
  '搜索订单号、套餐或金额': 'Order ID, plan or amount',
  '搜索流水备注、类型或金额': 'Note, type or amount',
  订单状态: 'Order status',
  收支方向: 'Direction',
  入账: 'Credits',
  支出: 'Debits',
  '筛选仅限本页，翻页保留条件。': 'Filters apply to this page and stay in place when you turn pages.',
  '订单与流水各显示最近 200 条，更早的记录可在历史中翻页查询。':
    'The latest 200 orders and balance changes are shown. Browse history for older records.',
  历史订单: 'Order history',
  历史流水: 'Full balance history',
  请手动复制: 'Copy manually',
}
for (const [key, value] of Object.entries(messages)) if (!Object.hasOwn(english, key)) english[key] = value
