import {ixPreview} from './ix-sources.js'
import {accessName, accessBroad, accessGroups} from './access-fields.js'
import {policyList} from './access-rules.js'
import {$, button, details, notice, makeID, select} from './ui.js'
import {ui, node, labels, name, find, catalog, request, normalizePlan, activeJob, limitText} from './state.js'
import {open, close} from './sheet.js'
import {trackJob} from './feedback.js'
import {rememberPage} from './navigation.js'
import {editorFields, updateEditor, readFields} from './editor.js'
import {routeList, pathChain} from './routes.js'
import {templatePreview, privateGOST} from './group-paths.js'
import {fxpV3Preview} from './fxp-v3.js'
import {enroll} from './resources.js'
import {kernelDraft, bindKernelDraft} from './kernel-draft.js'
import {openManagementRelay} from './management-relays.js'
import {openSSH} from './ssh-installs.js'
import {manageConnection} from './maintenance.js'

const plural = {nodes: 'n', destinations: 'd', mappings: 'm', templates: 't', services: 's'}
const token = /\b[nmdtsgxa][0-9a-f]{18}\b/g
function index(c) {
  return new Map(
    Object.values(c)
      .flat()
      .filter(Boolean)
      .map(item => [item.id, item.name]),
  )
}
export function changes(messages, c = catalog()) {
  const names = index(c),
    before = index(catalog())
  return (
    <ul className="changes">
      {messages.map((text, indexInList) => {
        const readable = text.replace(token, id => names.get(id) || before.get(id) || id)
        return (
          <li key={indexInList} title={text ?? ''}>
            {readable}
          </li>
        )
      })}
    </ul>
  )
}

function idle() {
  if (activeJob()) throw new Error('已有变更正在执行，请在「诊断」中核对进度。')
}
function compactPreview(plan, ctx, requirements = []) {
  const {draft = catalog(), item, kind, remove, rollback} = ctx
  const byId = index(draft)
  const nodeName = id => byId.get(id) || name('nodes', id)
  const prior = new Map(ui.state.plan.listeners.map(l => [l.id, l]))
  const byListener = new Map(plan.listeners.map(l => [l.id, l]))
  const involved = new Set(
    plan.listeners.filter(l => JSON.stringify(prior.get(l.id)) !== JSON.stringify(l)).map(l => l.id),
  )
  // Each standby branch can use different listeners and upstream addresses.
  const relays = r => [
    ...new Set(
      [r, ...(r.relay_paths || [])].flatMap(path => [
        ...(path.listener_ids || []).slice(1),
        ...(path.exits || []).flatMap(b => (b.mapping ? [] : b.listener_ids?.slice(1) || [b.listener_id])),
      ]),
    ),
  ]
  const affected = plan.routes.filter(
    r =>
      rollback ||
      r.service_id === item?.id ||
      involved.has(r.listener_ids?.[0]) ||
      relays(r).some(id => involved.has(id)),
  )
  const missing = plan.order.filter(id => !node(id).online)
  const changed = new Set(plan.order)
  const unavailable = new Set(
    plan.listeners
      .filter(
        l =>
          changed.has(l.node_id) &&
          node(l.node_id).online &&
          (!node(l.node_id).drivers?.includes(l.tunnel ? 'gost-relay' : l.driver) ||
            (l.native?.branches?.some(b => b.mapping) &&
              !node(l.node_id).drivers?.includes('native-vendors-v1')) ||
            (l.access_group && !node(l.node_id).drivers?.includes('access-groups-v1')) ||
            ((l.drain_service || l.targets?.keep_sessions || l.targets?.probe_seconds) &&
              !node(l.node_id).drivers?.includes('target-probe-v1')) ||
            ((l.listen_family || l.target_family) &&
              !node(l.node_id).drivers?.includes('address-family-v1')) ||
            (l.driver === 'socat' &&
              l.protocol !== 'tcp' &&
              !node(l.node_id).drivers?.includes('socat-udp-v1')) ||
            (l.driver === 'nftables' && l.meter && !node(l.node_id).drivers?.includes('nft-meter-v1')) ||
            (l.driver === 'iptables' && l.meter && !node(l.node_id).drivers?.includes('ipt-meter-v1')) ||
            (l.targets && !node(l.node_id).drivers?.includes('targets-v1')) ||
            (l.relay_chain?.length && !node(l.node_id).drivers?.includes('gost-chain-v1')) ||
            ((l.strategy === 'chain-fixed' ||
              l.relay_paths?.length ||
              l.strategy?.startsWith('chain-backup-') ||
              (l.targets && (l.strategy || l.wireguard))) &&
              !node(l.node_id).drivers?.includes('gost-chain-v2')) ||
            (l.stream && !node(l.node_id).drivers?.includes('nginx-stream-v1')) ||
            (l.fxp && l.tunnel && !node(l.node_id).drivers?.includes('fxp-v2-backhaul-v1')) ||
            (l.wireguard &&
              (l.fxp_relay_next || (l.fxp && !l.tunnel)) &&
              !node(l.node_id).drivers?.includes('fxp-private-v1')) ||
            (l.fxp?.routed &&
              !node(l.node_id).drivers?.includes(
                l.driver === 'fxp-v2udp' ? 'fxp-v2-route-v1' : 'fxp-multi-v1',
              )) ||
            (l.fxp?.v3_options && !node(l.node_id).drivers?.includes('fxp-v3-options-v1')) ||
            (l.wireguard_revision && !node(l.node_id).drivers?.includes('wg-managed-v1')) ||
            (l.driver === 'fxp-v2udp' &&
              l.fxp?.protocol !== 'udp' &&
              !node(l.node_id).drivers?.includes('fxp-v2-stream-v1')) ||
            (privateGOST(l.tunnel?.carrier) &&
              (!l.wireguard || !node(l.node_id).drivers?.includes('gost-wg-tcp-v1'))) ||
            (l.tunnel?.carrier &&
              l.tunnel.carrier !== 'tls' &&
              !node(l.node_id).drivers?.includes('gost-carrier-v1')) ||
            (l.strategy && !node(l.node_id).drivers?.includes('exit-policy-v1')) ||
            (l.wireguard && !node(l.node_id).drivers?.includes('wireguard-v1')) ||
            (l.wireguard &&
              (l.strategy || l.relay_hop || (l.role === 'transit' && l.allow?.length > 1)) &&
              !node(l.node_id).drivers?.includes('wireguard-mesh-v1')) ||
            ((l.node_limits || l.limits) && !node(l.node_id).drivers?.includes('limits-v1')) ||
            (l.node_limits?.dynamic?.interface &&
              (!node(l.node_id).drivers?.includes('nic-limit-v1') ||
                !node(l.node_id).interfaces?.includes(l.node_limits.dynamic.interface))) ||
            (l.transport &&
              (!node(l.node_id).drivers?.includes('transport-v1') ||
                (l.transport.fast_open && !node(l.node_id).drivers?.includes('fastopen')))) ||
            (prior.has(l.id) &&
              prior.get(l.id).restart_token !== l.restart_token &&
              !node(l.node_id).drivers?.includes('restart-v1'))),
      )
      .map(l => nodeName(l.node_id)),
  )
  for (const item of requirements || []) unavailable.delete(nodeName(item.node))
  const allowed = plan.listeners.filter(l => involved.has(l.id) && l.role === 'entry')
  const broad = allowed.some(l => !l.access_group && accessBroad(l, draft))
  const groupBroad = allowed.some(l => l.access_group && accessBroad(l, draft))
  const newGroups =
    kind === 'access_groups'
      ? []
      : accessGroups(draft).filter(g => !accessGroups().some(old => old.id === g.id))
  const oldCount = ui.state.plan.listeners.filter(l => !byListener.has(l.id)).length
  const newCount = plan.listeners.filter(l => !prior.has(l.id)).length
  const transit = new Map()
  for (const r of plan.routes) for (const id of relays(r)) transit.set(id, (transit.get(id) || 0) + 1)
  const used = [...new Set(affected.flatMap(relays))]
  const supplierPorts = new Map()
  for (const r of affected)
    for (const b of r.exits || []) {
      if (b.mapping)
        supplierPorts.set(b.mapping, [
          (byId.get(r.service_id) || r.service_id) + ' · ' + b.node_id,
          b.endpoint,
        ])
    }
  const template =
    !remove &&
    (kind === 'templates'
      ? item
      : kind === 'services' && draft.templates.find(t => t.id === item.template_id))
  const backups = affected.filter(r => r.relay_paths?.length)
  return (
    <>
      {' '}
      {ctx.batchSummary || ''}
      {rollback &&
        notice(
          '将整个资源目录恢复到版本 ' + ctx.revision + '，按当前占用重新分配监听。请核对所有线路和端口。',
          'warn',
        )}
      {remove &&
        notice(
          '将删除' + (ctx.typeLabel || labels[kind]) + '「' + item.name + '」。请先确认使用方已经迁移。',
          'warn',
        )}
      {!ctx.batchSummary && !remove && !rollback && (
        <div className="preview-title">
          <small>{ctx.label}</small>
          <h3>{item.name}</h3>
          {kind === 'nodes' && (
            <p>
              {item.address}
              {'　'}
              {limitText(item)}
            </p>
          )}
          {kind === 'nodes' &&
            (item.primary_ipv4 ||
              item.primary_ipv6 ||
              find('nodes', item.id)?.primary_ipv4 ||
              find('nodes', item.id)?.primary_ipv6) && (
              <p>
                {'首选 IPv4　'}
                {item.primary_ipv4 || '自动选择'}
                <br />
                {'首选 IPv6　'}
                {item.primary_ipv6 || '自动选择'}
              </p>
            )}
          {kind === 'nodes' && item.limits?.dynamic?.interface && (
            <p>
              <span data-i18n="">反馈网卡</span>
              {'　'}
              {item.limits.dynamic.interface}
              {' · '}
              {(item.limits.dynamic.direction || 'tx').toUpperCase()}
              {' · '}
              {item.limits.dynamic.trigger_mbps}
              {' → '}
              {item.limits.dynamic.limit_mbps}
              {' Mbit/s'}
            </p>
          )}
          {kind === 'services' && (
            <p>
              {item.target}
              {'　'}
              {limitText(item)}
            </p>
          )}
          {kind === 'destinations' && (
            <p>
              {item.target}
              {' · 关联 '}
              {draft.services.filter(s => s.destination_id === item.id).length}
              {' 条线路'}
            </p>
          )}
          {kind === 'templates' && (
            <p>
              {'允许来源　'}
              {accessName(item, draft)}
            </p>
          )}
          {kind === 'mappings' && (
            <>
              {item.pool && <strong translate="no">@{item.pool}</strong>}
              {pathChain([item.endpoint, item.target])}
              {!!ctx.more?.length && (
                <div>
                  <strong>批量登记池内端口 · {ctx.more.length + 1}</strong>
                  {ctx.more.map(m => (
                    <div key={m.id} translate="no">
                      {m.endpoint}
                    </div>
                  ))}
                </div>
              )}
            </>
          )}
        </div>
      )}
      {ctx.groupSummary}
      {newGroups.map((g, indexInList) => (
        <section key={indexInList} className="ac-review">
          <h3>
            <span data-i18n="">同时保存规则组</span>
            {' · '}
            <span data-i18n-skip="">{g.name}</span>
          </h3>
          {policyList(g)}
        </section>
      ))}
      {groupBroad && notice('访问规则可能放行较大范围，请核对规则顺序和默认动作。', 'warn')}
      {template && templatePreview(template, draft, find('templates', template.id))}
      {template && ixPreview(template, draft)}
      {fxpV3Preview(template, draft, plan.listeners, involved, nodeName)}
      {missing.length > 0 &&
        notice('这些节点未连接，请先完成接入并重新预览。' + missing.map(nodeName).join('、'), 'warn')}
      {unavailable.size > 0 && notice('缺少所选驱动，请检查 ' + [...unavailable].join('、'), 'warn')}
      {broad && notice('来源包含 /0，将允许该地址族的所有来源访问。请核对暴露范围。', 'warn')}
      {plan.order.length > 0 && (
        <div className="preview-title">
          <h3>按此顺序下发</h3>
          {pathChain(plan.order.map(nodeName))}
          <small>
            {'新增 '}
            {newCount}
            {' 个监听，移除 '}
            {oldCount}
            {' 个。更新监听可能中断已有连接。'}
          </small>
        </div>
      )}
      {affected.length > 0 && (
        <div>
          <h3>分配结果</h3>
          {routeList(
            affected,
            r => nodeName(r.entry) + ' · ' + (byId.get(r.service_id) || r.service_id),
            nodeName,
            r => byListener.get(r.listener_ids?.[0])?.targets,
          )}
        </div>
      )}
      {backups.length > 0 && (
        <details className="fold">
          <summary>备用中转路径</summary>
          {backups.map((r, indexInList) => (
            <div key={indexInList}>
              <strong>
                {byId.get(r.service_id) || r.service_id}
                {' · '}
                {nodeName(r.entry)}
              </strong>
              {r.relay_paths.map((path, i) => (
                <div key={i}>
                  {'备选 '}
                  {i + 1}
                  {pathChain([
                    r.endpoint,
                    ...(path.via || []).slice(0, path.exits?.length ? -1 : undefined),
                    ...(path.exits?.length
                      ? ['策略出口 ' + path.exits.map(e => nodeName(e.node_id)).join('、')]
                      : []),
                    byListener.get(r.listener_ids?.[0])?.targets?.addresses?.join('、') || r.target,
                  ])}
                </div>
              ))}
            </div>
          ))}
        </details>
      )}
      {kind === 'services' &&
        item.targets &&
        details([
          ['落地策略', item.targets.strategy],
          ['落地目标组', item.targets.addresses.join('、')],
        ])}
      {supplierPorts.size > 0 && (
        <div>
          <h3>商家端口池</h3>
          {details([...supplierPorts.values()])}
        </div>
      )}
      {used.length > 0 && (
        <div>
          <h3>自管中转</h3>
          {details(
            used.map(id => {
              const l = byListener.get(id)
              const count = transit.get(id)
              return [
                nodeName(l.node_id) + ' · ' + (l.port || '仅出站'),
                (prior.has(id) ? '沿用' : '新增') + (count > 1 ? '，' + count + ' 条路径共享' : ''),
              ]
            }),
          )}
        </div>
      )}
      {allowed.length > 0 && (
        <details className="fold">
          <summary>允许访问入口的来源</summary>
          {details(allowed.map(l => [nodeName(l.node_id) + ' · ' + l.port, accessName(l, draft)]))}
        </details>
      )}
      <div>
        <h3>变更明细</h3>
        {changes(plan.changes, draft)}
      </div>
      <small>预览保留 5 分钟，不占用端口。确认时会再次检查版本和节点状态。</small>
    </>
  )
}

export async function preview(ctx, replace = false) {
  idle()
  const expected = ctx.expected ?? ui.state.revision
  if (ui.state.revision !== expected)
    throw new Error('目录在维护期间已变化。草稿仍保留，请返回核对后重新预览。')
  const {draft, revision, rollback} = ctx
  let data
  try {
    data = rollback
      ? await request('/history/' + revision + '/preview', {})
      : await request('/plans', {revision: ui.state.revision, catalog: draft})
  } catch (err) {
    const names = index(draft || catalog())
    err.message = err.message.replace(token, id => names.get(id) || id)
    throw err
  }
  const plan = normalizePlan(data.plan)
  if (!plan.changes.length) {
    if (ctx.kind === 'nodes' && !ctx.remove && ctx.connect && ctx.connect !== 'keep')
      return connectNode(ctx.item.id, ctx.connect)
    throw new Error('与当前配置相同，无需应用。')
  }
  const destructive = !!ctx.danger || ctx.remove || rollback || ctx.label === '停用线路'
  open({
    title: rollback ? '回退预览' : '变更预览',
    body: (
      <>
        {' '}
        {kernelDraft(data.kernel_requirements)}
        {compactPreview(plan, ctx, data.kernel_requirements)}
      </>
    ),
    push: !replace,
    replace,
    wide: true,
    danger: destructive,
    apply: ctx.remove ? '确认删除' : rollback ? '确认回退' : '确认应用',
    confirm: async () => {
      const {job} = await request('/plans/' + encodeURIComponent(data.id) + '/apply', {})
      close()
      if (ctx.kind === 'services' && ui.page !== 'map') {
        if (ui.page !== 'routes') {
          ui.page = 'routes'
          ui.routeView = 'map'
          rememberPage()
        }
        // Reveal the newly provisioned path. The overview deliberately has
        // no graph, and a previously active search may hide the new row.
        if (ctx.fresh && !ctx.remove) ui.routeView = 'map'
        ui.current = ctx.remove ? '' : ctx.item.id
        ui.mobileDetail = !ctx.remove
        ui.search = ''
        ui.routeFilter = 'all'
      }
      trackJob(job, ctx)
      ctx.onApplied?.(job)
      if (ctx.kind === 'nodes' && ctx.fresh) {
        ui.resource = 'nodes'
        ui.page = 'resources'
        rememberPage()
      }
      await ui.refresh()
      window.scrollTo(0, 0)
      if (
        ctx.kind === 'nodes' &&
        !ctx.remove &&
        find('nodes', ctx.item.id) &&
        (ctx.fresh || (ctx.connect && ctx.connect !== 'keep'))
      ) {
        await connectNode(ctx.item.id, ctx.connect)
      }
    },
  })
  const needsInstall = data.kernel_requirements?.some(
    i => (i.can_install || i.can_upgrade) && plan.order.includes(i.node),
  )
  bindKernelDraft(data.kernel_requirements, () => preview({...ctx, expected}, true), needsInstall)
}

async function connectNode(id, method) {
  if (method === 'relay') return openManagementRelay(id)
  if (method === 'ssh') return openSSH(id)
  if (node(id).enrolled) return manageConnection(id, method)
  return enroll(id, {proxy: method === 'proxy'})
}

function connectionField(item, join) {
  const entries = [
    ['direct', '直连控制器'],
    ['relay', '通过已有节点中继'],
    ['proxy', 'HTTP / SOCKS 管理代理'],
  ]
  if (join || !node(item.id).enrolled) entries.push(['ssh', 'SSH 自动接入'])
  if (!join) entries.unshift(['keep', '保持现有管理连接'])
  return (
    <>
      {' '}
      {select('保存后设置管理连接', 'nodeConnection', entries, entries[0][0])}
      <small data-i18n="">管理连接与业务路径相互独立。保存节点后再核对安装命令或授权中继。</small>
    </>
  )
}

export function edit(kind, id, duplicate = false, templateID = '', preset = {}) {
  idle()
  if (['services', 'templates'].includes(kind) && !catalog().nodes.length) {
    open({
      title: '先接入入口节点',
      body: notice('每条线路至少需要一个入口节点。'),
      secondary: button('new-nodes', '接入节点', 'add', 'primary'),
    })
    return
  }
  const fresh = !id || duplicate
  const item = id ? structuredClone(find(kind, id)) : structuredClone(preset)
  if (templateID) item.template_id = templateID
  if (duplicate) {
    delete item.id
    delete item.restart_token
    item.name = item.name + ' 副本'
    item.port = 0
    item.disabled = false
  }
  const label = duplicate ? '复制线路' : (fresh ? '新建' : '编辑') + labels[kind]
  // Returning from a kernel check keeps the same logical draft and port allocation.
  const draftID = item.id || makeID(plural[kind])
  const join = kind === 'nodes' && fresh
  open({
    title: join ? '接入节点' : label,
    body: (
      <>
        {' '}
        {editorFields[kind](item)}
        {kind === 'nodes' && connectionField(item, join)}
      </>
    ),
    apply: '预览变更',
    confirm: async (data, form) => {
      const draft = structuredClone(catalog())
      const result = {...item, id: draftID, ...readFields(kind, form, data, draft)}
      if (kind === 'destinations') {
        for (const service of draft.services)
          if (service.destination_id === result.id) service.target = result.target
      }
      if (fresh) draft[kind].push(result)
      else draft[kind][draft[kind].findIndex(item => item.id === id)] = result
      const more = []
      if (fresh && kind === 'mappings' && data.get('vendor_extra')?.trim()) {
        if (!result.pool) throw new Error('批量登记请先填写商家端口池 ID。')
        const rows = data
          .get('vendor_extra')
          .split(/\r?\n/)
          .map(x => x.trim())
          .filter(Boolean)
        if (rows.length >= 256) throw new Error('每次最多登记 256 个端口。')
        for (const endpoint of rows)
          more.push({...result, id: makeID('m'), endpoint, name: result.name + ' · ' + (more.length + 2)})
        draft.mappings.push(...more)
      }
      const connect = data.get('nodeConnection')
      if (kind === 'nodes' && !fresh && connect !== 'keep' && JSON.stringify(item) === JSON.stringify(result))
        return connectNode(id, connect)
      await preview({kind, draft, item: result, label, fresh, connect, more})
    },
  })
  updateEditor($('.sheet-form'))
}
export function remove(kind, id) {
  const item = find(kind, id)
  const draft = structuredClone(catalog())
  draft[kind] = draft[kind].filter(r => r.id !== id)
  return preview({draft, kind, item, remove: true, label: '删除' + labels[kind]})
}
export function toggle(id) {
  const draft = structuredClone(catalog()),
    item = draft.services.find(s => s.id === id)
  item.disabled = !item.disabled
  return preview({draft, kind: 'services', item, label: item.disabled ? '停用线路' : '启用线路'})
}
export function rollback(revision) {
  return preview({rollback: true, revision, label: '回退配置'})
}
