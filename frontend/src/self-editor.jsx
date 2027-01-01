import {mountRegion, appendRegion, textPart} from './react-root.js'
import {$, $$, button, input, select, notice, check, options, endpoint, makeID, stamp} from './ui.js'
import {open} from './sheet.js'
import {request} from './localized-request.js'
import {t} from './i18n.js'
import {modes, strategies, protocols, enumSelect} from './self-grant.js'

import {familyFields, bindFamilies, familyDraft} from './self-family.js'
import {matchSources, reviewRule} from './self-selection.js'
import {productSummary} from './account-product.js'
import {quotaDetails} from './self-usage.js'
import {meterStatus} from './self-metered.js'
const names = {manual: '手动授权', subscription: '订阅权益', metered: '按量资源'}
const unavailable = {
  disabled: '授权已停用',
  expired: '授权已过期',
  suspended: '此权益已停止',
  resources: '资源已变更，请联系管理员复核。',
}
export const sourceName = src =>
  !src ? t('原授权已失效') : src.kind === 'manual' ? t(names.manual) : t(names[src.kind]) + ' · ' + src.label
const label = (values, id) => values.find(x => x[0] === id)?.[1] || id
const number = (name, value, min = 1, max = 65535) =>
  input(name[0], name[1], value, {
    type: 'number',
    step: '1',
    inputMode: 'numeric',
    min: min,
    max: max,
    required: true,
  })
export const grantMode = g => g.destination_mode || 'fixed'
export const grantManual = g => g.manual || !g.destination_mode
const choices = items => (items || []).map(item => [item.id, item.label])
const asHost = raw =>
  input('目标 IP 或获准域名', 'target_host', raw, {spellCheck: 'false', maxLength: '253', required: true})

export function sourceCard(src, admin = false) {
  const g = src.grant
  return (
    <section className="self-source">
      <div className="between">
        <h4 data-i18n-skip="">{sourceName(src)}</h4>
        <span className="self-count">
          {src.valid ? (
            <>
              {' '}
              {t('剩余名额')} {src.unlimited ? t('不限') : src.remaining + ' / ' + g.limit}
            </>
          ) : (
            t(src.expired ? '已到期' : '暂不可用')
          )}
        </span>
      </div>
      {!src.valid && src.reason && <small>{t(unavailable[src.reason] || '暂不可用')}</small>}
      {src.valid && (
        <>
          {' '}
          {g.ix && (
            <div className="ix-binding">
              <div>
                <strong>{t('纯 IX 转发')}</strong> · {t('前置 IP')} {src.fronts?.length || 0} / {g.ix.max_ips}
              </div>
              {!!src.fronts?.length && <code translate="no">{src.fronts.join(' · ')}</code>}
              {!admin &&
                button(
                  'self-fronts',
                  src.fronts?.length ? t('更换前置 IP') : t('绑定前置 IP'),
                  'edit',
                  src.fronts?.length ? 'small' : 'small primary',
                  src.id,
                )}
              {src.next_front_change * 1000 > Date.now() && (
                <small>
                  {t('可再次换绑时间')} {stamp(new Date(src.next_front_change * 1000))}
                </small>
              )}
            </div>
          )}
          <div className="self-window">
            <span data-i18n="">入口端口</span>
            <b>
              {src.reserved_first || g.first}–{src.reserved_last || g.last}
            </b>
            <span>
              {[grantManual(g) && t('手动'), g.auto && t('自动'), g.random && t('随机')]
                .filter(Boolean)
                .join(' / ')}
            </span>
            <span>{src.reserved_first ? t('已预留') : t('按实时空闲分配')}</span>
          </div>
          <div className="self-description">
            <span data-i18n-skip="">{src.templates.map(v => v.label).join(' · ')}</span>
            <span>{t(label(modes, grantMode(g)))}</span>
            <span>
              {[...new Set(src.templates.flatMap(v => v.protocols))]
                .map(x => label(protocols, x))
                .join(' / ')}
            </span>
          </div>
          {grantMode(g) !== 'fixed' && (
            <p>
              {t('目标端口')} <code>{g.target_ports}</code>
              {' ·'}
              {g.address_mode === 'group'
                ? t('仅限授权规则组内的公网 IP')
                : g.address_mode === 'public'
                  ? t('安全策略允许的公网 IP')
                  : g.addresses?.join(', ')}
              {!!g.domains?.length && (
                <>
                  {' '}
                  {' · '}
                  {g.domains.join(', ')}
                </>
              )}
            </p>
          )}
          <small>
            {g.expires_at ? stamp(g.expires_at) : t('长期有效')}
            {' ·'}
            {t('已用名额')} {src.used}
            {g.limits?.quota_bytes ? (
              <>
                {' '}
                {' · '}
                {t('共享额度（字节）')} {g.limits.quota_bytes}
              </>
            ) : (
              ''
            )}
          </small>
          {!!(g.up || g.down) && (
            <small>
              {t(src.kind === 'manual' || g.limits?.rate_mode === 'entry' ? '每入口限速' : '套餐总速率')}
              {' ↑ '}
              {g.up || '∞'}
              {' ↓ '}
              {g.down || '∞'}
              {' Mbit/s'}
              {src.kind !== 'manual' && g.limits?.rate_mode !== 'entry' && (
                <>
                  {' '}
                  {' · '}
                  {t('所有启用入口均分')}
                </>
              )}
            </small>
          )}
        </>
      )}
      {productSummary(g.limits)}
      {quotaDetails(src.quota, src.raw_usage)}
      {meterStatus(src, admin)}
    </section>
  )
}

function viewLabels(src, template) {
  const g = src.grant
  const extra = g.restrictions?.find(v => v.template === template)
  return (
    <small className="self-hint">
      {t('入口端口')} {src.reserved_first || g.first}–{src.reserved_last || g.last}
      {grantMode(g) !== 'fixed' && (
        <>
          {' '}
          <br />
          {t('目标端口')} {g.target_ports}
          {' ·'}
          {g.address_mode === 'group'
            ? t('仅限授权规则组内的公网 IP')
            : g.address_mode === 'public'
              ? t('安全策略允许的公网 IP')
              : g.addresses?.join(', ')}
          {!!g.domains?.length && (
            <>
              {' '}
              {' · '}
              {g.domains.join(', ')}
            </>
          )}
        </>
      )}
      {extra && (
        <>
          {' '}
          <br />
          {t('本模板的附加限制')}
          {' · '}
          {[extra.ports, ...(extra.addresses || [])].filter(Boolean).join(' · ')}
        </>
      )}
    </small>
  )
}

function targetRow(value = {}, i = 0) {
  return (
    <div className="self-target-row">
      <small data-self-position="">{i ? i + 1 : t('主目标')}</small>
      {asHost(value.host)}
      {number(['目标端口', 'target_port'], value.port || '')}
      <button className="btn small plain" type="button" data-self-remove="">
        {t('移除')}
      </button>
    </div>
  )
}

// Destination branches are separate controls. Hidden controls are disabled,
// so stale input from a previous grant cannot be serialized.
export function openRule(data, id, save, {admin = false, copy = false, move = false, sourceID} = {}) {
  const prior = data.rules.find(r => r.id === id)
  const managed = prior?.managed
  const caps = managed?.limits || {}
  const creating = !prior || copy
  if ((move || copy || id) && (!prior || (prior.readonly && !admin)))
    throw new Error(t('规则已经变化，请刷新。'))
  const sources = data.sources.filter(
    s =>
      s.valid &&
      (!s.grant.ix || s.fronts?.length > 0) &&
      (move ? s.id !== prior.source && s.remaining > 0 : creating ? s.remaining > 0 : s.id === prior.source),
  )
  if (!sources.length) throw new Error(t('没有可用的授权名额，请先核对权限。'))
  const initial = sources.find(s => s.id === (sourceID || prior?.source)) || sources[0]
  const refs = new Map(sources.map(s => [s.id, s]))
  const key = makeID('ss')
  let targets = prior?.targets?.items || [{host: prior?.target_host, port: prior?.target_port}, {}]
  const choose = key => ({fixed: '固定落地', custom: '自定义落地', multi: '多个目标'})[key]
  const allowedModes = g =>
    [
      grantMode(g) !== 'custom' && 'fixed',
      grantMode(g) !== 'fixed' && 'custom',
      grantMode(g) !== 'fixed' && g.max_targets > 1 && 'multi',
    ]
      .filter(Boolean)
      .map(k => [k, t(choose(k))])
  const apply = move ? '核对迁移' : copy ? '创建副本' : prior ? '保存修改' : '创建并启用'
  let previewNext = false
  function readDraft(d) {
    const mode = d.get('destination_mode')
    const auto = d.get('allocation') === 'auto',
      random = d.get('allocation') === 'random'
    const payload = {
      ...familyDraft(d),
      action: move ? 'move' : copy ? 'copy' : prior ? 'update' : 'create',
      key,
      id: prior?.id,
      name: d.get('name').trim(),
      source: d.get('source'),
      template: d.get('template'),
      protocol: d.get('protocol'),
      destination_mode: mode,
      auto,
      random,
      port: auto || random ? undefined : Number(d.get('port')),
      proxy: d.get('proxy') || undefined,
    }
    if (mode === 'fixed') payload.destination = d.get('destination')
    else if (mode === 'custom') {
      payload.target_host = d.get('target_host').trim()
      payload.target_port = Number(d.get('target_port'))
    } else {
      const host = d.getAll('target_host'),
        ports = d.getAll('target_port')
      payload.targets = {
        version: 1,
        strategy: d.get('strategy'),
        items: host.map((h, i) => ({host: h.trim(), port: Number(ports[i])})),
      }
    }
    return payload
  }
  const mustReview = () =>
    move || field('allocation').value === 'random' || (copy && field('source').value !== prior.source)
  open({
    title: move
      ? '迁移授权'
      : admin && creating
        ? '为账户代建只读规则'
        : copy
          ? '复制规则'
          : prior
            ? '修改转发规则'
            : '新建转发规则',
    apply,
    wide: true,
    body: (
      <div className="self-editor">
        {admin && creating && notice(t('代建规则归用户所有。用户可查看用量，不能修改、启停、复制或删除。'))}
        <div className="fields">
          {input('规则名称', 'name', copy ? (prior.name + ' ' + t('副本')).slice(0, 60) : prior?.name, {
            required: true,
            maxLength: '60',
          })}
          {select(
            '授权来源',
            'source',
            sources.map(s => [s.id, sourceName(s)]),
            initial.id,
          )}
          {select('线路模板', 'template', choices(initial.templates), prior?.template)}
          {enumSelect('协议', 'protocol', protocols, prior?.protocol)}
          {enumSelect(
            '入口分配',
            'allocation',
            [
              ['manual', '手动'],
              ['auto', '自动'],
            ],
            prior && !copy ? 'manual' : 'auto',
          )}
          {number(['入口端口', 'port'], copy ? '' : prior?.port || '')}
        </div>
        {familyFields()}
        {sources.length > 1 && <div data-self-match=""></div>}
        <div data-self-usage=""></div>
        <small data-self-free="" role="status"></small>
        {select('落地模式', 'destination_mode', allowedModes(initial.grant), prior?.destination_mode)}
        {select('固定落地', 'destination', choices(initial.grant.destinations), prior?.destination)}
        <div className="fields" data-self-single="">
          {asHost(prior?.target_host)}
          {number(['目标端口', 'target_port'], prior?.target_port || '')}
        </div>
        <div data-self-multi="">
          {enumSelect('最终目标策略', 'strategy', strategies, prior?.targets?.strategy || 'failover')}
          <small data-i18n="">目标策略只在已授权的最终目标间选择，不改变运营方的出口策略。</small>
          <div data-self-targets="">{targets.map(targetRow)}</div>
          <button className="btn small" data-self-add="" type="button">
            {t('添加备用目标')}
          </button>
        </div>
        <div data-self-proxy="">
          {enumSelect(
            '向目标发送 PROXY Protocol',
            'proxy',
            [
              ['inherit', '继承模板'],
              ['off', '关闭'],
              ['v1', 'v1'],
              ['v2', 'v2'],
            ],
            prior?.proxy || 'inherit',
          )}
          <small data-self-effective=""></small>
        </div>
        {admin && (creating || prior?.readonly) && (
          <details className="fold">
            <summary>代建规则独立限制</summary>
            <div className="fields">
              {number(['上传 (Mbit/s)', 'managed_up'], managed?.up || 0, 0, 1000000)}
              {number(['下载 (Mbit/s)', 'managed_down'], managed?.down || 0, 0, 1000000)}
              {number(['来源 IP 数上限', 'managed_ips'], caps.max_ips || 0, 0, 36864)}
              {number(['并发连接数上限', 'managed_connections'], caps.max_connections || 0, 0, 36864)}
              {number(
                ['跨入口额度（字节）', 'managed_quota'],
                caps.quota_bytes || 0,
                0,
                Number.MAX_SAFE_INTEGER,
              )}
              {enumSelect(
                '计量方向',
                'managed_direction',
                [
                  ['total', '双向合计'],
                  ['upload', '上传'],
                  ['download', '下载'],
                  ['max', '较大方向'],
                ],
                caps.direction || 'total',
              )}
              {number(
                ['扣量倍率（千分数）', 'managed_multiplier'],
                caps.multiplier_milli || 1000,
                1,
                1000000,
              )}
              {enumSelect(
                '重置周期',
                'managed_reset',
                [
                  ['never', '不重置'],
                  ['daily', '每日'],
                  ['weekly', '每周'],
                  ['monthly', '每月'],
                ],
                caps.reset || 'never',
              )}
              {number(['每月重置日（UTC）', 'managed_day'], caps.reset_day || 1, 1, 31)}
            </div>
            {input('规则到期时间（选填）', 'managed_until', caps.expires_at, {
              placeholder: '2027-12-31T23:59:59+08:00',
            })}
            <small data-i18n="">单条规则的限制与授权同时生效，取更严格的一项。留空的到期时间沿用授权。</small>
          </details>
        )}
        {move
          ? notice(
              t('请核对新授权的模板、协议、目标和计费。原授权失效导致的停用可在确认后解除，本人暂停仍保留。'),
              'warn',
            )
          : notice(
              t(
                prior?.disabled && !copy
                  ? '保存后仍处于停用状态，请另行启用。'
                  : '变更可能中断现有连接。节点确认监听后才展示入口，目标可达性须另行验证。',
              ),
            )}
        <button className="btn small" type="button" data-self-preview="">
          {t('预览入口与授权')}
        </button>
      </div>
    ),
    confirm: d => {
      const payload = readDraft(d)
      if (admin && d.has('managed_quota')) {
        const limits = {
          expires_at: d.get('managed_until').trim(),
          max_ips: Number(d.get('managed_ips')),
          max_connections: Number(d.get('managed_connections')),
        }
        if (Number(d.get('managed_quota')))
          Object.assign(limits, {
            quota_bytes: Number(d.get('managed_quota')),
            direction: d.get('managed_direction'),
            multiplier_milli: Number(d.get('managed_multiplier')),
            reset: d.get('managed_reset'),
            reset_day: d.get('managed_reset') === 'monthly' ? Number(d.get('managed_day')) : 0,
          })
        payload.managed = {up: Number(d.get('managed_up')), down: Number(d.get('managed_down')), limits}
      }
      if (previewNext || mustReview()) return reviewRule(data, payload, save, admin, sourceName)
      return save(data, payload)
    },
  })
  const box = $('#sheet .self-editor')
  const field = k => $('[name="' + k + '"]', box)
  const form = box.closest('form')
  const syncFamilies = bindFamilies(box, prior)
  const selected = () => refs.get(field('source').value)
  $('[data-self-preview]', box).onclick = () => {
    previewNext = true
    try {
      form.requestSubmit()
    } finally {
      previewNext = false
    }
  }
  function matches() {
    const panel = $('[data-self-match]', box)
    if (!panel) return
    const list = matchSources(sources, readDraft(new FormData(form)))
    mountRegion(
      panel,
      <>
        {' '}
        <small>{t('按模板、协议和端口初筛，预留段优先，再按到期时间排序。请选择一份并预览复核。')}</small>
        <div className="self-checks">
          {list.length
            ? list.map((s, index) => (
                <button
                  key={index}
                  className={'btn small ' + textPart(s === selected() ? 'primary' : '')}
                  type="button"
                  data-self-pick={s.id ?? ''}
                  aria-pressed={s === selected()}
                >
                  {sourceName(s)}
                  {' · '}
                  {s.reserved_first || s.grant.first}–{s.reserved_last || s.grant.last}
                  {' · '}
                  {s.grant.expires_at ? stamp(s.grant.expires_at) : t('长期有效')}
                </button>
              ))
            : t('无匹配授权，请调整模板、协议或端口。')}
        </div>
      </>,
    )
  }
  function show(el, enabled) {
    el.hidden = !enabled
    for (const input of $$('input,select', el)) input.disabled = !enabled
  }
  function refresh(name, entries, value) {
    const input = field(name)
    mountRegion(input, options(entries, value))
    input.closest('label').hidden =
      entries.length < 2 && !['protocol', 'template', 'destination'].includes(name)
  }
  let previous = ''
  async function available(source, template, protocol) {
    const message = $('[data-self-free]', box)
    const query = new URLSearchParams({account: data.account, availability: '1', source, template, protocol})
    if (!creating) query.set('id', id)
    if (move) query.set('move', '1')
    const address = (admin ? '/selfservice?' : '/portal/selfservice?') + query.toString()
    if (previous === address) return
    previous = address
    message.textContent = t('正在核对空闲端口…')
    try {
      const current = await request(address)
      if (!box.isConnected || previous !== address) return
      message.textContent =
        current.revision === data.revision && current.version === data.version
          ? t('全部入口共同可用端口') + ' · ' + current.available + ' · ' + t('以提交时复核为准')
          : t('规则已经变化，请刷新。')
    } catch (e) {
      if (box.isConnected && previous === address) message.textContent = e.message
    }
  }
  function redraw() {
    const src = selected(),
      g = src.grant
    const template = src.templates.find(o => o.id === field('template').value)
    syncFamilies(template)
    if (template) void available(src.id, template.id, field('protocol').value)
    show(field('port').closest('label'), field('allocation').value === 'manual')
    $('[data-self-preview]', box).hidden = mustReview()
    const submit = $('button[type=submit]', form),
      nextLabel = t(mustReview() ? '预览入口与授权' : apply)
    if (submit.textContent !== nextLabel) submit.textContent = nextLabel
    field('port').readOnly = !grantManual(g)
    field('port').min = src.reserved_first || g.first
    field('port').max = src.reserved_last || g.last
    const mode = field('destination_mode').value
    show(field('destination').closest('label'), mode === 'fixed')
    show($('[data-self-single]', box), mode === 'custom')
    show($('[data-self-multi]', box), mode === 'multi')
    for (const host of $$('[name=target_host]', box))
      host.closest('label').querySelector('span').textContent = t(
        g.domains?.length ? '目标 IP 或获准域名' : '目标 IP',
      )
    const rows = $$('.self-target-row', box)
    rows.forEach((row, i) => {
      $('[data-self-position]', row).textContent = i ? String(i + 1) : t('主目标')
      $('[data-self-remove]', row).disabled = rows.length <= 2
    })
    $('[data-self-add]', box).disabled = rows.length >= g.max_targets
    const allow = !!g.allow_proxy && field('protocol').value === 'tcp'
    show($('[data-self-proxy]', box), allow)
    if (!allow) field('proxy').value = 'inherit'
    const effective = field('proxy').value === 'inherit' ? template?.proxy_default : field('proxy').value
    $('[data-self-effective]', box).textContent =
      t('实际发送') + ' · ' + (effective === 'off' ? t('关闭') : effective)
    mountRegion($('[data-self-usage]', box), viewLabels(src, field('template').value))
    matches()
  }
  function updateTemplate(reset, protocol = prior?.protocol) {
    const src = selected(),
      template = src.templates.find(o => o.id === field('template').value)
    const choices = protocols.filter(([v]) => template?.protocols.includes(v))
    refresh('protocol', choices, reset ? choices[0]?.[0] : protocol)
    if (reset) {
      field('proxy').value = 'inherit'
      for (const input of $$('[name=target_host],[name=target_port]', box)) input.value = ''
      mountRegion($('[data-self-targets]', box), [{}, {}].map(targetRow))
    }
    redraw()
  }
  function updateSource(reset, matched = false) {
    const src = selected(),
      g = src.grant
    const previous = k => (reset ? field(k).value : prior?.[k])
    const protocol = previous('protocol')
    refresh('template', choices(src.templates), previous('template'))
    refresh('destination', choices(g.destinations), previous('destination'))
    refresh('destination_mode', allowedModes(g), previous('destination_mode'))
    const alloc = []
    if (grantManual(g) || (!creating && !move))
      alloc.push(['manual', grantManual(g) ? t('手动') : t('保留原端口')])
    if (g.auto) alloc.push(['auto', t('自动')])
    if (g.random) alloc.push(['random', t(prior && !copy ? '随机换号' : '随机')])
    const preferred = matched
      ? field('allocation').value
      : !creating && !move
        ? 'manual'
        : g.auto
          ? 'auto'
          : g.random
            ? 'random'
            : 'manual'
    refresh('allocation', alloc, preferred)
    if (g.random) field('allocation').closest('label').hidden = false
    if (reset && !matched) {
      field('port').value = move ? prior.port : ''
      field('proxy').value = 'inherit'
    }
    field('source').closest('label').hidden = sources.length < 2 && !move
    updateTemplate(false, protocol)
  }
  // A validation error belongs to the last submitted destination. Clear it
  // when the customer edits that draft. The server still validates every
  // subsequent preview and submission.
  function changedDraft() {
    const alert = $('#sheet-error', box.closest('form'))
    if (alert && !alert.hidden) {
      alert.hidden = true
      alert.textContent = ''
    }
  }
  box.addEventListener('input', e => {
    changedDraft()
    if (e.target.name === 'port' || e.target.name === 'target_port') matches()
  })
  box.addEventListener('change', event => {
    if (event.target.name === 'source') updateSource(true)
    else if (event.target.name === 'template') updateTemplate(true)
    else if (event.target.tagName === 'SELECT') redraw()
  })
  box.addEventListener('click', event => {
    const pick = event.target.closest('[data-self-pick]')
    if (pick) {
      field('source').value = pick.dataset.selfPick
      changedDraft()
      updateSource(true, true)
      return
    }
    const add = event.target.closest('[data-self-add]'),
      remove = event.target.closest('[data-self-remove]')
    if (add && $$('.self-target-row', box).length < selected().grant.max_targets)
      appendRegion($('[data-self-targets]', box), targetRow())
    if (remove && $$('.self-target-row', box).length > 2) remove.closest('.self-target-row').remove()
    if (add || remove) {
      changedDraft()
      redraw()
    }
  })
  updateSource(false)
}

export function targetLabel(row, source) {
  if (row.targets) return row.targets.items.map(p => endpoint(p.host, p.port)).join(' · ')
  if (row.target_host) return endpoint(row.target_host, row.target_port)
  return source?.grant.destinations?.find(d => d.id === row.destination)?.label || t('固定落地')
}
