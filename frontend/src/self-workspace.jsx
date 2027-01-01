import {mountRegion, attributeProps, textPart} from './react-root.js'
import {$, $$, button, input, select, check, empty, size, notice, makeID} from './ui.js'
import {open, notify} from './sheet.js'
import {t} from './i18n.js'
import {enumSelect} from './self-grant.js'
import {rowCard, waiting} from './self-list.js'
import {targetLabel, sourceName} from './self-editor.js'
import {request} from './localized-request.js'
import {bindOrder} from './batch-order.js'
import {
  taskHistory,
  starBatch,
  bulkEdit,
  importRules,
  exportRules,
  continueImport,
  canContinue,
  resetImports,
  batchHistory,
  correctPreview,
} from './self-bulk.js'

const fields = {
  name: '规则名称',
  port: '入口端口',
  target: '最终目标',
  status: '状态',
  usage: '入口用量',
  endpoints: '对外入口',
}
const defaults = () =>
  Object.keys(fields).map((id, i) => ({id, width: [180, 105, 230, 125, 140, 210][i], hidden: false}))
const perPage = 20
let local
function session(data) {
  if (!local || local.account !== data.account) {
    resetImports(data.account)
    local = {
      account: data.account,
      checked: new Set(),
      group: 'all',
      filter: 'all',
      kind: '',
      source: '',
      template: '',
      entry: '',
      mark: false,
      query: '',
      page: 0,
    }
  }
  return local
}
window.addEventListener('session-expired', () => {
  local = null
})
const directory = '/portal/selfservice/directory'
function scope(view) {
  return {
    account: view.account,
    query: view.query,
    group: view.group === 'all' ? '' : view.group,
    kind: view.kind,
    source: view.source,
    template: view.template,
    entry: view.entry,
    state: view.filter === 'all' ? '' : view.filter,
  }
}
export async function directoryPage(account) {
  const view = session({account})
  const data = await request(directory, {
    action: 'page',
    ...scope(view),
    page: view.page,
    size: perPage,
    ids: [...view.checked],
  })
  if (
    view.group.startsWith('g:') &&
    !data.groups?.some(g => 'g:' + g.name === view.group) &&
    local === view
  ) {
    view.group = 'all'
    return directoryPage(account)
  }
  return data
}
async function selected(data) {
  const state = session(data)
  const response = await request(directory, {action: 'fetch', account: data.account, ids: [...state.checked]})
  if (
    local !== state ||
    response.revision !== data.revision ||
    response.version !== data.version ||
    response.rules.some(r => r.readonly && !state.mark)
  )
    throw new Error(t('规则已经变化，请刷新。'))
  return response.rules
}
const groups = data => data.groups || []
const toolbarChoice = (label, name, entries, value) => (
  <label className="field">
    <span data-i18n="">{label}</span>
    <select name={name} defaultValue={value}>
      {entries.map(([k, title], index) => (
        <option key={index} value={k ?? ''}>
          {title}
        </option>
      ))}
    </select>
  </label>
)

export function workspace(data) {
  const view = session(data)
  view.page = data.page
  if (data.valid_ids) view.checked = new Set(data.valid_ids)
  const groupEntries = [
    ['all', t('全部')],
    ['ungrouped', t('未分组')],
    ...groups(data).map(g => ['g:' + g.name, g.name]),
  ]
  return (
    <section className="self-work">
      <div className="self-tools">
        {input('查找规则、目标或端口', 'self_search', view.query, {type: 'search', maxLength: '254'})}
        {toolbarChoice('个人分组', 'self_filter_group', groupEntries, view.group)}
        {enumSelect(
          '状态',
          'self_filter_state',
          [
            ['all', '全部'],
            ['on', '已启用'],
            ['off', '已停用'],
            ['protected', '只读规则'],
            ['star', '已收藏'],
          ],
          view.filter,
        )}
        {toolbarChoice(
          '规则类型',
          'self_kind',
          [
            ['', '全部'],
            ['self', '自助'],
            ['managed', '管理员代建'],
            ['subscription', '固定订阅'],
            ['metered', '按量线路'],
          ],
          view.kind,
        )}
        {toolbarChoice(
          '授权来源',
          'self_source',
          [['', '全部'], ...data.sources.map(v => [v.id, sourceName(v)])],
          view.source,
        )}
        {toolbarChoice(
          '模板',
          'self_template',
          [['', '全部'], ...new Map(data.sources.flatMap(s => s.templates.map(v => [v.id, v.label])))],
          view.template,
        )}
        {input('对外入口（精确匹配）', 'self_entry', view.entry, {maxLength: '300'})}
      </div>
      <div className="actions self-actions">
        {button('self-tasks', '后台任务', 'layers', 'small')}
        {button('self-mark', view.mark ? '返回规则操作' : '批量收藏', 'settings', 'small plain')}
        {button('self-folders', '管理分组', 'settings', 'small plain')}
        {button('self-layout', '显示与排序', 'settings', 'small plain')}
        {!waiting(data) && button('self-import', '导入', 'add', 'small plain')}
        {!waiting(data) && canContinue() && button('self-continue', '继续导入', 'next', 'small plain')}
        {data.batch && button('self-results', '上次批量结果', 'info', 'small plain')}
      </div>
      <div className="self-selection">
        <label className="check">
          <input type="checkbox" name="self_page" />
          <span data-i18n="">本页</span>
        </label>
        <span data-self-count=""></span>
        {!view.mark && button('self-select-all', '选择全部匹配项', '', 'small plain')}
        {view.mark && (
          <>
            {' '}
            {button('self-star', '加入收藏', '', 'small')}
            {button('self-unstar', '取消收藏', '', 'small')}
          </>
        )}
        {button('self-clear', '清空选择', '', 'small plain')}
        {!view.mark && !waiting(data) && button('self-assign', '调整分组', '', 'small')}
        {!view.mark && button('self-bulk', '批量操作', '', 'small')}
        {!view.mark && button('self-export', '导出', '', 'small')}
      </div>
      <small>清除筛选后可在分类内拖动序号，或点击序号移到任意页。收藏只改变个人目录。</small>
      <div data-self-view=""></div>
      <div className="self-pages" data-self-pages=""></div>
    </section>
  )
}

function cells(row, src, cols) {
  const checked = local.checked.has(row.id)
  const values = {
    name: (
      <button
        type="button"
        className="btn small plain"
        data-do="self-detail"
        data-id={row.id ?? ''}
        data-i18n-skip=""
      >
        {row.name}
      </button>
    ),
    target: row.business ? '由订阅管理' : targetLabel(row, src),
    port: row.port,
    status: t(
      row.disabled
        ? '已停用'
        : row.phase === 'confirmed'
          ? '已确认'
          : row.phase === 'restricted'
            ? '额度受限'
            : row.phase === 'expired'
              ? '授权已过期'
              : '状态未知',
    ),
    usage: row.business ? (
      '—'
    ) : (
      <>
        {' '}
        {size(row.usage.rx + row.usage.tx)} <small data-live-usage=""></small>
      </>
    ),
    endpoints: row.endpoints?.join(' · ') || '—',
  }
  return (
    <tr
      data-self-id={row.id ?? ''}
      {...attributeProps(row.live_allowed === true ? {'data-live-service': row.id ?? ''} : '')}
    >
      <td>{(!row.readonly || local.mark) && tick(row, checked)}</td>
      {cols.map((col, index) => (
        <td key={index} data-i18n-skip="">
          {values[col.id]}
        </td>
      ))}
    </tr>
  )
}
function tick(row, selected) {
  return (
    <input
      type="checkbox"
      data-self-tick={row.id ?? ''}
      aria-label={textPart(t('选择规则')) + ' ' + textPart(row.name)}
      defaultChecked={!!selected}
    />
  )
}

export function bindWorkspace(root, data) {
  const state = session(data),
    box = $('.self-work', root)
  const sources = new Map(data.sources.map(s => [s.id, s]))
  const eligible = r => state.mark || !r.readonly
  const $field = k => $('[name=' + k + ']', box)
  let page = [],
    turn = 0,
    timer
  function recount() {
    $('[data-self-count]', box).textContent =
      t('已选') + ' ' + state.checked.size + ' · ' + t('匹配') + ' ' + data.total
    const valid = page.filter(eligible)
    const count = valid.filter(r => state.checked.has(r.id)).length
    $field('self_page').checked = !!count && count === valid.length
    $field('self_page').indeterminate = !!count && count !== valid.length
    $field('self_page').disabled = !valid.length
    for (const op of ['assign', 'bulk', 'export', 'clear']) {
      const btn = $('[data-do=self-' + op + ']', box)
      if (btn) btn.disabled = !state.checked.size
    }
  }
  function render() {
    const n = Math.max(1, Math.ceil(data.total / perPage))
    page = data.rules
    const target = $('[data-self-view]', box)
    if (!page.length) {
      mountRegion(
        target,
        empty(
          'route',
          data.rules.length ? '没有匹配的规则' : '暂无规则',
          data.sources.some(s => s.valid)
            ? '选择授权来源和模板，再设置入口与最终目标。'
            : '请联系管理员分配资源。',
        ),
      )
    } else if (data.layout?.mode === 'list') {
      const cols = data.layout.columns.filter(c => !c.hidden)
      mountRegion(
        target,
        <div className="self-scroll">
          <table className="self-table">
            <thead>
              <tr>
                <th></th>
                {cols.map((col, index) => (
                  <th
                    key={index}
                    className={'self-width-' + textPart(Math.round(col.width / 20))}
                    data-i18n=""
                  >
                    {fields[col.id]}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>{page.map(row => cells(row, sources.get(row.source), cols))}</tbody>
          </table>
        </div>,
      )
    } else {
      mountRegion(
        target,
        <div className="self-rule-grid">
          {page.map(row =>
            rowCard(
              row,
              sources.get(row.source),
              false,
              waiting(data),
              !eligible(row) ? '' : tick(row, state.checked.has(row.id)),
            ),
          )}
        </div>,
      )
    }
    mountRegion(
      $('[data-self-pages]', box),
      n > 1 ? (
        <>
          {' '}
          {state.page > 0 && button('self-page', '上一页', 'back', 'small', String(state.page - 1))}
          <span>
            {state.page + 1}
            {' / '}
            {n}
          </span>
          {state.page + 1 < n && button('self-page', '下一页', 'next', 'small', String(state.page + 1))}
        </>
      ) : (
        ''
      ),
    )
    if (
      (data.layout?.sort || 'catalog') === 'catalog' &&
      !state.query &&
      state.filter === 'all' &&
      state.group === 'all' &&
      !state.source &&
      !state.template &&
      !state.entry
    ) {
      const prev = $('[data-do=self-page][data-id="' + (state.page - 1) + '"]', box)
      const next = $('[data-do=self-page][data-id="' + (state.page + 1) + '"]', box)
      if (prev) prev.dataset.position = state.page * perPage
      if (next) next.dataset.position = (state.page + 1) * perPage + 1
      bindOrder(
        box,
        $$('[data-self-id]', target),
        state.page * perPage,
        data.total,
        async (move, position) => {
          await request(directory, {action: 'move', ...scope(state), move, position, stamp: data.stamp})
          state.page = Math.floor((position - 1) / perPage)
          return load
        },
      )
    }
    recount()
  }
  async function load() {
    const token = ++turn
    const next = await directoryPage(data.account)
    if (!box.isConnected || local !== state || token !== turn) return
    if (next.revision !== data.revision || next.version !== data.version)
      throw new Error(t('规则已经变化，请刷新。'))
    Object.assign(data, next)
    state.page = data.page
    render()
  }
  const search = () => {
    clearTimeout(timer)
    turn++
    state.page = 0
    timer = setTimeout(() => {
      if (box.isConnected) load().catch(e => notify(e.message, true))
    }, 180)
  }
  for (const [field, key] of Object.entries({
    self_search: 'query',
    self_filter_group: 'group',
    self_filter_state: 'filter',
    self_kind: 'kind',
    self_template: 'template',
    self_source: 'source',
    self_entry: 'entry',
  })) {
    $field(field).oninput = event => {
      state[key] = event.target.value
      search()
    }
  }
  box.onchange = event => {
    if (event.target.matches('[data-self-tick]')) {
      const id = event.target.dataset.selfTick
      if (event.target.checked) state.checked.add(id)
      else state.checked.delete(id)
      recount()
    }
    if (event.target.name === 'self_page') {
      for (const r of page)
        if (eligible(r)) event.target.checked ? state.checked.add(r.id) : state.checked.delete(r.id)
      render()
    }
  }
  state.toPage = page => {
    state.page = page
    return load()
  }
  state.clear = () => {
    state.checked.clear()
    render()
  }
  state.all = async () => {
    const result = await request(directory, {...scope(state), action: 'select'})
    if (result.stamp !== data.stamp) throw new Error(t('规则已经变化，请刷新。'))
    for (const id of result.ids) state.checked.add(id)
    render()
  }
  render()
}

function editLayout(data, save) {
  const layout = data.layout || {mode: 'cards', sort: 'catalog', columns: defaults()}
  open({
    title: '显示与排序',
    apply: '保存布局',
    body: (
      <>
        {' '}
        <div className="fields">
          {enumSelect(
            '显示方式',
            'mode',
            [
              ['cards', '卡片'],
              ['list', '列表'],
            ],
            layout.mode,
          )}
          {enumSelect(
            '排序',
            'sort',
            [
              ['catalog', '分类手工排序'],
              ['port', '入口端口'],
              ['name', '规则名称'],
              ['usage', '入口用量'],
              ['phase', '状态'],
            ],
            layout.sort,
          )}
        </div>
        <small data-i18n="">列表可调整列顺序与宽度。点击名称查看详细信息。</small>
        <div className="self-columns">
          {layout.columns.map((c, index) => (
            <div key={index} className="self-column" data-column={c.id ?? ''}>
              <label className="check">
                <input
                  type="checkbox"
                  name={'col_' + textPart(c.id)}
                  defaultChecked={!!!c.hidden}
                  disabled={!!(c.id === 'name')}
                />
                <span data-i18n="">{fields[c.id]}</span>
              </label>
              {input('宽度（px）', 'width_' + c.id, c.width, {
                type: 'number',
                min: '80',
                max: '600',
                step: '5',
                required: true,
              })}
              <button className="btn small" type="button" data-shift="up">
                {t('上移')}
              </button>
              <button className="btn small" type="button" data-shift="down">
                {t('下移')}
              </button>
            </div>
          ))}
        </div>
      </>
    ),
    confirm: (d, form) =>
      save(data, {
        action: 'layout',
        key: makeID('view'),
        layout: {
          mode: d.get('mode'),
          sort: d.get('sort'),
          columns: $$('[data-column]', form).map(el => {
            const id = el.dataset.column
            return {id, width: Number(d.get('width_' + id)), hidden: id !== 'name' && !d.has('col_' + id)}
          }),
        },
      }),
  })
  $('#sheet .self-columns').onclick = event => {
    const btn = event.target.closest('[data-shift]')
    if (!btn) return
    const el = btn.closest('[data-column]')
    if (btn.dataset.shift === 'up') el.previousElementSibling?.before(el)
    else el.nextElementSibling?.after(el)
  }
}
function folders(data, save, op = 'create') {
  const items = groups(data)
  const choices = [['create', '新建分组']]
  if (items.length)
    choices.push(['rename', '重命名'], ['up', '上移'], ['down', '下移'], ['delete', '删除分组'])
  const request = makeID('grp')
  open({
    title: '管理分组',
    apply: '确认',
    body: (
      <>
        {' '}
        {enumSelect('操作', 'op', choices, op)}
        {select(
          '个人分组',
          'group',
          items.map(g => [g.id, g.name]),
          local.group,
        )}
        {input('分组名称', 'name', '', {maxLength: '60'})}
        {notice(t('删除分组仅解除归属，不会删除规则。'))}
      </>
    ),
    confirm: d =>
      save(data, {
        action: 'group',
        key: request,
        group: {op: d.get('op'), id: d.get('group') || undefined, name: d.get('name')?.trim()},
      }),
  })
  const field = n => $('#sheet [name=' + n + ']')
  const refresh = () => {
    const op = field('op').value
    field('name').disabled = field('name').closest('label').hidden = !['create', 'rename'].includes(op)
    field('group').disabled = field('group').closest('label').hidden = op === 'create'
    field('name').value = op === 'rename' ? items.find(g => g.id === field('group').value)?.name || '' : ''
  }
  field('op').onchange = field('group').onchange = refresh
  refresh()
}
async function assign(data, save) {
  if (!groups(data).length) return folders(data, save)
  const rules = (await selected(data)).map(r => r.id)
  const key = makeID('grp')
  open({
    title: t('调整分组') + ' · ' + rules.length,
    apply: '更新分组',
    body: (
      <>
        {' '}
        {enumSelect('操作', 'op', [
          ['add', '批量加入'],
          ['remove', '批量移出'],
          ['replace', '替换全部归属'],
        ])}
        {groups(data).map((g, index) => (
          <label key={g.id ?? index} className="check">
            <input type="checkbox" name="groups" defaultValue={g.id ?? ''} />
            <span data-i18n-skip="">{g.name}</span>
          </label>
        ))}
        {notice(t('替换时未选分组会将所选规则移入未分组。'))}
      </>
    ),
    confirm: d =>
      save(data, {action: 'group', key, group: {op: d.get('op'), rules, groups: d.getAll('groups')}}),
  })
}

export function workspaceActions(get, save, refresh) {
  return {
    'self-page': id => local.toPage(Number(id)),
    'self-select-all': () => local.all(),
    'self-clear': () => local.clear(),
    'self-folders': () => folders(get(), save),
    'self-assign': () => assign(get(), save),
    'self-layout': () => editLayout(get(), save),
    'self-import': () => importRules(get(), refresh),
    'self-continue': () => continueImport(get(), refresh),
    'self-tasks': () => taskHistory(get(), refresh),
    'self-mark': () => {
      local.checked.clear()
      local.mark = !local.mark
      return refresh()
    },
    'self-star': async () => starBatch(get(), await selected(get()), 'star', refresh),
    'self-unstar': async () => starBatch(get(), await selected(get()), 'unstar', refresh),
    'self-bulk': async () => bulkEdit(get(), await selected(get()), refresh),
    'self-review-failures': correctPreview,
    'self-results': () => batchHistory(get(), refresh),
    'self-export': async () => exportRules(get(), await selected(get())),
    'self-detail': id => {
      const data = get(),
        row = data.rules.find(r => r.id === id)
      if (!row) throw new Error(t('规则已经变化，请刷新。'))
      open({
        title: '规则详情',
        body: rowCard(
          row,
          data.sources.find(s => s.id === row.source),
          false,
          true,
        ),
      })
    },
  }
}
