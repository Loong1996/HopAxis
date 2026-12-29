import {mountTickets} from './tickets.js'
import { html,$,button,check,details,input,select,status,notice,tabs,title } from './ui.js'
import { catalog,request,ui } from './state.js'
import { open,ask,close,copyField,notify } from './sheet.js'
import { money,when,person,product,row,empty,subscriptions,orderRows,withdrawals,ledger,tickets,commonActions,amount,cents,key,planDetails } from './commerce-view.js'

const sections={accounts:'账户',plans:'套餐',orders:'订阅与订单',billing:'流水与券码',tickets:'工单',withdrawals:'返佣提现'}
let section='accounts',data
const integer=html`type="number" min="0" step="1"`
const password=html`type="password" minlength="12" autocomplete="new-password" required`
const labels=items=>items.map(i=>[i.id,i.name||i.id])
const accountOptions=()=>data.accounts.map(a=>[a.id,a.email])
const planOptions=account=>data.plans.filter(p=>p.enabled&&p.valid&&(p.inventory?.remaining!==0||
 p.inventory.mode==='active'&&data.subscriptions.some(s=>s.account===account&&s.plan===p.id&&s.expires>Date.now()/1000))).map(p=>[p.id,p.body.name])
function view(){
 return html`${title('用户与套餐','用户门户独立登录，按账户和订阅分配入口。',html`<div class="actions">
   <a class="btn" href="/portal" target="_blank" rel="noopener">用户中心</a>${button('biz-settings','设置','settings')}</div>`)}
 <section id="commerce" class="surface block biz-section"><p role="status">读取账户资料…</p></section>`
}
async function mount(){
 const container=$('#commerce')
 if (!container) return
 const result=await request('/commerce/state')
 if (container.isConnected) {data=result;draw()}
}
function draw(){
 const root=$('#commerce')
 if(!root||!data)return
 if(section==='tickets'&&data.apps?.tickets===false)section='accounts'
 const show={
  accounts:()=>html`<div class="between"><h3>${data.accounts.length} 个账户</h3>${button('biz-new','添加用户','add','primary')}</div>
    ${data.accounts.map(a=>row(html`${a.email}　${status(a.enabled?'可登录':'已禁用',a.enabled?'ok':'warn')}`,
      '余额 '+money(a.cents)+' · '+when(a.created),html`${button('biz-adjust','调账','edit','small',a.id)}
      ${button('biz-account','管理','next','small',a.id)}`))}
    ${!data.accounts.length&&empty('先添加用户，或在设置中开放注册。')}`,
  plans:()=>html`<div class="between"><h3>销售方案</h3>${button('biz-offer','新建套餐','add','primary')}</div>
    ${data.plans.map(({body:p,id,enabled,valid,inventory})=>row(html`${p.name}　${status(!enabled?'已下架':!valid?'需复核':p.public?'公开':'需授权',valid&&enabled?'ok':'warn')}`,
       html`${planDetails(p,inventory)}<br>库存上限 ${p.stock||'不限'} · ${catalog().templates.find(t=>t.id===p.template)?.name||'模板缺失'} → ${catalog().destinations.find(d=>d.id===p.destination)?.name||'落地缺失'}`,
       html`${inventory&&p.stock>0&&p.stock<(p.stock_mode==='sold'?1e9:5000)&&button('biz-restock','补货','add','small',id)}
       ${button('biz-listing',enabled?'下架':'上架',enabled?'pause':'play','small',id)}`))}
    ${!data.plans.length&&empty('先创建带端口池的线路模板和落地资源，再上架套餐。')}`,
  orders:()=>html`${subscriptions(data,true)}${orderRows(data,true)}`,
  billing:()=>html`<div class="between"><h3>兑换与抵扣</h3>${button('biz-issue','发放券码','add')}</div>
   ${data.codes.map(c=>row(c.kind==='credit'?money(c.amount)+' 余额兑换码':'抵扣 '+c.amount/100+'%',
    c.id.slice(0,8)+' · 剩余 '+c.remaining+' 次 · '+when(c.expires),c.expires>Date.now()/1000&&button('biz-invalid','撤销','close','small red',c.id)))}
   ${ledger(data,true)}`,
  tickets:()=>tickets(data,true),
  withdrawals:()=>html`${notice('这里只记录人工结算结果。请在线下完成付款并核对申请人后确认。')}${withdrawals(data,true)}`,
 }
 root.innerHTML=html`${tabs('biz-section',data.apps?.tickets===false?Object.fromEntries(Object.entries(sections).filter(([key])=>key!=='tickets')):sections,section,'账户管理内容')}${show[section]()}`
 if(section==='tickets'&&data.ticket_tools&&data.settings.tickets){
  const box=$('#ticket-desk')
  mountTickets(data,mount,true).catch(e=>{if(box.isConnected)box.textContent=e.message})
 }
}
async function send(payload,message){
 const result=await request('/commerce/action',payload)
 close()
 if(message)notify(message)
 await mount()
 return result
}
function account(id){
 const a=data.accounts.find(a=>a.id===id)
 const privateList=data.plans.filter(p=>!p.body.public)
 open({title:a.email,body:html`
  ${details([['账户 ID',id],['余额',money(a.cents)],['邀请码',a.invite],['邀请人',a.sponsor?person(data,a.sponsor):'无']])}
  <div class="actions">${button('biz-reset','重设密码','key','small',id)}${button('biz-lock',a.enabled?'禁用登录':'启用登录','lock','small',id)}
   ${a.enabled&&button('biz-gift','赠送套餐','add','small',id)}</div>
  <h3>专属套餐购买权限</h3>
  ${privateList.map(p=>{
    const granted=data.grants.some(g=>g.plan===p.id&&g.account===id)
    return row(p.body.name,granted?'已授权购买':'未授权',button('biz-grant',granted?'撤销授权':'允许购买',granted?'close':'done','small',id+'/'+p.id))
  })}
  ${!privateList.length&&empty('暂无需授权的套餐。')}`})
}
const actions={
 ...commonActions(()=>data,send,true),
 'biz-subscriptions':()=>{section='orders';ui.navigate('commerce')},
 'biz-section':id=>{section=id;draw()},
 'biz-account':account,
 'biz-settings':()=>{
  const c=data.settings
  open({title:'用户中心设置',apply:'保存',body:html`
   ${check('开放注册','registration',c.registration,'无需验证邮箱所有权。公开部署前请评估滥用风险。')}
   ${data.apps?.tickets===false?notice('请先在应用中心启用工单支持'):check('开放工单','tickets',c.tickets)}${input('邀请人返佣比例 (%)','rate',c.affiliate_bps/100,html`type="number" min="0" step="0.01" max="100" required`)}
   ${check('允许申请返佣提现','withdrawal',c.withdrawal,'实际付款由管理员线下完成。')}`,
   confirm:d=>send({action:'settings',settings:{registration:d.has('registration'),tickets:d.has('tickets'),withdrawal:d.has('withdrawal'),affiliate_bps:cents(d.get('rate'))}},'设置已保存')})
 },
 'biz-new':()=>open({title:'添加用户',apply:'创建账户',body:html`${input('邮箱','email','',html`type="email" required`)}
  ${input('初始密码','password','',password,'12–72 字节，请安全交付。')}${input('邀请码（可选）','invite')}`,
  confirm:async d=>{await request('/commerce/accounts',Object.fromEntries(d));close();notify('用户已创建');await mount()}}),
 'biz-reset':account=>open({title:'重设密码',apply:'重设并注销现有会话',body:input('新密码','password','',password),confirm:d=>send({action:'password',account,password:d.get('password')},'密码已重设')}),
 'biz-lock':account=>{
  const enabled=!data.accounts.find(a=>a.id===account).enabled
  ask(enabled?'允许登录':'禁用登录',notice('禁用登录会注销当前会话。现有线路保持原有期限，如需停用请在「订阅与订单」单独操作。'),'确认',()=>send({action:'account',account,enabled},'登录权限已更新'))
 },
 'biz-grant':ref=>{
  const [account,id]=ref.split('/')
  const enabled=!data.grants.some(g=>g.account===account&&g.plan===id)
  ask(enabled?'授权购买':'撤销购买权限',notice(person(data,account)+' · '+product(data,id)+'。不会变更现有订阅。'),'确认',()=>send({action:'grant',account,id,enabled},'授权已更新'),!enabled)
 },
 'biz-adjust':account=>{
  const op=key()
  open({title:'调整余额',body:html`${notice(person(data,account),'warn')}${amount('调账金额（元，扣款填负数）','amount','-1000000000')}${input('原因','text','',html`required maxlength="160"`)}`,apply:'核对',
   confirm:d=>{const delta=cents(d.get('amount'))
    ask('确认调账',notice(person(data,account)+' · '+money(delta)+' · '+d.get('text')),'确认入账',()=>send({action:'adjust',account,amount:delta,text:d.get('text'),key:op},'入账成功'))}})
 },
 'biz-add-period':()=>{
  const list=$('#biz-periods')
  if(list.children.length>=12)throw new Error('最多添加 12 个周期。')
  list.insertAdjacentHTML('beforeend',html`<div class="fields">
    ${input('附加周期（天）','period_days','',html`required type="number" min="1" max="3650"`)}
    ${amount('周期售价（元）','period_price','0')}
    ${button('biz-remove-period','移除此周期','close','small plain')}</div>`)
  $('input',list.lastElementChild).focus()
 },
 'biz-remove-period':(_,el)=>el.closest('.fields').remove(),
 'biz-offer':()=>{
  // 模板、落地和版本取自同一次加载，确认时不读取可能已刷新的目录。
  const {revision,catalog:{templates,destinations}}=ui.state
  if (!templates.length||!destinations.length)throw new Error('请先创建线路模板和落地资源。')
  open({title:'发布套餐',apply:'核对套餐',wide:true,body:html`
   ${input('套餐名称','name','',html`required maxlength="56"`)}
   <div class="fields">${select('线路模板','template',labels(templates))}${select('指定落地','destination',labels(destinations))}
   ${amount('售价（元）','price','0')}${input('每次购买天数','days',30,html`required type="number" min="1" max="3650"`)}</div>
   <div class="between"><h3>可选周期</h3>${button('biz-add-period','添加周期','add','small')}</div>
   <div id="biz-periods"></div>
   ${input('每单最多购买期数','max_quantity',1,html`required type="number" min="1" max="3650"`,
     '默认仅购 1 期。按天销售可设 1 天一期。多期仅延长同一订阅，赠送和自动续费沿用上方默认周期。')}
   <div class="fields">
   ${select('库存计算方式','stock_mode',[['active','在用订阅'],['sold','累计售出（按期）']],'active')}
   ${input('库存上限','stock',0,html`type="number" min="0" max="1000000000" step="1" required`)}</div>
   ${notice('在用订阅到期或停用后返还名额，上限 5000。累计售出按期数扣减，含续费和赠送，不随到期返还。发布后只可补货。')}
   <div class="fields">
   ${input('上传 (Mbit/s)','up',0,integer)}${input('下载 (Mbit/s)','down',0,integer)}
   ${input('同时使用 IP 数','ip',0,integer)}
   ${input('并发连接数','conn',0,integer)}${input('每入口流量 (GiB)','quota',0,html`type="number" min="0" step="0.001"`)}
   ${select('流量重置','cycle',[['monthly','每月 1 日 UTC'],['never','不重置'],['weekly','每周一 UTC'],['daily','每日 UTC']])}</div>
   ${check('所有已登录用户均可购买','public',false,'默认需在账户详情授权。')}
   ${notice('各项限制填 0 表示不限。每个购买者分配独立线路，模板的来源规则决定谁能实际连接，购买者无法修改目标或权限。')}`,
   confirm:d=>{
    const amount=d.get('quota')*1024**3
    const plan={name:d.get('name'),template:d.get('template'),destination:d.get('destination'),price:cents(d.get('price')),days:+d.get('days'),up:+d.get('up'),down:+d.get('down'),stock:+d.get('stock'),public:d.has('public'),limits:{max_ips:+d.get('ip'),max_connections:+d.get('conn'),quota_bytes:Math.round(amount),reset:amount?d.get('cycle'):''}}
    if(d.get('stock_mode')==='sold')plan.stock_mode='sold'
    else if(plan.stock>5000)throw new Error('最大在用订阅数为 5000。')
    const prices=d.getAll('period_price')
    const periods=d.getAll('period_days').map((days,i)=>({days:+days,price:cents(prices[i])}))
    if(new Set([plan.days,...periods.map(p=>p.days)]).size!==periods.length+1)throw new Error('各周期天数不能重复，包括默认周期。')
    if(periods.length)plan.periods=periods
    if(+d.get('max_quantity')>1)plan.max_quantity=+d.get('max_quantity')
    const t=templates.find(t=>t.id===plan.template), dest=destinations.find(x=>x.id===plan.destination)
    ask('确认发布',html`<h3>${plan.name}</h3><p>${planDetails(plan)}</p>
     ${details([['配置版本',revision],['库存计算方式',plan.stock_mode==='sold'?'累计售出（按期）':'在用订阅'],['库存上限',plan.stock||'不限'],['购买范围',plan.public?'所有登录用户':'仅指定用户'],['模板',t.name],['允许来源',t.allow.join('、')],['落地',dest.target]])}
     ${notice('用户购买后自动分配入口端口并提交配置。核实来源范围后再发布。','warn')}`,
     '发布套餐',()=>send({action:'offer',revision,plan},'套餐已发布'),false)
   }})
 },
 'biz-restock':id=>{
  const {body:p,inventory}=data.plans.find(item=>item.id===id),op=key()
  const max=(inventory.mode==='sold'?1e9:5000)-p.stock
  open({title:'套餐补货',apply:'核对补货',body:html`<h3 translate="no">${p.name}</h3><p>${planDetails(p,inventory)}</p>
    ${input(inventory.mode==='sold'?'新增可购期数':'新增订阅名额','amount',1,html`type="number" min="1" max="${max}" step="1" required`)}`,
    confirm:d=>{
     const amount=Number(d.get('amount'))
     ask('确认补货',details([['套餐',p.name],['库存上限',p.stock+' → '+(p.stock+amount)]]),'确认补货',
       ()=>send({action:'restock',key:op,id,expected_stock:p.stock,amount},'已补货'),false)
    }})
 },
 'biz-listing':id=>{
  const item=data.plans.find(p=>p.id===id), revision=ui.state.revision
  ask(item.enabled?'下架套餐':'上架套餐',notice('不影响既有订阅。下架期间暂停新购和续费。'),'确认',
   ()=>send({action:'listing',id,enabled:!item.enabled,revision},'套餐状态已更新'),!!item.enabled)
 },
 'biz-gift':account=>{
  const choices=planOptions(account),op=key()
  if (!choices.length) throw new Error('请核对已上架套餐和剩余库存。')
  // The chosen plan is only known at submit time. Freeze this account's
  // versions for the entire selector now, alongside its options.
  const versions=new Map(data.subscriptions.filter(s=>s.account===account).map(s=>[s.plan,s.version]))
  open({title:'赠送给 '+person(data,account),apply:'确认赠送',body:html`${select('套餐','plan',choices)}${notice('确认后创建或续期一条独立线路，不扣余额。累计售出模式下赠送也扣减 1 期。','warn')}`,
   confirm:d=>{
    const id=d.get('plan')
    return send({action:'gift',id,account,subscription_version:versions.has(id)?versions.get(id):'0',key:op},'已提交赠送，等待节点确认')
   }})
 },
 'biz-stop':ref=>{
  const [account,id]=ref.split('/'),op=key()
  const sub=data.subscriptions.find(s=>s.account===account&&s.plan===id)
  const subscriptionVersion=sub?sub.version:'0'
  ask('停用订阅',html`${sub&&details([['当前到期时间',when(sub.expires)]])}
    ${notice(person(data,account)+' · '+product(data,id)+'。确认后停用对应线路，不会自动退费。','warn')}`,
   '确认停用',()=>send({action:'stop',id,account,subscription_version:subscriptionVersion,key:op},'正在停用订阅'))
 },
 'biz-issue':()=>open({title:'发放券码',apply:'生成券码',body:html`
  ${select('类型','kind',[['credit','余额兑换码'],['discount','套餐抵扣码']])}${amount('兑换金额（元）或抵扣比例 (%)')}
  ${input('发放数量','qty',1,html`type="number" min="1" max="10000" required`,'同一券码每个账号只能使用一次。')}
  ${input('有效天数','days',30,html`type="number" min="1" max="3650" required`)}`,
  confirm:async d=>{
    const result=await request('/commerce/action',{action:'issue',code:{kind:d.get('kind'),amount:cents(d.get('amount')),remaining:+d.get('qty'),expires:Math.floor(Date.now()/1000)+86400*d.get('days')}})
    open({title:'券码只显示一次',body:copyField('biz-code','券码',result.code,true)})
    await mount()
  }}),
 'biz-invalid':id=>ask('撤销券码',notice('已成功使用的记录不变。'),'确认',()=>send({action:'invalidate',id},'已撤销')),
 'biz-paid':id=>ask('确认已付款',notice('仅在线下转账成功后确认。','warn'),'确认已结算',()=>send({action:'settle',id,enabled:true},'提现已结算')),
 'biz-decline':id=>ask('退回申请',notice('返佣将恢复到账户余额。'),'退回',()=>send({action:'settle',id,enabled:false},'已退回')),
}
export default {id:'commerce',label:'用户与套餐',group:'账户与计费',icon:'people',view,mount,actions}
