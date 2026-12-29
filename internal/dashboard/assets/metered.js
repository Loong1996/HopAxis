import {html,$,input,select,button,title,notice,makeID} from './ui.js'
import {request} from './state.js'
import {open,close,notify,ask} from './sheet.js'
import {meteredRows} from './metered-portal.js'
import {money} from './commerce-view.js'

function view(){
 return html`${title('按流量计费','为独立线路指定付费账户。每天按 UTC 汇总入口流量，约每 30 秒结算差额。',button('metered-grant','新增授权','add','primary'))}
 <section class="surface block"><div class="between"><h2>计费授权</h2><div class="actions">
 ${button('metered-reload','刷新','refresh','small')}${button('metered-reconcile','立即结算','card','small')}</div></div>
 <div id="metered-admin">正在读取授权…</div></section>`
}
async function mount(){
 const box=$('#metered-admin')
 if(!box)return
 const data=await request('/metered')
 if(box.isConnected)box.innerHTML=meteredRows(data,true)
}
async function send(payload){
 await request('/metered',payload)
 close()
 notify(payload.action==='reconcile'?'已核对账单和下发状态':'已受理，请刷新查看节点确认结果')
 await mount()
}
async function grant(){
 const data=await request('/metered')
 const accounts=data.accounts.filter(a=>Number(a.enabled)&&a.cents>0)
 if(!accounts.length||!data.services.length)throw new Error('请先准备有余额的启用账户和无归属、无有效期、已开启入口计量的普通线路。')
 const key=makeID('mg')
 const opts=html`required`
 open({title:'新增按量授权',apply:'核对授权',body:html`
  ${select('付费账户','account',[['','请选择账户'],...accounts.map(a=>[a.id,a.email+' · '+money(a.cents)])],'',opts)}
  ${select('独立线路','service',[['','请选择线路'],...data.services.map(s=>[s.id,(s.name||s.id)+' · '+s.id+(s.disabled?'（将启用）':'')])],'',opts)}
  <div class="fields">${input('单价（分 / GiB）','price',100,html`type="number" min="1" max="1000000" step="1" required`)}
  ${input('流量倍率','factor',1,html`type="number" min="0.001" max="100" step="0.001" required`)}</div>
  ${notice('授权会重新分配监听身份并启用线路，自动端口可能变化。请先确认该线路仅供选定用户使用。单价和倍率在授权期间固定。','warn')}`,
  confirm:d=>{
   const account=d.get('account'),service=d.get('service')
   const rate={price:+d.get('price'),multiplier_milli:Math.round(+d.get('factor')*1000)}
   const email=accounts.find(a=>a.id===account).email
   ask('确认计费授权',notice(email+' 将为线路 '+service+' 支付 '+money(rate.price)+' / GiB × '+rate.multiplier_milli/1000+' 倍，余额不足自动停服。'),'授权并启用',()=>send({action:'grant',key,revision:data.revision,account,service,rate}),false)
  }})
}
const actions={
 'metered-grant':grant,
 'metered-reload':mount,
 'metered-reconcile':()=>ask('立即结算',notice('核对全部授权，扣取已报流量差额并尝试停服或恢复。'),'确认结算',()=>send({action:'reconcile'}),false),
 'metered-stop':id=>ask('终止按量授权',notice('线路将在节点确认后停用。已使用的流量仍需结算，充值后不再自动恢复。','warn'),'确认终止',()=>send({action:'stop',id}))
}
export default {id:'metered',label:'按流量计费',group:'账户与计费',icon:'gauge',view,mount,actions}
