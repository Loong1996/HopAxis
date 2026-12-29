import { html, $, notice, check } from './ui.js'
import { node } from './state.js'
import { expandedPaths } from './group-paths.js'

const modes = [['tls','TLS（默认）'],['http','HTTP（外层明文）'],['ws','WebSocket 握手（外层明文）']]
const risk = 'HTTP 和 WebSocket 握手不使用外层 TLS，握手信息在链路上可见。仅用于已隔离的可信网络。'
const wsNote = 'WebSocket 升级后传输 FXP 数据，不能连接通用 WebSocket 客户端。'
const plain = mode => mode==='http' || mode==='ws'
const feature = mode => 'fxp-v3-'+mode+'-v1'
const warning = () => notice(html`<span data-i18n>${risk}</span>`,'warn')

export function fxpV3Fields(item) {
  const mode = item.fxp_v3_transport || 'tls'
  return html`<div id="fxp-v3-fields" class="group-routing" hidden>
    <label class="field"><span>FXP V3 的 TCP 连接类型</span>
      <select name="fxp_v3_transport" data-original="${item.fxp_v3_transport||''}" disabled>
        ${modes.map(([key,label])=>html`<option data-i18n value="${key}" ${mode===key?'selected':''}>${label}</option>`)}
      </select>
    </label>
    <div class="fxp-plaintext group-routing" hidden>
      ${warning()}
      <small class="fxp-ws-note" data-i18n hidden>${wsNote}</small>
      ${check('已了解风险，并确认入口与出口均已授权明文外层','fxp_plaintext_ack',false,
        '两端需设置 HOPAXIS_FXP_V3_PLAINTEXT=yes 并重启 Node。')}
    </div>
  </div>`
}

export function updateFXPV3(form) {
  const fields = $('#fxp-v3-fields', form)
  if (!fields) return
  const { driver, protocol, fxp_v3_transport: mode, fxp_plaintext_ack: ack } = form.elements
  mode.disabled = fields.hidden = driver.value!=='fxp-v3' || protocol.value==='udp'
  if (fields.hidden) mode.value = 'tls'
  if (fields.dataset.last !== mode.value) ack.checked = false
  fields.dataset.last = mode.value
  ack.disabled = $('.fxp-plaintext',fields).hidden = !plain(mode.value)
  $('.fxp-ws-note',fields).hidden = mode.value!=='ws'
  ack.required = plain(mode.value)
}

export function readFXPV3(form,data) {
  if (data.get('driver')!=='fxp-v3' || data.get('protocol')==='udp') return undefined
  const mode = data.get('fxp_v3_transport')
  if (mode==='tls') return form.elements.fxp_v3_transport.dataset.original==='tls' ? 'tls' : undefined
  if (!plain(mode)) throw new Error('请选择有效的 FXP V3 连接类型。')
  if (!data.has('fxp_plaintext_ack')) throw new Error('请先确认明文外层风险和两端授权。')
  return mode
}

export function fxpV3Description(protocol, mode) {
  if (protocol==='udp') return 'FXP V3 · UDP 数据报'
  const label = modes.find(([key])=>key===(mode||'tls'))?.[1] || '未知连接类型'
  return 'FXP V3 · TCP '+label+(protocol==='both' ? ' / UDP 数据报' : '')
}

// Include reused exits even when the preview schedules only a new entry.
// A template without any live service must also show its selected mode.
export function fxpV3Preview(template, draft, listeners, involved, nodeName) {
  const descriptions = new Set(), missing = new Set(), exits = new Set()
  let warn = false, ws = false
  function inspect(id, protocol, mode) {
    descriptions.add(fxpV3Description(protocol,mode))
    if (!plain(mode)) return
    warn = true
    ws ||= mode==='ws'
    const peer = node(id)
    if (!peer.online || !peer.drivers?.includes(feature(mode)) || !peer.drivers.includes('fxp-v3')) {
      missing.add(nodeName(id)+' · '+feature(mode))
    }
  }
  if (template?.driver==='fxp-v3') {
    for (const path of expandedPaths(template, draft)) {
      for (const id of [path.entry,...(path.hops||[])]) inspect(id,template.protocol,template.fxp_v3_transport)
    }
  }
  for (const l of listeners) {
    if (l.driver==='fxp-v3' && involved.has(l.id) && l.fxp) {
      inspect(l.node_id,l.fxp.protocol,l.fxp.v3_transport)
      if (l.role==='entry') exits.add(l.fxp.link_id)
    }
  }
  for (const l of listeners) {
    if (l.fxp && exits.has(l.id)) inspect(l.node_id,l.fxp.protocol,l.fxp.v3_transport)
  }
  if (!descriptions.size) return ''
  return html`<div class="group-review">
    ${[...descriptions].map(text=>html`<strong data-i18n>${text}</strong>`)}
    ${warn && warning()}
    ${ws && html`<small data-i18n>${wsNote}</small>`}
    ${missing.size>0 && notice(html`<span data-i18n>下列节点离线或未上报所需能力，请核对两端授权。</span> ${[...missing].join('、')}`,'warn')}
  </div>`
}
