import {mountRegion} from './react-root.js'
import {select, input, check, $, $$} from './ui.js'
import {catalog, vendorInventory} from './state.js'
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
  const choices = [
    ['', '不使用'],
    ...[...catalog().nodes, ...vendorInventory().pools].map(n => [n.id, n.name || n.id]),
  ]
  const selects = Array.from({length: Math.min(8, choices.length - 1)}, (_, i) =>
    select('出口 ' + (i + 1), 'policy_exit', choices, policy.exits?.[i] || ''),
  )
  return (
    <details className="fold" open={!!(policy.strategy || item.exit_group)}>
      <summary>多出口与反向隧道</summary>
      <p className="other-policy-info">
        GOST
        多出口可在每个入口前往出口的路径中增加固定或备选中转。反向回连请保留空中转，两种策略都不能使用商家映射。
      </p>
      {select('出口策略', 'policy_strategy', strategies, policy.strategy || '')}
      <fieldset className="native-exit-options" hidden disabled>
        <small data-i18n>
          前置直连 2–8 个 IX，共用一个落地，不加 TLS。自管 IX 支持 UDP 核验和 TCP 落地探测。商家池只能判断 TCP
          接入失败，无法检测 UDP 静默丢包。
        </small>
        <div className="fields">
          {input('单出口超时（毫秒）', 'native_timeout', policy.dial_timeout_ms || 2000, {
            type: 'number',
            min: '100',
            max: '10000',
            required: true,
          })}
          {input('故障后降低优先级（秒）', 'native_retry', policy.retry_seconds || 5, {
            type: 'number',
            min: '1',
            max: '3600',
            required: true,
          })}
        </div>
        <div className="native-probe" onInput={e => updateNativeCounts(e.target.form)}>
          {input(
            '出口到落地的 TCP 检查间隔（秒）',
            'native_probe',
            policy.probe_seconds || '',
            {type: 'number', min: '5', max: '3600', placeholder: '可选'},
            '留空不探测。启用后自管 IX 定时连接落地，只影响新 TCP 连接。',
          )}
        </div>
        <fieldset className="native-probe-counts fields" hidden disabled>
          {input('连续失败次数', 'native_failures', policy.probe_failures || 2, {
            type: 'number',
            min: '1',
            max: '10',
            required: true,
          })}
          {input('连续恢复次数', 'native_successes', policy.probe_successes || 1, {
            type: 'number',
            min: '1',
            max: '10',
            required: true,
          })}
        </fieldset>
        <div className="native-failback">
          {check(
            '首选恢复后自动回切',
            'native_failback',
            !policy.no_failback,
            '关闭后继续使用当前可用出口。只对新连接和新 UDP 会话生效。',
          )}
        </div>
        <small data-i18n>请在「节点调度额度」中分别设置每台 IX 的流量阈值。所有出口退出时拒绝新会话。</small>
      </fieldset>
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

function updateNativeCounts(form) {
  const counts = $('.native-probe-counts', form)
  const probe = form.elements.native_probe
  counts.disabled = counts.hidden = probe.disabled || !probe.value
}

export function updatePolicy(form) {
  const group = groupByID('exit_groups', form.elements.exit_group?.value)
  const driver = form.elements.driver.value
  const strategy = form.elements.policy_strategy.value
  const native = $('.native-exit-options', form)
  native.hidden = native.disabled = driver !== 'native' || !strategy || strategy === 'reverse'
  const udpOnly = form.elements.protocol.value === 'udp'
  $('.native-probe', form).hidden = udpOnly
  form.elements.native_probe.disabled = udpOnly
  updateNativeCounts(form)
  $('.native-failback', form).hidden = strategy !== 'failover'
  $('.other-policy-info', form).hidden = driver === 'native'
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
      : !['native', 'gost', 'fxp-v1', 'fxp-v2udp', 'fxp-v3'].includes(driver) &&
        !(driver === 'nginx' && data.get('stream_profile'))
  )
    throw new Error(
      '正向多出口请选择内置转发、GOST、FXP 或受管 Nginx Stream，反向回连请选择 GOST 或 FXP V2 UDP。',
    )
  const exits = group?.nodes.slice() || data.getAll('policy_exit').filter(Boolean)
  if (driver !== 'native' && exits.some(x => x.startsWith('@')))
    throw new Error('商家端口池仅支持内置正向多出口。')
  if (new Set(exits).size !== exits.length) throw new Error('请勿重复选择同一个出口。')
  if (strategy === 'reverse' ? exits.length !== 1 : exits.length < 2 || exits.length > 8) {
    throw new Error(strategy === 'reverse' ? '反向隧道需要指定一个出口。' : '请选择 2 至 8 个不同的出口。')
  }
  const value = {strategy, exits}
  if (driver === 'native') {
    if (data.get('native_probe')) {
      value.probe_seconds = Number(data.get('native_probe'))
      value.probe_failures = Number(data.get('native_failures')) || 2
      value.probe_successes = Number(data.get('native_successes')) || 1
    }
    value.retry_seconds = Number(data.get('native_retry'))
    value.dial_timeout_ms = Number(data.get('native_timeout'))
    if (strategy === 'failover' && !data.has('native_failback')) value.no_failback = true
  }
  if (strategy === 'reverse') {
    if (data.has('publish_private')) value.publish_private = true
    if (data.get('reverse_address')?.trim()) value.reverse_address = data.get('reverse_address').trim()
    if (data.get('reverse_port')) value.reverse_port = Number(data.get('reverse_port'))
  }
  return value
}
