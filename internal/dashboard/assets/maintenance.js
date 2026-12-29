import {html,$,button,check,title,stamp,input,select,notice,status,empty} from './ui.js'
import {ui,name,request,catalog,node,nodeStatus} from './state.js'
import {open,close,notify,copyField} from './sheet.js'

import {quote} from './resources.js'

const kinds={proxy:'管理代理',upgrade:'版本升级',rollback:'版本回退'}
const states={pending:['等待节点','warn'],succeeded:['已确认','ok'],failed:['执行失败','bad'],expired:['任务已过期','muted'],revoked:['身份已撤销','muted']}
function view(){
 return html`${title('节点维护','维护任务使用节点管理连接，升级与回退需要本机授权。',button('discovery-open','批量接入','add','primary'))}
 <section class="surface block">
 <div class="between"><h2>批量操作</h2><div class="inline">${Object.entries(kinds).map(([key,label])=>button('maintain',label,key==='rollback'?'history':key==='upgrade'?'up':'link','small',key))}</div></div>
 ${catalog().nodes.map(n=>{
  const info=node(n.id)
  return html`<div class="between record"><div class="inline"><strong>${n.name}</strong>${nodeStatus(info)}</div>
   <small>${info.version||'尚未上报'} · ${info.drivers?.includes('updates-v1')?'已授权升级':'未授权升级'}</small></div>`
 })}
 ${notice('普通 Node 只接受管理代理配置。原生部署加 --allow-updates 后，才可以从官方发布页或本机受信离线目录更新。容器请重新部署对应镜像。')}
 </section>
 <section class="surface block module-group"><h2>最近任务</h2><div id="maintenance-jobs"></div></section>`
}
async function mount(){
 const box=$('#maintenance-jobs')
 const list=await request('/maintenance')
 if(!box?.isConnected)return
 box.innerHTML=list.length?list.map(j=>html`<div class="record"><div class="between">
 <strong>${name('nodes',j.node)} · ${kinds[j.action]} ${j.version}</strong>${status(...states[j.status])}</div>
 <small>${stamp(j.created)}　${j.result}</small></div>`):empty('layers','暂无维护记录','提交后可在这里确认每台节点的结果。')
}
function maintain(action){
 const available=catalog().nodes.filter(item=>node(item.id).online&&node(item.id).drivers?.includes(action==='proxy'?'maint-v1':'updates-v1'))
 if(!available.length) return open({title:kinds[action],body:notice('没有满足条件的在线节点。请检查节点版本及本机授权。')})
 open({title:kinds[action],body:html`
 ${action==='proxy'?html`${select('连接方式','mode',[['proxy','指定代理'],['system','系统环境变量'],['direct','直接连接']],'proxy')}
 ${input('代理地址','proxy','',html`type="password" autocomplete="new-password" placeholder="socks5h://host:1080"`,'支持 SOCKS5、SOCKS5H、HTTP 和 HTTPS。切换前测试控制器连通性。')}`:html`
 ${action==='upgrade'&&input('目标版本','version','',html`required placeholder="v2.x.y"`)}
 ${notice('会中断选中机器的已有连接。请先备份，建议先用一台非关键节点验证。版本回退不还原数据目录。','warn')}`}
 <h3>选择节点</h3>
 <div class="checks">${available.map(n=>html`<label class="check"><input type="checkbox" name="ids" value="${n.id}"/><span>${n.name}<small>${node(n.id).version}</small></span></label>`)}</div>
 ${check('已核对选择范围和影响','confirm',false)}`,apply:'提交任务',confirm:async d=>{
  if(!d.has('confirm'))throw new Error('请核对选择范围和影响。')
  const nodes=d.getAll('ids')
  if(!nodes.length)throw new Error('至少选择一台节点。')
  const mode=d.get('mode')
  await request('/maintenance',{action,nodes,version:d.get('version')||'',proxy:(mode==='proxy'?d.get('proxy').trim():mode)||''})
  close();notify('已提交 '+nodes.length+' 个维护任务，请查看节点回执');await mount()
 }})
}
async function discovery() {
 const state=await request('/discovery')
 const active=Date.parse(state.expires)>Date.now()&&state.remaining>0
 open({title:'批量接入新节点',body:html`
  ${active&&notice('现有密钥还能登记 '+state.remaining+' 台设备，有效至 '+stamp(state.expires)+'。重新生成将令未使用名额失效。','warn')}
  ${input('登记上限','count',5,html`type="number" min="1" max="100" required`)}
  ${notice('密钥有效期 10 分钟，仅新增节点。新机器自动出现在资源目录，不分配线路或自动启用转发。')}
 `,secondary:active?button('discovery-clear','撤销密钥','close','red'):'',apply:'生成密钥',confirm:async d=>{
   const data=await request('/discovery',{count:+d.get('count')})
   open({title:'批量接入密钥已生成',body:html`
   ${notice('有效至 '+stamp(data.expires)+'，将密钥单独保存至每台机器的私有文件，再替换命令中的节点 ID 和业务地址。','warn')}
   ${copyField('discover-key','临时密钥',data.token,true)}
   ${copyField('discover-cli','命令示例','hopaxis node --controller '+quote(ui.state.controller || location.origin)+' --fingerprint '+quote(data.fingerprint)+' --id UNIQUE_NODE_ID --announce-address NODE_ADDRESS --token-file /run/secrets/enrollment')}
   `})
 }})
}
async function revoke(){await request('/discovery',{count:0});close();notify('批量接入密钥已撤销')}
export default {id:'maintenance',label:'节点维护',group:'运行与维护',icon:'tools',view,mount,actions:{maintain,'discovery-open':discovery,'discovery-clear':revoke}}

