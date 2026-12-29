import {
  html, title, button, tool, icon, input, select, status, tabs, empty, stamp, notice, details,
} from './ui.js'
import {
  ui, name, speed, lastSeen, nodeStatus, jobStatus, request, activeJob,
} from './state.js'
import { changes } from './changes.js'
import { pathChain } from './routes.js'
import { ask, open, copyField, close, notify } from './sheet.js'

export function progress() {
  const job = activeJob()
  if (!job) return ''
  return html`<div class="progress">
    ${icon('refresh')}<span>${job.status === 'rolling_back' ? '正在回退' : '正在下发'}版本 ${job.revision}，已收到 ${job.completed} / ${job.nodes?.length || 0} 个节点回执。</span>
    ${button('view-jobs','查看进度','next','plain small')}
  </div>`
}
function logRow(job,history) {
  const nodes = (job.nodes || []).map(id=>name('nodes',id))
  const current = ui.state.revision === job.revision
  return html`<div class="record">
    <div class="between">
      <div class="inline">
        <h3>版本 ${job.revision}</h3>
        ${history ? current && status('当前版本','ok') : jobStatus(job)}
      </div>
      <div class="inline">
        ${!history && job.status === 'pending' && button('cancel-job','取消并回退','history','small red',job.id)}
        ${history && !current && button('rollback','回退到此版本','history','small',job.revision)}
      </div>
    </div>
    <small>${stamp(job.created_at)}　${job.actor}</small>
    ${job.error && notice(job.error,'bad')}
    ${nodes.length > 0 && html`<div class="inline">${pathChain(nodes)}<small>回执 ${job.completed} / ${nodes.length}</small></div>`}
    ${job.changes?.length > 0 && html`<details class="log-details"><summary>${job.changes.length} 项变更</summary>${changes(job.changes)}</details>`}
  </div>`
}
function diagnosis() {
  const rows = ui.state.nodes
  if (!rows.length) return empty('node','没有可诊断的节点','请先登记节点并启动 Node。',button('new-nodes','接入节点','add','primary'))
  return html`<div class="inventory">${rows.map(info => html`
    <div class="record">
      <div class="between"><div class="inline"><h3>${name('nodes',info.id)}</h3>${nodeStatus(info)}</div>
        ${button('inspect-nodes','查看节点','next','small plain',info.id)}</div>
      ${info.error && notice(info.error,'bad')}
      ${info.meter_error && notice('计量异常，'+info.meter_error,'warn')}
      <div class="between">
        <small>上次上报　${lastSeen(info)}　配置版本 ${info.revision}</small>
        ${speed(info)}
      </div>
    </div>`)}</div>
    ${notice('在线表示控制器收到心跳。请单独验证落地服务和实际业务连接。')}`
}
export function activityPage() {
  const section = ui.activity
  const rows = ui.state[section]
  return html`${title('诊断')}
    <section class="glass block">
      ${tabs('activity',{nodes:'节点状态',jobs:'变更作业',history:'配置历史'},section,'诊断内容')}
      ${section === 'nodes' ? diagnosis() :
        rows.length ? rows.map(job=>logRow(job,section==='history')) :
          empty('history','暂无变更记录','提交线路或资源变更后，可以在这里跟踪执行结果。')}
    </section>`
}

export function cancelJob(id) {
  ask('取消作业并回退',notice('控制器将按反向顺序恢复旧配置。离线节点需要重新连接并确认回退，期间不能提交新变更。','warn'),
    '取消并回退', async()=>{
      await request('/jobs/'+encodeURIComponent(id)+'/cancel',{})
      close()
      await ui.refresh()
    })
}
export function settingsPage() {
  return html`${title('设置',null,button('view-audit','操作记录','history'))}
    <div class="settings">
      <section class="glass block">
        <h2>控制器</h2>
        ${details([
          ['管理地址',ui.state.controller || location.origin],['程序版本',ui.state.version],
          ['配置版本',ui.state.revision],['管理指纹',ui.state.fingerprint],
        ])}
        <div class="between">
          <h3>外观</h3>${tabs('theme',{system:'自动',light:'浅色',dark:'深色'},ui.theme,'界面外观')}
        </div>
      </section>
      <section class="glass block">
        <h2>备份与恢复</h2>
        <p>下载一致的控制器数据库副本。备份包含身份与访问凭据，请加密离线保存，另行保管外部 TLS 证书和密钥。</p>
        <a href="/api/v2/backup" download="hopaxis.db" class="btn">${icon('backup')}下载备份</a>
        <details class="fold">
          <summary>如何在新控制器恢复</summary>
          <p>隔离旧控制器，使用全新的数据目录离线恢复。启动后核对各节点已执行的配置版本。</p>
          ${copyField('restore','离线恢复命令','hopaxis restore --data /var/lib/hopaxis/controller --from /path/to/hopaxis.db')}
        </details>
      </section>
      <section class="glass block keys">
        <div class="between"><h2>API 密钥</h2>${button('new-key','新建密钥','add')}</div>
        <p>使用 Bearer 令牌访问 <code>/api/v2</code>。可按应用分别签发密钥并随时撤销。</p>
        ${ui.state.keys.map(key=>html`<div class="between key-line">
          <div><h3>${key.name}</h3><small>${key.scope === 'read' ? '只读' : '读写'}　${stamp(key.created_at)}</small></div>
          ${button('delete-key','撤销','trash','red small',key.id)}
        </div>`)}
      </section>
    </div>`
}
export function newKey() {
  open({title:'新建 API 密钥',apply:'生成密钥',body:html`
    ${input('应用名称','name','',html`required maxlength="128" placeholder="例如 Xboard"`)}
    ${select('权限','scope',[['read','只读'],['write','读写']],'read')}
    ${notice('只读可查看全部资源、用量与作业。读写还可提交目录变更。密钥不能管理身份或下载备份。')}`,
    confirm:async(data)=>{
      const {token} = await request('/keys',{name:data.get('name').trim(),scope:data.get('scope')})
      open({ title:'保存 API 密钥',body:html`
        ${notice('密钥仅显示一次。请保存到安全位置，关闭后将无法再次查看。','warn')}
        ${copyField('api-key','Bearer 令牌',token,true)}` })
      await ui.refresh()
    },
  })
}
export function deleteKey(id) {
  const key = ui.state.keys.find(k=>k.id===id)
  ask('撤销密钥',notice('撤销后「'+key.name+'」将无法继续调用 API。此操作不可撤销。','warn'),
    '撤销密钥',async()=>{
      await request('/keys/'+encodeURIComponent(id), undefined, 'DELETE')
      close()
      await ui.refresh()
      notify('密钥已撤销')
    })
}
