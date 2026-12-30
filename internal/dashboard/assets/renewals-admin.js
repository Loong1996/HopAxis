import {t as tr} from './i18n.js'
import {checkinAdminActions,checkinFields,bindRewards,readRewards} from './commerce-checkin.js'
import {html,$,button,check,input,notice,size,status,title} from './ui.js'
import {request} from './commerce-request.js'
import {open,close,notify} from './sheet.js'
import {money,cents,row,empty} from './commerce-view.js'

let plans=[]
function view(){
 return html`${title('续费与加量','按套餐设置自动续费、付费加量和每日签到赠流量。')}
  <section id="renewal-rules" class="surface block biz-section"><p role="status" data-i18n>正在读取套餐…</p></section>`
}
async function mount(){
 const box=$('#renewal-rules')
 if(!box)return
 const rows=await request('/commerce/renewals')
 if(!box.isConnected)return
 plans=rows
 box.innerHTML=html`${rows.map(({id,name,enabled,price,days,rule:r})=>row(
  html`${name}　${!enabled?status('已停售','warn'):status(r.auto?'允许自动续费':'自动续费关闭',r.auto?'ok':'muted')}`,
  money(price)+' / '+days+' 天 · '+(r.pack_bytes?'每包 '+size(r.pack_bytes)+'，'+money(r.pack_price)+(r.packs?.length>1?' 等 '+r.packs.length+' 档':'')+' · 每单最多 '+(r.pack_max_quantity||1)+' 份':'未提供流量包')+(r.checkin_tiers?.length?' · 加权签到 '+r.checkin_tiers.length+' 档':r.checkin_bytes?' · 签到赠 '+size(r.checkin_bytes)+(r.checkin_max_bytes?' 至 '+size(r.checkin_max_bytes):'')+(r.checkin_end?' · 截至 '+r.checkin_end:''):''),
  button('renewal-settings','设置','settings','small',id)
 ))}${!rows.length&&empty(tr('请先在「用户与套餐」创建套餐。'))}`
}
function tier(pack={bytes:0,price:0}){
 return html`<div class="fields">
  ${input('附加档每入口加量（MiB）','extra_bytes',pack.bytes/1048576,html`type="number" step="any" min="0" required`)}
  ${input('附加档每包售价（元）','extra_price',(pack.price/100).toFixed(2),html`type="number" min="0" step="0.01" required`)}
 </div>`
}
function addTier(){
 const box=$('#pack-tiers')
 if(box.childElementCount>=11)throw new Error(tr('最多可设置 12 档流量包。'))
 box.insertAdjacentHTML('beforeend',tier())
 $('input',box.lastElementChild).focus()
}
function edit(id){
 const p=plans.find(p=>p.id===id)
 if(!p)return
 const r=p.rule
 open({title:p.name,apply:'保存套餐选项',body:html`
  ${p.price>0&&check('允许用户开启余额自动续费','auto',r.auto,'到期前 6 小时内按原价 '+money(p.price)+' 续 '+p.days+' 天。关闭许可将清除该套餐已有授权。')}
  ${p.quota>0?html`<div class="fields">
   ${input('每入口加量（MiB）','pack',r.pack_bytes/1048576,html`type="number" step="any" min="0" required`)}
   ${input('每包售价（元）','price',(r.pack_price/100).toFixed(2),html`type="number" min="0" step="0.01" required`)}
  </div><div id="pack-tiers">${r.packs?.slice(1).map(tier)}</div>
   ${button('renewal-tier','新增档位','add','small')}
   ${notice(html`<span data-i18n>首档供旧客户端购买。每档容量须不同，两项都填 0 可删除该档。</span>`)}
   ${input('每单最多购买（份）','pack_max_quantity',r.pack_max_quantity||1,html`type="number" step="1" min="1" max="100" required`)}
   ${checkinFields(r,p.selfservice)}`:notice(html`<span data-i18n>不限流量套餐不支持流量包或签到赠流量。</span>`)}
  ${!p.price&&!p.quota&&notice(html`<span data-i18n>此套餐没有可启用的选项。</span>`)}`,
  confirm:async d=>{
   const prices=[d.get('price'),...d.getAll('extra_price')]
   const packs=[d.get('pack'),...d.getAll('extra_bytes')].map((v,i)=>{
    const bytes=Number(v)*1048576,price=cents(prices[i])
    if(!Number.isSafeInteger(bytes)||bytes<0||!Number.isSafeInteger(price)||price<0||!!bytes!==!!price)throw new Error(tr('请同时填写有效的加量和售价，或将两项都填 0。'))
    return {bytes,price}
   }).filter(p=>p.bytes)
   await request('/commerce/renewals',{plan:id,version:r.version,auto:d.has('auto'),packs,pack_bytes:packs[0]?.bytes||0,pack_price:packs[0]?.price||0,
    pack_max_quantity:Number(d.get('pack_max_quantity')),...readRewards(d)})
   close()
   notify(tr('已保存套餐选项'))
   await mount()
  }})
 bindRewards($('#sheet form'))
}
export default {id:'renewals',label:'续费与加量',group:'账户与计费',icon:'package',view,mount,actions:{...checkinAdminActions,'renewal-settings':edit,'renewal-tier':addTier}}
