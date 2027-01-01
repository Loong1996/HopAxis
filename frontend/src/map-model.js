import {ui, exitReport} from './state.js'
import {indexServices} from './service-index.js'

// One index per state snapshot. Search includes allocated and advertised
// addresses, candidate chain branches and the names of reused resources.
const cache = new WeakMap()
const key = (kind, id) => kind + '/' + id
export function setRegionRows(result) {
  if (ui.state.staff || !ui.earth || (result && ui.state.revision !== result.revision)) return false
  ui.earth.lookup = result
  cache.delete(indexServices())
  return true
}
export function mapIndex() {
  const state = ui.state
  const rows = indexServices()
  if (cache.get(rows)) return cache.get(rows)
  const assets = new Map(),
    located = [],
    live = new Map(state.nodes.map(n => [n.id, n]))
  for (const kind of ['nodes', 'mappings', 'destinations']) {
    for (const item of state.catalog[kind]) {
      const id = key(kind, item.id)
      const host = kind === 'nodes' ? live.get(item.id) : null
      const data = {id, kind, item, label: item.name || item.id, geo: item.location, host}
      assets.set(id, data)
      if (data.geo) located.push(data)
    }
  }
  const service = new Map(rows.map(r => [r.item.id, r]))
  const lookup = ui.earth?.lookup
  if (!state.staff && lookup?.revision === state.revision)
    for (const row of lookup.rows) {
      let data = assets.get(row.key)
      if (!data && row.key.startsWith('services/')) {
        const item = service.get(row.key.slice(9))?.item
        if (!item) continue
        data = {id: row.key, kind: 'services', item, label: item.targets ? item.name || item.id : item.target}
      }
      if (!data || data.geo || !row.regions?.length) continue
      const candidates = row.regions.map((geo, i) => {
        const pin = {
          ...data,
          id: i ? row.key + '#' + geo.code : row.key,
          geo,
          estimate: row,
          label: data.label + ' · ' + geo.code,
        }
        assets.set(pin.id, pin)
        located.push(pin)
        return pin
      })
      candidates[0].alternates = candidates.slice(1)
    }
  const listeners = new Map(state.plan.listeners.map(l => [l.id, l]))
  const usage = new Map(),
    month = new Date().toISOString().slice(0, 7)
  for (const u of state.usage) {
    if (u.role !== 'entry' || !u.day.startsWith(month)) continue
    let record = usage.get(u.service_id)
    if (!record) {
      record = new Map()
      usage.set(u.service_id, record)
    }
    const count = record.get(u.node_id) || {rx: 0, tx: 0}
    count.rx += u.rx
    count.tx += u.tx
    count.missing ||= u.incomplete
    record.set(u.node_id, count)
  }
  const references = new Map()
  for (const r of state.plan.routes) {
    const ids = new Set()
    for (const branch of [r, ...(r.relay_paths || [])]) {
      for (const id of branch.listener_ids || []) ids.add(id)
      for (const exit of branch.exits || []) {
        for (const id of exit.listener_ids || [exit.listener_id]) ids.add(id)
      }
    }
    for (const id of ids) if (id) references.set(id, (references.get(id) || 0) + 1)
  }
  const model = {assets, located, rows, service, listeners, live, references, usage}
  cache.set(rows, model)
  return model
}

function terms(model, row) {
  if (row.mapTerms) return row.mapTerms
  const s = row.item,
    fields = [
      s.id,
      s.name,
      s.target,
      s.owner,
      s.port || '',
      s.destination_id,
      model.assets.get(key('destinations', s.destination_id))?.label,
      ...(s.targets?.addresses || []),
      ...(s.groups || []),
    ]
  for (const p of row.template?.paths || []) {
    fields.push(p.entry, p.mapping, ...(p.hops || []))
    for (const level of p.hop_candidates || [])
      for (const id of level || []) fields.push(id, model.assets.get(key('nodes', id))?.label)
  }
  for (const route of row.paths) {
    fields.push(route.port, route.endpoint)
    for (const p of [route, ...(route.relay_paths || [])]) {
      fields.push(...(p.via || []))
      for (const exit of p.exits || []) fields.push(exit.node_id, exit.endpoint, ...(exit.via || []))
    }
  }
  row.mapTerms = fields.join(' ').toLowerCase()
  return row.mapTerms
}
export function mapMatches(model, query, sort) {
  const words = query.trim().toLowerCase().split(/\s+/u).filter(Boolean)
  const rows = model.rows.filter(row =>
    words.every(w => row.templateTerms.includes(w) || terms(model, row).includes(w)),
  )
  if (['rx', 'tx', 'total'].includes(sort)) {
    rows.sort((a, b) => (b.stats?.[sort] ?? -1) - (a.stats?.[sort] ?? -1))
  }
  return rows
}

// Only admitted branches count as deployed. An unplanned/disabled row
// can still be selected for editing, but it never contributes a live arc.
export function routeBranches(model, row) {
  if (!row) return []
  const paths = new Map((row.template?.paths || []).map(p => [p.entry, p]))
  const branches = []
  const at = (kind, id) => model.assets.get(key(kind, id))
  for (const r of row.paths) {
    const live = exitReport(row.item, model.live.get(r.entry) || {}, r)
    const config = paths.get(r.entry)
    for (const [leg, path] of [r, ...(r.relay_paths || [])].entries()) {
      const exits = path.exits?.length ? path.exits : [null]
      for (const [branch, e] of exits.entries()) {
        const ids = [...(e?.listener_ids || path.listener_ids || [])]
        if (e?.mapping) ids.splice(1)
        else if (e?.listener_id && ids.length === 1) ids.push(e.listener_id)
        else if (e?.listener_id && ids.length > 1) ids[ids.length - 1] = e.listener_id
        const through = ids.slice(1).map(id => model.listeners.get(id)?.node_id)
        if (e && through.at(-1) === e.node_id) through.pop()
        // Primary and alternate exits of GOST share a chain prefix. Direct
        // branches in plans from older controllers may omit the extra IDs.
        const hops = through.length && through.every(Boolean) ? through : leg ? [] : config?.hops || []
        const chain = [at('nodes', r.entry), ...hops.map(id => at('nodes', id))]
        if (e?.mapping) chain.push(at('mappings', e.mapping))
        else if (e && chain.at(-1)?.item.id !== e.node_id) chain.push(at('nodes', e.node_id))
        if (config?.mapping) chain.push(at('mappings', config.mapping))
        if (row.item.destination_id) chain.push(at('destinations', row.item.destination_id))
        else if (at('services', row.item.id)) chain.push(at('services', row.item.id))
        const recent = live?.branch === branch && (live.relay_path || 0) === leg
        const via = e?.via || (!e ? path.via || [] : [...(path.via || []).slice(0, -1), e.endpoint])
        branches.push({
          r,
          leg,
          branch,
          exit: e,
          chain,
          recent,
          via,
          report: live,
          shared: ids.slice(1).reduce((n, id) => Math.max(n, model.references.get(id) || 0), 0),
        })
      }
    }
  }
  return branches
}

export function projection(model, rows, selected, branches, tracking) {
  const points = new Map(),
    links = new Map()
  const use = p => {
    if (!p?.geo || points.has(p.id)) return
    const colour =
      p.kind !== 'nodes' ? '#56fce0' : !tracking ? '#dae8f8' : p.host?.online ? '#ffffff' : '#ffb45e'
    points.set(p.id, {...p.geo, label: p.label, id: p.id, selected: !!selected, colour})
  }
  let cropped = false
  if (!selected) for (const p of model.located) use(p)
  for (const row of selected ? [selected] : rows) {
    if (row.item.disabled) continue
    for (const b of selected ? branches : routeBranches(model, row)) {
      const candidates = p => (p ? [p, ...(p.alternates || [])] : [])
      // Multiple regional estimates are alternatives, never successive hops.
      let previous = []
      for (const asset of b.chain) {
        const next = candidates(asset)
        next.forEach(use)
        for (const start of previous)
          for (const end of next) {
            if (!start.geo || !end.geo || start.id === end.id) continue
            const k = start.id + '>' + end.id
            if (links.size >= 1000 && !links.has(k)) {
              cropped = true
              break
            }
            const old = links.get(k)
            const reported = b.recent && !start.estimate && !end.estimate
            links.set(k, {
              a: start.id,
              b: end.id,
              selected: !!selected,
              active: !!selected && (reported || old?.active),
            })
          }
        previous = next
      }
    }
    if (cropped) break
  }
  return {points: [...points.values()], links: [...links.values()], cropped}
}
