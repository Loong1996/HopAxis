import {mountRegion} from './react-root.js'
import {$, button, details, notice, stamp} from './ui.js'
import {catalog, name, node, request, ui} from './state.js'

export function autoSource(node) {
  return node?.address && !node.egress_ip
}

// The controller authorizes each directed hop separately. This helper only
// decides when the explanatory UI is relevant, never what is allowed.
function relevant(template, draft) {
  if (!template || template.wireguard) return false
  const upstream = new Set()
  if (template.policy?.strategy === 'reverse') {
    for (const id of template.policy.exits || []) upstream.add(id)
  } else {
    const paths = [...(template.paths || [])]
    if (template.entry_group && template.group_path) {
      const group = draft.entry_groups?.find(g => g.id === template.entry_group)
      for (const entry of group?.nodes || []) paths.push({...template.group_path, entry})
    }
    for (const p of paths) {
      const n = (p.hops || []).length
      const exits = !!(template.policy || template.exit_group)
      if (n || exits) upstream.add(p.entry)
      for (let i = 0; i < n - (exits ? 0 : 1); i++) {
        upstream.add(p.hops[i])
        for (const id of p.hop_candidates?.[i] || []) upstream.add(id)
      }
    }
  }
  return draft.nodes?.some(n => upstream.has(n.id) && autoSource(n))
}

export function ixPreview(template, draft) {
  if (!relevant(template, draft)) return ''
  const missing = new Set()
  const paths = [...(template.paths || [])]
  if (template.entry_group && template.group_path) {
    for (const entry of draft.entry_groups?.find(g => g.id === template.entry_group)?.nodes || [])
      paths.push({...template.group_path, entry})
  }
  const exits = template.exit_group
    ? draft.exit_groups?.find(g => g.id === template.exit_group)?.nodes
    : template.policy?.exits
  const auto = new Set(draft.nodes.filter(autoSource).map(n => n.id))
  const check = (a, b) => {
    if (!auto.has(a)) return
    for (const id of [a, b]) {
      const st = node(id)
      if (st.online && !st.drivers?.includes('ix-source-v1')) missing.add(id)
    }
  }
  for (const p of paths) {
    if (template.policy?.strategy === 'reverse') {
      for (const x of exits || []) check(x, p.entry)
      continue
    }
    let prev = [p.entry]
    for (const [i, id] of (p.hops || []).entries()) {
      const next = [id, ...(p.hop_candidates?.[i] || [])]
      for (const a of prev) for (const b of next) check(a, b)
      prev = next
    }
    for (const a of prev) for (const b of exits || []) check(a, b)
  }
  return (
    <>
      {' '}
      <p data-i18n="" className="mt-inline">
        中转按上一跳自动放行域名的全部同族 IP 和相邻节点核实的出口。域名解析失败时沿用上次结果。
      </p>
      {!ui.state.staff && missing.size > 0 && ixUpgrade([...missing])}
    </>
  )
}

export function ixDetails(kind, item) {
  if (ui.state.staff || !(kind === 'nodes' ? autoSource(item) : relevant(item, catalog()))) return ''
  return (
    <details className="fold" data-ix-details="">
      <summary data-i18n="">中转来源 · 自动识别</summary>
      <div data-ix-body="" aria-live="polite"></div>
      <button type="button" className="btn small" data-ix-read="" data-i18n="">
        刷新识别结果
      </button>
    </details>
  )
}

export function ixUpgrade(ids) {
  return (
    <div className="mt-inline">
      {notice('下列节点不支持出口核验。使用 NAT 时可能无法转发，请先升级。', 'warn')}
      {ids.map(id => (
        <div key={id} className="actions">
          <strong data-i18n-skip="">
            {name('nodes', id)}
            {' · '}
            {node(id).version || '—'}
          </strong>
          {button('ix-upgrade', '升级节点', 'tools', 'small', id)}
        </div>
      ))}
    </div>
  )
}
const labels = {
  legacy: '两端均需支持核验，目前只沿用已有来源。',
  no_port: '本次没有可用的核验端口，保留现有来源。',
  probing: '正在核验相邻节点的实际来源。',
  blocked: '等待节点确认，原有白名单仍然有效。',
  offline: '等待相邻节点上线后核验出口。',
  unreachable: '本次未能核验出口，稍后自动重试。',
}
export function ixSource(row) {
  const ips = values => <span data-i18n-skip="">{values.join('、')}</span>
  const title = id => <span data-i18n-skip="">{name('nodes', id)}</span>
  const present = row.dns?.length || row.observed?.length
  const ts = n => (n ? <small>{stamp(n * 1000)}</small> : '')
  return (
    <section className="mt-inline">
      <h3>
        {title(row.from)}
        {' → '}
        {title(row.to)}
        {' · '}
        {row.family}
      </h3>
      {details([
        [row.literal ? '上游 IP' : '上游域名', <span data-i18n-skip="">{row.host}</span>],
        ...(row.dns?.length
          ? [
              [
                '域名地址',
                <>
                  {' '}
                  {ips(row.dns)}
                  <br />
                  {ts(row.dns_at)}
                </>,
              ],
            ]
          : []),
        ...(row.observed?.length
          ? [
              [
                '下一跳实测',
                <>
                  {' '}
                  {ips(row.observed)}
                  <br />
                  {ts(row.peer_at)}
                </>,
              ],
            ]
          : []),
        ...(row.reported?.length ? [['网卡上报匹配', ips(row.reported)]] : []),
      ])}
      {(row.checks || []).map((c, index) => (
        <div key={index} className="mt-inline">
          <b>{c.network.toUpperCase()}</b>{' '}
          {c.port ? (
            <code>
              {c.port}
              {' → '}
              {c.external}
            </code>
          ) : (
            '—'
          )}
          {(c.samples || []).map((i, index) => (
            <div key={index} data-i18n-skip="">
              {i.ip}
              {' · '}
              {stamp(i.at * 1000)}
            </div>
          ))}
          {c.issue && c.issue !== row.issue && labels[c.issue] && notice(labels[c.issue], 'warn')}
          {c.next && (
            <small>
              <span data-i18n="">计划核验</span>
              {' · '}
              {stamp(c.next * 1000)}
            </small>
          )}
        </div>
      ))}
      {row.missing?.length && ixUpgrade(row.missing)}
      {!present && !row.literal && notice('尚未获得可用来源。系统会自动重试，首次确认前不会放行。', 'warn')}
      {row.cached && notice('域名解析失败，正在沿用上次成功结果。', 'warn')}
      {row.updating && <small data-i18n="">已发现变更，等待同步。</small>}
      {labels[row.issue] && <small data-i18n="">{labels[row.issue]}</small>}
      {row.key && (
        <>
          {' '}
          <button className="btn small" type="button" data-ix-check={row.key ?? ''} data-i18n="">
            立即重新核验
          </button>
          <span aria-live="polite"></span>
        </>
      )}
    </section>
  )
}

export function bindIXDetails(kind, id) {
  const root = $('#sheet [data-ix-details]')
  if (!root) return
  const button = $('[data-ix-read]', root),
    body = $('[data-ix-body]', root)
  const load = async () => {
    if (!root.open || button.disabled) return
    button.disabled = true
    try {
      const key = kind === 'nodes' ? 'node' : 'template'
      const view = await request('/ix-sources?' + key + '=' + encodeURIComponent(id))
      if (!root.isConnected) return
      mountRegion(
        body,
        view.revision !== ui.state.revision ? (
          notice('配置已有更新，请刷新后重新查看。', 'warn')
        ) : view.items?.length ? (
          view.items.map(ixSource)
        ) : (
          <p data-i18n="">选为自管中转的上游后，会自动识别来源。</p>
        ),
      )
    } catch (e) {
      if (root.isConnected) mountRegion(body, notice(e.message, 'bad'))
    } finally {
      button.disabled = false
    }
  }
  bindIXRetry(root, ui.state.revision)
  root.addEventListener('toggle', load)
  button.addEventListener('click', load)
}

export function bindIXRetry(root, revision) {
  root.addEventListener('click', async e => {
    const btn = e.target.closest('[data-ix-check]')
    if (!btn || btn.disabled) return
    const status = btn.nextElementSibling
    btn.disabled = true
    try {
      await request('/ix-sources/check', {key: btn.dataset.ixCheck, revision})
      mountRegion(status, <small data-i18n="">已申请核验，稍后刷新查看回执。</small>)
    } catch (err) {
      status.textContent = err.message
    } finally {
      btn.disabled = false
    }
  })
}
