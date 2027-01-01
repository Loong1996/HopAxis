import {mountRegion, textPart} from './react-root.js'
import {policySummary} from './batch-transfer.js'
import {accessName, accessBroad} from './access-fields.js'
import {$, icon, notice, select, options, stamp, status, empty} from './ui.js'
import {ui, request, find, name, protocolName, limitText} from './state.js'
import {close, open, guarded, report} from './sheet.js'
import {changes} from './changes.js'
import {kernelDraft, bindKernelDraft} from './kernel-draft.js'
import {routeList, pathChain} from './routes.js'
import {jobMessage} from './feedback.js'

const base = '/batch-tasks'
const operations = {
  trial: '试跑并逐项改端口',
  add: '新增线路',
  copy: '复制线路',
  edit: '修改模板或落地',
  group: '调整分组',
  enable: '启用线路',
  pause: '停用线路',
  restart: '重启入口',
  delete: '删除线路',
}
const states = {
  queued: ['等待下发', 'muted'],
  applying: ['下发中', 'warn'],
  rolling_back: ['回退中', 'warn'],
  succeeded: ['成功', 'ok'],
  failed: ['失败', 'bad'],
  skipped: ['已跳过', 'muted'],
  cancelled: ['已取消', 'muted'],
}
const badge = s => status(...states[s])
const danger = op => ['pause', 'delete', 'restart'].includes(op)
const taskPath = id => base + '/' + encodeURIComponent(id)
const label = s => s.name || s.target || s.id

export function executionOptions() {
  return (
    <div data-part="execution" className="batch-execution">
      {select(
        '执行方式',
        'execution',
        [
          ['atomic', '整批下发，失败全部回退'],
          ['background', '后台逐项执行，保留成功项'],
        ],
        'atomic',
      )}
      <small data-part="background" hidden>
        每次最多 5000
        条。需要下发时逐条等待回执，纯目录变更可分块保存。会影响其他线路或共享中转的变更将跳过。进度可在「后台任务」查看。
      </small>
    </div>
  )
}

// Existing selection and import validation stay shared with atomic changes.
// A task sends only the edited fields for each selected ID, never a catalog.
export async function previewTask(operation, selected, result, ny, onApplied, trialFirst) {
  const {changed, draft, ignored} = result
  const byID = new Map(draft.services.map(s => [s.id, s]))
  const items =
    operation === 'add'
      ? changed.map(({id, restart_token, ...add}) => ({add}))
      : selected.map(({id}, i) => {
          const v = operation === 'copy' ? changed[i] : byID.get(id)
          if (operation === 'group') return {id, groups: v.groups || []}
          if (['edit', 'copy', 'trial'].includes(operation)) {
            const {template_id, target, destination_id} = v
            return {
              id,
              edit: {
                template_id,
                target,
                destination_id,
                port: operation === 'copy' ? v.port : operation === 'trial' ? v.port || undefined : undefined,
              },
            }
          }
          return {id}
        })
  if (!items.length || items.length > 5000)
    throw new Error('后台任务每次可处理 1 至 5000 条线路，请分批选择或使用整批下发。')
  if (operation === 'trial') {
    const pos = items.findIndex(v => v.id === trialFirst)
    if (pos < 0 || items.length < 2) throw new Error('请至少选择两条，并指定试跑线路。')
    items.unshift(...items.splice(pos, 1))
  }
  const payload = {revision: ui.state.revision, operation, items}
  if (new Blob([JSON.stringify(payload)]).size > 8 * 1024 * 1024)
    throw new Error('后台任务展开后超过 8 MiB，请分批操作。')
  const rerun = () => request(base + '/preview', payload)
  reviewTask(await rerun(), {onApplied, ny, ignored, rerun})
}

function describe(items) {
  const labels = new Map(items.map(r => [r.service.id, label(r.service)]))
  return text => text.replace(/\bs[0-9a-f]{18}\b/g, id => labels.get(id) || name('services', id))
}

function reviewItem(r, op, readable) {
  const s = r.service
  const t = find('templates', s.template_id)
  const via = id => name('nodes', id)
  const paths = r.routes || []
  const openACL = accessBroad(t)
  return (
    <article className="batch-line" data-state={r.state ?? ''}>
      <div className="between">
        <strong translate="no">{label(s)}</strong>
        {r.state === 'queued' ? status('可下发', 'ok') : badge(r.state)}
      </div>
      <small>
        {t?.name || s.template_id}
        {' · '}
        {protocolName(t?.protocol) || ''}
        {' · '}
        {r.port || s.port || '自动'}
        {' → '}
        {s.target}
        {' · '}
        {s.disabled ? '停用' : '启用'}
      </small>
      {r.source && (
        <small>
          {'复制自 '}
          {name('services', r.source)}
        </small>
      )}
      {(op === 'group' || s.groups?.length) && (
        <small>
          {'分组 · '}
          {s.groups?.join('、') || '未分组'}
        </small>
      )}
      {s.targets && (
        <small>
          {s.targets.strategy}
          {' · '}
          {s.targets.addresses.join('、')}
        </small>
      )}
      {['add', 'copy', 'edit', 'enable'].includes(op) && (
        <>
          {' '}
          <small>
            {'归属 · '}
            {s.owner || '未指定'}
            {'　'}
            {limitText(s)}
            {' · '}
            {t?.meter ? '计量' : '不计量'}
          </small>
          {s.limits && <small>{policySummary(s)}</small>}
          <small className={(openACL ? 'warn' : '') ?? ''}>
            {'允许来源 · '}
            {accessName(t)} {openACL && (t?.access_group ? '（请核对默认动作）' : '（含全部来源）')}
          </small>
        </>
      )}
      {r.reason && <p className="batch-reason">{readable(r.reason)}</p>}
      {(paths.length > 0 || r.changes?.length > 0) && (
        <details className="log-details">
          <summary>
            {'核对路径与变更 · '}
            {r.nodes || 0}
            {' 个节点'}
          </summary>
          {paths.length > 0 &&
            routeList(
              paths,
              p => via(p.entry),
              via,
              () => s.targets,
            )}
          {paths.flatMap(p =>
            (p.relay_paths || []).map((branch, i) => (
              <React.Fragment key={i}>
                {' '}
                <small>
                  {'备用路径 '}
                  {i + 1}
                </small>
                {pathChain([
                  p.endpoint,
                  ...(branch.via || []),
                  ...(branch.exits || []).map(e => via(e.node_id)),
                  p.target,
                ])}
              </React.Fragment>
            )),
          )}
          {r.changes?.length > 0 && changes(r.changes.map(readable))}
        </details>
      )}
    </article>
  )
}

function reviewTask(data, {retry = false, ny = false, ignored = 0, onApplied, rerun, replace = false} = {}) {
  const {items, operation: op} = data
  const readable = describe(items)
  const ready = items.filter(r => r.state === 'queued').length
  const failed = items.filter(r => r.state === 'failed').length
  const warnings = {
    trial: '仅先下发第一条并授权对该规则的所有入口逐一进行 TCP 目标自测，其他线路等待逐条确认。',
    delete: '成功删除的线路不会随其他失败项恢复。',
    pause: '停用后对应线路将断开。',
    restart: '重建入口监听可能中断已有连接。',
  }
  open({
    wide: true,
    push: !replace,
    replace,
    danger: danger(op),
    title: retry ? '重试预览' : '后台任务预览',
    body: (
      <div className="batch-stack">
        {kernelDraft(data.kernel_requirements)}
        <div className="preview-title">
          <small>
            {retry ? '仅重试勾选项' : '按下列顺序执行'}
            {' · 版本 '}
            {data.revision}
          </small>
          <h3>
            {operations[op]}
            {' · '}
            {ready}
            {' 条可下发，'}
            {failed}
            {' 条失败，'}
            {items.length - ready - failed}
            {' 条跳过'}
          </h3>
        </div>
        {notice(
          (warnings[op] || '') +
            (ready
              ? '需要下发的线路逐条提交，成功项保留。回退完成后才继续下一条。'
              : '没有可下发项，确认后仅保存预检记录。'),
          'warn',
        )}
        {ny && notice('ny 线路均停用，不预留端口。' + (ignored ? '已合并 ' + ignored + ' 条重复规则。' : ''))}
        <div className="batch-inventory">
          <div id="batch-preview-items"></div>
          <div className="batch-pages" id="batch-preview-nav" hidden>
            {action('prev', icon('back'), 'plain')}
            <small></small>
            {action('next', icon('next'), 'plain')}
          </div>
        </div>
        <small>
          {'预览有效至 '}
          {stamp(data.expires_at)}。实际端口或线路配置变化后不会按旧预览下发。
        </small>
      </div>
    ),
    apply: op === 'trial' ? '确认试跑首条并自测' : ready ? (retry ? '确认重试' : '确认后台执行') : '保存记录',
    confirm: async () => {
      const task = await request(base + '/apply', {ticket: data.ticket})
      onApplied?.()
      ui.search = ''
      ui.routeFilter = 'all'
      ui.mobileDetail = false
      await openTasks(task)
    },
  })
  bindKernelDraft(data.kernel_requirements, async () => {
    if (ui.state.revision !== data.revision)
      throw new Error('目录在维护期间已变化。草稿仍保留，请返回核对后重新预览。')
    const next = await rerun()
    reviewTask(next, {onApplied, ny, ignored, rerun, retry, replace: true})
  })
  // Rendering only one page keeps the DOM bounded for 5000-row imports.
  const pageSize = 12,
    nav = $('#batch-preview-nav'),
    box = $('#batch-preview-items')
  const prev = $('[data-task=prev]', nav),
    next = $('[data-task=next]', nav)
  prev.setAttribute('aria-label', '上一页')
  next.setAttribute('aria-label', '下一页')
  let page = 0
  function draw() {
    const start = page * pageSize
    mountRegion(
      box,
      items.slice(start, start + pageSize).map(r => reviewItem(r, op, readable)),
    )
    nav.hidden = items.length <= pageSize
    prev.disabled = !page
    next.disabled = start + pageSize >= items.length
    $('small', nav).textContent =
      page + 1 + ' / ' + Math.ceil(items.length / pageSize) + ' 页 · 共 ' + items.length + ' 条'
  }
  prev.onclick = () => {
    page--
    draw()
    box.scrollIntoView({block: 'start'})
  }
  next.onclick = () => {
    page++
    draw()
    box.scrollIntoView({block: 'start'})
  }
  draw()
}

function action(key, text, style = '') {
  return (
    <button type="button" data-task={key ?? ''} className={'btn small ' + textPart(style)}>
      {text}
    </button>
  )
}
const pending = task =>
  (task.counts.queued || 0) + (task.counts.applying || 0) + (task.counts.rolling_back || 0)
function heading(task) {
  const done = task.total - pending(task)
  return (
    <>
      {' '}
      <div className="between">
        <h3>
          {operations[task.operation]}
          {' · '}
          {done}
          {' / '}
          {task.total}
          {' 条已处理'}
        </h3>
        {task.active
          ? status('执行中', 'warn')
          : task.counts.failed
            ? status('有失败项', 'bad')
            : status('处理结束', 'ok')}
      </div>
      <progress aria-label="处理进度" value={done ?? ''} max={task.total}></progress>
      <div className="inline">
        {Object.entries(states).map(
          ([state, [text, tone]]) => task.counts[state] > 0 && status(text + ' ' + task.counts[state], tone),
        )}
      </div>
      <small>
        {'第 '}
        {task.run}
        {' 轮 · 审核版本 '}
        {task.revision}
        {' · 更新于 '}
        {stamp(task.updated_at)}
      </small>
    </>
  )
}
function itemRow(r, canRetry, selected, readable) {
  const s = r.service
  const raw = r.reason || ''
  const reason = r.job ? jobMessage(raw) : readable(raw)
  return (
    <div className="batch-line" data-state={r.state ?? ''}>
      <div className="between">
        {canRetry && r.state === 'failed' ? (
          <label className="check">
            <input type="checkbox" data-failed={s.id ?? ''} defaultChecked={!!selected.has(s.id)} />
            <strong translate="no">{label(s)}</strong>
          </label>
        ) : (
          <strong translate="no">{label(s)}</strong>
        )}
        {badge(r.state)}
      </div>
      <small>
        {r.port || s.port || '自动'}
        {' → '}
        {s.target}
        {' · '}
        {s.id}
      </small>
      {r.source && (
        <small>
          {'复制自 '}
          {r.source}
        </small>
      )}
      {r.reason && <p className="batch-reason">{reason}</p>}
      {raw !== reason && (
        <details>
          <summary>原始错误</summary>
          <p>{raw}</p>
        </details>
      )}
      <small>
        {'已尝试 '}
        {r.attempts}
        {' 次'}
        {r.job && ' · 作业版本 ' + r.job_revision}
        {r.nodes > 0 && r.job && ' · 节点回执 ' + (r.finished_nodes || 0) + ' / ' + r.nodes}
      </small>
    </div>
  )
}

function taskBody() {
  return (
    <section className="batch-stack" id="batch-tasks">
      <div className="batch-task-picker">
        {select('最近的任务', 'taskID', [])}
        {action('refresh', <> {icon('refresh')}刷新</>)}
      </div>
      <div id="batch-progress" aria-live="polite" className="batch-progress"></div>
      <div id="batch-trial"></div>
      <div className="between" id="batch-running" hidden>
        <small>关闭窗口后继续执行，可从「批量管理 → 后台任务」查看。</small>
        {action('background', '转到后台', 'primary')}
      </div>
      <details id="batch-stop" hidden>
        <summary>停止剩余项</summary>
        <p>仅取消尚未下发的线路。当前作业会继续执行或回退，已成功的线路保持不变。</p>
        {action('stop', '确认停止剩余项', 'red')}
      </details>
      <div className="batch-task-picker">
        {select(
          '筛选结果',
          'taskFilter',
          [['', '全部结果'], ...Object.entries(states).map(([k, [v]]) => [k, v])],
          '',
        )}
        <div id="batch-retry-actions" className="inline" hidden>
          {action('all', '全选失败项', 'plain')}
          {action('clear', '清空', 'plain')}
          {action('retry', '预览重试', 'primary')}
        </div>
      </div>
      <div className="batch-inventory">
        <div id="batch-results"></div>
        <div className="batch-pages">
          {action('prev', icon('back'), 'plain')}
          <small id="batch-task-page"></small>
          {action('next', icon('next'), 'plain')}
        </div>
      </div>
    </section>
  )
}

// Poll only this connected sheet. Keep filter, page and selected failures
// separate from the server snapshots. A slow response cannot replace another
// selected task, reopen a closed dialog or reissue a mutation.
export async function openTasks(initial) {
  const history = await request(base)
  if (!history.length) {
    open({
      title: '后台批量任务',
      push: true,
      body: empty(
        'layers',
        '暂无后台任务',
        '在批量管理中选择「后台逐项执行」，确认后即可查看每条线路的进度。',
      ),
    })
    return
  }
  let task = initial || (await request(taskPath(history[0].id)))
  open({title: '后台批量任务', wide: true, push: !initial, body: taskBody()})
  const root = $('#batch-tasks')
  const picker = $('[name=taskID]', root)
  const filter = $('[name=taskFilter]', root)
  const buttonFor = key => $('[data-task="' + key + '"]', root)
  const selected = new Set()
  let page = 0,
    ticket = 0,
    timer
  const pageSize = 8
  mountRegion(
    picker,
    options(
      history.map(t => [
        t.id,
        stamp(t.created_at) + ' · ' + operations[t.operation] + ' · ' + t.total + ' 条 · ' + t.id.slice(0, 6),
      ]),
      task.id,
    ),
  )
  buttonFor('prev').setAttribute('aria-label', '上一页')
  buttonFor('next').setAttribute('aria-label', '下一页')

  function selection() {
    buttonFor('retry').disabled = !selected.size
    buttonFor('retry').textContent = '预览重试（' + selected.size + '）'
    buttonFor('clear').disabled = !selected.size
  }
  function draw() {
    const rows = filter.value ? task.items.filter(r => r.state === filter.value) : task.items
    const pages = Math.max(1, Math.ceil(rows.length / pageSize))
    page = Math.max(0, Math.min(page, pages - 1))
    const retry = !task.trial && !task.active && !!task.counts.failed
    const readable = describe(task.items)
    mountRegion($('#batch-progress', root), heading(task))
    const tr = task.trial
    const next = task.items.find(row => row.state === 'queued')
    const canTest = tr?.phase === 'blocked' && task.items[0].state === 'succeeded'
    mountRegion(
      $('#batch-trial', root),
      tr ? (
        <div className="batch-stack">
          <strong>
            {'试跑 · '}
            {label(task.items[0].service)}
            {' · '}
            {!task.active
              ? '结束'
              : {
                  checking: '核验所有入口',
                  deploy: '等待下发回执',
                  blocked: '已暂停',
                  confirm: '等待逐项确认',
                }[tr.phase]}
          </strong>
          {tr.checks?.map(c => (
            <small>
              {name('nodes', c.entry)}
              {' · 运行版本 '}
              {c.generation}
              {' · TCP '}
              {c.passed ? '通过' : c.probe ? '自测中' : '等待检测'} {c.probe}
            </small>
          ))}
          {tr.reason && notice(tr.reason, 'warn')}
          {task.active && canTest && action('test', '重新核验全部入口并授权 TCP 自测', 'primary')}
          {task.active && next && tr.phase === 'confirm' && (
            <>
              {' '}
              <p>
                {'下一条 · '}
                {label(next.service)}
                {' · '}
                {next.port}
                {' → '}
                {next.service.target}
              </p>
              {action('next-line', '仅确认下发这一条', 'primary')}
            </>
          )}
          {!task.active && !!task.counts.failed && notice('请在目录重新选择失败项并预览。')}
        </div>
      ) : (
        ''
      ),
    )
    $('#batch-running', root).hidden = !task.active
    $('#batch-stop', root).hidden = !task.counts.queued
    $('#batch-retry-actions', root).hidden = !retry
    mountRegion(
      $('#batch-results', root),
      rows.length ? (
        rows.slice(page * pageSize, (page + 1) * pageSize).map(r => itemRow(r, retry, selected, readable))
      ) : (
        <p className="batch-line">没有匹配的结果</p>
      ),
    )
    $('#batch-task-page', root).textContent = page + 1 + ' / ' + pages + ' 页 · 共 ' + rows.length + ' 条'
    buttonFor('prev').disabled = page === 0
    buttonFor('next').disabled = page + 1 === pages
    selection()
  }
  function schedule() {
    clearTimeout(timer)
    if (!task.active || !root.isConnected) return
    timer = setTimeout(() => {
      if (!root.isConnected) return
      if (document.hidden || ui.busy) return schedule()
      reload().catch(error => {
        if (!root.isConnected) return
        if (error.status === 401) return window.dispatchEvent(new Event('session-expired'))
        report(error)
        schedule()
      })
    }, 1300)
  }
  async function reload(stop = false) {
    const turn = ++ticket
    const id = stop ? task.id : picker.value
    const suffix = stop ? '/cancel' : id === task.id ? '?since=' + task.version : ''
    const next = await request(taskPath(id) + suffix, stop ? {run: task.run} : undefined)
    if (!root.isConnected || turn !== ticket) return
    if (next.updates) {
      next.items = task.items.slice()
      for (const {offset, items} of next.updates) next.items.splice(offset, items.length, ...items)
      delete next.updates
    }
    const complete = task.active && !next.active && next.id === task.id
    const changed = task.id !== next.id || task.run !== next.run
    if (changed) {
      selected.clear()
      page = 0
      filter.value = ''
      $('#batch-stop', root).open = false
    }
    $('#sheet-error').hidden = true
    if (changed || task.version !== next.version || stop) {
      task = next
      draw()
    }
    schedule()
    if (complete) await ui.refresh()
  }
  root.addEventListener('change', e => {
    const id = e.target.dataset.failed
    if (id) {
      if (e.target.checked) selected.add(id)
      else selected.delete(id)
      selection()
    }
    if (e.target === filter) {
      page = 0
      draw()
    }
    if (e.target === picker)
      guarded(async () => {
        try {
          await reload()
        } catch (error) {
          picker.value = task.id
          throw error
        }
      })
  })
  root.addEventListener('click', e => {
    const key = e.target.closest('[data-task]')?.dataset.task
    if (!key || ui.busy) return
    switch (key) {
      case 'prev':
        page--
        break
      case 'next':
        page++
        break
      case 'clear':
        selected.clear()
        break
      case 'all':
        for (const r of task.items) if (r.state === 'failed') selected.add(r.service.id)
        break
      case 'background':
        close()
        return guarded(() => ui.refresh())
      case 'test':
      case 'next-line':
        return guarded(async () => {
          const service =
            key === 'test' ? task.trial.service : task.items.find(r => r.state === 'queued').service.id
          const id = task.id
          ++ticket
          clearTimeout(timer)
          try {
            const updated = await request(taskPath(id) + '/trial', {
              action: key === 'test' ? 'test' : 'next',
              version: task.version,
              service,
            })
            if (root.isConnected && picker.value === id) {
              task = updated
              draw()
            }
          } finally {
            schedule()
          }
        })
      case 'stop':
        return guarded(() => reload(true))
      case 'refresh':
        return guarded(() => reload())
      case 'retry':
        return guarded(async () => {
          const payload = {run: task.run, items: [...selected]}
          const rerun = () => request(taskPath(task.id) + '/retry', payload)
          reviewTask(await rerun(), {retry: true, rerun})
        })
      default:
        return
    }
    draw()
  })
  draw()
  schedule()
  if (initial) await ui.refresh()
}
