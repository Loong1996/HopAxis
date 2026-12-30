import {html,$,size,stamp,status} from './ui.js'
import {installI18n,t} from './i18n.js'
import {fields} from './metrics-fields.js'
installI18n()
const slug=location.pathname.split('/').at(-1)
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
let seq=0
async function reload(){
 const tag=++seq
 btn.disabled=true
 try{
  const r=await fetch('/api/v2/public/monitor/'+encodeURIComponent(slug),{credentials:'omit',cache:'no-store',signal:AbortSignal.timeout(9000),redirect:'error'})
  if(!r.ok)throw new Error(r.status===404?'未公开':'暂时无法同步')
  const d=await r.json()
  if(tag!==seq)return
  root.innerHTML=html`${d.hosts.map(h=>html`<section class="surface block">
   <div class="between"><h2 translate="no">${h.alias}</h2>
   <div class="inline"><small>${h.hours} h</small>${h.points.at(-1)?.online?status('在线','ok'):status('离线','warn')}</div></div>
   <div class="sb-cards">${h.fields.map(k=>chart(h,k,d.at))}</div>
  </section>`)}`
  when.textContent=stamp(d.at*1000)
 }catch(e){
  if(seq!==tag)return
  root.replaceChildren()
  when.textContent=t(e.message==='未公开'?'状态页未开放':'暂时没有最新状态，请稍后重试。')
 }finally{if(seq===tag)btn.disabled=false}
}
btn.onclick=reload
window.addEventListener('pagehide',()=>{seq++;root.replaceChildren()})
window.addEventListener('pageshow',e=>{if(e.persisted)reload()})
document.addEventListener('visibilitychange',()=>{if(!document.hidden)reload()})
reload()
setInterval(()=>{if(!document.hidden)reload()},60000)
