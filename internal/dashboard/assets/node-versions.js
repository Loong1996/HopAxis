import {html, check, input, notice} from './ui.js'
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
  const snapshot=new Map(list.map(n=>[n.id,{current:n.version||'',previous:n.update?.previous||''}]))
  open({title,apply:'提交维护任务',body:html`
    ${!rollback&&input('目标版本','version',version,html`required placeholder="v2.x.y"`)}
    ${notice('已选节点上的连接会中断。建议先用一台非关键节点验证。回滚只切换程序版本。','warn')}
    <h3>选择节点</h3>
    <div class="checks">${list.map(n=>html`<label class="check"><input type="checkbox" name="ids" value="${n.id}">
      <span>${name('nodes',n.id)} <small data-i18n-skip>${n.version}
        ${rollback?(n.update?.previous?' → '+n.update.previous:' · '+t('由旧节点核对上一版')):''}</small></span></label>`)}</div>
    ${check('已确认选择范围和影响','confirm',false)}`,
    confirm:async form=>{
      const nodes=form.getAll('ids')
      if(!form.has('confirm')||!nodes.length)throw new Error(t('请选择节点并核对影响范围。'))
      if(nodes.length>100)throw new Error(t('每批最多选择 100 个节点。'))
      const expected=Object.fromEntries(nodes.map(id=>[id,snapshot.get(id)]))
      await request('/maintenance',{nodes,action,version:form.get('version')?.trim()||'',expected})
      close()
      ui.navigate('maintenance')
      notify('已提交，请查看各节点的维护回执。')
    }})
}
