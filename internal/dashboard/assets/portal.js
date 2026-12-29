import {mountTickets,newTicket} from './tickets.js'
import { loginActions, securityActions, loadSecurity, callback } from './federation.js'
import { html, $, icon, button, notice, input, select, status, details } from './ui.js'
import { open, close, notify, copyFrom, back, guarded } from './sheet.js'
import { request, ui } from './state.js'
import { money, when, row, empty, subscriptions, orderRows, withdrawals, ledger, tickets, commonActions, amount, cents, key, planDetails, ticketBody } from './commerce-view.js'
import { installI18n, t } from './i18n.js'
import accountLimits from './account-limits-portal.js'
import renewals from './renewals.js'
import telegram from './tg-portal.js'
import discord from './discord-portal.js'
import metered from './metered-portal.js'
import selfservice from './selfservice-portal.js'
import bulletins from './bulletin-portal.js'
import notices from './customer-notice.js'

installI18n()
const root=$('#portal')
const sessions=typeof BroadcastChannel==='function'?new BroadcastChannel('hopaxis-portal'):null
const changed='登录状态已变更，请重新登录。'
const rolledBack='订单已回退，请核对余额。'
const password=html`type="password" minlength="12" autocomplete="new-password" required`
let data,registration=false,create=false,section='subs',timer,session=0,revision=0

function header(signedIn=false){
 return html`<header class="portal-header">
  <div class="brand"><img alt="" width="35" height="35" src="/assets/logo.svg">HopAxis</div>
  <button type="button" class="btn small plain" data-language>${icon('globe')}语言</button>
  ${signedIn&&html`<div class="actions">
   ${button('refresh','刷新','refresh','small plain')}
   ${button('security','账户安全','lock','small plain')}
   ${button('password','改密','key','small plain')}
   ${button('logout','退出','logout','small plain')}
  </div>`}
 </header>`
}
function clearSession(){
 session++
 revision++
 clearTimeout(timer)
 section='subs'
 data=null
 close()
 $('#toast').classList.remove('visible')
 $('#toast').replaceChildren()
 root.replaceChildren()
}
function login(msg='',success=false){
 clearSession()
 root.innerHTML=html`${header()}<form id="portal-login" class="biz-auth glass">
   <h1>${create?'创建账户':'用户登录'}</h1>
   ${input('邮箱','email','',html`type="email" required autocomplete="username" autocapitalize="off" spellcheck="false"`)}
   ${input('密码','password','',create?password:html`type="password" autocomplete="current-password" required`,create?'12–72 字节':'')}
   ${create&&input('邀请码（可选）','invite')}
   ${!create&&loginActions()}
   ${success&&html`<div class="notice" role="status" data-i18n>${msg}</div>`}
   <div id="login-error" role="alert" class="error" ${!msg||success?'hidden':''}>${!success&&t(msg)}</div>
   <button class="btn primary" type="submit">${create?'注册账户':'登录'}</button>
   ${registration&&button('switch',create?'已有账号，返回登录':'创建账户','','plain')}
 </form>`
}

const pending=(state,plan)=>state.orders.some(o=>o.state==='pending'&&(!plan||o.plan===plan))
function plans(data){
 const list=data.plans.filter(p=>p.enabled&&p.valid&&(p.body.public||data.grants.some(g=>g.plan===p.id)))
 return html`${notice('每个套餐独立分配入口，续费会延长期限，不会重置已用流量。')}
  ${list.map(({body:p,id})=>{
   const renew=data.subscriptions.some(s=>s.plan===id&&s.expires>Date.now()/1000)
   return row(p.name,planDetails(p),pending(data,id)?status('处理中','warn'):button('buy',renew?'续费':'购买','add','small primary',id))
  })}
  ${!list.length&&empty('没有可购买的套餐，请联系管理员。')}`
}
function rewards(data){
 const account=data.accounts[0]
 return html`<div class="between"><h3>邀请好友</h3>${button('biz-copy','复制邀请码','copy','small',account.invite)}</div>
  ${details([['邀请码',account.invite],['已邀请',account.invitations],['返佣比例',data.settings.affiliate_bps/100+'%'],['可申请额度',money(Math.min(account.cents,account.available_commission))]])}
  <p>好友注册时填写邀请码，按其购买套餐实际使用的余额计算奖励。开通成功后奖励进入可用余额。</p>
  ${data.settings.withdrawal&&button('withdraw','申请提现','next','plain')}
  ${withdrawals(data,false)}`
}
function mySubscriptions(data){
 const browse=button('browse','查看可购套餐','package',data.subscriptions.length?'plain':'primary')
 if(data.subscriptions.length)return html`${subscriptions(data,false)}${browse}`
 return html`<div class="portal-empty">
   ${icon('routes')}<h3 data-i18n>暂无订阅。</h3>${browse}
 </div>`
}

// Only the selected section mounts its account-scoped API.
const groups=[
 {label:'订阅管理',icon:'package',items:[
  {id:'subs',label:'我的订阅',view:mySubscriptions},
  {id:'plans',label:'选购套餐',view:plans},
  renewals,
  {...selfservice,id:'selfservice',label:'自助转发',view:data=>selfservice.view(data.accounts[0].id)},
 ]},
 {label:'账户与计费',icon:'card',items:[
  {id:'billing',label:'订单与余额',view:data=>html`${orderRows(data,false)}${ledger(data,false)}`},
  metered,
  accountLimits,
  {id:'rewards',label:'邀请奖励',view:rewards},
 ]},
 {label:'消息与支持',icon:'bell',items:[
  bulletins,
  {...notices,badge:data=>data.customer_notices?.unread},
  {id:'tickets',label:'工单',view:data=>tickets(data,false),mount:mountTickets,visible:data=>data.settings.tickets},
  {...telegram,visible:d=>d.apps?.bots!==false},{...discord,visible:d=>d.apps?.bots!==false},
 ]},
]
const modules=groups.flatMap(group=>group.items)
const available=item=>!item.visible||item.visible(data)
function navigation(){
 return html`${groups.map(group=>html`<div class="portal-group" role="group" aria-label="${group.label}">
  <div class="portal-caption" aria-hidden="true">${icon(group.icon)}<span data-i18n>${group.label}</span></div>
  <div class="tabs">
   ${group.items.filter(available).map(item=>{
    const count=item.badge?.(data)
    return html`<button type="button" data-do="tab" data-id="${item.id}" aria-pressed="${String(item.id===section)}"
       aria-controls="portal-content">${item.label}${count>0&&html`<span class="portal-count">${count}</span>`}</button>`
   })}
  </div>
 </div>`)}`
}
function show(id){
 const item=modules.find(m=>m.id===id&&available(m))
 if(!item)return
 section=id
 for(const btn of root.querySelectorAll('[data-do=tab]'))btn.setAttribute('aria-pressed',String(btn.dataset.id===section))
 const panel=$('#portal-content')
 panel.innerHTML=html`<h1 class="sr-only" data-i18n>${item.label}</h1>${item.view(data)}`
 if(item.mount)mount(item,panel.lastElementChild)
}
// Each render replaces the panel contents. Neither a late error nor a callback
// from an old sheet may refresh, clear or replace the new section.
async function mount(item,box){
 try{
  await item.mount(data,()=>box.isConnected&&refresh())
 }catch(e){
  if(!box.isConnected)return
  if(e.status===401)login(changed)
  else notify(e.message,true)
 }
}
function draw(previous,quiet){
 const account=data.accounts[0]
 if(!previous){
  root.innerHTML=html`${header(true)}
   <section class="surface portal-shell">
    <div class="biz-account">
     <small><span translate="no">${account.email}</span> · <span data-i18n>余额</span></small>
     <h2 id="portal-balance"></h2>
     <div class="actions"><a class="btn primary" href="/pay">充值</a>${button('redeem','兑换','add')}</div>
    </div>
    <nav id="portal-nav" aria-label="用户中心"></nav>
    <div class="portal-detail">
     <div id="portal-order" role="status"></div>
    <div id="portal-bulletin"></div>
     <section class="biz-section" id="portal-content"></section>
    </div>
   </section>`
 }
 $('#portal-balance').textContent=money(account.cents)
 $('#portal-bulletin').innerHTML=bulletins.banner(data)
 const waiting=pending(data)
 $('#portal-order').innerHTML=waiting?notice('订单已受理，等待节点确认。请勿重复下单。'):''
 const ticketsChanged=previous?.settings.tickets!==data.settings.tickets
 const unreadChanged=previous?.customer_notices?.unread!==data.customer_notices?.unread||previous?.bulletins?.version!==data.bulletins?.version
 const changedApps=JSON.stringify(previous?.apps)!==JSON.stringify(data.apps)
 const pay=$('.biz-account [href="/pay"]')
 if(pay)pay.hidden=data.apps?.payments===false
 if(!previous||ticketsChanged||unreadChanged||changedApps)$('#portal-nav').innerHTML=navigation()
 if(!modules.some(item=>item.id===section&&available(item))){close();section='subs'}
 // Focus and order checks must not erase a one-time code or a form in progress.
 if(previous&&quiet&&modules.find(m=>m.id===section).mount){
  const needsUpdate=(section==='notices'||section==='bulletins')&&unreadChanged||section==='renewals'&&pending(previous)!==waiting
  if(ui.editing||!needsUpdate)return
 }
 show(section)
}

function unavailable(error,receipt=''){
 clearTimeout(timer)
 close()
 root.innerHTML=html`${header()}<div class="biz-auth surface">
   <h1 data-i18n>用户中心</h1>
   ${receipt&&html`<p data-i18n>${receipt}</p>`}
   <p class="error" role="alert">${error.message}</p>
   ${button('retry','重试','refresh','primary')}
 </div>`
}
function schedule(delay=100){
 clearTimeout(timer)
 if(!data||document.hidden||!$('#portal-content'))return
 timer=setTimeout(()=>ui.busy?schedule(400):refresh(true),delay)
}
async function refresh(quiet=false,receipt=''){
 const version=++revision
 clearTimeout(timer)
 let state
 try{state=await request('/portal/state')}
 catch(e){
  if(version!==revision)return
  if(e.status===401){login(data?changed:'');return false}
  unavailable(e,receipt)
  return
 }
 if(version!==revision)return
 if(!state.accounts?.[0]||data&&state.accounts[0].id!==data.accounts[0].id)return login(changed)
 const previous=$('#portal-content')&&data
 data=state
 draw(previous,quiet)
 if(pending(state))schedule(3000)
 else if(state.bulletins?.next_in>0)schedule(Math.min(2147483000,state.bulletins.next_in*1000))
 if(quiet&&previous&&pending(previous)){
  const failed=state.orders.some(o=>o.state==='failed'&&previous.orders.some(p=>p.id===o.id&&p.state==='pending'))
  if(failed)notify(t(rolledBack),true)
 }
 return true
}
async function start(){
 const version=session
 try{
  const [options,security]=await Promise.all([request('/portal/options'),loadSecurity()])
  if(version!==session)return
  registration=options.registration
  // The federation callback can also confirm a login with no existing cookie.
  if(await refresh()===undefined)return
  callback(security,()=>{sessions?.postMessage(null);return refresh()})
 }catch(e){
  if(version===session)unavailable(e)
 }
}
// A transaction and the identity in its confirmation sheet use one snapshot.
function accountSheet({body,confirm,...options}){
 const {id,email}=data.accounts[0]
 open({...options,body:html`${details([['账户',email]])}${body}`,confirm:d=>confirm(d,id)})
}
// Ignore late failures too. An old sheet's request must never write an error
// into a new login form through the shared submit handler.
async function post(path,payload,done){
 const version=session
 let result
 try{result=await request(path,payload)}
 catch(e){if(version===session)throw e;return}
 if(version===session)return done(result)
}
function send(payload,msg){
 return post('/portal/action',payload,async result=>{
  close()
  const purchase=payload.action==='purchase'
  if(purchase)section='billing'
  if(!await refresh(false,purchase&&result.state==='failed'?rolledBack:msg))return
  const order=purchase&&data.orders.find(o=>o.id===result.id)
  if(purchase&&(order||result).state==='failed')notify(t(rolledBack),true)
  else notify(msg)
 })
}
function signOut(path,payload,message){
 return post(path,payload,()=>{
  sessions?.postMessage(null)
  login(message,true)
 })
}
const actions={
 ...securityActions,...Object.assign({},...modules.map(item=>item.actions)),
 ...commonActions(()=>data,(payload,msg)=>send({...payload,account:data.accounts[0].id},msg),false),
 close,back,copy:copyFrom,'hide-toast':()=>$('#toast').classList.remove('visible'),
 tab:id=>{if(id!==section)show(id)},
 browse:()=>{show('plans');$('#portal-nav [aria-pressed=true]').focus()},
 retry:()=>data?refresh():start(),
 refresh:async()=>{if(await refresh())notify('用户中心已刷新')},
 switch:()=>{create=!create;login()},
 logout:()=>signOut('/portal/logout',{},'已退出登录'),
 password:()=>accountSheet({title:'修改密码',apply:'保存',body:html`
  ${input('原密码','current','',html`type="password" required autocomplete="current-password"`)}
  ${input('新密码','password','',password,'12–72 字节，修改后需要重新登录。')}`,
  confirm:(d,account)=>signOut('/portal/action',{action:'password',...Object.fromEntries(d),account},'密码已修改，请重新登录。')}),
 buy:id=>{
  const p=data.plans.find(item=>item.id===id).body
  // Focus and order polling can update data while the confirmation stays open.
  const sub=data.subscriptions.find(s=>s.account===data.accounts[0].id&&s.plan===id)
  const subscriptionVersion=sub?sub.version:'0'
  const op=key()
  const periods=[p,...(p.periods||[])]
  const choose=periods.length>1||p.max_quantity>1
  const selection=d=>{
    const period=periods.find(v=>v.days===+d.get('period_days'))
    const quantity=+(d.get('quantity')??1)
    return {period_days:period.days,quantity,unit_price:period.price}
  }
  accountSheet({title:'确认购买',body:html`<h3>${p.name}</h3><p>${planDetails(p)}</p>
    ${sub&&details([['当前到期时间',when(sub.expires)]])}
    ${choose&&html`<div class="fields">
      ${select('购买周期','period_days',periods.map(v=>[v.days,v.days+' 天 · '+money(v.price)]),p.days)}
      ${p.max_quantity>1&&input('购买数量（期）','quantity',1,html`type="number" min="1" max="${p.max_quantity}" step="1" required`)}
    </div><p id="buy-subtotal" role="status"></p>
    ${notice('多期共用一条订阅，不增加入口或流量额度。自动续费和赠送仍按默认周期执行。')}`}
    ${input('抵扣码（可选）','coupon')}
    ${notice('确认后将从账户余额预扣套餐费用，抵扣码生效时仅扣减折后金额。分配失败并回退后返还。')}`,
    apply:'确认使用余额',confirm:(d,account)=>send({action:'purchase',account,id,subscription_version:subscriptionVersion,
      ...(choose?selection(d):{}),coupon:d.get('coupon').trim(),key:op},'订单已提交')})
  if(choose){
    const form=$('#sheet form'),summary=$('#buy-subtotal')
    const update=()=>{
      const {period_days,quantity,unit_price}=selection(new FormData(form))
      const valid=Number.isInteger(quantity)&&quantity>=1&&quantity<=(p.max_quantity||1)
      const total=unit_price*quantity
      const error=!valid?'请填写允许的购买期数。':total>100_000_000_000?'订单总价超过上限，请减少数量。':''
      form.elements.quantity?.setCustomValidity(error)
      summary.textContent=error||period_days+' 天 × '+quantity+' 期，共 '+period_days*quantity+' 天 · 抵扣前合计 '+money(total)
    }
    form.addEventListener('input',update)
    update()
  }
 },
 redeem:()=>accountSheet({title:'兑换余额',body:input('兑换码','coupon','',html`required`),apply:'兑换',confirm:(d,account)=>send({action:'redeem',account,coupon:d.get('coupon').trim()},'兑换成功')}),
 withdraw:()=>{
   const op=key()
   accountSheet({title:'申请返佣提现',body:html`${amount('金额（元）')}${notice('申请金额从余额扣除，管理员拒绝时退回。实际结算需联系管理员。')}`,apply:'提交申请',confirm:(d,account)=>send({action:'withdraw',account,amount:cents(d.get('amount')),key:op},'提现申请已提交')})
 },
 'biz-new-ticket':()=>data.ticket_tools?newTicket(send):accountSheet({title:'提交工单',apply:'提交',body:html`${input('主题','subject','',html`required maxlength="100"`)}
    ${ticketBody}${notice('请勿粘贴支付密钥、密码或令牌。')}`,confirm:(d,account)=>send({action:'create',...Object.fromEntries(d),account},'工单已提交')}),
}
document.addEventListener('click',e=>{
 const btn=e.target.closest('button[data-do]')
 if(!btn||!Object.hasOwn(actions,btn.dataset.do))return
 const version=session
 guarded(async()=>{
  try{
   const work=actions[btn.dataset.do](btn.dataset.id,btn)
   if(work?.then)btn.setAttribute('aria-busy','true')
   await work
  }catch(error){
   if(version===session)throw error
  }finally{
   btn.removeAttribute('aria-busy')
   if(version!==session&&!data&&btn.dataset.do!=='retry')close()
  }
 })
})
document.addEventListener('submit',e=>{
 if(e.target.id!=='portal-login')return
 e.preventDefault()
 guarded(async()=>{
  const version=session
  const d=Object.fromEntries(new FormData(e.target))
  if(create)return post('/portal/register',d,()=>{
   create=false
   login('注册成功，请登录。',true)
  })
  try{await request('/portal/login',d)}
  catch(error){if(version===session)login(error.message);return}
  if(version!==session)return
  sessions?.postMessage(null)
  await refresh()
 })
})
// Never adopt another tab's identity. Detach its old panels and close any
// confirmation immediately, including when a read or write is still pending.
sessions?.addEventListener('message',()=>{if(data||ui.busy)login(changed)})
window.addEventListener('focus',()=>schedule())
document.addEventListener('visibilitychange',()=>schedule())
window.addEventListener('session-expired',()=>login(changed))
window.addEventListener('pagehide',clearSession)
window.addEventListener('pageshow',event=>{if(event.persisted)location.reload()})
guarded(start)
