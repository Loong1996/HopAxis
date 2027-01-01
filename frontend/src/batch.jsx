import {mountRegion, attributeProps} from './react-root.js'
import {accessName} from './access-fields.js'
import {$, $$, input, options, select, notice, icon, status, button, check} from './ui.js'
import {catalog, ui, request, activeJob, protocolName} from './state.js'
import {indexServices, isSubscription, managedBy, matchServices} from './service-index.js'
import {policySummary} from './batch-transfer.js'
import {bindOrder} from './batch-order.js'
import {open, guarded, report} from './sheet.js'
import {preview} from './changes.js'
import {buildBatch, exportPayload, fileLimit, managers} from './batch-data.js'
import {previewTask, openTasks, executionOptions} from './batch-tasks.js'

const pageSize = 5
const actions = {
  edit: '修改模板或落地',
  trial: '改端口或落地 · 先试跑一条',
  copy: '复制线路',
  group: '调整分组',
  enable: '启用线路',
  pause: '停用线路',
  restart: '重启入口',
  export: '导出文件',
  delete: '删除线路',
}
const warning = {
  restart: '将重建已启用线路的入口监听，现有连接可能中断。已停用线路保持停用。',
  delete: '只删除勾选的线路。没有其他引用的自管中转端口会被释放。',
  pause: '停用会断开这些线路的转发。重新启用时会再次检查端口。',
}
let previous
window.addEventListener('session-expired', () => {
  previous = null
})
document.addEventListener('click', e => {
  if (e.target.closest('[data-do="logout"]')) previous = null
})
function btn(command, label, attrs = '') {
  return (
    <button type="button" className="btn small plain" data-batch={command ?? ''} {...attributeProps(attrs)}>
      {label}
    </button>
  )
}
function choose(label, key, values, chosen) {
  return select(label, key, Object.entries(values), chosen)
}
function resources(items, defaultLabel) {
  return [['', defaultLabel], ...items.map(i => [i.id, i.name || i.id])]
}
function groupsOf(services) {
  return [...new Set(services.flatMap(s => s.groups || []))].sort((a, b) => a.localeCompare(b, 'zh-CN'))
}
function groupFields(groups) {
  return (
    <>
      {' '}
      {choose('分组操作', 'groupMode', {add: '加入分组', remove: '移出分组', replace: '替换全部分组'}, 'add')}
      {groups.length > 0 && (
        <div className="batch-groups">
          {groups.map((g, index) => (
            <label key={index} className="check">
              <input type="checkbox" name="checked" defaultValue={g ?? ''} />
              <span>{g}</span>
            </label>
          ))}
        </div>
      )}
      {input(
        '填写分组名',
        'groups',
        '',
        {placeholder: '香港，备用，月付'},
        '多个名称用逗号分隔。每条最多 16 组，每组最多 32 字。替换时留空会清除原分组。',
      )}
    </>
  )
}
function destinationFields(c) {
  const targets = {keep: '保持原落地', full: '修改地址和端口', host: '只修改地址', port: '只修改端口'}
  if (c.destinations?.length) targets.ref = '引用已登记的落地'
  return (
    <>
      {' '}
      <div className="fields">
        {select('线路模板', 'template', resources(c.templates, '保持原模板'), '')}
        {choose('落地操作', 'targetMode', targets, 'keep')}
      </div>
      <div data-part="literal">
        {input(
          '新落地',
          'target',
          '',
          {spellCheck: 'false', autoComplete: 'off'},
          '填写固定地址会解除所选线路对原落地资源的引用。',
        )}
      </div>
      <div data-part="destination">
        {select('落地资源', 'destination', resources(c.destinations || [], '请选择落地资源'), '')}
      </div>
      <div data-part="trial" className="batch-stack">
        {select('先试跑哪一条', 'trialFirst', [])}
        {input(
          '按原目录顺序指定入口端口（可选）',
          'trialPorts',
          '',
          {placeholder: '20001,*,20003-20005'},
          '留空保留入口端口，* 表示从共同可用池随机选择。',
        )}
        {notice(
          '仅选同一模板已启用的 TCP 单目标直连线路。先下发所选一条，等所有入口运行确认和 TCP 自测通过，再逐条确认其余变更。',
          'warn',
        )}
      </div>
      <div data-part="copy" className="batch-stack">
        {choose(
          '副本的入口端口',
          'copyMode',
          {auto: '自动分配', preserve: '沿用当前端口', list: '按列表分配'},
          'auto',
        )}
        <div data-part="ports">
          {input(
            '按目录顺序填写端口',
            'copyPorts',
            '',
            {placeholder: '10001-10003,10009'},
            '可用 * 混排随机端口。端口数量与选中线路数一致，请在预览中核对。',
          )}
        </div>
        <small>副本使用独立线路 ID，保留限速、分组、归属和启停状态。自动分配需要可用端口池。</small>
      </div>
    </>
  )
}
function addFields(c) {
  return (
    <>
      {' '}
      <div className="fields">
        {choose(
          '导入格式',
          'addFormat',
          {regular: 'HopAxis JSON 或 TXT', ny: 'ny / Nyanpass · 实验性'},
          'regular',
        )}
        {select(
          '使用模板',
          'addTemplate',
          resources(
            c.templates.map(t => ({...t, name: (t.name || t.id) + ' · ' + protocolName(t.protocol)})),
            '请选择，HopAxis JSON 可沿用原模板',
          ),
          '',
        )}
      </div>
      <div data-part="regular">
        {choose(
          '导入后的状态',
          'state',
          {keep: '按原设置，文本默认启用', disabled: '全部停用', enabled: '全部启用'},
          'keep',
        )}
      </div>
      <div data-part="ny" hidden className="batch-stack">
        {choose(
          '确认协议',
          'nyProtocol',
          {'': '请选择与模板匹配的协议', tcp: 'TCP', udp: 'UDP', both: 'TCP + UDP'},
          '',
        )}
        {notice(
          '全部停用导入。沿用模板的路径和允许来源。PROXY 收发须与模板完全一致。固定端口相同且设置一致的行合并，保留首个名称。',
          'warn',
        )}
        <small id="ny-template"></small>
        {check(
          '我已核对模板和导入限制，确认全部停用导入',
          'nyConfirm',
          false,
          '仅 listen_port 为 0 时在启用阶段自动分配。speed_limit 按字节每秒换算为上下行各自的限速。',
        )}
      </div>
      <div className="batch-stack">
        <label className="field">
          <span>手动粘贴或从文件载入</span>
          <textarea
            name="text"
            spellCheck="false"
            autoCapitalize="off"
            rows="7"
            placeholder={
              '10001-10003 → hk.example.com:443 香港\n10004 → [2001:db8::1]:8443 东京\nsg.example.com:443'
            }
          ></textarea>
        </label>
        <div className="between">
          {btn('load', '选择文件')}
          <input
            hidden
            id="batch-file"
            type="file"
            accept=".json,.jsonl,.ndjson,.txt,text/plain,application/json"
          />
          <small id="batch-source">UTF-8 文件，最多 4 MiB。单次最多 5000 条，目录上限 12000 条。</small>
        </div>
      </div>
      <small data-part="ny-info" hidden>
        支持逐行 JSON、单个对象或数组。多目标（2–11 个，须填 dest_policy）和 TCP PROXY 仅支持 native 直连或
        GOST 单 IX。无法转换 UDP PROXY、TLS/SNI、IP 和连接数限制。
      </small>
      <div data-part="regular-info" className="batch-stack">
        {input(
          '为未指定端口的行分配（可选）',
          'addPorts',
          '',
          {placeholder: '20001,*,20002-20004'},
          '按空白行顺序逐一指定，* 从共同端口池中随机选择。',
        )}
        <small>
          JSON v2 请选择协议匹配的模板，核对限速、额度与到期策略。ny 导出只保留端口、目标、对称限速和 PROXY
          选项。
        </small>
        <small>
          文本每行一条，格式为「入口端口 → 落地地址:端口
          名称」。入口留空则自动分配，文本需要指定模板。空行和以 # 开头的行会被跳过。
        </small>
        <details className="fold">
          <summary>端口范围和导入规则</summary>
          <p>入口支持 10001,10003-10006。落地可以共用同一端口，也可以填写等长的连续端口。IPv6 请加方括号。</p>
          <p>
            JSON 接受 HopAxis
            线路导出文件或线路数组。选择模板会覆盖每行的模板引用。导入始终创建新线路，请先核对归属和访问权限。
          </p>
        </details>
      </div>
    </>
  )
}
function body(c, retry) {
  const groups = groupsOf(c.services)
  return (
    <div id="batch" className="batch-stack">
      {retry && <div className="batch-retry">上次变更已回退。{btn('retry', '取回上次输入')}</div>}
      <div className="tabs" role="group" aria-label="批量操作类型">
        {btn('manage', '管理已有线路')}
        {btn('add', '新增 / 导入')}
        {btn('tasks', '后台任务')}
      </div>
      <div data-part="manage" className="batch-stack">
        <div className="batch-selectors">
          <label className="search">
            {icon('search')}
            <input name="q" type="search" aria-label="筛选线路" placeholder="名称、端口、节点或落地" />
          </label>
          {select(
            '按分组筛选',
            'filterGroup',
            [['', '全部分组'], ['none', '未分组'], ...groups.map(g => ['g' + g, g])],
            '',
          )}
          {choose(
            '按状态筛选',
            'filterStatus',
            {
              '': '全部状态',
              enabled: '已启用',
              disabled: '已停用',
              attention: '需关注',
              selected: '已选线路',
            },
            '',
          )}
        </div>
        {btn('directory', '分类目录 · 按账号、入口和模板筛选 / 跨页排序')}
        <div data-directory="" className="batch-selectors" hidden></div>
        <div className="batch-inventory">
          <div className="batch-selection">
            <label className="check">
              <input type="checkbox" id="batch-page" disabled />
              <span>本页</span>
            </label>
            {btn('all', '选中筛选结果')}
            {btn('clear', '清空')}
          </div>
          <div id="batch-rows"></div>
          <div className="batch-pages">
            {btn('prev', icon('back'), {'aria-label': '上一页'})}
            <small id="batch-range"></small>
            {btn('next', icon('next'), {'aria-label': '下一页'})}
          </div>
        </div>
        <div id="batch-protected" hidden></div>
        {choose('对已选线路执行', 'operation', actions, 'edit')}
        <div data-part="edit" className="batch-stack">
          {destinationFields(c)}
        </div>
        <div data-part="group" className="batch-stack">
          {groupFields(groups)}
        </div>
        <div data-part="export" className="batch-stack">
          {choose(
            '导出格式',
            'format',
            {
              json: 'JSON · 保留线路配置',
              json2: 'JSON v2 · 单目标与管理员策略',
              ny: 'ny / Nyanpass · 实验性',
              txt: 'TXT · 端口、落地和名称',
            },
            'json',
          )}
          <small>
            导出不包含节点凭据、用量和模板内容。TXT 使用当前入口端口，会丢失限速、状态和其他配置。多目标须用
            JSON 导出。
          </small>
        </div>
        <div id="batch-hint"></div>
      </div>
      <div data-part="add" className="batch-stack">
        {c.templates.length ? (
          addFields(c)
        ) : (
          <>
            {' '}
            {notice('请先创建线路模板，再批量新增或导入。')}
            <button type="button" className="btn" data-do="new-templates">
              新建模板
            </button>
          </>
        )}
      </div>
      {executionOptions()}
      <small id="batch-event" role="status" hidden></small>
    </div>
  )
}

// Keep selection by stable service ID, independent of filter and pagination.
function directoryFields(c) {
  return (
    <>
      {' '}
      {choose('规则类型', 'filterKind', {
        '': '全部类型',
        ordinary: '普通线路',
        self: '自助',
        managed: '管理员代建',
        subscription: '订阅',
        metered: '按量',
        forward: '转发组',
      })}
      {select('按模板筛选', 'filterTemplate', resources(c.templates, '全部模板'))}
      {select('按入口筛选', 'filterEntry', resources(c.nodes, '全部入口'))}
      {select('按账号筛选', 'filterOwner', [['', '全部归属']])}
      <small>可组合筛选并跨页勾选。仅按类型筛选时，可拖动序号或点击移至任意页。排序只改变目录显示。</small>
    </>
  )
}

function selectionList(root, entries, selected) {
  // The ordinary picker follows the visible list's current collator,
  // health and sort direction. The category directory has its own order.
  let remote = false
  function directoryMode() {
    remote = true
    nav('directory').hidden = true
    const box = $('[data-directory]', root)
    box.hidden = false
    mountRegion(box, directoryFields(catalog()))
  }
  let page = 0,
    turn = 0,
    visible = [],
    matched = new Set()
  const revision = ui.state.revision
  const index = new Map(entries.map(e => [e.item.id, e]))
  const field = k => $('[name="' + k + '"]', root)
  const nav = k => $('[data-batch="' + k + '"]', root)
  const pageBox = $('#batch-page', root),
    box = $('#batch-rows', root),
    note = $('#batch-protected', root)
  const kinds = {
    subscription: 'commerce',
    self: 'selfservice',
    managed: 'selfservice',
    forward: 'forward-groups',
    metered: 'metered',
  }
  if (ui.routeView === 'directory') directoryMode()
  function fromList(all) {
    const {rows} = matchServices(entries, {
      query: field('q').value,
      group: field('filterGroup').value,
      category: field('filterStatus').value,
      selected,
    })
    const ids = [],
      matched = [],
      locked = {}
    for (const {item} of rows) {
      const kind = managedBy(item)
      if (kind) locked[kind] = (locked[kind] || 0) + 1
      else if (all) ids.push(item.id)
      if (selected.has(item.id)) matched.push(item.id)
    }
    page = Math.min(page, Math.max(0, Math.ceil(rows.length / pageSize) - 1))
    const rules = rows
      .slice(page * pageSize, (page + 1) * pageSize)
      .map(({item}) => ({id: item.id, readonly: isSubscription(item), groups: item.groups}))
    return {revision, page, total: rows.length, matched, ids, locked, rules}
  }
  function scope() {
    const state = field('filterStatus').value,
      group = field('filterGroup').value
    const attention = state === 'attention'
    return {
      kind: field('filterKind').value,
      owner: field('filterOwner').value,
      entry: field('filterEntry').value,
      template: field('filterTemplate').value,
      query: field('q').value.trim(),
      group: group === 'none' ? 'ungrouped' : group ? 'g:' + group.slice(1) : '',
      state: attention ? 'selected' : {enabled: 'on', disabled: 'off'}[state] || state,
      ids: attention ? entries.filter(e => e.category === 'attention').map(e => e.item.id) : [...selected],
    }
  }
  function count() {
    const n = visible.filter(r => selected.has(r.id)).length
    pageBox.checked = !!n && n === visible.length
    pageBox.indeterminate = !!n && n !== visible.length
    pageBox.disabled = !visible.length
    nav('clear').disabled = !selected.size
    const outside = [...selected].filter(id => !matched.has(id)).length
    $('#batch-count').textContent =
      '已选 ' + selected.size + ' 条' + (outside ? '（筛选外 ' + outside + ' 条）' : '')
    if (field('operation').value !== 'trial') return
    const first = field('trialFirst')
    mountRegion(
      first,
      options(
        [...selected].map(id => {
          const s = index.get(id).item
          return [id, (s.name || s.target) + ' · ' + id]
        }),
        first.value,
      ).join(''),
    )
  }
  async function load(all = false) {
    const token = ++turn,
      q = remote ? scope() : {}
    pageBox.disabled = true
    const result = remote
      ? await request('/batch-directory', {action: all ? 'select' : 'page', page, size: pageSize, ...q})
      : fromList(all)
    if (!root.isConnected || turn !== token) return
    if (result.revision !== revision) throw new Error('目录已更新，请关闭批量管理并重新选择。')
    if (all) {
      for (const id of result.ids) selected.add(id)
      return load()
    }
    page = result.page
    matched = new Set(result.matched)
    if (remote) {
      const owner = field('filterOwner')
      mountRegion(owner, options([['', '全部归属'], ...Object.entries(result.owners)], owner.value).join(''))
      const group = field('filterGroup')
      mountRegion(
        group,
        options(
          [
            ['', '全部分组'],
            ['none', '未分组'],
            ...Object.keys(result.categories)
              .sort()
              .map(g => ['g' + g, g]),
          ],
          group.value,
        ).join(''),
      )
    }
    const locked = Object.entries(result.locked).map(([kind, n]) => {
      const section = remote ? kinds[kind] : kind,
        manager = managers[section]
      if (!manager)
        return (
          <small>
            {'已排除 '}
            {n}
            {' 条业务保留线路'}
          </small>
        )
      const link =
        section === 'commerce'
          ? button('biz-subscriptions', manager.label, 'key', 'small plain')
          : button('page', manager.label, 'forward', 'small plain', section)
      return (
        <div key={kind}>
          {'已排除 '}
          {n}
          {' 条'}
          {kind === 'managed' ? '管理员代建' : manager.type} {link}
        </div>
      )
    })
    note.hidden = !locked.length
    mountRegion(note, note.hidden ? '' : notice(locked))
    visible = result.rules.filter(r => !r.readonly)
    mountRegion(
      box,
      result.rules.length ? (
        result.rules.map((r, indexInList) => {
          const {item: s, template, text, tone, port} = index.get(r.id)
          return (
            <label key={r.id ?? indexInList} className="batch-row" data-line={s.id ?? ''}>
              <input
                type="checkbox"
                data-item={s.id ?? ''}
                {...attributeProps(r.readonly ? 'disabled' : selected.has(r.id) ? 'checked' : '')}
              />
              <span>
                <strong>{s.name || s.target}</strong>
                <small>
                  {r.account && r.account + ' · '}
                  {template?.name}
                  {' · '}
                  {port || '自动'}
                  {' → '}
                  {s.target}
                </small>
                <small>
                  {r.entries?.join('、')} {r.groups?.join('、')}
                </small>
              </span>
              {status(text, tone)}
            </label>
          )
        })
      ) : (
        <p>没有匹配的线路</p>
      ),
    )
    const pages = Math.max(1, Math.ceil(result.total / pageSize))
    $('#batch-range', root).textContent = page + 1 + ' / ' + pages + ' 页 · 共 ' + result.total + ' 条'
    nav('prev').disabled = !page
    nav('next').disabled = page + 1 === pages
    nav('all').disabled = result.total === Object.values(result.locked).reduce((n, v) => n + v, 0)
    for (const k of ['prev', 'next']) delete nav(k).dataset.position
    if (remote && !q.owner && !q.template && !q.entry && !q.group && !q.query && !q.state) {
      if (page) nav('prev').dataset.position = page * pageSize
      if (page + 1 < pages) nav('next').dataset.position = (page + 1) * pageSize + 1
      bindOrder(root, $$('[data-line]', box), page * pageSize, result.total, async (move, position) => {
        await request('/batch-directory', {...q, action: 'move', move, position, stamp: result.stamp})
        page = Math.floor((position - 1) / pageSize)
        return load
      })
    }
    count()
  }
  const draw = () => load().catch(report)
  root.addEventListener('input', e => {
    if (e.target === field('q')) {
      page = 0
      draw()
    }
  })
  root.addEventListener('change', e => {
    if (e.target.name === 'operation') count()
    if (e.target === pageBox || e.target.hasAttribute('data-item')) {
      for (const r of visible) {
        if (e.target !== pageBox && r.id !== e.target.dataset.item) continue
        if (e.target.checked) {
          selected.add(r.id)
          matched.add(r.id)
        } else selected.delete(r.id)
        if (e.target === pageBox)
          for (const el of $$('[data-item]', box)) if (!el.disabled) el.checked = pageBox.checked
      }
      count()
      if (field('filterStatus').value === 'selected') draw()
    } else if (e.target.name.startsWith('filter')) {
      page = 0
      draw()
    }
  })
  root.addEventListener('click', e => {
    switch (e.target.closest('[data-batch]')?.dataset.batch) {
      case 'directory':
        directoryMode()
        page = 0
        break
      case 'prev':
        page--
        break
      case 'next':
        page++
        break
      case 'clear':
        selected.clear()
        break
      case 'all':
        return remote ? guarded(() => load(true)) : load(true).catch(report)
      default:
        return
    }
    draw()
  })
  return draw
}

function exportRows(rows, format, assigned) {
  const raw = exportPayload(rows, format, assigned, catalog().templates)
  const media = format === 'txt' ? 'text/plain' : 'application/json'
  const blob = new Blob([raw], {type: media + ';charset=utf-8'})
  if (blob.size > fileLimit) throw new Error('导出超过 4 MiB，请减少勾选的线路，分批导出。')
  const link = document.createElement('a')
  link.href = URL.createObjectURL(blob)
  link.download =
    'hopaxis-services-' + new Date().toISOString().slice(0, 10) + '.' + (format === 'txt' ? 'txt' : 'json')
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 60000)
}

function nyTemplate(t) {
  if (!t) return '请选择模板，核对允许来源与 PROXY 设置。'
  const transport = t.transport || {}
  const receive = transport.proxy_receive
    ? '开启，可信代理 ' + (transport.proxy_trusted?.join('、') || '未配置')
    : '关闭'
  return (
    t.driver +
    ' · 允许来源 ' +
    accessName(t) +
    ' · PROXY 接收' +
    receive +
    ' · PROXY 发送 ' +
    (transport.proxy_send || '关闭')
  )
}

const strategyNames = {round_robin: '轮询', random: '随机', ip_hash: '来源 IP 哈希', failover: '主备'}
function summary(label, changed, ignored, c, op, ny) {
  const templates = new Map(c.templates.map(t => [t.id, t]))
  const heading = op === 'delete' ? '即将删除以下线路' : op === 'group' ? '调整后的分组' : '核对所选线路'
  return (
    <>
      {' '}
      <div className="preview-title">
        <small>批量管理</small>
        <h3>
          {label}
          {' · '}
          {changed.length}
          {' 条'}
        </h3>
        {ignored > 0 &&
          (ny ? (
            <small>
              {'已合并 '}
              {ignored}
              {' 条重复规则，保留首个名称。'}
            </small>
          ) : (
            <small>
              {'另有 '}
              {ignored}
              {' 条无需变更，已跳过。'}
            </small>
          ))}
      </div>
      {ny && notice('全部停用，不预留端口。启用前请核对来源、监听与每个方向的限速。')}
      {ny && <small>{nyTemplate(templates.get(changed[0].template_id))}</small>}
      {warning[op] && notice(warning[op], 'warn')}
      <details className="fold" open>
        <summary>{heading}</summary>
        <div className="batch-review">
          {changed.map((s, index) => (
            <div key={index}>
              <strong>{s.name || s.target}</strong>
              <small>
                {templates.get(s.template_id)?.name}
                {' · '}
                {s.port || '自动'}
                {' → '}
                {s.target}
                {' · '}
                {s.disabled ? '已停用' : '已启用'}
              </small>
              {!ny && policySummary(s) && <small>{policySummary(s)}</small>}
              {s.targets && (
                <small>
                  {strategyNames[s.targets.strategy]}（{s.targets.strategy}
                  {'） · '}
                  {s.targets.addresses.join('、')}
                </small>
              )}
              {ny && (
                <small>
                  {protocolName(templates.get(s.template_id).protocol)}
                  {' · '}
                  {s.up_mbps ? '上下行各 ' + s.up_mbps + ' Mbit/s' : '未设置线路限速'}
                </small>
              )}
              {(op === 'group' || s.groups?.length > 0) && <small>{s.groups?.join('、') || '未分组'}</small>}
            </div>
          ))}
        </div>
      </details>
    </>
  )
}

export function openBatch(seed) {
  const c = catalog(),
    revision = ui.state.revision
  const job = previous && ui.state.jobs.find(j => j.id === previous.id)
  if (!job || job.status === 'succeeded') previous = null
  const retry = job?.status === 'failed'
  const selected = new Set(seed instanceof Set ? [...seed] : [])
  const entries = indexServices()
  const assigned = new Map(entries.map(({item, port}) => [item.id, port]))
  let mode = c.services.length ? 'manage' : 'add'
  open({
    wide: true,
    title: '批量管理线路',
    body: body(c, retry),
    secondary: <small id="batch-count" aria-live="polite"></small>,
    apply: '预览变更',
    confirm: async (data, form) => {
      const config = Object.fromEntries(data.entries())
      config.checked = data.getAll('checked')
      config.op = mode === 'add' ? 'add' : config.operation
      if (mode === 'add') config.template = config.addTemplate
      if (config.op === 'trial') config.execution = 'background'
      const items = c.services.filter(s => selected.has(s.id))
      if (config.op === 'export') {
        exportRows(items, config.format, assigned)
        show(
          '已生成 ' +
            items.length +
            ' 条线路的 ' +
            config.format.toUpperCase() +
            ' 文件，请在浏览器中查看下载。',
        )
        return
      }
      if (activeJob()) throw new Error('已有变更正在执行或回退，请等待完成后再预览。')
      if (ui.state.revision !== revision) throw new Error('目录已更新，请关闭批量管理并重新选择。')
      let result
      try {
        result = buildBatch(c, items, config, assigned, ui.state.plan.listeners)
      } catch (error) {
        const row = error.message.match(/第 (\d+) 行/)
        if (mode === 'add' && row && get('text')) {
          const field = get('text'),
            lines = field.value.split('\n')
          const start = lines.slice(0, Number(row[1]) - 1).reduce((n, s) => n + s.length + 1, 0)
          field.focus()
          field.setSelectionRange(start, start + lines[Number(row[1]) - 1].length)
        }
        throw error
      }
      const {draft, changed, ignored} = result
      const ny = config.op === 'add' && config.addFormat === 'ny'
      if (config.execution === 'background') {
        return previewTask(
          config.op,
          items,
          result,
          ny,
          () => {
            previous = null
          },
          config.trialFirst,
        )
      }
      const label = ny ? '导入 ny 线路' : config.op === 'add' ? '新增线路' : actions[config.op]
      const snapshot = {
        mode,
        selected: [...selected],
        config: mode === 'add' ? config : {...config, text: ''},
      }
      await preview({
        draft,
        kind: 'batch',
        label: '批量' + label + '（' + changed.length + ' 条）',
        batchSummary: summary(label, changed, ignored, draft, config.op, ny),
        danger: ['pause', 'delete', 'restart'].includes(config.op),
        onApplied: job => {
          previous = {id: job.id, ...snapshot}
          ui.search = ''
          ui.routeFilter = 'all'
          ui.mobileDetail = false
        },
      })
    },
  })
  const root = $('#batch')
  const form = root.closest('form')
  const get = key => form.elements.namedItem(key)
  const section = part => $('[data-part="' + part + '"]', root)
  const feedback = $('#batch-event', root)
  const button = $('button[type=submit]', form)
  get('q').value = ui.search
  get('filterStatus').value = selected.size ? 'selected' : ui.routeFilter === 'all' ? '' : ui.routeFilter
  if (selected.size) get('q').value = ''
  const draw = selectionList(root, entries, selected)
  function show(message) {
    feedback.textContent = message
    feedback.hidden = false
    feedback.scrollIntoView({block: 'nearest'})
  }
  const example = get('text')?.placeholder
  function display() {
    const op = get('operation').value
    const add = mode === 'add'
    const target = get('targetMode').value
    section('manage').hidden = add
    section('add').hidden = !add
    if (get('addFormat')) {
      const ny = get('addFormat').value === 'ny'
      for (const part of ['ny', 'ny-info']) section(part).hidden = !ny
      for (const part of ['regular', 'regular-info']) section(part).hidden = ny
      if (ny)
        $('#ny-template', root).textContent = nyTemplate(
          c.templates.find(t => t.id === get('addTemplate').value),
        )
      get('text').placeholder = ny
        ? '{"name":"香港","listen_port":10001,"dest":["hk.example.com:443"]}'
        : example
    }
    for (const k of ['manage', 'add'])
      $('[data-batch="' + k + '"]', root).setAttribute('aria-pressed', String(mode === k))
    section('edit').hidden = !['edit', 'copy', 'trial'].includes(op)
    section('trial').hidden = op !== 'trial'
    get('template').disabled = op === 'trial' && !add
    section('group').hidden = op !== 'group'
    section('export').hidden = op !== 'export'
    section('copy').hidden = op !== 'copy'
    section('ports').hidden = get('copyMode').value !== 'list'
    section('literal').hidden = target === 'keep' || target === 'ref'
    section('destination').hidden = target !== 'ref'
    get('target').placeholder =
      {host: 'example.com 或 [2001:db8::1]', port: '443', full: 'hk.example.com:443'}[target] || ''
    mountRegion($('#batch-hint', root), warning[op] ? notice(warning[op], 'warn') : '')
    $('#batch-hint', root).hidden = !warning[op]
    $('#batch-count').hidden = add
    section('execution').hidden = add ? !c.templates.length : ['trial', 'export'].includes(op)
    section('background').hidden = get('execution').value !== 'background'
    button.hidden = add && !c.templates.length
    button.textContent = !add && op === 'export' ? '导出文件' : '预览变更'
  }
  function restore() {
    const {config} = previous
    const keys = new Set(previous.selected)
    selected.clear()
    for (const s of c.services) if (keys.has(s.id) && !isSubscription(s)) selected.add(s.id)
    mode = previous.mode
    for (const [key, value] of Object.entries(config)) {
      if (!get(key) || key === 'checked' || (key === 'template' && mode === 'add')) continue
      get(key).value = value
    }
    for (const check of $$('[name=checked]', root)) check.checked = config.checked.includes(check.value)
    if (get('nyConfirm')) get('nyConfirm').checked = false
    draw()
    display()
    show('已取回上次输入，请核对最新目录和选中范围，重新预览。')
  }
  root.addEventListener('input', event => {
    if (['addFormat', 'addTemplate', 'nyProtocol', 'text'].includes(event.target.name))
      get('nyConfirm').checked = false
    feedback.hidden = true
    $('#sheet-error').hidden = true
  })
  root.addEventListener('click', e => {
    const cmd = e.target.closest('[data-batch]')?.dataset.batch
    if (!cmd || ui.busy) return
    $('#sheet-error').hidden = true
    feedback.hidden = true
    if (cmd === 'manage' || cmd === 'add') {
      mode = cmd
      display()
    }
    if (cmd === 'tasks') guarded(() => openTasks())
    if (cmd === 'load') $('#batch-file', root).click()
    if (cmd === 'retry' && retry) restore()
  })
  root.addEventListener('change', e => {
    if (e.target.id === 'batch-file') {
      const file = e.target.files[0]
      e.target.value = ''
      if (!file) return
      guarded(async () => {
        if (file.size > fileLimit) throw new Error('请选择不超过 4 MiB 的文件。')
        const text = new TextDecoder('utf-8', {fatal: true}).decode(await file.arrayBuffer())
        if (/\.(?:jsonl|ndjson)$/i.test(file.name) || /"listen_port"\s*:/.test(text))
          get('addFormat').value = 'ny'
        get('nyConfirm').checked = false
        get('text').value = text
        display()
        $('#batch-source', root).textContent = file.name
        show('内容已载入，请先核对线路和模板，再预览变更。')
      })
    }
    if (e.target.tagName === 'SELECT') display()
  })
  draw()
  display()
  if (mode === 'add') get('text')?.focus({preventScroll: true})
}
