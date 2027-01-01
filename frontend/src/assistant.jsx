import {mountRegion} from './react-root.js'
import {$, button, title, stamp, status, icon, notice, check, details} from './ui.js'
import {canOpen} from './navigation.js'
import {ui, request} from './state.js'
import {open, close, ask, notify, guarded, copyField} from './sheet.js'
import {guideCard, openGuided} from './assistant-steps.js'
import {modelActions, providers, mcpPolicy} from './assistant-models.js'
import {assistantAdminActions} from './assistant-admin.js'
import {planTools, planActions} from './assistant-plans.js'

const examples = [
  '运行概览',
  '线路健康定位',
  '节点调度额度',
  '节点在线情况',
  '今天的入口流量',
  '近 7 天流量',
  '线路与监听',
  '最近变更',
]
const topics = {
  overview: ['运行概览', 'activity'],
  nodes: ['节点状态', 'activity'],
  traffic: ['入口流量', 'traffic'],
  jobs: ['最近变更', 'jobs'],
  routes: ['线路与监听', 'routes'],
  health: ['线路健康定位', 'routes'],
  quota: ['节点调度额度', 'dispatch-quota'],
}

// Keep results only while this page is mounted. A background refresh rebuilds
// the console DOM, so preserve the current page's results across that render.
let turns = []
let configuration
const periods = {today: '今天', week: '近 7 天', month: '本月', recent: '近 30 天'}
const pages = {
  activity: '节点诊断',
  resources: '节点管理',
  routes: '转发线路',
  traffic: '流量统计',
  jobs: '变更作业',
  'dispatch-quota': '节点调度额度',
}
function view() {
  const previous = $('#assistant-form')
  if (!previous) turns = []
  return (
    <>
      {' '}
      {title(
        'AI 运维助手',
        '查询运行状态，或在「线路变更」中拟定计划。',
        button('assistant-settings', '模型与 MCP', 'settings'),
      )}
      <section className="surface block assistant-compose">
        <form id="assistant-form" autoComplete="off">
          <label className="field">
            <span>想了解什么？</span>
            <input
              name="question"
              defaultValue={previous?.elements.question.value ?? ''}
              placeholder="先问今天的入口流量，再问「近 7 天呢？」"
              required
              maxLength="500"
              spellCheck="false"
            />
          </label>
          <div className="assistant-controls">
            <small id="assistant-mode">仅提交匹配的关键词，问题原文留在浏览器。</small>
            <div>
              <button type="submit" className="btn primary">
                {icon('search')}本地查询
              </button>
              <button type="submit" id="assistant-analyze" className="btn" hidden>
                {icon('pulse')}AI 分析
              </button>
            </div>
          </div>
        </form>
        <div className="assistant-examples" aria-label="快捷本地查询">
          {examples.map(q => button('assistant-example', q, '', 'small plain', q))}
        </div>
      </section>
      {planTools()}
      {guideCard()}
      <section className="assistant-history" aria-label="查询结果">
        <div className="between">
          <h2>本页记录</h2>
          {button('assistant-clear', '清空', 'trash', 'plain small')}
        </div>
        <div id="assistant-followup">{followup()}</div>
        <div id="assistant-turns" aria-live="polite" aria-relevant="additions text">
          {results()}
        </div>
      </section>
    </>
  )
}

function followup() {
  if (!turns.length) return ''
  const {topic, period} = turns[0].context
  return (
    <div className="assistant-links">
      <small>
        {'追问 · '}
        {topics[topic][0]} {period ? periods[period] : '（不按日期筛选）'}
      </small>
      {button('assistant-example', '再查并对比', 'refresh', 'small', '再查')}
      {period &&
        Object.entries(periods)
          .filter(([key]) => key !== period)
          .map(([, label]) => button('assistant-example', label, '', 'small plain', label))}
    </div>
  )
}

// Compare snapshots on this page only. A rolling window changes at UTC midnight.
function sameScope(a, b) {
  const x = a.report.entry_traffic,
    y = b.report.entry_traffic
  return (
    a.topic === b.topic &&
    a.context.period === b.context.period &&
    x?.from_utc === y?.from_utc &&
    x?.through_utc === y?.through_utc
  )
}

const fields = {
  nodes: {
    total: '节点',
    online: '在线',
    offline: '离线',
    unenrolled: '待接入',
    online_with_errors: '在线异常',
    online_rate_limited: '动态限速',
    node_errors: '节点错误',
    meter_errors: '计量错误',
    diverged: '配置偏离',
    limit_errors: '限制错误',
  },
  routes: {services: '线路', disabled: '停用', routes: '路径', listeners: '监听'},
  recent_jobs: {total: '作业', succeeded: '成功', failed: '失败', pending: '下发中', rolling_back: '回退中'},
  entry_traffic: {rows: '计量记录'},
  health: {
    active_services: '启用线路',
    affected_services: '关联异常线路',
    without_listeners: '无监听线路',
    listener_nodes: '承载节点',
    at_risk_nodes: '异常节点',
  },
  quota: {
    enabled: '启用额度',
    excluded: '预计退出',
    near_threshold: '接近阈值',
    missing: '无记录',
    gap: '计量异常',
  },
}
function difference(now, prev) {
  const changes = []
  function compare(label, a, b) {
    const delta = BigInt(a) - BigInt(b)
    if (delta) changes.push(label + ' ' + b + ' → ' + a + '（' + (delta > 0n ? '+' : '') + delta + '）')
  }
  for (const [group, names] of Object.entries(fields)) {
    if (!now.report[group]) continue
    for (const [key, label] of Object.entries(names)) {
      compare(label, now.report[group][key], prev.report[group][key])
    }
  }
  const usage = now.report.entry_traffic
  const missing =
    usage && (!now.bytes || !prev.bytes || usage.incomplete || prev.report.entry_traffic.incomplete)
  if (usage && !missing) {
    compare('接收 B', now.bytes.rx, prev.bytes.rx)
    compare('发送 B', now.bytes.tx, prev.bytes.tx)
  }
  return (changes.join('，') || '可比计数无变化') + (missing ? '。有缺失或无记录，未比较字节数。' : '')
}

function comparison(now, prev) {
  if (!prev) return <small>本页首次查询此范围，再查可对比。</small>
  return (
    <div className="assistant-diff">
      <small>
        {'对比 '}
        {stamp(prev.report.at)}
        {' · 配置版本 '}
        {prev.report.revision}
      </small>
      <div>{difference(now, prev)}</div>
    </div>
  )
}

function locate({locations, report}) {
  if (!locations) return ''
  if (ui.state?.revision !== report.revision) return notice('目录版本已变化，请刷新后再查以定位对象。')
  return ['nodes', 'services'].map(key => {
    if (!locations[key]?.length || !canOpen(key === 'nodes' ? 'activity' : 'routes')) return ''
    const names = locations[key]
      .map(i => ui.state.catalog[key][i])
      .filter(Boolean)
      .map(item => item.name || item.id)
    return (
      <small key={key}>
        待核对{key === 'nodes' ? '节点' : '线路'}
        {'（目录前 10 项） · '}
        {names.join('、')}
      </small>
    )
  })
}

// Build from the local projection only. Never serialize the page, raw turn,
// model output, catalog names or the question.
function exportReport(id) {
  const index = Number(id),
    turn = turns[index]
  if (!turn) return
  const {topic, report, context, summary, checks, bytes} = turn
  const prev = turns.slice(index + 1).find(item => sameScope(turn, item))
  const lines = [
    'HopAxis 只读运维报告 · ' + topics[topic][0] + ' ' + (periods[context.period] || ''),
    report.at + ' · 配置版本 ' + report.revision,
    '',
    summary,
  ]
  if (bytes)
    lines.push(report.entry_traffic.rows + ' 条记录 · 接收 ' + bytes.rx + ' B · 发送 ' + bytes.tx + ' B')
  if (prev)
    lines.push(
      '',
      '与 ' + prev.report.at + '（配置版本 ' + prev.report.revision + '）对比',
      difference(turn, prev),
      '差异只表示两次快照的计数变化。',
    )
  else lines.push('', '本页无同范围的更早快照。')
  if (checks.length) lines.push('', '本地核对建议', ...checks.map(c => '• ' + c.text))
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([lines.join('\n') + '\n'], {type: 'text/plain;charset=utf-8'}))
  link.download = 'hopaxis-' + topic + '-' + report.at.slice(0, 10) + '.txt'
  try {
    link.click()
  } finally {
    setTimeout(() => URL.revokeObjectURL(link.href), 1000)
  }
}

function results() {
  if (!turns.length) return <p>可追问「有什么变化？」或切换流量周期。仅保留本页最近 8 次结果。</p>
  return turns.map((turn, index) => {
    const {topic, report, summary, analysis, warning, context, checks, bytes} = turn
    const [label, page] = topics[topic]
    const links = new Set([page, ...checks.map(c => c.page)])
    if (topic === 'overview') for (const id of ['traffic', 'jobs', 'routes']) links.add(id)
    return (
      <article key={index} className="surface block assistant-turn">
        <div className="between">
          <h3>
            {label} {periods[context.period]}
          </h3>
          <small>
            {stamp(report.at)}
            {' · 配置版本 '}
            {report.revision}
          </small>
        </div>
        <p>{summary}</p>
        {locate(turn)}
        {bytes && (
          <small>
            {report.entry_traffic.rows}
            {' 条记录 · 接收 '}
            {bytes.rx}
            {' B · 发送 '}
            {bytes.tx}
            {' B'}
          </small>
        )}
        {comparison(
          turn,
          turns.slice(index + 1).find(prev => sameScope(turn, prev)),
        )}
        {checks.length > 0 && (
          <ul className="assistant-checks">
            {checks.map((c, indexInList) => (
              <li key={indexInList}>{c.text}</li>
            ))}
          </ul>
        )}
        {analysis && (
          <div className="assistant-analysis">
            <strong>AI 建议 · 请核对实际状态</strong>
            <p>{analysis}</p>
          </div>
        )}
        {warning && notice(warning, 'warn')}
        <div className="assistant-links">
          {status('本地数据', 'ok')}
          {button('assistant-export', '导出只读报告', 'down', 'plain small', index)}
          {[...links]
            .filter(id => Object.hasOwn(pages, id) && canOpen(id))
            .map(id =>
              button('assistant-jump', pages[id], 'next', 'plain small', id + '/' + (context.period || '')),
            )}
        </div>
      </article>
    )
  })
}

function redraw() {
  mountRegion($('#assistant-followup'), followup())
  mountRegion($('#assistant-turns'), results())
}

async function query(input, analyze = false) {
  const form = $('#assistant-form')
  const box = $('#assistant-turns')
  const config = await configuration
  if (!form.isConnected || !input.trim()) return
  const text = input.toLowerCase()
  const question =
    config.keywords
      .filter(group => group.some(term => text.includes(term)))
      .map(group => group[0])
      .join(' ') || '概览'
  if (
    analyze &&
    (question.includes('健康') ||
      question.includes('额度') ||
      (['health', 'quota'].includes(turns[0]?.topic) && !/流量|节点|线路|作业|概览/.test(question)))
  ) {
    throw new Error('健康定位和额度分析仅支持本地查询。')
  }
  const payload = {question, context: turns[0]?.context, analyze}
  async function submit() {
    if (!form.isConnected) return
    box.setAttribute('aria-busy', 'true')
    try {
      const answer = await request('/assistant/chat', payload)
      if (!box.isConnected) return
      turns = [answer, ...turns].slice(0, 8)
      redraw()
      form.elements.question.value = ''
    } finally {
      box.removeAttribute('aria-busy')
    }
  }
  if (!analyze) return submit()
  if (!config.enabled || !config.binding) return
  payload.binding = config.binding
  ask(
    '确认本次模型分析',
    <>
      {' '}
      {details([
        ['目标主机', config.host],
        ['匹配关键词', question],
      ])}
      <p>只发送本次查询的统计摘要、时间和版本号。问题原文、历史和诊断建议不会发送。</p>
    </>,
    '仅本次发送',
    () => {
      close()
      return submit()
    },
    false,
  )
}

async function mount() {
  const form = $('#assistant-form')
  if (!form) return
  configuration = request('/assistant/config')
  form.onsubmit = event => {
    event.preventDefault()
    guarded(() => query(form.elements.question.value, event.submitter?.id === 'assistant-analyze'))
  }
  const config = await configuration
  if (!form.isConnected) return
  $('#assistant-analyze').hidden = !config.enabled
  $('#assistant-mode').textContent = config.enabled
    ? '默认本地查询 · AI 分析逐次确认后向 ' + config.host + ' 发送统计摘要'
    : '本地查询 · 模型未启用 · 问题原文留在浏览器'
}

export async function openModelSettings() {
  const config = await request('/assistant/config')
  const tools = Object.entries(config.mcp_catalog || {})
  open({
    title: '模型与 MCP',
    apply: '保存设置',
    body: (
      <>
        {' '}
        {providers(config)}
        {mcpPolicy(config)}
        {globalThis.location && copyField('assistant-mcp-url', '服务地址', location.origin + '/api/v2/mcp')}
        {tools.length > 0 && (
          <>
            {' '}
            <h3>MCP 可用工具</h3>
            <p>
              只开放勾选的工具，取消全部将禁止查询。概览需要同时勾选节点、线路、作业和流量。健康定位与额度只返回计数。
            </p>
            {tools.map(([name, description]) =>
              check(name, name, config.mcp_tools.includes(name), description),
            )}
          </>
        )}
      </>
    ),
    confirm:
      config.host || tools.length
        ? async data => {
            const update = {}
            if (config.host && config.enabled !== data.has('enabled'))
              Object.assign(update, {enabled: data.has('enabled'), binding: config.binding})
            if (tools.some(([name]) => data.has(name) !== config.mcp_tools.includes(name))) {
              update.mcp_tools = tools.map(([name]) => name).filter(name => data.has(name))
            }
            if (!Object.keys(update).length) return close()
            ask(
              '核对授权变更',
              <>
                {' '}
                {update.enabled != null &&
                  details([
                    ['目标主机', config.host],
                    ['模型分析', update.enabled ? '启用' : '关闭'],
                  ])}
                {update.mcp_tools && details([['允许的工具', update.mcp_tools.join('、') || '全部关闭']])}
              </>,
              '确认保存',
              async () => {
                await request('/assistant/config', update)
                close()
                notify('助手设置已保存')
                await mount()
              },
              false,
            )
          }
        : undefined,
  })
}

export default {
  id: 'assistant',
  label: 'AI 运维助手',
  group: '通知与集成',
  icon: 'assistant',
  view,
  mount,
  actions: {
    ...planActions,
    ...assistantAdminActions(mount, openModelSettings),
    ...modelActions(mount, openModelSettings),
    'guide-open': () => openGuided(),
    'assistant-settings': openModelSettings,
    'assistant-export': exportReport,
    'assistant-example': question => query(question),
    'assistant-jump': target => {
      const [id, period] = target.split('/')
      if (!Object.hasOwn(pages, id) || !canOpen(id)) return
      if (id === 'traffic' && Object.hasOwn(periods, period)) {
        Object.assign(ui, {traffic: 'entry', period, nodeFilter: '', serviceFilter: ''})
      }
      ui.navigate(id)
    },
    'assistant-clear': () => {
      turns = []
      redraw()
      $('#assistant-form').reset()
      $('#assistant-form').elements.question.value = ''
    },
  },
}
