import {mountRegion, textPart} from './react-root.js'
import {icon, button, check, input, select, details, notice, tabs} from './ui.js'
import {request, ui} from './state.js'
import {operationLabel} from './plugin-operations.js'
import {open, ask, close, notify} from './sheet.js'
import {renderWidgets, widgetNames} from './plugin-widgets.js'

// Entries are recomputed from enabled installation snapshots. The server
// rechecks target, digest and dependencies before returning any runtime data.
let pending
async function sidebar() {
  if (!pending)
    pending = request('/plugins/sidebar').finally(() => {
      pending = null
    })
  return pending
}
if (globalThis.customElements && !customElements.get('hopaxis-plugin-links')) {
  customElements.define(
    'hopaxis-plugin-links',
    class extends HTMLElement {
      connectedCallback() {
        this.hidden = true
        if (!ui.hasPluginPages || ui.state?.staff) return
        sidebar()
          .then(items => {
            if (!this.isConnected || !items.length) return
            const mobile = this.hasAttribute('mobile')
            mountRegion(
              this,
              <section className={(mobile ? 'surface block module-group' : 'nav-group') ?? ''}>
                <h2>插件页面</h2>
                {items.map((x, index) => (
                  <button
                    key={x.id ?? index}
                    type="button"
                    className={(mobile ? 'module-link' : '') ?? ''}
                    data-do="plugin-sidebar-open"
                    data-id={textPart(x.id) + '/' + textPart(x.page) + '/' + textPart(x.sha256)}
                    data-keywords={textPart(x.source) + ' ' + textPart(x.id) + ' ' + textPart(x.page)}
                  >
                    {icon('package')}
                    <span translate="no">
                      {x.name}
                      {' · '}
                      {x.title}
                    </span>
                  </button>
                ))}
              </section>,
            )
            this.hidden = false
          })
          .catch(() => {
            this.hidden = true
          })
      }
    },
  )
}
export function refreshSidebar() {
  ui.hasPluginPages = true
  for (const el of document.querySelectorAll('hopaxis-plugin-links')) el.replaceWith(el.cloneNode(false))
}
function asset(a, p) {
  return (
    <section className="plugin-collection block">
      <h3 translate="no">{a.title}</h3>
      <p translate="no">{a.text}</p>
      {p && button('plugin-asset-save', '保存为文本', 'down', 'small', p.id + '/' + a.key)}
    </section>
  )
}
const types = {boolean: '开关', text: '文本', integer: '整数', select: '单选'}
const text = value => (
  <span translate="no">{typeof value === 'boolean' ? (value ? '开启' : '关闭') : value}</span>
)
const target = p => ({id: p.id, source: p.source, sha256: p.sha256})
const identity = p => (
  <small translate="no">
    {p.source}/{p.id}
    {' · v'}
    {p.version}
  </small>
)
const dataHint = '数据仅保存在控制器，不会传给节点。请勿填写密码、令牌或其他凭证。'

export function runtimeDetails(p, sections) {
  const rows = []
  if (p.min_controller) rows.push(['控制器最低版本', p.min_controller])
  for (const d of p.requires || [])
    rows.push([
      '版本依赖',
      d.source + '/' + d.id + ' ≥ ' + d.min_version + (d.max_version ? ' 且 ≤ ' + d.max_version : ''),
    ])
  for (const s of p.settings || [])
    rows.push([
      '设置 · ' + types[s.type],
      <>
        {' '}
        {text(s.label)}
        {' · 默认 '}
        {text(s.default)}
        {s.type === 'integer' && (
          <>
            {' '}
            （{s.min}
            {' 至 '}
            {s.max}）
          </>
        )}
        {s.options && text(' · ' + s.options.join(' / '))}
      </>,
    ])
  for (const r of p.resources || []) rows.push(['数据资源', text(r.label + ' · 最多 ' + r.limit + ' 条')])
  for (const a of p.assets || [])
    rows.push([
      '文本资产',
      <details className="plugin-guide">
        <summary>{text(a.title)}</summary>
        {asset(a)}
      </details>,
    ])
  for (const page of p.pages || [])
    rows.push([
      '页面',
      text(
        [
          page.title,
          widgetNames(page),
          ...(page.settings || []),
          ...(page.resources || []),
          ...(page.assets || []),
          ...(page.operations || []),
          page.sidebar ? '可固定到侧栏' : '',
        ]
          .filter(Boolean)
          .join(' · '),
      ),
    ])
  for (const e of p.extensions || [])
    rows.push(['扩展入口', text(sections[e.point] + ' → ' + p.pages.find(x => x.key === e.page).title)])
  if (p.data_summary) {
    const d = p.data_summary
    rows.push(['已保存', 'v' + d.version + ' · ' + d.settings + ' 项设置 · ' + d.records + ' 条记录'])
  }
  return (
    <>
      {' '}
      {rows.length > 0 && details(rows)}
      {p.guide && (
        <details className="plugin-guide">
          <summary>离线包说明和初始数据</summary>
          {p.guide.map((line, index) => (
            <p key={index} translate="no">
              {line}
            </p>
          ))}
          {(p.data || []).map((set, index) => (
            <React.Fragment key={index}>
              {' '}
              <h4 translate="no">{set.resource}</h4>
              {details(set.records.map(r => [text(r.key), text(r.value)]))}
            </React.Fragment>
          ))}
        </details>
      )}
      {p.blocked && notice(p.blocked, 'warn')}
    </>
  )
}

export function runtimeButtons(p) {
  return (
    <>
      {' '}
      {p.pages?.length > 0 && button('plugin-page', '打开页面', 'rows', 'small primary', p.id)}
      {p.pages?.some(x => x.sidebar) && button('plugin-sidebar', '侧栏设置', 'rows', 'small', p.id)}
      {p.assets?.length > 0 && button('plugin-assets', '文本资产', 'stack', 'small', p.id)}
      {p.settings?.length > 0 && button('plugin-settings', '插件设置', 'settings', 'small', p.id)}
      {p.resources?.length > 0 && button('plugin-records', '数据资源', 'stack', 'small', p.id)}
    </>
  )
}

// The host alone defines button actions, placement and routing.
export function extensionBar(items, point) {
  const shortcuts = []
  for (const item of items) {
    const p = item.installed
    if (!item.enabled || !p || p.blocked) continue
    const link = p.extensions?.find(e => e.point === point)
    if (!link) continue
    const page = p.pages.find(page => page.key === link.page)
    shortcuts.push(
      button('plugin-page', text(p.name + ' · ' + page.title), 'rows', 'small', p.id + '/' + page.key),
    )
  }
  return shortcuts.length ? (
    <div className="inline plugin-extensions">
      <small>插件页面</small>
      {shortcuts}
    </div>
  ) : (
    ''
  )
}

function field(s, value) {
  // Prefix names so manifest keys cannot shadow native form properties.
  const key = 'setting-' + s.key,
    label = text(s.label)
  switch (s.type) {
    case 'boolean':
      return check(label, key, value)
    case 'integer':
      return input(
        label,
        key,
        value,
        {type: 'number', required: true, step: '1', min: s.min, max: s.max},
        s.min + ' 至 ' + s.max,
      )
    case 'select':
      return select(
        label,
        key,
        s.options.map(v => [v, text(v)]),
        value,
      )
    case 'text':
      return input(label, key, value, {required: true, maxLength: '192'}, '纯文本，最多 192 字节')
  }
}

function settingValue(s, form) {
  const key = 'setting-' + s.key
  if (s.type === 'boolean') return form.has(key)
  return s.type === 'integer' ? Number(form.get(key)) : form.get(key)
}

function collection(p, r, data, edit = false) {
  const rows = data.records[r.key]
  const prefix = [p.id, r.key, data.revision].join('/')
  return (
    <section className="plugin-collection block">
      <div className="between">
        <h3>
          {text(r.label)}
          {' · '}
          {rows.length}
          {' / '}
          {r.limit}
        </h3>
        {edit && rows.length < r.limit && button('plugin-edit-record', '新增记录', 'add', 'small', prefix)}
      </div>
      {!rows.length && <small>暂无记录</small>}
      {rows.map((row, index) => (
        <div key={index} className="record">
          <div className="between">
            <strong translate="no">{row.key}</strong>
            {edit && (
              <div className="inline">
                {button('plugin-edit-record', '编辑', 'edit', 'small', prefix + '/' + row.key)}
                {button('plugin-delete-record', '删除', 'trash', 'small plain', prefix + '/' + row.key)}
              </div>
            )}
          </div>
          <p translate="no">{row.value}</p>
        </div>
      ))}
    </section>
  )
}

export function runtimeActions(findPlugin, mount) {
  async function load(id) {
    const item = findPlugin(id),
      p = item?.installed
    if (!item?.enabled || !p || p.blocked) throw new Error('请先启用插件')
    return [p, await request('/plugins/runtime', target(p))]
  }

  async function page(key) {
    const [id, selected] = key.split('/')
    const [p, data] = await load(id)
    const active = selected ? p.pages.find(x => x.key === selected) : p.pages[0]
    if (!active) throw new Error('插件页面已变化，请重新打开。')
    const labels = Object.fromEntries(p.pages.map(x => [id + '/' + x.key, text(x.title)]))
    open({
      title: p.name,
      wide: true,
      body: (
        <>
          {' '}
          {identity(p)}
          <div className="plugin-pages">{tabs('plugin-page', labels, id + '/' + active.key, '插件页面')}</div>
          {active.assets?.map(k =>
            asset(
              p.assets.find(a => a.key === k),
              p,
            ),
          )}
          {active.operations?.length > 0 && (
            <div className="inline">
              {active.operations.map(op =>
                button('plugin-page-operation', operationLabel(op), 'lock', 'small', id + '/' + op),
              )}
            </div>
          )}
          {active.settings && (
            <section>
              <div className="between">
                <h3>插件设置</h3>
                {button('plugin-settings', '修改设置', 'settings', 'small', id)}
              </div>
              {details(
                active.settings.map(k => [
                  text(p.settings.find(s => s.key === k).label),
                  text(data.values[k]),
                ]),
              )}
            </section>
          )}
          {active.widgets && renderWidgets(active.widgets)}
          {active.resources?.map(k =>
            collection(
              p,
              p.resources.find(r => r.key === k),
              data,
            ),
          )}
          {active.resources && button('plugin-records', '管理数据资源', 'stack', 'small', id)}
        </>
      ),
    })
  }

  async function settings(id) {
    const [p, data] = await load(id)
    open({
      title: '插件设置 · ' + p.name,
      push: true,
      apply: '保存设置',
      body: (
        <>
          {' '}
          {identity(p)}
          {notice(dataHint)}
          {p.settings.map(s => field(s, data.values[s.key]))}
        </>
      ),
      confirm: async form => {
        const values = Object.fromEntries(p.settings.map(s => [s.key, settingValue(s, form)]))
        await request('/plugins/settings', {...target(p), revision: data.revision, values})
        close()
        notify('插件设置已保存')
        await mount()
      },
    })
  }

  function records(p, data, push) {
    open({
      title: '数据资源 · ' + p.name,
      push,
      wide: true,
      body: (
        <>
          {' '}
          {identity(p)}
          {notice(dataHint)}
          {p.resources.map(r => collection(p, r, data, true))}
        </>
      ),
    })
  }

  async function editRecord(key, remove = false) {
    const [id, resource, revision, row] = key.split('/')
    const [p, data] = await load(id)
    if (revision !== data.revision) throw new Error('数据已变化，请重新打开数据资源')
    const current = data.records[resource].find(x => x.key === row)
    const title = p.resources.find(r => r.key === resource).label
    const save = async (operation, key, value) => {
      const next = await request('/plugins/resources', {
        ...target(p),
        revision,
        resource,
        operation,
        key,
        value,
      })
      records(p, next, false)
      notify('数据资源已更新')
      await mount()
    }
    if (remove)
      return ask(
        '删除记录 · ' + title,
        <>
          {' '}
          {identity(p)}
          {details([[text(row), text(current.value)]])}
          {notice('删除后无法恢复。', 'warn')}
        </>,
        '确认删除',
        () => save('delete', row),
      )
    open({
      title: (row ? '编辑记录 · ' : '新增记录 · ') + title,
      push: true,
      apply: '保存记录',
      body: (
        <>
          {' '}
          {identity(p)}
          {row
            ? details([['记录标识', text(row)]])
            : input(
                '记录标识',
                'key',
                '',
                {required: true, maxLength: '48', pattern: '[a-z][a-z0-9\\-]{0,47}'},
                '以小写字母开头，可含数字和短横线。',
              )}
          {input(
            '内容',
            'value',
            current?.value || '',
            {required: true, maxLength: '512'},
            '纯文本，最多 512 字节',
          )}
        </>
      ),
      confirm: form => save(row ? 'update' : 'create', row || form.get('key'), form.get('value')),
    })
  }

  return {
    'plugin-sidebar': async id => {
      const [p] = await load(id)
      const pages = p.pages.filter(x => x.sidebar)
      open({
        title: '侧栏设置',
        body: (
          <>
            {' '}
            {identity(p)}
            {notice('仅主管理员可见。停用、升级或卸载会清除固定入口。')}
            {pages.map(x => check(text(x.title), 's-' + x.key, p.sidebar?.includes(x.key)))}
          </>
        ),
        apply: '保存入口',
        confirm: async f => {
          await request('/plugins/sidebar', {
            ...target(p),
            pages: pages.filter(x => f.has('s-' + x.key)).map(x => x.key),
          })
          close()
          await mount()
          refreshSidebar()
        },
      })
    },
    'plugin-assets': async id => {
      const [p] = await load(id)
      open({
        title: '文本资产',
        body: (
          <>
            {' '}
            {identity(p)}
            {p.assets.map(a => asset(a, p))}
          </>
        ),
      })
    },
    'plugin-asset-save': async key => {
      const [id, k] = key.split('/')
      const [p] = await load(id)
      const a = p.assets.find(x => x.key === k)
      const link = document.createElement('a')
      link.href = URL.createObjectURL(new Blob([a.text], {type: 'text/plain;charset=utf-8'}))
      link.download = p.id + '-' + a.key + '.txt'
      link.click()
      setTimeout(() => URL.revokeObjectURL(link.href), 30000)
    },
    'plugin-page': page,
    'plugin-settings': settings,
    'plugin-records': async id => records(...(await load(id)), true),
    'plugin-edit-record': key => editRecord(key),
    'plugin-delete-record': key => editRecord(key, true),
  }
}
