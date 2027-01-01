import {mountRegion} from './react-root.js'
import {
  $,
  $$,
  title,
  button,
  select,
  input,
  check,
  empty,
  status,
  notice,
  makeID,
  stamp,
  details,
} from './ui.js'
import {ui, request, catalog, driverName, name} from './state.js'
import {open, ask, close, notify} from './sheet.js'
import {trackJob} from './feedback.js'

const api = '/forward-groups'
const words = {
  create: '新建转发组',
  edit: '编辑转发组',
  switch: '手动切换',
  auto: '健康切换',
  sync: '同步子规则',
  delete: '删除组',
  pause: '暂停整组',
  resume: '启用整组',
}
const root = () => $('#forward-groups')
const loaded = () => root()?.data
const group = id => loaded()?.groups[id]?.group
const list = o => Object.values(o || {})
const at = v => stamp(new Date(v * 1000).toISOString())
const fit = t =>
  !t.id.startsWith('ha-fg-') &&
  !t.external_profile &&
  !t.policy?.publish_private &&
  !t.paths?.some(p => p.mapping)
const labels = (k, key) => name(k, key) || key
const stepName = v =>
  v.template ? labels('templates', v.template) + ' · ' + labels('nodes', v.node) : labels('nodes', v.node)
const join = (id, m) => id + '/' + m
const btn = (k, id, glyph, more = '') => button('fg-' + k, words[k], glyph, 'small ' + more, id)
const panelAction = () => button('fg-create', '新建转发组', 'add', 'primary')
function view() {
  return (
    <>
      {' '}
      {title(
        '转发链与主备组',
        '复用现有入口，将主机或整条隧道编排成成员。手动或自动切换时，客户入口保持不变。',
        <div className="inline">
          {button('fg-fetch', '刷新', 'refresh')}
          {panelAction()}
        </div>,
      )}
      <div id="forward-groups" aria-live="polite">
        正在核对路径…
      </div>
    </>
  )
}
function routes(g, p) {
  return (
    <div className="fg-paths">
      {g.members.map((m, i) => {
        const signal = p.samples?.find(v => v.member === m.id)
        return (
          <article key={m.id ?? i} className="fg-route" data-selected={m.id === g.selected}>
            <div className="between">
              <div className="inline">
                <strong translate="no">{m.name}</strong>
                {m.id === g.selected && status('当前成员', 'ok')}
                {i === 0 && status('首选', 'muted')}
                {signal && !g.paused && status(signal.ok ? '已确认' : '待核实', signal.ok ? 'ok' : 'warn')}
              </div>
              {signal?.ok && m.id !== g.selected && !g.paused && btn('switch', join(g.id, m.id), 'refresh')}
            </div>
            <div className="fg-path">
              <span>{labels('templates', g.front)}</span>
              {m.stages.map((s, index) => (
                <React.Fragment key={index}>
                  {' '}
                  <i aria-hidden="true">→</i>
                  <span translate="no">{stepName(s)}</span>
                </React.Fragment>
              ))}
              <i>→</i>
              <span>业务落地</span>
            </div>
            {!g.paused && signal?.reason && <small>{signal.reason}</small>}
            {!g.paused && (
              <details className="fold">
                <summary>分段地址与诊断</summary>
                {p.traces
                  ?.filter(v => v.member === m.id)
                  .map(v => {
                    const target = g.rules.find(r => r.id === v.rule)
                    return (
                      <div className="fg-test">
                        <strong translate="no">{target?.name}</strong>
                        {v.services.map((sid, j) => (
                          <div key={j} className="between">
                            <code translate="no">
                              {driverName(v.drivers[j])}
                              {' · '}
                              {v.endpoints[j]}
                            </code>
                            {button('fg-inspect', '分段测速', 'gauge', 'small plain', sid)}
                          </div>
                        ))}
                        <code translate="no">
                          {'→ '}
                          {target?.target}
                        </code>
                      </div>
                    )
                  })}
              </details>
            )}
          </article>
        )
      })}
    </div>
  )
}
function card(v) {
  const g = v.group
  return (
    <section className="surface block" data-group-id={g.id ?? ''}>
      <div className="between">
        <div className="inline">
          <h2 translate="no">{g.name}</h2>
          {g.paused
            ? status('整组暂停', 'warn')
            : g.automatic
              ? status('自动切换', 'ok')
              : status('手动选择', 'muted')}
        </div>
        <div className="inline">
          {btn('edit', g.id, 'edit')}
          {btn('sync', g.id, 'refresh')}
          {g.paused ? btn('resume', g.id, 'play') : btn('pause', g.id, 'pause')}
          {btn('delete', g.id, 'trash', 'red plain')}
        </div>
      </div>
      <small>
        {g.protocol === 'both' ? 'TCP + UDP' : g.protocol.toUpperCase()}
        {' · '}
        {g.rules.length}
        {' 条规则 · '}
        {g.members.length}
        {' 个成员 · '}
        {at(v.updated)}
      </small>
      {v.warning && notice(v.warning, 'warn')}
      {routes(g, v)}
      <details className="fold">
        <summary>业务规则与入口</summary>
        {g.rules.map((r, index) => {
          const row = v.public?.find(v => v.rule === r.id)
          return (
            <div key={r.id ?? index} className="record between">
              <strong translate="no">{r.name}</strong>
              <span>
                {row?.endpoints?.join('、') || '未分配'}
                {' → '}
                {r.target}
              </span>
              {row?.endpoints?.length > 0 &&
                button('fg-speed', '整链测速', 'gauge', 'small', join(g.id, r.id))}
            </div>
          )
        })}
      </details>
    </section>
  )
}
async function mount() {
  const box = root()
  if (!box) return
  const data = await request(api)
  if (!box.isConnected) return
  box.data = data
  const groups = list(data.groups).sort((a, b) => b.updated - a.updated)
  mountRegion(
    box,
    <>
      {' '}
      {groups.length ? (
        groups.map(card)
      ) : (
        <section className="surface block">
          {empty(
            'route',
            '先选择一套入口模板',
            '添加一个成员可以串联多个转发段。需要主备时再添加第二个成员。自动切换默认关闭。',
            panelAction(),
          )}
        </section>
      )}
      {data.events?.length > 0 && (
        <section className="surface block">
          <h2>切换与同步记录</h2>
          {data.events.slice(0, 50).map((e, index) => (
            <div key={index} className="record between">
              <div>
                <strong>{e.name}</strong>
                {' · '}
                {words[e.action] || e.action}
                <small>
                  {at(e.time)}
                  {' · '}
                  {group(e.id)?.members.find(m => m.id === e.member)?.name || e.member}
                </small>
              </div>
              <div className="inline">
                {status(e.success ? '已确认' : '已回退', e.success ? 'ok' : 'warn')}
                {button('activity', '查看作业', 'stack', 'small plain', 'jobs')}
              </div>
            </div>
          ))}
        </section>
      )}
    </>,
  )
}

const freshStep = () => ({node: '', template: ''})
const freshRule = () => ({id: makeID('r'), name: '', target: '', port: 0})
const member = () => ({id: makeID('m'), name: '', stages: [freshStep()]})
const editButton = (action, text, index) => (
  <button type="button" className="btn small plain" data-change={action ?? ''} data-index={index ?? ''}>
    {text}
  </button>
)
function directions(key, i, n) {
  return (
    <div className="inline">
      {i > 0 && editButton(key + '-up', '上移', i)}
      {i + 1 < n && editButton(key + '-down', '下移', i)}
      {n > 1 && editButton(key + '-remove', '移除', i)}
    </div>
  )
}
function stages(m, templates) {
  return m.stages.map((v, i) => {
    const entries = templates.find(t => t.id === v.template)?.paths?.map(p => p.entry)
    const choices = catalog().nodes.filter(n => !entries || entries.includes(n.id))
    return (
      <section key={i} className="fg-step" draggable="true" data-step={i ?? ''}>
        <div className="between">
          <strong>
            {'第 '}
            {i + 1}
            {' 段'}
          </strong>
          {directions('step', i, m.stages.length)}
        </div>
        <div className="fields">
          {select(
            '转发资源',
            'step_type',
            [
              ['', '主机直转'],
              ...templates
                .filter(t => !t.transport?.proxy_receive)
                .map(t => [t.id, t.name + ' · ' + driverName(t.driver)]),
            ],
            v.template,
          )}
          {select(
            '接收主机',
            'step_node',
            [['', '选择主机'], ...choices.map(n => [n.id, n.name || n.id])],
            v.node,
            'required',
          )}
        </div>
      </section>
    )
  })
}
function renderMembers(g, box) {
  const options = catalog().templates.filter(t => fit(t) && t.protocol === g.protocol)
  mountRegion(
    box,
    <>
      {' '}
      {g.members.map((m, i) => (
        <section key={m.id ?? i} className="fg-member" data-member={i ?? ''}>
          <div className="between">
            <strong>{i === 0 ? '首选成员' : '备用成员 ' + i}</strong>
            {directions('member', i, g.members.length)}
          </div>
          <div className="fields">
            {input('成员名称', 'member_name', m.name, {
              required: true,
              maxLength: '64',
              placeholder: '例如 直连或固定双跳',
            })}
            <label className="check">
              <input
                type="radio"
                name="selected"
                defaultValue={m.id ?? ''}
                defaultChecked={!!(m.id === g.selected)}
                required
              />
              <span>当前成员</span>
            </label>
          </div>
          {stages(m, options)}
          {m.stages.length < 8 && editButton('step-add', '添加下一段', i)}
        </section>
      ))}
      {g.members.length < 8 && editButton('member-add', '添加备用成员', 0)}
    </>,
  )
}
function renderRules(g, box) {
  mountRegion(
    box,
    <>
      {' '}
      {g.rules.map((r, i) => (
        <section key={i} className="fg-rule" data-rule={i ?? ''}>
          <div className="between">
            <strong>
              {'规则 '}
              {i + 1}
            </strong>
            {g.rules.length > 1 && editButton('rule-remove', '移除', i)}
          </div>
          <div className="fields">
            {input('业务名称', 'rule_name', r.name, {required: true, maxLength: '64'})}
            {input('入口端口', 'rule_port', r.port || '', {
              type: 'number',
              min: '1',
              max: '65535',
              placeholder: '自动分配',
            })}
            {input('落地地址与端口', 'rule_target', r.target, {
              required: true,
              placeholder: 'edge.example.org:443',
              spellCheck: 'false',
            })}
          </div>
          <details className="fold" open={!!(r.disabled || r.down_mbps || r.up_mbps)}>
            <summary>限速与停用</summary>
            <div className="fields">
              {input('上传 Mbit/s', 'rule_up', r.up_mbps || '', {type: 'number', min: '0', max: '1000000'})}
              {input('下载 Mbit/s', 'rule_down', r.down_mbps || '', {
                type: 'number',
                min: '0',
                max: '1000000',
              })}
            </div>
            {check('停用此规则', 'rule_off', r.disabled)}
          </details>
        </section>
      ))}
      {g.rules.length < 128 && editButton('rule-add', '添加业务规则', 0)}
    </>,
  )
}

function openGroup(id) {
  const data = loaded()
  if (!data) throw new Error('请等待目录加载完成')
  if (ui.state.revision !== data.revision) throw new Error('目录已变化，请刷新后重试')
  const options = catalog().templates.filter(fit)
  if (!options.length) throw new Error('请先新建一套可用的公共入口模板。')
  const first = member()
  const g = id
    ? structuredClone(group(id))
    : {
        id: makeID('fg'),
        name: '',
        protocol: options[0].protocol,
        front: options[0].id,
        members: [first],
        rules: [freshRule()],
        selected: first.id,
      }
  const draft = () => {
    const area = $('#fg-edit')
    if (!area) return
    const value = (row, s) => $('[name=' + s + ']', row)?.value.trim() || ''
    g.name = value(area, 'group_title')
    g.front = value(area, 'front')
    g.protocol = options.find(t => t.id === g.front)?.protocol || ''
    g.selected = $('[name=selected]:checked', area)?.value || g.members[0].id
    $$('[data-member]', area).forEach((row, i) => {
      const m = g.members[i]
      m.name = value(row, 'member_name')
      m.stages = $$('[data-step]', row).map(step => ({
        node: value(step, 'step_node'),
        template: value(step, 'step_type'),
      }))
    })
    $$('[data-rule]', area).forEach((row, i) => {
      Object.assign(g.rules[i], {
        name: value(row, 'rule_name'),
        port: +value(row, 'rule_port'),
        target: value(row, 'rule_target'),
        up_mbps: +value(row, 'rule_up'),
        down_mbps: +value(row, 'rule_down'),
        disabled: $('[name=rule_off]', row).checked,
      })
    })
    g.automatic = $('[name=automatic]', area).checked
    g.failback = $('[name=failback]', area).checked
    g.fail_seconds = +value(area, 'fail_seconds')
    g.recover_seconds = +value(area, 'recover_seconds')
    g.probe = value(area, 'probe')
  }
  const seconds = {type: 'number', min: '10', max: '86400', step: '1', required: true}
  open({
    title: id ? words.edit : words.create,
    wide: true,
    apply: '预览整组',
    body: (
      <div id="fg-edit">
        <div className="fields">
          {input('组名', 'group_title', g.name, {required: true, maxLength: '64'})}
          {select(
            '公共入口模板',
            'front',
            options.map(t => [
              t.id,
              (t.name || t.id) + ' · ' + driverName(t.driver) + ' · ' + t.protocol.toUpperCase(),
            ]),
            g.front,
            'required',
          )}
        </div>
        <h3>成员与路径</h3>
        <p>
          先选公共入口，再按流向添加各段。可以拖动同一成员的转发段调整顺序。每个内部监听只允许相邻上游登记的出口
          IP。
        </p>
        <div id="fg-members"></div>
        <h3>业务规则</h3>
        <p>每个端口只填写一次。所有成员复用同一落地，内部端口由系统分配。</p>
        <div id="fg-rules"></div>
        <div className="fg-mode">
          {check(
            '自动切换',
            'automatic',
            g.automatic,
            '默认手动。开启后，控制器定时核对持续故障和恢复时间，只有已确认的成员可接替。',
          )}
          <fieldset id="fg-window">
            {check('首选恢复后自动回切', 'failback', g.failback)}
            <div className="fields">
              {input('连续失败（秒）', 'fail_seconds', g.fail_seconds || 60, seconds)}
              {input('连续恢复（秒）', 'recover_seconds', g.recover_seconds || 90, seconds)}
            </div>
          </fieldset>
          {select(
            '成员检查依据',
            'probe',
            [
              ['', '节点回执和调度额度'],
              ['tcp', '另需最近的 TCPing 成功记录'],
              ['ping', '另需最近的 Ping 成功记录'],
            ],
            g.probe || '',
          )}
          <small>额外检查使用各段已授权的监控记录，不会自行探测新地址。缺少样本时不选该成员。</small>
        </div>
      </div>
    ),
    confirm: () => {
      draft()
      return review(data, id ? 'edit' : 'create', g)
    },
  })
  const area = $('#fg-edit'),
    branches = $('#fg-members'),
    rules = $('#fg-rules')
  const show = () => {
    const window = $('#fg-window')
    window.hidden = window.disabled = !$('[name=automatic]', area).checked
  }
  show()
  renderMembers(g, branches)
  renderRules(g, rules)
  area.onchange = e => {
    if (e.target.name === 'automatic') show()
    if (e.target.name === 'front' || e.target.name === 'step_type') {
      draft()
      if (e.target.name === 'step_type') {
        const m = e.target.closest('[data-member]'),
          i = e.target.closest('[data-step]').dataset.step
        const step = g.members[+m.dataset.member].stages[+i]
        const selected = options.find(t => t.id === step.template)
        if (selected && !selected.paths.some(p => p.entry === step.node))
          step.node = selected.paths.length === 1 ? selected.paths[0].entry : ''
      }
      renderMembers(g, branches)
    }
  }
  area.onclick = e => {
    const el = e.target.closest('[data-change]')
    if (!el) return
    draft()
    const [type, action] = el.dataset.change.split('-'),
      i = Number(el.dataset.index)
    const collection =
      type === 'rule'
        ? g.rules
        : type === 'member'
          ? g.members
          : g.members[+el.closest('[data-member]').dataset.member].stages
    if (action === 'remove') collection.splice(i, 1)
    else if (action === 'add')
      collection.push(type === 'rule' ? freshRule() : type === 'member' ? member() : freshStep())
    else collection.splice(i + (action === 'up' ? -1 : 1), 0, collection.splice(i, 1)[0])
    if (!g.members.some(m => m.id === g.selected)) g.selected = g.members[0].id
    if (type === 'rule') renderRules(g, rules)
    else renderMembers(g, branches)
  }
  let moving
  branches.ondragstart = e => {
    const item = e.target.closest('[data-step]')
    moving = item
    if (!item) return
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', item.dataset.step)
  }
  branches.ondragend = () => {
    moving = null
  }
  branches.ondragover = e => {
    if (moving) e.preventDefault()
  }
  branches.ondrop = e => {
    const target = e.target.closest('[data-step]')
    if (!moving || !target || moving === target || moving.parentElement !== target.parentElement) return
    e.preventDefault()
    draft()
    const steps = g.members[+target.closest('[data-member]').dataset.member].stages
    steps.splice(+target.dataset.step, 0, steps.splice(+moving.dataset.step, 1)[0])
    moving = null
    renderMembers(g, branches)
  }
}
async function review(data, action, g) {
  const p = await request(api + '/preview', {
    action,
    revision: data.revision,
    version: data.version,
    group: g,
  })
  const proposed = p.state.group
  const retiring = action === 'delete' || proposed.paused
  ask(
    words[action],
    <>
      {' '}
      {details([
        ['组名', proposed.name],
        ['当前成员', proposed.members.find(m => m.id === proposed.selected)?.name],
        ['调整节点', p.nodes?.join('、') || '无'],
        ['自动切换', proposed.automatic ? '开启' : '关闭'],
      ])}
      {retiring ? (
        notice('将关闭本组公共入口和所有内部子规则，释放关联端口。', 'warn')
      ) : (
        <>
          {' '}
          <h3>确认后的入口</h3>
          {p.public?.map(r => (
            <p>
              <code translate="no">
                {r.endpoint}
                {' → '}
                {r.target}
              </code>
            </p>
          ))}
          {p.state.traces?.map(v => (
            <div className="record">
              <strong translate="no">{proposed.members.find(m => m.id === v.member)?.name}</strong>
              <p translate="no">
                {v.endpoints.join(' → ')}
                {' → '}
                {proposed.rules.find(r => r.id === v.rule)?.target}
              </p>
            </div>
          ))}
          {notice(
            '所有成员的内部监听会同时就绪。公共入口只向当前成员发送业务。切换会中断受影响的入口连接。',
            'warn',
          )}
        </>
      )}
      <details className="fold">
        <summary>配置变更明细</summary>
        {p.changes?.map(s => (
          <p translate="no">{s}</p>
        ))}
      </details>
    </>,
    '确认下发',
    async () => {
      const result = await request(api + '/apply', {ticket: p.ticket})
      trackJob(result, {label: words[action], item: proposed})
      close()
      notify(result.status === 'succeeded' ? '整组配置已生效' : '变更已提交，等待节点确认')
      await ui.refresh()
    },
    retiring,
  )
}

function measure(value) {
  const [id, rule] = value.split('/'),
    data = loaded(),
    g = group(id)
  const template = catalog().templates.find(t => t.id === g.front)
  const entries = template?.paths.map(p => [p.entry, labels('nodes', p.entry)]) || []
  const protocols = (g.protocol === 'both' ? ['tcp', 'udp'] : [g.protocol]).map(v => [v, v.toUpperCase()])
  open({
    title: '整链测速',
    apply: '核对测速路径',
    body: (
      <>
        {' '}
        {select('发起入口', 'entry', entries, entries[0]?.[0])}
        {select('测速协议', 'protocol', protocols, protocols[0][0])}
        {notice(
          '使用已授权的专用测速端口，流量止于最后一台自管主机。测量各段主机间的可用带宽，不会向业务落地发送测试数据。',
        )}
      </>
    ),
    confirm: async form => {
      const input = {
        id,
        rule,
        version: data.version,
        revision: data.revision,
        entry: form.get('entry'),
        protocol: form.get('protocol'),
      }
      const summary = await request(api + '/speed', input)
      const flow = summary.speed
      ask(
        '确认整链测速',
        <>
          {' '}
          <p>
            {input.protocol.toUpperCase()}
            {' · 8 Mbit/s · 每个方向 3 秒'}
          </p>
          {flow.path.map((edge, index) => (
            <div key={index} className="record">
              <strong>
                {labels('nodes', edge.from)}
                {' → '}
                {labels('nodes', edge.to)}
              </strong>
              <small>
                {edge.endpoint}
                {' · 测速端口 '}
                {edge.probe_port}
              </small>
            </div>
          ))}
          <p>
            {'各段双向合计 '}
            {((flow.bytes_per_direction * flow.path.length * 2) / 1048576).toFixed(2)}
            {' MiB'}
          </p>
        </>,
        '确认并开始',
        async () => {
          const result = await request(api + '/speed', {...input, confirm: true})
          close()
          notify('整链测速已提交，请在最近测试中查看进度。')
          ui.inspectSegment = {
            id: result.service_id,
            entry: result.entry,
            kind: result.kind || input.protocol + '-chain-rate',
            task: result.id,
          }
          location.hash = 'observe'
        },
        false,
      )
    },
  })
}
const actions = {
  'fg-speed': measure,
  'fg-fetch': mount,
  'fg-edit': openGroup,
  'fg-create': () => openGroup(''),
  'fg-inspect': id => {
    const route = ui.state.plan.routes.find(r => r.service_id === id)
    if (!route) throw new Error('子规则已改变，请刷新')
    ui.inspectSegment = {id, entry: route.entry}
    location.hash = 'observe'
  },
}
for (const key of ['switch', 'sync', 'pause', 'resume', 'delete']) {
  actions['fg-' + key] = v => {
    const [id, selected] = v.split('/')
    return review(loaded(), key, {id, selected})
  }
}
export default {
  id: 'forward-groups',
  label: '转发链与主备组',
  icon: 'route',
  group: '转发管理',
  view,
  mount,
  actions,
}
