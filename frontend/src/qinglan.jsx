import {icon, button, tool, status, size} from './ui.js'
import {ui, name, protocolName, isoDay} from './state.js'
export const qinglan = () => document.documentElement.dataset.themeLayout === 'qinglan'
const strokes = {
  routes: 'M3 6h14l-4-4m4 4-4 4M21 18H7l4 4m-4-4 4-4M3 12h18',
  stack: 'M12 2 2 7l10 5 10-5ZM3 12l9 5 9-5M3 17l9 5 9-5',
  node: 'M4 8h16v12H4zM7 8V5h10v3M9 12h6m-6 4h6M1 20h22',
  pulse: 'M2 15h4l4-10 4 15 4-12 2 7h2M3 3h18',
  card: 'M3 6q9-4 18 0v13q-9 4-18 0ZM3 10h18m-14 4h3m4 0h3',
  grid: 'M12 2 7 7l5 5 5-5ZM7 8l-5 5 5 5 5-5 5 5 5-5-5-5M8 17l4 5 4-5',
  tools: 'M5 4v16M12 4v16M19 4v16M2 10h6m1 5h6m1-8h6',
  bell: 'M5 16h14l-2-5V9a5 5 0 0 0-10 0v2ZM4 19h16M12 4V2m-2 17q2 5 4 0',
  entry: 'M2 20h20M4 20V11h16v9M2 11q6 0 10-8 4 8 10 8M8 20v-7m8 0v7M12 3V1',
  transit: 'M2 8q10-1 10-6 0 5 10 6H2M4 8l3 4h10l3-4M8 12v6m8-6v6M3 18h18M1 21h22',
  target: 'M2 16l6-9 4 7 4-12 6 14M3 19h15m-10 3h12',
  menu: 'M3 6h18M3 12h18M3 18h18',
}
export const brush = key =>
  strokes[key] ? (
    <svg viewBox="0 0 24 24" className="icon ql-icon" aria-hidden="true">
      <path d={strokes[key]} />
    </svg>
  ) : (
    icon(key)
  )
export function summary(all, traffic) {
  const {nodes} = ui.state
  const reported = traffic && all.filter(row => row.usage !== undefined)
  return (
    <div className="ql-stats">
      <span>
        <i></i>
        <strong>
          {nodes.filter(n => n.online).length}
          {' / '}
          {nodes.length}
        </strong>{' '}
        <span data-i18n="">在线节点</span>
      </span>
      <span>
        <strong>{all.filter(row => row.category === 'enabled').length}</strong>{' '}
        <span data-i18n="">已启用</span>
      </span>
      {reported?.length > 0 && (
        <span>
          <span data-i18n="">本月入口用量</span>{' '}
          <strong>
            {reported.some(row => row.missing) ? '≥ ' : ''}
            {size(
              reported.reduce((n, row) => n + row.usage, 0),
              1,
            )}
          </strong>
        </span>
      )}
    </div>
  )
}

// Do not turn a missing day into a zero or interpolate across a reporting gap.
function sevenDays(visible) {
  const end = Date.now()
  const days = new Map(Array.from({length: 7}, (_, i) => [isoDay(end - (6 - i) * 86400000), i]))
  const lines = new Map(
    visible.filter(row => row.template?.meter).map(row => [row.item.id, Array(7).fill(null)]),
  )
  for (const u of ui.state.usage) {
    const line = lines.get(u.service_id),
      day = days.get(u.day)
    if (line && day !== undefined && u.role === 'entry') line[day] = (line[day] || 0) + u.rx + u.tx
  }
  return lines
}
function chart(line) {
  if (!line?.some(n => n !== null)) return '—'
  const top = Math.max(...line, 1)
  let d = ''
  const points = line.map((n, i) => {
    if (n === null) return ''
    const x = i * 14 + 3,
      y = 23 - (20 * n) / top
    d += (i && line[i - 1] !== null ? 'L' : 'M') + x + ' ' + y
    return <circle key={i} cx={x} cy={y} r="1.85" />
  })
  return (
    <svg className="ql-spark" role="img" viewBox="0 0 90 26">
      <title>{line.map(n => size(n, 1)).join(' · ')}</title>
      <path d={d} />
      {points}
    </svg>
  )
}

export function overview(visible, controls, traffic, portCell) {
  const lines = traffic && sevenDays(visible)
  return (
    <div className="ql-lines">
      <table>
        <thead>
          <tr>
            {[
              '线路名称',
              '入口端口',
              '传输协议',
              ...(traffic ? ['近七日入口流量', '本月入口用量'] : []),
              '状态',
              '操作',
            ].map(label => (
              <th key={label} data-i18n="" scope="col">
                {label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {visible.map((row, index) => {
            const {item, template, paths, tone, text, usage, missing} = row
            const entry = paths[0]?.entry || template?.paths?.[0]?.entry
            const mark = entry ? name('nodes', entry) : item.name || item.target
            const volume = !template?.meter
              ? '未采集'
              : usage === undefined
                ? item.disabled
                  ? '暂无用量'
                  : '待上报'
                : (missing ? '≥ ' : '') + size(usage, 1)
            return (
              <tr key={index} data-row-key={item.id ?? ''}>
                <th scope="row">
                  <button type="button" data-do="select-service" data-id={item.id ?? ''}>
                    <i aria-hidden="true" translate="no">
                      {Array.from(mark || '·')[0]}
                    </i>
                    <bdi translate="no">{item.name || item.target}</bdi>
                  </button>
                </th>
                <td className="ql-port">{portCell(row)}</td>
                <td className="ql-protocol">{protocolName(template?.protocol) || '—'}</td>
                {traffic && (
                  <>
                    {' '}
                    <td className="ql-trend">{chart(lines.get(item.id))}</td>
                    <td className="ql-bytes">
                      {template?.meter ? (
                        <button type="button" data-i18n="" data-do="service-usage" data-id={item.id ?? ''}>
                          {volume}
                        </button>
                      ) : (
                        <span data-i18n="">{volume}</span>
                      )}
                    </td>
                  </>
                )}
                <td className="ql-status">{status(text, tone)}</td>
                <td className="ql-actions">
                  {!ui.state.staff &&
                    paths.length > 0 &&
                    button('route-health', '诊断', '', 'small plain', item.id)}
                  {tool('select-service', '查看路径', 'more', item.id)}
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
      {controls || (
        <small data-i18n="">
          {'共 '}
          {visible.length}
          {' 条线路'}
        </small>
      )}
    </div>
  )
}
