import {$, notice, check, input, select} from './ui.js'
import {node} from './state.js'
import {expandedPaths} from './group-paths.js'

const modes = [
  ['tls', 'TLS（默认）'],
  ['http', 'HTTP（外层明文）'],
  ['ws', 'WebSocket 握手（外层明文）'],
]
const risk = 'HTTP 和 WebSocket 握手不使用外层 TLS，握手信息在链路上可见。仅用于已隔离的可信网络。'
const wsNote = 'WebSocket 升级后传输 FXP 数据，不能连接通用 WebSocket 客户端。'
const plain = mode => mode === 'http' || mode === 'ws'
const feature = mode => 'fxp-v3-' + mode + '-v1'
const warning = () => notice(<span data-i18n="">{risk}</span>, 'warn')

export function fxpV3Fields(item) {
  const mode = item.fxp_v3_transport || 'tls'
  const options = item.fxp_v3_options || {}
  return (
    <div id="fxp-v3-fields" className="group-routing" hidden>
      <label className="field">
        <span>FXP V3 的 TCP 连接类型</span>
        <select
          name="fxp_v3_transport"
          defaultValue={mode}
          data-original={item.fxp_v3_transport || ''}
          disabled
        >
          {modes.map(([key, label]) => (
            <option key={key} data-i18n="" value={key ?? ''}>
              {label}
            </option>
          ))}
        </select>
      </label>
      <details className="fold" open={!!item.fxp_v3_options}>
        <summary>FXP V3 连接参数</summary>
        <small>可选。仅用于已授权的服务端。参数随线路目录保存，请勿填写密钥。</small>
        <fieldset id="fxp-v3-options" disabled>
          <div className="fields">
            {input('请求 Host', 'v3_host', options.host || '', {
              maxLength: '260',
              spellCheck: 'false',
              placeholder: 'edge.example.org',
            })}
            {input('请求路径', 'v3_path', options.path || '', {
              maxLength: '4096',
              spellCheck: 'false',
              placeholder: '/service',
            })}
            {input('客户端标识', 'v3_user_agent', options.user_agent || '', {
              maxLength: '512',
              spellCheck: 'false',
              placeholder: 'HopAxis',
            })}
            {input('TLS 服务名', 'v3_server_name', options.server_name || '', {
              maxLength: '253',
              spellCheck: 'false',
              placeholder: 'edge.example.org',
            })}
            {select(
              '连接复用',
              'v3_multiplex',
              [
                ['', '运行时默认'],
                ['yes', '启用'],
                ['no', '关闭'],
              ],
              options.multiplex == null ? '' : options.multiplex ? 'yes' : 'no',
            )}
          </div>
        </fieldset>
      </details>
      <div className="fxp-plaintext group-routing" hidden>
        {warning()}
        <small className="fxp-ws-note" data-i18n="" hidden>
          {wsNote}
        </small>
        {check(
          '已了解风险，并确认入口与出口均已授权明文外层',
          'fxp_plaintext_ack',
          false,
          '请先核对两端的 FXP 版本和功能开关，仅在可信隔离网络中使用。',
        )}
      </div>
    </div>
  )
}

export function updateFXPV3(form) {
  const fields = $('#fxp-v3-fields', form)
  if (!fields) return
  const {driver, protocol, fxp_v3_transport: mode, fxp_plaintext_ack: ack} = form.elements
  mode.disabled = fields.hidden = driver.value !== 'fxp-v3' || protocol.value === 'udp'
  if (fields.hidden) mode.value = 'tls'
  if (fields.dataset.last !== mode.value) ack.checked = false
  fields.dataset.last = mode.value
  ack.disabled = $('.fxp-plaintext', fields).hidden = !plain(mode.value)
  $('.fxp-ws-note', fields).hidden = mode.value !== 'ws'
  ack.required = plain(mode.value)
  $('#fxp-v3-options', fields).disabled = fields.hidden
  const server = form.elements.v3_server_name
  server.disabled = server.closest('label').hidden = plain(mode.value)
  for (const key of ['v3_path', 'v3_host', 'v3_user_agent']) {
    const el = form.elements[key]
    el.disabled = el.closest('label').hidden = !plain(mode.value)
  }
}

export function readFXPOptions(d) {
  if (d.get('driver') !== 'fxp-v3' || d.get('protocol') === 'udp') return
  const options = {}
  for (const key of ['host', 'path', 'server_name', 'user_agent']) {
    const v = String(d.get('v3_' + key) || '').trim()
    if (v) options[key] = v
  }
  if (d.get('v3_multiplex')) options.multiplex = d.get('v3_multiplex') === 'yes'
  return Object.keys(options).length ? options : undefined
}

export function readFXPV3(form, data) {
  if (data.get('driver') !== 'fxp-v3' || data.get('protocol') === 'udp') return undefined
  const mode = data.get('fxp_v3_transport')
  if (mode === 'tls') return form.elements.fxp_v3_transport.dataset.original === 'tls' ? 'tls' : undefined
  if (!plain(mode)) throw new Error('请选择有效的 FXP V3 连接类型。')
  if (!data.has('fxp_plaintext_ack')) throw new Error('请先确认明文外层风险和两端授权。')
  return mode
}

export function fxpV3Description(protocol, mode) {
  if (protocol === 'udp') return 'FXP V3 · UDP 数据报'
  const label = modes.find(([key]) => key === (mode || 'tls'))?.[1] || '未知连接类型'
  return 'FXP V3 · TCP ' + label + (protocol === 'both' ? ' / UDP 数据报' : '')
}

// Include reused exits even when the preview schedules only a new entry.
// A template without any live service must also show its selected mode.
export function fxpV3Preview(template, draft, listeners, involved, nodeName) {
  const descriptions = new Set(),
    missing = new Set(),
    exits = new Set()
  let warn = false,
    ws = false
  function inspect(id, protocol, mode) {
    descriptions.add(fxpV3Description(protocol, mode))
    if (!plain(mode)) return
    warn = true
    ws ||= mode === 'ws'
    const peer = node(id)
    if (!peer.online || !peer.drivers?.includes(feature(mode)) || !peer.drivers.includes('fxp-v3')) {
      missing.add(nodeName(id) + ' · ' + feature(mode))
    }
  }
  if (template?.driver === 'fxp-v3') {
    for (const path of expandedPaths(template, draft)) {
      for (const id of [path.entry, ...(path.hops || [])])
        inspect(id, template.protocol, template.fxp_v3_transport)
    }
  }
  for (const l of listeners) {
    if (l.driver === 'fxp-v3' && involved.has(l.id) && l.fxp) {
      if (l.fxp.v3_options && !node(l.node_id)?.drivers?.includes('fxp-v3-options-v1'))
        missing.add(nodeName(l.node_id) + ' · fxp-v3-options-v1')
      inspect(l.node_id, l.fxp.protocol, l.fxp.v3_transport)
      if (l.role === 'entry') exits.add(l.fxp.link_id)
    }
  }
  for (const l of listeners) {
    if (l.fxp && exits.has(l.id)) inspect(l.node_id, l.fxp.protocol, l.fxp.v3_transport)
  }
  if (!descriptions.size) return ''
  return (
    <div className="group-review">
      {[...descriptions].map((text, index) => (
        <strong key={index} data-i18n="">
          {text}
        </strong>
      ))}
      {warn && warning()}
      {ws && <small data-i18n="">{wsNote}</small>}
      {missing.size > 0 &&
        notice(
          <>
            {' '}
            <span data-i18n="">下列节点离线或未上报所需能力，请核对两端授权。</span> {[...missing].join('、')}
          </>,
          'warn',
        )}
    </div>
  )
}
