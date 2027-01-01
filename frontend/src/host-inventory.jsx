import {mountRegion, attributeProps, textPart} from './react-root.js'
import {paint} from './live-dom.js'
import {$, options, select, check, input, stamp, notice, icon} from './ui.js'
import {ui, request, node, nodeStatus, limitText, lastSeen, speed} from './state.js'
import {open, close, back, notify, guarded, restoreAction} from './sheet.js'
import {catalogRows} from './route-pages.js'
import {attribution} from './region-labels.js'
import {syncAccount} from './theme-account.js'

const path = '/hosts/inventory'
const labels = {
  name: '主机',
  address: '对外地址',
  country: '国家或地区',
  status: '管理状态',
  rates: '网卡收发',
  cpu: 'CPU',
  memory: '内存',
  disk: '磁盘',
  load: '负载 (1 分钟)',
  connections: 'TCP / UDP',
  drivers: '驱动',
  pool: '端口池',
  limit: '限速',
  version: '版本',
  last_seen: '上次上报',
}
const widths = {
  name: 120,
  address: 172,
  country: 110,
  status: 90,
  rates: 155,
  cpu: 84,
  memory: 84,
  disk: 94,
  load: 132,
  connections: 130,
  drivers: 180,
  pool: 142,
  limit: 138,
  version: 120,
  last_seen: 190,
}
const defaults = () => ({
  density: 'regular',
  order: Object.keys(labels).slice(1),
  hidden: ['disk', 'load', 'connections', 'drivers', 'pool', 'limit', 'version', 'last_seen'],
  widths: {},
})
function prefs() {
  if (!ui.state || ui.state.staff || !ui.themePreferences) return
  try {
    const v = JSON.parse(ui.themePreferences)
    if (v.account === 'admin') return v
  } catch {}
}
function act(key, label, extra = '', css = 'small') {
  return (
    <button
      type="button"
      data-host-action={key ?? ''}
      className={'btn ' + textPart(css)}
      {...attributeProps(extra)}
    >
      {label}
    </button>
  )
}
function step(key, label, disabled) {
  return act(key, label, disabled ? 'disabled' : '')
}
function hostDetail(data, id) {
  const v = data?.details?.[id]
  return [v?.city, v?.operator, v?.asn && 'AS' + v.asn, v?.as_name].filter(Boolean).join(' · ')
}
function country(data, id) {
  const override = data?.directory.countries[id]
  const code = override || data?.detected[id]
  return code ? (
    <>
      {' '}
      <span translate="no" title={override ? undefined : hostDetail(data, id)}>
        {code}
      </span>
      {!override && data?.details?.[id]?.city && <small translate="no">{data.details[id].city}</small>}
      {override && <small>手动修正</small>}
    </>
  ) : (
    '—'
  )
}
function metrics(row) {
  const v = row.resources
  const pct = n => (Number.isFinite(n) ? n.toFixed(1) + '%' : '—')
  return {
    rates: speed(row),
    cpu: pct(v?.cpu),
    memory: pct(v?.memory),
    disk: pct(v?.disk),
    load: v?.has_load ? v.load[0].toFixed(2) : '—',
    connections: [v?.tcp ?? '—', v?.udp ?? '—'].join(' / '),
    status: nodeStatus(row),
    last_seen: lastSeen(row),
  }
}
const keys = c => ['name', ...c.order.filter(k => !c.hidden.includes(k))]
function cells(item, layout, data, drivers) {
  const info = node(item.id)
  const live = metrics(info)
  const values = {
    ...live,
    name: item.name || item.id,
    address: item.address,
    country: country(data, item.id),
    drivers: drivers(info),
    pool: item.pool || '手动指定端口',
    limit: limitText(item),
    version: info.version || '—',
  }
  return keys(layout).map((k, index) => (
    <span key={index} className="host-cell" data-host-column={k ?? ''}>
      <small>{labels[k]}</small>
      <span {...attributeProps(Object.hasOwn(live, k) && {'data-host-reading': k ?? ''})}>{values[k]}</span>
    </span>
  ))
}
export function hostRows(items, render, drivers, startLive) {
  const p = prefs()
  if (!p) return <div className="inventory">{catalogRows('nodes', items, item => render(item))}</div>
  const config = p.hosts
  const previous = $('#host-list')
  let selected = previous?.querySelector('[data-host-filter]')?.value || ''
  const prior = previous?.hostData
  const index = new Map(items.map(v => [v.id, v]))
  function list(data) {
    const dir = data?.directory
    let rows = items
    if (dir) {
      if (selected === ':ungrouped') {
        const used = new Set(dir.groups.flatMap(g => g.members))
        rows = dir.order.filter(id => !used.has(id)).map(id => index.get(id))
      } else {
        const group = dir.groups.find(g => 'group/' + g.name === selected)
        if (!group) selected = ''
        rows = (group?.members || dir.order).map(id => index.get(id))
      }
    }
    return (
      <>
        {' '}
        <div className="host-toolbar">
          <select aria-label="主机分组" data-host-filter="">
            {options(
              [
                ['', '全部主机 (' + items.length + ')'],
                [':ungrouped', '未分组'],
                ...(dir?.groups || []).map(g => ['group/' + g.name, g.name + ' (' + g.members.length + ')']),
              ],
              selected,
            )}
          </select>
          {act('groups', '分组与排序', !dir ? 'disabled' : '')}
          {act('layout', '清单布局')}
          {data?.notifications && act('matrix', '通知矩阵')}
          <button className="btn small" type="button" data-do="page" data-id="host-overview">
            {icon('pulse')}运维总览
          </button>
        </div>
        <small data-host-error="" role="status"></small>
        <div
          className="inventory host-rows"
          data-density={(config?.density || 'regular') ?? ''}
          data-layout={(config ? 'custom' : 'default') ?? ''}
        >
          {config && (
            <div className="host-head">
              {keys(config).map((k, indexInList) => (
                <strong key={indexInList}>{labels[k]}</strong>
              ))}
              <strong className="host-tools">操作</strong>
            </div>
          )}
          {rows.length ? (
            catalogRows('nodes', rows, item =>
              render(
                item,
                config ? cells(item, config, data, drivers) : null,
                true,
                !config && (
                  <div className="host-strip">
                    <span>{country(data, item.id)}</span>
                    <span data-host-reading="rates">{speed(node(item.id))}</span>
                  </div>
                ),
              ),
            )
          ) : (
            <p>此分组暂无主机。打开“分组与排序”添加成员。</p>
          )}
        </div>
        {!!Object.keys(data?.details || {}).length && attribution()}
      </>
    )
  }
  function compatible(v) {
    return (
      !!v?.directory &&
      v.directory.catalog === ui.state?.revision &&
      v.directory.order.length === items.length &&
      v.directory.order.every(id => index.has(id))
    )
  }
  const initial = compatible(prior) ? prior : undefined
  queueMicrotask(async () => {
    const root = $('#host-list')
    if (!root) return
    const token = Symbol()
    root.hostTurn = token
    let data = initial
    root.hostData = data
    function draw() {
      root.hostData = data
      paint(root, list(data))
    }
    if (config)
      root.style.setProperty(
        '--host-columns',
        keys(config)
          .map(k => (config.widths[k] || widths[k]) + 'px')
          .join(' '),
      )
    root.onchange = e => {
      if (!e.target.matches('[data-host-filter]')) return
      selected = e.target.value
      draw()
      $('[data-host-filter]', root).focus()
    }
    root.onclick = e => {
      const key = e.target.closest('[data-host-action]')?.dataset.hostAction
      if (key === 'groups') editGroups(data.directory, index, selected)
      if (key === 'layout') guarded(editLayout)
      if (key === 'matrix') guarded(() => editMatrix(items))
    }
    if (!root.readingBound)
      root.addEventListener('management-live', event => {
        const row = event.target,
          v = event.detail
        if (row.dataset.liveNode !== v?.id || !root.isConnected) return
        const values = metrics({...node(v.id), ...v})
        for (const field of row.querySelectorAll('[data-host-reading]')) {
          mountRegion(field, values[field.dataset.hostReading])
        }
      })
    root.readingBound = true
    startLive()
    try {
      const fresh = await request(path)
      if (!root.isConnected || root.hostTurn !== token || !prefs()) return
      if (!compatible(fresh)) throw new Error('目录已变化，请刷新主机清单。')
      if (JSON.stringify(data) !== JSON.stringify(fresh)) {
        data = fresh
        const focus = root.contains(document.activeElement) ? document.activeElement : null
        const selection = focus?.matches?.('#catalog-pages input')
          ? [focus.selectionStart, focus.selectionEnd]
          : null
        draw()
        if (selection) {
          const search = $('#catalog-pages input', root)
          search?.focus({preventScroll: true})
          search?.setSelectionRange(...selection)
        } else if (focus?.matches('[data-host-filter]')) {
          $('[data-host-filter]', root)?.focus({preventScroll: true})
        } else restoreAction(focus, root)
      }
    } catch (err) {
      if (root.isConnected) $('[data-host-error]', root).textContent = err.message
    }
  })
  return <div id="host-list">{list(initial)}</div>
}

async function saveDirectory(d) {
  const result = await request(path, d)
  if (!prefs()) return
  close()
  const root = $('#host-list')
  if (root) root.hostData = result
  ui.redraw()
  notify('已保存主机清单')
}
function editGroups(directory, index, selected) {
  const d = structuredClone(directory)
  let pos = d.groups.findIndex(g => 'group/' + g.name === selected)
  const label = id => (index.get(id).name || id) + ' · ' + id
  open({
    title: '主机分组与排序',
    wide: true,
    apply: '保存清单',
    body: (
      <>
        {' '}
        <p>同一主机可加入多个分组。删除分组会保留主机，顺序仅作用于当前清单。</p>
        <div className="host-toolbar">
          {input('分组名称', 'new_group', '', {maxLength: '48'})}
          {act('create', '新建分组')}
        </div>
        <div id="group-settings"></div>
      </>
    ),
    confirm: () => saveDirectory(d),
  })
  const root = $('#group-settings'),
    create = $('[name=new_group]'),
    form = root.closest('form')
  function draw(active) {
    const g = d.groups[pos],
      ids = g?.members || d.order
    const used = new Set(ids)
    const available = d.order.filter(id => !used.has(id))
    mountRegion(
      root,
      <>
        {' '}
        <div className="fields">
          {select(
            '当前分组',
            'group',
            [['-1', '全部主机'], ...d.groups.map((v, i) => [String(i), v.name])],
            String(pos),
          )}
          {g && input('修改组名', 'rename', g.name, {maxLength: '48', required: true})}
        </div>
        {g && (
          <div className="host-toolbar">
            {step('earlier', '分组前移', pos === 0)}
            {step('later', '分组后移', pos === d.groups.length - 1)}
            {act('delete', '移除分组', '', 'small red')}
          </div>
        )}
        <label className="field">
          <span>
            {g ? '组内主机' : '全部主机顺序'}
            {' · '}
            {ids.length}
          </span>
          <select size="7" name="member">
            {options(
              ids.map(id => [id, label(id)]),
              active || ids[0],
            )}
          </select>
        </label>
        <div className="host-toolbar">
          {act('top', '置顶')}
          {act('up', '上移')}
          {act('down', '下移')}
          {act('end', '置底')}
          {g && act('remove', '移出组')}
        </div>
        {g && available.length > 0 && (
          <div className="host-toolbar">
            {select(
              '可添加主机',
              'available',
              available.map(id => [id, label(id)]),
              available[0],
            )}
            {act('add', '加入组')}
          </div>
        )}
      </>,
    )
    if (g)
      form.elements.rename.oninput = e => {
        g.name = e.target.value
        form.elements.group.selectedOptions[0].textContent = g.name
      }
    form.elements.group.onchange = e => {
      pos = Number(e.target.value)
      draw()
    }
    if (active) form.elements.member.focus()
  }
  form.addEventListener('click', e => {
    const k = e.target.closest('[data-host-action]')?.dataset.hostAction
    if (!k) return
    const ids = d.groups[pos]?.members || d.order
    const id = form.elements.member.value,
      i = ids.indexOf(id)
    if (k === 'create') {
      if (!create.value.trim()) {
        create.focus()
        return
      }
      pos = d.groups.push({name: create.value.trim(), members: []}) - 1
      create.value = ''
    } else if (k === 'delete') {
      d.groups.splice(pos, 1)
      pos = -1
    } else if (k === 'earlier' || k === 'later') {
      const [g] = d.groups.splice(pos, 1)
      pos += k === 'earlier' ? -1 : 1
      d.groups.splice(pos, 0, g)
    } else if (k === 'add') {
      const next = form.elements.available.value
      ids.push(next)
      return draw(next)
    } else if (i >= 0) {
      ids.splice(i, 1)
      if (k === 'remove') return draw(ids[Math.min(i, ids.length - 1)])
      const at = {top: 0, up: Math.max(0, i - 1), down: i + 1, end: ids.length}[k]
      ids.splice(at, 0, id)
      return draw(id)
    }
    draw()
  })
  draw()
}

async function editLayout() {
  const base = await request('/appearance')
  if (!prefs()) return
  let c = base.hosts || defaults()
  open({
    title: '主机清单布局',
    apply: '保存到账户',
    body: (
      <>
        {' '}
        <div className="fields">
          {select(
            '展示方式',
            'layout',
            [
              ['list', '列表'],
              ['cards', '卡片'],
            ],
            base.nodes,
          )}
          {select(
            '卡片密度',
            'density',
            [
              ['compact', '紧凑'],
              ['regular', '标准'],
              ['roomy', '宽松'],
            ],
            c.density,
          )}
        </div>
        <p>主机名始终显示。调整列宽（84 至 600 像素）、顺序和显示项，同步至登录此账户的设备。</p>
        <div id="host-columns"></div>
      </>
    ),
    secondary: act('reset', '恢复主题默认'),
    confirm: async (_, form) => {
      c.density = form.elements.density.value
      await save(c, form.elements.layout.value)
    },
  })
  const box = $('#host-columns')
  async function save(hosts, nodes) {
    const result = await request('/appearance', {...base, hosts, nodes})
    if (!prefs()) return
    ui.themePreferences = JSON.stringify(result)
    await syncAccount()
    close()
    ui.redraw()
    notify('已同步主机清单布局')
  }
  function draw() {
    mountRegion(
      box,
      ['name', ...c.order].map((k, i) => (
        <div key={i} data-key={k ?? ''} className="host-column">
          {check(labels[k], k, !c.hidden.includes(k))}
          <input
            aria-label={textPart(labels[k]) + '列宽'}
            type="number"
            min="84"
            max="600"
            required
            defaultValue={(c.widths[k] || widths[k]) ?? ''}
          />
          {i > 0 && (
            <>
              {' '}
              {step('up', '上移', i === 1)}
              {step('down', '下移', i === c.order.length)}
            </>
          )}
        </div>
      )),
    )
    $('[name=name]', box).disabled = true
  }
  draw()
  box.oninput = e => {
    const el = e.target,
      k = el.closest('[data-key]').dataset.key
    if (el.type === 'number') c.widths[k] = el.valueAsNumber
    else c.hidden = Array.from(box.querySelectorAll('input[type=checkbox]:not(:checked)'), el => el.name)
  }
  box.onclick = e => {
    const button = e.target.closest('[data-host-action]')
    if (!button || !box.closest('form').reportValidity()) return
    const key = button.closest('[data-key]').dataset.key
    const i = c.order.indexOf(key),
      dir = button.dataset.hostAction
    c.order.splice(i, 1)
    c.order.splice(i + (dir === 'up' ? -1 : 1), 0, key)
    draw()
    $('[data-key="' + key + '"] button:enabled', box)?.focus()
  }
  $('#sheet [data-host-action=reset]').onclick = () => guarded(() => save(undefined, 'list'))
}

async function editCountry(item) {
  const v = await request(path)
  if (!prefs()) return
  const d = v.directory
  let names
  try {
    names = new Intl.DisplayNames([document.documentElement.lang || 'zh-CN'], {type: 'region'})
  } catch {}
  const codes = v.codes.map(cc => [cc, cc + ' · ' + (names?.of(cc) || cc)])
  open({
    title: item.name || item.id,
    push: true,
    apply: '保存标记',
    body: (
      <>
        {' '}
        {select(
          '国家或地区',
          'country',
          [['', '自动识别 · ' + (v.detected[item.id] || '未知')], ...codes],
          d.countries[item.id] || '',
        )}
        {hostDetail(v, item.id) && <p translate="no">{hostDetail(v, item.id)}</p>}
        {v.detected[item.id] && attribution()}
        <p>仅修正主机清单标记，不影响来源地域、访问控制或 DNS。</p>
      </>
    ),
    confirm: data => {
      const cc = data.get('country')
      if (cc) d.countries[item.id] = cc
      else delete d.countries[item.id]
      return saveDirectory(d)
    },
  })
}

export async function editMatrix(items, selected, restore = false) {
  const url = '/hosts/notifications'
  const v = await request(url)
  if (!prefs()) return
  const m = v.matrix
  const values = [
    ['both', '离线与恢复'],
    ['down', '仅离线'],
    ['off', '关闭'],
  ]
  open({
    wide: true,
    title: '主机通知矩阵',
    push: !!selected,
    apply: '保存当前主机',
    body: (
      <>
        {' '}
        {select(
          '选择主机',
          'host',
          items.map(n => [n.id, (n.name || n.id) + ' · ' + n.id]),
          selected || items[0].id,
        )}
        <div id="host-policy"></div>
      </>
    ),
    confirm: async (data, form) => {
      const id = data.get('host'),
        channels = {}
      for (const k of Object.keys(v.channels)) {
        const mode = form.elements['channel-' + k].value
        if (mode !== 'both') channels[k] = mode
      }
      await request(url, {id, revision: m.revision, policy: {muted: !data.has('enabled'), channels}})
      if (restore) {
        back()
        const trigger = $('[data-host-notify]')
        if (trigger) trigger.textContent = '已保存 · 管理上下线通知'
      } else {
        close()
        notify('已保存主机通知设置')
      }
    },
  })
  const root = $('#host-policy'),
    picker = $('#sheet [name=host]')
  function draw() {
    const id = picker.value,
      policy = m.hosts[id]
    const events = (v.history || []).filter(e => e.id === id).reverse()
    mountRegion(
      root,
      <>
        {' '}
        {check(
          '推送管理上下线通知',
          'enabled',
          !policy?.muted,
          '关闭后保留事件和故障切换，清除待重试的上下线推送。',
        )}
        {v.bill_mutes[id] && notice('主机台账已静音或未开启连接提醒。此处设置仍受台账限制。', 'warn')}
        <div className="fields">
          {Object.entries(v.channels).map(([k, label]) =>
            select(
              label + (v.enabled[k] ? '' : ' · 渠道未启用'),
              'channel-' + k,
              values,
              policy?.channels?.[k] || 'both',
            ),
          )}
        </div>
        <p>默认跟随已启用渠道。恢复仅在对应离线已送达且规则允许时推送。切换主机前请保存当前更改。</p>
        <details className="fold">
          <summary>管理上下线历史（{events.length}）</summary>
          {events.length
            ? events.map((e, index) => (
                <div key={index} className="between">
                  <span>{e.online ? '管理上线' : '管理离线'}</span>
                  {stamp(e.at * 1000)}
                </div>
              ))
            : '暂无事件'}
        </details>
      </>,
    )
    const master = $('[name=enabled]', root)
    master.onchange = () => {
      for (const s of root.querySelectorAll('select')) s.disabled = !master.checked
    }
    master.onchange()
  }
  picker.onchange = draw
  draw()
}

export function hostActions(item) {
  if (!prefs()) return ''
  return (
    <div className="host-toolbar" id="host-actions">
      {act('country', '修正国家或地区')}
      {!ui.state.disabled_pages?.includes('notifications') && act('notify', '管理上下线通知')}
    </div>
  )
}
export function bindHostActions(item) {
  const root = $('#host-actions')
  if (!root) return
  root.onclick = e => {
    const key = e.target.closest('[data-host-action]')?.dataset.hostAction
    if (key === 'country') guarded(() => editCountry(item))
    if (key === 'notify') guarded(() => editMatrix(ui.state.catalog.nodes, item.id))
  }
}
