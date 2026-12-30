import {html,$,$$,button,notice,status,title,stamp,size} from './ui.js'
import {catalog,request,name,node} from './state.js'
import {ask,notify,close,guarded} from './sheet.js'
const api='/support-packs'
const states={ready:'可收集',waiting:'等待响应',requested:'已请求',failed:'回执无效',done:'已收集',revoked:'节点身份已变化',offline:'离线',diverged:'版本分歧',unsupported:'未授权或需升级',unregistered:'未接入',timeout:'超时',unresponsive:'未响应'}
let poll,turn=0
const root=()=>$('#support-area')
function view(){
 return html`${title('诊断包','收集当前控制器和选定节点的运行摘要，仅供当前管理员会话下载。',button('support-refresh','刷新','refresh'))}
 <section class="surface block" id="support-area" aria-live="polite"></section>
 <details class="surface block"><summary>收集范围和保留时间</summary>
 <p>包含系统、架构、版本、进程资源、白名单能力、作业计数、探测统计和分类事件。仅列节点序号，排除原始日志、配置、密钥、网络地址和业务标识。</p>
 <p>节点设置 <code>HOPAXIS_ALLOW_SUPPORT=1</code> 并重启后可参与。最多 32 台，等待回执 90 秒，单包上限 1 MiB。诊断数据只在内存保留 30 分钟，重启或清除即失效。</p>
 </details>`
}
function rows(v){
 return html`${v.rows.map(x=>html`<div class="record between">
 <div><strong translate="no">${name('nodes',x.node)}</strong> · <code>${x.label}</code></div>
 ${status(states[x.state]||'未知',x.state==='done'?'ok':['ready','requested','waiting'].includes(x.state)?'muted':'warn')}
 </div>`)}`
}
function paint(box,v){
 clearTimeout(poll)
 if(!box.isConnected)return
 box.batch=v
 if(!v.id){
  box.innerHTML=html`<div class="between"><h2>选择节点</h2>${button('support-preview','预览收集范围','eye','primary small')}</div>
  <p>离线或不支持的节点会列入缺失清单，不会阻止其他节点生成诊断包。</p>
  <div class="sb-choices">${catalog().nodes.map(n=>html`<label class="record between"><span class="inline">
   <input type="checkbox" name="support-node" value="${n.id}"><span translate="no">${n.name||n.id}</span></span>
   ${status(!node(n.id).online?'离线':node(n.id).drivers?.includes('support-pack-v1')?'可收集':'未授权或需升级','muted')}</label>`)}</div>`
  return
 }
 const waiting=v.rows.some(x=>['requested','waiting'].includes(x.state))
 box.innerHTML=html`<div class="between"><h2>${v.started?'收集进度':'收集前预览'}</h2>
 <div class="inline">${v.started?button('support-zip',waiting?'下载当前部分结果':'下载诊断包','down','small primary'):button('support-start','确认收集','play','small primary')}
 ${button('support-clear','清除','trash','small')}</div></div>
 ${notice('压缩包内含运行环境、资源、作业、回执、过滤后的事件和探测统计。不会自动发送给任何人。')}
 <small>${size(v.limit)} · 到期时间 ${stamp(v.expires*1000)}</small>${rows(v)}`
 if(waiting)poll=setTimeout(()=>{if(box.isConnected)guarded(mount)},2200)
}
async function mount(){
 const el=root(),tag=++turn
 if(!el)return
 const v=await request(api)
 if(el.isConnected&&tag===turn)paint(el,v)
}
async function act(action,params={}){
 const el=root()
 const tag=++turn
 const response=await request(api,{action,id:el.batch.id,...params})
 if(!el.isConnected||tag!==turn)return
 if(action!=='download'){paint(el,response);return}
 const content=Uint8Array.from(atob(response.zip),x=>x.charCodeAt(0))
 if(content.length!==response.bytes||response.bytes>1048576)throw new Error('诊断包长度不一致')
 const url=URL.createObjectURL(new Blob([content],{type:'application/zip'}))
 const a=document.createElement('a')
 a.href=url;a.download='HopAxis-support.zip';document.body.append(a);a.click();a.remove()
 setTimeout(()=>URL.revokeObjectURL(url),30000)
 notify('已生成诊断包，请在分享前核对内容')
}
export default {id:'support-pack',group:'运行与维护',label:'诊断包',icon:'backup',view,mount,actions:{
 'support-refresh':mount,
 'support-preview':()=>act('preview',{nodes:$$('[name=support-node]:checked',root()).map(e=>e.value)}),
 'support-start':()=>ask('确认收集',notice('仅请求已获本机授权的节点。摘要在本次管理员会话保留 30 分钟。'),'开始收集',async()=>{await act('collect',{confirm:true});close();notify('已发出收集请求')},false),
 'support-zip':()=>act('download'),'support-clear':()=>act('discard')
}}
