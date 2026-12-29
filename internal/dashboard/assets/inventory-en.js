import {english} from './i18n-en.js'

const messages={
 '库存计算方式':'Stock mode','在用订阅':'Active subscriptions','累计售出（按期）':'Total periods sold',
 '库存上限':'Stock limit','累计售出':'Sold','剩余可购期数':'Periods available','剩余新购名额':'Open slots',
 '预占':'Reserved','已售罄':'Sold out','新购和续费均按期数扣减库存。':'Purchases and renewals use one unit per period.',
 '在用订阅到期或停用后返还名额，上限 5000。累计售出按期数扣减，含续费和赠送，不随到期返还。发布后只可补货。':'Active slots (up to 5,000) return on expiry or termination. Sold periods include renewals and gifts and never return. After publishing, stock can only increase.',
 '确认后创建或续期一条独立线路，不扣余额。累计售出模式下赠送也扣减 1 期。':'Create or extend a dedicated route without charging the balance. A gift counts as one period in total sales.',
 '最大在用订阅数为 5000。':'The maximum number of active subscriptions is 5,000.',
 '请核对已上架套餐和剩余库存。':'Check listed plans and their remaining stock.',
 '补货':'Restock','套餐补货':'Restock plan','核对补货':'Review restock','确认补货':'Confirm restock',
 '新增可购期数':'Periods to add','新增订阅名额':'Subscription slots to add','已补货':'Restocked',
 '按量资源库存':'Metered resources','库存设置':'Stock settings','持有规则总数':'Total rules held',
 '每个计量模板按账户占用名额。暂停或终止授权仍占用库存，删除该账户最后一条线路后释放。':'Each account uses one slot per metered template. Paused and terminated routes count until the last route is deleted.',
 '已占用':'In use','剩余名额':'Open slots','剩余账户名额':'Open account slots','单用户规则上限':'Rules per account',
 '本账户持有规则':'Rules held by this account','已停服，删除对应线路后释放规则占用。':'Stopped. The rule still counts until the route is deleted.',
 '删除已停服线路':'Delete stopped route','按量资源补货':'Restock metered resource','新增账户名额':'Account slots to add',
 '新增账户名额占用':'Additional slots used','授权后规则数':'Rules after grant','确认库存变更':'Confirm stock change',
 '0 表示不限。上限不能低于当前占用和预占，修改不会终止已有授权。':'Zero means unlimited. The limit must cover existing usage and reservations. Changing it keeps existing grants.',
 '库存已更新':'Stock updated','按量资源库存不足，无法分配给新账户':'No slots available for new accounts.',
 '该账户已达到此按量资源的规则上限':'This account has reached the rule limit for this resource.',
 '线路已变化，请刷新页面后重新确认。':'The route changed. Refresh and confirm again.',
}
for(const [key,value] of Object.entries(messages))if(!Object.hasOwn(english,key))english[key]=value
