import {details, input, notice, size, status} from './ui.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'

Object.assign(english, {
  '差异已复核，已放弃后续补扣。': 'Reviewed. No further charges will be made for this grant.',
  按量预留复核: 'Usage reserve review',
  核对并解冻: 'Review and release',
  预留上限记录: 'Wallet high-water mark',
  已核实计费字节: 'Verified metered bytes',
  '已归还的离线额度记录与计费用量存在差异。请先确认所有节点补报完毕。':
    'Returned credit records and billable usage differ. First confirm that all nodes finished reporting.',
  '本操作不产生扣款。解冻后永久放弃此授权尚未入账的用量及后续迟报扣款，已结算账单不变。':
    'No debit will be made. This permanently waives any unbilled and late usage for this grant. Settled bills remain unchanged.',
  '已核对差异，同意放弃未入账用量并解冻余额':
    'I reviewed the discrepancy and agree to waive unbilled usage and release the hold',
  放弃补扣并解冻: 'Waive late charges and release',
  '预留余额已解冻。': 'Reserved balance released.',
  按量预留: 'Usage reserve',
  '离线预留上限（分）': 'Offline reserve limit in cents',
  '0 表示关闭。启用后从可用余额滚动预留，所有入口共用。':
    'Set 0 to disable. A rolling hold on spendable funds covers all entries.',
  离线预留上限: 'Offline reserve limit',
  离线额度保护: 'Offline spending limit',
  已解冻: 'Released',
  预留余额: 'Reserved balance',
  '实际扣款后自动补足预留。离线只能使用已下发份额，领取后这笔余额暂不能用于其它消费。':
    'Charges replenish the hold from spendable funds. While offline, entries can use only their allocated bytes. Reserved funds are unavailable for other purchases.',
  '双向较大值按双向合计先限额，收到用量后返还重叠部分。':
    'For the daily higher direction, both directions count against credit until the overlap is reconciled.',
  '预留将取上限与可用余额中的较小值。': 'The hold is capped at your spendable balance.',
  已下发未确认消耗: 'Allocated bytes awaiting usage reports',
  可授权余量: 'Remaining byte budget',
  '等待额度归还或用量补齐，款项暂未解冻。':
    'Funds remain reserved until all leases and usage are reconciled.',
  '额度存在未确认的用量，暂停追加。请联系管理员核实。':
    'Usage is unconfirmed. Additional credit is paused pending review.',
  '按量离线预留不能用于其他支出。': 'Reserved usage funds cannot be spent elsewhere.',
  '可用余额不足，按量离线预留不能用于其他支出':
    'Insufficient spendable balance. Usage reserves cannot fund other purchases.',
})
const money = v => '¥' + (v / 100).toFixed(2)

export const reserveField = (amount = 0) =>
  input(
    t('离线预留上限（分）'),
    'offline_reserve_cents',
    amount,
    {type: 'number', inputMode: 'numeric', min: '0', max: '100000000000', step: '1', required: true},
    t('0 表示关闭。启用后从可用余额滚动预留，所有入口共用。'),
  )

export const reservePolicy = (amount, direction) =>
  amount > 0 && (
    <div className="meter-credit">
      <p>
        <strong>
          {t('离线预留上限')}
          {' · '}
          {money(amount)}
        </strong>
      </p>
      {notice(
        t('预留将取上限与可用余额中的较小值。') +
          ' ' +
          t('实际扣款后自动补足预留。离线只能使用已下发份额，领取后这笔余额暂不能用于其它消费。'),
      )}
      {direction === 'max' && <small>{t('双向较大值按双向合计先限额，收到用量后返还重叠部分。')}</small>}
    </div>
  )

export function creditStatus(item) {
  const c = item.offline_credit
  if (!c) return ''
  return (
    <details className="fold meter-credit">
      <summary>
        {t('离线额度保护')}
        {' · '}
        {c.released
          ? status(t('已解冻'), 'muted')
          : money(c.held_cents) + ' / ' + money(item.offline_reserve_cents)}
      </summary>
      {!c.released &&
        details([
          [t('预留余额'), money(c.held_cents)],
          [t('可授权余量'), size(c.remaining)],
          [t('已下发未确认消耗'), size(c.unreported)],
        ])}
      {!c.released && (item.end || item.closed) && notice(t('等待额度归还或用量补齐，款项暂未解冻。'))}
      {item.waived_at && notice(t('差异已复核，已放弃后续补扣。'))}
      {!c.released && c.gap && notice(t('额度存在未确认的用量，暂停追加。请联系管理员核实。'), 'warn')}
    </details>
  )
}
export const available = a => a.available_cents ?? a.cents
export function heldRows(a) {
  return a.reserved_cents
    ? [
        [t('可用余额'), money(available(a))],
        [t('按量预留'), money(a.reserved_cents)],
      ]
    : []
}
