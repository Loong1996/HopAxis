import {mountRegion} from './react-root.js'
import {creditStatus} from './meter-credit.js'
import {productSummary} from './account-product.js'
import {$, status, notice, size, button} from './ui.js'
import {request} from './state.js'
import {tariff, carryText} from './metered-rate.js'
import {money} from './commerce-view.js'

const labels = {
  opening: '等待开通确认',
  active: '已启用',
  failed: '开通已回退',
  paused: '已暂停',
  starting: '恢复中',
  stopping: '停服中',
  wait_start: '等待恢复',
  wait_stop: '等待停服',
  review: '待管理员核对',
  closed: '已终止',
}

export function meteredRows(data, admin = false) {
  if (!data.items.length) return notice(admin ? '还没有按流量计费的授权。' : '暂无按流量计费的线路。')
  return (
    <>
      {' '}
      {data.metered_closed && notice('按量计费已关闭，停服前流量继续结算。', 'warn')}
      {data.items.map((item, index) => {
        const name = admin ? data.accounts.find(a => a.id === item.account)?.email : ''
        const state =
          item.stop && !item.end && !['failed', 'review'].includes(item.state) ? '终止中' : labels[item.state]
        const latest = item.orders[0]
        return (
          <article key={item.id ?? index} className="record">
            <div className="between">
              <strong>
                {item.name || '按量线路'} {admin && ' · ' + item.service}
              </strong>
              {status(state, item.state === 'active' && !item.stop ? 'ok' : item.end ? 'muted' : 'warn')}
            </div>
            {admin && (
              <p>
                {name}
                {' · 授权号 '}
                {item.id}
              </p>
            )}
            <p>
              {tariff(item.rate)}
              {' 倍 · '}
              {item.double_total ? '双向合计 ×2' : '双向合计'}
              {' · '}
              {item.rate.price_milli ? '不足一分跨日结转' : '每日取整'}
              {' · '}
              {item.start}
              {' 起 '}
              {item.end && '至 ' + item.end}
              {' · '}
              {item.entries}
              {' 个入口'}
              {productSummary(item.product_rate, false)}
            </p>
            {carryText(item)}
            {creditStatus(item)}
            {item.inventory && (
              <>
                {' '}
                <p>
                  <span data-i18n="">本账户持有规则</span> {item.inventory.rules}
                  {' / '}
                  {item.inventory.rule_limit || '不限'}
                  {' ·'}
                  <span data-i18n="">剩余账户名额</span>{' '}
                  {item.inventory.remaining < 0 ? '不限' : item.inventory.remaining}
                </p>
                {item.end && notice('已停服，删除对应线路后释放规则占用。')}
              </>
            )}
            {(item.endpoints || []).map((ep, index) => (
              <p key={index}>
                <code>{ep}</code>
              </p>
            ))}
            {item.due > 0 && notice('待扣 ' + money(item.due) + '。请补足欠款并保留正余额。', 'warn')}
            {item.state === 'paused' &&
              !item.stop &&
              notice('账号启用且补扣后仍有余额，系统会自动尝试恢复。')}
            {latest ? (
              <details>
                <summary>
                  UTC 日账单（{item.orders.length}
                  {'） · 最近 '}
                  {latest.day}
                  {' 已扣 '}
                  {money(latest.paid)}
                </summary>
                {item.orders.map((o, index) => (
                  <div key={index} className="record">
                    <div className="between">
                      <strong>{o.day}</strong>
                      <span>
                        {'已扣 '}
                        {money(o.paid)}
                        {' / 应付 '}
                        {money(o.cost)}
                      </span>
                    </div>
                    <p>
                      {'上传 '}
                      {size(o.rx)}
                      {' · 下载 '}
                      {size(o.tx)}
                      {' · 已上报 '}
                      {o.reported}/{item.entries}
                      {' 个入口'}
                    </p>
                    {o.gap && notice('计量有缺口或异常，保留此前可信读数，暂停该日新增计费。', 'warn')}
                    {o.ref && (
                      <small>
                        {'最近流水 '}
                        {o.ref}
                      </small>
                    )}
                  </div>
                ))}
              </details>
            ) : (
              notice('尚无入口上报，不估算流量。')
            )}
            {admin &&
              !item.stop &&
              !item.end &&
              item.state !== 'failed' &&
              button('metered-stop', '终止授权', 'pause', 'small red', item.id)}
            {admin &&
              item.end &&
              item.inventory &&
              button('metered-delete', '删除已停服线路', 'trash', 'small red', item.id)}
          </article>
        )
      })}
    </>
  )
}

function view(data) {
  return (
    <div id="metered-portal" data-account={(data?.accounts?.[0]?.id || '') ?? ''}>
      正在读取按量账单…
    </div>
  )
}
async function mount() {
  const box = $('#metered-portal')
  if (!box) return
  try {
    const data = await request('/portal/metered')
    if (!box.isConnected) return
    if (!box.dataset.account || data.account !== box.dataset.account)
      throw Object.assign(new Error('账户已变更，请重新登录。'), {status: 401})
    mountRegion(
      box,
      <>
        {' '}
        <div className="between">
          <h3>按量线路</h3>
          {button('metered-refresh', '刷新账单', 'refresh', 'small')}
        </div>
        {notice('按 UTC 日合计入口上传和下载，按倍率计算到分，余额不足会暂停服务。')}
        {meteredRows(data)}
      </>,
    )
  } catch (e) {
    if (!box.isConnected) return
    if (e.status === 401) throw e
    box.textContent = e.message
  }
}
export default {id: 'metered', label: '按量账单', view, mount, actions: {'metered-refresh': mount}}
