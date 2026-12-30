import {html, input} from './ui.js'

export function wireguardFields(item) {
  return html`<details class="fold" ${item.wireguard ? 'open' : ''}>
    <summary>WireGuard 私网</summary>
    ${input('节点上的配置名','wireguard',item.wireguard || '',html`maxlength="63" autocomplete="off" placeholder="留空不启用"`,'请填写各节点上的同名配置。密钥只保存在节点本机。')}
    <p>内置转发可直达授权的私网 IP。GOST 可让多个入口共用中转，也可启用多出口并为各入口添加固定中转。</p>
    <small>逐节点授权相邻对端的私网 IP 和端口，包含备用出口。无法连接时不会改走公网。反向回连限一个入口与一个出口。</small>
  </details>`
}

export function readWireguard(data) {
  const value = String(data.get('wireguard') || '').trim()
  if (!value) return undefined
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$/.test(value)) {
    throw new Error('配置名仅允许英文字母、数字、点、下划线和横线，首位须为字母或数字。')
  }
  const driver = data.get('driver')
  const strategy = data.get('policy_strategy')
  if (!['native','gost'].includes(driver)) throw new Error('WireGuard 仅支持内置直转或 GOST 隧道。')
  if (strategy && (driver !== 'gost' || !['round_robin','failover','latency','random','ip_hash','reverse'].includes(strategy))) {
    throw new Error('WireGuard 反向承载或多出口需使用 GOST。')
  }
  return value
}
