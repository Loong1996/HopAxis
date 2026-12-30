import { html, $, makeID, select, input, notice } from './ui.js'
import {request} from './commerce-request.js'
import { yuan, titleFor, parseCents, orderRows, networkWarning, paidAmount, priceSummary, paymentScenes } from './pay-common.js'

import {installI18n,t} from './i18n.js'
installI18n()

const content = $('#pay-body')
const message = $('#pay-message')
// A redirect can focus an order but never authenticates a payment.
let chosen = new URLSearchParams(location.search).get('order')
if (!/^HA[0-9a-f]{28}$/.test(chosen)) chosen = ''
history.replaceState(null,'',location.pathname)
const sessions=typeof BroadcastChannel==='function'?new BroadcastChannel('hopaxis-portal'):null
let state, account, draft, requestID, expiryTimer
let exact=false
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
  if (Number.isFinite(wait)) expiryTimer=setTimeout(expireQuotes,Math.min(wait,2147483647))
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
  exact=false
  chosen=''
  information('请返回用户中心登录后再充值。',true)
}
function suspend() {
  if (signedOut) return
  const form=$('#pay-form')
  if (form && account) draft={provider:form.elements.provider.value,value:form.elements.value.value,scene:form.elements.scene?.value}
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
  const next = await request(exact?'/pay?id='+encodeURIComponent(chosen):'/pay')
  if (version!==generation) return
  // A payment tab belongs to the account that opened it. Never transfer an
  // existing draft, redirect or order list to a newly logged-in user.
  if (account && next.account!==account) return signOut()
  if(!exact&&chosen&&next.account&&!next.orders.some(o=>o.id===chosen)){
    const old=await request('/pay?id='+encodeURIComponent(chosen))
    if(version!==generation)return
    if(old.account!==next.account)return signOut()
    const match=old.orders.find(o=>o.id===chosen)
    if(match)next.orders.unshift(match)
  }
  account=next.account
  state=next
  if (!account) state.orders=[]
  const {channels,min_cents,max_cents,orders} = state
  const current = orders.find(item=>item.id===chosen)
  content.innerHTML = html`
    <section class="surface block">
      <h2 data-i18n>新订单</h2>
      ${channels.length ? html`<form id="pay-form">
        ${select('支付方式','provider',channels.map(c=>[c.kind,titleFor(c)]),channels[0].kind)}
        ${input('充值金额（人民币）','value','',html`required inputmode="decimal" autocomplete="off" maxlength="10" placeholder="0.00"`,
          '每笔 ¥'+yuan(min_cents)+' – ¥'+yuan(max_cents))}
        <div id="pay-scene"></div><small id="mode-hint"></small><div id="pay-review" aria-live="polite"></div>
        <button type="submit" class="btn primary" ${!account && 'disabled'}>创建待支付订单</button>
      </form>` : html`<p data-i18n>暂未开放充值，请联系管理员。</p>`}
      ${notice(html`<span data-i18n>支付渠道返回后，刷新订单查看到账状态。遇到延迟请保留订单号，先核对原订单，避免重复支付。</span>`)}
    </section>
    <section class="surface block">
      <div class="between"><h2 data-i18n>最近收款与发放</h2><button type="button" class="btn small" id="pay-refresh" data-i18n>刷新订单</button></div>
      ${account&&html`<details class="fold" ${exact&&html`open`}><summary data-i18n>按单号查找</summary>
        <form id="pay-lookup" class="pay-history" autocomplete="off">
         ${input('支付订单号','lookup',exact?chosen:'',html`required minlength="12" maxlength="96" pattern="[A-Za-z0-9_\\-]{12,96}" spellcheck="false"`)}
         <button type="submit" class="btn small" data-i18n>查找支付单</button>
         ${exact&&html`<button type="button" id="pay-latest" class="btn small" data-i18n>最新订单</button>`}
        </form>
      </details>`}
      ${exact&&!orders.length?notice(html`<span data-i18n>未找到可查看的支付单。</span>`):orderRows(orders)}
    </section>`
  const find=$('#pay-lookup')
  find?.addEventListener('submit',e=>{
    e.preventDefault()
    if(busy||signedOut||!find.isConnected)return
    suspend()
    exact=true
    chosen=find.elements.lookup.value.trim()
    run(load)
  })
  $('#pay-latest')?.addEventListener('click',()=>{
    if(busy||signedOut)return
    suspend();exact=false;chosen=''
    run(load)
  })
  expireQuotes()
  const form = $('#pay-form')
  if (form) {
    const formAccount=account
    if (draft && channels.some(c=>c.kind===draft.provider)) {
      form.elements.provider.value=draft.provider
      form.elements.value.value=draft.value
    } else if (draft) requestID=null
    let quote
    const reset=()=>{
      requestID=null;quote=null
      $('#pay-review',form).replaceChildren()
      $('button[type=submit]',form).textContent='核对金额'
    }
    const hint=()=>{
      const opt=channels.find(c=>c.kind===form.elements.provider.value)
      const options=paymentScenes(opt)
      $('#pay-scene',form).innerHTML=options.length?select('支付场景','scene',options,draft?.scene||options[0][0]):''
      for(const opt of form.querySelectorAll('[name=scene] option'))opt.setAttribute('data-i18n','')
      if(options.length)$('button[type=submit]',form).textContent='核对金额'
      $('#mode-hint').textContent=opt?.inline?'站内收银。请按订单显示的网络、收款地址和精确 USDT 数量支付。':opt?.network?networkWarning:opt?.live?'正式渠道。确认金额后再前往收银台。':'测试渠道。即使支付成功也不会增加余额。'
    }
    hint()
    form.elements.provider.addEventListener('change',()=>{reset();hint()})
    form.addEventListener('input',reset)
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
        const order={provider,cents,request_id:requestID,account:formAccount}
        if(form.elements.scene){
          order.scene=form.elements.scene.value
          if(!quote){
            const preview=await request('/pay/preview',order)
            if(version!==generation||!form.isConnected)return
            quote=preview.quote
            $('#pay-review',form).innerHTML=html`${priceSummary(preview.price)}<small>本地付款时限 ${preview.payment_minutes||30} 分钟，入口可能提前失效。</small>`
            $('button[type=submit]',form).textContent='确认创建付款单'
            information('请核对支付场景、手续费及实付金额。')
            return
          }
          order.quote=quote
        }
        let result
        try{result=await request('/pay',order)}
        catch(error){if(form.isConnected&&error.status===409)reset();throw error}
        if (version!==generation) return
        chosen = result.id
        exact=false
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
    current?.delivery==='imported_review'||current?.status==='historical'?'此笔历史订单待原商户核实，请联系管理员。':
    current?.delivery==='manual'?'已核实收款，发放待人工核对。请保留订单号。':
    current?.status==='paid'&&current.subscription?current.delivery==='completed'?'套餐已发放，请返回用户中心查看。':'已核实收款，正在发放权益。':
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
        content.innerHTML=html`<button type="button" class="btn small" id="pay-refresh" data-i18n>刷新订单</button>`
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
  const query=event.target.closest('[data-inquire]')
  if(query){
    const id=query.dataset.inquire
    return run(async version=>{
      await request('/pay/orders/'+id+'/check',{account})
      if(version!==generation)return
      chosen=id
      await load(version)
    })
  }
  if(event.target.closest('a,[data-confirm],summary')){
    const order=state?.orders.find(o=>'order-'+o.id===event.target.closest('.pay-row')?.id)
    if(order?.expires&&order.expires*1000<=Date.now()){
      event.preventDefault()
      return expireQuotes()
    }
  }
  if (event.target.closest('#pay-refresh')) run(load)
  const cancellation=event.target.closest('[data-cancel]')
  if(cancellation){
    const order=state?.orders.find(o=>o.id===cancellation.dataset.cancel)
    if(order&&order.status==='pending'&&window.confirm(t('仅在尚未付款时取消。这会释放本地预占，不会关闭支付平台订单或发起退款。若已付款，请先查单。'))&&cancellation.isConnected){
      run(async version=>{
        await request('/pay/orders/'+order.id+'/cancel',{account,revision:order.revision,confirm:true})
        if(version===generation)await load(version)
      })
    }
    return
  }
  const btn=event.target.closest('[data-confirm]')
  if (!btn) return
  const order=state?.orders.find(o=>o.id===btn.dataset.confirm)
  if (order && window.confirm(t('确认从已授权的 PayPal 订单扣款')+' '+(order.price?paidAmount(order.price):'¥'+yuan(order.cents))+'?')) {
    if (!btn.isConnected || order.expires && order.expires*1000<=Date.now()) return expireQuotes()
    run(async version=>{
      chosen=order.id
      await request('/pay/orders/'+chosen+'/confirm',{})
      if (version===generation) await load(version)
    })
  }
})
recheck()
