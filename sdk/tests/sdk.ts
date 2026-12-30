import {strict as assert} from 'node:assert'
import {APIError, Client} from '../typescript/hopaxis.ts'
import type {Carrier, Catalog, FXPLink, FXPV3Transport, NodeSpec, RelayPath, Service, State, TargetPool} from '../typescript/hopaxis.ts'

const origin = process.env.SDK_ORIGIN!
const reader = new Client(origin, process.env.SDK_READ!)
const writer = new Client(origin, process.env.SDK_WRITE!)
const fixture = new Client(process.env.SDK_FIXTURE!, 'fixture')
assert.deepEqual(await fixture.state(), JSON.parse(process.env.SDK_EXPECTED!))
assert.throws(() => new Client('http://localhost', 'key'))
assert.throws(() => reader.endpoints('..'))
const state: State = await reader.state()
assert.equal(state.keys, null)
assert.ok(!('staff' in state))
assert.ok(!('resources' in state.nodes![0]))
assert.ok(!('gost_wg_grants' in state.nodes![0]))
assert.ok(!state.nodes![0].drivers?.some(d => ['plugins-v1', 'bbr-write-v1', 'bbr-tuning-v1'].includes(d)))
const edge: NodeSpec = state.catalog.nodes![0]
assert.equal(edge.limits?.max_ips, 12)
assert.equal(edge.primary_ipv4, '192.0.2.7')
assert.equal(edge.primary_ipv6, '2001:db8::7')
assert.equal(state.catalog.destinations?.[0].location?.longitude, 0)
assert.equal(state.catalog.entry_groups?.[0].id, 'in')
assert.equal(state.catalog.exit_groups?.[0].id, 'out')
const grouped: Catalog = JSON.parse(process.env.SDK_GROUP_CATALOG!)
const groupPlan = (await writer.preview(state.revision, grouped)).plan
const groupEntry = groupPlan.listeners!.find(l => l.node_id === 'edge')!
assert.equal(groupEntry.node_limits?.dynamic?.direction, 'max')
const backup: RelayPath = groupEntry.relay_paths![0]
assert.equal(backup.exits[0].carrier, 'mux-wss')
assert.equal(backup.relay_chain.length, 2)
assert.deepEqual(groupPlan.routes!.find(r => r.entry === 'edge')!.relay_paths![0].exits!.map(e => e.node_id), ['x', 'y'])
const service: Service = state.catalog.services![0]
const targets: TargetPool = state.catalog.services![1].targets!
assert.equal(targets.strategy, 'ip_hash')
assert.deepEqual(service.groups, ['测试', '本地'])
assert.equal(service.destination_id, 'land')
assert.equal(service.limits?.reset_day, 3)
const variant: Catalog = {...state.catalog, services: [
  {id: 'ref', template_id: 'test', destination_id: 'land', port: service.port, restart_token: 'cycle-2'}
]}
const preview = await writer.preview(state.revision, variant)
assert.equal(preview.plan.listeners?.[0].restart_token, 'cycle-2')
assert.equal(preview.plan.routes?.[0].target, '127.0.0.1:1234')
const pooled: Catalog = {...state.catalog, services: [
  {id: 'pool', template_id: 'test', target: targets.addresses[0], targets, port: service.port}
]}
assert.deepEqual((await writer.preview(state.revision, pooled)).plan.listeners?.[0].targets, targets)
const viaExit: Catalog = {
  ...variant,
  nodes: [edge, {id: 'exit', address: '192.0.2.2', pool: '25001'}],
  templates: [{id: 'test', driver: 'fxp-v2udp', protocol: 'udp', paths: [{entry: 'edge', hops: ['exit']}],
    allow: ['127.0.0.1']}]
}
const links = (await writer.preview(state.revision, viaExit)).plan.listeners!
const fxp: FXPLink = links[0].fxp!
assert.deepEqual(fxp, {link_id: links[1].id, protocol: 'udp', endpoint: '192.0.2.2:25001'})
assert.ok(!('key' in links[1].fxp!))
const modes: FXPV3Transport[] = ['tls', 'http', 'ws']
for (const mode of modes) {
  const catalog: Catalog = {...viaExit, templates: [{...viaExit.templates![0], driver: 'fxp-v3',
    protocol: 'both', fxp_v3_transport: mode}]}
  const [entry, exit] = (await writer.preview(state.revision, catalog)).plan.listeners!
  const link: FXPLink = {link_id: exit.id, protocol: 'both'}
  if (mode !== 'tls') link.v3_transport = mode
  assert.deepEqual(exit.fxp, link)
  assert.deepEqual(entry.fxp, {...link, endpoint: '192.0.2.2:25001'})
}
const authored: Catalog = {...viaExit, templates: [{...viaExit.templates![0], driver: 'fxp-v3',
  protocol: 'both', fxp_v3_options: {multiplex: false, server_name: 'peer.example'}}]}
for (const l of (await writer.preview(state.revision, authored)).plan.listeners!) {
  assert.deepEqual(l.fxp?.v3_options, authored.templates![0].fxp_v3_options)
  assert.ok(!('key' in l.fxp!))
}
const carriers: Carrier[] = ['tcp', 'mux-tcp']
for (const carrier of carriers) {
  const catalog: Catalog = {...viaExit,
    nodes: [{...edge, egress_ip: '10.0.0.1'}, {id: 'exit', address: '10.0.0.2', pool: '25001'}],
    templates: [{...viaExit.templates![0], driver: 'gost', wireguard: 'wg-test', carrier}]}
  const [entry, exit] = (await writer.preview(state.revision, catalog)).plan.listeners!
  assert.deepEqual(entry.tunnel, {relay_id: exit.id, protocol: 'udp', endpoint: '10.0.0.2:25001', carrier})
  assert.equal(exit.tunnel?.carrier, carrier)
  assert.equal(exit.wireguard, 'wg-test')
}
await assert.rejects(reader.preview(state.revision, state.catalog), e => e instanceof APIError && e.status === 403)
const p = await writer.preview(state.revision, {...state.catalog, entry_groups: null, exit_groups: null, destinations: null})
assert.equal(p.plan.listeners?.[0].transport?.proxy_send, 'v2')
const job = await writer.apply(p.id)
assert.equal((await reader.job(job.id)).status, 'succeeded')
assert.equal((await writer.apply(p.id)).revision, job.revision)
assert.deepEqual((await reader.endpoints('app')).endpoints, [{entry:'edge', endpoint:process.env.SDK_ENTRY}])
