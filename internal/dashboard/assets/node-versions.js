import {html, $, check, input, notice, select} from './ui.js'
import {approvalCredentials,approved} from './maintenance-actions.js'
import {ui,request,name} from './state.js'
import {open,close,notify} from './sheet.js'
import {t} from './i18n.js'

// Both the update center and the maintenance page take the same immutable
// snapshot of each selected version. Never retarget a stale open dialog.
export function versionNodes(rollback=false) {
  return ui.state.nodes.filter(n=>n.online && !n.diverged && !n.update?.busy &&
    n.drivers?.includes('maint-v1') && n.drivers.includes('updates-v1') &&
    (!rollback || !n.update || n.update.previous))
}

export function versionHint(n) {
  if (!n.update) return ''
  return n.update.busy ? t('正在切换版本') : n.update.previous ?
    t('上一版')+' '+n.update.previous : t('尚无上一版')
}

export function chooseVersion(action,version='',fromCenter=false) {
  const rollback=action==='rollback'
  const title=fromCenter ? (rollback?'回滚转发节点':'升级转发节点') : (rollback?'版本回退':'版本升级')
  const list=versionNodes(rollback)
  if (!list.length) {
    const msg=rollback?'没有可回滚的在线节点。首次成功升级后才会保留上一版。':'没有满足条件的在线节点。请检查节点版本及本机授权。'
    return open({title,body:notice(t(msg))})
  }
  versionDialog(title,action,version,list)
}

export function historicalRollback(version,eligible) {
  const allowed=new Set(eligible)
  const list=versionNodes().filter(n=>n.version&&allowed.has(n.id))
  if(!list.length)return open({title:'分波维护',body:notice(t('没有可用的已授权节点。'))})
  versionDialog('分波回退到历史版本','downgrade',version,list)
}

// One immutable set of reviewed versions for both deployment modes. A
// historical target never has a direct path around compatibility review.
function versionDialog(title,action,version,list) {
  const history=action==='downgrade',rollback=action==='rollback'
  const expected=new Map(list.map(n=>[n.id,{current:n.version||'',previous:n.update?.previous||''}]))
  const choose=!history&&list.some(n=>n.version)
  let waves=history
  open({title,apply:history?'批准并开始':'提交维护任务',body:html`
    ${!rollback&&input(history?'目标正式版':'目标版本','version',version,history?html`readonly`:html`required placeholder="v2.x.y"`)}
    ${choose&&select(t('执行方式'),'deployment',[['direct',t('一次提交')],['waves',t('分波执行')]],'direct')}
    <div id="version-policy"></div>
    <div class="between"><h3 data-i18n>选择节点</h3><small id="version-count" aria-live="polite"></small></div>
    <div id="version-choices" class="checks">${list.map(n=>html`<label class="check"><input type="checkbox" name="ids" value="${n.id}">
      <span><span data-i18n-skip>${name('nodes',n.id)}</span> <small data-i18n-skip>${n.version}
        ${rollback?(n.update?.previous?' → '+n.update.previous:' · '+t('由旧节点核对上一版')):''}</small></span></label>`)}</div>
    <div id="version-auth" hidden></div>
    ${check('已核对选择范围、版本及维护窗口','confirm',false)}`,
    confirm:async (values,form)=>{
      const nodes=values.getAll('ids')
      if(!values.has('confirm')||!nodes.length)throw new Error(t('请选择节点并核对影响范围。'))
      if(nodes.length>100)throw new Error(t('每批最多选择 100 个节点。'))
      if(nodes.some(id=>!expected.has(id)||waves&&!expected.get(id).current))throw new Error(t('所选节点的版本不可用，请刷新后重选。'))
      const payload={nodes,action,version:history?version:rollback?'':values.get('version').trim(),
        expected:Object.fromEntries(nodes.map(id=>[id,expected.get(id)]))}
      if(waves){
        await approved('/maintenance/waves',{size:Number(values.get('size')),interval:Number(values.get('interval')),request:payload},values,form)
      }else{
        await request('/maintenance',payload)
      }
      close()
      ui.navigate('maintenance')
      notify(t(waves?'已开始分波维护，可在波次进度中核对结果。':'已提交，请查看各节点的维护回执。'))
    }})
  const form=$('#sheet form')
  const boxes=Array.from(form.querySelectorAll('[name=ids]'))
  const count=()=>{
    const selected=boxes.filter(b=>!b.disabled&&b.checked).length
    const steps=waves?Math.ceil(selected/Math.max(1,Number(form.elements.namedItem('size')?.value)||1)):0
    $('#version-count').textContent=t('已选择节点')+' '+selected+' / '+boxes.filter(b=>!b.disabled).length+
      (steps?' · '+t('预计波次')+' '+steps:'')
  }
  const update=()=>{
    waves=history||form.elements.deployment?.value==='waves'
    $('#version-policy').innerHTML=waves?html`
      <div class="fields">${input('每波节点数','size',5,html`type="number" required min="1" max="100"`)}
       ${input('通过上一波检查后等待（秒）','interval',15,html`type="number" required min="1" max="600"`)}</div>
      ${notice(t('按列表顺序执行，最多 100 台。切换会短暂中断服务。回执失败、超时或身份变化会停止后续波次。'),'warn')}
      ${list.some(n=>!n.version)&&html`<small data-i18n>分波执行仅列出已上报版本的节点。</small>`}`:
      notice(t('已选节点上的连接会中断。建议先用一台非关键节点验证。回滚只切换程序版本。'),'warn')
    for(const b of boxes) {
      b.closest('label').hidden=b.disabled=waves&&!expected.get(b.value).current
      if(b.disabled)b.checked=false
    }
    const auth=$('#version-auth')
    auth.hidden=!waves
    auth.innerHTML=waves?approvalCredentials():''
    form.elements.confirm.checked=false
    form.querySelector('[type=submit]').textContent=t(waves?'批准并开始':'提交维护任务')
    count()
  }
  if(choose)form.elements.deployment.onchange=update
  form.addEventListener('input',e=>{
    if(['ids','version','size','interval'].includes(e.target.name)){
      form.elements.confirm.checked=false
      count()
    }
  })
  update()
}
