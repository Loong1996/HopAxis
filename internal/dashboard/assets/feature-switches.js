import {html,$,button,notice,icon} from './ui.js'
import {ui,catalog,node,name,request} from './state.js'
import {open,close,notify} from './sheet.js'
import {approval,approved} from './maintenance-actions.js'
import {hubHeader} from './app-hub.js'
import {columns,extra} from './node-permissions.js'
import {nodeGrants} from './install-command.js'
import {paint} from './live-dom.js'

const keys=['support','updates','stream','wireguard','forwardxwg','mimic','ingress','nftables','iptables','bbr','bbr-persist','kernel-install','kernel-upgrade','kernel-remove','relay']
const labels=Object.fromEntries(keys.map((k,i)=>[k,nodeGrants[i]?.[1]||extra[i-nodeGrants.length]]))
Object.assign(labels,{diagnosis:'线路诊断',speed:'分段与整链测速',trace:'MTR 路由报告',power:'关机保护配置',address:'换址保护配置',fxp:'FXP 转发','fxp-plain':'FXP V3 明文传输'})
const groups=[
 ['运维与诊断','tools',['updates','diagnosis','speed','trace','support','relay']],
 ['主机与内核','node',['bbr','bbr-persist','kernel-install','kernel-upgrade','kernel-remove','power','address']],
 ['协议与专网','routes',['stream','wireguard','forwardxwg','mimic','fxp','fxp-plain']],
 ['入站与转发','lock',['ingress','nftables','iptables']],
]
const business=[['apps','内置应用'],['website','首页与导航'],['statusboard','公开看板'],['sources','来源分析'],['notifications','通知与日报'],['bot-hub','私聊与助手权限'],['commerce','用户与套餐']]
const parent={'bbr-persist':'bbr',forwardxwg:'wireguard',mimic:'wireguard','fxp-plain':'fxp'}
const details={
  power:'需专用主机、限时本机许可与关机预警',address:'需本机服务商适配器及明确授权',
  fxp:'需已核验的 FXP 程序', 'fxp-plain':'仅在模板中明确选择 HTTP 或 WS 时使用',
  'bbr-persist':'写入前仍需单独确认', speed:'优先使用已核验的相邻端口',trace:'仅测试已授权的相邻自管节点'
}
let nextNode=''
const host=()=>$('#feature-switches')
const view=()=>html`${hubHeader('默认允许全部节点功能。关闭只限制新操作，已运行的线路和已有保护策略保持不变。')}
 <section id="feature-switches" aria-live="polite"><p data-i18n>正在加载…</p></section>`
const selected=(v,id)=>id?(Object.hasOwn(v.nodes,id)?v.nodes[id]:[]):v.disabled
function reason(id,key){
 if(!id)return details[key]||''
 const n=node(id), tags=n.drivers||[], i=keys.indexOf(key)
 if(!n.enrolled)return '等待节点接入'
 if(!n.online)return '节点离线，等待心跳'
 if(i>=0){
   const bits=tags.find(d=>/^node-auth-v1-[01]{15}$/.test(d))?.slice(-15)
   if(!bits)return '旧节点未上报授权'
   if(bits[i]==='0')return '已在节点关闭'
   const [flag,missing]=columns[i]||(i===14?['management-relay-front-v1','需要中继组件']:['kernels-v1','需要内核管理组件'])
   if(!tags.includes(flag))return missing
 }
 if(key==='speed'&&!n.resources?.probe_port)return '等待测速端口就绪'
 if(key==='trace'&&!n.resources?.linux_tools?.trace_enabled)return '等待节点开放路由诊断'
 return details[key]||'已授权'
}
function changes(box){
 const old=selected(box.data,box.scope)
 return Object.keys(labels).filter(k=>box.disabled.has(k)!==old.includes(k))
}
function draw(box){
 const {scope:id,data:v,disabled}=box
 const global=k=>id&&v.disabled.includes(k)
 const on=k=>!global(k)&&!disabled.has(k)
 const effective=k=>on(k)&&(!parent[k]||on(parent[k]))
 const dirty=changes(box).length
 const sections=groups.map(([group,glyph,list])=>html`<section class="surface block ability-group">
  <h3>${icon(glyph)}<span data-i18n>${group}</span></h3>
  ${list.map(key=>{
    const blocked=global(key),needsParent=parent[key]&&on(key)&&!on(parent[key])
    const help=blocked?'全局已关闭':needsParent?'需先开启上级功能':!on(key)?'已限制新操作':reason(id,key)
    return html`<button class="ability-row" type="button" data-do="feature-toggle" data-id="${key}" role="switch"
      aria-checked="${on(key)?'true':'false'}" aria-labelledby="label-${key}" aria-describedby="info-${key}" ${blocked?'disabled':''}>
      <span><strong id="label-${key}" data-i18n>${labels[key]}</strong><small id="info-${key}" data-i18n>${help}</small></span>
      <i aria-hidden="true"></i></button>`
  })}</section>`)
 paint(box,html`<div class="surface block ability-bar">
   <label><span data-i18n>作用范围</span><select id="ability-scope" ${dirty?'disabled':''}>
    <option value="" data-i18n>全部节点</option>
    ${catalog().nodes.map(n=>html`<option value="${n.id}" data-i18n-skip ${id===n.id?'selected':''}>${n.name||n.id}${n.name?' · '+n.id:''}</option>`)}
   </select></label>
   <span><span data-i18n>面板允许</span> <strong>${Object.keys(labels).filter(effective).length} / ${Object.keys(labels).length}</strong></span>
   <div class="actions">${dirty?button('feature-discard','放弃更改','','small'):button('feature-reset',id?'跟随全局':'全部允许','refresh','small')}
    <button class="btn small primary" data-do="feature-save" type="button" ${!dirty?'disabled':''}><span data-i18n>核对并保存</span>${dirty?' · '+dirty:''}</button>
   </div>
  </div>
  <p class="ability-notes" data-i18n>${id?'单节点只能缩小全局范围。本机禁用和组件缺失需在节点处理。':'对新接入节点同样生效。单机限制会保留，开启权限不会安装组件或执行操作。'}</p>
  <div class="ability-grid">${sections}</div>
  <section class="surface block ability-more"><h3 data-i18n>业务设置</h3>
   <p data-i18n>公开页面、客户注册、来源采集和消息外发各自设置，保持现有配置。</p>
   <div class="actions">${business.map(([key,label])=>ui.state.disabled_pages?.includes(key)?'':button('page',label,'next','small',key))}</div>
  </section>`)
 const select=box.querySelector('#ability-scope')
 select.value=id
 select.onchange=()=>{if(!changes(box).length)scope(box,select.value)}
}
function scope(box,id){
 box.scope=id
 box.disabled=new Set(selected(box.data,id))
 draw(box)
}
async function mount(){
 const box=host()
 if(!box)return
 const initial=nextNode
 nextNode=''
 const data=await request('/features')
 if(!box.isConnected)return
 box.data=data
 scope(box,catalog().nodes.some(n=>n.id===initial)?initial:'')
}
function save(){
 const box=host(), keys=changes(box), id=box.scope
 if(!keys.length)return
 const payload={node:id,review:box.data.review,disabled:[...box.disabled].sort()}
 open({title:'核对功能开关',apply:'保存权限',body:html`
   <h3>${id?html`<span data-i18n-skip>${name('nodes',id)} · ${id}</span>`:html`<span data-i18n>全部节点</span>`}</h3>
   ${[false,true].map(off=>{
     const changed=keys.filter(k=>box.disabled.has(k)===off)
     return changed.length>0&&html`<p><strong data-i18n>${off?'限制新操作':id?'恢复跟随全局':'允许新操作'}</strong>　${changed.map(k=>html`<span data-i18n>${labels[k]}</span>　`)}</p>`
   })}
   ${notice('已提交的任务和现有线路继续运行。未安装的组件和本机明确禁用的权限不会自动开启。')}
   ${approval('已核对作用范围和变更项')}`,confirm:async(d,form)=>{
     box.data=await approved('/features',payload,d,form)
     close()
     if(box.isConnected)scope(box,id)
     notify('功能开关已保存')
   }})
}
export default {id:'features',label:'功能开关',icon:'settings',group:'应用与外观',view,mount,
 poll(){const box=host();if(!box?.data)return mount();if(box.scope)draw(box)},
 actions:{
 'node-features':id=>{nextNode=id;ui.navigate('features')},
 'feature-toggle':key=>{
   const box=host()
   if(!box?.data||!Object.hasOwn(labels,key)||box.scope&&box.data.disabled.includes(key))return
   if(box.disabled.has(key))box.disabled.delete(key);else box.disabled.add(key)
   draw(box)
 },
 'feature-reset':()=>{const box=host();box.disabled.clear();draw(box)},
 'feature-discard':()=>scope(host(),host().scope),
 'feature-save':save
}}
