import {mountRegion} from './react-root.js'
import {$, button, input, select, size, title, notice, empty} from './ui.js'
import {catalog, request} from './state.js'
const kinds = {
  all: '全部资源',
  entry: '入口组',
  exit: '出口组',
  template: '线路模板',
  chain: '转发链',
  tunnel: '隧道',
  service: '转发线路',
  node: '入口节点',
  mapping: '商家映射',
}
function choices(kind) {
  const c = catalog()
  return (
    c[
      {entry: 'entry_groups', exit: 'exit_groups', node: 'nodes', service: 'services', mapping: 'mappings'}[
        kind
      ] || 'templates'
    ] || []
  ).map(x => [x.id, x.name || x.id])
}
const volume = x => (
  <span>
    {'↑ '}
    {size(x.rx)}
    {' · ↓ '}
    {size(x.tx)}
    {' · '}
    <strong>
      {x.missing ? '≥ ' : ''}
      {size(x.total)}
    </strong>
  </span>
)
function view(account) {
  return (
    <section className="surface block" id="rule-usage" data-account={(account || '') ?? ''}>
      <form id="rule-usage-options">
        <div className="fields">
          {!account && select('资源类型', 'kind', Object.entries(kinds), 'all')}
          {!account && select('资源', 'id', [['', '全部资源']], '')}
          {!account &&
            select(
              '统计方式',
              'history',
              [
                ['0', '当前引用的线路累计'],
                ['1', '按历史归属'],
              ],
              '0',
            )}
          {!account && input('已删除资源的 ID（可选）', 'removed', '', {maxLength: '128', disabled: true})}
          {input('开始日期 (UTC)', 'from', '', {type: 'date'})}
          {input('结束日期 (UTC)', 'to', '', {type: 'date'})}
        </div>
        <div className="inline">{button('usage-lookup', '查询', 'search', 'primary')}</div>
      </form>
      {notice('同一条线路的所有入口合计一次，不含共享中转与管理通信。标有 ≥ 的统计存在缺口。')}
      <div id="logical-results" aria-live="polite"></div>
    </section>
  )
}
let turn = 0
async function read(offset = 0) {
  const root = $('#rule-usage'),
    form = $('#rule-usage-options'),
    box = $('#logical-results')
  if (!root || !box) return
  const me = ++turn
  const account = root.dataset.account
  const args = new URLSearchParams(new FormData(form))
  if (account) args.set('account', account)
  else if (args.get('history') === '1' && args.get('kind') !== 'all' && args.get('removed')?.trim())
    args.set('id', args.get('removed').trim())
  args.delete('removed')
  args.set('offset', String(offset))
  const res = await request((account ? '/portal' : '') + '/logical-usage?' + args.toString())
  if (!root.isConnected || turn !== me) return
  if (account && res.account !== account) throw Object.assign(new Error('登录状态已变更'), {status: 401})
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h3>
          {res.current} <span data-i18n="">条当前引用</span>
        </h3>
        {volume(res)}
      </div>
      {res.rules ? (
        <>
          {' '}
          <details className="fold">
            <summary data-i18n="">每日用量</summary>
            {(res.days || []).map((day, index) => (
              <div key={index} className="between">
                <time>{day.day}</time>
                {volume(day)}
              </div>
            ))}
          </details>
          {res.rows.map((row, index) => (
            <div key={row.id ?? index} className="record">
              <div className="between">
                <strong translate="no">{row.name || row.id}</strong>
                {volume(row)}
              </div>
              <small>
                {row.entries} <span data-i18n="">个计量入口</span>
              </small>
            </div>
          ))}
          <div className="inline">
            {offset > 0 && button('usage-offset', '上一页', 'back', 'small', String(offset - 100))}
            <small>
              {offset + 1}–{offset + res.rows.length}
              {' / '}
              {res.rules}
            </small>
            {offset + 100 < res.rules &&
              button('usage-offset', '下一页', 'next', 'small', String(offset + 100))}
          </div>
        </>
      ) : (
        empty('flow', '暂无关联线路', '请核对资源选择和时间范围。')
      )}
    </>,
  )
}
async function mount() {
  const form = $('#rule-usage-options')
  if (!form) return
  form.onsubmit = e => e.preventDefault()
  if (form.elements.kind) {
    const {kind, history, removed} = form.elements
    const controls = () => {
      removed.disabled = history.value !== '1' || kind.value === 'all'
      removed.closest('label').hidden = removed.disabled
      form.elements.id.disabled = kind.value === 'all' || (!removed.disabled && !!removed.value.trim())
    }
    history.onchange = controls
    removed.oninput = controls
    controls()
    kind.onchange = () => {
      const k = form.elements.kind.value
      const field = form.elements.id
      removed.value = ''
      controls()
      const items = k === 'all' ? [['', '全部资源']] : choices(k)
      field.replaceChildren(...items.map(([id, label]) => new Option(label, id)))
    }
  }
  await read()
}
const actions = {'usage-lookup': () => read(), 'usage-offset': off => read(Number(off))}
export const customerUsage = {
  id: 'rule-usage',
  label: '线路用量',
  view: d => view(d.accounts[0].id),
  mount,
  actions,
}
export default {
  id: 'logical-usage',
  label: '线路用量',
  group: '运行监控',
  icon: 'flow',
  view: () => (
    <>
      {' '}
      {title('线路用量', '按逻辑线路归集，保留已移除入口的历史。')}
      {view()}
    </>
  ),
  mount,
  actions,
}
