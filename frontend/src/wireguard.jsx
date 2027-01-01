import {input} from './ui.js'

export function wireguardFields(item) {
  return (
    <details className="fold" open={!!item.wireguard}>
      <summary>WireGuard 私网</summary>
      {input(
        '节点上的配置名',
        'wireguard',
        item.wireguard || '',
        {maxLength: '63', autoComplete: 'off', placeholder: '留空不启用'},
        '请填写各节点上的同名配置。密钥只保存在节点本机。',
      )}
      <p>
        内置转发可直达授权的私网 IP。GOST 和 FXP
        可按入口配置固定中转和多个出口。双端及中间节点需要逐跳私网授权。
      </p>
      <small>
        逐节点授权相邻对端的私网 IP
        和端口，包含备用出口。无法连接时不会改走公网。反向回连限一个入口与一个出口。
      </small>
    </details>
  )
}

export function readWireguard(data) {
  const value = String(data.get('wireguard') || '').trim()
  if (!value) return undefined
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$/.test(value)) {
    throw new Error('配置名仅允许英文字母、数字、点、下划线和横线，首位须为字母或数字。')
  }
  const driver = data.get('driver')
  const strategy = data.get('policy_strategy')
  if (!['native', 'gost', 'fxp-v1', 'fxp-v2udp', 'fxp-v3'].includes(driver))
    throw new Error('WireGuard 仅支持内置直转、GOST 或 FXP 隧道。')
  if (
    strategy &&
    (driver === 'native' ||
      (strategy === 'reverse' && !['gost', 'fxp-v2udp'].includes(driver)) ||
      !['round_robin', 'failover', 'latency', 'random', 'ip_hash', 'reverse'].includes(strategy))
  ) {
    throw new Error('WireGuard 多出口支持 GOST 和 FXP，反向连接支持 GOST 和 FXP V2 UDP。')
  }
  return value
}
