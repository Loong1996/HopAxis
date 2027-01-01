import {mountRegion} from './react-root.js'
// Kernel work is a separate, scoped operation. It never submits a route
// change. After a receipt the old plan is discarded and the same draft is
// re-planned against the controller, with a fresh confirmation.
import {$, $$, button, check, notice, status} from './ui.js'
import {ui, request, name, driverName} from './state.js'
import {guarded, open, back} from './sheet.js'
import {t} from './console-preferences.js'

const names = {
  missing: '未安装',
  incompatible: '版本不兼容',
  unavailable: '不可用',
  permission: '缺权限',
  dependency: '缺依赖',
  unsupported: '不支持',
  offline: '离线',
  error: '运行异常',
  unknown: '尚未上报',
}
const verbs = {install: '仅安装缺失内核', upgrade: '升级不兼容版本', refresh: '重新检测'}
const live = task => ['pending', 'running', 'cancelling'].includes(task.status)
const driver = key => (key === 'gost-relay' ? 'GOST Relay' : driverName(key))
const tag = value => <span data-i18n="">{value}</span>
const subject = row => (
  <>
    {' '}
    <strong data-i18n-skip="">{name('nodes', row.node)}</strong>
    {' · '}
    {driver(row.driver)}
  </>
)
const targets = (rows, action) => {
  const test = {install: 'can_install', upgrade: 'can_upgrade', refresh: 'can_refresh'}[action]
  const seen = new Set(),
    list = []
  for (const row of rows) {
    const key = action === 'refresh' ? row.node : row.node + '/' + row.driver
    if (!row[test] || seen.has(key)) continue
    seen.add(key)
    list.push({
      node: row.node,
      driver: row.driver,
      ...(action !== 'refresh' && row.version ? {version: row.version} : {}),
    })
    if (list.length === 100) break
  }
  return list
}
export function kernelDraft(rows = []) {
  if (!rows?.length) return ''
  const render = row => (
    <div className="draft-kernel">
      <div>
        {subject(row)} {row.version && <small>{row.version}</small>}
      </div>
      {status(names[row.state] || '尚未上报', 'warn')}
      {row.reason && <small>{tag(row.reason)}</small>}
    </div>
  )
  return (
    <section className="draft-kernels" id="kernel-dependencies">
      <div className="between">
        <h3 data-i18n="">核对转发内核</h3>
        <small>
          {new Set(rows.map(r => r.node)).size} {tag('台节点需要检查')}
        </small>
      </div>
      <p data-i18n="">按实际路径检查入口、中转和出口。仅处理已获本机授权的节点，单批最多 100 项。</p>
      {rows.slice(0, 5).map(render)}
      {rows.length > 5 && (
        <details className="fold">
          <summary>查看全部缺失项</summary>
          {rows.slice(5).map(render)}
        </details>
      )}
      <div className="actions">
        {Object.entries(verbs).map(
          ([action, verb]) =>
            (targets(rows, action).length || action === 'refresh') &&
            button(
              'draft-kernel',
              verb,
              action === 'refresh' ? 'refresh' : 'package',
              action === 'install' ? 'small primary' : 'small',
              action,
            ),
        )}
      </div>
      <div id="kernel-draft-status" role="status"></div>
    </section>
  )
}
export function bindKernelDraft(rows, resume, block = false) {
  const root = $('#kernel-dependencies')
  if (!root || !rows?.length) return
  const box = $('#kernel-draft-status', root)
  const submit = $('button[type=submit]', root.closest('form'))
  if (submit && block) submit.disabled = true
  const checked = async () => {
    if (!root.isConnected) return
    await ui.refresh()
    if (root.isConnected) await resume()
  }
  const lock = value => {
    for (const el of $$('[data-do=draft-kernel]', root)) el.disabled = value
    if (submit) submit.disabled = value || block
  }
  async function watch(ids, deadline) {
    if (!root.isConnected) return
    let finished = false
    try {
      const inventory = await request('/kernels')
      if (!root.isConnected) return
      const tasks = inventory.tasks.filter(task => ids.has(task.id))
      const waiting = tasks.filter(live)
      const bad = tasks.filter(task => !live(task) && task.status !== 'succeeded')
      if (tasks.length !== ids.size || Date.now() >= deadline)
        throw new Error(t('请到转发内核管理核对任务记录，再重新检测。'))
      if (bad.length) {
        mountRegion(
          box,
          bad.map(v => notice(name('nodes', v.node) + ' · ' + (v.error || v.status), 'warn')),
        )
        if (!waiting.length) {
          lock(false)
          return
        }
      } else {
        mountRegion(
          box,
          <small>
            {tag('已收到节点回执')} {tasks.length - waiting.length}
            {' / '}
            {ids.size}
          </small>,
        )
      }
      if (!waiting.length) {
        finished = true
        await checked()
        return
      }
      setTimeout(() => watch(ids, deadline), 1400)
    } catch (error) {
      if (!root.isConnected) return
      if (error.status === 401) return window.dispatchEvent(new Event('session-expired'))
      lock(false)
      if (finished && submit) submit.disabled = true
      mountRegion(box, notice(error.message, 'warn'))
    }
  }
  async function run(action) {
    const requestBody = {action, targets: targets(rows, action)}
    if (!requestBody.targets.length) return checked()
    const plan = await request('/kernels/preview', requestBody)
    if (!root.isConnected) return
    if (!plan.targets.length) return checked()
    const impact = plan.impact || []
    const apply = async () => {
      const data = await request('/kernels/apply', {
        ...requestBody,
        review: plan.review,
        confirm_impact: impact.length > 0,
      })
      if (action !== 'refresh') back()
      if (!root.isConnected) return
      lock(true)
      const ids = new Set((data.tasks || []).map(task => task.id))
      if (!ids.size) return checked()
      mountRegion(box, tag('已提交，等待节点安装和重新上报。'))
      setTimeout(() => watch(ids, Date.now() + 16 * 60 * 1000), 700)
    }
    if (action === 'refresh') return apply()
    open({
      title: verbs[action],
      push: true,
      body: (
        <section className="draft-kernels">
          <p data-i18n="">仅执行下列内核任务。完成后自动重新预览，线路变更仍需确认。</p>
          {plan.targets.map((row, index) => (
            <div key={index} className="draft-kernel">
              <span>{subject(row)}</span>
              <code>{row.version}</code>
            </div>
          ))}
          {plan.skipped?.length > 0 && notice(tag('已就绪的内核已跳过。'))}
          {impact.length > 0 && (
            <>
              {' '}
              {notice(tag('切换可能中断下列监听的现有连接。'), 'warn')}
              {impact.map((i, index) => (
                <div key={index}>
                  {subject(i)}
                  {' · '}
                  {tag('监听数')} {i.count}
                </div>
              ))}
              {check('我已确认连接影响和维护窗口', 'impact', false)}
            </>
          )}
          {check('已核对节点、版本和操作范围', 'approved', false)}
        </section>
      ),
      apply: '确认执行',
      confirm: async d => {
        if (!d.has('approved') || (impact.length && !d.has('impact')))
          throw new Error(t('请逐项核对影响并确认。'))
        await apply()
      },
    })
  }
  root.addEventListener('click', event => {
    const action = event.target.closest('button[data-do=draft-kernel]')?.dataset.id
    if (action && !ui.busy) {
      event.stopPropagation()
      guarded(() => run(action))
    }
  })
}
