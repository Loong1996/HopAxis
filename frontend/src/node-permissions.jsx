import {status, details, button} from './ui.js'
import {nodeGrants} from './install-command.js'

// Order matches localPermissions in internal/node/grants.go. Unknown or old
// reports must never be presented as a denial or a grant.
export const columns = [
  ['support-pack-v1', '需要节点诊断组件'],
  ['updates-v1', '需要正式版或就绪的更新服务'],
  ['nginx-stream-v1', '需要 Nginx Stream 组件'],
  ['wg-managed-v1', '需要专网组件'],
  ['forwardxwg-v1', '检查专网授权与 ForwardxWG 组件'],
  ['mimic-0.7.1', '检查专网授权、组件和专用接口'],
  ['ingress-v1', '检查宿主机服务和防火墙工具'],
  ['nftables', '检查宿主机服务、nft 和 IPv4 转发'],
  ['iptables', '检查宿主机服务、iptables 和 IPv4 转发'],
  ['bbr-write-v1', '检查宿主机服务与内核支持'],
  ['bbr-write-v1', '检查宿主机服务与内核支持'],
]
export const extra = ['安装外置内核', '升级和回退外置内核', '移除外置内核', '管理中继前置']
export const showDriver = d =>
  !/^(?:bbr-|host-net-|node-auth-|upgrade-check-|upgrade-container|mimic-needs-|forwardxwg-needs-)/.test(d)
export function updateLabel(info) {
  if (info.drivers?.includes('docker-updates-v1')) return 'Compose 镜像更新'
  if (info.drivers?.includes('updates-v1')) return '节点程序更新'
  return info.drivers?.some(d => /^node-auth-v1-[01]0[01]{13}$/.test(d)) ? '已在节点关闭' : '更新未就绪'
}
export function permissions(info) {
  const drivers = info.drivers || []
  const record = drivers.find(d => /^node-auth-v1-[01]{15}$/.test(d))
  if (!record) return ''
  const flags = record.slice(-15)
  const rows = [...nodeGrants.map(([, label]) => label), ...extra].map((label, i) => {
    if (flags[i] === '0') return [label, status('已在节点关闭', 'muted')]
    const [tag, check] =
      columns[i] ||
      (i === 14 ? ['management-relay-front-v1', '需要中继组件'] : ['kernels-v1', '需要内核管理组件'])
    if (!drivers.includes(tag))
      return [
        label,
        <>
          {' '}
          {status('已授权', 'warn')} <small data-i18n="">{check}</small>
        </>,
      ]
    const detail =
      i === 1
        ? updateLabel(info)
        : i === 10
          ? '持久化需单独勾选'
          : i >= 11 && i <= 13
            ? '以内核管理页的清单检查为准'
            : ''
    return [
      label,
      <>
        {' '}
        {status('已授权', 'ok')} {detail && <small data-i18n="">{detail}</small>}
      </>,
    ]
  })
  return (
    <details id="node-permissions" className="fold">
      <summary data-i18n="">节点功能授权</summary>
      <p data-i18n="">按最近一次心跳展示。授权后仍需在面板发起操作，执行时会再次检查依赖和本机限制。</p>
      {details(rows)}
      <small data-i18n="">此处为本机授权。管理面板可进一步限制新操作。</small>
      {info.id && button('node-features', '功能开关', 'settings', 'small', info.id)}
    </details>
  )
}
