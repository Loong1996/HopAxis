import {t} from './console-preferences.js'
import {notice} from './ui.js'
import {english} from './i18n-en.js'

Object.assign(english, {
  '启用专用 TCP': 'Enable dedicated TCP',
  '启用 HTTP Upgrade': 'Enable HTTP Upgrade',
  管理监听设置: 'Listener settings',
  修改监听: 'Edit listeners',
  '本机监听 IP': 'Local IP',
  '允许的来源（可选）': 'Allowed sources (optional)',
  '填写 IP 或 CIDR，用逗号分隔。留空允许任意来源尝试认证。':
    'Enter IPs or CIDR ranges separated by commas. Leave blank to allow authentication attempts from any source.',
  '启动参数已固定，请在主机上修改。': 'Pinned by startup options. Change it on the host.',
  '所有网卡都将接受连接。建议指定来源，防火墙和容器端口需另行配置。':
    'All interfaces will accept connections. Restrict sources and configure firewall and container ports separately.',
  高级设置: 'Advanced settings',
  '已核对受影响的节点和中继，允许中断旧连接':
    'I reviewed affected nodes and relays and allow existing connections to be interrupted',
  '监听已更新，节点仍使用原地址，需单独切换。':
    'Listeners updated. Change node endpoints separately when ready.',
  '监听失败，请检查本机地址和端口占用。': 'Unable to listen. Check the local address and port.',
  '默认 mTLS 使用面板端口，无需额外设置。':
    'Default mTLS uses the panel port. No additional setup is needed.',
  'HTTPS Upgrade 复用面板端口。HTTP 和 HTTPS 都使用 SSH 加密的管理流。':
    'HTTPS Upgrade uses the panel port. Both upgrades use an SSH-encrypted control stream.',
  批量设置地址: 'Change multiple endpoints',
  选择要切换的节点: 'Select nodes to switch',
  '连接到控制器的地址，不能填写 0.0.0.0。留空恢复原路径。':
    'Enter a reachable controller address, never 0.0.0.0. Leave blank to restore the original route.',
  连接数: 'Connections',
  收发合计: 'Transferred',
  恢复原管理路径: 'Restore original route',
  '仅供节点接入。切换协议前请确认节点可以访问新地址。':
    'For nodes only. Check reachability before switching.',
  '监听设置已更新，请刷新': 'The listener settings have changed. Refresh to continue.',
})

function parts(b) {
  const address = b.address || ''
  return [
    b.ip ?? (address ? address.slice(0, address.lastIndexOf(':')).replace(/^\[|\]$/g, '') : ''),
    b.port ?? (address ? address.slice(address.lastIndexOf(':') + 1) : ''),
  ]
}
function pack(b) {
  const [ip, port] = parts(b)
  return {
    enabled: !!b.enabled,
    address: ip && port ? (ip.includes(':') ? '[' + ip + ']' : ip) + ':' + port : '',
    allow: (b.allowText ?? (b.allow || []).join(','))
      .trim()
      .split(/[,，\s]+/)
      .filter(Boolean),
  }
}
export function listenerPayload(v) {
  const q = {version: v.version, interrupt: !!v.interrupt}
  for (const key of ['tcp', 'http']) if (!v[key].locked && v[key].edited) q[key] = pack(v[key])
  return q
}
function Binding({kind, b, onChange}) {
  const [ip, port] = parts(b)
  const patch = p => onChange({...b, ...p, edited: true})
  return (
    <div className="sec-binding">
      <label className="check">
        <input
          type="checkbox"
          name={kind + 'Enabled'}
          disabled={b.locked}
          checked={b.enabled}
          onChange={e => patch({enabled: e.target.checked})}
        />
        <span>{kind === 'tcp' ? t('启用专用 TCP') : t('启用 HTTP Upgrade')}</span>
      </label>
      {b.locked && (
        <small>
          {b.address} · {t('启动参数已固定，请在主机上修改。')}
        </small>
      )}
      {b.enabled && !b.locked && (
        <>
          <div className="fields">
            <label className="field">
              <span>{t('本机监听 IP')}</span>
              <input
                name={kind + 'IP'}
                required
                autoComplete="off"
                value={ip}
                onChange={e => patch({ip: e.target.value.trim()})}
              />
            </label>
            <label className="field">
              <span>{t('端口')}</span>
              <input
                type="number"
                name={kind + 'Port'}
                required
                min="1"
                max="65535"
                value={port}
                onChange={e => patch({port: e.target.value})}
              />
            </label>
          </div>
          <label className="field">
            <span>{t('允许的来源（可选）')}</span>
            <input
              name={kind + 'Allow'}
              autoComplete="off"
              placeholder="192.0.2.10, 192.0.2.128/25"
              value={b.allowText ?? (b.allow || []).join(', ')}
              onChange={e => patch({allowText: e.target.value})}
            />
            <small>{t('填写 IP 或 CIDR，用逗号分隔。留空允许任意来源尝试认证。')}</small>
          </label>
          {(ip === '0.0.0.0' || ip === '::') &&
            notice(t('所有网卡都将接受连接。建议指定来源，防火墙和容器端口需另行配置。'), 'warn')}
        </>
      )}
    </div>
  )
}
export function ListenerFields({value: v, onChange}) {
  if (!v) return null
  const editor = kind => (
    <Binding kind={kind} b={v[kind]} onChange={b => onChange({...v, [kind]: b, interrupt: false})} />
  )
  return (
    <>
      <small>
        {t('默认 mTLS 使用面板端口，无需额外设置。')} · {v.panel_port}
      </small>
      {editor('tcp')}
      <details className="fold">
        <summary>{t('高级设置')} · HTTP / HTTPS</summary>
        {editor('http')}
        <small>{t('HTTPS Upgrade 复用面板端口。HTTP 和 HTTPS 都使用 SSH 加密的管理流。')}</small>
      </details>
      {[v.tcp, v.http].some(b => b.active && b.edited) && (
        <label className="check">
          <input
            required
            type="checkbox"
            checked={!!v.interrupt}
            onChange={e => onChange({...v, interrupt: e.target.checked})}
          />
          <span>{t('已核对受影响的节点和中继，允许中断旧连接')}</span>
        </label>
      )}
    </>
  )
}
