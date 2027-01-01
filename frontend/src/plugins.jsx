import {AuditPlugin} from './security-records.js'
import {mountRegion} from './react-root.js'
import {hubHeader} from './app-hub.js'
import {sourceActions, sourceButtons, uploadBody} from './market-sources.js'
import {
  pluginOperations,
  permissionButtons,
  permissionSummary,
  permissionLifecycle,
} from './plugin-operations.js'
import {$, button, status, notice, details, input, select, empty, stamp, tabs, symbol, check} from './ui.js'
import {catalog, name, node, request} from './state.js'
import {open, ask, close, notify} from './sheet.js'

import {quickBBR, currentBBR, waitBBR} from './bbr-quick.js'
import {bbrForm, bindBBRForm, bbrTarget, bbrParams as params, bbrJob, bbrReview} from './plugin-bbr.js'
import {widgetNames, showWidgets} from './plugin-widgets.js'
import {
  refreshSidebar,
  runtimeActions,
  runtimeButtons,
  runtimeDetails,
  extensionBar,
} from './plugin-runtime.js'
const labels = {
  'node.info': '读取平台信息',
  'bbr.inspect': '检查网络参数',
  'bbr.plan': '核对并保存方案',
  'bbr.apply': '应用到节点',
  'bbr.restore': '恢复原参数',
}
const changesNetwork = action => action === 'bbr.apply' || action === 'bbr.restore'
const operations = {
  install: '安装',
  upgrade: '升级',
  enable: '启用',
  disable: '停用',
  uninstall: '卸载',
  remove: '移除来源',
  clear: '清除方案',
  purge: '清理数据',
}
const states = {
  pending: ['等待节点', 'warn'],
  succeeded: ['已确认', 'ok'],
  failed: ['任务失败', 'bad'],
  cancelled: ['已取消', 'muted'],
  expired: ['已过期', 'muted'],
  revoked: ['身份已撤销', 'muted'],
}
const sections = {store: '商店', plans: '参数方案', jobs: '任务回执', events: '事件'}
let section = 'store'
let data
let turn = 0
let filters = {query: '', source: '', state: ''}
const updateAvailable = p => p.installed && p.sha256 !== p.installed.sha256
const signedMark = p => {
  const marks = data.remote.packages
  const m = Object.hasOwn(marks, p.id) && marks[p.id]
  return m && m.source === p.source && m.sha256 === p.sha256 ? m : null
}

function view() {
  return (
    <>
      {' '}
      {hubHeader(
        '仅接受声明式清单。启用插件不会自动修改节点或宿主机。',
        <div className="page-actions inline">{button('plugin-import', '导入清单', 'add', 'primary')}</div>,
      )}
      <section id="plugin-center" className="surface block">
        <p>正在读取插件…</p>
      </section>
    </>
  )
}

function sourceLabel(p) {
  if (p.source === 'hopaxis') return 'HopAxis 内置'
  const mark = signedMark(p)
  const current = selectedRemote(p.source)
  if (mark?.fingerprint && current && current.fingerprint !== mark.fingerprint)
    return '旧公钥验签 · ' + p.source
  if (mark) return '已验签 · ' + p.source
  return (Object.hasOwn(data.remote.packages, p.id) ? '安装快照 · ' : '离线来源 · ') + p.source
}

const digest = value => <code className="plugin-digest">{value}</code>
const selectedRemote = id => data.remote.sources.find(r => r.source === id)
const catalogSummary = result =>
  '目录修订号 ' +
  result.revision +
  ' · 新增或更新 ' +
  result.changed +
  ' 项，未变 ' +
  result.unchanged +
  ' 项'

function remoteBar() {
  const {error, sources} = data.remote
  if (error) return notice(error, 'warn')
  if (!sources.length) return <small>暂无签名目录，可在「管理可信来源」选择本机已核准的仓库。</small>
  const visible = sources.filter(r => !filters.source || filters.source === r.source)
  if (!visible.length) return ''
  const rows = visible.map((r, index) => (
    <div key={index} className="record between plugin-remote-row">
      <div>
        <strong>
          {'签名目录 · '}
          {r.source}
        </strong>
        {'　'}
        {r.host || '仅离线验签'}
        <p>
          <small>
            {r.last ? '修订号 ' + r.last.revision + ' · 上次验签 ' + stamp(r.last.checked) : '尚未获取目录'}
            {r.host ? ' · 仅手动获取' : ''}
          </small>
        </p>
        {r.last?.fingerprint &&
          r.last.fingerprint !== r.fingerprint &&
          notice('公钥已更换。旧清单尚未使用新公钥验签。', 'warn')}
      </div>
      <div className="inline">
        {button('plugin-signed', '导入签名包', 'key', 'small', r.source)}
        {r.host && button('plugin-remote', '刷新远程目录', 'refresh', 'small', r.source)}
      </div>
    </div>
  ))
  return visible.length <= 2 ? (
    rows
  ) : (
    <details className="plugin-sources">
      <summary>受信签名源（{visible.length}） · 刷新目录或导入签名包</summary>
      {rows}
    </details>
  )
}

function publisher(r) {
  return details([
    ['来源', r.source],
    ['HTTPS 主机', r.host || '仅离线验签'],
    ['Ed25519 公钥指纹（SHA-256）', digest(r.fingerprint)],
    ['上次修订号', r.last?.revision ?? '尚未验签'],
  ])
}

async function acceptCatalog(path, payload) {
  const result = await request('/plugins/remote/' + path, payload)
  close()
  notify(catalogSummary(result))
  section = 'store'
  filters = {query: '', source: payload.source, state: ''}
  await mount()
}

function refreshRemote(id) {
  const r = selectedRemote(id)
  if (!r?.host) return
  ask(
    '刷新远程目录',
    <>
      {' '}
      {publisher(r)}
      {notice('控制器将请求本机指定的目录。通过验签后只更新商店清单，安装和升级仍需另行确认。')}
    </>,
    '获取并验签',
    () => acceptCatalog('refresh', {source: r.source}),
    false,
  )
}

function importSigned(id) {
  const r = selectedRemote(id)
  if (!r) return
  open({
    title: '导入签名包',
    apply: '验签并预览',
    body: (
      <>
        {' '}
        {publisher(r)}
        <label className="field">
          <span>离线签名包</span>
          <input type="file" name="file" accept=".json,.zip,.tgz,.tar.gz,application/json" required />
          <small>选择签名 JSON，或只含 plugins.json 的 ZIP / TGZ。解压后最多 2 MiB。</small>
        </label>
        {notice('预览会核对签名、来源、修订号和插件版本，不联网，也不会修改商店。')}
      </>
    ),
    confirm: async form => {
      const payload = {source: r.source, ...(await uploadBody(form.get('file'), 2 << 20))}
      const result = await request('/plugins/remote/check', payload)
      if (result.source !== r.source || result.fingerprint !== r.fingerprint)
        throw new Error('签名来源或公钥已变化，请刷新本地后重试。')
      const changes = {add: '新增', update: '更新', unchanged: '未变'}
      ask(
        '确认导入签名包',
        <>
          {' '}
          {notice(catalogSummary(result))}
          {details([
            ['来源', result.source],
            ['目录 SHA-256', digest(result.digest)],
            ['公钥指纹', digest(result.fingerprint)],
          ])}
          <div className="plugin-review">
            {result.items.map((p, index) => (
              <div key={p.id ?? index}>
                <div className="between">
                  <strong>{p.name}</strong>
                  {status(changes[p.change], p.change === 'unchanged' ? 'muted' : 'ok')}
                </div>
                <small>
                  {p.id}
                  {' · v'}
                  {p.version}
                  {' · '}
                  {p.actions.map(a => labels[a]).join('、')}
                </small>
                {permissionSummary(p)}
                {runtimeDetails(p, sections)}
              </div>
            ))}
          </div>
          {notice('确认时将重新验签和检查版本。导入只更新商店，不会自动安装、升级或下发任务。')}
        </>,
        '确认导入',
        () => acceptCatalog('import', payload),
        false,
      )
    },
  })
}

function manifest(p) {
  const mark = signedMark(p)
  return (
    <>
      {' '}
      {details([
        ['来源', sourceLabel(p)],
        ['插件', p.id + '  v' + p.version],
        ['允许动作', p.actions.map(a => labels[a]).join('、') || '无'],
        ...(p.widgets?.length ? [['面板组件', widgetNames(p)]] : []),
        ['SHA-256', digest(p.sha256)],
        ...(mark?.fingerprint
          ? [
              ['验签修订号', mark.revision],
              ['验签公钥指纹', digest(mark.fingerprint)],
            ]
          : []),
      ])}
      {permissionSummary(p)}
      {runtimeDetails(p, sections)}
    </>
  )
}

function upgradeSummary(p) {
  const old = p.installed
  const recent = (p.operations || []).filter(
    op => !(old.operations || []).some(v => v.action === op.action && v.access === op.access),
  )
  const added = p.actions.filter(a => !old.actions.includes(a)).map(a => labels[a])
  added.push(...recent.map(v => v.action + ' · ' + v.access))
  const removed = old.actions.filter(a => !p.actions.includes(a)).map(a => labels[a])
  return (
    <>
      {' '}
      {details([
        ['升级版本', 'v' + old.version + ' → v' + p.version],
        ['新增动作', added.join('、') || '无'],
        ['移除动作', removed.join('、') || '无'],
      ])}
      {p.id === 'bbr' &&
        notice('升级后可选 TCP 参数和启动配置。请先升级节点，原方案需重新核对并保存。', 'warn')}
      {added.length > 0 && notice('新版本增加了允许动作，请核对后再升级。', 'warn')}
    </>
  )
}

function pluginRow(p) {
  if (p.auditNative) return <AuditPlugin key="audit-native" policy={p.auditNative} reload={mount} />
  const installed = p.installed
  const displayed = installed || p
  const update = updateAvailable(p)
  const manage = (op, css = 'small') => button('plugin-manage', operations[op], null, css, p.id + '/' + op)
  return (
    <article className="record plugin-package">
      <div className="between">
        <div className="inline">
          {symbol(p.id === 'bbr' ? 'flow' : 'layers')}
          <h2>{displayed.name}</h2>
          {!installed
            ? status('未安装', 'muted')
            : p.enabled
              ? status('已启用', 'ok')
              : status('已停用', 'warn')}
        </div>
        <div className="inline">
          {update && !p.blocked && manage('upgrade', 'small primary')}
          {installed
            ? [
                (p.enabled || !installed.blocked) && manage(p.enabled ? 'disable' : 'enable'),
                manage('uninstall', 'small plain'),
              ]
            : [
                !p.blocked && manage('install', 'small primary'),
                p.data_summary
                  ? manage('purge', 'small plain')
                  : p.source !== 'hopaxis' && manage('remove', 'small plain'),
              ]}
        </div>
      </div>
      {currentBBR(displayed) ? (
        <p data-i18n="">支持原生和 Docker 宿主机一键开启 BBR，也可手动配置 TCP 参数或恢复原值。</p>
      ) : (
        <p>{displayed.description}</p>
      )}
      <div className="between">
        <small>
          {sourceLabel(displayed)}
          {'　v'}
          {displayed.version}
          {update && (
            <>
              {' '}
              {'　可升级至 v'}
              {p.version}（{sourceLabel(p)}）
            </>
          )}
        </small>
        {button('plugin-details', '核对清单与摘要', 'key', 'small plain', p.id)}
      </div>
      {installed?.blocked && notice(installed.blocked, 'warn')}
      {(!installed || update) &&
        p.blocked &&
        notice((update ? '无法升级 · ' : '无法安装 · ') + p.blocked, 'warn')}
      {!installed && p.data_summary && (
        <small>
          已保留 v{p.data_summary.version}
          {' 数据 · '}
          {p.data_summary.settings}
          {' 项设置 · '}
          {p.data_summary.records}
          {' 条记录'}
        </small>
      )}
      {p.enabled && !installed.blocked && (
        <div className="inline plugin-actions">
          {currentBBR(installed) && button('bbr-quick', '一键开启 BBR', 'play', 'small primary')}
          {permissionButtons(installed)}
          {runtimeButtons(installed)}
          {installed.widgets?.length > 0 && button('plugin-view', '打开面板', 'grid', 'small primary', p.id)}
          {installed.actions.map(a =>
            button(
              'plugin-run',
              labels[a],
              a === 'bbr.restore' ? 'history' : changesNetwork(a) || a === 'bbr.plan' ? 'settings' : 'eye',
              'small',
              p.id + '/' + a,
            ),
          )}
        </div>
      )}
    </article>
  )
}

const nodeLabel = id => name('nodes', id)
function planRow(plan) {
  return (
    <div className="between record">
      <div>
        <strong>{nodeLabel(plan.node)}</strong>
        {'　'}
        {plan.plugin}
        <p>
          {'目标方案　'}
          <code>{params(plan.target)}</code>
        </p>
        <small>
          {stamp(plan.at)}
          {' 保存于控制器，实际参数请查看最近回执'}
        </small>
      </div>
      {button('plugin-clear', '清除方案', 'trash', 'small', plan.plugin + '/' + plan.node)}
    </div>
  )
}

function jobRow(job) {
  const r = job.receipt
  return (
    <div className="record">
      <div className="between">
        <strong>
          {nodeLabel(job.node)}
          {' · '}
          {labels[job.action]}
        </strong>
        {status(...states[job.status])}
      </div>
      <small>
        {stamp(job.created)}
        {'　'}
        {job.plugin}
        {'　'}
        {r?.os && r.os + ' / ' + r.arch}
      </small>
      {r?.bbr ? (
        bbrJob(job)
      ) : (
        <>
          {' '}
          {job.target && (
            <p>
              {'目标方案　'}
              <code>{params(job.target, job.action)}</code>
            </p>
          )}
          {job.approval && (
            <p>
              {'变更前　'}
              <code>{params(job.approval.expected)}</code>
            </p>
          )}
          {r?.current && (
            <>
              {' '}
              <p>
                {'实测参数　'}
                <code>{params(r.current)}</code>
              </p>
              <p>
                {'可用算法　'}
                {r.available.join('、')}
              </p>
            </>
          )}
          {r?.original && (
            <p>
              {'节点保留的原参数　'}
              <code>{params(r.original, 'bbr.restore')}</code>
            </p>
          )}
        </>
      )}
      {r?.recovery && notice('上次变更未完成，请先恢复原参数。', 'warn')}
      {job.status === 'expired' &&
        changesNetwork(job.action) &&
        notice('尚未确认实际结果。请重新检查节点参数。', 'warn')}
      {r?.error && notice(r.error, 'warn')}
    </div>
  )
}

function eventRow(e) {
  const key = e.action.replace(/^plugin_/, '')
  const label =
    operations[key] ||
    states[key]?.[0] ||
    {
      import: '导入清单',
      remote_refresh: '刷新签名目录',
      signed_import: '导入签名包',
      queue: '提交任务',
      prepare: '预览参数变更',
      settings: '保存设置',
      resource_create: '新增记录',
      resource_update: '更新记录',
      resource_delete: '删除记录',
    }[key] ||
    key
  return (
    <div className="record">
      <div className="between">
        <strong>{label}</strong>
        <small>
          {stamp(e.at)}
          {'　'}
          {e.actor}
        </small>
      </div>
      <code className="plugin-digest">{e.object}</code>
    </div>
  )
}

function filterBar() {
  const sources = [...new Set([...data.remote.sources.map(r => r.source), ...data.items.map(p => p.source)])]
  if (!sources.includes(filters.source)) filters.source = ''
  const options = sources.map(id => [id, id === 'hopaxis' ? 'HopAxis 内置' : id])
  return (
    <>
      {' '}
      <div className="plugin-filters">
        {input('搜索插件', 'query', filters.query, {
          type: 'search',
          id: 'plugin-query',
          maxLength: '120',
          placeholder: '名称、ID、来源或动作',
        })}
        {select('来源', 'source', [['', '全部来源'], ...options], filters.source, {id: 'plugin-source'})}
        {select(
          '状态',
          'state',
          [
            ['', '全部状态'],
            ['installed', '已安装'],
            ['new', '未安装'],
            ['update', '可升级'],
            ['signed', '已验签'],
          ],
          filters.state,
          {id: 'plugin-state'},
        )}
      </div>
      {sourceButtons('plugin')}
      <div id="plugin-remotes">{remoteBar()}</div>
      <div id="plugin-list"></div>
    </>
  )
}

function drawList() {
  const terms = filters.query.trim().toLowerCase().split(/\s+/u)
  const matches = data.items.filter(p => {
    if (filters.source && filters.source !== p.source) return false
    if (
      (filters.state === 'installed' && !p.installed) ||
      (filters.state === 'new' && p.installed) ||
      (filters.state === 'update' && !updateAvailable(p)) ||
      (filters.state === 'signed' && !signedMark(p))
    )
      return false
    if (!filters.query) return true
    const actions = [
      ...(p.operations || []).map(o => o.action),
      ...(p.actions || []),
      ...(p.installed?.actions || []),
    ]
    const text = [
      p.id,
      p.name,
      p.description,
      p.source,
      p.version,
      p.installed?.name,
      p.installed?.description,
      p.installed?.version,
      ...actions.flatMap(a => [a, labels[a]]),
    ]
      .join(' ')
      .toLowerCase()
    return terms.every(t => text.includes(t))
  })
  mountRegion(
    $('#plugin-list'),
    <>
      {' '}
      <div className="between plugin-count">
        <small role="status">
          {'显示 '}
          {matches.length}
          {' / '}
          {data.items.length}
          {' 个插件'}
        </small>
        {(filters.query || filters.source || filters.state) &&
          button('plugin-reset', '清除筛选', null, 'small plain')}
      </div>
      {matches.length
        ? matches.map(pluginRow)
        : empty('search', '没有匹配的插件', '请调整搜索条件、切换来源或导入清单。')}
    </>,
  )
}

function draw() {
  const box = $('#plugin-center')
  if (!box || !data) return
  let rows
  switch (section) {
    case 'store':
      rows = [filterBar()]
      break
    case 'plans':
      rows = data.plans.map(planRow)
      break
    case 'jobs':
      rows = data.jobs.map(jobRow)
      break
    case 'events':
      rows = data.events.map(eventRow)
      break
  }
  mountRegion(
    box,
    <>
      {' '}
      <div className="between plugin-bar">
        {tabs('plugin-tab', sections, section, '插件管理')}
        <div className="actions">
          {button('plugin-market', '随附插件', 'package', 'small')}
          {button('plugin-refresh', '刷新本地', 'refresh', 'small plain')}
        </div>
      </div>
      {extensionBar(data.items, section)}
      {rows.length
        ? rows
        : empty(
            'layers',
            '暂无' + sections[section],
            section === 'plans'
              ? '在商店安装 BBR 插件后，选择「核对并保存方案」。'
              : '在商店操作插件后可在这里查看记录。',
          )}
    </>,
  )
  if (section === 'store') {
    drawList()
    $('#plugin-query').addEventListener('input', e => {
      filters.query = e.target.value
      drawList()
    })
    $('#plugin-source').addEventListener('change', e => {
      filters.source = e.target.value
      mountRegion($('#plugin-remotes'), remoteBar())
      drawList()
    })
    $('#plugin-state').addEventListener('change', e => {
      filters.state = e.target.value
      drawList()
    })
  }
}

async function mount() {
  const box = $('#plugin-center')
  if (!box) return
  const current = ++turn
  const [result, remote] = await Promise.all([request('/plugins'), request('/plugins/remote')])
  if (current !== turn || !box.isConnected) return
  remote.sources ??= remote.enabled && remote.source ? [{...remote}] : []
  remote.packages ??= {}
  if (result.audit)
    result.items.unshift({
      auditNative: result.audit,
      name: '连接审计',
      source: 'hopaxis',
      description: '本地留存 集中归档 节点审计 audit',
      id: 'connection-audit',
      installed: result.audit.installed ? {sha256: 'native'} : null,
      sha256: 'native',
      actions: [],
      enabled: result.audit.enabled,
    })
  data = {...result, remote}
  draw()
}

function focusPackage(id) {
  filters = {query: id, source: '', state: ''}
  section = 'store'
  close()
  draw()
}

async function submit(path, payload, text, page, focus = '') {
  const host = $('#plugin-center')
  const result = await request('/plugins/' + path, payload)
  if (path === 'manage') refreshSidebar()
  if (!host?.isConnected) return
  if (path === 'sources') filters = {query: focus, source: focus ? '' : payload.source, state: ''}
  close()
  notify(text)
  section = page
  await mount()
  if (path === 'actions' && payload.id === 'bbr' && changesNetwork(payload.action) && result?.id) {
    const version = turn,
      active = () => host.isConnected && version === turn && section === 'jobs'
    waitBBR(result.id, active, 65)
      .then(job => {
        if (job && active()) return mount()
      })
      .catch(error => {
        if (active() && error.status === 401) window.dispatchEvent(new Event('session-expired'))
      })
  }
}

function importPackage() {
  open({
    title: '导入离线清单',
    apply: '校验并加入商店',
    body: (
      <>
        {' '}
        {input(
          '来源标识',
          'source',
          '',
          {required: true, maxLength: '48', pattern: '[a-z][a-z0-9\\-]{0,47}', placeholder: 'example'},
          '使用小写字母开头，可含数字和短横线。升级时须与原来源一致。',
        )}
        <label className="field">
          <span>JSON 清单或 ZIP / TGZ</span>
          <input type="file" name="file" accept=".json,.zip,.tgz,.tar.gz,application/json" required />
          <small>
            UTF-8 清单最多 8 KiB，含说明与数据的 JSON 离线包最多 32 KiB。归档只能包含 plugin.json，填写该 JSON
            原文的摘要。
          </small>
        </label>
        {input(
          '固定 SHA-256',
          'sha256',
          '',
          {required: true, pattern: '[0-9A-Fa-f]{64}', maxLength: '64', spellCheck: 'false'},
          '请从独立可信渠道获取 64 位十六进制摘要。',
        )}
        {notice('导入只更新商店。安装或升级前，请核对来源和允许的动作。')}
      </>
    ),
    confirm: async form => {
      const upload = await uploadBody(form.get('file'), 32 << 10, 'manifest')
      await submit(
        'sources',
        {source: form.get('source'), sha256: form.get('sha256').toLowerCase(), ...upload},
        '清单已校验并导入',
        'store',
      )
    },
  })
}

function findPlugin(id) {
  return data.items.find(p => p.id === id)
}
function manage(key, clear = false) {
  const [id, part] = key.split('/')
  const op = clear ? 'clear' : part
  const p = findPlugin(id)
  const item = ['install', 'upgrade', 'remove', 'purge'].includes(op) ? p : p.installed
  const text = {
    install: p.data_summary
      ? '重新安装将恢复已保留的数据。'
      : '将启用列出的动作，仍需管理员逐次选择节点并提交。',
    upgrade: '升级会取消待处理任务，清除旧版本方案，并保留启停状态、兼容设置和数据记录。',
    disable: '会取消待处理任务，已保存的方案仍保留。',
    uninstall: '会取消待处理任务并清除方案。商店清单和历史记录仍保留。',
    remove: signedMark(item)
      ? '移除商店清单并保留版本记录。刷新含此插件的签名目录时可重新加入。'
      : '从商店移除此离线清单。保留来源绑定、版本和历史记录。',
    purge: '永久清理保留的设置和数据记录。商店清单、来源绑定、版本和历史记录仍保留。',
    clear: clear ? '清除 ' + nodeLabel(part) + ' 的方案，取消此插件在该节点的待处理任务。' : '',
    enable: '启用后可由管理员手动提交任务。',
  }[op]
  const danger = ['disable', 'uninstall', 'remove', 'clear', 'purge'].includes(op)
  const optional = op === 'uninstall' && p.data_summary
  open({
    title: operations[op] + ' · ' + item.name,
    danger,
    apply: '确认' + operations[op],
    body: (
      <>
        {' '}
        {op === 'upgrade' && upgradeSummary(item)}
        {manifest(item)}
        {notice(permissionLifecycle(item, op, text), danger ? 'warn' : '')}
        {optional &&
          check(
            '同时清理设置和资源记录',
            'purge',
            false,
            '默认保留，重新安装时恢复。勾选后将永久删除 ' +
              optional.settings +
              ' 项设置和 ' +
              optional.records +
              ' 条记录。',
          )}
        {item.id === 'bbr' &&
          danger &&
          notice('此操作不会恢复已写入的节点参数。需要恢复时，请先在已启用的插件中操作。')}
      </>
    ),
    confirm: form => {
      const purge = optional && form.has('purge')
      return submit(
        'manage',
        {
          id,
          source: item.source,
          operation: op,
          sha256: item.sha256,
          node: clear ? part : undefined,
          purge: purge || undefined,
          revision: purge || op === 'purge' ? p.data_summary.revision : undefined,
        },
        operations[op] + '完成',
        clear ? 'plans' : 'store',
      )
    },
  })
}

async function previewBBR(req) {
  const p = await request('/plugins/prepare', req)
  const action = labels[req.action]
  open({
    title: '确认' + action,
    push: true,
    danger: true,
    apply: '确认' + action,
    body: (
      <>
        {' '}
        {bbrReview(p, nodeLabel(p.node), stamp(p.expires * 1000))}
        {input('输入节点 ID「' + p.node + '」确认本次变更', 'confirm_node', '', {
          required: true,
          autoComplete: 'off',
          autoCapitalize: 'off',
          spellCheck: 'false',
        })}
      </>
    ),
    confirm: form => {
      const id = form.get('confirm_node')
      if (id !== p.node) throw new Error('输入的节点 ID 不匹配。')
      return submit(
        'actions',
        {
          ...req,
          target: p.target,
          confirmation: p.confirmation,
          confirm_node: id,
          confirm_persist: form.has('confirm_persist') || undefined,
        },
        '已提交变更，请核对节点回执',
        'jobs',
      )
    },
  })
}

function run(key) {
  const [id, action] = key.split('/')
  const p = findPlugin(id).installed
  const write = changesNetwork(action)
  const available = catalog().nodes.filter(n => {
    const state = node(n.id)
    return (
      state.online &&
      !state.diverged &&
      state.drivers?.includes('plugins-v1') &&
      (!currentBBR(p) || !state.drivers.includes('bbr-no-host-v1')) &&
      (!write ||
        (state.drivers.includes('bbr-write-v1') &&
          (p.version !== '1.2.0' || state.drivers.includes('bbr-tuning-v1')))) &&
      (action !== 'bbr.apply' || data.plans.some(plan => plan.plugin === id && plan.node === n.id))
    )
  })
  if (!available.length)
    return open({
      title: labels[action],
      body: notice(
        write
          ? '请确认节点在线、宿主机服务正常、参数可写。手动应用前还需先保存方案。'
          : '没有可用节点。请检查节点是否在线、版本同步且支持插件。',
      ),
    })
  if (write)
    return open({
      title: labels[action],
      apply: '预览变更',
      body: (
        <>
          {' '}
          {select(
            '节点',
            'node',
            available.map(n => [n.id, (n.name || n.id) + ' · ' + n.id]),
            available[0].id,
          )}
          {notice(
            '请先在 5 分钟内检查该节点。预览会对比当前参数与' +
              (action === 'bbr.apply' ? '已保存的方案' : '节点首次变更前保留的原参数') +
              '，确认后才下发。',
          )}
        </>
      ),
      confirm: form => previewBBR({id, action, node: form.get('node'), sha256: p.sha256}),
    })
  const plan = action === 'bbr.plan'
  open({
    title: labels[action],
    wide: plan && id === 'bbr',
    apply: plan ? '核对并保存' : '提交检查',
    body: (
      <>
        {' '}
        {select(
          '节点',
          'node',
          available.map(n => [n.id, n.name || n.id]),
          available[0].id,
        )}
        {plan && (
          <div className="fields">
            {select(
              '目标拥塞控制算法',
              'algorithm',
              [
                ['bbr', 'BBR'],
                ['cubic', 'CUBIC'],
                ['reno', 'Reno'],
              ],
              'bbr',
            )}
            {select(
              '目标默认队列',
              'qdisc',
              [
                ['fq', 'fq'],
                ['fq_codel', 'fq_codel'],
              ],
              'fq',
            )}
          </div>
        )}
        {plan && bbrForm(p)}
        {notice(
          plan
            ? '只核对并保存方案。节点网络和启动配置都不会改变。'
            : '仅从所选节点读取信息。任务将在 5 分钟后过期。',
        )}
      </>
    ),
    confirm: form =>
      submit(
        'actions',
        {
          id,
          source: p.source,
          sha256: p.sha256,
          action,
          node: form.get('node'),
          target: plan ? bbrTarget(form) : undefined,
          tuning_text: form.get('tuning_text') || undefined,
        },
        '已提交，等待节点回执',
        'jobs',
      ),
  })
  if (plan) bindBBRForm(data.jobs)
}

const runtime = runtimeActions(findPlugin, mount)
async function sidebarOpen(key) {
  const [id, page, digest] = key.split('/')
  const result = await request('/plugins')
  const p = result.items.find(x => x.id === id)?.installed
  if (!p?.enabled || p.sha256 !== digest || !p.sidebar?.includes(page))
    throw new Error('插件入口已变化，请刷新。')
  data = {...result, remote: await request('/plugins/remote')}
  await runtime['plugin-page'](id + '/' + page)
}
export default {
  id: 'plugins',
  label: '功能插件',
  group: '应用与外观',
  icon: 'package',
  view,
  mount,
  actions: {
    ...sourceActions('plugin', () => data, mount),
    ...runtime,
    'plugin-sidebar-open': sidebarOpen,
    ...pluginOperations(findPlugin, mount, submit),
    'bbr-quick': () => quickBBR(findPlugin('bbr')?.installed, submit),
    'plugin-focus': focusPackage,
    'plugin-tab': id => {
      section = id
      draw()
    },
    'plugin-reset': () => {
      filters = {query: '', source: '', state: ''}
      draw()
      $('#plugin-query').focus()
    },
    'plugin-signed': importSigned,
    'plugin-refresh': mount,
    'plugin-remote': refreshRemote,
    'plugin-run': run,
    'plugin-import': importPackage,
    'plugin-manage': key => manage(key),
    'plugin-clear': key => manage(key, true),
    'plugin-view': id => showWidgets(findPlugin(id)),
    'plugin-details': id => {
      const p = findPlugin(id)
      open({
        title: '核对清单与摘要',
        body: (
          <>
            {' '}
            <h3>商店版本</h3>
            {manifest(p)}
            {updateAvailable(p) && upgradeSummary(p)}
            {p.installed && p.installed.sha256 !== p.sha256 && (
              <>
                {' '}
                <h3>当前安装版本</h3>
                {manifest(p.installed)}
              </>
            )}
          </>
        ),
      })
    },
  },
}
