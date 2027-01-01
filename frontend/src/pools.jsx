import {mountRegion, textPart} from './react-root.js'
import {$, select, button, title, notice} from './ui.js'
import {catalog, ui, request, protocols} from './state.js'

let nodeID = '',
  protocol = 'both',
  current = null,
  active = '',
  cursor = 0
const names = {free: '空闲', used: '已用', shared: '共享', excluded: '排除', blocked: '冲突'}
function result() {
  if (!current) return <p role="status">正在读取端口池…</p>
  const a = current
  const rows = (a.ranges || []).filter(x => !active || x.state === active)
  const page = Math.min(cursor, Math.max(0, Math.ceil(rows.length / 80) - 1))
  return (
    <>
      {' '}
      <div className="pool-counts">
        {[
          ['', '全部', a.total],
          ['free', '可用', a.free],
          ['used', '独占', a.used - a.shared],
          ['shared', '共享', a.shared],
          ['excluded', '排除', a.excluded],
          ['blocked', '冲突', a.blocked],
        ].map(([id, label, value]) => (
          <button key={id} type="button" data-do="pool-state" data-id={id ?? ''} aria-pressed={id === active}>
            <small>{label}</small>
            <strong>{value}</strong>
          </button>
        ))}
      </div>
      {a.manual && notice('尚未设置端口池，仅列出已配置的监听。手动指定时在变更预览中核对。')}
      <div className="pool-grid">
        {rows.slice(page * 80, page * 80 + 80).map((x, index) => (
          <div key={index} className={'pool-slot ' + textPart(x.state)}>
            <strong>
              {x.start}
              {x.end !== x.start ? '–' + x.end : ''}
            </strong>
            <small>{names[x.state]}</small>
            {x.detail && (
              <span>
                {x.detail.replace(
                  /入口 ([A-Za-z0-9_.-]+)/g,
                  (v, id) => catalog().services.find(s => s.id === id)?.name || v,
                )}
              </span>
            )}
          </div>
        ))}
      </div>
      {!rows.length && <p>这个范围没有匹配的端口。</p>}
      {rows.length > 80 && (
        <div className="between">
          {page > 0 && button('pool-page', '上一页', 'back', 'small', page - 1)}
          <small>
            {'第 '}
            {page + 1}
            {' / '}
            {Math.ceil(rows.length / 80)}
            {' 页'}
          </small>
          {(page + 1) * 80 < rows.length && button('pool-page', '下一页', 'next', 'small', page + 1)}
        </div>
      )}
    </>
  )
}
function view() {
  const nodes = catalog().nodes
  if (!nodes.some(n => n.id === nodeID)) nodeID = nodes[0]?.id || ''
  return (
    <>
      {' '}
      {title(
        '端口池',
        '按协议核对已提交的监听和 NAT 映射。实际占用以下发时的绑定检查为准。',
        nodeID
          ? button('edit-nodes', '编辑端口池', 'edit', '', nodeID)
          : button('new-nodes', '接入节点', 'add', 'primary'),
      )}
      <section className="surface block">
        {nodeID ? (
          <>
            {' '}
            <div className="fields" id="pool-controls">
              {select(
                '节点',
                'pool_node',
                nodes.map(n => [n.id, n.name || n.id]),
                nodeID,
              )}
              {select('筛选协议', 'pool_protocol', Object.entries(protocols), protocol)}
            </div>
            <div id="pool-result">
              <p>正在读取端口池…</p>
            </div>
          </>
        ) : (
          <p>请先添加节点。</p>
        )}
      </section>
    </>
  )
}
function draw() {
  const box = $('#pool-result')
  if (box) mountRegion(box, result())
}
async function mount() {
  const form = $('#pool-controls')
  if (!form) return
  const box = $('#pool-result')
  form.onchange = () => {
    nodeID = $('[name=pool_node]', form).value
    protocol = $('[name=pool_protocol]', form).value
    active = ''
    cursor = 0
    ui.redraw()
  }
  const data = await request('/nodes/' + encodeURIComponent(nodeID) + '/ports?protocol=' + protocol)
  if (!box.isConnected) return
  current = data
  draw()
}
export default {
  id: 'ports',
  label: '端口池',
  group: '网络资源',
  icon: 'grid',
  view,
  mount,
  actions: {
    'pool-state': id => {
      active = id
      cursor = 0
      draw()
    },
    'pool-page': id => {
      cursor = Number(id)
      draw()
    },
  },
}
