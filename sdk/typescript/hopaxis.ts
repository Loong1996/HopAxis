// Server-side client, Node.js 24+. Use NODE_EXTRA_CA_CERTS for a private CA.
export type Protocol = 'tcp' | 'udp' | 'both'
type Limits = { up_mbps?: number, down_mbps?: number }
type Resource = { id: string, name?: string }
type Group<T> = T[] | null
export type NodeSpec = Resource & Limits & {
  address: string, bind?: string, egress_ip?: string, pool?: string, excluded?: Group<number>,
  nat?: Group<{port: number, external: number}>, interfaces?: Group<string>
}
export type Mapping = Resource & {
  endpoint: string, target: string, protocol: Protocol, confirmed: boolean, sources?: Group<string>
}
export type Template = Resource & {
  driver: 'native' | 'realm' | 'gost' | 'nftables', protocol: Protocol,
  paths: {entry: string, hops?: Group<string>, mapping?: string}[], allow: string[],
  meter?: boolean, transit_meter?: boolean
}
export type Service = Resource & Limits & {
  template_id: string, target: string, owner?: string, port: number, disabled?: boolean, warn_bytes?: number
}
export type Catalog = {
  nodes: Group<NodeSpec>, mappings: Group<Mapping>, templates: Group<Template>, services: Group<Service>
}
export type Job = {
  id: string, revision: number, status: 'pending' | 'rolling_back' | 'failed' | 'succeeded',
  nodes: Group<string>, completed: number, error: string, changes: Group<string>,
  created_at: string, updated_at: string, actor: string
}
export type Plan = {
  changes: Group<string>, order: Group<string>,
  listeners: Group<Limits & { id: string, node_id: string, role: string, port: number, target: string,
    driver: string, allow: Group<string>, protocol: Protocol, bind: string, meter: boolean, service_id: string }>,
  routes: Group<{ entry: string, endpoint: string, via: Group<string>, listener_ids: string[],
    service_id: string, target: string, port: number }>
}
export type Preview = {id: string, plan: Plan}
export type State = {
  version: string, revision: number, catalog: Catalog, plan: Plan, jobs: Group<Job>,
  nodes: Group<{id: string, enrolled: boolean, online: boolean, drivers: Group<string>,
    last_seen: string | null, error: string, revision: number, tx_rate: number, rx_rate: number}>,
  usage: Group<{day: string, node_id: string, service_id: string, listener_id: string,
    role: 'host' | 'entry' | 'transit', rx: number, tx: number, incomplete: boolean}>,
  history: Group<Pick<Job, 'revision' | 'changes' | 'actor' | 'created_at'>>
}
export type Endpoints = {revision: number, service_id: string, endpoints: {entry: string, endpoint: string}[]}

export class APIError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

function id(value: string) {
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(value)) throw Error('Invalid HopAxis ID')
  return value
}

export class Client {
  readonly #base: string
  readonly #token: string
  readonly #timeout: number
  constructor(origin: string, token: string, timeoutMs = 15000) {
    const u = new URL(origin)
    if (u.protocol !== 'https:' || u.pathname !== '/' || u.search || u.hash || u.username || u.password ||
      /[\s\\]/.test(origin)) throw Error('Expected an HTTPS origin')
    if (!/^[a-zA-Z0-9_-]+$/.test(token)) throw Error('Invalid API key')
    this.#base = u.origin + '/api/v2/'
    this.#token = token
    this.#timeout = timeoutMs
  }

  async #request<T>(path: string, body?: object): Promise<T> {
    const response = await fetch(this.#base + path, {
      method: body ? 'POST' : 'GET', redirect: 'error', signal: AbortSignal.timeout(this.#timeout),
      headers: {Authorization: 'Bearer ' + this.#token, 'Content-Type': 'application/json'},
      body: body ? JSON.stringify(body) : undefined
    })
    const data = await response.json().catch(() => null)
    if (!data || response.status !== 200) {
      throw new APIError(response.status, data?.error ?? 'Invalid HopAxis response')
    }
    return data as T
  }
  state() { return this.#request<State>('state') }
  preview(revision: number, catalog: Catalog) {
    if (![catalog.nodes, catalog.mappings, catalog.templates, catalog.services].every(x => x === null || Array.isArray(x))) {
      throw Error('Full catalog required')
    }
    return this.#request<Preview>('plans', {revision, catalog})
  }
  async apply(plan: string) {
    return (await this.#request<{job: Job}>('plans/' + id(plan) + '/apply', {})).job
  }
  job(job: string) { return this.#request<Job>('jobs/' + id(job)) }
  cancel(job: string) { return this.#request<{ok:true}>('jobs/' + id(job) + '/cancel', {}) }
  rollbackPreview(revision: number) { return this.#request<Preview>('history/' + id(String(revision)) + '/preview', {}) }
  endpoints(service: string) { return this.#request<Endpoints>('services/' + id(service) + '/endpoints') }
}
