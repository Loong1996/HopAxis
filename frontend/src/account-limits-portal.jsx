import {mountRegion} from './react-root.js'
import {$, notice, status, size, button} from './ui.js'
import {request} from './state.js'

export const directions = {total: '上传与下载合计', upload: '仅上传', download: '仅下载', max: '取较大方向'}
export const cycles = {monthly: '每月', weekly: '每周一', daily: '每天'}
export const label = text => <span data-i18n="">{text}</span>

export function accountStatus(row) {
  if (!row.enabled) return status('未启用', 'muted')
  if (row.expires && row.expires <= Date.now() / 1000) return status('账户已到期', 'bad')
  if (row.paused) return status('额度已耗尽', 'bad')
  if (row.limited) return status('动态限速中', 'warn')
  if (row.pending) return status('待节点确认', 'warn')
  if (!row.entries) return status('策略已保存', 'muted')
  if (row.gap || row.missing) return status('计量不完整', 'warn')
  return status('生效中', 'ok')
}

export function usageDetails(data) {
  const values = v => (
    <>
      {' '}
      <strong>{size(v.total)}</strong>
      {' · ↑ '}
      {size(v.rx)}
      {' ↓ '}
      {size(v.tx)} {v.missing && '采样不完整'}
    </>
  )
  return (
    <>
      {' '}
      <div className="fields">
        <div>
          <p>套餐及手动授权</p>
          {values(data.plan)}
          <small>{data.start ? '本期起始日 ' + data.start + ' UTC' : '累计展示'}</small>
        </div>
        <div>
          <p>按量用量</p>
          {values(data.metered)}
          <small>不参与定时重置</small>
        </div>
      </div>
      <p>
        按入口原始字节展示，不含计量倍率。
        {!!data.at && new Date(data.at * 1000).toLocaleString() + ' 手动重置'}
      </p>
    </>
  )
}
export function accountSummary(row) {
  const d = row.dynamic
  return (
    <>
      {' '}
      <p>
        {row.no_create ? '禁止新增规则' : '可按授权新增规则'}
        {' · 总规则 '}
        {row.max_rules || '∞'}
        {' · 总入口端口 '}
        {row.max_ports || '∞'}
        {' · '}
        {row.expires ? new Date(row.expires * 1000).toLocaleString() + ' 到期' : '未设账户截止日'}
      </p>
      {!!row.drivers?.length && (
        <small>
          {'允许的驱动 · '}
          {row.drivers.join(' / ')}
        </small>
      )}
      {!!row.tunnels?.length && (
        <small>
          {'允许的隧道 · '}
          {row.tunnels.join(' / ')}
        </small>
      )}
      {row.allow_reset && <small>可重置本人无独立额度规则的展示统计</small>}
      {!!(row.active_seconds || row.active_bytes) && (
        <small>
          {'活跃 IP 达到任一门槛即计入 · '}
          {row.active_seconds || '—'}
          {' 秒 / '}
          {row.active_bytes || '—'}
          {' 字节'}
        </small>
      )}
      {!!row.over_mbps && (
        <small>
          {'额度用尽后全账户限至 '}
          {row.over_mbps}
          {' Mbit/s'}
        </small>
      )}
      <p>
        {row.quota_bytes ? (
          <>
            {' '}
            <strong>
              {label('剩余额度')} {size(row.remaining)}
            </strong>
            {' · '}
            {label('已用')} {size(row.used)}
            {' / '}
            {size(row.quota_bytes)}
          </>
        ) : (
          label(row.dynamic ? '动态限速' : '账户权限')
        )}
        {'· '}
        {label('入口数')} {row.entries}
      </p>
      <small>
        {label('上传')} {size(row.rx)}
        {' · '}
        {label('下载')} {size(row.tx)}
        {row.quota_bytes > 0 && (
          <>
            {' '}
            {' · '}
            {label(directions[row.direction])}
            {' × '}
            {row.multiplier_milli / 1000}
          </>
        )}
      </small>
      {row.start && (
        <small>
          {label('本期开始')} {row.start}
          {' · '}
          {label('下次重置')} {row.reset}
          {' 00:00 UTC'}
        </small>
      )}
      {row.max_ips || row.max_connections ? (
        <>
          {' '}
          <p>
            {label('每台入口')}
            {' · IP '}
            {row.max_ips || '∞'}
            {' · '}
            {label('会话')} {row.max_connections || '∞'}
          </p>
          {(row.sessions || []).map((sample, i) => (
            <small key={i}>
              <span translate="no">{sample.node || '#' + (i + 1)}</span>
              {' · IP '}
              {sample.ips}
              {' · '}
              {label('会话')} {sample.connections}
              {' · '}
              {label('双向活跃')} {sample.confirmed}
            </small>
          ))}
        </>
      ) : (
        ''
      )}
      {d && (
        <p>
          {label('双向平均速率')}
          {' · '}
          {d.trigger_seconds}
          {' s ≥ '}
          {d.trigger_mbps}
          {' Mbit/s → '}
          {label('限至')} {d.limit_mbps}
          {' Mbit/s · '}
          {d.release_seconds}
          {' s ≤ '}
          {d.release_mbps}
          {' Mbit/s → '}
          {label('解除限速')}
        </p>
      )}
      {row.paused &&
        (!row.expires || row.expires > Date.now() / 1000) &&
        notice(label('共享额度用尽，节点收到指令后将暂停该账户的全部受管入口。'), 'warn')}
      {row.pending && notice(label('部分入口尚未确认当前策略，实际转发状态可能有延迟。'), 'warn')}
      {(row.gap || row.missing > 0) &&
        notice(
          <>
            {' '}
            {row.missing > 0 && (
              <>
                {' '}
                {label('本期未上报入口数')} {row.missing}
                {' · '}
              </>
            )}
            {label('用量可能不完整，仅统计已上报的字节。')}
          </>,
          'warn',
        )}
    </>
  )
}

function view(data) {
  return (
    <div id="account-limits-portal" data-account={data.accounts[0].id ?? ''} aria-live="polite">
      {label('正在读取共享额度…')}
    </div>
  )
}
async function mount() {
  const box = $('#account-limits-portal')
  if (!box) return
  const [row, usage] = await Promise.all([
    request('/portal/account-limits'),
    request('/portal/account-limits/usage?account=' + encodeURIComponent(box.dataset.account)),
  ])
  if (!box.isConnected) return
  if (!row.account || usage.account !== row.account || row.account !== box.dataset.account)
    throw Object.assign(new Error('账户已变更，请重新登录。'), {status: 401})
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h3 data-i18n="">账户共享额度</h3>
        {button('account-limits-reload', '刷新', 'refresh', 'small')}
      </div>
      {usageDetails(usage)}
      {row.enabled ? (
        <>
          {' '}
          <article className="record">
            {accountStatus(row)}
            {accountSummary(row)}
          </article>
          {notice(
            label(
              '订阅、自助和按量线路共享此额度。节点定期上报，离线时保留最后收到的策略。套餐原有额度和按量计费继续生效。',
            ),
          )}
        </>
      ) : (
        notice(label('此账户尚未启用共享额度。套餐和线路的原有规则继续生效。'))
      )}
    </>,
  )
}
export default {
  id: 'account-limits',
  label: '共享额度',
  view,
  mount,
  actions: {'account-limits-reload': mount},
}
