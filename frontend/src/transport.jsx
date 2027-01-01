import {input, select, list} from './ui.js'

export function transportFields(item) {
  const t = item.transport || {}
  return (
    <details className="fold">
      <summary>TCP 透传与加密</summary>
      <p>仅用于 TCP。接收 PROXY 时先核对可信代理，再按允许来源核对代理声明的客户端 IP。</p>
      {input(
        '可信 PROXY 上游 IP 或 CIDR',
        'ha_proxy_trusted',
        (t.proxy_trusted || []).join(', '),
        {placeholder: '192.0.2.12, 2001:db8::1'},
        '填写即开启，必须由这些代理发送有效的 v1 或 v2 头。留空关闭。',
      )}
      {select(
        '向落地传递真实 IP',
        'ha_proxy_send',
        [
          ['', '关闭'],
          ['v1', 'PROXY v1'],
          ['v2', 'PROXY v2'],
        ],
        t.proxy_send || '',
      )}
      {input(
        '目标 TLS 证书校验名',
        'ha_tls_name',
        t.tls_server_name || '',
        {placeholder: 'backend.example.com', maxLength: '253'},
        '填写时由入口为目标建立受信任的 TLS 连接。留空使用普通 TCP。',
      )}
      {input(
        '目标 WSS 路径',
        'ha_ws_path',
        t.websocket_path || '',
        {placeholder: '/stream', maxLength: '512'},
        '填写时使用 WSS 二进制流，必须填写 TLS 校验名。开启透传时，落地应用需在解密且解除封装后解析 PROXY 头。',
      )}
      <label className="check">
        <input type="checkbox" name="ha_fastopen" defaultChecked={!!t.fast_open} />
        <span>
          入口 TCP Fast Open<small>要求 Linux 已启用服务器端支持，仅用于支持早期数据重放防护的服务。</small>
        </span>
      </label>
    </details>
  )
}

export function readTransport(data) {
  const get = key => String(data.get(key) || '').trim()
  const trusted = list(get('ha_proxy_trusted'))
  const t = {}
  if (trusted.length) {
    t.proxy_receive = true
    t.proxy_trusted = trusted
  }
  if (get('ha_proxy_send')) t.proxy_send = get('ha_proxy_send')
  if (get('ha_tls_name')) t.tls_server_name = get('ha_tls_name')
  if (get('ha_ws_path')) t.websocket_path = get('ha_ws_path')
  if (data.has('ha_fastopen')) t.fast_open = true
  if (!Object.keys(t).length) return undefined
  if (data.get('protocol') !== 'tcp' || ['nftables', 'iptables'].includes(data.get('driver')))
    throw new Error('TCP 透传与加密选项需要选择非 NAT 的 TCP 转发。')
  return t
}
