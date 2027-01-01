import {mountRegion, attributeProps} from './react-root.js'
import {$, $$, button, empty, status, size, stamp, makeID, notice, input} from './ui.js'
import {copy, copyField, open, ask} from './sheet.js'
import {t} from './i18n.js'
import {request} from './localized-request.js'
import {targetLabel, sourceName} from './self-editor.js'

import {familyName} from './self-family.js'
import {quotaDetails} from './self-usage.js'
const reasons = {
  user: '本人暂停',
  admin: '管理员停用',
  revoked: '授权已撤回',
  grant: '授权不可用',
  expired: '授权已过期',
  rule_quota: '这条规则的共享额度已用尽',
  grant_quota: '这份授权的共享额度已用尽',
  account_quota: '账户总额度已用尽',
  group: '入口组暂停',
  entry_quota: '入口已达主机额度',
  exit_quota: '出口已达主机额度',
  entry_pending: '入口限制等待节点确认',
  subscription: '订阅已停用',
  target_policy: '目标策略限制',
  balance: '余额不足',
  quota: '额度用尽',
}
const phase = {
  confirmed: '已确认',
  stopped: '已停用',
  unknown: '状态未知',
  expired: '授权已过期',
  pending: '等待节点确认',
  restricted: '额度受限',
}
export const waiting = data => ['pending', 'rolling_back'].includes(data.status)
export const feedback = data => (
  <>
    {' '}
    {waiting(data) &&
      notice(
        t(data.status === 'pending' ? '正在等待节点确认，当前显示已生效的配置。' : '下发未完成，正在回退。'),
        'warn',
      )}
    {data.status === 'failed' && notice(t('上次变更失败并已回退，请检查节点后重试。'), 'warn')}
  </>
)

const actionName = {stop: '停用', start: '启用', restart: '重启', delete: '删除'}
export function confirmRule(data, action, id, save) {
  const rule = data?.rules.find(r => r.id === id)
  if (!rule) throw new Error(t('规则已经变化，请刷新。'))
  const label = t(actionName[action])
  const key = makeID('ss')
  ask(
    label + t('规则'),
    <>
      {' '}
      <strong data-i18n-skip="">
        {rule.name}
        {' · '}
        {rule.port}
      </strong>
      {notice(
        t(
          action === 'delete'
            ? '删除后无法恢复，正在使用的连接将中断。'
            : action === 'start'
              ? '启用后将开放入口，其他停用原因仍将保留。'
              : '本操作会中断当前连接。',
        ),
        'warn',
      )}
    </>,
    t('确认') + ' ' + label,
    () => save(data, {action, id, key}),
    action !== 'start',
  )
}

export function rowCard(rule, src, admin, busy, selector = '') {
  if (rule.business)
    return (
      <article className="self-rule" data-self-id={rule.id ?? ''}>
        <div className="self-rulehead">
          <div className="inline">
            {selector}
            <strong>
              {rule.star ? '★ ' : ''}
              {rule.name}
            </strong>
          </div>
        </div>
        <small>
          {rule.business === 'subscription' ? '固定订阅' : '按量线路'}
          {' · 只读，可排序和收藏。请到对应业务页面核对有效期与可用入口。'}
        </small>
      </article>
    )
  const canEdit = admin || !rule.readonly,
    mutable = canEdit && src?.valid
  const action = op => (admin ? 'self-admin-rule-' + op : 'self-' + op)
  const label = src?.templates.find(v => v.id === rule.template)?.label || t('原授权已失效')
  const stopLabels = [...new Set((rule.reasons || []).map(k => t(reasons[k] || k)))]
  const why = rule.readonly && !admin ? t('管理员代建，只供查看。') : ''
  const effective = rule.proxy_effective === 'off' ? t('关闭') : rule.proxy_effective
  const left = rule.shared_quota?.quota_bytes
  const live = !admin && src?.valid && rule.live_allowed !== false
  return (
    <article
      className="self-rule"
      data-self-id={rule.id ?? ''}
      {...attributeProps(live ? {'data-live-service': rule.id ?? ''} : '')}
    >
      <div className="self-rulehead">
        <div className="inline">
          {selector}
          <strong data-i18n-skip="">
            {rule.star ? '★ ' : ''}
            {rule.name}
          </strong>
        </div>
        {status(
          t(phase[rule.phase] || '状态未知'),
          rule.phase === 'confirmed' ? 'ok' : rule.disabled ? 'muted' : 'warn',
        )}
      </div>
      <div className="self-path">
        <div>
          <small data-i18n="">入口端口</small>
          <b>{rule.port}</b>
          <span data-i18n-skip="">
            {rule.protocol === 'both' ? 'TCP + UDP' : rule.protocol.toUpperCase()}
          </span>
        </div>
        <div className="self-arrow" aria-hidden="true">
          →
        </div>
        <div>
          <small data-i18n="">最终目标</small>
          <code data-i18n-skip="">{targetLabel(rule, src)}</code>
          {rule.protocol === 'tcp' && (
            <span>
              {'PROXY · '}
              {effective}
            </span>
          )}
        </div>
      </div>
      <div className="self-label">
        {rule.groups?.map(group => (
          <small className="self-folder" data-i18n-skip="">
            {group}
          </small>
        ))}
        <span data-i18n-skip="">{sourceName(src)}</span>
        <span data-i18n-skip="">{label}</span>
      </div>
      {(rule.listen_family_effective || rule.target_family_effective) && (
        <small>
          {t('入口监听')}
          {' · '}
          {familyName(rule.listen_family_effective)}
          {' → '}
          {t('目标连接')}
          {' · '}
          {familyName(rule.target_family_effective)}
        </small>
      )}
      <div className="self-rule-usage">
        <small>
          {t('入口用量')}
          {' · ↑ '}
          {size(rule.usage.rx)}
          {' · ↓ '}
          {size(rule.usage.tx)} {rule.usage.incomplete && t('采样不完整')}
        </small>
        {live && <small data-live-usage=""></small>}
        {quotaDetails(rule.rule_usage, rule.raw_usage)}
        {rule.display_reset_at && (
          <small>
            {t('展示重置于')} {stamp(rule.display_reset_at * 1000)}
          </small>
        )}
        {!!left && !rule.rule_usage && (
          <small>
            {t('跨入口额度')}
            {' · '}
            {size(left)}
          </small>
        )}
        {rule.limited_entries > 0 && (
          <small>
            {'节点上报动态限速中 · '}
            {rule.limited_entries}
            {' 个入口'}
          </small>
        )}
        {!!(rule.up || rule.down) && (
          <small>
            {t('每入口限速')}
            {' · ↑ '}
            {rule.up || '∞'}
            {' · ↓ '}
            {rule.down || '∞'}
            {' Mbit/s'}
          </small>
        )}
        {!!(rule.limits?.max_ips || rule.limits?.max_connections) && (
          <small>
            {t('来源 IP 数上限')}
            {' · '}
            {rule.limits.max_ips || '∞'}
            {'· '}
            {t('并发连接数上限')}
            {' · '}
            {rule.limits.max_connections || '∞'}
          </small>
        )}
        {rule.created && (
          <small>
            {t('创建时间')}
            {' · '}
            {stamp(rule.created)} {rule.date_adjusted && '（补录）'}
          </small>
        )}
        {rule.limits?.expires_at && (
          <small>
            {t('到期时间')}
            {' · '}
            {stamp(rule.limits.expires_at)}
          </small>
        )}
      </div>
      {(stopLabels.length > 0 || why) && (
        <p className="self-reasons">{[why, ...stopLabels].filter(Boolean).join(' · ')}</p>
      )}
      {rule.endpoints?.map((address, i) => (
        <div className="self-link">
          <code data-i18n-skip="">{address}</code>
          {button(action('address'), '复制', 'copy', 'small plain', rule.id + '/' + i)}
        </div>
      ))}
      {rule.endpoints?.length > 1 &&
        button(action('address'), '复制全部入口', 'copy', 'small plain', rule.id)}
      {live && src.grant?.allow_test && !rule.disabled && !!$('#portal-nav [data-id=network-tests]') && (
        <div className="actions">{button('network-rule', '自测与历史', 'pulse', 'small', rule.id)}</div>
      )}
      {!busy && canEdit && (
        <div className="self-controls actions">
          {admin && button(action('date'), '补录日期', 'edit', 'small plain', rule.id)}
          {!admin &&
            rule.can_reset &&
            button('self-reset-display', '重置展示', 'refresh', 'small plain', rule.id)}
          {mutable && button(action('edit'), '修改', 'edit', 'small', rule.id)}
          {!admin && rule.can_move && button(action('move'), '迁移授权', 'routes', 'small', rule.id)}
          {!admin &&
            mutable &&
            rule.can_copy &&
            button(action('copy'), '复制规则', 'copy', 'small plain', rule.id)}
          {!rule.disabled && button(action('stop'), '停用', 'pause', 'small', rule.id)}
          {mutable &&
            rule.disabled &&
            (admin || rule.reasons?.every(r => r === 'user')) &&
            button(action('start'), '启用', 'play', 'small', rule.id)}
          {mutable && !rule.disabled && button(action('restart'), '重启', 'refresh', 'small plain', rule.id)}
          {button(action('delete'), '删除', 'trash', 'small plain red', rule.id)}
        </div>
      )}
    </article>
  )
}

export function ruleGrid(data, admin = false) {
  return (
    <>
      {' '}
      <div className="self-rule-toolbar">
        {input('查找规则、目标或端口', 'self_search', '', {type: 'search', maxLength: '254'})}
        <small>
          {t('逻辑规则')}
          {' · '}
          {data.rules.length}
        </small>
      </div>
      <div className="self-rule-grid"></div>
    </>
  )
}
export function bindRuleGrid(root, data, admin = false) {
  const search = $('[name=self_search]', root)
  const grid = $('.self-rule-grid', root)
  if (!grid) return
  const sources = new Map(data.sources.map(s => [s.id, s]))
  const show = () => {
    const query = search.value.trim().toLowerCase()
    const rows = data.rules.filter(
      v =>
        !query ||
        [v.name, v.port, targetLabel(v, sources.get(v.source)), ...(v.endpoints || [])].some(t =>
          String(t).toLowerCase().includes(query),
        ),
    )
    mountRegion(
      grid,
      rows.length
        ? rows.map(r => rowCard(r, sources.get(r.source), admin, waiting(data)))
        : empty(
            'route',
            query ? '没有匹配的规则' : '暂无规则',
            data.sources.some(s => s.valid)
              ? '选择授权来源和模板，再设置入口与最终目标。'
              : '请联系管理员分配资源。',
          ),
    )
  }
  search.oninput = show
  show()
}
export async function copyAddresses(data, id, btn) {
  const [rule, index] = id.split('/')
  const isPortal = !!$('#selfservice-portal')
  const snapshot = await request(
    (isPortal ? '/portal/selfservice?account=' : '/selfservice?account=') + encodeURIComponent(data.account),
  )
  if (
    snapshot.account !== data.account ||
    snapshot.revision !== data.revision ||
    snapshot.version !== data.version ||
    !btn?.isConnected ||
    (isPortal && $('#selfservice-portal')?.dataset.account !== data.account)
  )
    throw new Error(t('规则已经变化，请刷新。'))
  const row = snapshot.rules.find(v => v.id === rule)
  if (!row?.endpoints?.length) throw new Error(t('入口尚未确认，请刷新。'))
  const value = index === undefined ? row.endpoints.join('\n') : row.endpoints[Number(index)]
  if (!value) throw new Error(t('入口尚未确认，请刷新。'))
  if (await copy(value)) {
    btn.textContent = t('已复制')
    return
  }
  open({title: '复制入口', body: copyField('self-addresses', '入口地址', value)})
}
