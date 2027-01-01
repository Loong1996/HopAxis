import {mountRegion} from './react-root.js'
import {$, input, select, check, button, stamp, notice, empty, status, tabs} from './ui.js'
import {catalog, request, ui} from './state.js'
import {open, close, notify, ask, report} from './sheet.js'

const metrics = {
  cpu: 'CPU 使用率',
  memory: '内存使用率',
  disk: '磁盘使用率',
  rx: '下行带宽',
  tx: '上行带宽',
  bandwidth: '双向合计带宽',
  offline: '管理连接离线',
}
const scopes = {all: '全部节点', include: '仅选中节点', exclude: '排除选中节点'}
const reasons = {
  recovered: '已解除',
  disabled: '规则停用',
  changed: '规则变更',
  deleted: '规则删除',
  removed: '节点移除或注销',
}
const units = metric => (['rx', 'tx', 'bandwidth'].includes(metric) ? ' Mbit/s' : '%')
const condition = r =>
  metrics[r.metric] + (r.metric === 'offline' ? '' : ' ≥ ' + r.threshold + units(r.metric))
const windowText = (seconds, action) => (seconds ? seconds + ' 秒后' + action : '立即' + action)
const perPage = 12
let config,
  rulePage = 1,
  historyPage = 1,
  ruleFilter = '',
  stateFilter = ''
export function resetHistory(id = '') {
  historyPage = 1
  ruleFilter = id
  stateFilter = ''
}
function pager(action, page, total) {
  const pages = Math.ceil(total / perPage)
  if (pages < 2) return
  return (
    <div className="between">
      <small>
        {'第 '}
        {page}
        {' / '}
        {pages}
        {' 页 · 共 '}
        {total}
        {' 条'}
      </small>
      <div className="inline">
        {page > 1 && button(action, '上一页', 'back', 'small', page - 1)}
        {page < pages && button(action, '下一页', 'next', 'small', page + 1)}
      </div>
    </div>
  )
}
function silenced(r) {
  return r.silenced_until && Date.parse(r.silenced_until) > Date.parse(config.now)
}
function ruleRow(r, names) {
  const counts = config.counts[r.id] || {}
  const muted = silenced(r)
  const scope = (r.nodes || []).map(id => names.get(id) || id + '（已移除）')
  return (
    <article className="record">
      <div className="between">
        <div className="inline">
          <strong>{r.name}</strong>
          {!r.enabled ? status('已停用', 'muted') : muted ? status('沉默中', 'warn') : status('已启用', 'ok')}
          {counts.pending > 0 && status(counts.pending + ' 个观察中', 'warn')}
          {counts.open > 0 && status(counts.open + ' 个告警中', 'bad')}
          {counts.recovering > 0 && status(counts.recovering + ' 个恢复中', 'warn')}
        </div>
        {button('nr-history', '查看历史', 'history', 'plain small', r.id)}
      </div>
      <p>
        {condition(r)}
        {' · '}
        {windowText(r.duration_seconds, '触发')}
        {' · 恢复'}
        {windowText(r.recovery_seconds, '解除')}
        {' · '}
        {r.notify_recovery ? '解除时推送' : '解除时不推送'}
      </p>
      <small>
        {scopes[r.scope]}
        {scope.length
          ? ' · ' + scope.slice(0, 4).join('、') + (scope.length > 4 ? ' 等 ' + scope.length + ' 个' : '')
          : ''}
      </small>
      {muted && (
        <small className="warn">
          {'沉默至 '}
          {stamp(r.silenced_until)}
        </small>
      )}
      <div className="inline">
        {button('nr-edit', '编辑', 'edit', 'small', r.id)}
        {r.enabled &&
          button(muted ? 'nr-resume' : 'nr-silence', muted ? '解除沉默' : '沉默', 'bell', 'small', r.id)}
        {button('nr-toggle', r.enabled ? '停用' : '启用', r.enabled ? 'pause' : 'play', 'small', r.id)}
        {button('nr-delete', '删除', 'trash', 'small plain red', r.id)}
      </div>
    </article>
  )
}
function rulesPanel() {
  const {rules, counts, channels, checked_at} = config
  const names = new Map(catalog().nodes.map(n => [n.id, n.name || n.id]))
  const active = rules.filter(r => r.enabled)
  const open = Object.values(counts).reduce((n, c) => n + (c.open || 0) + (c.recovering || 0), 0)
  rulePage = Math.min(rulePage, Math.max(1, Math.ceil(rules.length / perPage)))
  const data = [
    ['已启用规则', active.length + ' / ' + rules.length],
    ['未解除告警', open],
    ['沉默中', active.filter(silenced).length],
    ['通知渠道', channels],
  ]
  return (
    <>
      {' '}
      <div className="between">
        <h2>服务告警规则</h2>
        {button('nr-new', '新增规则', 'add', 'primary')}
      </div>
      <div className="sb-summary">
        {data.map(([label, value], index) => (
          <div key={index}>
            <small>{label}</small>
            <strong>{value}</strong>
          </div>
        ))}
      </div>
      <small>
        {'约每 30 秒检查一次 · 最近检查 '}
        {stamp(checked_at)}
      </small>
      {!channels && notice('尚未启用通知渠道。规则仍会记录告警历史。')}
      {rules.length ? (
        <div>{rules.slice((rulePage - 1) * perPage, rulePage * perPage).map(r => ruleRow(r, names))}</div>
      ) : (
        empty('gauge', '暂无告警规则', '按节点设置资源使用率、带宽或管理连接离线的触发与恢复时间。')
      )}
      {pager('nr-page', rulePage, rules.length)}
      {notice('启用的规则接管范围内节点的同一指标。范围外仍按默认设置预警，不同条件的规则分别判断。')}
    </>
  )
}
function historyPanel({items, total, page, open}) {
  historyPage = page
  return (
    <>
      {' '}
      <div className="between">
        <h2>告警历史</h2>
        {tabs('nr-filter', {'': '全部', open: '未解除', closed: '已结束'}, stateFilter, '告警状态')}
      </div>
      <div className="between">
        <small>
          {'共 '}
          {total}
          {' 条 · 保留全部未解除告警和最近 1,000 条已结束记录'}
        </small>
        {status(open + ' 条未解除', open ? 'warn' : 'ok')}
      </div>
      {ruleFilter && (
        <div className="inline">
          <strong>{config?.rules.find(r => r.id === ruleFilter)?.name || ruleFilter}</strong>
          {button('notice-panel', '查看全部规则的历史', 'close', 'small plain', 'history')}
        </div>
      )}
      {items.length ? (
        <div>
          {items.map((ev, index) => (
            <article key={ev.id ?? index} className="record">
              <div className="between">
                <div className="inline">
                  <strong>{ev.name}</strong>
                  {ev.reason
                    ? status(reasons[ev.reason], ev.reason === 'recovered' ? 'ok' : 'muted')
                    : status('未解除', 'bad')}
                  {ev.silenced && status('触发时沉默', 'muted')}
                </div>
                <small>{stamp(ev.fired_at)}</small>
              </div>
              <p>
                {ev.node}
                {' · '}
                {condition(ev)}
                {ev.metric !== 'offline'
                  ? ' · 触发值 ' + Number(ev.value.toPrecision(6)) + units(ev.metric)
                  : ''}
              </p>
              <div className="between">
                <small>
                  {'开始观察 '}
                  {stamp(ev.since)}
                  {ev.ended_at ? ' · 结束 ' + stamp(ev.ended_at) : ''}
                </small>
                {ev.ended_at && button('nr-delete-event', '删除记录', 'trash', 'small plain red', ev.id)}
              </div>
            </article>
          ))}
        </div>
      ) : (
        empty('history', '暂无符合条件的记录', '启用规则并达到触发条件后，告警将显示在这里。')
      )}
      {pager('nr-history-page', page, total)}
    </>
  )
}

export async function mountRules(box, panel) {
  if (panel === 'rules') {
    const result = await request('/notifications/rules')
    if (!box.isConnected) return
    config = result
    mountRegion(box, rulesPanel())
  } else {
    const params = new URLSearchParams({
      page: historyPage,
      size: perPage,
      status: stateFilter,
      rule_id: ruleFilter,
    })
    const data = await request('/notifications/history?' + params)
    if (box.isConnected) mountRegion(box, historyPanel(data))
  }
}
async function change(action, id, extra = {}) {
  await request('/notifications/rules', {action, id, version: config.version, ...extra})
  if (action === 'create') rulePage = Math.ceil((config.rules.length + 1) / perPage)
  close()
  notify('告警规则已更新')
  ui.redraw()
}
function editor(r) {
  const nodes = catalog().nodes
  const prior = r?.nodes || []
  const existing = new Set(nodes.map(n => n.id))
  const missing = prior.filter(id => !existing.has(id))
  const english = () => document.documentElement.lang === 'en'
  open({
    title: r ? '编辑告警规则' : '新增告警规则',
    apply: '保存规则',
    body: (
      <>
        {' '}
        {input(
          '规则名称',
          'name',
          r?.name,
          {required: true, maxLength: '40'},
          '名称与节点 ID 将随告警发送，请勿填写地址、凭据等敏感信息。',
        )}
        <div className="fields">
          {select('告警指标', 'metric', Object.entries(metrics), r?.metric || 'cpu')}
          {input(
            '触发阈值',
            'threshold',
            r?.metric === 'offline' ? 90 : (r?.threshold ?? 90),
            {type: 'number', min: '0', step: 'any', required: true, 'aria-describedby': 'nr-range'},
            <span id="nr-range"></span>,
          )}
        </div>
        <div className="fields">
          {input('持续时间（秒）', 'duration', r?.duration_seconds ?? 60, {
            type: 'number',
            min: '0',
            max: '86400',
            required: true,
          })}
          {input('恢复窗口（秒）', 'recovery', r?.recovery_seconds ?? 60, {
            type: 'number',
            min: '0',
            max: '86400',
            required: true,
          })}
        </div>
        <small>连续达到或超过阈值后触发，连续恢复正常后解除。填 0 在首次检查时生效。</small>
        {select('节点范围', 'scope', Object.entries(scopes), r?.scope || 'all')}
        <div id="nr-nodes">
          {nodes.length ? (
            <div className="checks">
              {nodes.map((n, index) => (
                <label key={n.id ?? index} className="check">
                  <input
                    type="checkbox"
                    name="nodes"
                    defaultValue={n.id ?? ''}
                    defaultChecked={!!prior.includes(n.id)}
                  />
                  <span>
                    {n.name || n.id}
                    {n.name && n.name !== n.id && <small>{n.id}</small>}
                  </span>
                </label>
              ))}
            </div>
          ) : (
            notice('尚无可选节点，请先添加节点或选择全部。', 'warn')
          )}
          {missing.length > 0 && notice('保存时将移除已不存在的节点 ' + missing.join('、'), 'warn')}
        </div>
        {check(
          '启用规则',
          'enabled',
          r?.enabled ?? true,
          '接管匹配节点的同一默认预警，并使用全部已启用的通知渠道。',
        )}
        {check('告警解除时推送', 'notify_recovery', r?.notify_recovery ?? true)}
        {r && notice('修改判定条件、范围或停用规则会结束当前事件，保留历史，不发送解除消息。')}
      </>
    ),
    confirm: async data => {
      const metric = data.get('metric'),
        scope = data.get('scope')
      const rule = {
        name: data.get('name').trim(),
        enabled: data.has('enabled'),
        metric,
        scope,
        nodes: scope === 'all' ? [] : data.getAll('nodes'),
        threshold: metric === 'offline' ? 0 : +data.get('threshold'),
        duration_seconds: +data.get('duration'),
        recovery_seconds: +data.get('recovery'),
        notify_recovery: data.has('notify_recovery'),
      }
      if (scope !== 'all' && !rule.nodes.length)
        throw new Error(english() ? 'Select at least one node.' : '请至少选择一个节点。')
      if (metric !== 'offline' && !(rule.threshold > 0 && rule.threshold <= +threshold.max))
        throw new Error(thresholdError())
      await change(r ? 'update' : 'create', r?.id, {rule})
    },
  })
  const metric = $('#sheet [name=metric]'),
    threshold = $('#sheet [name=threshold]'),
    scope = $('#sheet [name=scope]')
  const range = $('#nr-range')
  function thresholdError() {
    const name = metric.selectedOptions[0].textContent
    return (
      name +
      ' · ' +
      (english() ? 'Threshold must be above 0 and at most ' : '触发阈值应大于 0 且不超过 ') +
      threshold.max +
      units(metric.value)
    )
  }
  // Keep the field, its constraints and the visible feedback in sync when
  // changing units, including a switch to offline where no value is sent.
  for (const field of [threshold, $('#sheet [name=duration]'), $('#sheet [name=recovery]')]) {
    field.oninput = () => {
      field.setCustomValidity(
        field === threshold && !field.disabled && field.valueAsNumber === 0 ? thresholdError() : '',
      )
      field.removeAttribute('aria-invalid')
      $('#sheet-error').hidden = true
    }
    field.oninvalid = () => {
      const message =
        field === threshold
          ? thresholdError()
          : field.previousElementSibling.textContent +
            (english() ? ' · Enter a whole number from 0 to 86400.' : ' · 请输入 0–86400 的整数。')
      field.setAttribute('aria-invalid', 'true')
      report(new Error(message))
    }
  }
  function updateMetric() {
    threshold.disabled = metric.value === 'offline'
    threshold.closest('label').hidden = threshold.disabled
    threshold.previousElementSibling.textContent = '触发阈值（' + units(metric.value).trim() + '）'
    threshold.max = units(metric.value) === '%' ? '100' : '10000000'
    range.textContent = '0 < x ≤ ' + threshold.max + units(metric.value)
    threshold.oninput()
  }
  metric.onchange = updateMetric
  updateMetric()
  scope.onchange = () => {
    $('#nr-nodes').hidden = scope.value === 'all'
  }
  scope.onchange()
}
function silence(r) {
  open({
    title: '沉默告警',
    apply: '确认沉默',
    body: (
      <>
        {' '}
        <strong>{r.name}</strong>
        {input('沉默时长（分钟）', 'minutes', 60, {type: 'number', min: '1', max: '43200', required: true})}
        {notice('沉默期间继续记录历史，取消本规则的待推送消息。到期后仅推送仍未解除且尚未通知的告警。')}
      </>
    ),
    confirm: data => change('silence', r.id, {minutes: +data.get('minutes')}),
  })
}
function confirmRule(id, action, text, hint) {
  const r = config.rules.find(x => x.id === id)
  ask(
    text,
    <>
      {' '}
      <strong>{r.name}</strong>
      {notice(hint)}
    </>,
    text,
    () => change(action, id),
    ['disable', 'delete'].includes(action),
  )
}
export function ruleActions(switchPanel) {
  const get = id => config.rules.find(r => r.id === id)
  return {
    'nr-new': () => editor(),
    'nr-page': id => {
      rulePage = +id
      ui.redraw()
    },
    'nr-edit': id => editor(get(id)),
    'nr-toggle': id =>
      get(id).enabled
        ? confirmRule(id, 'disable', '停用规则', '结束当前告警，保留历史。相应的默认预警会恢复。')
        : confirmRule(id, 'enable', '启用规则', '开始观察并向已启用的渠道推送告警。'),
    'nr-silence': id => silence(get(id)),
    'nr-resume': id => confirmRule(id, 'resume', '解除沉默', '下一次检查时会推送仍未解除且尚未通知的告警。'),
    'nr-delete': id =>
      confirmRule(
        id,
        'delete',
        '删除规则',
        '本操作无法撤销。结束当前告警，保留告警历史和投递记录，恢复相应的默认预警。',
      ),
    'nr-history': id => switchPanel('history', id),
    'nr-filter': id => {
      historyPage = 1
      stateFilter = id
      ui.redraw()
    },
    'nr-history-page': id => {
      historyPage = +id
      ui.redraw()
    },
    'nr-delete-event': id =>
      ask(
        '删除告警记录',
        notice('只删除这一条已结束的告警历史，保留规则和投递记录。本操作无法撤销。'),
        '删除记录',
        async () => {
          await request('/notifications/history/delete', {id: +id})
          close()
          notify('告警记录已删除')
          ui.redraw()
        },
      ),
  }
}
