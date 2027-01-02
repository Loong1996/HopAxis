import {RecoveryPage} from './recovery.js'
import {t} from './console-preferences.js'
import {attributeProps, textPart} from './react-root.js'
import {inboundDetails, bindInbound} from './inbound-access.js'
import {autoSource, ixDetails, bindIXDetails} from './ix-sources.js'
import {permissions, showDriver} from './node-permissions.js'
import {accessName} from './access-fields.js'
import {startNodeUsage} from './management-traffic.js'
import {nodeTheme, bindings} from './theme-runtime.js'
import {limitStatus} from './limits.js'
import {hostRows, hostActions, bindHostActions} from './host-inventory.js'
import {primaryDetails} from './primary-ip.js'
import {fxpV3Description} from './fxp-v3.js'
import {icon, title, symbol, button, empty, tool, details, notice, tabs, status} from './ui.js'
import {
  ui,
  vendorInventory,
  catalog,
  find,
  name,
  node,
  nodeStatus,
  driverName,
  protocolName,
  limitText,
  lastSeen,
} from './state.js'
import {pathChain} from './routes.js'
import {catalogRows} from './route-pages.js'
import {open} from './sheet.js'
export {enroll, revoke, quote} from './onboarding.js'

const resources = {nodes: '节点', destinations: '落地资源', templates: '线路模板', mappings: '商家映射'}
const titles = {nodes: '接入节点', destinations: '新建落地', templates: '新建模板', mappings: '添加映射'}
const glyphs = {nodes: 'node', destinations: 'target', templates: 'stack', mappings: 'mapping'}
const explain = {
  destinations: '集中维护落地地址和端口，修改后可一次预览所有关联线路。',
  nodes: '在自管的入口或 IX 安装 Node。每台机器只需登记一次，同一台机器可以承担多种角色。',
  templates: '将多个入口和各自的固定路径保存为模板。下一次开通只需指定端口和落地。',
  mappings: '商家只提供接入地址和固定落地时，在这里登记映射。无需安装 Node。',
}
function templatePath(path) {
  const list = [path.entry, ...(path.hops || [])].map(id => name('nodes', id))
  if (path.mapping) list.push(name('mappings', path.mapping))
  return pathChain(list.length === 1 ? [...list, '直达落地'] : list)
}
function drivers(n) {
  return (
    n.drivers
      ?.filter(
        d =>
          !d.startsWith('delivery-linux-') &&
          showDriver(d) &&
          ![
            'delivery-host-legacy',
            'update-delivery-v1',
            'route-health-v1',
            'observe-route-v1',
            'ix-source-v1',
            'kernels-v1',
            'management-relay-v1',
            'management-relay-front-v1',
            'update-state-v1',
            'update-mirrors-v1',
            'nic-limit-v1',
            'limits-v1',
            'transport-v1',
            'fastopen',
            'observe-v1',
            'maint-v1',
            'updates-v1',
            'plugins-v1',
            'wireguard-v1',
            'wireguard-mesh-v1',
            'dispatch-v1',
            'exit-policy-v1',
            'nft-meter-v1',
            'ipt-meter-v1',
            'targets-v1',
            'gost-chain-v1',
            'restart-v1',
          ].includes(d),
      )
      .map(d => (d === 'gost-relay' ? 'GOST 隧道' : driverName(d)))
      .join('、') || '尚未上报'
  )
}
function nodeRow(item) {
  const info = node(item.id)
  const fields = nodeTheme()
  if (fields) {
    const values = {
      address: item.address,
      drivers: drivers(info),
      pool: item.pool || '手动指定端口',
      limit: limitText(item),
      version: info.version || '—',
      last_seen: lastSeen(info),
    }
    return (
      <>
        {' '}
        <div className="item-title">
          {symbol('node')}
          <div>
            <h3>{item.name}</h3>
            <span data-host-reading="status">{nodeStatus(info)}</span>
          </div>
        </div>
        <div className="theme-node-fields">
          {fields.map((k, index) => (
            <div key={index} data-theme-field={k ?? ''}>
              <small data-i18n="">{bindings.node_fields[k]}</small>
              <span translate={['address', 'version'].includes(k) ? 'no' : 'yes'} data-i18n="">
                {values[k] || '—'}
              </span>
            </div>
          ))}
        </div>
      </>
    )
  }
  return (
    <>
      {' '}
      <div className="item-title">
        {symbol('node')}
        <div>
          <h3>{item.name}</h3>
          <small>{item.address}</small>
        </div>
      </div>
      <div>
        <span data-host-reading="status">{nodeStatus(info)}</span>
        <small>{drivers(info)}</small>
      </div>
      <div>
        <span>{item.pool ? '端口池 ' + item.pool : '手动指定端口'}</span>
        <small>{limitText(item)}</small>
      </div>
    </>
  )
}
function templateRow(item) {
  return (
    <>
      {' '}
      <div className="item-title">
        {symbol('stack', 'violet')}
        <div>
          <h3>{item.name}</h3>
          <small>
            {item.driver === 'fxp-v3' ? (
              <span data-i18n="">{fxpV3Description(item.protocol, item.fxp_v3_transport)}</span>
            ) : (
              driverName(item.driver) + ' / ' + protocolName(item.protocol)
            )}
          </small>
        </div>
      </div>
      <div className="paths-mini">
        {item.paths.slice(0, 2).map(templatePath)}
        {item.paths.length > 2 && (
          <small>
            {'共 '}
            {item.paths.length}
            {' 个入口'}
          </small>
        )}
      </div>
      <div>
        <span>
          {catalog().services.filter(s => s.template_id === item.id).length}
          {' 条线路'}
        </span>
        <small>{item.transit_meter ? '入口与中转计量' : item.meter ? '入口计量' : '仅网卡'}</small>
      </div>
    </>
  )
}
function mappingRow(item, inventory) {
  const expired = item.expires_at && item.expires_at * 1000 <= Date.now()
  const service = inventory?.used.get(item.id)
  return (
    <>
      {' '}
      <div className="item-title">
        {symbol('mapping', 'teal')}
        <div>
          <h3>{item.name}</h3>
          <small>{protocolName(item.protocol)}</small>
        </div>
      </div>
      {pathChain([item.endpoint, item.target])}
      <div>
        {expired
          ? status('已到期', 'bad')
          : !item.confirmed
            ? status('待核对', 'warn')
            : item.pool
              ? status(service ? '已分配' : '空闲', service ? 'muted' : 'ok')
              : status('已核对', 'ok')}
        {item.pool && (
          <small translate="no">
            @{item.pool}
            {service ? ' · ' + name('services', service) : ''}
          </small>
        )}
        <small>{item.sources?.length ? item.sources.length + ' 个指定上游' : '允许所有上游'}</small>
      </div>
    </>
  )
}
function destinationRow(item) {
  const used = catalog().services.filter(s => s.destination_id === item.id)
  return (
    <>
      {' '}
      <div className="item-title">
        {symbol('target', 'violet')}
        <div>
          <h3>{item.name}</h3>
          <small>{item.target}</small>
        </div>
      </div>
      <div>
        {used.length}
        {' 条线路引用'}
      </div>
      <div>
        {used.filter(s => !s.disabled).length}
        {' 条已启用'}
      </div>
    </>
  )
}
const rows = {nodes: nodeRow, destinations: destinationRow, templates: templateRow, mappings: mappingRow}
export function resourcesPage() {
  const [recover, setRecover] = React.useState(false)
  const supported = ui.resource === 'nodes' && !ui.state.staff
  if (supported && recover) return <RecoveryPage back={() => setRecover(false)} />
  const kind = ui.resource,
    items = catalog()[kind]
  const inventory = kind === 'mappings' ? vendorInventory() : null
  const noNode = kind === 'templates' && !catalog().nodes.length
  const add = noNode
    ? button('new-nodes', '接入节点', 'add', 'primary')
    : button('new-' + kind, titles[kind], 'add', 'primary')
  const headings = {nodes: '节点管理', destinations: '落地资源', templates: '线路模板', mappings: '商家映射'}
  const render = (item, custom, live, strip) => (
    <div
      className="inventory-row"
      {...attributeProps(live && node(item.id).enrolled && {'data-live-node': item.id ?? ''})}
    >
      <button
        type="button"
        data-do={'inspect-' + textPart(kind)}
        data-id={item.id ?? ''}
        className="inventory-body"
      >
        {custom || (inventory ? mappingRow(item, inventory) : rows[kind](item))}
        {strip}
      </button>
      <div className="actions">
        {kind === 'nodes' &&
          button('enroll', node(item.id).enrolled ? '换机' : '接入', 'link', 'small', item.id)}
        {kind === 'templates' && button('use-template', '新建线路', 'add', 'small', item.id)}
        {tool('edit-' + kind, '编辑' + resources[kind], 'edit', item.id)}
        {tool('delete-' + kind, '删除' + resources[kind], 'trash', item.id, 'red')}
      </div>
    </div>
  )
  return (
    <>
      {' '}
      {title(
        headings[kind],
        items.length ? explain[kind] : '',
        <div className="actions">
          {supported && (
            <button type="button" className="btn" data-reclaim="" onClick={() => setRecover(true)}>
              {icon('history')}
              {t('认领旧节点')}
            </button>
          )}
          {items.length > 0 && add}
        </div>,
      )}
      <div className="surface block resources">
        {tabs('select-resource', resources, kind, '资源类型')}
        {inventory?.pools.map(pool => (
          <div key={pool.id} className="between">
            <strong translate="no">{pool.name}</strong>
            <small>
              空闲 {pool.free} / {pool.total} · 已到期 {pool.expired}
            </small>
          </div>
        ))}
        {items.length ? (
          kind === 'nodes' ? (
            hostRows(items, render, drivers, startNodeUsage)
          ) : (
            <div className="inventory">{catalogRows(kind, items, item => render(item))}</div>
          )
        ) : (
          empty(
            glyphs[kind],
            '暂无' + resources[kind],
            noNode ? '要配置入口组与固定中转，请先接入一个节点。' : explain[kind],
            add,
          )
        )}
      </div>
    </>
  )
}
function nodeDetails(item) {
  const info = node(item.id)
  const listeners = ui.state.plan.listeners.filter(l => l.node_id === item.id)
  return (
    <>
      {' '}
      <div className="between">
        {nodeStatus(info)}
        <small>
          {'上次上报　'}
          {lastSeen(info)}
        </small>
      </div>
      {!ui.state.staff && info.enrolled && (
        <section className="mt-inline" data-live-node={item.id ?? ''} data-traffic-card="">
          <small data-i18n="">读取通信数据…</small>
        </section>
      )}
      {limitStatus('nodes', item)}
      {hostActions(item)}
      {primaryDetails(item)}
      {inboundDetails()}
      {ixDetails('nodes', item)}
      {!ui.state.staff && permissions(info)}
      {info.error && notice(info.error, 'bad')}
      {info.meter_error && notice('计量异常，' + info.meter_error, 'warn')}
      {details([
        ['节点 ID', item.id],
        ['Node 版本', info.version || '—'],
        ['启用驱动', drivers(info)],
        ['对外地址', item.address],
        ['监听 IP', item.bind],
        [
          '出站源 IP',
          item.egress_ip || (autoSource(item) ? <span data-i18n="">自动识别</span> : item.address),
        ],
        ['端口池', item.pool || '仅手动指定'],
        ['排除端口', item.excluded?.join('、') || '无'],
        ...Object.entries(item.reachable_from || {}).map(([id, addr]) => ['从 ' + name('nodes', id), addr]),
        ['NAT 映射', item.nat?.map(m => m.port + ' → ' + m.external).join('，') || '无'],
        ['统计网卡', item.interfaces?.join('、') || '全部非回环网卡'],
        ['节点共享限速', limitText(item)],
      ])}
      {listeners.length > 0 && (
        <details className="fold">
          <summary>
            {'配置的监听 ( '}
            {listeners.length}
            {' )'}
          </summary>
          {details(
            listeners.map(l => [
              l.port + ' ' + protocolName(l.protocol),
              l.tunnel?.endpoint || l.target || 'GOST 共享隧道',
            ]),
          )}
        </details>
      )}
      <div className="actions">
        {button('enroll', info.enrolled ? '换机恢复' : '安装与接入', 'link', 'primary', item.id)}
        {!ui.state.staff && button('node-relays', '管理中继', 'route', '', item.id)}
        {!ui.state.staff && button('kernel-node', '转发内核管理', 'stack', '', item.id)}
        {info.enrolled && button('revoke', '撤销节点身份', 'lock', 'red', item.id)}
      </div>
    </>
  )
}
function templateDetails(item) {
  return (
    <>
      {' '}
      <div className="paths-mini">{item.paths.map(templatePath)}</div>
      {ixDetails('templates', item)}
      {details([
        ...(item.policy
          ? [
              ['出口策略', item.policy.strategy],
              ['出口节点', item.policy.exits.map(id => name('nodes', id)).join('、')],
            ]
          : []),
        ['模板 ID', item.id],
        ['转发内核', driverName(item.driver)],
        ['协议', protocolName(item.protocol)],
        ...(item.driver === 'fxp-v3'
          ? [['FXP V3', <span data-i18n="">{fxpV3Description(item.protocol, item.fxp_v3_transport)}</span>]]
          : []),
        ['允许来源', accessName(item)],
        ['流量统计', item.transit_meter ? '入口与中转' : item.meter ? '入口' : '仅网卡'],
      ])}
    </>
  )
}
function mappingDetails(item) {
  return details([
    ['映射 ID', item.id],
    ...(item.pool
      ? [
          ['商家端口池', item.pool],
          ['到期时间', item.expires_at ? new Date(item.expires_at * 1000).toLocaleString() : '长期有效'],
          ['分配线路', name('services', vendorInventory().used.get(item.id)) || '未分配'],
        ]
      : []),
    ['接入地址', item.endpoint],
    ['固定落地', item.target],
    ['协议', protocolName(item.protocol)],
    ['核对状态', item.confirmed ? '已核对' : '待核对'],
    ['允许上游', item.sources?.length ? item.sources.map(id => name('nodes', id)).join('、') : '所有节点'],
  ])
}
export function inspect(kind, id) {
  const item = find(kind, id)
  const fn = {
    nodes: nodeDetails,
    destinations: d =>
      details([
        ['落地地址', d.target],
        ['资源 ID', d.id],
      ]),
    templates: templateDetails,
    mappings: mappingDetails,
  }[kind]
  const used = new Set(
    catalog()
      .templates.filter(t =>
        kind === 'templates'
          ? t.id === id
          : t.paths.some(p =>
              kind === 'mappings'
                ? p.mapping === id
                : p.entry === id || p.hops?.includes(id) || t.policy?.exits?.includes(id),
            ),
      )
      .map(t => t.id),
  )
  const related = catalog().services.filter(s =>
    kind === 'destinations' ? s.destination_id === id : used.has(s.template_id),
  )
  open({
    title: item.name || resources[kind],
    body: (
      <>
        {' '}
        {fn(item)}
        {related.length > 0 && (
          <details className="fold">
            <summary>关联线路（{related.length}）</summary>
            <div className="related">
              {related.map(s => button('show-line', s.name || s.target, 'routes', 'plain', s.id))}
            </div>
          </details>
        )}
      </>
    ),
    secondary: (
      <>
        {' '}
        {button('edit-' + kind, '编辑', 'edit', '', id)}
        {kind === 'templates' && button('use-template', '新建线路', 'add', 'primary', id)}
      </>
    ),
  })
  if (kind === 'nodes' && !ui.state.staff) {
    bindHostActions(item)
    bindInbound(item.id)
    startNodeUsage()
  }
  if (kind === 'nodes' || kind === 'templates') bindIXDetails(kind, id)
}
