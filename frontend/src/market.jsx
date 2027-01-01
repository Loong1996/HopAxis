import {mountRegion, attributeProps} from './react-root.js'
import {hubHeader} from './app-hub.js'
import {reviewSigned} from './theme-archive.js'
import {$, button, status, details, notice, input, options, stamp, empty} from './ui.js'
import {ui, request} from './state.js'
import {open, close, notify, ask} from './sheet.js'
import {refreshBrand} from './i18n.js'
import './market-en.js'
import {sourceActions, sourceButtons, uploadBody} from './market-sources.js'

const labels = {
  install: '安装',
  upgrade: '升级',
  enable: '启用',
  disable: '停用',
  uninstall: '卸载保留数据',
  purge: '卸载并清理',
}
const rights = {
  'records.read': '查看记录',
  'records.create': '新增记录',
  'records.update': '编辑记录',
  'records.transition': '变更状态',
  'records.delete': '删除记录',
}
const modes = {enabled: '已启用', disabled: '已停用', retained: '已保留数据', available: '未安装'}
const box = () => $('#module-market')
const current = () => box()?.payload
function view() {
  return (
    <>
      {' '}
      {hubHeader(
        '签名目录中的独立模块和主题。安装后需单独启用或发布。',
        <div className="actions">
          {ui.marketRecord && button('page', '返回目录', 'back', '', 'market')}
          {button('market-reload', '刷新', 'refresh')}
          {!ui.marketRecord && button('market-upload', '导入签名包', 'up', 'primary')}
        </div>,
      )}
      <section id="module-market" className="surface block">
        <p role="status" data-i18n="">
          正在读取应用…
        </p>
      </section>
    </>
  )
}

async function mountMarket() {
  const el = box()
  if (!el) return
  try {
    const data = await request(ui.marketRecord ? '/market/records/' + ui.marketRecord : '/market')
    if (el.isConnected) render(el, data)
  } catch (error) {
    if (!el.isConnected) return
    mountRegion(el, notice(error.message, 'warn'))
    if (error.status === 401) throw error
  }
}

function render(el, d) {
  el.payload = d
  mountRegion(el, d.package ? workspace(d) : catalog(d))
}

function sources(d) {
  return (
    <details className="market-sources" open={!!(d.error || d.sources.some(s => s.error))}>
      <summary>
        <span data-i18n="">签名来源与离线导出</span>
        {' · '}
        {d.sources.length}
      </summary>
      {d.error && notice(d.error, 'warn')}
      {d.sources.map((s, index) => (
        <div key={index} className="between">
          <div>
            <strong translate="no">{s.id}</strong>
            {' · '}
            {s.revision ? '#' + s.revision : <span data-i18n="">未同步</span>}
            <small>
              <span data-i18n="">公钥指纹</span>
              {' · '}
              <code>{s.fingerprint}</code>
            </small>
            {s.error && notice(s.error, 'warn')}
          </div>
          <div className="actions">
            {s.mirrors > 0 && button('market-sync', '同步镜像', 'refresh', 'small', s.id)}
            {s.revision > 0 && button('market-download', '导出签名包', 'down', 'small', s.id)}
          </div>
        </div>
      ))}
      {button('settings-edit', '管理签名来源', 'key', 'small', 'catalogs')}
    </details>
  )
}

function about(p) {
  return (
    <div className="market-meta">
      <h3 translate="no">
        {p.name}
        {' · v'}
        {p.version}
      </h3>
      {details([
        ['来源', p.source],
        ['包标识', p.id],
        ['控制器版本', p.min_host + ' ≤ HopAxis < ' + p.before_host],
        ['依赖', p.requires?.map(x => x.id + (x.min ? ' ≥ ' + x.min : '')).join('、')],
        ['SHA-256', p.sha256],
        ['公钥指纹', p.fingerprint],
      ])}
    </div>
  )
}

function themeInstallLink(id, blocked) {
  if (ui.state.disabled_pages?.includes('themes'))
    return button('apps-locate', '先启用主题', 'grid', 'small', 'themes')
  return !blocked && button('market-theme', '核对主题包', 'display', 'small', id)
}

function catalog(d) {
  const all = new Map(d.catalog.map(p => [p.id, p]))
  for (const m of Object.values(d.modules)) if (!all.has(m.package.id)) all.set(m.package.id, null)
  const ordered = [...all].sort(([a], [b]) => Number(!!d.modules[b]) - Number(!!d.modules[a]))
  return (
    <>
      {' '}
      <div className="between">
        <h2 data-i18n="">模块与主题</h2>
        <small translate="no">
          {'HopAxis '}
          {d.host}
          {' · Ed25519 / SHA-256'}
        </small>
      </div>
      {sourceButtons('market')}
      {sources(d)}
      {ordered.map(([id, latest]) => {
        const m = d.modules[id],
          p = m?.package || latest,
          state = m?.status || 'available'
        const on = state === 'enabled',
          off = state === 'disabled',
          kept = state === 'retained'
        const blocked = d.blocked[p.sha256],
          newer = latest && latest.sha256 !== p.sha256
        const act = (action, css = '') => button('market-' + action, labels[action], '', 'small ' + css, id)
        return (
          <article key={id} className="app-row market-row" data-package={id ?? ''}>
            <div className="app-copy">
              <h3>
                <span translate="no">{p.name}</span>
                {status(p.theme ? '主题包' : modes[state], on ? 'ok' : 'muted')}
              </h3>
              <p translate="no">{p.description}</p>
              <small translate="no">
                {p.source}
                {' / '}
                {p.id}
                {' · v'}
                {p.version} {newer && ' → v' + latest.version}
              </small>
              {(blocked || (newer && d.blocked[latest.sha256])) &&
                notice(blocked || d.blocked[latest.sha256], 'warn')}
              {!latest && notice('此包已从当前目录移除。', 'warn')}
            </div>
            <div className="actions">
              {button('market-info', '详情', 'info', 'small plain', id)}
              {p.theme ? (
                themeInstallLink(id, blocked)
              ) : (
                <>
                  {' '}
                  {on && !blocked && button('market-open', '打开', 'next', 'small primary', id)}
                  {(!m || kept) && latest && !d.blocked[latest.sha256] && act('install', 'primary')}
                  {newer && !kept && !d.blocked[latest.sha256] && act('upgrade')}
                  {off && !blocked && act('enable', 'primary')}
                  {on && act('disable')}
                  {off && act('uninstall')}
                  {(off || kept) && act('purge', 'red')}
                </>
              )}
            </div>
          </article>
        )
      })}
    </>
  )
}

async function saved() {
  close()
  await mountMarket()
  notify('扩展目录已更新')
}
function info(id) {
  const d = current(),
    old = d.modules[id]?.package,
    latest = d.catalog.find(p => p.id === id)
  const items = old && latest && old.sha256 !== latest.sha256 ? [old, latest] : [old || latest]
  open({
    title: '包详情',
    body: items.map((p, index) => (
      <React.Fragment key={index}>
        {' '}
        {about(p)}
        {p.theme ? (
          <p translate="no">
            {p.theme.light}
            {' / '}
            {p.theme.dark}
          </p>
        ) : (
          <>
            {' '}
            <p translate="no">{p.fields.map(f => f.label).join(' · ')}</p>
            <div className="inline">{p.permissions.map(k => status(rights[k], 'muted'))}</div>
          </>
        )}
      </React.Fragment>
    )),
  })
}

function manage(action, id) {
  const d = current(),
    grant = ['install', 'upgrade'].includes(action),
    purge = action === 'purge'
  const p = grant ? d.catalog.find(p => p.id === id) : d.modules[id].package
  const notes = {
    install: '安装后保持停用。重新安装会检查保留记录是否兼容。',
    upgrade: '升级后保留启停状态和数据。已有字段或状态不兼容时将拒绝升级。',
    enable: '启用后可在此管理业务记录。',
    disable: '停用后不能读取或修改模块记录。',
    uninstall: '卸载后保留记录，重新安装后可恢复。',
    purge: '将移除模块及全部业务记录。此操作无法撤销。',
  }
  open({
    title: labels[action],
    apply: '确认',
    danger: ['disable', 'purge', 'uninstall'].includes(action),
    body: (
      <>
        {' '}
        {about(p)}
        {notice(notes[action], purge ? 'warn' : '')}
        {grant && (
          <>
            {' '}
            <strong data-i18n="">仅授权此模块自己的记录</strong>
            <div className="checks">
              {p.permissions.map((k, index) => (
                <label key={index} className="check">
                  <input type="checkbox" name="grant" defaultValue={k ?? ''} required />
                  <span data-i18n="">{rights[k]}</span>
                </label>
              ))}
            </div>
          </>
        )}
        {purge &&
          input('输入包标识确认清理', 'confirm', '', {required: true, pattern: id, placeholder: id ?? ''})}
      </>
    ),
    confirm: async f => {
      await request('/market/manage', {
        action,
        id,
        revision: d.revision,
        sha256: p.sha256,
        grants: f.getAll('grant'),
        confirm: f.get('confirm') || '',
      })
      await saved()
    },
  })
}

function upload() {
  const d = current()
  if (!d) return
  open({
    title: '导入签名包',
    apply: '校验并预览',
    body: (
      <>
        {' '}
        <label className="field">
          <span>签名来源</span>
          <select name="source">
            {options(
              d.sources.map(s => [s.id, s.id]),
              d.sources[1]?.id,
            )}
          </select>
        </label>
        <label className="field">
          <span>离线目录文件</span>
          <input type="file" accept=".json,.zip,.tgz,.tar.gz,application/json" name="bundle" required />
        </label>
        {notice(
          '选择签名 JSON 或仅含 market.json 的 ZIP / TGZ，解压后最多 512 KiB。导入只更新目录，不会安装或启用模块。',
        )}
      </>
    ),
    confirm: async f => {
      const file = f.get('bundle')
      const args = {revision: d.revision, source: f.get('source'), ...(await uploadBody(file, 524288))}
      const c = await request('/market/check', args)
      open({
        title: '校验通过',
        apply: '导入目录',
        push: true,
        body: (
          <>
            {' '}
            <strong translate="no">
              {c.source}
              {' · #'}
              {c.revision}
            </strong>
            {c.packages.map(about)}
          </>
        ),
        confirm: async () => {
          await request('/market/import', args)
          await saved()
        },
      })
    },
  })
}

async function download(source) {
  const {bundle} = await request('/market/export/' + source)
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob([bundle], {type: 'application/json'}))
  link.download = 'hopaxis-' + source + '.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 30000)
}

async function installTheme(id) {
  const host = box(),
    d = current()
  const p = d?.catalog.find(p => p.id === id && p.kind === 'theme')
  if (!p || d.blocked[p.sha256] || ui.state.disabled_pages?.includes('themes')) return
  const data = await request('/themes')
  if (!host.isConnected) return
  return reviewSigned(data, p, async cmd => {
    await request('/themes', {revision: data.revision, ...cmd})
    close()
    if (data.active === id) await refreshBrand()
    ui.navigate('themes')
  })
}

function workspace(d) {
  const p = d.package,
    rows = d.rows || []
  return (
    <>
      {' '}
      <div className="between">
        <div>
          <h2 translate="no">{p.name}</h2>
          <small translate="no">
            {p.id}
            {' · v'}
            {p.version}
            {' · '}
            {rows.length}
            {' / 500'}
          </small>
        </div>
        {button('market-new', '新增记录', 'add', 'primary')}
      </div>
      <div className="market-stats">
        {p.cards.map((c, i) => (
          <div key={i}>
            <small translate="no">{c.label}</small>
            <strong>{d.totals[i]}</strong>
          </div>
        ))}
      </div>
      {!rows.length && empty('rows', '暂无记录', '新增记录后可在这里查看状态与汇总。')}
      {rows
        .slice()
        .reverse()
        .map((r, index) => {
          const state = p.states.find(s => s.id === r.state)
          return (
            <article key={r.id ?? index} className="market-record" data-record={r.id ?? ''}>
              <div className="between">
                <div className="inline">
                  <strong>#{r.id}</strong>
                  <span translate="no">{status(state.label, state.next?.length ? 'muted' : 'ok')}</span>
                  <small>{stamp(r.updated)}</small>
                </div>
                <div className="actions">
                  {p.permissions.includes('records.update') &&
                    (p.states.length === 1 || state.next?.length > 0) &&
                    button('market-edit', '编辑', 'edit', 'small', r.id)}
                  {p.permissions.includes('records.delete') &&
                    button('market-delete', '删除', 'trash', 'small plain red', r.id)}
                </div>
              </div>
              <dl translate="no">
                {p.fields.map((f, index) => (
                  <div key={f.id ?? index}>
                    <dt>{f.label}</dt>
                    <dd>{(Object.hasOwn(r.values, f.id) && r.values[f.id]) || '—'}</dd>
                  </div>
                ))}
              </dl>
              {state.next?.length > 0 && (
                <div className="actions">
                  <small data-i18n="">转到</small>
                  {state.next.map(id =>
                    button(
                      'market-transition',
                      <span translate="no">{p.states.find(s => s.id === id).label}</span>,
                      'next',
                      'small',
                      r.id + ':' + id,
                    ),
                  )}
                </div>
              )}
            </article>
          )
        })}
    </>
  )
}

function field(f, row) {
  const name = 'field-' + f.id,
    value = row && Object.hasOwn(row.values, f.id) ? row.values[f.id] : ''
  const required = f.required ? 'required' : ''
  const attrs = {
    date: {type: 'date'},
    text: {maxLength: '120'},
    integer: {type: 'number', min: '0', max: '2147483647', step: '1'},
  }
  return (
    <label className="field">
      <span translate="no">
        {f.label} {f.required && '*'}
      </span>
      {f.type === 'select' ? (
        <select translate="no" name={name} {...attributeProps(required)}>
          {options([['', '—'], ...f.options.map(x => [x, x])], value)}
        </select>
      ) : f.type === 'note' ? (
        <textarea name={name} rows="4" maxLength="1024" {...attributeProps(required)}>
          {value}
        </textarea>
      ) : (
        <input
          name={name}
          defaultValue={value ?? ''}
          {...attributeProps(attrs[f.type])}
          {...attributeProps(required)}
        />
      )}
    </label>
  )
}

async function saveRecord(d, cmd) {
  const data = await request('/market/records/' + d.package.id, {
    revision: d.revision,
    data_revision: d.data_revision,
    ...cmd,
  })
  close()
  if (box()) render(box(), data)
  notify('记录已更新')
}

function edit(id) {
  const d = current(),
    row = id ? d.rows.find(r => r.id === Number(id)) : null
  open({
    title: id ? '编辑记录' : '新增记录',
    apply: '保存',
    body: (
      <>
        {' '}
        <strong translate="no">
          {d.package.name} {row && '#' + id}
        </strong>
        {d.package.fields.map(f => field(f, row))}
      </>
    ),
    confirm: f =>
      saveRecord(d, {
        action: id ? 'update' : 'create',
        id: row?.id,
        values: Object.fromEntries(d.package.fields.map(item => [item.id, f.get('field-' + item.id)])),
      }),
  })
}
function transition(key) {
  const [id, state] = key.split(':'),
    d = current(),
    label = d.package.states.find(s => s.id === state).label
  ask(
    '变更状态',
    <p translate="no">
      #{id}
      {' → '}
      {label}
    </p>,
    '确认',
    () => saveRecord(d, {id: Number(id), action: 'transition', state}),
    false,
  )
}

const actions = {
  ...sourceActions('market', current, mountMarket),
  'market-open': id => ui.navigate('market/' + id),
  'market-reload': mountMarket,
  'market-info': info,
  'market-upload': upload,
  'market-download': download,
  'market-theme': installTheme,
  'market-sync': source => {
    const revision = current().revision
    ask(
      '同步镜像',
      <>
        {' '}
        <strong translate="no">{source}</strong>
        {notice('导入只更新目录，不会安装或启用模块。')}
      </>,
      '同步镜像',
      async () => {
        await request('/market/refresh', {source, revision})
        await saved()
      },
      false,
    )
  },
  'market-new': () => edit(),
  'market-edit': edit,
  'market-transition': transition,
  'market-delete': id => {
    const d = current()
    ask(
      '删除记录',
      <p translate="no">
        {d.package.name}
        {' · #'}
        {id}
      </p>,
      '删除',
      () => saveRecord(d, {action: 'delete', id: Number(id)}),
    )
  },
  ...Object.fromEntries(Object.keys(labels).map(action => ['market-' + action, id => manage(action, id)])),
}

export default {
  id: 'market',
  label: '扩展目录',
  group: '应用与外观',
  icon: 'package',
  view,
  mount: mountMarket,
  actions,
}
