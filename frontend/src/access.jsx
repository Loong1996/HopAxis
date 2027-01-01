import {mountRegion, textPart} from './react-root.js'
import {$, $$, button, tool, tabs, title, notice, icon, makeID, select, stamp} from './ui.js'
import {ui, catalog, request, node} from './state.js'
import {open, ask, back, close, notify} from './sheet.js'
import {edit, preview} from './changes.js'
import {t} from './console-preferences.js'
import {accessGroups, accessName, updateAccess} from './access-fields.js'
import {checkForm, domains, editPolicy, policyList, ruleActions} from './access-rules.js'
import {offlineData} from './region-labels.js'

const root = () => $('#ac-work')
const refs = (id, c = catalog()) => c.templates.filter(v => v.access_group === id)
const group = id => accessGroups().find(g => g.id === id)
const egressRefs = (id, c = catalog()) => c.services.filter(s => s.self?.policy?.access_group === id)
const initial = () => ({name: '', default: 'deny', rules: [{action: 'allow'}]})
let selected = '',
  tab = 'groups'

function view() {
  const n = accessGroups().length
  return (
    <>
      {' '}
      {title(
        t('访问控制'),
        t('规则组可用于入口来源或客户自填落地。IX 自动按上一跳授权。'),
        button('ac-new', t('新建规则组'), 'add', 'primary'),
      )}
      <section className="surface ac-work" id="ac-work">
        <div className="ac-bar">
          {tabs('ac-tab', {groups: t('规则组') + ' ' + n, dns: t('域名解析')}, tab, t('访问控制'))}
          {tool('ac-refresh', t('刷新'), 'refresh')}
        </div>
        <div id="ac-content" aria-live="polite"></div>
      </section>
    </>
  )
}

const choices = [
  ['home', 'dns', '家庭宽带与 DDNS', '填写域名，跟随公网地址变化。'],
  ['location', 'globe', '按地域和运营商', '先选地区，再限定运营商或 ASN。'],
  ['deny', 'lock', '黑名单例外', '拒绝指定来源，其他来源正常访问。'],
]
function startHere() {
  return (
    <div className="ac-start">
      <h2>{t('从常用策略开始')}</h2>
      <p>{t('规则组保存后可以绑定多个模板。已有手填来源保持原样。')}</p>
      {choices.map(([id, glyph, name, hint]) => (
        <button key={id} type="button" data-do="ac-preset" data-id={id ?? ''}>
          {icon(glyph)}
          <span>
            <strong>{t(name)}</strong>
            <small>{t(hint)}</small>
          </span>
          {icon('next')}
        </button>
      ))}
    </div>
  )
}
function nodeStatus(name, meta) {
  const rows = Object.entries(meta.nodes || {}).filter(
    ([id, d]) => d.names.includes(name) && catalog().nodes.some(n => n.id === id),
  )
  if (!rows.length) return ''
  return (
    <div className="ac-nodes">
      {rows.map(([id, v]) => {
        const label = !node(id).online ? '离线，沿用本机记录' : v.confirmed ? '已同步' : '等待回执'
        return (
          <small key={id}>
            <span data-i18n-skip="">{catalog().nodes.find(n => n.id === id)?.name || id}</span>
            {' · '}
            {t(label)}
          </small>
        )
      })}
    </div>
  )
}

const reason = {
  timeout: '查询超时',
  empty: '无地址记录',
  invalid: '地址不合法',
  failed: '解析失败',
  overflow: '超出地址数量上限',
  cleared: '已清除旧地址',
}
function family(name, key, data, refreshing) {
  const ips = data.ips || [],
    stale = data.error && ips.length
  const label = stale
    ? t('沿用上次结果')
    : data.error
      ? t(reason[data.error] || '解析失败')
      : ips.length
        ? t('已解析')
        : data.absent
          ? t('此地址族无记录')
          : t('等待解析')
  return (
    <section className="ac-family">
      <div className="between">
        <strong>{key === 'ipv4' ? 'IPv4 · A' : 'IPv6 · AAAA'}</strong>
        <span className={'ac-tag ' + textPart(data.error ? 'stale' : ips.length ? 'allow' : '')}>
          {label}
        </span>
      </div>
      {ips.map((ip, index) => (
        <code key={index} data-i18n-skip="">
          {ip}
        </code>
      ))}
      {data.success && (
        <small>
          {t('最近成功')}
          {'　'}
          {stamp(data.success * 1000)}
        </small>
      )}
      {stale ? (
        <div className="between">
          <small>{t(reason[data.error] || '解析失败')}</small>
          {!refreshing && button('ac-forget', t('清除旧地址'), 'trash', 'small plain red', key + '|' + name)}
        </div>
      ) : (
        ''
      )}
    </section>
  )
}
function dnsRows(meta, only) {
  const rows = Object.entries(meta.dns || {})
    .filter(([name]) => !only || only.includes(name))
    .sort(([a], [b]) => a.localeCompare(b))
  if (!rows.length)
    return <p className="ac-no-dns">{t('保存含域名的规则组后，这里会显示对应的 IPv4 和 IPv6 地址。')}</p>
  return (
    <div className="ac-dns">
      <small>{t('每分钟分别刷新 A 和 AAAA。查询失败或返回空结果时，保留该地址族上次成功的全部地址。')}</small>
      {rows.map(([name, record], index) => (
        <article key={index}>
          <div className="between">
            <div>
              <h3 data-i18n-skip="">{name}</h3>
              <small>
                {t('最近检查')}
                {'　'}
                {stamp(record.checked * 1000)}
              </small>
            </div>
            {meta.pending[name] ? (
              <small role="status">{t('解析中…')}</small>
            ) : (
              button('ac-resolve', t('立即解析'), 'refresh', 'small', name)
            )}
          </div>
          <div className="ac-pair">
            {family(name, 'ipv4', record.ipv4, meta.pending[name])}
            {family(name, 'ipv6', record.ipv6, meta.pending[name])}
          </div>
          {nodeStatus(name, meta)}
        </article>
      ))}
    </div>
  )
}
function selection(g, meta) {
  const used = refs(g.id),
    by = new Set(used.map(t => t.id)),
    count = catalog().services.filter(s => by.has(s.template_id)).length
  const lookup = domains(g),
    destinations = egressRefs(g.id)
  return (
    <div className="ac-summary">
      <div className="between">
        <h2 data-i18n-skip="">{g.name}</h2>
        <div className="actions">
          {button('ac-edit', t('编辑规则'), 'edit', 'small', g.id)}
          {tool('ac-clone', t('复制规则组'), 'copy', g.id)}
          {tool('ac-remove', t('删除规则组'), 'trash', g.id, 'red')}
        </div>
      </div>
      <small>{t('按顺序检查，命中第一条后停止。')}</small>
      {policyList(g)}
      {checkForm()}
      <div className="between">
        <h3>
          {t('关联模板')}
          {' · '}
          {used.length}
        </h3>
        {button('ac-bind', t('应用到模板'), 'link', 'small', g.id)}
      </div>
      <div className="ac-links">
        {used.map(v => button('edit-templates', v.name, 'layers', 'plain small', v.id))}
        <small>{used.length ? count + ' ' + t('条关联线路') : t('此组尚未用于任何入口。')}</small>
      </div>
      {destinations.length > 0 && (
        <details className="fold">
          <summary>
            {t('自助落地规则')}
            {' · '}
            {destinations.length}
          </summary>
          <p data-i18n-skip="">{destinations.map(v => v.name).join('、')}</p>
        </details>
      )}
      {lookup.length > 0 && (
        <>
          {' '}
          <h3>{t('域名解析')}</h3>
          {dnsRows(meta, lookup)}
        </>
      )}
    </div>
  )
}
function draw(host) {
  if (!host?.isConnected || !host.meta) return
  const meta = host.meta,
    groups = accessGroups(),
    g = group(selected) || groups[0]
  selected = g?.id || ''
  const panel = $('#ac-content', host)
  mountRegion(
    panel,
    tab === 'dns' ? (
      dnsRows(meta)
    ) : !g ? (
      startHere()
    ) : (
      <div className="ac-split">
        <div className="ac-side">
          <label className="ac-search">
            {icon('search')}
            <input
              type="search"
              aria-label={t('搜索规则组') ?? ''}
              placeholder={t('搜索规则组') ?? ''}
              maxLength="120"
              defaultValue={(host.query || '') ?? ''}
            />
          </label>
          <div className="ac-groups">
            {groups.map((item, index) => (
              <button
                key={item.id ?? index}
                type="button"
                data-do="ac-pick"
                data-id={item.id ?? ''}
                aria-pressed={String(item.id === selected) ?? ''}
              >
                <strong data-i18n-skip="">{item.name}</strong>
                <small>
                  {item.rules.length} {t('条规则')}
                  {' · '}
                  {refs(item.id).length} {t('个模板')}
                </small>
              </button>
            ))}
          </div>
        </div>
        {selection(g, meta)}
      </div>
    ),
  )
  const filter = $('.ac-search input', panel)
  if (filter) {
    filter.oninput = () => {
      host.query = filter.value
      const text = filter.value.trim().toLowerCase()
      for (const el of $$('.ac-groups button', panel)) {
        const item = group(el.dataset.id)
        el.hidden = !!text && ![item.name, item.id, ...domains(item)].join(' ').toLowerCase().includes(text)
      }
    }
    filter.oninput()
    $('.ac-try', panel).accessGroup = g
    $('.ac-groups', panel).scrollTop = host.listTop || 0
  }
  const more = document.createElement('div')
  more.className = 'ac-info'
  mountRegion(
    more,
    <>
      {' '}
      <small>{t('运营商按常用 ASN 归类，地域按离线地址库估算。未识别的归属不会命中相应条件。')}</small>
      <details>
        <summary>{t('查看运营商 ASN 范围')}</summary>
        {meta.operators.map((o, index) => (
          <p key={index}>
            <strong>{t(o.name)}</strong>
            {'　'}
            {o.ranges.map(([a, b]) => 'AS' + a + (a === b ? '' : '–' + b)).join('、')}
          </p>
        ))}
      </details>
      {offlineData(meta.database)}
    </>,
  )
  panel.append(more)
}

async function load(host) {
  const meta = await request('/access')
  if (!host.isConnected) return
  host.meta = meta
  draw(host)
  if (Object.keys(meta.pending).length || Object.values(meta.dns).some(r => !r.checked)) {
    clearTimeout(host.timer)
    host.timer = setTimeout(() => {
      if (host.isConnected && !ui.editing && !host.contains(document.activeElement))
        load(host).catch(error => notify(error.message, true))
    }, 1800)
  }
}
function mount() {
  const host = root()
  if (host) return load(host)
}
function save(g, draft, label, opts = {}) {
  const used = refs(g.id, draft)
  const names = new Set(used.map(v => v.id))
  const affected = draft.services.filter(
    v => names.has(v.template_id) || v.self?.policy?.access_group === g.id,
  )
  const targets = egressRefs(g.id, draft)
  return preview({
    kind: 'access_groups',
    label,
    draft,
    item: g,
    typeLabel: t('访问规则组'),
    groupSummary: (
      <div className="ac-review">
        <div className="between">
          <strong>
            {used.length} {t('个模板')}
            {' · '}
            {affected.length} {t('条关联线路')}
          </strong>
        </div>
        <p data-i18n-skip="">{used.map(v => v.name).join('、')}</p>
        {!opts.remove && policyList(g)}
        {domains(g).length > 0 &&
          !opts.remove &&
          notice(t('域名匹配解析出的来源地址。地址变更将自动同步给关联入口。'))}
        {targets.length > 0 &&
          notice(t('还将调整以下自助规则的落地权限') + ' · ' + targets.map(v => v.name).join('、'), 'warn')}
        {affected.some(v => v.owner) && notice(t('包括有归属的线路，请核对用户影响。'), 'warn')}
      </div>
    ),
    ...opts,
    onApplied: () => {
      selected = g.id
      tab = 'groups'
    },
  })
}
async function editor(id, preset) {
  const expected = ui.state.revision,
    host = root()
  const meta = host?.meta || (await request('/access'))
  if (!host?.isConnected) return
  const source = id ? structuredClone(group(id)) : initial()
  if (preset === 'copy') {
    source.id = ''
    source.name = source.name + ' ' + t('副本')
  }
  if (preset === 'deny') {
    source.default = 'allow'
    source.rules[0].action = 'deny'
  }
  if (preset === 'location') {
    source.rules[0].regions = ['CN']
  }
  const fresh = !source.id
  const label = t(fresh ? '新建规则组' : '编辑规则组')
  editPolicy(meta, source, label, t('预览变更'), item => {
    const draft = structuredClone(catalog())
    const list = (draft.access_groups ??= [])
    if (fresh) list.push(item)
    else list[list.findIndex(g => g.id === id)] = item
    return save(item, draft, label, {expected, fresh})
  })
}

function bind(id) {
  const g = group(id),
    expected = ui.state.revision,
    templates = catalog().templates.filter(v => v.access_group !== id)
  if (!templates.length)
    return open({
      title: t('应用到模板'),
      body: notice(t('没有其他可绑定的模板。可直接用此组新建模板。')),
      secondary: button('ac-template', t('新建线路模板'), 'add', 'primary', id),
    })
  open({
    title: t('应用到模板'),
    wide: true,
    apply: t('预览变更'),
    body: (
      <>
        {' '}
        <h3 data-i18n-skip="">{g.name}</h3>
        {notice(t('所选模板原有的来源限制将被此组替换。未选模板保持原样。'), 'warn')}
        <div className="ac-bind">
          {templates.map((v, index) => (
            <label key={v.id ?? index} className="check">
              <input type="checkbox" name="template" defaultValue={v.id ?? ''} />
              <span data-i18n-skip="">
                {v.name}
                <small>{accessName(v)}</small>
              </span>
            </label>
          ))}
        </div>
      </>
    ),
    confirm: data => {
      const ids = new Set(data.getAll('template'))
      if (!ids.size) throw new Error(t('请至少选择一个线路模板。'))
      const draft = structuredClone(catalog())
      for (const row of draft.templates)
        if (ids.has(row.id)) {
          row.access_group = id
          row.allow = []
        }
      return save(g, draft, t('绑定访问规则组'), {expected, danger: true})
    },
  })
}
function remove(id) {
  const used = refs(id)
  if (egressRefs(id).length) throw new Error(t('请先迁移或回收引用此组的自助落地规则。'))
  if (used.length) throw new Error(t('请先在以下模板更换访问策略') + ' · ' + used.map(v => v.name).join('、'))
  const draft = structuredClone(catalog())
  draft.access_groups = draft.access_groups.filter(v => v.id !== id)
  return save(group(id), draft, t('删除规则组'), {remove: true})
}

async function inline(_, el) {
  const parent = el.form,
    meta = await request('/access')
  if (!parent.isConnected) return
  const item = parent.accessDraft || initial()
  editPolicy(
    meta,
    item,
    t('新建规则组'),
    t('使用此规则组'),
    g => {
      back()
      parent.accessDraft = g
      const field = parent.elements.access_choice
      for (const opt of [...field.options]) if (opt.dataset.draft) opt.remove()
      const opt = new Option(t('待保存') + ' · ' + g.name, 'group:' + g.id)
      opt.dataset.draft = 'true'
      field.add(opt)
      field.value = opt.value
      updateAccess(parent)
      notify(t('规则组会随模板一并保存。'))
    },
    {push: true, message: notice(t('规则组会随模板一并保存。'))},
  )
}

async function refresh(name, forget = '') {
  const host = root()
  const revision = ui.state.revision,
    checked = host.meta.dns[name].checked
  const perform = async () => {
    await request('/access/refresh', {name, revision, checked, forget, confirm: !!forget})
    if (forget) close()
    notify(t(forget ? '已清除这组旧地址，等待入口同步。' : '已请求刷新域名。'))
    if (host.isConnected) await load(host)
  }
  if (!forget) return perform()
  ask(
    t('清除旧地址'),
    <>
      {' '}
      <p data-i18n-skip="">
        {name}
        {' · '}
        {forget === 'ipv4' ? 'IPv4' : 'IPv6'}
      </p>
      {notice(
        t('清除后，没有有效解析的允许条件将失效。无法判断的拒绝条件会保守拒绝对应来源。其他地址族保持不变。'),
        'warn',
      )}
    </>,
    t('确认清除'),
    perform,
  )
}

function fromAddress(ip) {
  const expected = ui.state.revision,
    groups = accessGroups()
  open({
    title: t('加入访问规则'),
    apply: t('预览变更'),
    body: (
      <>
        {' '}
        <code data-i18n-skip="">{ip}</code>
        {notice(
          t('确认后，新规则会排在首位。完整 IP 将写入目录、历史和备份，拥有目录读取权限的人员和应用可见。'),
          'warn',
        )}
        {select(
          t('规则组'),
          'group',
          [...groups.map(g => [g.id, g.name]), ['', t('新建规则组')]],
          groups[0]?.id || '',
        )}
        {select(
          t('动作'),
          'action',
          [
            ['deny', t('拒绝')],
            ['allow', t('允许')],
          ],
          'deny',
        )}
        <label className="field" data-ac-name="">
          <span>{t('规则组名称')}</span>
          <input name="group_name" maxLength="64" defaultValue="" />
        </label>
      </>
    ),
    confirm: async data => {
      const draft = structuredClone(catalog()),
        action = data.get('action'),
        id = data.get('group')
      const g = id
        ? accessGroups(draft).find(v => v.id === id)
        : {
            id: makeID('a'),
            name: data.get('group_name').trim(),
            rules: [],
            default: action === 'deny' ? 'allow' : 'deny',
          }
      if (!g.name) throw new Error(t('请填写规则组名称。'))
      g.rules.unshift({action, sources: [ip]})
      if (!id) (draft.access_groups ??= []).push(g)
      return save(g, draft, t('加入访问规则'), {expected, danger: true})
    },
  })
  const picker = $('#sheet [name=group]')
  picker.onchange = () => {
    $('[data-ac-name]', picker.form).hidden = !!picker.value
  }
  picker.onchange()
}

export default {
  id: 'access',
  label: '访问控制',
  group: '转发管理',
  icon: 'lock',
  view,
  mount,
  actions: {
    ...ruleActions,
    'ac-new': () => editor(),
    'ac-edit': id => editor(id),
    'ac-clone': id => editor(id, 'copy'),
    'ac-preset': key => editor('', key),
    'ac-remove': remove,
    'ac-bind': bind,
    'ac-template': id => edit('templates', '', false, '', {access_group: id, allow: []}),
    'ac-tab': value => {
      tab = value
      ui.redraw()
    },
    'ac-pick': (id, el) => {
      const host = root()
      host.listTop = $('.ac-groups', host).scrollTop
      selected = id
      draw(host)
      $$('.ac-groups button', host)
        .find(b => b.dataset.id === id)
        ?.focus({preventScroll: true})
    },
    'ac-refresh': async () => {
      await mount()
      notify(t('状态已刷新'))
    },
    'ac-resolve': name => refresh(name),
    'ac-forget': v => {
      const [family, name] = v.split('|')
      return refresh(name, family)
    },
    'ac-inline': inline,
    'ac-from-ip': fromAddress,
  },
}
