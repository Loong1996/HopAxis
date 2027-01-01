import {mountRegion, textPart} from './react-root.js'
import {icon, title, notice, tool, button, tabs, stamp, size, options, status, empty, check, $} from './ui.js'
import {ui, driverName, protocolName, activeJob, jobStatus, request} from './state.js'
import {isSubscription} from './service-index.js'
import {mapIndex, mapMatches, routeBranches, projection, setRegionRows} from './map-model.js'
import {coast} from './land.js'
import {open, close, notify} from './sheet.js'
import {attribution} from './region-labels.js'
import {t} from './i18n.js'
import './map-en.js'

const limit = 50
const state = () =>
  (ui.earth ??= {
    mode: 'plane',
    camera: {},
    zoom: 1,
    filter: '',
    page: 1,
    focus: '',
    sort: 'total',
    point: '',
    branchPage: 1,
  })
let instance
const can = perm => !ui.state.staff || ui.state.staff.permissions?.includes(perm)
const meters = () => can('usage.read')
const observe = () => can('observe.read')
const hostMode = () => !ui.state.staff
const values = (stats, kind) => (!stats ? '—' : (stats.missing ? '≥ ' : '') + size(stats[kind]))
const viewNames = {plane: '平面图', earth: '地球', list: '列表'}
function toolbar() {
  const q = state()
  return (
    <div className="hx-map-toolbar">
      <label className="search">
        {icon('search')}
        <input
          type="search"
          id="geo-query"
          placeholder="搜索线路、端口、节点或路径"
          maxLength="160"
          aria-label="搜索线路、端口、节点或路径"
          defaultValue={q.filter ?? ''}
          autoComplete="off"
        />
      </label>
      {meters() && (
        <select id="geo-sort" data-filter="geo-sort" aria-label="流量排行">
          {options(
            [
              ['total', '本月总量'],
              ['rx', '本月入向'],
              ['tx', '本月出向'],
              ['order', '目录顺序'],
            ],
            q.sort,
          )}
        </select>
      )}
      {hostMode() && button('geo-locate', '定位落地', 'target', 'small')}
      {hostMode() && ui.portal === true && button('geo-sharing', '客户地图', 'globe', 'small')}
      {tabs('map-mode', viewNames, q.mode, '地图视图')}
    </div>
  )
}
async function sharing() {
  const settings = await request('/map/sharing')
  open({
    title: '客户地图',
    apply: '保存分享设置',
    body: (
      <>
        {' '}
        <p data-i18n="">
          默认只按客户已有的入口和自填落地估算地区。额外分享适用于所有客户本人有权使用的线路。
        </p>
        {check('分享入口标注', 'entries', settings.entries)}
        {check('分享中转和出口地区', 'hops', settings.hops)}
        {check('分享固定落地地区', 'destinations', settings.destinations)}
        {notice('手动坐标取整到度。分享可能透露业务路径或大致机房位置，请核对后保存。', 'warn')}
      </>
    ),
    confirm: async form => {
      await request('/map/sharing', {
        version: settings.version,
        entries: form.has('entries'),
        hops: form.has('hops'),
        destinations: form.has('destinations'),
      })
      close()
      notify(t('客户地图设置已保存。'))
    },
  })
}
function locate() {
  const model = mapIndex(),
    q = state(),
    revision = ui.state.revision
  const rows = mapMatches(model, q.filter, meters() ? q.sort : 'order')
  const selected = model.service.get(q.focus)
  const paged = rows.length > 256
  const services = selected
    ? [selected.item.id]
    : (paged ? rows.slice((q.page - 1) * limit, q.page * limit) : rows).map(r => r.item.id)
  if (!services.length) {
    notify(t('没有匹配的线路。'), true)
    return
  }
  open({
    title: '定位落地',
    apply: '开始定位',
    body: (
      <div className="stack">
        <strong>
          {t(selected ? '当前线路' : paged ? '当前页' : '当前筛选')}
          {' · '}
          {services.length}
        </strong>
        <p data-i18n="">用本地地址库估算未标注的节点和落地。多地址可对应多个地区，结果不改变线路配置。</p>
        {check(
          '更新域名解析',
          'resolve',
          false,
          '勾选后，控制器向系统 DNS 查询所选线路的域名。每批最多 128 个域名，失败时沿用上次成功结果。',
        )}
        {attribution()}
      </div>
    ),
    confirm: async form => {
      const result = await request('/map/locations', {revision, services, resolve: form.has('resolve')})
      if (q !== ui.earth || !setRegionRows(result)) throw new Error(t('目录已变化，请刷新后重试。'))
      q.point = ''
      close()
      refresh()
    },
  })
}
function lookupStatus() {
  const data = state().lookup
  if (!hostMode() || !data || data.revision !== ui.state.revision) return ''
  const count = data.rows.filter(r => r.regions?.length).length
  const stale = data.rows.filter(r => r.stale).length
  return (
    <>
      {' '}
      <div className="between" id="geo-result" role="status">
        <small>
          {t('地区估算')} {count}
          {' / '}
          {data.rows.length}
          {stale > 0 && (
            <>
              {' '}
              {' · '}
              {t('解析失败沿用缓存')} {stale}
            </>
          )}
        </small>
        {button('geo-reset', '清除估算', 'close', 'small plain')}
      </div>
      {!count && notice('无可用地区。专用地址和保留地址需要手动标注，域名可勾选更新解析。')}
      {attribution()}
    </>
  )
}
function mapView() {
  return (
    <>
      {' '}
      {title(
        '线路地图',
        '选中线路查看路径与节点回执。手动标注的位置优先。',
        button('global-focus', '显示全部', 'globe'),
      )}
      <section className="surface block fleet-map">
        {toolbar()}
        <div id="geo-content">{body()}</div>
      </section>
    </>
  )
}
function plane(world) {
  const z = state().zoom
  const coords = new Map(
    world.points.map(p => [p.id, {x: 3 * (p.longitude + 180), y: 3 * (90 - p.latitude)}]),
  )
  const arcs = world.links.map((e, index) => {
    const a = coords.get(e.a),
      b = coords.get(e.b)
    const y = Math.max(0, Math.min(a.y, b.y) - Math.min(Math.abs(b.x - a.x) * 0.25 + 5, 90))
    return (
      <path
        key={index}
        className={(e.active ? 'hx-last-path' : '') ?? ''}
        d={
          'M' +
          textPart(a.x) +
          ' ' +
          textPart(a.y) +
          'Q' +
          textPart((a.x + b.x) / 2) +
          ' ' +
          textPart(y) +
          ' ' +
          textPart(b.x) +
          ' ' +
          textPart(b.y)
        }
      />
    )
  })
  return (
    <div className="world-scroll" tabIndex="0" aria-label="网络地理位置">
      <svg viewBox="0 0 1080 540" className={'world z' + textPart(z)}>
        <path className="land" d={coast} />
        <g className="arcs">{arcs}</g>
        {world.points.map((p, index) => {
          const v = coords.get(p.id)
          const kind = p.id.startsWith('nodes/') ? (p.colour === '#ffb45e' ? 'off' : 'on') : 'end'
          return (
            <g
              key={index}
              className={'map-pin ' + textPart(kind)}
              data-geo-pin={p.id ?? ''}
              role="button"
              aria-label={p.label ?? ''}
              translate="no"
            >
              <title>{p.label}</title>
              <circle cx={v.x} cy={v.y} r={6 / z} />
              <circle cx={v.x} cy={v.y} r={12 / z} opacity=".18" />
            </g>
          )
        })}
      </svg>
    </div>
  )
}
function panel(world) {
  const q = state(),
    flat = q.mode === 'plane'
  if (q.mode === 'list') return ''
  return (
    <>
      {' '}
      <div className={'hx-map-media ' + textPart(flat ? '' : 'hx-map-sky')}>
        <div className="between">
          <strong>
            {world.points.length}
            {' 个已标注位置'}
          </strong>
          <div className="inline">
            {flat ? (
              [1, 2, 4, 8].map(n =>
                button('map-zoom', n + '×', null, 'small ' + (n === q.zoom ? 'primary' : ''), n),
              )
            ) : (
              <>
                {' '}
                {button('geo-zoom', '−', null, 'small', 'out')}
                {tool('geo-home', '重置视角', 'refresh')}
                {button('geo-zoom', '+', null, 'small', 'in')}
              </>
            )}
          </div>
        </div>
        {flat ? (
          plane(world)
        ) : (
          <canvas
            id="geo-earth"
            className="hx-earth"
            tabIndex="0"
            aria-label="拖动地球或使用方向键查看线路"
            role="img"
          ></canvas>
        )}
        <div className="between hx-map-caption">
          <small data-i18n="">{flat ? '按标注位置绘制' : '拖动旋转，选择节点查看详情'}</small>
          <small translate="no">Natural Earth</small>
        </div>
      </div>
      {world.cropped && notice('路径过多，仅绘制前 1000 段。搜索或选择具体线路查看详情。')}
      {!world.points.length &&
        notice('编辑节点、商家映射或落地资源，在「地图位置」标注经纬度。未标注的线路段不会绘制。')}
    </>
  )
}
function support(row) {
  if (!observe()) return status(row.item.disabled ? '已停用' : '已配置', 'muted')
  return status(row.text, row.tone)
}
function locationControls(asset) {
  if (!asset) return ''
  const {item, kind, geo, host} = asset
  return (
    <div className="hx-map-place">
      <div>
        <strong translate="no">{asset.label}</strong>
        <small>{geo ? geo.latitude.toFixed(3) + '°, ' + geo.longitude.toFixed(3) + '°' : '未标注位置'}</small>
        {host && observe() && (
          <small>
            {host.online ? '在线' : '离线'}
            {' · v'}
            {host.revision ?? '—'} {stamp(host.last_seen)}
          </small>
        )}
      </div>
      <div className="inline">
        {asset.estimate && (
          <small>
            {[
              t('地区估算'),
              asset.estimate.stale && t('解析失败沿用缓存'),
              asset.estimate.cached && stamp(asset.estimate.cached),
            ]
              .filter(Boolean)
              .join(' · ')}
          </small>
        )}
        {kind === 'services' && button('global-focus', '查看线路', 'route', 'small', item.id)}
        {kind !== 'services' &&
          (kind !== 'nodes' || observe()) &&
          button('inspect-' + kind, '查看详情', 'info', 'small plain', item.id)}
        {hostMode() &&
          kind !== 'services' &&
          button('edit-' + kind, geo ? '修正位置' : '标注位置', 'edit', 'small', item.id)}
        {tool('geo-clear', '关闭', 'close')}
      </div>
    </div>
  )
}
function branchItem(model, row, b) {
  const {r, leg, branch, chain, recent, shared, via} = b
  const totals = model.usage.get(row.item.id)?.get(r.entry)
  return (
    <div className={'hx-geo-branch ' + textPart(recent ? 'hx-geo-live' : '')}>
      <div className="between">
        <small>
          <span data-i18n="">{leg ? '备用中转' : '主路径'}</span> {leg || ''}
          {b.exit ? ' · ' + (branch + 1) : ''}
        </small>
        {recent &&
          observe() &&
          status(row.template?.policy?.strategy === 'reverse' ? '已回连' : '最近选中', 'ok')}
        {shared > 1 && status(shared + ' 条路径共享', 'muted')}
      </div>
      <div className="hx-geo-flow">
        {chain.map((p, i) => (
          <React.Fragment key={i}>
            {' '}
            {i ? icon('next') : ''}
            {p ? (
              <button data-do="geo-mark" data-id={p.id ?? ''} type="button" className="hx-geo-stop">
                <span translate="no">{p.label}</span>
                {!p.geo && icon('edit')}
              </button>
            ) : (
              <small>暂无坐标</small>
            )}
          </React.Fragment>
        ))}
        {!row.item.destination_id && chain.at(-1)?.kind !== 'services' && (
          <>
            {' '}
            {icon('next')}
            <span translate="no">{row.item.target}</span>
          </>
        )}
        {chain
          .flatMap(p => p?.alternates || [])
          .map(p => button('geo-mark', <span translate="no">{p.label}</span>, 'target', 'small plain', p.id))}
      </div>
      <div className="hx-geo-hop" translate="no">
        {[r.endpoint, ...via].filter(Boolean).join(' → ')}
      </div>
      {meters() && totals && (
        <small>
          <span data-i18n="">此入口合计</span>
          {'　↓ '}
          {values(totals, 'rx')}
          {'　↑ '}
          {values(totals, 'tx')}
        </small>
      )}
      {recent && observe() && b.report.retried && status('失败后重选', 'warn')}
    </div>
  )
}
function details(model, row, branches, point) {
  if (!row)
    return (
      <div className="hx-map-details">
        {locationControls(point)}
        {notice('在列表中选择线路，查看实际入口、出口和本月流量。')}
      </div>
    )
  const s = row.item,
    t = row.template
  const related = new Set(branches.flatMap(b => b.chain.map(p => p?.item.id)))
  const job = can('jobs.read') && activeJob()
  const writable = hostMode() && !isSubscription(s) && !s.self
  const q = state(),
    pages = Math.ceil(branches.length / 12)
  q.branchPage = Math.max(1, Math.min(q.branchPage, pages))
  const from = (q.branchPage - 1) * 12
  const missing = [...new Set(branches.flatMap(b => b.chain.filter(x => x && !x.geo)))]
  return (
    <section className="hx-map-details" aria-label="已选线路">
      <div className="between">
        <h2 translate="no" id="geo-title" tabIndex="-1">
          {s.name || s.id}
        </h2>
        {support(row)}
      </div>
      <div className="inline">
        <small translate="no">{t?.name || ''}</small>
        <small>
          {driverName(t?.driver)}
          {' · '}
          {protocolName(t?.protocol)}
        </small>
      </div>
      <div className="inline">
        {writable && button('edit-services', '编辑线路', 'edit', 'small primary', s.id)}
        {button('show-line', '线路详情', 'next', 'small', s.id)}
      </div>
      {!writable && (
        <small data-i18n="">
          {ui.state.staff ? '当前角色只能查看线路。' : '托管线路须在所属业务中修改。'}
        </small>
      )}
      {meters() && (
        <>
          {' '}
          <div className="hx-map-totals">
            <div>
              <small data-i18n="">本月入向</small>
              <strong>{values(row.stats, 'rx')}</strong>
            </div>
            <div>
              <small data-i18n="">本月出向</small>
              <strong>{values(row.stats, 'tx')}</strong>
            </div>
          </div>
          {!row.stats && <small data-i18n="">尚无本月入口记录。</small>}
          {row.stats?.missing && notice('含计量缺口，显示已确认的用量。', 'warn')}
        </>
      )}
      {job && job.nodes?.some(n => related.has(n)) && (
        <div className="between">
          {jobStatus(job)}
          <small>
            {job.completed || 0}
            {' / '}
            {job.nodes.length}
          </small>
          {button('job-details', '查看进度', 'history', 'small', job.id)}
        </div>
      )}
      {locationControls(point)}
      <div className="between">
        <h3>路径分支</h3>
        <strong>{branches.length}</strong>
      </div>
      {missing.length > 0 && (
        <div className="hx-geo-missing">
          <small data-i18n="">未标注位置</small>
          {missing
            .slice(0, 8)
            .map(p =>
              button('geo-mark', <span translate="no">{p.label}</span>, 'target', 'small plain', p.id),
            )}
        </div>
      )}
      {branches.length ? (
        <div className="hx-geo-paths">
          {branches.slice(from, from + 12).map(b => branchItem(model, row, b))}
        </div>
      ) : (
        notice(s.disabled ? '已停用，当前没有业务监听。' : '当前没有已确认的路径。')
      )}
      {pages > 1 && paging('geo-branches', q.branchPage, pages)}
      {s.targets?.addresses?.length && (
        <details>
          <summary>目标组</summary>
          {s.targets.addresses.map((a, index) => (
            <div key={index} translate="no">
              {a}
            </div>
          ))}
        </details>
      )}
      {observe() && branches.some(b => b.recent) && (
        <small data-i18n="">最近选中仅表示节点上次成功选路。流量按入口汇总，各分支不可相加。</small>
      )}
    </section>
  )
}
function paging(action, page, pages) {
  return (
    <div className="hx-geo-pager">
      <button
        type="button"
        className="btn small"
        data-do={action ?? ''}
        data-id="-1"
        disabled={!!(page <= 1)}
      >
        上一页
      </button>
      <small>
        {page}
        {' / '}
        {pages}
      </small>
      <button
        className="btn small"
        type="button"
        data-do={action ?? ''}
        data-id="1"
        disabled={!!(page >= pages)}
      >
        下一页
      </button>
    </div>
  )
}
function ranked(rows, q) {
  const pages = Math.max(1, Math.ceil(rows.length / limit))
  q.page = Math.max(1, Math.min(pages, q.page))
  const from = (q.page - 1) * limit
  return (
    <div className="hx-geo-list">
      <div className="between">
        <h2 data-i18n="">{meters() ? '本月入口用量' : '线路目录'}</h2>
        <small role="status">
          {rows.length}
          {' 条线路'}
        </small>
        {pages > 1 && paging('geo-page', q.page, pages)}
      </div>
      {!rows.length ? (
        empty('routes', '未找到线路', '请更换搜索条件或检查线路配置。')
      ) : (
        <div className="hx-geo-items">
          {rows.slice(from, from + limit).map((r, i) => (
            <button
              key={i}
              className="hx-geo-row"
              type="button"
              data-do="global-focus"
              data-id={r.item.id ?? ''}
              aria-pressed={String(q.focus === r.item.id) ?? ''}
            >
              <span className="hx-geo-no">{from + i + 1}</span>
              <span>
                <strong translate="no">{r.item.name || r.item.id}</strong>
                <small translate="no">
                  {r.paths[0]?.endpoint || r.port || '—'}
                  {'　'}
                  {r.template?.name}
                </small>
              </span>
              {support(r)}
              {meters() && <strong>{values(r.stats, q.sort === 'order' ? 'total' : q.sort)}</strong>}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
let view
function body() {
  const model = mapIndex(),
    q = state()
  const rows = mapMatches(model, q.filter, meters() ? q.sort : 'order')
  const selected = model.service.get(q.focus)
  if (!selected) q.focus = ''
  const branches = routeBranches(model, selected)
  view = q.mode === 'list' ? null : projection(model, rows, selected, branches, observe())
  const controls = view?.points || []
  return (
    <>
      {' '}
      {lookupStatus()}
      <div
        className={
          'hx-geo-layout ' +
          textPart(!selected && !q.point ? 'hx-geo-default' : '') +
          ' ' +
          textPart(q.mode === 'list' ? 'hx-geo-lists' : '')
        }
      >
        {view && (
          <div className="hx-geo-stage">
            {panel(view)}
            {controls.length > 0 && (
              <div className="hx-geo-assets">
                {controls.slice(0, 18).map(p => {
                  const asset = model.assets.get(p.id),
                    inspect = !asset.estimate && (asset.kind !== 'nodes' || observe())
                  return button(
                    inspect ? 'inspect-' + asset.kind : 'geo-mark',
                    <span translate="no">{p.label}</span>,
                    asset.kind === 'nodes' ? 'node' : 'target',
                    'small',
                    inspect ? asset.item.id : p.id,
                  )
                })}
                {controls.length > 18 && <small data-i18n="">仅列出前 18 个位置，可点击图上标记定位。</small>}
              </div>
            )}
          </div>
        )}
        {details(model, selected, branches, model.assets.get(q.point))}
        {ranked(rows, q)}
      </div>
    </>
  )
}
function refresh() {
  const host = $('#geo-content')
  if (!host) return
  mountRegion(host, body())
  mount()
}
function choose(id) {
  const q = state()
  q.point = id
  const place = mapIndex().assets.get(id)
  if (place?.geo) Object.assign(q.camera, place.geo)
  refresh()
  $('.hx-map-place')?.scrollIntoView({block: 'nearest'})
}
function mount() {
  const host = $('#geo-content')
  if (!host) return
  const q = state()
  const input = $('#geo-query')
  input.oninput = () => {
    q.filter = input.value
    q.page = 1
    if (q.filter.trim()) {
      q.focus = ''
      q.point = ''
    }
    refresh()
  }
  const sort = $('#geo-sort')
  if (sort)
    sort.onchange = () => {
      q.sort = sort.value
      q.page = 1
      refresh()
    }
  instance?.destroy()
  instance = null
  if (q.mode === 'list') return
  if (q.mode === 'earth') {
    const canvas = $('#geo-earth')
    import('./globe-core.js')
      .then(({globe}) => {
        if (!canvas.isConnected || canvas !== $('#geo-earth')) return
        instance = globe(canvas, {...view, camera: q.camera, select: p => choose(p.id)})
        if (!instance) throw Error()
      })
      .catch(() => {
        if (!canvas.isConnected) return
        q.mode = 'plane'
        ui.redraw()
      })
    return
  }
  const map = $('.fleet-map .world')
  map.onclick = e => {
    const pin = e.target.closest('[data-geo-pin]')
    if (pin) choose(pin.dataset.geoPin)
  }
  if (q.zoom > 1) {
    const pin =
      [...map.querySelectorAll('.map-pin')].find(el => el.dataset.geoPin === q.point) || $('.map-pin', map)
    const circle = pin && $('circle', pin)
    const x = circle ? +circle.getAttribute('cx') / 1080 : 0.5,
      y = circle ? +circle.getAttribute('cy') / 540 : 0.5
    map.parentElement.scrollTo(
      x * map.clientWidth - map.parentElement.clientWidth / 2,
      y * map.clientHeight - map.parentElement.clientHeight / 2,
    )
  }
}
const actions = {
  'global-focus': id => {
    const q = state()
    q.focus = id || ''
    q.branchPage = 1
    q.point = ''
    if (!id) {
      q.page = 1
      q.filter = ''
      q.camera = {}
      q.zoom = 1
      ui.redraw()
      return
    }
    const model = mapIndex()
    const first = routeBranches(model, model.service.get(id))
      .flatMap(b => b.chain)
      .find(p => p?.geo)
    if (first) q.camera = {...first.geo}
    refresh()
    $('#geo-title')?.focus({preventScroll: true})
    $('.hx-map-details')?.scrollIntoView({block: 'nearest'})
  },
  'geo-sharing': sharing,
  'geo-locate': locate,
  'geo-reset': () => {
    setRegionRows(null)
    state().point = ''
    refresh()
  },
  'geo-page': delta => {
    state().page += Number(delta)
    refresh()
  },
  'geo-branches': delta => {
    state().branchPage += Number(delta)
    refresh()
  },
  'geo-mark': choose,
  'geo-clear': () => choose(''),
  'geo-zoom': dir => instance?.zoom(dir === 'in' ? 0.2 : -0.2),
  'geo-home': () => {
    state().camera = {}
    state().point = ''
    refresh()
  },
  'map-mode': mode => {
    if (Object.hasOwn(viewNames, mode)) {
      state().mode = mode
      ui.redraw()
    }
  },
  'map-zoom': z => {
    state().zoom = +z
    refresh()
  },
}
export const world = {
  id: 'map',
  label: '线路地图',
  icon: 'globe',
  group: '转发管理',
  view: mapView,
  mount,
  actions,
}
