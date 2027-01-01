import './renderer.js'
import {mountRegion} from './react-root.js'
import {createPortal} from './react-dom.js'
import {usePublicSnapshot} from './public-snapshot.js'
import {$, size, stamp, status} from './ui.js'
import {installI18n, t} from './i18n.js'
import {fields} from './metrics-fields.js'
installI18n()
const endpoint = location.pathname.startsWith('/monitor/')
  ? '/api/v2/public' + location.pathname
  : '/api/v2/public/metrics' + location.pathname
function format(k, v) {
  if (!Number.isFinite(v)) return '—'
  if (k === 'traffic') return size(v)
  if (k === 'send' || k === 'receive') return size(v) + '/s'
  if (k === 'latency') return v.toFixed(1) + ' ms'
  return v.toFixed(1) + '%'
}
function MetricChart({host, k, at}) {
  const span = host.hours * 3600
  const points = host.points || []
  const samples = points.filter(p => p.online && Number.isFinite(p.values[k])).map(p => p.values[k])
  const max = ['cpu', 'memory', 'disk', 'success', 'failure'].includes(k) ? 100 : Math.max(1, ...samples)
  const last = points.at(-1)
  let path = '',
    prev = null
  const dots = []
  for (const p of points) {
    const v = p.values[k]
    if (!p.online || !Number.isFinite(v)) {
      prev = null
      continue
    }
    const x = 4 + (Math.max(0, span + p.at - at) / span) * 292,
      y = 64 - (Math.max(0, v) / max) * 58
    path += (prev && p.at - prev.at <= host.step * 1.75 ? ' L' : ' M') + x.toFixed(2) + ' ' + y.toFixed(2)
    dots.push(
      <circle key={p.at} cx={x} cy={y} r="2">
        <title>
          {stamp(p.at * 1000)}
          {' · '}
          {format(k, v)}
        </title>
      </circle>,
    )
    prev = p
  }
  const val = last?.online ? format(k, last.values[k]) : '—'
  return (
    <div className="sb-uptime spark">
      <div className="between">
        <span data-i18n="">{fields[k]}</span>
        <strong>{val}</strong>
      </div>
      {samples.length ? (
        <svg viewBox="0 0 300 70" role="img" aria-label={t(fields[k]) + ' ' + val}>
          <path className="guide" d="M4 6H296M4 35H296M4 64H296" />
          <path d={path} />
          {dots}
        </svg>
      ) : (
        <p data-i18n="">等待有效采样</p>
      )}
      <small className="between">
        <time>{stamp((at - span) * 1000)}</time>
        <time>{stamp(at * 1000)}</time>
      </small>
    </div>
  )
}
function HostDetail({host, at}) {
  const [windowHours, setWindowHours] = React.useState(0)
  const hours = Math.min(windowHours || host.hours, host.hours)
  const points = (host.points || []).filter(p => p.at >= at - hours * 3600)
  const scoped = {...host, hours, points}
  const ranges = [1, 6, 24, 72, 168, 720].filter(v => v <= host.hours)
  return (
    <section className="surface block">
      <div className="between">
        <h2 translate="no">{host.alias}</h2>
        <a href="#all" data-i18n="">
          全部主机
        </a>
      </div>
      <div className="between">
        <label>
          <span data-i18n="">时间范围</span>
          <select id="metric-window" value={hours} onChange={e => setWindowHours(Number(e.target.value))}>
            {ranges.map(n => (
              <option key={n} value={n}>
                {n}
                {' h'}
              </option>
            ))}
          </select>
        </label>
        <small>
          {points.length} <span data-i18n="">个采样点</span>
          {' · '}
          {host.step / 60}
          {' min'}
        </small>
      </div>
      <div className="sb-cards">
        {host.fields.map(k => (
          <MetricChart key={k} host={scoped} k={k} at={at} />
        ))}
      </div>
      <h3 data-i18n="">主机采样明细</h3>
      <div className="metric-table" tabIndex="0">
        <table>
          <thead>
            <tr>
              <th data-i18n="">采样时间</th>
              <th data-i18n="">状态</th>
              {host.fields.map(k => (
                <th key={k} data-i18n="">
                  {fields[k]}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {points
              .slice()
              .reverse()
              .map(p => (
                <tr key={p.at}>
                  <td>{stamp(p.at * 1000)}</td>
                  <td>{t(p.online ? '在线' : '离线')}</td>
                  {host.fields.map(k => (
                    <td key={k}>{p.online ? format(k, p.values[k]) : '—'}</td>
                  ))}
                </tr>
              ))}
          </tbody>
        </table>
      </div>
    </section>
  )
}

function HostOverview({hosts, at}) {
  return hosts.map((host, index) => {
    const url = '#host-' + (index + 1)
    return (
      <section key={url} className="surface block">
        <div className="between">
          <h2>
            <a href={url} translate="no">
              {host.alias}
            </a>
          </h2>
          <div className="inline">
            <a href={url} data-i18n="">
              查看明细
            </a>
            <small>{host.hours} h</small>
            {host.points?.at(-1)?.online ? status('在线', 'ok') : status('离线', 'warn')}
          </div>
        </div>
        <div className="sb-cards">
          {host.fields.map(k => (
            <MetricChart key={k} host={host} k={k} at={at} />
          ))}
        </div>
      </section>
    )
  })
}

const readIndex = () => Number(/^#host-(\d+)$/.exec(location.hash)?.[1]) - 1
function PublicMetrics() {
  const [index, setIndex] = React.useState(readIndex)
  React.useEffect(() => {
    const update = () => setIndex(readIndex())
    window.addEventListener('hashchange', update)
    return () => window.removeEventListener('hashchange', update)
  }, [])
  const {phase, data} = usePublicSnapshot(endpoint, 9000, $('#metrics-refresh'))
  const host = data?.hosts[index]
  const message = data
    ? stamp(data.at * 1000)
    : phase === 'closed'
      ? '状态页未开放'
      : phase === 'failed'
        ? '暂时没有最新状态，请稍后重试。'
        : '正在加载状态…'
  return (
    <>
      {createPortal(<span data-i18n="">{message}</span>, $('#metrics-stamp'))}
      {host ? (
        <HostDetail key={index} host={host} at={data.at} />
      ) : (
        data && <HostOverview hosts={data.hosts} at={data.at} />
      )}
    </>
  )
}

mountRegion($('#metrics-output'), <PublicMetrics />)
