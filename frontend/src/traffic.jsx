import {textPart} from './react-root.js'
import {$, title, size, status, empty, button, symbol, tabs, options, notice} from './ui.js'
import {ui, name, node, catalog, isoDay, usageSum, rate} from './state.js'

const scopes = {host: '整机网卡', entry: '入口用量', transit: '中转实测'}
const periods = {today: '今日', week: '近 7 天', month: '本月', recent: '近 30 天'}
const explain = {
  host: '统计所选网卡的所有收发，可能包括转发两侧和其他进程。请勿与入口流量相加。',
  entry: '仅汇总已开启计量的前置入口。每条路径计一次，不重复累加中转或落地。',
  transit: '中转监听或隧道的独立读数，多个入口共用时只计一次。商家映射没有自管 Node，无法直接采集。',
}
const guidance = {
  host: '等待 Node 上报网卡数据，也可以在节点设置中检查所选接口。',
  entry: '在线路模板开启入口计量后，节点会记录之后的新用量。',
  transit: '在线路模板选择「网卡、入口及自管中转」，并确认配置了自管 IX。',
}
const directions = () => (ui.traffic === 'entry' ? ['上传', '下载'] : ['接收', '发送'])
const sumText = t => (t.missing ? '≥ ' : '') + size(t.total)
const dayMs = 86400000
const shortDay = day => day.slice(5).replace('-', '/')
function chart(days, rows) {
  const [rxLabel, txLabel] = directions()
  const series = days.map(day => ({day, ...usageSum(rows.filter(r => r.day === day))}))
  const peak = Math.max(1, ...series.map(d => d.total))
  const step = Math.max(1, Math.ceil(days.length / 6))
  const info = d =>
    d.day +
    '　' +
    (d.count
      ? rxLabel + ' ' + size(d.rx) + '　' + txLabel + ' ' + size(d.tx) + (d.missing ? '（有缺口）' : '')
      : '未采集')
  const end = series.at(-1)
  return (
    <div className="daily">
      <div className="axis">
        <span>{size(peak)}</span>
        <span>{size(peak / 2)}</span>
        <span>0</span>
      </div>
      <div className="plot">
        {series.map((d, i) => {
          const y1 = (d.rx / peak) * 100,
            y2 = (d.tx / peak) * 100
          return (
            <button
              key={i}
              type="button"
              data-do="day"
              className="day"
              data-name={info(d) ?? ''}
              aria-label={info(d) ?? ''}
            >
              <svg width="100%" height="100%" aria-hidden="true">
                {d.count ? (
                  <>
                    {' '}
                    <rect
                      className="rx"
                      x="0"
                      y={textPart(100 - y1) + '%'}
                      width="100%"
                      height={textPart(y1) + '%'}
                    />
                    <rect
                      className="tx"
                      x="0"
                      y={textPart(100 - y1 - y2) + '%'}
                      width="100%"
                      height={textPart(y2) + '%'}
                    />
                  </>
                ) : (
                  <rect className="gap" x="0" y="98%" width="100%" height="2%" />
                )}
              </svg>
              {i % step === 0 && <span>{shortDay(d.day)}</span>}
            </button>
          )
        })}
      </div>
      <p id="day-caption">{info(end)}</p>
    </div>
  )
}
export function focusDay(target) {
  const mark = target.closest('.day')
  if (!mark) return
  const caption = $('#day-caption')
  if (caption) caption.textContent = mark.dataset.name
}
function breakdown(rows, scope) {
  const [rxLabel, txLabel] = directions()
  const listeners = new Map(ui.state.plan.listeners.map(l => [l.id, l]))
  const series = new Map()
  for (const item of rows) {
    const id = scope === 'entry' ? item.service_id : item.listener_id
    const key = JSON.stringify([item.node_id, id])
    if (!series.has(key)) series.set(key, [])
    series.get(key).push(item)
  }
  const parts = [...series.values()]
    .map(values => {
      const row = values[0]
      const listener = listeners.get(row.listener_id)
      const s = node(row.node_id)
      const label = name('nodes', row.node_id)
      let extra = ''
      if (scope === 'entry') extra = name('services', row.service_id)
      if (scope === 'host')
        extra = s.online ? '收 ' + rate(s.rx_rate || 0) + '　发 ' + rate(s.tx_rate || 0) : '未连接'
      if (scope === 'transit')
        extra = listener ? '当前监听 ' + listener.port : '历史监听 ' + row.listener_id.slice(0, 8)
      return {label, extra, ...usageSum(values)}
    })
    .sort((a, b) => b.total - a.total)
  return (
    <div className="usage-rows">
      <div className="usage-row">
        <span>节点{scope === 'entry' && ' / 线路'}</span>
        <span>{rxLabel}</span>
        <span>{txLabel}</span>
        <span>合计</span>
      </div>
      {parts.map((value, index) => (
        <div key={index} className="usage-row">
          <div>
            <strong>{value.label}</strong>
            <small>{value.extra}</small>
          </div>
          <span>{size(value.rx)}</span>
          <span>{size(value.tx)}</span>
          <strong>{sumText(value)}</strong>
        </div>
      ))}
    </div>
  )
}
function control(name, label, items, chosen) {
  return (
    <select aria-label={label ?? ''} data-filter={name ?? ''}>
      {options([['', label], ...items.map(i => [i.id, i.name])], chosen)}
    </select>
  )
}
function warnings() {
  const month = isoDay(Date.now()).slice(0, 7)
  const values = new Map()
  for (const item of ui.state.usage) {
    if (item.role !== 'entry' || !item.day.startsWith(month)) continue
    values.set(item.service_id, (values.get(item.service_id) || 0) + item.rx + item.tx)
  }
  return catalog().services.filter(item => item.warn_bytes && values.get(item.id) >= item.warn_bytes)
}
export function trafficPage() {
  const scope = ui.traffic
  const now = Date.now()
  const count = {today: 1, week: 7, month: new Date(now).getUTCDate(), recent: 30}[ui.period]
  const days = Array.from({length: count}, (_, i) => isoDay(now - (count - i - 1) * dayMs))
  const rows = ui.state.usage.filter(
    item =>
      item.role === scope &&
      item.day >= days[0] &&
      item.day <= days.at(-1) &&
      (!ui.nodeFilter || ui.nodeFilter === item.node_id) &&
      (scope !== 'entry' || !ui.serviceFilter || ui.serviceFilter === item.service_id),
  )
  const totals = usageSum(rows)
  const [rxLabel, txLabel] = directions()
  const warn = warnings()
  const offline = ui.state.nodes.filter(n => !n.online && (!ui.nodeFilter || ui.nodeFilter === n.id))
  return (
    <>
      {' '}
      {title(
        '流量统计',
        '按 UTC 自然日统计，容量使用二进制单位。',
        tabs('period', periods, ui.period, '统计周期'),
      )}
      <section className="surface block traffic">
        <div className="between">
          {tabs('scope', scopes, scope, '统计范围')}
          <div className="filters">
            {control('nodeFilter', '全部节点', catalog().nodes, ui.nodeFilter)}
            {scope === 'entry' && control('serviceFilter', '全部线路', catalog().services, ui.serviceFilter)}
          </div>
        </div>
        {scope !== 'host' &&
          catalog().templates.some(t => ['nftables', 'iptables'].includes(t.driver) && t.meter) &&
          notice(
            '内核 NAT 转发按 IP 层字节统计，包含协议头和重传。其他内核入口按有效载荷统计，混合总量仅供运维参考。',
          )}
        {warn.length > 0 &&
          notice('以下线路已达到月用量预警值，转发仍在继续。' + warn.map(s => s.name).join('、'), 'warn')}
        {offline.length > 0 &&
          notice(offline.length + ' 个节点未连接。仅展示已上报的数据，未上报的时段不按零计算。', 'warn')}
        {totals.count ? (
          <>
            {' '}
            <div className="volume">
              <div>
                <span>
                  {periods[ui.period]}
                  {scopes[scope]}合计
                </span>
                <h2>{sumText(totals)}</h2>
                {totals.missing && status('数据有缺口', 'warn')}
              </div>
              <div className="directions">
                <span>
                  <small className="rx">{rxLabel}</small>
                  <strong>{size(totals.rx)}</strong>
                </span>
                <span>
                  <small className="tx">{txLabel}</small>
                  <strong>{size(totals.tx)}</strong>
                </span>
              </div>
            </div>
            {count > 1 && chart(days, rows)}
            {breakdown(rows, scope)}
          </>
        ) : (
          empty(
            'flow',
            '暂无用量记录',
            guidance[scope],
            button(
              scope === 'host' ? 'view-nodes' : 'view-templates',
              scope === 'host' ? '查看节点' : '查看模板',
              'stack',
            ),
          )
        )}
        {notice(explain[scope])}
      </section>
    </>
  )
}
