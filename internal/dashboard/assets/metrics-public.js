import {html,$,size,stamp,status} from './ui.js'
import {installI18n,t} from './i18n.js'
import {fields} from './metrics-fields.js'
installI18n()
const endpoint=location.pathname.startsWith('/monitor/')?'/api/v2/public'+location.pathname:'/api/v2/public/metrics'+location.pathname
let snapshot,windowHours
const root=$('#metrics-output'),when=$('#metrics-stamp'),btn=$('#metrics-refresh')
function format(k,v){
 if(!Number.isFinite(v))return '—'
 if(k==='traffic')return size(v)
 if(k==='send'||k==='receive')return size(v)+'/s'
 if(k==='latency')return v.toFixed(1)+' ms'
 return v.toFixed(1)+'%'
}
function chart(host,k,at){
 const span=host.hours*3600
 const points=host.points||[]
 const samples=points.filter(p=>p.online&&Number.isFinite(p.values[k])).map(p=>p.values[k])
 const max=['cpu','memory','disk','success','failure'].includes(k)?100:Math.max(1,...samples)
 const last=points.at(-1)
 let path='',prev=null
 const dots=[]
 for(const p of points){
  const v=p.values[k]
  if(!p.online||!Number.isFinite(v)){prev=null;continue}
  const x=4+Math.max(0,span+p.at-at)/span*292,y=64-Math.max(0,v)/max*58
  path+=(prev&&p.at-prev.at<=host.step*1.75?' L':' M')+x.toFixed(2)+' '+y.toFixed(2)
  dots.push(html`<circle cx="${x}" cy="${y}" r="2"><title>${stamp(p.at*1000)} · ${format(k,v)}</title></circle>`)
  prev=p
 }
 const val=last?.online?format(k,last.values[k]):'—'
 return html`<div class="sb-uptime spark">
   <div class="between"><span data-i18n>${fields[k]}</span><strong>${val}</strong></div>
   ${samples.length?html`<svg viewBox="0 0 300 70" role="img" aria-label="${t(fields[k])+' '+val}">
      <path class="guide" d="M4 6H296M4 35H296M4 64H296" />
      <path d="${path}"/>${dots}
   </svg>`:html`<p data-i18n>等待有效采样</p>`}
   <small class="between"><time>${stamp((at-span)*1000)}</time><time>${stamp(at*1000)}</time></small></div>`
}
function detail(host,at){
 const hours=Math.min(windowHours||host.hours,host.hours)
 const points=host.points.filter(p=>p.at>=at-hours*3600)
 const scoped={...host,hours,points}
 const ranges=[1,6,24,72,168,720].filter(v=>v<=host.hours)
 return html`<section class="surface block">
  <div class="between"><h2 translate="no">${host.alias}</h2><a href="#all" data-i18n>全部主机</a></div>
  <div class="between"><label><span data-i18n>时间范围</span><select id="metric-window">${ranges.map(n=>html`<option value="${n}" ${n===hours?'selected':''}>${n} h</option>`)}</select></label>
  <small>${points.length} <span data-i18n>个采样点</span> · ${host.step/60} min</small></div>
  <div class="sb-cards">${host.fields.map(k=>chart(scoped,k,at))}</div>
  <h3 data-i18n>主机采样明细</h3>
  <div class="metric-table" tabindex="0"><table><thead><tr><th data-i18n>采样时间</th><th data-i18n>状态</th>${host.fields.map(k=>html`<th data-i18n>${fields[k]}</th>`)}</tr></thead>
   <tbody>${points.toReversed().map(p=>html`<tr><td>${stamp(p.at*1000)}</td><td>${t(p.online?'在线':'离线')}</td>${host.fields.map(k=>html`<td>${p.online?format(k,p.values[k]):'—'}</td>`)}</tr>`)}</tbody>
  </table></div>
 </section>`
}
function render(d){
 const index=Number(/^#host-(\d+)$/.exec(location.hash)?.[1])-1
 const host=d.hosts[index]
 if(host){
   root.innerHTML=detail(host,d.at)
   $('#metric-window').onchange=e=>{windowHours=+e.target.value;render(d);$('#metric-window').focus()}
 }else root.innerHTML=html`${d.hosts.map((h,i)=>html`<section class="surface block">
   <div class="between"><h2><a href="#host-${i+1}" translate="no">${h.alias}</a></h2>
   <div class="inline"><a href="#host-${i+1}" data-i18n>查看明细</a><small>${h.hours} h</small>${h.points.at(-1)?.online?status('在线','ok'):status('离线','warn')}</div></div>
   <div class="sb-cards">${h.fields.map(k=>chart(h,k,d.at))}</div>
  </section>`)}`
}
window.addEventListener('hashchange',()=>{windowHours=0;if(snapshot)render(snapshot)})
let seq=0
async function reload(){
 const tag=++seq
 btn.disabled=true
 try{
  const r=await fetch(endpoint,{credentials:'omit',cache:'no-store',signal:AbortSignal.timeout(9000),redirect:'error'})
  if(!r.ok)throw new Error(r.status===404?'未公开':'暂时无法同步')
  const d=await r.json()
  if(tag!==seq)return
  snapshot=d
  render(d)
  when.textContent=stamp(d.at*1000)
 }catch(e){
  if(seq!==tag)return
  snapshot=null;root.replaceChildren()
  when.textContent=t(e.message==='未公开'?'状态页未开放':'暂时没有最新状态，请稍后重试。')
 }finally{if(seq===tag)btn.disabled=false}
}
btn.onclick=reload
window.addEventListener('pagehide',()=>{seq++;snapshot=null;root.replaceChildren()})
window.addEventListener('pageshow',e=>{if(e.persisted)reload()})
document.addEventListener('visibilitychange',()=>{if(!document.hidden)reload()})
reload()
setInterval(()=>{if(!document.hidden)reload()},60000)
