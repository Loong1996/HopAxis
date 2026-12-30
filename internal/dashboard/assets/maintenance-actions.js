import {html, button, check, input, select, notice, stamp, details} from './ui.js'
import {request, ui, name} from './state.js'
import {open, close, notify} from './sheet.js'
import {versionNodes} from './node-versions.js'

export function approval(label) {
  return html`${input('主管理员密码','password','',html`type="password" required autocomplete="current-password"`)}
    ${input('动态码或恢复码（已启用两步验证时必填）','otp','',html`autocomplete="one-time-code"`)}
    ${check(label,'confirm',false)}`
}

export async function approved(path,payload,d,form) {
  if(!d.has('confirm')) throw new Error('请核实影响范围并确认操作。')
  try {
    return await request(path,{...payload,password:d.get('password'),otp:d.get('otp')||'',confirm:true})
  } finally {form.elements.password.value='';form.elements.otp.value=''}
}

export async function origin(id) {
  const path='/maintenance/origin/'+encodeURIComponent(id)
  const x=await request(path)
  const choices=x.addresses.filter(a=>a!==x.address).map(a=>[a,a])
  if(x.address&&(!x.can_restore||x.previous))choices.unshift(['startup','回到节点启动配置'])
  if(x.can_restore)choices.unshift(['restore','回切至 '+(x.previous||'节点原启动地址')])
  const allowed=!x.block&&choices.length
  open({title:name('nodes',id)+' · 管理入口',body:html`
    ${details([['当前策略',x.address||'沿用节点启动地址'],['最近验证',x.state],['节点指纹',html`<code>${x.key}</code>`]])}
    ${notice('仅可选择本机 --advertise 或 HOPAXIS_MANAGEMENT_ORIGINS 配置的 HTTPS 根地址。节点会核对控制器公钥、双向证书与本次授权，失败保留原连接。')}
    ${x.block&&notice(x.block,'warn')}
    ${allowed?html`${select('切换到','address',choices,choices[0][0])}${approval('已核对管理入口、主机指纹和回切路径')}`:notice('当前没有其他可用入口。')}
    `,apply:'验证并改派',confirm:allowed?async(d,form)=>{
      const restore=d.get('address')==='restore'
      const startup=d.get('address')==='startup'
      await approved(path,{review:x.review,address:startup?'':restore?x.previous:d.get('address'),restore,startup},d,form)
      close();notify('已派发，请重新打开管理入口核对回连。')
    }:null})
}

export async function removal(id) {
  const path='/maintenance/removal/'+encodeURIComponent(id)
  const x=await request(path)
  const labels={cleanup:'下发在线清理',remove:'核对回执并移除',offline:'离线撤销并移除'}
  const offline=x.action==='offline'
  open({title:name('nodes',id)+' · 移除预检',danger:true,body:html`
    ${details([['节点 ID',id],['目录版本',x.node.catalog],['心跳',x.node.online?'在线':'离线'],['最近上报',stamp(x.node.last_seen)],['节点指纹',html`<code>${x.node.node_key}</code>`]])}
    <h3>关联资源与待办</h3>
    ${x.dependencies.length?x.dependencies.map(item=>notice(item,'warn')):notice('未发现阻断移除的依赖。')}
    ${x.action==='cleanup'&&notice('在线清理只核对空监听并清除转发策略缓存，不会卸载程序、抹除计量或重启服务。收到回执后请在 5 分钟内重新打开预检完成移除。','warn')}
    ${x.action==='remove'&&notice('节点已确认清理。移除后撤销主机证书并删除目录记录，宿主机上的程序和文件仍需本机维护。','warn')}
    ${offline&&html`${notice('离线只能收回凭据和删除目录记录。旧机可能仍在执行上次配置，不能据此认定清理成功。','warn')}
      ${check('已在宿主机停机或隔离原实例','isolated',false)}`}
    ${x.action&&html`${input('准确输入节点 ID','confirm_id','',html`required autocomplete="off"`)}
      ${approval('确认执行'+labels[x.action])}`}`,apply:labels[x.action],
    confirm:x.action?async(d,form)=>{
      if(d.get('confirm_id')!==id||offline&&!d.has('isolated')) throw new Error('请准确输入节点 ID 并核对隔离情况。')
      await approved(path,{action:x.action,review:x.review,confirm_id:id,isolated:d.has('isolated')},d,form)
      close();await ui.refresh()
      notify(x.action==='cleanup'?'已派发清理，请核对回执后完成移除。':'已撤销并移除节点。')
    }:null})
}

export function rollout(action='upgrade',version='',eligible) {
  const available=versionNodes(action==='rollback').filter(n=>n.version&&(!eligible||eligible.includes(n.id)))
  const snap=new Map(available.map(n=>[n.id,{current:n.version,previous:n.update?.previous||''}]))
  if(!available.length)return open({title:'分波维护',body:notice('没有可用的已授权节点。')})
  const back=action==='rollback'
  open({title:back?'分波回滚上一版':action==='downgrade'?'分波回退到历史版本':'分波升级',apply:'批准并开始',body:html`
    ${!back&&input('目标正式版','version',version,action==='downgrade'?html`readonly`:html`required placeholder="v2.x.y"`)}
    ${input('每波节点数','size',5,html`type="number" required min="1" max="100"`)}
    ${input('通过上一波检查后等待（秒）','interval',15,html`type="number" required min="1" max="600"`)}
    ${notice('按列表顺序执行，最多 100 台。切换会短暂中断服务。回执失败、超时或身份变化会停止后续波次。','warn')}
    <div class="checks">${available.map(n=>html`<label class="check"><input type="checkbox" name="ids" value="${n.id}"><span>${name('nodes',n.id)} · ${n.version} ${back?'→ '+(n.update?.previous||'本机上一版'):''}</span></label>`)}</div>
    ${approval('已核对选择范围、版本及维护窗口')}`,confirm:async(d,form)=>{
      const nodes=d.getAll('ids')
      if(!nodes.length||nodes.length>100)throw new Error('请选择 1 至 100 台节点。')
      const expected=Object.fromEntries(nodes.map(id=>[id,snap.get(id)]))
      await approved('/maintenance/waves',{size:+d.get('size'),interval:+d.get('interval'),request:{action,version:d.get('version')?.trim()||'',expected,nodes}},d,form)
      close();ui.navigate('maintenance');notify('已开始分波维护，可在波次进度中核对结果。')
    }})
}

export async function waveStatus() {
  const p=await request('/maintenance/waves')
  if(!p.id)return open({title:'波次进度',body:notice('暂无滚动维护记录。')})
  const running=['running','waiting'].includes(p.status)
  const label={running:'等待本波回执',waiting:'等待下一波',succeeded:'全部完成',failed:'已因异常停止',stopped:'已手动停止'}
  open({title:'波次进度',body:html`
    ${details([['目标',p.request.version||'本机上一版'],['已派发',p.sent+' / '+p.request.nodes.length],['每波',p.size+' 台，间隔 '+p.interval+' 秒'],['当前状态',label[p.status]],['本波节点',Object.keys(p.tasks).join('、')],['最早下一波',p.status==='waiting'?stamp(p.next):'—']])}
    ${p.detail&&notice(p.detail,p.status==='failed'?'warn':'')}
    ${button('wave-status','重新检查','refresh','small')}
    ${running&&approval('停止尚未派发的波次，已派发任务继续执行')}`,apply:'停止后续波次',confirm:running?async(d,form)=>{
      await approved('/maintenance/waves/stop',{id:p.id},d,form)
      close();notify('已停止后续波次。')
    }:null})
}
