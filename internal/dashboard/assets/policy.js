import {html, select, $, $$} from './ui.js'
import {catalog} from './state.js'
import { groupByID, nodeLabel } from './group-paths.js'

const strategies = [
  ['','固定路径（默认）'],
  ['failover','主备 · 连接失败后尝试下一个出口'],
  ['round_robin','轮询 · 按新连接分配'],
  ['latency','低延迟 · 按近期建连耗时优选'],
  ['reverse','反向 · 出口主动连接入口'],
]

// Numbered native selects keep priority explicit, including on touch devices.
// Only an explicit strategy changes forwarding. Hidden fields are never active.
export function policyFields(item) {
  const policy = item.policy || {}
  const groups = catalog().exit_groups||[]
  const choices = [['','不使用'],...catalog().nodes.map(n=>[n.id,n.name || n.id])]
  const selects = Array.from({length:Math.min(8,choices.length-1)},(_,i)=>
    select('出口 ' + (i+1),'policy_exit',choices,policy.exits?.[i] || ''))
  return html`<details class="fold" ${policy.strategy||item.exit_group?'open':''}>
    <summary>多出口与反向隧道</summary>
    <p>GOST 多出口可在每个入口前往出口的路径中增加固定或备选中转。反向回连请保留空中转，两种策略都不能使用商家映射。</p>
    ${select('出口策略','policy_strategy',strategies,policy.strategy||'')}
    ${groups.length>0 && select('出口组','exit_group',[['','手动选择出口'],...groups.map(g=>[g.id,g.name+' · '+g.nodes.length+' 个出口'])],item.exit_group||'')}
    <div class="group-exits" hidden></div>
    <fieldset class="fields group-manual-exits">${selects}</fieldset>
    <small>多出口按顺序选 2–8 个节点，均连接同一落地。故障时只对新连接或新 UDP 会话重选。反向隧道可选多个入口和同一个出口，各入口端口池需要额外的 TCP 承载端口，允许出口的实际来源 IP。</small>
  </details>`
}

export function updatePolicy(form) {
  const group=groupByID('exit_groups',form.elements.exit_group?.value)
  const manual=$('.group-manual-exits',form)
  const info=$('.group-exits',form)
  manual.hidden=manual.disabled=!!group
  info.hidden=!group
  if (group) {
    // Detaching retains this group's ordered members as manual exits.
    $$('[name=policy_exit]',manual).forEach((el,i)=>{el.value=group.nodes[i]||''})
    info.innerHTML=html`<strong>${group.nodes.map(nodeLabel).join(' → ')}</strong>
      <small>${form.elements.policy_strategy.value?'按组内顺序使用，解除引用后保留为手动出口。':'请明确选择出口策略。'}</small>`
  }
}

export function readPolicy(data) {
  const strategy = data.get('policy_strategy')
  const id=data.get('exit_group')
  const group=groupByID('exit_groups',id)
  if (id && !strategy) throw new Error('引用出口组前请明确选择出口策略，或解除出口组引用。')
  if (!strategy) return undefined
  if (data.get('driver')!=='gost') throw new Error('多出口与反向隧道需要选择 GOST 转发内核。')
  const exits = group?.nodes.slice() || data.getAll('policy_exit').filter(Boolean)
  if (new Set(exits).size!==exits.length) throw new Error('请勿重复选择同一个出口。')
  if (strategy==='reverse' ? exits.length!==1 : exits.length<2 || exits.length>8) {
    throw new Error(strategy==='reverse'?'反向隧道需要指定一个出口。':'请选择 2 至 8 个不同的出口。')
  }
  return {strategy,exits}
}
