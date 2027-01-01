import {mountRegion} from './react-root.js'
import {select, input, check, $, $$} from './ui.js'
import {catalog} from './state.js'
import {groupByID, nodeLabel} from './group-paths.js'

const strategies = [
  ['', '固定路径（默认）'],
  ['failover', '主备 · 连接失败后尝试下一个出口'],
  ['round_robin', '轮询 · 按新连接分配'],
  ['latency', '低延迟 · 按近期建连耗时优选'],
  ['random', '随机 · 每个新会话独立选择出口'],
  ['ip_hash', '来源 IP 哈希 · 同一来源优先使用相同出口'],
  ['reverse', '反向 · 出口主动连接入口'],
]

// Numbered native selects keep priority explicit, including on touch devices.
// Only an explicit strategy changes forwarding. Hidden fields are never active.
export function policyFields(item) {
  const policy = item.policy || {}
  const groups = catalog().exit_groups || []
  const choices = [['', '不使用'], ...catalog().nodes.map(n => [n.id, n.name || n.id])]
  const selects = Array.from({length: Math.min(8, choices.length - 1)}, (_, i) =>
    select('出口 ' + (i + 1), 'policy_exit', choices, policy.exits?.[i] || ''),
  )
  return (
    <details className="fold" open={!!(policy.strategy || item.exit_group)}>
      <summary>多出口与反向隧道</summary>
      <p>
        GOST
        多出口可在每个入口前往出口的路径中增加固定或备选中转。反向回连请保留空中转，两种策略都不能使用商家映射。
      </p>
      {select('出口策略', 'policy_strategy', strategies, policy.strategy || '')}
      {groups.length > 0 &&
        select(
          '出口组',
          'exit_group',
          [['', '手动选择出口'], ...groups.map(g => [g.id, g.name + ' · ' + g.nodes.length + ' 个出口'])],
          item.exit_group || '',
        )}
      <fieldset className="fields reverse-settings" hidden disabled>
        {check(
          '内网发布',
          'publish_private',
          policy.publish_private,
          '只允许填写该出口可达的私网或回环 IP。回连不需要在出口开放业务端口。',
        )}
        {input(
          '入口回连地址',
          'reverse_address',
          policy.reverse_address || '',
          {placeholder: '自动使用入口地址'},
          '仅单入口可指定。WireGuard 使用已授权的入口私网 IP。',
        )}
        {input(
          '回连承载端口',
          'reverse_port',
          policy.reverse_port || '',
          {type: 'number', min: '1', max: '65535', placeholder: '自动分配'},
          '与客户入口端口独立，每条反向线路独占一个承载端口。',
        )}
      </fieldset>
      <div className="group-exits" hidden></div>
      <fieldset className="fields group-manual-exits">{selects}</fieldset>
      <small>
        多出口按顺序选 2–8 个节点，均连接同一落地。故障时只对新连接或新 UDP
        会话重选。反向隧道可选多个入口和同一个出口，各入口端口池需要额外的 TCP 承载端口，允许出口的实际来源
        IP。
      </small>
    </details>
  )
}

export function updatePolicy(form) {
  const group = groupByID('exit_groups', form.elements.exit_group?.value)
  const reverse = $('.reverse-settings', form)
  if (reverse) reverse.hidden = reverse.disabled = form.elements.policy_strategy.value !== 'reverse'
  const manual = $('.group-manual-exits', form)
  const info = $('.group-exits', form)
  manual.hidden = manual.disabled = !!group
  info.hidden = !group
  if (group) {
    // Detaching retains this group's ordered members as manual exits.
    $$('[name=policy_exit]', manual).forEach((el, i) => {
      el.value = group.nodes[i] || ''
    })
    mountRegion(
      info,
      <>
        {' '}
        <strong>{group.nodes.map(nodeLabel).join(' → ')}</strong>
        <small>
          {form.elements.policy_strategy.value
            ? '按组内顺序使用，解除引用后保留为手动出口。'
            : '请明确选择出口策略。'}
        </small>
      </>,
    )
  }
}

export function readPolicy(data) {
  const strategy = data.get('policy_strategy')
  const id = data.get('exit_group')
  const group = groupByID('exit_groups', id)
  if (id && !strategy) throw new Error('引用出口组前请明确选择出口策略，或解除出口组引用。')
  if (!strategy) return undefined
  const driver = data.get('driver')
  if (
    strategy === 'reverse'
      ? !['gost', 'fxp-v2udp'].includes(driver)
      : !['gost', 'fxp-v1', 'fxp-v2udp', 'fxp-v3'].includes(driver) &&
        !(driver === 'nginx' && data.get('stream_profile'))
  )
    throw new Error('正向多出口请选择 GOST、FXP 或受管 Nginx Stream，反向回连请选择 GOST 或 FXP V2 UDP。')
  const exits = group?.nodes.slice() || data.getAll('policy_exit').filter(Boolean)
  if (new Set(exits).size !== exits.length) throw new Error('请勿重复选择同一个出口。')
  if (strategy === 'reverse' ? exits.length !== 1 : exits.length < 2 || exits.length > 8) {
    throw new Error(strategy === 'reverse' ? '反向隧道需要指定一个出口。' : '请选择 2 至 8 个不同的出口。')
  }
  const value = {strategy, exits}
  if (strategy === 'reverse') {
    if (data.has('publish_private')) value.publish_private = true
    if (data.get('reverse_address')?.trim()) value.reverse_address = data.get('reverse_address').trim()
    if (data.get('reverse_port')) value.reverse_port = Number(data.get('reverse_port'))
  }
  return value
}
