import {button, input, notice, details, stamp} from './ui.js'
import {request, name} from './state.js'
import {open} from './sheet.js'
import {historicalRollback} from './node-versions.js'

function later(a, b) {
  const parts = v => (/^v2[.][0-9]{1,4}[.][0-9]{1,4}$/.test(v) ? v.slice(3).split('.').map(Number) : [])
  const [m, p] = parts(a),
    [n, q] = parts(b)
  return m > n || (m === n && p > q)
}

export async function browse(page, manual) {
  const data = manual ? {releases: [], page: 1} : await request('/updates/history', {page})
  open({
    title: '正式版历史与兼容对照',
    wide: true,
    apply: '比较版本',
    body: (
      <>
        {' '}
        {notice('控制器和节点共用正式版号，各自在本机核验发布制品。v2.2.0 之前的版本需离线处理。')}
        {manual && notice('本机禁止回源，请按已核验的正式版本号对照。')}
        {input('控制器目标版本', 'panel', data.releases[0]?.tag_name || '', {
          required: true,
          placeholder: 'v2.x.y',
        })}
        {input('节点目标版本', 'node', data.releases[0]?.tag_name || '', {
          required: true,
          placeholder: 'v2.x.y',
        })}
        {data.releases.map((v, index) => (
          <div key={index} className="record">
            <div className="between">
              <strong>{v.tag_name}</strong>
              <small>{stamp(v.published_at)}</small>
            </div>
            <div className="inline">
              {button('history-panel', '选为控制器', 'display', 'small', v.tag_name)}
              {button('history-node', '选为节点', 'package', 'small', v.tag_name)}
            </div>
            <details className="fold">
              <summary>版本说明</summary>
              <p data-i18n-skip="">{v.body || '没有发布说明'}</p>
            </details>
          </div>
        ))}
        {!manual && (
          <div className="inline">
            {page > 1 && button('history-page', '上一页', 'history', 'small', String(page - 1))}
            <small>
              {'第 '}
              {page}
              {' 页'}
            </small>
            {data.more && button('history-page', '下一页', 'next', 'small', String(page + 1))}
          </div>
        )}
      </>
    ),
    confirm: d => compare(d.get('panel').trim(), d.get('node').trim()),
  })
}

let selection
async function compare(panel, node) {
  const x = await request('/updates/compare?' + new URLSearchParams({panel, node}))
  selection = x
  const allowed = x.nodes.filter(n => n.eligible)
  open({
    title: '回退影响',
    push: true,
    body: (
      <>
        {' '}
        {details([
          ['控制器', x.current + ' → ' + x.panel],
          ['节点目标', x.node],
          ['目录版本', x.revision],
        ])}
        {notice(x.order)}
        {notice('按当前配置核对兼容限制。实际操作仍需本机授权、备份、制品校验与启动回执。')}
        {x.block
          ? notice(x.block, 'warn')
          : later(x.current, x.panel) && button('history-back', '回退控制器', 'history', 'small', x.panel)}
        <h3>节点兼容检查</h3>
        {x.nodes.map((n, index) => (
          <div key={index} className="record">
            <strong>
              {name('nodes', n.node)}
              {' · '}
              {n.current || '未上报'}
            </strong>
            <p>{n.block || (n.eligible ? '可提交回退' : '目标与当前相同或更高')}</p>
          </div>
        ))}
        {allowed.length > 0 && button('history-wave', '选择可回退节点', 'history', 'primary', x.node)}
      </>
    ),
  })
}
export function historyWave(v) {
  if (selection?.node !== v) throw new Error('请重新比较目标版本。')
  historicalRollback(
    v,
    selection.nodes.filter(n => n.eligible).map(n => n.node),
  )
}
