import {mountRegion, appendRegion, textPart} from './react-root.js'
import {$, $$, select, button, notice} from './ui.js'
import {ui, request} from './state.js'
import {guarded, report} from './sheet.js'
import {bindOrder} from './batch-order.js'
import {pageControls} from './route-pages.js'

let filters = {},
  checked = new Set(),
  serial = 0
function reset() {
  filters = {}
  checked.clear()
  serial++
}
window.addEventListener('session-expired', reset)
document.addEventListener('click', e => {
  if (e.target.closest('[data-do=logout]')) reset()
})

export function serverDirectory(all, table) {
  const revision = ui.state.revision
  const index = new Map(all.map(row => [row.item.id, row]))
  const state = ui.routeFilter
  const query = {
    ...filters,
    query: ui.search,
    state: {enabled: 'on', disabled: 'off', attention: 'selected'}[state] || '',
  }
  if (state === 'attention')
    query.ids = all.filter(row => row.category === 'attention').map(row => row.item.id)
  const scope = JSON.stringify(['directory', filters, ui.search, state])
  const prior = ui.routePager
  const page = prior?.scope === scope ? prior.page : 1,
    size = prior?.size || 50
  const token = ++serial
  const get = (action, extra) =>
    request('/batch-directory', {action, ...query, size, page: page - 1, ...extra})
  queueMicrotask(async () => {
    const root = $('#server-directory')
    if (!root || token !== serial) return
    try {
      const result = await get('page')
      if (!root.isConnected || token !== serial) return
      if (result.revision !== revision) throw new Error('目录已更新，请刷新。')
      const rows = result.rules
      const start = result.page * size
      const pages = Math.max(1, Math.ceil(result.total / size))
      ui.routePager = {page: result.page + 1, size, pages, scope}
      const byID = items => items.map(i => [i.id, i.name || i.id])
      const field = (label, k, items) => select(label, k, [['', '全部'], ...items], filters[k] || '')
      const kinds = {
        ordinary: '普通线路',
        self: '自助',
        managed: '代建',
        subscription: '订阅',
        metered: '按量',
        forward: '转发组',
      }
      for (const id of checked) if (!index.has(id)) checked.delete(id)
      const movable =
        !query.query &&
        !query.state &&
        !filters.template &&
        !filters.owner &&
        !filters.entry &&
        !filters.group
      mountRegion(
        root,
        <>
          {' '}
          <div className="fields">
            {field('业务类型', 'kind', Object.entries(kinds))}
            {field('线路模板', 'template', byID(ui.state.catalog.templates))}
            {field('入口', 'entry', byID(ui.state.catalog.nodes))}
            {field('用户或归属', 'owner', Object.entries(result.owners))}
            {field('分组', 'group', [
              ['ungrouped', '未分组'],
              ...Object.keys(result.categories).map(g => ['g:' + g, g]),
            ])}
          </div>
          <div className="actions">
            <button type="button" className="btn small" data-pick="">
              选中全部可操作项
            </button>
            <button type="button" className="btn small plain" data-clear="">
              清空选择
            </button>
            <button type="button" className="btn small primary" data-manage="">
              批量操作
            </button>
            <button type="button" className="btn small plain" data-reset="">
              清除筛选
            </button>
            <small data-total=""></small>
          </div>
          <small>
            {movable ? '拖动序号排序，或点击序号移到任意位置。' : '仅保留业务类型筛选后可手工排序。'}
            {' 点击列名进入按列排序的列表。'}
          </small>
          {rows.length ? (
            <>
              {' '}
              {pageControls(start, result.total, all.length)}
              {table(rows.map(r => index.get(r.id)))}
            </>
          ) : (
            notice('没有匹配的线路')
          )}
        </>,
      )
      const tr = $$('tbody tr', root)
      function draw() {
        $('[data-total]', root).textContent = '已选 ' + checked.size + ' · 匹配 ' + result.total
        $('[data-manage]', root).disabled = !checked.size
        for (const el of $$('[data-choice]', root)) el.checked = checked.has(el.dataset.choice)
      }
      for (const [i, el] of tr.entries()) {
        const r = rows[i]
        el.dataset.line = r.id
        appendRegion(
          el.cells[0],
          <>
            {' '}
            <small>
              {kinds[r.kind]}
              {' · '}
              {r.account || '—'}
            </small>
            {!r.readonly && (
              <input
                type="checkbox"
                data-choice={r.id ?? ''}
                aria-label={'选择 ' + textPart(r.name || r.id)}
              />
            )}
          </>,
          true,
        )
      }
      draw()
      root.onchange = e => {
        if (e.target.name) {
          filters[e.target.name] = e.target.value
          ui.redraw()
          return
        }
        const id = e.target.dataset.choice
        if (id) {
          if (e.target.checked) checked.add(id)
          else checked.delete(id)
          draw()
        }
      }
      root.onclick = e => {
        if (e.target.closest('[data-do=route-sort]')) ui.routeView = 'list'
        if (e.target.closest('[data-clear]')) {
          checked.clear()
          draw()
        }
        if (e.target.closest('[data-reset]')) {
          filters = {}
          ui.search = ''
          ui.routeFilter = 'all'
          ui.redraw()
        }
        if (e.target.closest('[data-pick]'))
          guarded(async () => {
            const pick = await get('select')
            if (result.stamp !== pick.stamp || !root.isConnected) throw new Error('目录已更新，请刷新。')
            for (const id of pick.ids) checked.add(id)
            draw()
          })
        if (e.target.closest('[data-manage]'))
          guarded(async () => {
            const {openBatch} = await import('./batch.js')
            if (root.isConnected) openBatch(checked)
          })
      }
      if (movable) {
        const prev = $('[data-route-step=prev]', root),
          next = $('[data-route-step=next]', root)
        if (prev && start) prev.dataset.position = start
        if (next && result.page + 1 < pages) next.dataset.position = start + size + 1
        bindOrder(root, tr, start, result.total, async (move, position) => {
          await get('move', {move, position, stamp: result.stamp})
          ui.routePager.page = Math.ceil(position / size)
          return () => ui.redraw()
        })
      }
    } catch (e) {
      if (root.isConnected) {
        mountRegion(root, notice(e.message, 'warn'))
        report(e)
      }
    }
  })
  return (
    <section id="server-directory" className="batch-stack" aria-live="polite">
      正在读取线路目录…
    </section>
  )
}
