import {html, $, input, select, check, button, title, notice, empty, status, size} from './ui.js'
import {request} from './state.js'
import {open, close, notify, ask} from './sheet.js'

const directions = {both:'双向合计', tx:'仅发送 TX', rx:'仅接收 RX', max:'取收发较大值'}
const cycles = {monthly:'每月', weekly:'每周一', daily:'每天'}
const GiB = 2 ** 30
const resource = '/dispatch-quota'

function view() {
  return html`${title('节点调度额度','按 UTC 周期统计节点网卡流量。达到阈值后，节点退出动态出口和多节点 DDNS 候选，下一周期重新评估。',button('dispatch-refresh','刷新','refresh'))}
    <section id="dispatch-quota" class="surface block" aria-live="polite"><p>正在读取额度…</p></section>`
}

function state(d) {
  if (!d.enabled) return status('未启用','muted')
  if (d.excluded) return status('退出调度','bad')
  if (d.gap) return status('计量有缺口','warn')
  if (!d.reported) return status('等待上报','muted')
  return status('未达阈值','ok')
}

function record(d) {
  const period = cycles[d.cycle] + (d.cycle==='monthly' ? ' '+d.reset_day+' 日' : '')
  return html`<div class="record">
    <div class="between">
      <div class="inline"><strong>${d.name || d.node}</strong>${d.name && html`<small>${d.node}</small>`}${state(d)}</div>
      ${button('dispatch-edit','配置额度','settings','small',d.node)}
    </div>
    <p>${directions[d.direction]} · ${d.gap ? '数据不完整' : !d.reported ? '暂无数据' : '已用 '+size(d.used)}
       ${d.enabled && html` · 额度 ${size(d.quota_bytes)} · ${d.threshold}% 时退出（${size(d.limit)}）`}</p>
    <small>${period}重置 · 本期从 ${d.start} 开始 · 下次重置 ${d.reset} 00:00 UTC</small>
    ${d.gap && d.enabled && notice(d.excluded ? '本期曾确认达到阈值，计量中断后保持退出。' : '检测到计量缺口或网卡错误，暂停新的退出判断。','warn')}
  </div>`
}

async function mount() {
  const box = $('#dispatch-quota')
  if (!box) return
  const rows = await request(resource)
  if (!box.isConnected) return
  const enabled = rows.filter(d=>d.enabled)
  box.innerHTML = rows.length ? html`
    <h2>已启用 ${enabled.length} / ${rows.length} · 退出调度 ${enabled.filter(d=>d.excluded).length}</h2>
    ${notice('只影响已授权的动态候选。固定 IX 线路保持原样。请核对计量网卡，避免物理网卡与隧道重复计数。')}
    ${rows.map(record)}` : empty('node','暂无节点','请先在资源中添加节点。')
}

async function edit(id) {
  const d = (await request(resource)).find(row=>row.node===id)
  if (!d) throw new Error('节点已移除，请刷新列表。')
  open({
    title:'调度额度 · '+(d.name || id), apply:'保存设置',
    body:html`
      ${check('启用自动退出调度','enabled',d.enabled,'仅授权从动态出口和多节点 DDNS 候选中移除此节点。关闭后解除额度限制。')}
      <div class="fields">
        ${input('周期额度（GiB）','quota',d.quota_bytes/GiB,html`type="number" min="0" step="any" required`)}
        ${input('退出阈值（%）','threshold',d.threshold,html`type="number" min="1" max="100" step="1" required`)}
      </div>
      ${select('网卡计量方向','direction',Object.entries(directions),d.direction)}
      ${select('重置周期（UTC 00:00）','cycle',Object.entries(cycles),d.cycle)}
      ${input('每月重置日','reset_day',d.reset_day,html`type="number" min="1" max="31" step="1" required`,'当月没有该日期时，按当月最后一天重置。')}
      ${notice('启用或修改规则后将按整个当前周期重新计算，可能立即退出调度。固定 IX 线路不受影响。')}`,
    confirm:async data=>{
      const quota = Math.round(Number(data.get('quota'))*GiB)
      if (!Number.isSafeInteger(quota) || quota<1) throw new Error('额度需至少为 1 字节且小于 8 PiB。')
      const payload = {node:id, version:d.version, enabled:data.has('enabled'), quota_bytes:quota,
        threshold:Number(data.get('threshold')), direction:data.get('direction'),
        cycle:data.get('cycle'), reset_day:Number(data.get('reset_day') || 1)}
      async function save() {
        await request(resource,payload)
        close()
        notify('节点调度额度已保存')
        await mount()
      }
      if (!payload.enabled) return save()
      ask('确认启用调度额度',html`<p>${id} · ${directions[payload.direction]} · ${size(quota)} 的 ${payload.threshold}%</p>
        ${notice('达到阈值后，该节点将退出动态出口和多节点 DDNS 候选。请确认有其他可用节点。','warn')}`,'确认启用',save,false)
    }
  })
  const cycle = $('#sheet [name=cycle]')
  const day = $('#sheet [name=reset_day]')
  cycle.onchange = ()=>{
    day.disabled = cycle.value!=='monthly'
    day.closest('label').hidden = day.disabled
  }
  cycle.onchange()
}

export default {id:'dispatch-quota',label:'节点调度额度',group:'运行与维护',icon:'gauge',view,mount,
  actions:{'dispatch-edit':edit,'dispatch-refresh':mount}}
