import {$, input, select, details, notice, size, stamp, makeID} from './ui.js'
import {request} from './localized-request.js'
import {open, ask} from './sheet.js'
import {t} from './i18n.js'
import {enumSelect} from './self-grant.js'

const directions = {total: '双向合计', upload: '上传', download: '下载', max: '较大方向'}
const cycles = {never: '不重置', daily: '每日', weekly: '每周', monthly: '每月'}
export function quotaDetails(usage, raw) {
  if (!usage) return ''
  return (
    <div className="self-quota">
      <small>
        {t('已扣量')} {size(usage.consumed)}
        {' / '}
        {size(usage.quota)}
        {' · '}
        {t('剩余')} {size(usage.remaining)}
      </small>
      <progress value={usage.consumed ?? ''} max={usage.quota} aria-label={t('已扣量') ?? ''}></progress>
      <small>
        {t(directions[usage.direction || 'total'])}
        {' × '}
        {usage.multiplier_milli / 1000}
        {'· '}
        {t('未消费份额')} {size(usage.reserved)}
      </small>
      <small>
        {t('重置周期')}
        {' · '}
        {t(cycles[usage.reset || 'never'])}
        {!!usage.window && (
          <>
            {' '}
            {' · '}
            {t('本段开始')} {stamp(usage.window * 1000)}
          </>
        )}
      </small>
      {raw && (
        <small>
          {t('累计原始字节')}
          {' · ↑ '}
          {raw.rx}
          {' ↓ '}
          {raw.tx}
        </small>
      )}
      {usage.exhausted && usage.remaining > 0 && notice(t('按当前倍率，剩余额度不足转发一个字节。'), 'warn')}
      {usage.gap && notice(t('采样不完整，请联系管理员复核。'), 'warn')}
    </div>
  )
}
export function resetUsage(data, save) {
  const grants = data.sources.filter(s => s.grant.limits?.quota_bytes)
  const metered = data.sources.filter(s => s.billing)
  const rules = data.rules.filter(r => r.shared_quota)
  const types = [['display', '仅重置账户展示统计']]
  if (grants.length) types.push(['grant', '授权共享额度'])
  if (rules.length) types.push(['rule', '单条规则共享额度'])
  if (metered.length) types.push(['metered', '仅重置按量统计'])
  const sources = items => items.map(s => [s.id, s.label])
  const key = makeID('reset')
  open({
    title: '重置用量',
    apply: '预览影响',
    body: (
      <>
        {' '}
        {enumSelect('重置范围', 'scope', types, 'display')}
        {select('授权来源', 'grant', sources(grants))}
        {select('按量资源', 'metered', sources(metered))}
        {select(
          '规则',
          'rule',
          rules.map(r => [r.id, r.name + ' · ' + r.port]),
        )}
        {input('调整原因', 'reason', '', {required: true, maxLength: '60'})}
        {notice(t('展示统计不会改变额度。真实额度重置须由节点确认，不会撤销已经入账的款项。'), 'warn')}
      </>
    ),
    confirm: async d => {
      const scope = d.get('scope')
      const reset = {
        scope,
        source: ['grant', 'metered'].includes(scope) ? d.get(scope) : undefined,
        rule: scope === 'rule' ? d.get('rule') : undefined,
        reason: d.get('reason').trim(),
      }
      const cmd = {action: 'reset', reset, key}
      const {version, revision, account} = data
      const preview = await request('/selfservice', {account, version, revision, ...cmd, preview: true})
      ask(
        '确认重置',
        <>
          {' '}
          {details([
            ['重置范围', t(types.find(x => x[0] === scope)[1])],
            ['涉及规则', preview.count],
            ['已显示流量', size(preview.usage.rx + preview.usage.tx)],
            ['原因', reset.reason],
          ])}
          {notice(t('更早日期的迟到用量不回填展示统计。同一 UTC 日按控制器收到的增量计算。'), 'warn')}
        </>,
        '确认重置',
        () => save(data, {...cmd, reset: {...reset, ticket: preview.ticket}}),
      )
    },
  })
  const target = $('#sheet [name=scope]')
  target.onchange = () => {
    for (const name of ['metered', 'grant', 'rule']) {
      const field = $('#sheet [name=' + name + ']')
      field.closest('label').hidden = field.disabled = target.value !== name
    }
  }
  target.onchange()
}
