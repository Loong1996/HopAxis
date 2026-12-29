import { html, $, makeID, select, input, notice } from './ui.js'
import { request } from './state.js'
import { yuan, titleFor, parseCents, orderRows, networkWarning } from './pay-common.js'

import {installI18n} from './i18n.js'
installI18n()

const content = $('#pay-body')
const message = $('#pay-message')
// A redirect can focus an order but never authenticates a payment.
let chosen = new URLSearchParams(location.search).get('order')
if (!/^HA[0-9a-f]{28}$/.test(chosen)) chosen = ''
history.replaceState(null,'',location.pathname)
const sessions=typeof BroadcastChannel==='function'?new BroadcastChannel('hopaxis-portal'):null
let state, account, draft, requestID, expiryTimer
let generation=0, busy=false, signedOut=false
function information(text, bad = false) {
  message.hidden = !text
  message.classList.toggle('bad',bad)
  message.textContent = text
}

// Remove expired links even if this tab stays open. Never infer settlement
// from the clock or issue another order on the user's behalf.
function expireQuotes() {
  clearTimeout(expiryTimer)
  let wait = Infinity
  for (const quote of content.querySelectorAll('[data-quote-until]')) {
    const remaining = Number(quote.dataset.quoteUntil)*1000-Date.now()
    if (remaining > 0) {
      wait = Math.min(wait,remaining)
      continue
    }
    quote.closest('.pay-row').querySelector('a')?.remove()
    quote.innerHTML = html`<small data-i18n>收银台入口已关闭，如已支付请联系管理员核对。</small>`
    delete quote.dataset.quoteUntil
  }
  if (Number.isFinite(wait)) expiryTimer=setTimeout(expireQuotes,wait)
}

// A hidden tab and a document entering the back/forward cache must not retain
// usable links. Discard responses started before the session check as well.
function clearView() {
  generation++
  busy=false
  clearTimeout(expiryTimer)
  state=null
  content.replaceChildren()
  content.inert=false
}
function signOut() {
  clearView()
  signedOut=true
  account=draft=requestID=null
  chosen=''
  information('请返回用户中心登录后再充值。',true)
}
function suspend() {
  if (signedOut) return
  const form=$('#pay-form')
  if (form && account) draft={provider:form.elements.provider.value,value:form.elements.value.value}
  clearView()
  information('正在核对订单…')
}
function recheck() {
  if (signedOut) return
  suspend()
  if (!document.hidden) run(load)
}
sessions?.addEventListener('message',recheck)
window.addEventListener('focus',recheck)
document.addEventListener('visibilitychange',recheck)
window.addEventListener('pagehide',suspend)
window.addEventListener('pageshow',event=>{if(event.persisted)recheck()})

async function load(version) {
  const next = await request('/pay')
  if (version!==generation) return
  // A payment tab belongs to the account that opened it. Never transfer an
  // existing draft, redirect or order list to a newly logged-in user.
  if (account && next.account!==account) return signOut()
  account=next.account
  state=next
  if (!account) state.orders=[]
  const {channels,min_cents,max_cents,orders} = state
  const current = orders.find(item=>item.id===chosen)
  content.innerHTML = html`
    <section class="surface block">
      <h2>新订单</h2>
      ${channels.length ? html`<form id="pay-form">
        ${select('支付方式','provider',channels.map(c=>[c.kind,titleFor(c)]),channels[0].kind)}
        ${input('充值金额（人民币）','value','',html`required inputmode="decimal" autocomplete="off" maxlength="10" placeholder="0.00"`,
          '每笔 ¥'+yuan(min_cents)+' – ¥'+yuan(max_cents))}
        <small id="mode-hint"></small>
        <button type="submit" class="btn primary" ${!account && 'disabled'}>创建待支付订单</button>
      </form>` : html`<p>暂未开放充值，请联系管理员。</p>`}
      ${notice('支付渠道返回后，刷新订单查看到账状态。遇到延迟请保留订单号，先核对原订单，避免重复支付。')}
    </section>
    <section class="surface block">
      <div class="between"><h2>最近充值</h2><button type="button" class="btn small" id="pay-refresh">刷新订单</button></div>
      ${orderRows(orders)}
    </section>`
  expireQuotes()
  const form = $('#pay-form')
  if (form) {
    const formAccount=account
    if (draft && channels.some(c=>c.kind===draft.provider)) {
      form.elements.provider.value=draft.provider
      form.elements.value.value=draft.value
    } else if (draft) requestID=null
    const hint=()=>{
      const opt=channels.find(c=>c.kind===form.elements.provider.value)
      $('#mode-hint').textContent=opt?.inline?'站内收银。请按订单显示的网络、收款地址和精确 USDT 数量支付。':opt?.network?networkWarning:opt?.live?'正式渠道。确认金额后再前往收银台。':'测试渠道。即使支付成功也不会增加余额。'
    }
    hint()
    form.addEventListener('change',hint)
    form.addEventListener('input',()=>{requestID=null})
    form.addEventListener('submit',event=>{
      event.preventDefault()
      if (busy || !formAccount || !form.isConnected) return
      let cents
      try {cents=parseCents(form.elements.value.value)}
      catch(e) {return information(e.message,true)}
      if (cents<min_cents||cents>max_cents) return information('请按显示的单笔范围填写金额。',true)
      const provider = form.elements.provider.value
      if (channels.find(c=>c.kind===provider)?.network && cents<2) return information('USDT 渠道的充值金额必须大于 0.01 元',true)
      run(async version=>{
        requestID ||= makeID('pay')
        const result = await request('/pay',{provider,cents,request_id:requestID,account:formAccount})
        if (version!==generation) return
        chosen = result.id
        requestID=null
        await load(version)
      })
    })
  }
  draft=null
  if (current) {
    $('#order-'+chosen)?.classList.add('chosen')
    $('#order-'+chosen)?.scrollIntoView({block:'nearest'})
  }
  information(!account ? '请返回用户中心登录后再充值。' :
    current?.status==='paid' ? '渠道已确认，余额已入账。' :
    current?.status==='pending' ? '订单待确认。已付款请等待渠道核验，勿重复支付。' :
    current?.status==='sandbox' ? '已完成测试，余额未变动。' :
    current?.status==='error' ? '创建订单失败，请核对渠道配置。' : '')
}
async function run(task) {
  if (busy || signedOut) return
  const version=generation
  busy=true
  content.inert=true
  information('正在核对订单…')
  try {await task(version)} catch(e) {
    if (version!==generation) return
    // A stale PayPal confirmation with another user's cookie returns 404.
    if (e.status===401 || e.status===404) signOut()
    else {
      // A proxy may send a non-JSON auth error. Without a trustworthy
      // response, hide previous orders and allow a read-only retry.
      if (!e.status || !state) {
        suspend()
        content.innerHTML=html`<button type="button" class="btn small" id="pay-refresh">刷新订单</button>`
      }
      information(e.message,true)
    }
    message.scrollIntoView({block:'nearest'})
  } finally {
    if (version===generation) {content.inert=false;busy=false}
  }
}
async function copyQuote(button) {
  const quote=button.closest('[data-quote-until]')
  const row=quote?.closest('.pay-row')
  const order=state?.orders.find(o=>'order-'+o.id===row?.id)
  if (!button.isConnected || busy || signedOut || document.hidden || !order?.address ||
      order.status!=='pending' || !(order.expires*1000>Date.now())) return expireQuotes()
  const feedback=quote.querySelector('[role=status]')
  const address=button.dataset.copyQuote==='address'
  try {
    await navigator.clipboard.writeText(address?order.address:order.usdt)
    if (button.isConnected) feedback.textContent=address?'已复制地址，请核对粘贴结果。':'已复制精确数量。'
  } catch {
    if (button.isConnected) feedback.textContent='无法访问剪贴板，请手动复制并核对。'
  }
}

content.addEventListener('click',event=>{
  const copy=event.target.closest('[data-copy-quote]')
  if (copy) return copyQuote(copy)
  if (event.target.closest('#pay-refresh')) run(load)
  const btn=event.target.closest('[data-confirm]')
  if (!btn) return
  const order=state?.orders.find(o=>o.id===btn.dataset.confirm)
  if (order && window.confirm('确认从已授权的 PayPal 订单扣款 ¥'+yuan(order.cents)+'？')) {
    if (!btn.isConnected) return
    run(async version=>{
      chosen=order.id
      await request('/pay/orders/'+chosen+'/confirm',{})
      if (version===generation) await load(version)
    })
  }
})
recheck()
