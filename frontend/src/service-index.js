import {
  ui,
  catalog,
  activeJob,
  driverName,
  protocolName,
  routeHealth,
  isoDay,
  strategyNames,
} from './state.js'

// The controller also enforces ownership using its subscription records.
export function managedBy(item) {
  if (typeof item.owner !== 'string' || typeof item.id !== 'string') return ''
  if (item.id.startsWith('ha-fg-') && item.owner.startsWith('forward-group/')) return 'forward-groups'
  if (item.id.startsWith('cs-') && item.owner.startsWith('portal-')) return 'commerce'
  if (item.id.startsWith('ss-') && item.owner.startsWith('selfservice-')) return 'selfservice'
  if (item.owner.startsWith('metered-')) return 'metered'
  return ''
}
export function isSubscription(item) {
  return !!managedBy(item)
}

const collator = new Intl.Collator('zh-CN', {numeric: true})
// Every /state response is a fresh snapshot, even if the revision has not
// changed. Live health, port assignments and usage belong to that snapshot.
const indexes = new WeakMap()
const orders = new WeakMap()
const matches = new WeakMap()
export function indexServices() {
  const month = isoDay(Date.now()).slice(0, 7)
  const cached = indexes.get(ui.state)
  if (cached?.month === month) return cached.rows
  const {nodes, templates, services, mappings} = catalog()
  const health = new Map(ui.state.nodes.map(n => [n.id, n]))
  const getNode = id => health.get(id) || {}
  const changing = activeJob()?.nodes || null
  const hosts = new Map(nodes.map(n => [n.id, n]))
  const nodeTerms = id => [hosts.get(id)?.name, hosts.get(id)?.address]
  const providers = new Map(mappings.map(m => [m.id, m]))
  const routes = new Map()
  for (const route of ui.state.plan.routes) {
    if (!routes.has(route.service_id)) routes.set(route.service_id, [])
    routes.get(route.service_id).push(route)
  }
  const labels = new Map()
  for (const template of templates) {
    const names = (template.paths || []).flatMap(p => {
      const mapping = providers.get(p.mapping)
      return [mapping?.name, mapping?.endpoint, ...nodeTerms(p.entry), ...(p.hops || []).flatMap(nodeTerms)]
    })
    const policy = template.policy
    // All services on a template share its node and policy text. Tokens
    // never span fields because the query is split on whitespace.
    const terms = [
      template.name,
      template.protocol,
      protocolName(template.protocol),
      driverName(template.driver),
      ...names,
      ...(policy?.exits || []).flatMap(nodeTerms),
      policy?.strategy,
      strategyNames[policy?.strategy],
    ]
      .join(' ')
      .toLowerCase()
    labels.set(template.id, {template, terms})
  }
  const transfer = new Map()
  for (const u of ui.state.usage) {
    if (u.role !== 'entry' || !u.day.startsWith(month)) continue
    const stats = transfer.get(u.service_id) || {total: 0, rx: 0, tx: 0, missing: false, count: 0}
    stats.rx += u.rx
    stats.tx += u.tx
    stats.total += u.rx + u.tx
    stats.missing ||= u.incomplete
    stats.count++
    transfer.set(u.service_id, stats)
  }
  const rows = services.map(item => {
    const label = labels.get(item.template_id)
    const template = label?.template
    const paths = routes.get(item.id) || []
    const port = paths[0]?.port || item.port || 0
    const [text, tone, category] = routeHealth(item, template, getNode, paths, changing)
    const stats = transfer.get(item.id)
    const usage = template?.meter ? stats?.total : undefined
    return {
      item,
      template,
      paths,
      port,
      templateTerms: label?.terms || '',
      terms: null,
      category,
      text,
      tone,
      stats,
      usage,
      missing: stats?.missing,
    }
  })
  indexes.set(ui.state, {month, rows})
  return rows
}

// Polls without a search need no per-service text. Index only the rows
// that survive status/group filters and need more than a template match.
function serviceTerms({item, port, paths}) {
  // A zero port requests allocation. Only search the assigned number.
  const fields = [
    ...(item.groups || []),
    item.name,
    item.target,
    ...(item.targets?.addresses || []),
    item.owner,
    port || '',
  ]
  for (const path of paths) {
    fields.push(path.endpoint, ...(path.via || []))
    for (const exit of path.exits || []) fields.push(exit.endpoint)
  }
  return fields.join(' ').toLowerCase()
}

function sortRows(all) {
  const cached = orders.get(all)
  if (cached?.sort === ui.sort && cached.descending === ui.descending) return cached.rows
  const order = ui.descending ? -1 : 1
  const rows = all.slice().sort((a, b) => {
    if (ui.sort === 'usage') {
      if ((a.usage === undefined) !== (b.usage === undefined)) return a.usage === undefined ? 1 : -1
      return order * ((a.usage || 0) - (b.usage || 0))
    }
    if (ui.sort === 'port') return order * (a.port - b.port)
    return order * collator.compare(a.item.name, b.item.name)
  })
  orders.set(all, {sort: ui.sort, descending: ui.descending, rows})
  return rows
}

// The regular view and batch picker share the same searchable fields,
// health categories, sort order and grouping. Preserve the catalog order.
export function matchServices(
  all,
  {query = ui.search, category = ui.routeFilter, group = '', selected} = {},
) {
  const list = ui.routeView === 'list' && !matchMedia('(max-width: 800px)').matches
  const source = list ? sortRows(all) : all
  // Keep only the most recent filter per ordering. Batch selection is
  // mutable even when its Set identity and size stay the same.
  const cached = matches.get(source)
  if (cached && cached.query === query && cached.group === group && cached.category === category)
    return cached.result
  const words = query.trim().toLowerCase().split(/\s+/u).filter(Boolean)
  const rows = source.filter(row => {
    const {item, category: health} = row
    if (group === 'none' && item.groups?.length) return false
    if (group && group !== 'none' && !item.groups?.includes(group.slice(1))) return false
    if (
      category === 'selected'
        ? !selected?.has(item.id)
        : category && category !== 'all' && health !== category
    )
      return false
    for (const word of words) {
      if (row.templateTerms.includes(word)) continue
      row.terms ??= serviceTerms(row)
      if (!row.terms.includes(word)) return false
    }
    return true
  })
  const groups = list ? null : groupRows(rows)
  const result = list ? {rows} : {rows: groups.flat(), groups}
  if (category !== 'selected') matches.set(source, {query, group, category, result})
  return result
}

export function groupRows(rows) {
  const groups = new Map()
  for (const row of rows) {
    const id = row.item.template_id
    if (!groups.has(id)) groups.set(id, [])
    groups.get(id).push(row)
  }
  return [...groups.values()]
}
