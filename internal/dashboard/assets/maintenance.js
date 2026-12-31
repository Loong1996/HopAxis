import {updateLabel} from './node-permissions.js'
import {rollout,waveStatus,origin,removal} from './maintenance-actions.js'
import {chooseVersion} from './node-versions.js'
import {html,$,button,check,title,stamp,input,select,notice,status,empty} from './ui.js'
import {ui,name,request,catalog,node,nodeStatus} from './state.js'
import {open,close,notify,copyField} from './sheet.js'

import {showInstall} from './install-wizard.js'

const kinds={proxy:'管理代理',upgrade:'版本升级',rollback:'版本回退'}
const actions={...kinds,cleanup:'在线清理',downgrade:'指定版本回退'}
const states={pending:['等待节点','warn'],succeeded:['已确认','ok'],failed:['执行失败','bad'],expired:['任务已过期','muted'],revoked:['身份已撤销','muted']}
function view(){
 return html`${title('节点维护','维护任务使用节点管理连接，升级与回退需要本机授权。',html`<div class="actions">${button('page','准备节点安装包','package','small','node-packages')}${button('new-nodes','安装新节点','add','primary')}${button('ssh-open','SSH 自动接入','key')}${button('discovery-open','批量接入','link')}</div>`)}
 <section class="surface block">
 <div class="between"><h2>滚动维护</h2><div class="inline">
 ${button('wave-up','分波升级','up','small primary')}${button('wave-back','分波回滚','history','small')}${button('wave-status','波次进度','refresh','small')}</div></div>
 <div class="between"><h2>批量操作</h2><div class="inline">${Object.entries(kinds).map(([key,label])=>button('maintain',label,key==='rollback'?'history':key==='upgrade'?'up':'link','small',key))}</div></div>
 ${catalog().nodes.map(n=>{
  const info=node(n.id)
  return html`<div class="between record"><div class="inline"><strong>${n.name}</strong>${nodeStatus(info)}</div>
   <div class="inline"><small>${info.version||'尚未上报'} · <span data-i18n>${updateLabel(info)}</span></small>
   ${info.enrolled&&html`${button('host-origin','管理入口','link','small',n.id)}${button('host-removal','移除预检','tools','small',n.id)}`}
   ${button('enroll',info.enrolled?'换机恢复':'安装与接入','link','small',n.id)}</div></div>`
 })}
 ${notice('新版原生和独立 Docker 节点默认更新程序。受管 Compose 节点通过宿主机更新镜像。凭据、下载源和回滚版本由节点本机保管。')}
 </section>
 <section class="surface block module-group"><h2>最近任务</h2><div id="maintenance-jobs"></div></section>`
}
async function mount(){
 const box=$('#maintenance-jobs')
 const list=await request('/maintenance')
 if(!box?.isConnected)return
 box.innerHTML=list.length?list.map(j=>html`<div class="record"><div class="between">
 <strong>${name('nodes',j.node)} · ${actions[j.action]} ${j.version}</strong>${status(...states[j.status])}</div>
 <small>${stamp(j.created)}　${j.result}</small></div>`):empty('layers','暂无维护记录','提交后可在这里确认每台节点的结果。')
}
export async function manageConnection(id,method){
 const relay=await request('/management-relays')
 if(relay.paths?.some(path=>path.node===id&&path.primary)){
   const {openManagementRelay}=await import('./management-relays.js')
   return openManagementRelay(id)
 }
 return maintain('proxy',id,method)
}
function maintain(action,only,method){
 if (action==='upgrade'||action==='rollback') return chooseVersion(action)
 const available=catalog().nodes.filter(item=>(!only||item.id===only)&&node(item.id).online&&!node(item.id).diverged&&!node(item.id).update?.busy&&node(item.id).drivers?.includes('maint-v1'))
 if(!available.length) return open({title:kinds[action],body:notice('没有满足条件的在线节点。请检查节点版本及本机授权。')})
 open({title:kinds[action],body:html`
 ${select('连接方式','mode',[['proxy','指定代理'],['system','系统环境变量'],['direct','直接连接']],method==='direct'?'direct':'proxy')}
 ${input('代理地址','proxy','',html`type="password" autocomplete="new-password" placeholder="socks5h://host:1080"`,'支持 SOCKS5、SOCKS5H、HTTP 和 HTTPS。切换前测试控制器连通性。')}
 <h3>选择节点</h3>
 <div class="checks">${available.map(n=>html`<label class="check"><input type="checkbox" name="ids" value="${n.id}" ${only?'checked':''}/><span>${n.name}<small>${node(n.id).version}</small></span></label>`)}</div>
 ${check('已核对选择范围和影响','confirm',false)}`,apply:'提交任务',confirm:async d=>{
  if(!d.has('confirm'))throw new Error('请核对选择范围和影响。')
  const nodes=d.getAll('ids')
  if(!nodes.length)throw new Error('至少选择一台节点。')
  const mode=d.get('mode')
  await request('/maintenance',{action,nodes,proxy:(mode==='proxy'?d.get('proxy').trim():mode)||''})
  close();notify('已提交 '+nodes.length+' 个维护任务，请查看节点回执');await mount()
 }})
}
async function discovery() {
 const state=await request('/discovery')
 return showInstall({id:'',fingerprint:ui.state.fingerprint,phase:'new'},true,state)
}
async function revoke(review){await request('/discovery',{count:0,review:review||undefined});close();notify('批量接入密钥已撤销')}
export default {id:'maintenance',label:'节点维护',group:'节点运维',icon:'tools',view,mount,actions:{'host-origin':origin,'host-removal':removal,'wave-up':()=>rollout(),'wave-back':()=>rollout('rollback'),'wave-status':waveStatus,maintain:action=>maintain(action),'discovery-open':discovery,'discovery-clear':revoke}}

