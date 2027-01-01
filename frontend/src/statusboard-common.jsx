import {status, stamp} from './ui.js'

const levels = {
  up: ['在线', 'ok'],
  waiting: ['待上报', 'muted'],
  down: ['连接异常', 'bad'],
  degraded: ['部分异常', 'warn'],
  disabled: ['已停用', 'muted'],
}
export function uptime(h, at) {
  const total = h.days.reduce((sum, d) => sum + d.total, 0)
  const up = h.days.reduce((sum, d) => sum + d.up, 0)
  return (
    <article className="sb-uptime" key={h.kind + '/' + h.alias}>
      <div className="between">
        <div>
          <strong translate="no">{h.alias}</strong>
          <small data-i18n="">
            {(h.kind === 'service' ? '线路' : '节点') +
              ' · ' +
              (total ? ((up / total) * 100).toFixed(2) + '% 在线 · ' + total + ' 次采样' : '尚无有效采样')}
          </small>
        </div>
        {status(...(levels[h.state] || levels.waiting))}
      </div>
      <div className="sb-days">
        {h.days.map((d, i) => {
          const day = new Date(Date.parse(at) - (h.days.length - 1 - i) * 86400000).toISOString().slice(5, 10)
          const hint = d.total ? day + ' · ' + d.up + ' / ' + d.total + ' 次在线' : day + ' · 无样本'
          return (
            <span
              key={day}
              className={(!d.total ? 'empty-day' : d.up === d.total ? 'ok' : d.up ? 'warn' : 'bad') ?? ''}
              title={hint ?? ''}
              aria-label={hint ?? ''}
              role="img"
              data-i18n=""
            >
              <i></i>
              {day}
            </span>
          )
        })}
      </div>
    </article>
  )
}
export function historyList(items, at) {
  return (
    <>
      {' '}
      <div className="sb-cards">{items.map(i => uptime(i, at))}</div>
      <small className="sb-legend" data-i18n="">
        {'近 7 个 UTC 自然日（含今天）。绿色为样本全部在线，橙色为部分在线，红色为未在线，灰色为没有有效样本。最近更新于 ' +
          stamp(at) +
          '。'}
      </small>
    </>
  )
}
