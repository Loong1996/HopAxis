import {mountRegion, textPart} from './react-root.js'
import {t} from './i18n.js'
import {qinglan, brush, summary, overview} from './qinglan.js'
import {allowSwitch, stationAccess, showMapAccess} from './inbound-access.js'
import {accessName} from './access-fields.js'
import {themeParts} from './theme-runtime.js'
import {serverDirectory} from './batch-directory.js'
import {routeTable} from './route-columns.js'
import {bindPages, pageControls, positionPage, servicePage} from './route-pages.js'
import {indexServices, matchServices, groupRows, isSubscription, managedBy} from './service-index.js'
import {canOpen} from './navigation.js'
import {limitStatus} from './limits.js'
import {$, $$, title, symbol, icon, button, tabs, status, tool, details, size, notice} from './ui.js'
import {
  ui,
  catalog,
  node,
  driverName,
  protocolName,
  find,
  activeJob,
  entryReasons,
  limitText,
  serviceUsage,
  name,
  exitReport,
  strategyNames,
  pathNodes,
} from './state.js'

// Draw curves between measured DOM nodes, so links follow font changes,
// viewports, translated hostnames and arbitrarily many fixed IX hops.
const observer = new ResizeObserver(entries => {
  for (const entry of entries) drawLinks(entry.target)
})
export function watchMaps() {
  positionPage()
  observer.disconnect()
  for (const el of $$('.topology')) {
    observer.observe(el)
    drawLinks(el)
    showMapAccess(el)
  }
}
function drawLinks(map) {
  const box = map.getBoundingClientRect()
  if (!box.width) return
  const positions = $$('.station', map).map(el => el.getBoundingClientRect())
  const links = JSON.parse(map.dataset.links)
  const trace = $('svg.traces', map)
  const shape = links.flatMap(([from, to]) => {
    const a = positions[from],
      b = positions[to]
    const x1 = a.right - box.left - 1,
      y1 = a.top - box.top + a.height / 2
    const x2 = b.left - box.left - 1,
      y2 = b.top - box.top + b.height / 2
    const gap = (x2 - x1) * 0.52
    return [`M${x1} ${y1} C${x1 + gap} ${y1} ${x2 - gap} ${y2} ${x2} ${y2}`, `M${x2 - 5} ${y2 - 3}l5 3-5 3`]
  })
  shape.forEach((d, i) => {
    let path = trace.children[i]
    if (!path) path = trace.appendChild(document.createElementNS(trace.namespaceURI, 'path'))
    if (path.getAttribute('d') !== d) path.setAttribute('d', d)
  })
  while (trace.childElementCount > shape.length) trace.lastElementChild.remove()
}
function station({address, role, label, kind, id, refs, reverse, standby}) {
  if (role === 'pass') return <span className="station pass">直达</span>
  const colon = address.lastIndexOf(':')
  const subtitle = reverse ? (
    <small data-i18n="">主动回连</small>
  ) : (
    <small>
      <span>{address.slice(0, colon)}</span>
      {address.slice(colon)}
    </small>
  )
  const glyph = role === 'entry' ? 'node' : role === 'target' ? 'target' : 'mapping'
  const action = kind ? 'inspect-' + kind : 'show-address'
  return (
    <button
      type="button"
      className={'station ' + textPart(role)}
      data-do={action ?? ''}
      data-id={(kind ? id : address) ?? ''}
      title={textPart(label) + '  ' + textPart(reverse ? '出口主动回连' : address)}
    >
      {qinglan() ? <span className="symbol">{brush(role)}</span> : symbol(glyph)}
      <span className="station-text">
        <strong>{label}</strong>
        {subtitle}
      </span>
      {role === 'transit' && (standby || refs > 1) && (
        <span className="shared">{t(standby ? '备用中转' : '共享')}</span>
      )}
    </button>
  )
}

function topology(routes, service, template) {
  const reverse = template.policy?.strategy === 'reverse'
  const variants = routes.flatMap(r => [
    r,
    ...(r.relay_paths || []).map(p => ({...r, ...p, relay_paths: [], standby: true})),
  ])
  const depth = Math.max(
    ...variants.map(r =>
      Math.max(r.exits?.length ? 1 : 0, r.via?.length || 0, ...(r.exits || []).map(b => b.via?.length || 0)),
    ),
  )
  const byID = new Map((ui.state.plan.listeners || []).map(l => [l.id, l]))
  const lanes = Array.from({length: depth + 2}, () => new Map())
  const rows = []
  const paths = new Map(template.paths.map(p => [p.entry, p]))
  // For a policy the planner keeps only the first branch in via. Side-by-side
  // alternatives must share a lane even when their addresses differ by entry.
  function addPath(r, branch) {
    const path = paths.get(r.entry) || template.group_path
    const ids = branch?.listener_ids?.length ? branch.listener_ids : r.listener_ids || []
    const row = []
    const put = (level, key, info) => {
      if (!lanes[level].has(key))
        lanes[level].set(key, {...info, refs: 0, listeners: new Set(), standby: !!r.standby})
      const item = lanes[level].get(key)
      item.refs++
      if (!r.standby) item.standby = false
      if (info.kind === 'nodes') {
        const listener = branch && level === depth && level !== 0 ? branch.listener_id : ids[level]
        if (listener) item.listeners.add(listener)
        if (reverse && level === 0 && byID.get(listener)?.tunnel?.relay_id)
          item.listeners.add(byID.get(listener).tunnel.relay_id)
      }
      row.push(item)
    }
    put(0, r.entry, {
      address: r.endpoint,
      label: name('nodes', r.entry),
      role: 'entry',
      kind: 'nodes',
      id: r.entry,
    })
    if (branch) {
      const prefix = reverse ? [] : (branch.via || r.via || []).slice(0, -1)
      prefix.forEach((address, i) => {
        const id = byID.get(ids[i + 1])?.node_id || path?.hops?.[i]
        put(i + 1, JSON.stringify([id, address]), {
          role: 'transit',
          kind: 'nodes',
          id,
          label: name('nodes', id),
          address,
        })
      })
      for (let i = row.length; i < depth; i++) put(i, 'direct', {role: 'pass'})
      const id = branch.mapping || branch.node_id,
        kind = branch.mapping ? 'mappings' : 'nodes'
      put(depth, JSON.stringify([kind, id, branch.endpoint]), {
        role: 'transit',
        kind,
        id,
        label: name(kind, id),
        address: branch.endpoint,
        reverse,
      })
    } else {
      for (const [i, address] of (r.via || []).entries()) {
        const managed = byID.get(ids[i + 1])?.node_id || path?.hops?.[i]
        const id = managed || path?.mapping
        const kind = managed ? 'nodes' : 'mappings'
        put(i + 1, JSON.stringify([kind, id, address]), {
          address,
          label: id ? name(kind, id) : '中转',
          role: 'transit',
          kind,
          id,
        })
      }
    }
    for (let i = row.length; i <= depth; i++) {
      put(i, 'direct', {role: 'pass'})
    }
    const destinations = service.targets?.addresses || [service.target]
    const targets = lanes[depth + 1]
    destinations.forEach((address, i) => {
      const label = service.targets
        ? service.targets.strategy === 'failover'
          ? i
            ? '备用 ' + i
            : '主落地'
          : '落地 ' + (i + 1)
        : service.name
      if (!targets.has(address)) targets.set(address, {address, label, role: 'target'})
      rows.push([...row, targets.get(address)])
    })
  }
  for (const route of variants) {
    if (route.exits?.length) route.exits.forEach(branch => addPath(route, branch))
    else addPath(route)
  }
  const tier = reverse ? '反向出口' : template.policy ? '候选出口' : '固定中转'
  const labels = lanes.map((lane, i) =>
    !i
      ? '入口'
      : i === depth + 1
        ? '落地'
        : depth === 1 || (template.policy && i === depth)
          ? tier
          : '中转 ' + i,
  )
  const stations = lanes.flatMap(lane => [...lane.values()])
  stations.forEach((item, index) => {
    item.index = index
  })
  const seen = new Set(),
    links = []
  for (const row of rows) {
    row.slice(1).forEach((item, i) => {
      const pair = [row[i].index, item.index],
        key = pair.join('-')
      if (seen.has(key)) return
      seen.add(key)
      links.push(pair)
    })
  }
  return (
    <>
      {' '}
      {allowSwitch()}
      <div
        className="map-scroll"
        tabIndex="0"
        aria-label={(template.policy ? '业务路径拓扑' : '固定路径拓扑') ?? ''}
      >
        <div
          className="topology"
          data-service={service.id ?? ''}
          data-access={String(!!ui.mapAccess && !ui.state.staff) ?? ''}
          data-links={JSON.stringify(links) ?? ''}
        >
          <svg aria-hidden="true" className="traces"></svg>
          {lanes.map((items, i) => (
            <div key={i} className="lane">
              <span>{labels[i]}</span>
              <div className="stations">
                {[...items.values()].map(item => stationAccess(item, station(item)))}
              </div>
            </div>
          ))}
        </div>
      </div>
    </>
  )
}

export function pathChain(items) {
  return (
    <div className="chain">
      {items.map((item, i) => (
        <React.Fragment key={i}>
          {' '}
          {i > 0 && icon('forward')}
          <span>{item}</span>
        </React.Fragment>
      ))}
    </div>
  )
}
function branchChains(r, nodeName, pool) {
  const targets = pool?.addresses?.length ? pool.addresses : [r.target]
  if (!r.exits?.length) return targets.map(a => pathChain([r.endpoint, ...(r.via || []), a]))
  // A single routed FXP branch carries its own listener sequence. A reverse
  // exit instead reports the carrier on the incoming node.
  if (r.exits.length === 1 && !r.exits[0].listener_ids?.length) {
    const exit = r.exits[0]
    const label = nodeName(exit.node_id)
    return (
      <>
        {' '}
        {pathChain([r.endpoint, label, r.target])}
        <div className="chain">
          <span data-i18n="">出口主动回连</span>
          <span>{label}</span>
          {icon('forward')}
          <span data-i18n="">入口承载</span>
          <span>{exit.endpoint}</span>
        </div>
      </>
    )
  }
  return r.exits.map(b =>
    targets.map(dst =>
      pathChain([
        r.endpoint,
        ...(b.via || r.via || []).slice(0, -1),
        nodeName(b.node_id) + ' · ' + b.endpoint,
        dst,
      ]),
    ),
  )
}
export function routeList(
  routes,
  getName,
  nodeName = id => name('nodes', id),
  pool = r => find('services', r.service_id)?.targets,
  template,
) {
  return (
    <div className="routes-list">
      {routes.map((r, index) => {
        const held = entryReasons(template, r)
        return (
          <div key={index} className="route-line">
            <div>
              <strong>{getName(r)}</strong>
              {held.map(reason => status(reason, 'warn'))}
              {branchChains(r, nodeName, pool(r))}
            </div>
            {!held.length && tool('copy-address', '复制入口地址', 'copy', r.endpoint)}
          </div>
        )
      })}
    </div>
  )
}

function targetHealth(service, routes) {
  const pool = service.targets
  if (!pool?.probe_seconds) return []
  return routes.map(r => {
    const entry = node(r.entry)
    const v = exitReport(service, entry, r)
    const label = name('nodes', r.entry)
    if (!entry.online) return [label, '入口离线']
    if (entry.diverged || entry.error || !v?.checked_targets) return [label, '等待上报']
    const preferred = pool.addresses[v.preferred_target - 1]
    const down = pool.addresses.filter((_, i) => v.failed_targets & (1 << i))
    return [
      label,
      <>
        {' '}
        <span data-i18n="">当前首选</span> <strong translate="no">{preferred || '—'}</strong>
        {down.length > 0 && (
          <small>
            <span data-i18n="">暂停选择</span> <span translate="no">{down.join('、')}</span>
          </small>
        )}
        <small>
          <span data-i18n="">上次探测</span> {new Date(v.checked_targets * 1000).toLocaleString()}
        </small>
      </>,
    ]
  })
}
function managementAction(service, compact = false) {
  const section = managedBy(service)
  if (!canOpen(section)) return ''
  const text = {
    'forward-groups': '转发链与主备组',
    commerce: '订阅管理',
    selfservice: '自助转发',
    metered: '按流量计费',
  }[section]
  const action = section === 'commerce' ? 'biz-subscriptions' : 'page'
  return compact ? tool(action, text, 'key', section) : button(action, text, 'key', 'small', section)
}
function serviceDetails({item: service, template, paths: routes, stats, text, tone}) {
  const id = service.id
  const meter = template?.meter
  const warning = service.warn_bytes && stats?.total >= service.warn_bytes
  const alerts = [...new Set([...pathNodes(template), ...(template?.policy?.exits || [])])].filter(
    id => !id.startsWith('@') && (!node(id).enrolled || !node(id).online || node(id).error),
  )
  return (
    <section className="service" data-row-key={id ?? ''}>
      <div className="service-head">
        <div className="service-heading">
          <h2 tabIndex="-1">{service.name || service.target}</h2>
          {status(text, tone)}
        </div>
        <div className="service-actions">
          {!ui.state.staff && routes.length > 0 && button('route-health', '线路诊断', 'flow', 'small', id)}
          {isSubscription(service) ? (
            managementAction(service)
          ) : (
            <>
              {' '}
              {button('edit-services', '编辑', 'edit', 'small', id)}
              {tool('duplicate', '复制为新线路', 'copy', id)}
              {tool(
                'toggle',
                service.disabled ? '启用线路' : '停用线路',
                service.disabled ? 'play' : 'pause',
                id,
              )}
              {tool('delete-services', '删除线路', 'trash', id, 'red')}
            </>
          )}
        </div>
      </div>
      <div className="subhead">
        {button('inspect-templates', template?.name || '模板', 'stack', 'plain small', service.template_id)}
        <span>{driverName(template?.driver)}</span>
        <span>{protocolName(template?.protocol)}</span>
      </div>
      {managedBy(service) === 'commerce' &&
        notice('此线路由套餐订阅管理。请在「订阅与订单」中查看账户或停用订阅。')}
      {!service.disabled &&
        alerts.length > 0 &&
        notice(
          '请检查节点 ' + alerts.map(id => name('nodes', id)).join('、') + ' 的管理连接和执行状态。',
          'warn',
        )}
      {themeParts('route_sections', {
        topology: (
          <>
            {' '}
            {routes.length && template
              ? topology(routes, service, template)
              : notice(service.disabled ? '此线路已停用。重新启用时会重新检查端口。' : '尚未分配路径。')}
            {template?.policy &&
              details([
                [
                  '出口策略',
                  <span data-i18n="">
                    {template.policy.publish_private ? '内网发布' : strategyNames[template.policy.strategy]}
                  </span>,
                ],
                ...routes
                  .filter(r => r.exits?.length)
                  .map(r => {
                    const state = exitReport(service, node(r.entry), r)
                    const stage = node(r.exits[0]?.node_id)?.exits?.find(
                      s => s.listener_id === r.exits[0]?.listener_id,
                    )?.state
                    const back = {
                      unreachable: '回连入口不可达',
                      authenticating: '正在核对回连身份',
                      reconnecting: '重新连接中',
                      connecting: '正在连接入口',
                    }
                    const last = !node(r.entry).online
                      ? '入口离线'
                      : !state
                        ? '等待上报'
                        : template.policy.strategy === 'reverse'
                          ? state.connected
                            ? '回连已就绪'
                            : back[stage] || '等待回连'
                          : state.branch >= 0 && r.exits[state.branch]
                            ? '上次连接 ' +
                              name('nodes', r.exits[state.branch].node_id) +
                              ' · ' +
                              state.latency_ms +
                              ' ms'
                            : '暂无连接样本'
                    return [
                      name('nodes', r.entry) + ' 出口',
                      <>
                        {' '}
                        <span data-i18n="">{last}</span>
                        {template.driver === 'native' &&
                          r.exits.map(br => {
                            const down =
                              node(br.node_id)?.online &&
                              node(br.node_id)?.exits?.some(
                                v => v.listener_id === br.listener_id && v.state === 'native_tcp_down',
                              )
                            const quota = ui.state.entry_visibility?.exits?.includes(br.node_id)
                            return (
                              (down ||
                                quota ||
                                (br.expires_at > 0 && br.expires_at * 1000 <= Date.now())) && (
                                <small key={br.listener_id} className="warn">
                                  <span translate="no">{name('nodes', br.node_id)}</span> ·{' '}
                                  <span data-i18n>
                                    {br.expires_at > 0 && br.expires_at * 1000 <= Date.now()
                                      ? '已到期'
                                      : quota
                                        ? '退出调度'
                                        : '出口到落地的 TCP 检查失败'}
                                  </span>
                                </small>
                              )
                            )
                          })}
                        {state?.retried && template.policy.strategy !== 'reverse' ? (
                          <>
                            {' '}
                            <small data-i18n="">首选失败后重选</small>
                          </>
                        ) : (
                          ''
                        )}
                      </>,
                    ]
                  }),
              ])}
            {service.targets &&
              details([
                [
                  '落地策略',
                  {failover: '主备', round_robin: '轮询', random: '随机', ip_hash: '来源 IP 哈希'}[
                    service.targets.strategy
                  ],
                ],
                ['落地目标组', service.targets.addresses.join('、')],
                ...targetHealth(service, routes),
              ])}
            {limitStatus('services', service)}
          </>
        ),
        summary: (
          <>
            {' '}
            <div className="service-summary">
              {themeParts('route_fields', {
                port: (
                  <div data-theme-field="port">
                    <small>入口监听端口</small>
                    <strong>{routes[0]?.port || service.port || '自动分配'}</strong>
                  </div>
                ),
                entries: (
                  <div data-theme-field="entries">
                    <small>入口数量</small>
                    <strong>{template?.paths?.length || 0}</strong>
                  </div>
                ),
                rate: (
                  <div data-theme-field="rate">
                    <small>上传 / 下载限速</small>
                    <strong className="rate-limit">
                      {service.up_mbps || service.down_mbps ? (
                        <>
                          {' '}
                          {service.up_mbps || '不限'}
                          {' / '}
                          {service.down_mbps || '不限'} <em>Mbit/s</em>
                        </>
                      ) : (
                        '不限速'
                      )}
                    </strong>
                  </div>
                ),
                usage: (
                  <div data-theme-field="usage">
                    <small>本月入口用量</small>
                    {!canOpen('traffic') ? (
                      <strong>—</strong>
                    ) : meter ? (
                      <button
                        type="button"
                        className="usage-link"
                        data-do="service-usage"
                        data-id={id ?? ''}
                        title="查看此线路流量"
                      >
                        <strong>
                          {stats ? serviceUsage(service, stats) : service.disabled ? '暂无用量' : '待上报'}
                        </strong>
                        {icon('next')}
                      </button>
                    ) : (
                      <strong>未采集</strong>
                    )}
                  </div>
                ),
                target: (
                  <div data-theme-field="target">
                    <small>落地地址</small>
                    <strong translate="no">{service.target}</strong>
                  </div>
                ),
                protocol: (
                  <div data-theme-field="protocol">
                    <small>协议</small>
                    <strong>{protocolName(template?.protocol)}</strong>
                  </div>
                ),
              })}
            </div>
            {warning ? notice('本月入口用量已达到 ' + size(service.warn_bytes) + ' 的预警值。', 'warn') : ''}
          </>
        ),
        addresses: routes.length > 0 && (
          <>
            {' '}
            <h3>连接地址</h3>
            {routeList(
              routes,
              r => name('nodes', r.entry),
              undefined,
              () => service.targets,
              template,
            )}
          </>
        ),
        details: (
          <details className="fold">
            <summary>访问权限与更多参数</summary>
            {details([
              ['线路 ID', id],
              ['分组', service.groups?.join('、') || '未分组'],
              ['归属', service.owner || '未指定'],
              ['落地地址', service.target],
              ['允许来源', accessName(template)],
              ['各入口限速', limitText(service)],
              ['月用量预警', service.warn_bytes ? size(service.warn_bytes) : '关闭'],
            ])}
          </details>
        ),
      })}
    </section>
  )
}

function welcome(hasNodes) {
  return (
    <section className="surface welcome">
      <div className="welcome-map" aria-hidden="true">
        <svg viewBox="0 0 440 170" preserveAspectRatio="none">
          <path d="M42 31C146 31 129 85 220 85H398M42 139C146 139 129 85 220 85" />
          <path d="m164 69 7 8-10 2m3 22 7-8-10-2m146-13 9 7-9 7" />
        </svg>
        {qinglan() ? (
          ['entry', 'entry', 'transit', 'target'].map((key, i) => (
            <span key={key} className={'symbol ' + textPart(i === 2 ? 'center' : '')}>
              {brush(key)}
            </span>
          ))
        ) : (
          <>
            {' '}
            {symbol('node')}
            {symbol('node')}
            {symbol('routes', 'center')}
            {symbol('target', 'violet')}
          </>
        )}
      </div>
      <h2>{hasNodes ? '开通第一条线路' : '接入第一个节点'}</h2>
      <p>
        {hasNodes
          ? '选择入口与固定中转，填入落地地址。应用前可核对端口分配。'
          : '在转发机上安装 Node，即可从这里管理线路。管理机要参与转发时，也在本机接入一个 Node。'}
      </p>
      {hasNodes
        ? button('new-services', '新建线路', 'add', 'primary')
        : button('new-nodes', '接入节点', 'add', 'primary')}
      {hasNodes && button('new-templates', '先建立线路模板', 'stack', 'plain')}
    </section>
  )
}
const filters = {all: '全部', enabled: '已启用', attention: '需关注', disabled: '已停用'}
// Never guess between multiple entries or offer a restricted / pending
// endpoint. The full topology keeps per-path selection and explanations.
function singleEndpoint({category, paths, template}) {
  if (category !== 'enabled' || paths?.length !== 1 || template?.paths?.length !== 1) return ''
  return paths[0].entry === template.paths[0].entry ? paths[0].endpoint : ''
}
function portCell(row) {
  const endpoint = singleEndpoint(row)
  const port = endpoint ? (
    <button
      type="button"
      className="copy-port"
      data-do="copy-address"
      data-id={endpoint ?? ''}
      aria-label={textPart(t('复制入口地址')) + ' ' + textPart(endpoint)}
      title="复制入口地址"
    >
      {row.port}
      {icon('copy')}
    </button>
  ) : (
    row.port || '自动'
  )
  return (
    <>
      {' '}
      {port}
      <small>{protocolName(row.template?.protocol)}</small>
    </>
  )
}
function serviceIndex(groups, selected) {
  return (
    <div className="service-list">
      {groups.map((items, index) => (
        <section key={index} className="list-section">
          <h3>
            {icon('layers')}
            <span>{items[0].template?.name || '未命名模板'}</span>
            <small>{items.length}</small>
          </h3>
          {items.map((row, index) => {
            const {item, text, tone, port} = row
            const endpoint = singleEndpoint(row)
            return (
              <div key={index} className="service-pick">
                <button
                  type="button"
                  className="service-item"
                  data-do="select-service"
                  data-id={item.id ?? ''}
                  aria-current={String(selected.id === item.id) ?? ''}
                >
                  <span>
                    <strong>{item.name || item.target}</strong>
                    {status(text, tone)}
                  </span>
                  <small>
                    <b>{port || '自动'}</b>
                    {icon('forward')}
                    <span>{item.target}</span>
                  </small>
                </button>
                {endpoint &&
                  tool('copy-address', t('复制入口地址') + ' ' + endpoint, 'copy', endpoint, 'quick-copy')}
              </div>
            )
          })}
        </section>
      ))}
    </div>
  )
}
function listView(sorted) {
  return routeTable(sorted, {
    name: ({item, text, tone}) => (
      <>
        {' '}
        <button type="button" className="open-line" data-do="select-service" data-id={item.id ?? ''}>
          {item.name || item.target}
        </button>
        {status(text, tone)}
      </>
    ),
    template: ({template}) => (
      <>
        {' '}
        {template?.name || '—'}
        <small>
          {template?.paths?.length || 0}
          {' 个入口 · '}
          {driverName(template?.driver)}
        </small>
      </>
    ),
    port: portCell,
    target: ({item}) =>
      item.targets ? (
        <>
          {' '}
          {item.target}
          <small>
            {'共 '}
            {item.targets.addresses.length}
            {' 个落地'}
          </small>
        </>
      ) : (
        item.target
      ),
    rate: ({item}) =>
      item.up_mbps || item.down_mbps ? (
        <>
          {' '}
          {item.up_mbps || '不限'}
          {' / '}
          {item.down_mbps || '不限'}
          <small>Mbit/s</small>
        </>
      ) : (
        '不限速'
      ),
    usage: ({item, template, usage, missing}) =>
      !canOpen('traffic')
        ? '—'
        : !template?.meter
          ? '未采集'
          : usage === undefined
            ? item.disabled
              ? '暂无用量'
              : '待上报'
            : (missing ? '≥ ' : '') + size(usage),
    groups: ({item}) => item.groups?.join('、') || '—',
    owner: ({item}) => item.owner || '—',
    quota: ({item}) => (item.limits?.quota_bytes ? size(item.limits.quota_bytes) : '不限'),
    actions: ({item}) => (
      <div className="actions">
        {tool('select-service', '查看路径', 'diagram', item.id)}
        {isSubscription(item)
          ? managementAction(item, true)
          : tool('edit-services', '编辑线路', 'edit', item.id)}
      </div>
    ),
  })
}
function routeResults(all) {
  if (ui.routeView === 'directory' && !ui.state.staff) return serverDirectory(all, listView)
  const {rows, groups} = matchServices(all)
  const prior = ui.routePager
  const {visible, selected, start} = servicePage(rows, !!groups)
  if (qinglan()) {
    ui.routePager.qinglan = true
    ui.routePager.fromOverview = ui.routeView === 'overview' || (ui.mobileDetail && prior?.fromOverview)
  }
  if (!rows.length)
    return (
      <div className="empty no-matches">
        {symbol('search')}
        <h2>没有匹配的线路</h2>
        <p>尝试其他名称、端口、节点或目标地址。</p>
        {button('clear-search', '清除筛选', 'refresh')}
      </div>
    )
  const controls = pageControls(start, rows.length, all.length)
  if (ui.routeView === 'overview') return overview(visible, controls, canOpen('traffic'), portCell)
  if (!groups)
    return (
      <>
        {' '}
        {controls}
        {listView(visible)}
      </>
    )
  return (
    <>
      {' '}
      {controls}
      <div className={'workspace ' + textPart(ui.mobileDetail ? 'show-detail' : '')}>
        <aside className="service-index" aria-label="按模板分组的线路">
          {serviceIndex(groupRows(visible), selected.item)}
        </aside>
        <div className="inspector">
          {ui.routePager.fromOverview
            ? button('route-view', '全部线路', 'back', 'plain mobile-only', 'overview')
            : button('back-to-list', '全部线路', 'back', 'plain mobile-only')}
          {serviceDetails(selected)}
        </div>
      </div>
    </>
  )
}
export function filterServices() {
  const results = $('#route-results')
  if (!results) return
  ui.mobileDetail = false
  mountRegion(results, routeResults(indexServices()))
  watchMaps()
}
bindPages(filterServices)
export function routesPage() {
  const {services, nodes} = catalog()
  const landscape = qinglan()
  if (landscape && !ui.routePager?.qinglan && !ui.current && ui.routeView === 'map') ui.routeView = 'overview'
  if (!landscape && ui.routeView === 'overview') ui.routeView = 'map'
  if (!services.length) {
    ui.routePager = null
    if (!activeJob()) {
      ui.current = ''
      ui.mobileDetail = false
    }
    return (
      <>
        {' '}
        {title('转发线路', null, button('batch', '批量管理', 'layers'))}
        {welcome(nodes.length > 0)}
      </>
    )
  }
  const all = indexServices()
  const attention = all.filter(r => r.category === 'attention').length
  const subtitle = '共 ' + services.length + ' 条线路' + (attention ? '，' + attention + ' 条需关注' : '')
  const home = landscape && ui.routeView === 'overview'
  const extra = landscape ? [['overview', '线路概览', 'grid']] : []
  return (
    <>
      {' '}
      {title(
        '转发线路',
        home ? null : subtitle,
        <div className="page-actions">
          <div className="tabs view-switch" role="group" aria-label="显示方式">
            {[
              ...extra,
              ['map', '拓扑', 'diagram'],
              ['list', '列表', 'rows'],
              ...(ui.state.staff ? [] : [['directory', '分类目录', 'layers']]),
            ].map(([id, caption, glyph]) => (
              <button
                key={id}
                type="button"
                data-do="route-view"
                data-id={id ?? ''}
                aria-pressed={ui.routeView === id}
              >
                {icon(glyph)}
                <span>{caption}</span>
              </button>
            ))}
          </div>
          {button('batch', '批量管理', 'layers')}
          {!home && button('new-services', '新建线路', 'add', 'primary')}
        </div>,
      )}
      {home && summary(all, canOpen('traffic'))}
      <section className={'surface route-area ' + textPart(home ? 'ql-overview' : '')}>
        <div className="route-toolbar">
          <label className="search">
            {icon('search')}
            <input
              type="search"
              id="search"
              autoComplete="off"
              aria-label="查找线路"
              placeholder={(home ? '查找线路' : '搜索线路、节点、端口或落地') ?? ''}
              defaultValue={ui.search ?? ''}
            />
          </label>
          {tabs('route-filter', filters, ui.routeFilter, '线路状态')}
          {home && button('new-services', '新建线路', 'add', 'primary')}
        </div>
        <div id="route-results">{routeResults(all)}</div>
      </section>
    </>
  )
}
