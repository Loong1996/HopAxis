import {mountRegion} from './react-root.js'
import {profileActions} from './dns-credentials.js'
import {
  $,
  title,
  icon,
  button,
  tool,
  select,
  input,
  check,
  notice,
  empty,
  stamp,
  details,
  size,
} from './ui.js'
import {ui, catalog, node, name, request, find} from './state.js'
import {open, close, ask, notify, report} from './sheet.js'
export {world} from './route-earth.js'
export function locationFields(item) {
  return (
    <details className="fold">
      <summary>地图位置</summary>
      <p>手动标注经纬度。留空时不在地图上定位，不向外部服务发送地址。</p>
      <div className="fields">
        {input('纬度', 'latitude', item.location?.latitude ?? '', {
          type: 'number',
          min: '-90',
          max: '90',
          step: 'any',
        })}
        {input('经度', 'longitude', item.location?.longitude ?? '', {
          type: 'number',
          min: '-180',
          max: '180',
          step: 'any',
        })}
      </div>
    </details>
  )
}
export function getLocation(d) {
  const x = d.get('longitude'),
    y = d.get('latitude')
  if (!x && !y) return undefined
  if (!x || !y) throw new Error('请填写完整的经纬度或同时留空。')
  return {longitude: +x, latitude: +y}
}
let cfg
function dnsView() {
  cfg = null
  return (
    <>
      {' '}
      {title(
        '动态 DNS',
        '按优先级发布入口地址。绑定线路后，依据已应用的监听、现有探测结果和额度筛选节点。',
        <div className="actions" id="dns-actions"></div>,
      )}
      <section className="surface block" id="dns-list" aria-live="polite">
        正在载入…
      </section>
    </>
  )
}
function dnsRecord({rule: r, last, checked, address, error, results, active_member}) {
  const group = (catalog().entry_groups || []).find(g => g.id === r.entry_group)
  const order = (r.entry_group ? group?.nodes : r.nodes) || []
  const label = group ? (group.name || group.id) + ' · ' : ''
  const probe = r.service_id
    ? name('services', r.service_id) + ' · ' + (r.probe === 'ping' ? 'Ping' : 'TCPing')
    : '仅检查节点在线状态'
  const rows = [
    ['状态', r.enabled ? '已启用' : '未启用'],
    ['地址来源', label + order.map(id => name('nodes', id)).join(' → ')],
    ['健康依据', probe],
    ['每类地址上限', r.max_answers || 1],
    ['观察窗口', '故障 ' + (r.fail_seconds || 0) + ' 秒 · 恢复 ' + (r.recover_seconds || 0) + ' 秒'],
    ['优先级', r.no_failback ? '保留可用成员，不主动回切' : '恢复后优先回切'],
    ['最近检查', stamp(checked || last)],
  ]
  if (r.ttl || r.line || r.line_id)
    rows.push([
      'TTL 与解析线路',
      [r.ttl ? r.ttl + ' 秒' : '默认', r.line || '默认线路', r.line_id || ''].filter(Boolean).join(' · '),
    ])
  rows.push(
    ['取址顺序', r.interfaces_only ? '仅网卡公网候选' : '手填对外 IP 优先，再取网卡公网候选'],
    ['成员地址', r.all_addresses ? '按上限同步全部匹配地址' : '每台每族取一个地址'],
  )
  if (r.family === 'A+AAAA') rows.push(['双栈策略', r.same_member ? '跟随同一活动成员' : '按地址族独立选择'])
  if (r.same_member)
    rows.push(
      ['最近确认成员', active_member ? name('nodes', active_member) : '尚未确认'],
      ['缺族处理', r.clear_missing ? '确认新值后清理本任务旧值' : '保留原记录'],
    )
  if (!results) rows.push(['地址', address || '—'])
  return (
    <div className="record">
      <div className="between">
        <strong>
          {r.name === '@' ? '' : r.name + '.'}
          {r.zone}
          {' · '}
          {r.family}
        </strong>
        <div className="inline">
          {r.enabled && button('sync-dns', '同步', 'refresh', 'small', r.id)}
          {tool('edit-dns', '编辑', 'edit', r.id)}
          {tool('delete-dns', '移除', 'trash', r.id, 'red')}
        </div>
      </div>
      {details(rows)}
      {Object.entries(results || {}).map(([family, f]) => (
        <details key={family} className="fold">
          <summary>
            {family}
            {' · '}
            {f.published?.map(p => p.address).join('、') || (f.cleared ? '已清理旧值' : '尚无成功记录')}
          </summary>
          <small>
            {'最近成功同步 · '}
            {stamp(f.last)}
          </small>
          {f.note && notice(f.note, f.published?.length ? 'warn' : '')}
          {(f.members || []).map((m, index) => {
            const active = f.published?.some(a => a.node === m.node && a.address === m.address)
            return (
              <div key={index} className="dns-choice">
                <span>
                  {name('nodes', m.node)}
                  {' · '}
                  {m.address || '—'}
                  <br />
                  <small>
                    {m.reason || (active ? '已发布' : '可用备选')}
                    {' · 自 '}
                    {stamp(m.since)}
                    {m.probe_at && ' · 探测于 ' + stamp(m.probe_at)}
                  </small>
                </span>
              </div>
            )
          })}
        </details>
      ))}
      {error && notice(error, 'bad')}
    </div>
  )
}
async function mountDNS() {
  const el = $('#dns-list')
  if (!el) return
  const data = await request('/dns')
  if (!el.isConnected) return
  cfg = data
  const profiles = Object.values(data.profiles)
  const ready = profiles.some(Boolean)
  const hosts = catalog().nodes.length > 0
  const next = !ready
    ? button('dns-start', '添加服务商', 'add', 'primary')
    : !hosts
      ? button('new-nodes', '接入节点', 'add', 'primary')
      : button('new-dns', '新建记录', 'add', 'primary')
  const hasRules = !!data.rules?.length
  const setup = !ready || !hosts
  mountRegion(
    $('#dns-actions'),
    <>
      {' '}
      {profiles.length > 0 && button('dns-profiles', '服务商配置', 'settings')}
      {(!setup || hasRules) && next}
    </>,
  )
  const prompt = !ready
    ? '保存服务商凭据后，即可为域名创建同步记录。'
    : '先接入提供地址的节点，再创建同步记录。'
  mountRegion(
    el,
    <>
      {' '}
      {hasRules ? (
        <>
          {' '}
          {setup && notice(prompt, 'warn')}
          {data.rules.map(dnsRecord)}
        </>
      ) : (
        empty('globe', '暂无记录', setup ? prompt : '为专用域名创建单值、双栈或多值同步任务。', setup && next)
      )}
      {!ready && (
        <div className="actions">
          {button('settings-edit', '添加 DNS Webhook', 'link', 'small', 'dns-webhooks')}
        </div>
      )}
    </>,
  )
  return data
}
function editDNS(id, preferred) {
  if (!cfg || !Object.values(cfg.profiles).some(Boolean)) throw new Error('请先添加服务商配置。')
  const item = cfg.rules?.find(x => x.rule.id === id)?.rule || {}
  const nodes = catalog().nodes
  const groups = catalog().entry_groups || []
  const services = catalog().services.filter(s => !s.disabled || s.id === item.service_id)
  const profiles = Object.entries(cfg.profiles)
    .filter(([, v]) => v)
    .map(([k, v]) => [k, k + ' · ' + v])
  if (item.profile && !cfg.profiles[item.profile])
    profiles.unshift([item.profile, item.profile + ' · 凭据不可用'])
  if (!nodes.length) throw new Error('请先登记提供地址的节点。')
  const picked = [...(item.nodes || [])]
  const row = n => {
    if (!n) return ''
    const p = node(n.id).resources?.primary
    const extra = [p?.ipv4?.selected, p?.ipv6?.selected].filter(ip => ip && ip !== n.address)
    return [n.name || n.id, n.address, ...extra].join(' · ')
  }
  const describe = id => row(nodes.find(n => n.id === id)) || id
  function choices(focusIndex) {
    const el = $('#dns-priority')
    const group = groups.find(g => g.id === groupField.value)
    if (group) {
      mountRegion(
        el,
        <>
          {' '}
          {group.nodes.map((id, i) => (
            <div key={id} className="dns-choice">
              <small>{i + 1}</small>
              <span>{describe(id)}</span>
            </div>
          ))}
          {notice('跟随入口组成员和排序，最多 16 个节点。绑定业务线路后会核对实际监听。')}
        </>,
      )
      return
    }
    const rest = nodes.filter(n => !picked.includes(n.id))
    mountRegion(
      el,
      <>
        {' '}
        {picked.map((id, i) => (
          <div key={id} className="dns-choice">
            <small>{i + 1}</small>
            <span>{describe(id)}</span>
            {i > 0 && tool('move-dns', '上移', 'up', i)}
            {tool('drop-dns', '移除', 'close', i)}
          </div>
        ))}
        {rest.length > 0 &&
          picked.length < 16 &&
          select('', 'dns-picker', [['', '选择节点'], ...rest.map(n => [n.id, row(n)])], '', {
            'aria-label': '选择节点',
          })}
      </>,
    )
    const selectNode = $('select', el)
    if (selectNode)
      selectNode.onchange = () => {
        if (!selectNode.value) return
        picked.push(selectNode.value)
        choices(picked.length)
      }
    if (focusIndex != null) {
      const target =
        $('.dns-choice:nth-child(' + (focusIndex + 1) + ') button', el) || selectNode || $('button', el)
      target?.focus()
    }
  }
  open({
    title: '动态 DNS 记录',
    apply: '保存',
    body: (
      <>
        {' '}
        {select('服务商配置', 'profile', profiles, item.profile || preferred)}
        <div className="fields">
          {input('区域', 'zone', item.zone, {placeholder: 'example.com', required: true})}
          {input('记录名', 'record', item.name || '@', {required: true})}
        </div>
        <div className="fields">
          {select(
            '记录类型',
            'family',
            [
              ['A', 'IPv4 · A'],
              ['AAAA', 'IPv6 · AAAA'],
              ['A+AAAA', '双栈 · A + AAAA'],
            ],
            item.family,
          )}
          {input(
            '每类地址上限',
            'max_answers',
            item.max_answers || 1,
            {type: 'number', required: true, min: '1', max: '16'},
            '填 1 只发布首选。按成员和地址顺序选取，最多 16 个。',
          )}
        </div>
        <details className="fold" open={!!(item.line || item.line_id || item.ttl)}>
          <summary>TTL 与解析线路</summary>
          <div className="fields">
            {input(
              'TTL（秒）',
              'ttl',
              item.ttl || '',
              {type: 'number', min: '1', max: '86400', placeholder: '300'},
              '留空使用默认值或沿用原记录。',
            )}
            {input(
              '解析线路',
              'line',
              item.line || '',
              {maxLength: '48'},
              '阿里云、华为云填线路代码。DNSPod 填线路名称。',
            )}
            {input(
              '解析线路 ID',
              'line_id',
              item.line_id || '',
              {maxLength: '64'},
              '仅 DNSPod 或 Webhook。填写后优先使用 ID。',
            )}
          </div>
        </details>
        <div id="dns-dual">
          {check(
            '双栈跟随同一活动成员',
            'same_member',
            !!item.same_member,
            '按节点优先级选择，两个地址族不从不同入口拼接。单族监听只发布匹配的一族。',
          )}
          <div id="dns-clear">
            {check(
              '清理活动成员缺少的地址族',
              'clear_missing',
              !!item.clear_missing,
              '仅在另一族已确认后，清理本任务登记的旧值。Webhook 须支持条件清理。',
            )}
          </div>
        </div>
        <div>
          <h3 data-i18n="">地址来源</h3>
          {check(
            '仅使用网卡公网候选',
            'interfaces_only',
            !!item.interfaces_only,
            '勾选后跟随网卡主地址。默认先用手填对外 IP，再从近期网卡采样取值。',
          )}
          <div id="dns-all">
            {check(
              '同步每台入口的全部匹配地址',
              'all_addresses',
              !!item.all_addresses,
              '主地址优先，按每类上限去重。默认每台每族最多取一个。',
            )}
          </div>
          {select(
            '入口优先级',
            'entry_group',
            [
              ['', '手动选择节点'],
              ...groups.map(g => [g.id, (g.name || g.id) + ' · ' + g.nodes.length + ' 台']),
            ],
            item.entry_group,
          )}
          <small data-i18n="">首选节点排在最上面。只选一台时不切换。</small>
          <div id="dns-priority"></div>
        </div>
        <div className="fields">
          {select(
            '绑定线路',
            'service_id',
            [['', '仅节点在线状态'], ...services.map(s => [s.id, (s.name || s.id) + ' · ' + s.id])],
            item.service_id,
          )}
          {select(
            '已有探测结果',
            'probe',
            [
              ['tcp', 'TCPing'],
              ['ping', 'Ping'],
            ],
            item.probe,
          )}
        </div>
        {check(
          '独立发布节点地址，无需绑定线路',
          'address_only',
          !!item.address_only,
          '仅核对已登记节点的在线与额度状态。支持多值、双栈或入口组。无业务监听证明时不自动清理缺少的地址族。',
        )}
        <div className="fields">
          {input('故障观察（秒）', 'fail_seconds', item.fail_seconds || 0, {
            type: 'number',
            required: true,
            min: '0',
            max: '86400',
          })}
          {input('恢复观察（秒）', 'recover_seconds', item.recover_seconds || 0, {
            type: 'number',
            required: true,
            min: '0',
            max: '86400',
          })}
        </div>
        {check(
          '保留可用成员，不主动回切',
          'no_failback',
          !!item.no_failback,
          '默认恢复后按优先级回切。每分钟检查一次，0 秒表示无需等待。',
        )}
        <div id="dns-scope"></div>
        {check('启用定时同步，允许更新 DNS', 'enabled', !!item.enabled)}
      </>
    ),
    confirm: async d => {
      const entry_group = d.get('entry_group'),
        service_id = d.get('service_id'),
        profile = d.get('profile')
      const family = d.get('family'),
        max_answers = +d.get('max_answers'),
        managed = family === 'A+AAAA' || max_answers > 1
      const same_member = d.has('same_member'),
        clear_missing = d.has('clear_missing'),
        all_addresses = d.has('all_addresses')
      if (same_member && max_answers > 1 && !all_addresses)
        throw new Error('同一活动成员每族默认只发布一个地址，请把上限改为 1 或勾选同步全部匹配地址。')
      if (!entry_group && !picked.length) throw new Error('请选择至少一台节点。')
      if (entry_group && groups.find(g => g.id === entry_group).nodes.length > 16)
        throw new Error('动态 DNS 最多可使用 16 个入口，请选择较小的组。')
      const ttl = Number(d.get('ttl')),
        line = (d.get('line') || '').trim(),
        line_id = (d.get('line_id') || '').trim(),
        address_only = d.has('address_only')
      if ((entry_group || managed || line || line_id) && !service_id && !address_only)
        throw new Error('请绑定业务线路，或明确选择独立发布节点地址。')
      await request('/dns', {
        id: item.id || '',
        profile,
        zone: d.get('zone').trim().toLowerCase(),
        name: d.get('record').trim().toLowerCase(),
        family,
        max_answers,
        ...(ttl && {ttl}),
        ...(line && {line}),
        ...(line_id && {line_id}),
        ...(address_only && {address_only}),
        ...(same_member && {same_member}),
        ...(clear_missing && {clear_missing}),
        ...(all_addresses && {all_addresses}),
        ...(d.has('interfaces_only') && {interfaces_only: true}),
        entry_group,
        nodes: entry_group ? [] : picked,
        service_id,
        probe: service_id ? d.get('probe') : '',
        fail_seconds: +d.get('fail_seconds'),
        recover_seconds: +d.get('recover_seconds'),
        no_failback: d.has('no_failback'),
        enabled: d.has('enabled'),
      })
      close()
      notify('DNS 设置已保存')
      await mountDNS()
    },
  })
  const field = key => $('#sheet [name="' + key + '"]')
  const groupField = field('entry_group')
  groupField.onchange = () => choices()
  function scope() {
    const bound = !!field('service_id').value
    field('probe').disabled = bound === false
    field('address_only').disabled = bound
    if (bound) field('address_only').checked = false
    const provider = cfg.profiles[field('profile').value]
    for (const [key, allowed] of [
      ['line', provider !== 'cloudflare'],
      ['line_id', ['dnspod', 'webhook'].includes(provider)],
    ]) {
      field(key).disabled = field(key).closest('label').hidden = !allowed
    }
    const dual = field('family').value === 'A+AAAA',
      multiple = +field('max_answers').value > 1
    $('#dns-dual').hidden = field('same_member').disabled = !dual
    if (!dual) field('same_member').checked = false
    const same = dual && field('same_member').checked
    if (!same || field('address_only').checked) field('clear_missing').checked = false
    $('#dns-clear').hidden = field('clear_missing').disabled = !same || field('address_only').checked
    $('#dns-all').hidden = field('all_addresses').disabled = !multiple
    if (!multiple) field('all_addresses').checked = false
    mountRegion(
      $('#dns-scope'),
      notice(
        same
          ? field('clear_missing').checked
            ? '授权清理本任务缺少的地址族。先确认活动成员的新值，再校验并删除上一成员的旧记录。所有成员不可用时不清理。'
            : '双栈只选择一个活动成员。若它只监听一族，另一族会保留旧记录，可能继续指向其他入口。'
          : dual || multiple || field('address_only').checked || field('line').value || field('line_id').value
            ? '请使用专用空记录。各地址族独立更新，遇到未知记录或没有可用地址时保留原值。'
            : '只授权专用单值记录。启用后允许替换对应类型的原地址，无可用地址时保留原值。',
        'warn',
      ),
    )
  }
  for (const key of [
    'profile',
    'line',
    'line_id',
    'address_only',
    'family',
    'max_answers',
    'service_id',
    'same_member',
    'clear_missing',
  ])
    field(key).oninput = scope
  scope()
  const priority = $('#dns-priority')
  priority.addEventListener('click', e => {
    const btn = e.target.closest('button[data-do]')
    if (!btn || ui.busy) return
    const i = Number(btn.dataset.id)
    if (btn.dataset.do === 'move-dns' && i > 0) {
      picked.splice(i - 1, 0, ...picked.splice(i, 1))
      choices(i - 1)
    } else if (btn.dataset.do === 'drop-dns') {
      picked.splice(i, 1)
      choices(i)
    }
  })
  choices()
}
function startRecord() {
  if (!catalog().nodes.length) return null
  return profile => {
    if (catalog().nodes.length) editDNS('', profile)
  }
}
window.addEventListener('configuration-saved', event => {
  if (event.detail === 'dns-webhooks' && $('#dns-actions')) {
    const inList = !!document.querySelector('#sheet [data-dns-targets]')
    mountDNS()
      .then(data => {
        if (data && inList && document.querySelector('#sheet [data-dns-targets]'))
          dns.actions['dns-profiles']()
      })
      .catch(report)
  }
})
export const dns = {
  id: 'dns',
  label: '动态 DNS',
  icon: 'dns',
  group: '网络资源',
  view: dnsView,
  mount: mountDNS,
  actions: {
    ...profileActions(() => cfg, mountDNS, startRecord),
    'new-dns': () => editDNS(),
    'edit-dns': id => editDNS(id),
    'delete-dns': id =>
      ask('移除同步任务', '这会停止后续同步，已有 DNS 记录保持不变。', '确认移除', async () => {
        await request('/dns/' + id, undefined, 'DELETE')
        close()
        notify('任务已移除')
        await mountDNS()
      }),
    'sync-dns': id =>
      ask(
        '同步 DNS',
        cfg?.rules?.find(x => x.rule.id === id)?.rule?.clear_missing
          ? '按当前健康状态和观察窗口选择活动成员。确认新地址后，允许清理该成员未监听地址族的本任务旧记录。'
          : '按当前健康状态和观察窗口核对已授权的记录。某个地址族无可用地址时会单独保留原值。',
        '确认同步',
        async () => {
          try {
            await request('/dns/' + id + '/sync', {})
            close()
            notify('同步检查通过')
          } finally {
            await mountDNS()
          }
        },
        false,
      ),
  },
}
