import {mountRegion, emptyRegion, appendRegion} from './react-root.js'
import {$, $$, button, tool, tabs, title, empty, input, select, options, makeID, notice, size} from './ui.js'
import {
  ui,
  vendorInventory,
  catalog,
  request,
  node,
  nodeStatus,
  isoDay,
  usageSum,
  strategyNames,
} from './state.js'
import {open} from './sheet.js'
import {catalogRows} from './route-pages.js'
import {preview, edit} from './changes.js'
import {editPath} from './editor.js'
import {
  groupByID,
  nodeLabel,
  pathText,
  templatePreview,
  memberFields,
  updateMember,
  readMember,
  updateRow,
  changePath,
  validatePath,
} from './group-paths.js'

import {gateActions} from './entry-gates.js'
const kinds = {entry_groups: '入口组', exit_groups: '出口组'}
let kind = 'entry_groups'
const entryKind = () => kind === 'entry_groups'
const reference = () => (entryKind() ? 'entry_group' : 'exit_group')
const groups = () => catalog()[kind] || []
const related = (id, c = catalog()) => c.templates.filter(t => t[reference()] === id)
const limit = () => (entryKind() ? 1000 : 8)

function references(id, c = catalog()) {
  const templates = related(id, c)
  const ids = new Set(templates.map(t => t.id))
  const services = c.services.filter(s => ids.has(s.template_id))
  return {templates, services}
}

// Entry counters belong to one service. An exit listener can be shared by
// several routes, so count the same reading at most once per group.
function usageIndex() {
  const byTemplate = new Map(catalog().templates.map(t => [t.id, t[reference()]]))
  const byService = new Map(catalog().services.map(s => [s.id, byTemplate.get(s.template_id)]))
  const byListener = new Map()
  const result = new Map(groups().map(g => [g.id, {members: new Set(g.nodes), rows: []}]))
  if (!entryKind()) {
    for (const r of ui.state.plan.routes) {
      const id = byService.get(r.service_id)
      if (!id) continue
      for (const path of [r, ...(r.relay_paths || [])])
        for (const exit of path.exits || []) {
          if (exit.mapping) continue
          if (!byListener.has(exit.listener_id)) byListener.set(exit.listener_id, new Set())
          byListener.get(exit.listener_id).add(id)
        }
    }
  }
  const month = isoDay(Date.now()).slice(0, 7)
  const role = entryKind() ? 'entry' : 'transit'
  for (const row of ui.state.usage) {
    if (row.role !== role || !row.day.startsWith(month)) continue
    const ids = entryKind() ? [byService.get(row.service_id)] : byListener.get(row.listener_id) || []
    for (const id of ids) {
      const group = result.get(id)
      if (group?.members.has(row.node_id)) group.rows.push(row)
    }
  }
  return result
}

function usageText(rows) {
  const sum = usageSum(rows)
  return sum.count ? (sum.missing ? '≥ ' : '') + size(sum.total) : '未采集'
}
function usageNote() {
  return entryKind()
    ? '本月入口用量按当前成员和关联线路统计。统计周期为 UTC 自然月，≥ 表示上报有缺口。'
    : '仅统计自管出口监听，共享监听请勿跨组相加。商家池估算见节点调度额度。'
}

function view() {
  const nodes = catalog().nodes
  const usage = usageIndex()
  const online = new Set(ui.state.nodes.filter(n => n.online).map(n => n.id))
  const add = nodes.length
    ? button('group-new', '新建' + kinds[kind], 'add', 'primary')
    : button('new-nodes', '接入节点', 'add', 'primary')
  const counts = Object.fromEntries(
    Object.entries(kinds).map(([key, label]) => [key, label + ' ' + (catalog()[key]?.length || 0)]),
  )
  const hint = entryKind()
    ? '多个模板可引用同一组入口，各自设置新增成员路径。'
    : '内置转发可混用自管出口与商家端口池。按顺序设置主备。'
  return (
    <>
      {' '}
      {title(
        '入口与出口组',
        '统一维护成员和顺序。预览时核对受影响的模板和线路。',
        groups().length > 0 && add,
      )}
      <section className="surface block group-list">
        <div className="between">
          {tabs('group-kind', counts, kind, '分组类型')}
          <small>{hint}</small>
        </div>
        {!groups().length ? (
          empty('layers', '暂无' + kinds[kind], nodes.length ? hint : '请先接入节点。', add)
        ) : (
          <>
            {' '}
            {catalogRows(kind, groups(), g => {
              const {templates, services} = references(g.id)
              const count = g.nodes.filter(id => online.has(id)).length,
                pools = g.nodes.filter(id => id.startsWith('@')).length
              return (
                <div className="group-line">
                  <button type="button" className="group-info" data-do="group-show" data-id={g.id ?? ''}>
                    <span>
                      <strong>{g.name}</strong>
                      <small>
                        {g.nodes.slice(0, 3).map(nodeLabel).join(' → ')}
                        {g.nodes.length > 3 ? ' …' : ''}
                      </small>
                    </span>
                    <span>
                      {count}
                      {' / '}
                      {g.nodes.length - pools}
                      {' 在线'}
                      {pools > 0 && <small>{pools} 个商家池</small>}
                      <small>
                        {templates.length}
                        {' 个模板 · '}
                        {services.length}
                        {' 条线路'}
                      </small>
                    </span>
                    <span>
                      {usageText(usage.get(g.id).rows)}
                      <small>{entryKind() ? '本月入口用量' : '本月出口监听'}</small>
                    </span>
                  </button>
                  <div className="actions">
                    {entryKind() && !ui.state.staff && tool('entry-gates', '入口组运行状态', 'pulse', g.id)}
                    {button('group-show', '查看引用', 'link', 'small', g.id)}
                    {tool('group-reuse', '用此组新建模板', 'add', g.id)}
                    {tool('group-edit', '编辑' + kinds[kind], 'edit', g.id)}
                    {tool('group-delete', '删除' + kinds[kind], 'trash', g.id, 'red')}
                  </div>
                </div>
              )
            })}
            <small>{usageNote()}</small>
          </>
        )}
      </section>
    </>
  )
}

function refList(group, editable = false, c = catalog()) {
  const {templates, services} = references(group.id, c)
  return (
    <div className="group-refs">
      <h3>
        {templates.length}
        {' 个模板 · '}
        {services.length}
        {' 条线路'}
      </h3>
      {templates.map((t, index) => (
        <div key={t.id ?? index} className="group-ref">
          <div className="between">
            <strong>{t.name}</strong>
            {editable && button('edit-templates', '编辑模板', 'edit', 'plain small', t.id)}
          </div>
          <small>
            {entryKind()
              ? t.group_path
                ? '新增成员 → ' + pathText(t.group_path, t.policy)
                : '新增成员需逐一指定路径'
              : strategyNames[t.policy?.strategy]}
          </small>
          <div>
            {services
              .filter(s => s.template_id === t.id)
              .map(s => s.name + (s.disabled ? '（停用）' : ''))
              .join('、') || '暂无关联线路'}
          </div>
        </div>
      ))}
    </div>
  )
}

async function show(id) {
  const g = groupByID(kind, id)
  const {rows} = usageIndex().get(id)
  open({
    title: g.name,
    body: (
      <>
        {' '}
        <strong>
          {kinds[kind]}
          {' · '}
          {g.nodes.length}
          {' 个成员 · '}
          {usageText(rows)}
        </strong>
        <div>
          {g.nodes.map((member, i) => (
            <div key={i} className="group-node">
              <span>{i + 1}</span>
              <span>
                {nodeLabel(member)}
                {!member.startsWith('@') && (
                  <small>{usageText(rows.filter(r => r.node_id === member))}</small>
                )}
              </span>
              {member.startsWith('@') ? '商家端口池' : nodeStatus(node(member))}
            </div>
          ))}
        </div>
        <small>{usageNote()}</small>
        {refList(g, true)}
        {entryKind() && <div id="group-dns">正在核对动态 DNS 引用…</div>}
        <div className="inline">
          {button('group-reuse', '用此组新建模板', 'add', 'primary', id)}
          {button('group-edit', '编辑成员', 'edit', '', id)}
        </div>
      </>
    ),
  })
  const box = $('#group-dns')
  if (!box) return
  if (ui.state.disabled_pages?.includes('dns')) {
    box.remove()
    return
  }
  try {
    const data = await request('/dns')
    if (!box.isConnected) return
    const rules = (data.rules || []).map(v => v.rule).filter(r => r.entry_group === id)
    mountRegion(
      box,
      <>
        {' '}
        <h3>
          {'动态 DNS · '}
          {rules.length}
          {' 条记录'}
        </h3>
        {rules.map((r, index) => (
          <p key={index}>
            {r.name === '@' ? '' : r.name + '.'}
            {r.zone}
            {' · '}
            {r.family}
          </p>
        ))}
      </>,
    )
  } catch (err) {
    if (err.status === 401) throw err
    if (err.status === 404) {
      box.remove()
      return
    }
    box.textContent = '动态 DNS 引用未能读取，请在动态 DNS 页面核对。'
  }
}

function diff(group, previous, c) {
  const before = previous?.nodes || []
  const removed = before.filter(id => !group.nodes.includes(id))
  const added = group.nodes.filter(id => !before.includes(id))
  const templates = related(group.id, c)
  return (
    <>
      {' '}
      <div className="group-review">
        {previous && (
          <small>
            {'原顺序 · '}
            {before.map(nodeLabel).join(' → ')}
          </small>
        )}
        <strong>
          {'生效顺序 · '}
          {group.nodes.map(nodeLabel).join(' → ')}
        </strong>
        {added.length > 0 && (
          <div>
            {'新增 · '}
            {added.map(nodeLabel).join('、')}
          </div>
        )}
        {removed.length > 0 &&
          notice('移除 ' + removed.map(nodeLabel).join('、') + '，所有引用模板将同步更新。', 'warn')}
        {entryKind() && previous && notice('如已绑定动态 DNS，成员和优先级也会同步变化。')}
      </div>
      {refList(group, false, c)}
      {templates.map((t, index) => (
        <details key={t.id ?? index} className="fold">
          <summary>
            {t.name}
            {' · 生效路径'}
          </summary>
          {templatePreview(
            t,
            c,
            catalog().templates.find(x => x.id === t.id),
          )}
        </details>
      ))}
    </>
  )
}

function editGroup(id) {
  const previous = groupByID(kind, id)
  const selected = [...(previous?.nodes || [])]
  const templates = previous ? related(id) : []
  const label = (previous ? '编辑' : '新建') + kinds[kind]
  const entryTemplates = entryKind() ? templates : []
  const pending = new Map()
  open({
    title: label,
    apply: '预览变更',
    body: (
      <>
        {' '}
        {input('名称', 'name', previous?.name, {required: true, maxLength: '128'})}
        {select('添加成员', 'group_node', [])}
        <small>
          {entryKind()
            ? '选择 1 至 1000 个节点，动态 DNS 按此顺序选取入口。'
            : '按优先级选择 1 至 8 个出口，反向隧道限 1 个，多出口策略至少 2 个。'}
        </small>
        <div id="group-order"></div>
        {previous && refList(previous)}
        <div id="group-required"></div>
      </>
    ),
    confirm: async data => {
      const name = data.get('name').trim()
      if (!name || !selected.length || selected.length > limit())
        throw new Error('请输入名称并选择 1 至 ' + limit() + ' 个成员。')
      const draft = structuredClone(catalog())
      const item = {...previous, id: id || makeID(entryKind() ? 'g' : 'x'), name, nodes: [...selected]}
      draft[kind] ??= []
      if (previous) draft[kind][draft[kind].findIndex(g => g.id === id)] = item
      else draft[kind].push(item)
      for (const t of related(item.id, draft)) {
        if (entryKind()) {
          const existing = new Map(t.paths.map(p => [p.entry, p]))
          t.paths = []
          for (const entry of selected) {
            const path = existing.get(entry) || readMember(pending.get(t.id).get(entry))
            if (!path && !t.group_path)
              throw new Error('请为「' + t.name + '」的新增入口 ' + nodeLabel(entry) + ' 指定路径。')
            validatePath({...(path || t.group_path), entry}, t.driver, t.policy)
            if (path) t.paths.push(path)
          }
        } else {
          if (t.policy.strategy === 'reverse' ? selected.length !== 1 : selected.length < 2)
            throw new Error('出口数量与模板「' + t.name + '」的策略不符。')
          t.policy.exits = [...selected]
        }
      }
      await preview({kind, item, draft, label, groupSummary: diff(item, previous, draft)})
    },
  })
  const choices = entryKind()
    ? catalog().nodes
    : [
        ...catalog().nodes,
        ...vendorInventory().pools.map(p => ({...p, address: '空闲 ' + p.free + ' / ' + p.total})),
      ]
  const picker = $('#sheet [name=group_node]')
  const order = $('#group-order')
  const missing = $('#group-required')
  function draw() {
    const used = new Set(selected)
    mountRegion(
      picker,
      options(
        [
          ['', '选择节点 · 已选 ' + selected.length + ' / ' + limit()],
          ...choices.filter(n => !used.has(n.id)).map(n => [n.id, (n.name || n.id) + ' · ' + n.address]),
        ],
        '',
      ),
    )
    picker.disabled = used.size >= Math.min(limit(), choices.length)
    mountRegion(
      order,
      selected.map((member, i) => (
        <div key={i} className="group-node">
          <span>{i + 1}</span>
          <span>{nodeLabel(member)}</span>
          <div className="actions">
            {i > 0 && tool('group-up', '上移', 'up', i)}
            {i + 1 < selected.length && tool('group-down', '下移', 'down', i)}
            {tool('group-drop', '移除成员', 'close', i, 'red')}
          </div>
        </div>
      )),
    )
    emptyRegion(missing)
    for (const t of entryTemplates) {
      if (!pending.has(t.id)) pending.set(t.id, new Map())
      const rows = pending.get(t.id)
      const fresh = selected.filter(entry => !t.paths.some(p => p.entry === entry))
      if (!fresh.length) continue
      appendRegion(
        missing,
        <h3>
          {t.name}
          {' · 新入口路径'}
        </h3>,
      )
      for (const entry of fresh) {
        if (!rows.has(entry)) {
          appendRegion(missing, memberFields(entry))
          const el = missing.lastElementChild
          rows.set(entry, el)
          function update() {
            updateMember(el, t.group_path, t.policy)
            const row = $('.path-row', el)
            if (row) updateRow(row, t.driver, t.policy?.strategy)
          }
          el.onchange = update
          el.onclick = event => {
            const button = event.target.closest('button[data-do]')
            if (!button) return
            event.stopPropagation()
            changePath(button.dataset.do, button)
            update()
          }
          update()
        } else missing.append(rows.get(entry))
      }
    }
  }
  picker.onchange = () => {
    if (picker.value && !selected.includes(picker.value)) selected.push(picker.value)
    draw()
  }
  order.onclick = event => {
    const button = event.target.closest('button[data-do]')
    if (!button) return
    const i = Number(button.dataset.id)
    const [member] = selected.splice(i, 1)
    if (button.dataset.do === 'group-up') selected.splice(i - 1, 0, member)
    if (button.dataset.do === 'group-down') selected.splice(i + 1, 0, member)
    draw()
    if (button.dataset.do === 'group-drop') picker.focus()
    else $('.actions button', order.children[selected.indexOf(member)])?.focus()
  }
  draw()
}

function remove(id) {
  const item = groupByID(kind, id)
  if (related(id).length) {
    open({
      title: '请先解除模板引用',
      body: (
        <>
          {' '}
          {notice('编辑下列模板，改为手动选择或引用其他组。', 'warn')}
          {refList(item, true)}
        </>
      ),
    })
    return
  }
  const draft = structuredClone(catalog())
  draft[kind] = draft[kind].filter(g => g.id !== id)
  return preview({
    draft,
    kind,
    item,
    remove: true,
    typeLabel: kinds[kind],
    label: '删除' + kinds[kind],
    groupSummary: (
      <p>
        {'组内节点将保留 · '}
        {item.nodes.map(nodeLabel).join('、')}
      </p>
    ),
  })
}

export default {
  id: 'groups',
  label: '入口与出口组',
  icon: 'layers',
  group: '网络资源',
  view,
  actions: {
    ...gateActions,
    'group-kind': key => {
      kind = key
      ui.redraw()
    },
    'group-new': () => editGroup(),
    'group-edit': editGroup,
    'group-delete': remove,
    'group-show': show,
    'group-reuse': id =>
      edit(
        'templates',
        '',
        false,
        '',
        entryKind()
          ? {entry_group: id}
          : {
              exit_group: id,
              driver: groupByID(kind, id).nodes.some(x => x.startsWith('@')) ? 'native' : 'gost',
            },
      ),
    'add-candidate': (_, el) => editPath('add-candidate', el),
    'drop-candidate': (_, el) => editPath('drop-candidate', el),
  },
}
