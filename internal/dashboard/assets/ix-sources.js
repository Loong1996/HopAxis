import { $, details, html, notice, stamp } from './ui.js'
import { catalog, name, request, ui } from './state.js'

export function autoSource(node) {
  return node?.address && !node.egress_ip && !node.address.includes(':') && !/^[\d.]+$/.test(node.address)
}

// The controller authorizes each directed hop separately. This helper only
// decides when the explanatory UI is relevant, never what is allowed.
function relevant(template, draft) {
  if (!template || template.wireguard) return false
  const upstream = new Set()
  if (template.policy?.strategy === 'reverse') {
    for (const id of template.policy.exits || []) upstream.add(id)
  } else {
    const paths = [...template.paths || []]
    if (template.entry_group && template.group_path) {
      const group = draft.entry_groups?.find(g => g.id === template.entry_group)
      for (const entry of group?.nodes || []) paths.push({...template.group_path,entry})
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
  return html`<p data-i18n class="mt-inline">中转按上一跳自动放行域名的全部同族 IP 和相邻节点核实的出口。域名解析失败时沿用上次结果。</p>`
}

export function ixDetails(kind,item) {
  if (ui.state.staff || !(kind === 'nodes' ? autoSource(item) : relevant(item, catalog()))) return ''
  return html`<details class="fold" data-ix-details>
    <summary data-i18n>中转来源 · 自动识别</summary>
    <div data-ix-body aria-live="polite"></div>
    <button type="button" class="btn small" data-ix-read data-i18n>刷新识别结果</button>
  </details>`
}

const labels = {
  legacy:'当前使用域名。两端升级到 v2.8.0 后，可额外核验 NAT 出口。',
  no_port:'本次没有可用的核验端口，保留现有来源。',
  probing:'正在核验相邻节点的实际来源。',
  blocked:'等待节点确认，原有白名单仍然有效。',
  offline:'等待相邻节点上线后核验出口。',
  unreachable:'本次未能核验出口，稍后自动重试。',
}
function source(row) {
  const ips = values => html`<span data-i18n-skip>${values.join('、')}</span>`
  const title = id => html`<span data-i18n-skip>${name('nodes', id)}</span>`
  const present = row.dns?.length || row.observed?.length
  const ts = n => n ? html`<small>${stamp(n*1000)}</small>` : ''
  return html`<section class="mt-inline">
    <h3>${title(row.from)} → ${title(row.to)} · ${row.family}</h3>
    ${details([
      ['上游域名', html`<span data-i18n-skip>${row.host}</span>`],
      ...(row.dns?.length ? [['域名地址',html`${ips(row.dns)}<br>${ts(row.dns_at)}`]] : []),
      ...(row.observed?.length ? [['下一跳实测',html`${ips(row.observed)}<br>${ts(row.peer_at)}`]] : []),
      ...(row.reported?.length ? [['网卡上报匹配',ips(row.reported)]] : []),
    ])}
    ${!present && notice('尚未获得可用来源。系统会自动重试，首次确认前不会放行。','warn')}
    ${row.cached && notice('域名解析失败，正在沿用上次成功结果。','warn')}
    ${row.updating && html`<small data-i18n>已发现变更，等待同步。</small>`}
    ${labels[row.issue] && html`<small data-i18n>${labels[row.issue]}</small>`}
  </section>`
}

export function bindIXDetails(kind, id) {
  const root = $('#sheet [data-ix-details]')
  if (!root) return
  const button = $('[data-ix-read]', root), body = $('[data-ix-body]', root)
  const load = async () => {
    if (!root.open || button.disabled) return
    button.disabled = true
    try {
      const key = kind === 'nodes' ? 'node' : 'template'
      const view = await request('/ix-sources?' + key + '=' + encodeURIComponent(id))
      if (!root.isConnected) return
      body.innerHTML = view.revision !== ui.state.revision ? notice('配置已有更新，请刷新后重新查看。','warn') :
        view.items?.length ? html`${view.items.map(source)}` : html`<p data-i18n>选为自管中转的上游后，会自动识别来源。</p>`
    } catch (e) {
      if (root.isConnected) body.innerHTML = notice(e.message, 'bad')
    } finally {
      button.disabled = false
    }
  }
  root.addEventListener('toggle',load)
  button.addEventListener('click',load)
}
