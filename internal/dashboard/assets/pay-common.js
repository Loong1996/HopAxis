import { html, status, stamp } from './ui.js'

export const channels = { stripe:'Stripe Checkout', alipay:'支付宝', wechat:'微信支付', epay:'易支付', paypal:'PayPal' }
const networks = { tron:'TRON (TRC20)', ethereum:'Ethereum (ERC20)', binance:'BNB Smart Chain (BEP20)', polygon:'Polygon PoS', solana:'Solana', aptos:'Aptos', plasma:'Plasma' }
const inlineWarning = '请按上方网络和精确数量支付 USDT。粘贴后逐位核对地址，勿重复支付。到账以渠道确认为准。'
export const networkWarning = '请核对 USDT 网络和精确数量。请勿在收银台换链或换币，否则无法自动入账。'
const states = {
  creating:['正在创建','muted'],
  pending:['待确认','warn'],
  sandbox:['测试完成，未入账','muted'],
  paid:['已入账','ok'],
  error:['创建失败','bad'],
}
export const yuan = cents=>(cents / 100).toFixed(2)
export const titleFor = item => (item.network ? 'USDT · '+networks[item.network] : channels[item.kind || item.provider] || '支付渠道') + (item.live?'':' · 测试')
export function parseCents(value) {
  const match = /^([0-9]{1,7})(?:\.([0-9]{1,2}))?$/.exec(String(value).trim())
  if (!match) throw new Error('金额须为正数，最多保留两位小数。')
  return Number(match[1])*100 + Number((match[2] || '').padEnd(2,'0'))
}
export function orderRows(orders,admin=false) {
  return orders.length ? html`<div class="pay-orders">${orders.map(row=>html`<article class="pay-row" id="order-${row.id}">
    <div class="between">
      <strong>¥${yuan(row.cents)} · ${titleFor(row)}</strong>
      ${status(...(states[row.status]||['请核对','warn']))}
    </div>
    <small>${stamp(row.created*1000)} · 订单号 ${row.id}</small>
    ${admin && html`<small>用户 ${row.account}${row.transaction ? ' · 渠道流水 '+row.transaction : ''}</small>`}
    ${row.settled && html`<small>渠道确认时间 ${stamp(row.settled*1000)}</small>`}
    ${!admin && row.status==='pending' && row.usdt && (row.url || row.address) && html`<div data-quote-until="${row.expires}">
      <strong>${row.usdt} USDT</strong> · <small data-i18n>入口有效至</small> ${stamp(row.expires*1000)}
      ${row.address && html`<p>收款地址<br><code dir="ltr" translate="no">${row.address}</code></p>
        <div class="inline">
          <button type="button" class="btn small" data-copy-quote="address">复制地址</button>
          <button type="button" class="btn small" data-copy-quote="usdt">复制数量</button>
          <small role="status" aria-live="polite"></small>
        </div>`}
      <p data-i18n>${row.address?inlineWarning:networkWarning}</p>
    </div>`}
    ${!admin && row.status==='pending' && !row.address && html`<div class="inline">
      ${row.url && row.url.startsWith('https://') && html`<a class="btn small" rel="noopener noreferrer" target="_blank" href="${row.url}">前往收银台</a>`}
      ${row.qr && html`<details><summary>微信扫码支付</summary><img src="/api/v2/pay/orders/${row.id}/qr" alt="本订单微信付款码" width="256" height="256"></details>`}
      ${row.provider==='paypal' && html`<button type="button" data-confirm="${row.id}" class="btn small">已授权，确认扣款 ¥${yuan(row.cents)}</button>`}
      ${!row.url&&!row.qr&&html`<small>收银台入口已关闭，如已支付请联系管理员核对。</small>`}
    </div>`}
  </article>`)}</div>`:html`<p>暂无充值记录</p>`
}
