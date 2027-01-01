import {mountRegion, appendRegion, attributeProps} from './react-root.js'
import {$, $$, button, tool, options, select, notice} from './ui.js'
import {catalog, name, strategyNames, ui} from './state.js'

export const privateGOST = mode => mode === 'tcp' || mode === 'mux-tcp'
export const privateGOSTNote =
  '只允许入口直达自管出口。WireGuard 负责节点间加密和身份验证，不叠加 TLS。双方须在本机为同一端口配置 gost_tcp。'

export const groupByID = (kind, id, c = catalog()) => (c[kind] || []).find(g => g.id === id)
export const nodeLabel = id => name('nodes', id) || '待选择'

export function expandedPaths(t, c = catalog()) {
  if (!t.entry_group) return t.paths || []
  const paths = new Map((t.paths || []).map(p => [p.entry, p]))
  const group = groupByID('entry_groups', t.entry_group, c)
  return (group?.nodes || []).map(entry => paths.get(entry) || {...t.group_path, entry})
}

function combinations(path) {
  return (path.hop_candidates || []).reduce((n, ids) => n * (1 + (ids?.length || 0)), 1)
}

// A path is ordered. Alternatives have priority only inside their own layer.
export function pathText(p, policy) {
  const parts = (p.hops || []).map((id, i) => {
    const ids = p.hop_candidates?.[i]
    return nodeLabel(id) + (ids?.length ? '（备选 ' + ids.map(nodeLabel).join('、') + '）' : '')
  })
  if (p.mapping) parts.push('映射 ' + name('mappings', p.mapping))
  parts.push(policy ? '策略出口' : '落地')
  const count = combinations(p)
  return parts.join(' → ') + (count > 1 ? ' · 含主路共 ' + count + ' 条' : '')
}

export function templatePreview(t, c, prior) {
  const entry = groupByID('entry_groups', t.entry_group, c)
  const exit = groupByID('exit_groups', t.exit_group, c)
  const paths = expandedPaths(t, c)
  const before = new Set((prior?.paths || []).map(p => p.entry))
  const now = new Set(paths.map(p => p.entry))
  const removed = [...before].filter(id => !now.has(id))
  const strategy = t.policy?.strategy
  const wg = t.driver === 'gost' && privateGOST(t.carrier)
  const peers = wg
    ? new Set([
        ...paths.flatMap(p => [p.entry, ...(p.hops || [])]),
        ...(exit?.nodes || t.policy?.exits || []),
      ])
    : []
  const missing = [...peers].filter(id => {
    const n = ui.state.nodes.find(n => n.id === id)
    return (
      !n?.online ||
      !['gost-relay', 'gost-carrier-v1', 'wireguard-v1', 'gost-wg-tcp-v1'].every(f => n.drivers?.includes(f))
    )
  })
  return (
    <div className="group-review">
      <strong>
        {entry ? '入口组「' + entry.name + '」' : '手动入口'}
        {' · '}
        {paths.length}
        {' 个入口'}
      </strong>
      {t.driver === 'gost' && (strategy || paths.some(p => p.hops?.length)) && (
        <small>
          <span data-i18n="">GOST 承载</span>
          {' · '}
          {t.carrier && t.carrier !== 'tls' ? t.carrier : <span data-i18n="">TLS 1.3（默认）</span>}
          {wg && ' · WireGuard ' + t.wireguard}
        </small>
      )}
      {wg && <small data-i18n="">{privateGOSTNote}</small>}
      {missing.length > 0 &&
        notice(
          <>
            {' '}
            <span data-i18n="">节点离线或未上报 gost-wg-tcp-v1</span>
            {' · '}
            {missing.map(nodeLabel).join('、')}
          </>,
          'warn',
        )}
      {t.driver === 'native' && strategy && (
        <small data-i18n>内置多出口直转，不增加 TLS 封装。请确认前置和所有出口均已升级。</small>
      )}
      {prior?.entry_group && !entry && <small>解除入口组引用，以本次路径为准。</small>}
      {removed.length > 0 && notice('将移除入口 ' + removed.map(nodeLabel).join('、'), 'warn')}
      {entry && (
        <small>
          {'新增成员 · '}
          {t.group_path ? pathText(t.group_path, t.policy) : '需逐一指定路径'}
        </small>
      )}
      {paths.map((p, index) => (
        <div key={index}>
          <b>
            {prior && !before.has(p.entry) ? '新增 · ' : ''}
            {nodeLabel(p.entry)}
          </b>
          {' → '}
          {pathText(p, t.policy)}
        </div>
      ))}
      {prior?.exit_group && !exit && <small>解除出口组引用</small>}
      {strategy && (
        <div>
          {exit ? '出口组「' + exit.name + '」' : '手动出口'}
          {' · '}
          {strategyNames[strategy] || strategy}
          <br />
          {(exit?.nodes || t.policy.exits).map(nodeLabel).join(' → ')}
        </div>
      )}
      {!strategy && (
        <small>
          {'固定出口 · '}
          {paths.some(p => combinations(p) > 1) ? '只在已指定的中转之间尝试备用路径。' : '不自动切换路径。'}
        </small>
      )}
    </div>
  )
}

export function validatePath(p, driver, policy) {
  const hops = p.hops || [],
    groups = p.hop_candidates || []
  const fail = text => {
    throw new Error((p.entry ? nodeLabel(p.entry) : '新增成员默认路径') + ' · ' + text)
  }
  if (hops.length > 8 || groups.length > hops.length) fail('最多 8 层，备选必须对应已有中转。')
  if (policy && driver === 'native' && hops.length) fail('内置多出口要求前置直达各出口，请移除中转。')
  if (policy && p.mapping) fail('出口策略不能与商家映射混用。')
  if (policy?.strategy === 'reverse' && hops.length) fail('反向隧道不能添加中转。')
  if (combinations(p) > 8) fail('中转组合超过 8 条，请减少备选。')
  const seen = new Set(policy?.exits)
  if (p.entry && seen.has(p.entry)) fail('入口不能同时作为策略出口。')
  if (p.entry) seen.add(p.entry)
  hops.forEach((id, i) => {
    const choices = groups[i] || []
    if (choices.length && driver !== 'gost') fail('中转候选仅支持正向 GOST 隧道。')
    if (choices.length && !policy && i === hops.length - 1)
      fail('固定出口不能设备选，请移除备选或选择多出口策略。')
    for (const next of [id, ...choices]) {
      if (!next) fail('请补全第 ' + (i + 1) + ' 级的节点。')
      if (seen.has(next))
        fail('第 ' + (i + 1) + ' 级节点 ' + nodeLabel(next) + ' 重复，会与入口、其他中转或出口冲突。')
      seen.add(next)
    }
  })
}

function nodeOptions(chosen) {
  const online = new Set(ui.state.nodes.filter(n => n.online).map(n => n.id))
  return options(
    [
      ['', '选择节点'],
      ...catalog().nodes.map(n => [
        n.id,
        (n.name || n.id) + ' · ' + n.address + (online.has(n.id) ? '' : '（未连接）'),
      ]),
    ],
    chosen,
  )
}
function candidateRow(chosen) {
  return (
    <div className="group-candidate">
      <select name="hop_candidate" aria-label="备选中转" required>
        {nodeOptions(chosen)}
      </select>
      {tool('drop-candidate', '移除备选中转', 'close')}
    </div>
  )
}
function hopRow(chosen, ids = []) {
  return (
    <div className="hop-row">
      <div className="group-hop">
        <div className="group-primary">
          <label className="field">
            <span className="group-depth">中转</span>
            <select name="hop" aria-label="中转节点" required>
              {nodeOptions(chosen)}
            </select>
          </label>
          {tool('remove-hop', '移除中转', 'close')}
        </div>
        <div className="group-candidates">{ids?.map(candidateRow)}</div>
        {button('add-candidate', '添加备选中转', 'add', 'small plain')}
      </div>
    </div>
  )
}

function pathRow(p = {}, manual = false) {
  const entries = catalog().nodes
  const mappings = catalog()
    .mappings.filter(m => !m.pool)
    .map(m => [m.id, m.name + ' · ' + m.endpoint + (m.confirmed ? '' : '（未核对）')])
  return (
    <div className="path-row">
      {manual && (
        <div className="path-entry">
          <label className="field">
            <span>入口</span>
            <select name="entry" required>
              {nodeOptions(p.entry || (entries.length === 1 && entries[0].id))}
            </select>
          </label>
          {tool('remove-path', '移除此入口', 'trash', '', 'red')}
        </div>
      )}
      <div className="hops">{p.hops?.map((id, i) => hopRow(id, p.hop_candidates?.[i]))}</div>
      <div className="path-options">
        {button('add-hop', '添加中转', 'add', 'plain small')}
        {mappings.length > 0 && (
          <select aria-label="末端商家映射" name="mapping">
            {options([['', '不使用商家映射'], ...mappings], p.mapping || '')}
          </select>
        )}
      </div>
      <small className="group-hint"></small>
    </div>
  )
}

function readRow(row) {
  const nodes = $$('.hop-row', row)
  const candidates = nodes.map(n => $$('[name=hop_candidate]', n).map(e => e.value))
  // Keep empty slots before a later candidate. Empty trailing slots are optional.
  while (candidates.length && !candidates.at(-1).length) candidates.pop()
  return {
    hops: nodes.map(n => $('[name=hop]', n).value),
    mapping: $('[name=mapping]', row)?.value || '',
    ...(candidates.length && {hop_candidates: candidates}),
  }
}

// Materialized paths from the controller are explicit overrides, even when
// identical to today's default. Only render node pickers on demand for large groups.
export function memberFields(entry, path, policy) {
  return (
    <div
      className="group-member"
      data-entry={entry ?? ''}
      data-path={(path ? JSON.stringify(path) : '') ?? ''}
    >
      {select(
        nodeLabel(entry),
        'member_mode',
        [...(path ? [['keep', '保留当前路径']] : []), ['', '使用默认路径'], ['custom', '单独指定路径']],
        path ? 'keep' : '',
      )}
      <small className="member-caption">{path && pathText(path, policy)}</small>
      <fieldset className="member-path" disabled hidden></fieldset>
    </div>
  )
}
export function updateMember(el, defaultPath, policy) {
  const mode = $('[name=member_mode]', el)
  const edit = $('.member-path', el)
  const original = el.dataset.path && JSON.parse(el.dataset.path)
  mode.querySelector('[value=""]').textContent = defaultPath ? '使用默认路径' : '请选择路径'
  if (mode.value === 'custom' && !edit.childElementCount)
    mountRegion(edit, pathRow(original || defaultPath || {}))
  edit.disabled = edit.hidden = mode.value !== 'custom'
  const caption = $('.member-caption', el)
  const saved = mode.value === 'keep' ? original : defaultPath
  caption.hidden = !edit.hidden || !saved
  if (!caption.hidden) caption.textContent = pathText(saved, policy)
}
export function readMember(el) {
  const entry = el.dataset.entry
  switch ($('[name=member_mode]', el).value) {
    case 'keep':
      return JSON.parse(el.dataset.path)
    case 'custom':
      return {...readRow($('.path-row', el)), entry}
  }
}

function manualFields(paths) {
  return (
    <>
      {' '}
      <div className="paths">{(paths.length ? paths : [{}]).map(p => pathRow(p, true))}</div>
      <div>{button('add-path', '添加入口', 'add', 'small')}</div>
    </>
  )
}
function groupedFields(group, paths, groupPath, policy) {
  const saved = new Map(paths.map(p => [p.entry, p]))
  const members = new Set(group.nodes)
  const outside = paths.filter(p => p.entry && !members.has(p.entry))
  return (
    <>
      {' '}
      {outside.length > 0 &&
        notice(
          '本次将移除组外入口 ' + outside.map(p => nodeLabel(p.entry)).join('、') + '。请在预览中核对。',
          'warn',
        )}
      {select(
        '新增成员的默认路径',
        'group_default',
        [
          ['', '不设置，逐一指定'],
          ['path', '使用下方路径'],
        ],
        groupPath ? 'path' : '',
      )}
      <fieldset
        className="group-default"
        {...attributeProps(groupPath ? '' : {hidden: true, disabled: true})}
      >
        {groupPath && pathRow(groupPath)}
      </fieldset>
      <small>默认路径仅用于未单独指定的成员。保存后每个入口都有独立路径，之后修改默认值不会覆盖它们。</small>
      <div className="group-overrides">{group.nodes.map(id => memberFields(id, saved.get(id), policy))}</div>
    </>
  )
}
export function pathFields(t) {
  const groups = catalog().entry_groups || []
  const group = groupByID('entry_groups', t.entry_group)
  const paths = t.paths || []
  return (
    <div className="group-routing">
      {groups.length > 0 &&
        select(
          '入口组',
          'entry_group',
          [['', '手动选择入口'], ...groups.map(g => [g.id, g.name + ' · ' + g.nodes.length + ' 个入口'])],
          t.entry_group || '',
        )}
      <div className="group-paths" data-group={(t.entry_group || '') ?? ''}>
        {group ? groupedFields(group, paths, t.group_path, t.policy) : manualFields(paths)}
      </div>
    </div>
  )
}

function collect(box) {
  if (!box.dataset.group)
    return {
      paths: $$('.path-row', box).map(row => ({entry: $('[name=entry]', row).value, ...readRow(row)})),
      entry_group: undefined,
      group_path: undefined,
    }
  return {
    paths: $$('.group-member', box).map(readMember).filter(Boolean),
    entry_group: box.dataset.group,
    group_path: $('[name=group_default]', box).value
      ? readRow($('.group-default .path-row', box))
      : undefined,
  }
}

export function readPaths(form, driver, policy) {
  const result = collect($('.group-paths', form))
  const {paths, entry_group, group_path} = result
  if (group_path) validatePath(group_path, driver, policy)
  if (entry_group && !group_path) {
    const known = new Set(paths.map(p => p.entry))
    const missing = groupByID('entry_groups', entry_group).nodes.filter(id => !known.has(id))
    if (missing.length)
      throw new Error('请为 ' + missing.map(nodeLabel).join('、') + ' 逐一指定路径，或设置默认路径。')
  }
  const expanded = expandedPaths(result)
  if (!expanded.length) throw new Error('请至少保留一个入口。')
  if (new Set(expanded.map(p => p.entry)).size !== expanded.length)
    throw new Error('同一个入口只能选择一次。')
  for (const p of expanded) validatePath(p, driver, policy)
  return result
}

export function updateRow(row, driver, strategy, carrier) {
  const hops = $$('.hop-row', row)
  const add = $('[data-do=add-hop]', row)
  const forward = driver === 'gost' && strategy !== 'reverse'
  const wg = forward && privateGOST(carrier)
  add.disabled =
    hops.length >= Math.min(8, catalog().nodes.length - 1) ||
    strategy === 'reverse' ||
    (driver === 'native' && !!strategy) ||
    (wg && (!!strategy || hops.length > 0))
  let invalid = false
  hops.forEach((hop, i) => {
    const fixed = forward && !strategy && i === hops.length - 1
    const count = $$('.group-candidate', hop).length
    const button = $('[data-do=add-candidate]', hop)
    button.hidden = !forward || fixed || wg
    button.disabled = count >= 7
    invalid ||= button.hidden && count > 0
    $('.group-depth', hop).textContent = '第 ' + (i + 1) + ' 级 · ' + (fixed ? '固定出口' : '中转')
    $$('[name=hop_candidate]', hop).forEach((el, j) =>
      el.setAttribute('aria-label', '第 ' + (i + 1) + ' 级备选 ' + (j + 1)),
    )
  })
  const hint = $('.group-hint', row)
  hint.toggleAttribute('data-i18n', wg)
  if (wg) {
    invalid ||= hops.length > (strategy ? 0 : 1) || !!$('[name=mapping]', row)?.value
    hint.classList.toggle('warn', invalid)
    hint.textContent = invalid
      ? 'WireGuard 专用 TCP 仅支持入口直达自管出口，请移除中间层、备选中转和商家映射。'
      : '每个入口在各出口独占一个 WireGuard 内层 TCP 端口。'
    return
  }
  const count = combinations(readRow(row))
  hint.classList.toggle('warn', invalid || count > 8)
  hint.textContent = invalid
    ? '仅正向 GOST 中转可设备选。请移除不适用的备选。'
    : count > 1
      ? '含主路共 ' + count + ' 条组合，最多 8 条。建连失败时先尝试下游备选。'
      : forward && !strategy && hops.length
        ? '末级为固定出口，需要备选中转时请先添加下一跳。'
        : hops.length
          ? '当前中转固定，不自动切换。'
          : strategy
            ? '直连策略出口。'
            : '无自管中转。'
}

export function updatePaths(form, driver, strategy) {
  const box = $('.group-paths', form)
  const id = form.elements.entry_group?.value || ''
  if (box.dataset.group !== id) {
    const previous = collect(box)
    const next = groupByID('entry_groups', id)
    const paths = previous.group_path ? expandedPaths(previous) : previous.paths
    mountRegion(box, next ? groupedFields(next, paths, previous.group_path, strategy) : manualFields(paths))
    box.dataset.group = id
  }
  if (id) {
    const field = $('.group-default', box)
    field.disabled = field.hidden = !form.elements.group_default.value
    if (!field.hidden && !field.childElementCount) mountRegion(field, pathRow())
    const defaultPath = field.hidden ? null : readRow($('.path-row', field))
    for (const el of $$('.group-member', box)) updateMember(el, defaultPath, strategy)
  } else {
    const rows = $$('.path-row', box)
    $('[data-do=add-path]', box).disabled = rows.length >= catalog().nodes.length
    for (const row of rows) $('[data-do=remove-path]', row).hidden = rows.length <= 1
  }
  for (const row of $$('.path-row', box)) updateRow(row, driver, strategy, form.elements.carrier?.value)
}

export function changePath(action, el) {
  const form = el.closest('form')
  if (action === 'add-path') {
    const used = new Set($$('[name=entry]', form).map(s => s.value))
    const next = catalog().nodes.find(n => !used.has(n.id))
    appendRegion($('.paths', form), pathRow({entry: next?.id}, true))
    $('.path-row:last-child select', form)?.focus()
  } else if (action === 'remove-path') {
    el.closest('.path-row').remove()
  } else if (action === 'add-hop') {
    const hops = $('.hops', el.closest('.path-row'))
    appendRegion(hops, hopRow())
    $('.hop-row:last-child select', hops)?.focus()
  } else if (action === 'remove-hop') {
    el.closest('.hop-row').remove()
  } else if (action === 'add-candidate') {
    const choices = $('.group-candidates', el.closest('.hop-row'))
    appendRegion(choices, candidateRow())
    $('.group-candidate:last-child select', choices)?.focus()
  } else if (action === 'drop-candidate') {
    el.closest('.group-candidate').remove()
  }
}
