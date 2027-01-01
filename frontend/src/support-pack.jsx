import {mountRegion} from './react-root.js'
import {$, $$, button, notice, status, title, stamp, size, select, input} from './ui.js'
import {catalog, request, name, node} from './state.js'
import {ask, notify, close, guarded} from './sheet.js'
const api = '/support-packs'
const states = {
  ready: '可收集',
  waiting: '等待响应',
  requested: '已请求',
  failed: '回执无效',
  done: '已收集',
  revoked: '节点身份已变化',
  offline: '离线',
  diverged: '版本分歧',
  unsupported: '未授权或需升级',
  unregistered: '未接入',
  timeout: '超时',
  unresponsive: '未响应',
}
let poll,
  turn = 0
const areas = {
  runtime: '进程采样',
  panel: '面板接口',
  agent: '节点通信',
  refresh: '状态刷新',
  auth: '登录与退出',
  monitor: '监控与诊断',
  config: '配置变更',
  calendar: '质量日历存储',
  health: '服务检测调度',
  publication: '状态看板采样',
}
const levels = {info: '信息', warn: '警告', error: '错误'}
async function logs(download = false) {
  const el = $('#panel-events')
  if (!el) return
  const value = k => $('[name=log_' + k + ']').value
  const time = k => (value(k) ? Math.floor(new Date(value(k)).getTime() / 1000) : 0)
  const turn = (el.serial = (el.serial || 0) + 1)
  const result = await request('/panel-logs', {
    action: download ? 'download' : 'list',
    level: value('level'),
    area: value('area'),
    status: +value('status'),
    since: time('since'),
    until: time('until') ? time('until') + 59 : 0,
  })
  if (!el.isConnected || el.serial !== turn) return
  if (download) {
    const url = URL.createObjectURL(
      new Blob([JSON.stringify(result.rows, null, 2)], {type: 'application/json'}),
    )
    const a = document.createElement('a')
    a.href = url
    a.download = 'HopAxis-panel.json'
    document.body.append(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 30000)
    return
  }
  el.through = result.through
  const list = result.rows.map((x, index) => (
    <div key={index} className="record between">
      <small>
        #{x.seq}
        {' · '}
        {stamp(x.at * 1000)}
      </small>
      {status(levels[x.level], x.level === 'warn' ? 'warn' : x.level === 'error' ? 'bad' : 'muted')}
      <strong>{areas[x.area]}</strong>
      <span>
        {x.area === 'runtime'
          ? size(x.heap) + ' · ' + x.routines + ' goroutines'
          : x.status
            ? 'HTTP ' + x.status + ' · ' + (x.ms || 0) + ' ms'
            : '后台任务未完成'}
      </span>
    </div>
  ))
  mountRegion(
    el,
    <>
      {' '}
      <p>
        {'匹配 '}
        {list.length}
        {' 条 · 最新序号 '}
        {result.through}
      </p>
      {list.slice(0, 50)}
      {list.length > 50 && (
        <details>
          <summary>
            {'显示其余 '}
            {list.length - 50}
            {' 条'}
          </summary>
          {list.slice(50)}
        </details>
      )}
    </>,
  )
}
function clearLogs() {
  const through = $('#panel-events').through
  if (!through) throw new Error('请先查询运行日志')
  ask(
    '清理运行日志',
    notice(
      '将清理序号 ' +
        through +
        ' 及之前的全部运行日志，包含筛选范围外的记录。审计记录、已生成的诊断包和后续日志均保留。',
      'warn',
    ),
    '确认清理',
    async () => {
      await request('/panel-logs', {action: 'clear', confirm: true, through})
      close()
      await logs()
    },
  )
}
const root = () => $('#support-area')
function view() {
  return (
    <>
      {' '}
      {title(
        '诊断包',
        '收集当前控制器和选定节点的运行摘要，仅供当前管理员会话下载。',
        button('support-refresh', '刷新', 'refresh'),
      )}
      <details className="surface block" id="panel-journal">
        <summary data-i18n="">面板运行日志</summary>
        <p data-i18n="">
          仅保留当前进程最近 2048
          条分类记录。隐藏请求内容和身份信息，忽略常规成功心跳与状态刷新。仅管理员可读。
        </p>
        <div className="fields">
          {select('级别', 'log_level', [['', '全部'], ...Object.entries(levels)])}
          {select('来源', 'log_area', [['', '全部'], ...Object.entries(areas)])}
          {input('HTTP 状态码', 'log_status', '', {type: 'number', min: '100', max: '599'})}
          {input('开始时间', 'log_since', '', {type: 'datetime-local'})}
          {input('结束时间', 'log_until', '', {type: 'datetime-local'})}
        </div>
        <div className="actions">
          {button('logs-filter', '查询', 'search', 'small')}
          {button('logs-save', '下载筛选结果', 'down', 'small')}
          {button('logs-clear', '清理运行日志', 'trash', 'small red')}
        </div>
        <div id="panel-events" aria-live="polite"></div>
      </details>
      <section className="surface block" id="support-area" aria-live="polite"></section>
      <details className="surface block">
        <summary>收集范围和保留时间</summary>
        <p>
          包含系统、架构、版本、进程资源、白名单能力、作业计数、探测统计和分类事件。仅列节点序号，排除原始日志、配置、密钥、网络地址和业务标识。
        </p>
        <p>
          <span data-i18n="">新版节点默认允许按需收集脱敏诊断包。</span>
          <span data-i18n="">
            最多 32 台，等待回执 90 秒，单包上限 1 MiB。诊断数据只在内存保留 30 分钟，重启或清除即失效。
          </span>
        </p>
      </details>
    </>
  )
}
function rows(v) {
  return v.rows.map((x, index) => (
    <div key={index} className="record between">
      <div>
        <strong translate="no">{name('nodes', x.node)}</strong>
        {' · '}
        <code>{x.label}</code>
      </div>
      {status(
        states[x.state] || '未知',
        x.state === 'done' ? 'ok' : ['ready', 'requested', 'waiting'].includes(x.state) ? 'muted' : 'warn',
      )}
    </div>
  ))
}
function paint(box, v) {
  clearTimeout(poll)
  if (!box.isConnected) return
  box.batch = v
  if (!v.id) {
    mountRegion(
      box,
      <>
        {' '}
        <div className="between">
          <h2>选择节点</h2>
          {button('support-preview', '预览收集范围', 'eye', 'primary small')}
        </div>
        <p>离线或不支持的节点会列入缺失清单，不会阻止其他节点生成诊断包。</p>
        <div className="sb-choices">
          {catalog().nodes.map((n, index) => (
            <label key={n.id ?? index} className="record between">
              <span className="inline">
                <input type="checkbox" name="support-node" defaultValue={n.id ?? ''} />
                <span translate="no">{n.name || n.id}</span>
              </span>
              {status(
                !node(n.id).online
                  ? '离线'
                  : node(n.id).drivers?.includes('support-pack-v1')
                    ? '可收集'
                    : '未授权或需升级',
                'muted',
              )}
            </label>
          ))}
        </div>
      </>,
    )
    return
  }
  const waiting = v.rows.some(x => ['requested', 'waiting'].includes(x.state))
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h2>{v.started ? '收集进度' : '收集前预览'}</h2>
        <div className="inline">
          {v.started
            ? button('support-zip', waiting ? '下载当前部分结果' : '下载诊断包', 'down', 'small primary')
            : button('support-start', '确认收集', 'play', 'small primary')}
          {button('support-clear', '清除', 'trash', 'small')}
        </div>
      </div>
      {notice(
        '压缩包内含运行环境、资源、作业、回执、过滤后的事件、最近一天最多 100 条面板运行日志和探测统计。不会自动发送给任何人。',
      )}
      <small>
        {size(v.limit)}
        {' · 到期时间 '}
        {stamp(v.expires * 1000)}
      </small>
      {rows(v)}
    </>,
  )
  if (waiting)
    poll = setTimeout(() => {
      if (box.isConnected) guarded(mount)
    }, 2200)
}
async function mount() {
  const journal = $('#panel-journal')
  if (journal)
    journal.ontoggle = () => {
      if (journal.open) guarded(() => logs())
    }
  const el = root(),
    tag = ++turn
  if (!el) return
  const v = await request(api)
  if (el.isConnected && tag === turn) paint(el, v)
}
async function act(action, params = {}) {
  const el = root()
  const tag = ++turn
  const response = await request(api, {action, id: el.batch.id, ...params})
  if (!el.isConnected || tag !== turn) return
  if (action !== 'download') {
    paint(el, response)
    return
  }
  const content = Uint8Array.from(atob(response.zip), x => x.charCodeAt(0))
  if (content.length !== response.bytes || response.bytes > 1048576) throw new Error('诊断包长度不一致')
  const url = URL.createObjectURL(new Blob([content], {type: 'application/zip'}))
  const a = document.createElement('a')
  a.href = url
  a.download = 'HopAxis-support.zip'
  document.body.append(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 30000)
  notify('已生成诊断包，请在分享前核对内容')
}
export default {
  id: 'support-pack',
  group: '运行监控',
  label: '诊断包',
  icon: 'backup',
  view,
  mount,
  actions: {
    'logs-filter': () => logs(),
    'logs-save': () => logs(true),
    'logs-clear': clearLogs,
    'support-refresh': mount,
    'support-preview': () =>
      act('preview', {nodes: $$('[name=support-node]:checked', root()).map(e => e.value)}),
    'support-start': () =>
      ask(
        '确认收集',
        notice('仅请求已获本机授权的节点。摘要在本次管理员会话保留 30 分钟。'),
        '开始收集',
        async () => {
          await act('collect', {confirm: true})
          close()
          notify('已发出收集请求')
        },
        false,
      ),
    'support-zip': () => act('download'),
    'support-clear': () => act('discard'),
  },
}
